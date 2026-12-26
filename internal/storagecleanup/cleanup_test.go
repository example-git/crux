package storagecleanup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/example-git/crux/internal/config"
	"github.com/stretchr/testify/require"
)

func intPtr(v int) *int { return &v }

func TestInspectAndRunCleanup(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	ws := filepath.Join(root, "proj-abcdef123456")
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "tasks", "output"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "traffic"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "file-snapshots"), 0o700))

	dbFile := filepath.Join(ws, "crux.db")
	oldTask := filepath.Join(ws, "tasks", "output", "old.log")
	newTask := filepath.Join(ws, "tasks", "output", "new.log")
	oldTraffic := filepath.Join(ws, "traffic", "crux-99999-old.db")
	activeTraffic := filepath.Join(ws, "traffic", "crux-4242-live.db")

	require.NoError(t, os.WriteFile(dbFile, make([]byte, 4096), 0o600))
	require.NoError(t, os.WriteFile(oldTask, make([]byte, 2048), 0o600))
	require.NoError(t, os.WriteFile(newTask, make([]byte, 1024), 0o600))
	require.NoError(t, os.WriteFile(oldTraffic, make([]byte, 3072), 0o600))
	require.NoError(t, os.WriteFile(activeTraffic, make([]byte, 512), 0o600))

	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(oldTask, oldTime, oldTime))
	require.NoError(t, os.Chtimes(oldTraffic, oldTime, oldTime))
	require.NoError(t, os.Chtimes(activeTraffic, oldTime, oldTime))

	report, err := Inspect(root, ws)
	require.NoError(t, err)
	require.Equal(t, 1, report.WorkspaceCount)
	require.Equal(t, int64(4096), report.ConversationsBytes)
	require.Equal(t, int64(3072), report.TasksBytes)
	require.Equal(t, int64(3584), report.TrafficBytes)

	res, err := Run(context.Background(), root, ws, &config.StorageCleanupConfig{
		TaskRetentionDays:    intPtr(7),
		TrafficRetentionDays: intPtr(7),
		MaxTotalSizeMB:       intPtr(0),
	}, 4242)
	require.NoError(t, err)
	require.Equal(t, 2, res.FilesRemoved)
	require.Equal(t, int64(2048+3072), res.BytesFreed)

	// Active PID traffic DB, fresh task, and conversation DB must remain intact.
	_, err = os.Stat(dbFile)
	require.NoError(t, err)
	_, err = os.Stat(newTask)
	require.NoError(t, err)
	_, err = os.Stat(activeTraffic)
	require.NoError(t, err)
	_, err = os.Stat(oldTask)
	require.True(t, os.IsNotExist(err))
	_, err = os.Stat(oldTraffic)
	require.True(t, os.IsNotExist(err))
}
