package db

import (
	"context"
	"database/sql"
	"strings"
)

// ReaderFor returns the concurrent read-only SQLite pool paired with writer
// when opened via Connect, falling back to writer for external or in-memory
// connections.
func ReaderFor(writer *sql.DB) *sql.DB {
	if writer == nil {
		return nil
	}
	poolMu.Lock()
	defer poolMu.Unlock()
	for _, entry := range pool {
		if entry.db == writer {
			if entry.reader != nil {
				return entry.reader
			}
			return writer
		}
	}
	return writer
}

// splitDBTX routes pure SELECT/WITH queries (without RETURNING) to the
// concurrent read-only pool while serializing all writes and write-returning
// queries through the single-connection writer pool.
type splitDBTX struct {
	writer *sql.DB
	reader *sql.DB
}

func newSplitDBTX(writer *sql.DB) DBTX {
	reader := ReaderFor(writer)
	if reader == nil || reader == writer {
		return writer
	}
	return &splitDBTX{writer: writer, reader: reader}
}

func (s *splitDBTX) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.writer.ExecContext(ctx, query, args...)
}

func (s *splitDBTX) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	if isReadOnlySQL(query) {
		return s.reader.PrepareContext(ctx, query)
	}
	return s.writer.PrepareContext(ctx, query)
}

func (s *splitDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if isReadOnlySQL(query) {
		return s.reader.QueryContext(ctx, query, args...)
	}
	return s.writer.QueryContext(ctx, query, args...)
}

func (s *splitDBTX) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if isReadOnlySQL(query) {
		return s.reader.QueryRowContext(ctx, query, args...)
	}
	return s.writer.QueryRowContext(ctx, query, args...)
}

// isReadOnlySQL reports whether query is a pure SELECT/WITH read query that
// can execute safely on a mode=ro SQLite connection. sqlc executes
// INSERT/UPDATE ... RETURNING via QueryRowContext, so any query containing
// RETURNING or not beginning with SELECT/WITH must route to the writer.
func isReadOnlySQL(query string) bool {
	trimmed := stripLeadingSQLComments(query)
	if len(trimmed) < 4 {
		return false
	}
	upper := strings.ToUpper(trimmed)
	if !strings.HasPrefix(upper, "SELECT") && !strings.HasPrefix(upper, "WITH") {
		return false
	}
	if strings.Contains(upper, "RETURNING") {
		return false
	}
	return true
}

func stripLeadingSQLComments(query string) string {
	s := query
	for {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = s[idx+1:]
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s[2:], "*/"); idx >= 0 {
				s = s[idx+4:]
				continue
			}
			return ""
		}
		return s
	}
}

// NewSplit constructs a Queries backed by the split reader/writer pools.
func NewSplit(writer *sql.DB) *Queries {
	return New(newSplitDBTX(writer))
}

// PrepareSplit prepares all sqlc statements against the split reader/writer
// pools (pure reads on reader, writes and RETURNING queries on writer).
func PrepareSplit(ctx context.Context, writer *sql.DB) (*Queries, error) {
	return Prepare(ctx, newSplitDBTX(writer))
}
