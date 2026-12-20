package db

import (
	"context"
	"database/sql"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsReadOnlySQL(t *testing.T) {
	require.True(t, isReadOnlySQL("SELECT * FROM sessions"))
	require.True(t, isReadOnlySQL("-- name: GetSessionByID :one\nSELECT * FROM sessions WHERE id = ?"))
	require.True(t, isReadOnlySQL("WITH cte AS (SELECT 1) SELECT * FROM cte"))
	require.False(t, isReadOnlySQL("-- name: CreateSession :one\nINSERT INTO sessions (id) VALUES (?) RETURNING *"))
	require.False(t, isReadOnlySQL("UPDATE sessions SET title = ? WHERE id = ? RETURNING *"))
	require.False(t, isReadOnlySQL("DELETE FROM sessions WHERE id = ?"))
}

func TestPrepareSplitRoutesReadsAndWrites(t *testing.T) {
	dir := t.TempDir()
	conn, err := Connect(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, ReleaseConnection(conn))
	})

	reader := ReaderFor(conn)
	require.NotNil(t, reader)
	require.NotSame(t, conn, reader)

	q, err := PrepareSplit(t.Context(), conn)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, q.Close())
	})

	created, err := q.CreateSession(t.Context(), CreateSessionParams{
		ID:    "split-session-1",
		Title: "Split Test",
	})
	require.NoError(t, err)
	require.Equal(t, "split-session-1", created.ID)

	// Run concurrent reads through the read-only pool while a writer update occurs.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, getErr := q.GetSessionByID(context.Background(), "split-session-1")
			if getErr != nil {
				errs <- getErr
				return
			}
			if got.ID != "split-session-1" {
				errs <- sql.ErrNoRows
			}
		}()
	}
	_, err = q.UpdateSession(t.Context(), UpdateSessionParams{
		ID:    "split-session-1",
		Title: "Updated Split Test",
	})
	require.NoError(t, err)
	wg.Wait()
	close(errs)
	for readErr := range errs {
		require.NoError(t, readErr)
	}

	got, err := q.GetSessionByID(t.Context(), "split-session-1")
	require.NoError(t, err)
	require.Equal(t, "Updated Split Test", got.Title)
}
