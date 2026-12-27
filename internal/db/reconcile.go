package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
)

// summarizeColumnsMigration adds summary_cut_message_id, prev_summary_message_id,
// and prev_summary_cut_message_id to sessions. Reconciling closes the gap when
// a database already has some or all of those columns recorded under an older
// migration version number: SQLite has no "ADD COLUMN IF NOT EXISTS", so
// replaying the migration would fail startup with "duplicate column name".
// Everything here is additive; no column, row, or table is dropped.
const summarizeColumnsMigration = int64(20261227000000)

// migrationState says how much of a migration is already on disk.
type migrationState int

const (
	migrationAbsent migrationState = iota
	migrationPartial
	migrationComplete
)

type redatedMigration struct {
	version int64
	inspect func(context.Context, *sql.DB) (migrationState, error)
	finish  func(context.Context, *sql.DB) error
}

var redatedMigrations = []redatedMigration{
	{version: summarizeColumnsMigration, inspect: summarizeState, finish: addMissingSummaryColumns},
}

// reconcileRedatedMigrations records the version of any re-dated migration
// whose changes are already present, adding nullable columns a partially
// applied one left out. It declines when older migrations are still pending so
// goose never sees a version gap.
func reconcileRedatedMigrations(ctx context.Context, db *sql.DB) error {
	applied, err := appliedGooseVersions(ctx, db)
	if err != nil {
		// No goose table means an unmigrated database; goose handles it.
		return nil //nolint:nilerr // an unmigrated database is goose's business
	}

	versions, err := embeddedMigrationVersions()
	if err != nil {
		return err
	}

	for _, migration := range redatedMigrations {
		if applied[migration.version] {
			continue
		}
		state, err := migration.inspect(ctx, db)
		if err != nil {
			return fmt.Errorf("check migration %d: %w", migration.version, err)
		}
		if state == migrationAbsent {
			continue
		}
		if pending := pendingBelow(versions, applied, migration.version); len(pending) > 0 {
			return fmt.Errorf(
				"database has migration %d's objects from an earlier build but is still missing %v; "+
					"drop those leftovers (the summary cut columns on sessions) so migrations can be applied in order",
				migration.version, pending,
			)
		}
		if state == migrationPartial {
			if err := migration.finish(ctx, db); err != nil {
				return fmt.Errorf("finish migration %d: %w", migration.version, err)
			}
			slog.Info("Added columns a re-dated migration left out", "version", migration.version)
		}
		if _, err := db.ExecContext(ctx,
			`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, migration.version); err != nil {
			return fmt.Errorf("record migration %d: %w", migration.version, err)
		}
		applied[migration.version] = true
		slog.Info("Recorded a re-dated migration whose changes are already present",
			"version", migration.version)
	}
	return nil
}

var summaryColumns = []string{
	"summary_cut_message_id",
	"prev_summary_message_id",
	"prev_summary_cut_message_id",
}

func summarizeState(ctx context.Context, db *sql.DB) (migrationState, error) {
	present, err := sessionColumns(ctx, db)
	if err != nil {
		return migrationAbsent, err
	}
	var found, missing int
	for _, column := range summaryColumns {
		if present[column] {
			found++
		} else {
			missing++
		}
	}
	switch {
	case found == 0:
		return migrationAbsent, nil
	case missing == 0:
		return migrationComplete, nil
	default:
		return migrationPartial, nil
	}
}

func addMissingSummaryColumns(ctx context.Context, db *sql.DB) error {
	present, err := sessionColumns(ctx, db)
	if err != nil {
		return err
	}
	for _, column := range summaryColumns {
		if present[column] {
			continue
		}
		if _, err := db.ExecContext(ctx, "ALTER TABLE sessions ADD COLUMN "+column+" TEXT"); err != nil {
			return fmt.Errorf("add %s: %w", column, err)
		}
	}
	return nil
}

func sessionColumns(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('sessions')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		present[name] = true
	}
	return present, rows.Err()
}

func appliedGooseVersions(ctx context.Context, db *sql.DB) (map[int64]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT version_id FROM goose_db_version WHERE version_id > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := map[int64]bool{}
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		applied[version] = true
	}
	return applied, rows.Err()
}

var migrationFileVersion = regexp.MustCompile(`^(\d{14})_.*\.sql$`)

func embeddedMigrationVersions() ([]int64, error) {
	entries, err := fs.ReadDir(FS, "migrations")
	if err != nil {
		return nil, err
	}
	versions := make([]int64, 0, len(entries))
	for _, entry := range entries {
		match := migrationFileVersion.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		version, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("parse migration version in %s: %w", entry.Name(), err)
		}
		versions = append(versions, version)
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })
	return versions, nil
}

func pendingBelow(versions []int64, applied map[int64]bool, version int64) []int64 {
	var pending []int64
	for _, candidate := range versions {
		if candidate >= version {
			break
		}
		if !applied[candidate] {
			pending = append(pending, candidate)
		}
	}
	return pending
}
