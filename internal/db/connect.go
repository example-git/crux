package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/example-git/crux/internal/fsext"
)

var (
	pragmas = map[string]string{
		"foreign_keys":  "ON",
		"journal_mode":  "WAL",
		"page_size":     "4096",
		"temp_store":    "MEMORY",
		"cache_size":    "-32000",
		"mmap_size":     "67108864",
		"synchronous":   "NORMAL",
		"secure_delete": "FAST",
		"busy_timeout":  "30000",
	}
	readPragmas = map[string]string{
		"foreign_keys": "ON",
		"temp_store":   "MEMORY",
		"cache_size":   "-16000",
		"mmap_size":    "67108864",
		"busy_timeout": "30000",
		"query_only":   "ON",
	}
	gooseInitOnce sync.Once
	gooseInitErr  error
)

//go:embed migrations/*.sql
var FS embed.FS

func init() {
	goose.SetBaseFS(FS)

	if testing.Testing() {
		goose.SetLogger(goose.NopLogger())
	}
}

// connEntry holds a shared database connection, its reference count,
// and the data-directory lock that gates access to this entry. The
// lock is acquired exactly once when the entry is created and released
// when the last reference is dropped, which lets the same process open
// the same data directory concurrently while still blocking a second
// crux process from racing the storage.
type connEntry struct {
	db       *sql.DB
	reader   *sql.DB
	refCount int
	lock     *dataDirLock
	evicted  atomic.Bool
}

var (
	pool   = make(map[string]*connEntry)
	poolMu sync.Mutex
)

// ConnectOption configures a Connect call. Options are applied in
// order; later options override earlier ones for the same field.
type ConnectOption func(*connectOptions)

// connectOptions holds the resolved configuration for a Connect call.
type connectOptions struct {
	lockDataDir bool
}

// WithDataDirLock toggles acquisition of the per-data-directory lock
// for this Connect call. The lock is off by default so local-mode
// invocations do not regress today's behavior; the server's
// workspace-bootstrap path opts in. CRUX_SKIP_DATADIR_LOCK still
// bypasses acquisition even when this option is set.
func WithDataDirLock(enable bool) ConnectOption {
	return func(o *connectOptions) { o.lockDataDir = enable }
}

// Connect opens a SQLite database connection for the given data
// directory and runs migrations. If a connection to the same database
// file already exists, the existing connection is returned with its
// reference count incremented. Callers must pair each Connect with a
// [Release] when they no longer need the connection.
func Connect(ctx context.Context, dataDir string, opts ...ConnectOption) (*sql.DB, error) {
	if dataDir == "" {
		return nil, fmt.Errorf("data.dir is not set")
	}

	var cfg connectOptions
	for _, opt := range opts {
		opt(&cfg)
	}

	canonicalDataDir, err := fsext.CanonicalPath(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve database directory: %w", err)
	}
	dataDir = canonicalDataDir
	dbPath := filepath.Join(dataDir, "crux.db")
	absPath := dbPath

	poolMu.Lock()
	defer poolMu.Unlock()

	if entry, ok := pool[absPath]; ok {
		// A caller requiring a lock cannot silently inherit an earlier
		// unlocked local connection to the same canonical database.
		if cfg.lockDataDir && !skipDataDirLock() && entry.lock == nil {
			entry.lock, err = acquireDataDirLock(dataDir)
			if err != nil {
				return nil, err
			}
		}
		entry.refCount++
		return entry.db, nil
	}

	// Take the per-data-directory lock before opening the database so
	// we fail fast and with a clear error rather than racing another
	// crux process on the same SQLite file. The lock is released when
	// the matching Release call drops the refcount to zero. Ensuring
	// the data directory exists is required because the lock file
	// lives inside it. Locking is opt-in via WithDataDirLock so that
	// local-mode invocations do not refuse a second crux against the
	// same data dir until client/server becomes the default.
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to create data directory %q: %w", dataDir, err)
	}
	var lock *dataDirLock
	if cfg.lockDataDir && !skipDataDirLock() {
		lock, err = acquireDataDirLock(dataDir)
		if err != nil {
			return nil, err
		}
	}

	var entry *connEntry
	conn, err := openDB(dbPath, func() error {
		if entry == nil || !entry.evicted.CompareAndSwap(false, true) {
			return nil
		}
		poolMu.Lock()
		if pool[absPath] == entry {
			delete(pool, absPath)
		}
		poolMu.Unlock()
		var closeErr error
		if entry.reader != nil {
			closeErr = entry.reader.Close()
		}
		if entry.lock != nil {
			entry.lock.release()
		}
		return closeErr
	})
	if err != nil {
		if lock != nil {
			lock.release()
		}
		return nil, err
	}

	// Serialize all access through a single connection. SQLite
	// serializes writes at the file level anyway, and allowing multiple
	// pool connections to interleave writes/checkpoints (especially
	// under concurrent sub-agents) has caused WAL/header desync
	// resulting in SQLITE_NOTADB (26) on the next open.
	conn.SetMaxOpenConns(1)

	releaseLock := func() {
		if lock != nil {
			lock.release()
		}
	}

	if err = conn.PingContext(ctx); err != nil {
		conn.Close()
		releaseLock()
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	if err := initGoose(); err != nil {
		conn.Close()
		releaseLock()
		slog.Error("Failed to initialize goose", "error", err)
		return nil, fmt.Errorf("failed to initialize goose: %w", err)
	}

	if err := reconcileRedatedMigrations(ctx, conn); err != nil {
		conn.Close()
		releaseLock()
		slog.Error("Failed to reconcile migrations", "error", err)
		return nil, fmt.Errorf("failed to reconcile migrations: %w", err)
	}

	if err := goose.Up(conn, "migrations"); err != nil {
		conn.Close()
		releaseLock()
		slog.Error("Failed to apply migrations", "error", err)
		return nil, fmt.Errorf("failed to apply migrations: %w", err)
	}

	var reader *sql.DB
	if r, rErr := openDBReadOnly(dbPath); rErr == nil {
		r.SetMaxOpenConns(max(4, runtime.NumCPU()))
		if pingErr := r.PingContext(ctx); pingErr == nil {
			reader = r
		} else {
			_ = r.Close()
			slog.Debug("Failed to ping read-only SQLite pool; falling back to writer", "error", pingErr)
		}
	} else {
		slog.Debug("Failed to open read-only SQLite pool; falling back to writer", "error", rErr)
	}

	entry = &connEntry{db: conn, reader: reader, refCount: 1, lock: lock}
	pool[absPath] = entry
	return conn, nil
}

// Release decrements the reference count for the database at the given
// data directory. When the count reaches zero the underlying connection
// is closed and removed from the pool.
func Release(dataDir string) error {
	canonicalDataDir, err := fsext.CanonicalPath(dataDir)
	if err != nil {
		return fmt.Errorf("resolve database directory for release: %w", err)
	}
	absPath := filepath.Join(canonicalDataDir, "crux.db")

	poolMu.Lock()
	defer poolMu.Unlock()

	entry, ok := pool[absPath]
	if !ok {
		return nil
	}
	return releaseEntryLocked(absPath, entry)
}

// ReleaseConnection releases the exact pooled connection returned by Connect.
// Production owners retain this reference instead of resolving their original
// directory again: a symlink may have changed while the workspace was running.
// A connection no longer in the pool cannot release a newer connection at the
// same path. External, non-pooled connections remain their caller's property.
func ReleaseConnection(conn *sql.DB) error {
	if conn == nil {
		return nil
	}
	poolMu.Lock()
	defer poolMu.Unlock()
	for path, entry := range pool {
		if entry.db == conn {
			return releaseEntryLocked(path, entry)
		}
	}
	return nil
}

func releaseEntryLocked(path string, entry *connEntry) error {
	entry.refCount--
	if entry.refCount > 0 {
		return nil
	}

	entry.evicted.Store(true)
	delete(pool, path)
	if entry.reader != nil {
		_ = entry.reader.Close()
	}
	closeErr := entry.db.Close()
	if entry.lock != nil {
		entry.lock.release()
	}
	return closeErr
}

// ResetPool closes all pooled connections and clears the pool. This is
// intended for use in tests to ensure a clean state between test cases.
func ResetPool() {
	poolMu.Lock()
	defer poolMu.Unlock()
	for path, entry := range pool {
		entry.evicted.Store(true)
		if entry.reader != nil {
			_ = entry.reader.Close()
		}
		entry.db.Close()
		if entry.lock != nil {
			entry.lock.release()
		}
		delete(pool, path)
	}
}

// ConnectReadOnly opens a read-only SQLite database connection without running
// migrations. Used for aggregating stats across multiple project databases.
func ConnectReadOnly(ctx context.Context, dbPath string) (*sql.DB, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("database path is empty")
	}

	db, err := openDBReadOnly(dbPath)
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(1)

	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	return db, nil
}

func initGoose() error {
	gooseInitOnce.Do(func() {
		goose.SetBaseFS(FS)
		gooseInitErr = goose.SetDialect("sqlite3")
	})

	return gooseInitErr
}
