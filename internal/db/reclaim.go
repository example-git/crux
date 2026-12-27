package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
)

// autoVacuumIncremental is the value SQLite reports for
// PRAGMA auto_vacuum when incremental vacuuming is enabled.
const autoVacuumIncremental = 2

// Compact shrinks the database to what its data needs. A database created by
// an older version cannot release free pages until SQLite applies incremental
// auto-vacuum via VACUUM once, after which [Reclaim] can release free pages
// incrementally.
func Compact(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquiring connection: %w", err)
	}
	defer conn.Close()

	mode, err := autoVacuumMode(ctx, conn)
	if err != nil {
		return err
	}
	if mode != autoVacuumIncremental {
		if err := convertToIncrementalVacuum(ctx, conn); err != nil {
			return err
		}
	}
	return reclaim(ctx, conn)
}

func convertToIncrementalVacuum(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, "PRAGMA temp_store = FILE"); err != nil {
		return fmt.Errorf("setting temp_store: %w", err)
	}
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA temp_store = MEMORY"); err != nil {
			slog.Warn("Failed to restore temp_store", "error", err)
		}
	}()

	if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL"); err != nil {
		return fmt.Errorf("enabling incremental auto_vacuum: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	return nil
}

// Reclaim returns space freed by deleted rows to the filesystem and truncates
// the WAL file.
func Reclaim(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquiring connection: %w", err)
	}
	defer conn.Close()

	return reclaim(ctx, conn)
}

func reclaim(ctx context.Context, conn *sql.Conn) error {
	mode, err := autoVacuumMode(ctx, conn)
	if err != nil {
		return err
	}
	if mode == autoVacuumIncremental {
		if _, err := conn.ExecContext(ctx, "PRAGMA incremental_vacuum"); err != nil {
			return fmt.Errorf("incremental vacuum: %w", err)
		}
	}

	var busy, walFrames, checkpointed int
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &walFrames, &checkpointed); err != nil {
		return fmt.Errorf("truncating wal: %w", err)
	}
	if busy != 0 {
		slog.Warn("WAL could not be truncated because the database is busy")
	}
	return nil
}

func autoVacuumMode(ctx context.Context, conn *sql.Conn) (int, error) {
	var mode int
	if err := conn.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return 0, fmt.Errorf("reading auto_vacuum: %w", err)
	}
	return mode, nil
}
