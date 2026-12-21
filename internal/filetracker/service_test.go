package filetracker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/example-git/crux/internal/db"
	"github.com/stretchr/testify/require"
)

type testEnv struct {
	ctx context.Context
	q   *db.Queries
	svc Service
}

func setupTest(t *testing.T) *testEnv {
	t.Helper()

	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	return &testEnv{
		ctx: t.Context(),
		q:   q,
		svc: NewService(q),
	}
}

func (e *testEnv) createSession(t *testing.T, sessionID string) {
	t.Helper()
	_, err := e.q.CreateSession(e.ctx, db.CreateSessionParams{
		ID:    sessionID,
		Title: "Test Session",
	})
	require.NoError(t, err)
}

func TestService_RecordRead(t *testing.T) {
	env := setupTest(t)

	sessionID := "test-session-1"
	path := "/path/to/file.go"
	env.createSession(t, sessionID)

	env.svc.RecordRead(env.ctx, sessionID, path)

	lastRead := env.svc.LastReadTime(env.ctx, sessionID, path)
	require.False(t, lastRead.IsZero(), "expected non-zero time after recording read")
	require.WithinDuration(t, time.Now(), lastRead, 2*time.Second)
}

func TestService_LastReadTime_NotFound(t *testing.T) {
	env := setupTest(t)

	lastRead := env.svc.LastReadTime(env.ctx, "nonexistent-session", "/nonexistent/path")
	require.True(t, lastRead.IsZero(), "expected zero time for unread file")
}

func TestService_RecordRead_UpdatesTimestamp(t *testing.T) {
	env := setupTest(t)

	sessionID := "test-session-2"
	path := "/path/to/file.go"
	env.createSession(t, sessionID)

	env.svc.RecordRead(env.ctx, sessionID, path)
	firstRead := env.svc.LastReadTime(env.ctx, sessionID, path)
	require.False(t, firstRead.IsZero())

	synctest.Test(t, func(t *testing.T) {
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		env.svc.RecordRead(env.ctx, sessionID, path)
		secondRead := env.svc.LastReadTime(env.ctx, sessionID, path)

		require.False(t, secondRead.Before(firstRead), "second read time should not be before first")
	})
}

func TestService_RecordRead_DifferentSessions(t *testing.T) {
	env := setupTest(t)

	path := "/shared/file.go"
	session1, session2 := "session-1", "session-2"
	env.createSession(t, session1)
	env.createSession(t, session2)

	env.svc.RecordRead(env.ctx, session1, path)

	lastRead1 := env.svc.LastReadTime(env.ctx, session1, path)
	require.False(t, lastRead1.IsZero())

	lastRead2 := env.svc.LastReadTime(env.ctx, session2, path)
	require.True(t, lastRead2.IsZero(), "session 2 should not see session 1's read")
}

func TestService_RecordRead_DifferentPaths(t *testing.T) {
	env := setupTest(t)

	sessionID := "test-session-3"
	path1, path2 := "/path/to/file1.go", "/path/to/file2.go"
	env.createSession(t, sessionID)

	env.svc.RecordRead(env.ctx, sessionID, path1)

	lastRead1 := env.svc.LastReadTime(env.ctx, sessionID, path1)
	require.False(t, lastRead1.IsZero())

	lastRead2 := env.svc.LastReadTime(env.ctx, sessionID, path2)
	require.True(t, lastRead2.IsZero(), "path2 should not be recorded")
}

func TestService_WorkspaceScopedWorkingDir(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	workspaceDir := t.TempDir()
	svc := NewService(q, workspaceDir)

	const sessionID = "workspace-session"
	_, err = q.CreateSession(t.Context(), db.CreateSessionParams{
		ID:    sessionID,
		Title: "Workspace Session",
	})
	require.NoError(t, err)

	filePath := filepath.Join(workspaceDir, "sub", "main.go")
	svc.RecordRead(t.Context(), sessionID, filePath)

	lastRead := svc.LastReadTime(t.Context(), sessionID, filePath)
	require.False(t, lastRead.IsZero())

	// Stored DB path must be relative to workspaceDir, not process cwd.
	stored, err := q.ListSessionReadFiles(t.Context(), sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.Equal(t, filepath.Join("sub", "main.go"), stored[0].Path)

	listed, err := svc.ListReadFiles(t.Context(), sessionID)
	require.NoError(t, err)
	require.Equal(t, []string{filePath}, listed)
}

func TestService_SubsecondModificationPrecision(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })

	q := db.New(conn)
	workspaceDir := t.TempDir()
	svc := NewService(q, workspaceDir)

	const sessionID = "subsecond-session"
	_, err = q.CreateSession(t.Context(), db.CreateSessionParams{
		ID:    sessionID,
		Title: "Subsecond Session",
	})
	require.NoError(t, err)

	filePath := filepath.Join(workspaceDir, "fast.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("v1"), 0o600))
	svc.RecordRead(t.Context(), sessionID, filePath)
	lastRead := svc.LastReadTime(t.Context(), sessionID, filePath)
	require.False(t, lastRead.IsZero())

	// Simulate an external edit 50ms later (well within the same second).
	later := lastRead.Add(50 * time.Millisecond)
	require.NoError(t, os.Chtimes(filePath, later, later))
	info, err := os.Stat(filePath)
	require.NoError(t, err)
	require.True(t, info.ModTime().After(lastRead), "expected sub-second modification to be newer than LastReadTime")
}
