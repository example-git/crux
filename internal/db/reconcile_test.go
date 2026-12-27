package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func migratedDB(t *testing.T) *sql.DB {
	t.Helper()

	require.NoError(t, initGoose())
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "crux.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, goose.Up(conn, "migrations"))
	return conn
}

func forget(t *testing.T, conn *sql.DB, versions ...int64) {
	t.Helper()
	for _, version := range versions {
		_, err := conn.ExecContext(t.Context(), `DELETE FROM goose_db_version WHERE version_id = ?`, version)
		require.NoError(t, err)
	}
}

func dropColumn(t *testing.T, conn *sql.DB, column string) {
	t.Helper()
	_, err := conn.ExecContext(t.Context(), `ALTER TABLE sessions DROP COLUMN `+column)
	require.NoError(t, err)
}

func columnsOf(t *testing.T, conn *sql.DB) map[string]bool {
	t.Helper()
	present, err := sessionColumns(context.Background(), conn)
	require.NoError(t, err)
	return present
}

func TestReconcileRedatedMigrationsFinishesPartialMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	conn := migratedDB(t)
	dropColumn(t, conn, "prev_summary_message_id")
	dropColumn(t, conn, "prev_summary_cut_message_id")
	forget(t, conn, summarizeColumnsMigration)

	require.NoError(t, reconcileRedatedMigrations(ctx, conn))

	present := columnsOf(t, conn)
	for _, column := range summaryColumns {
		require.True(t, present[column], "%s should have been added", column)
	}
	applied, err := appliedGooseVersions(ctx, conn)
	require.NoError(t, err)
	require.True(t, applied[summarizeColumnsMigration])

	require.NoError(t, goose.Up(conn, "migrations"))
}

func TestReconcileRedatedMigrationsRecordsCompleteMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	conn := migratedDB(t)
	before := columnsOf(t, conn)
	forget(t, conn, summarizeColumnsMigration)

	require.NoError(t, reconcileRedatedMigrations(ctx, conn))

	require.Equal(t, before, columnsOf(t, conn), "a complete migration must not be touched")
	applied, err := appliedGooseVersions(ctx, conn)
	require.NoError(t, err)
	require.True(t, applied[summarizeColumnsMigration])
	require.NoError(t, goose.Up(conn, "migrations"))
}

func TestReconcileRedatedMigrationsDeclinesWhenOlderWorkIsPending(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	conn := migratedDB(t)
	dropColumn(t, conn, "prev_summary_message_id")
	dropColumn(t, conn, "prev_summary_cut_message_id")
	forget(t, conn, summarizeColumnsMigration, 20261220000000)

	err := reconcileRedatedMigrations(ctx, conn)
	require.Error(t, err)
	require.Contains(t, err.Error(), "drop those leftovers")

	present := columnsOf(t, conn)
	require.False(t, present["prev_summary_message_id"], "nothing is added on the refused path")
	applied, err := appliedGooseVersions(ctx, conn)
	require.NoError(t, err)
	require.False(t, applied[summarizeColumnsMigration], "nothing is recorded on the refused path")
}

func TestReconcileRedatedMigrationsIgnoresFreshDB(t *testing.T) {
	t.Parallel()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "fresh.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, reconcileRedatedMigrations(context.Background(), conn))
}
