package stats

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/example-git/crux/internal/db"
	"github.com/stretchr/testify/require"
)

func seedStatsDB(t *testing.T, dataDir string, sessionID string, promptTokens, completionTokens int64, cost float64, model, provider string) {
	t.Helper()
	ctx := context.Background()
	conn, err := db.Connect(ctx, dataDir)
	require.NoError(t, err)
	defer conn.Close()

	_, err = conn.ExecContext(ctx, `
		INSERT INTO sessions (id, title, message_count, prompt_tokens, completion_tokens, cost, created_at, updated_at)
		VALUES (?, 'Test Session', 2, ?, ?, ?, strftime('%s','now') - 10, strftime('%s','now'))
	`, sessionID, promptTokens, completionTokens, cost)
	require.NoError(t, err)

	_, err = conn.ExecContext(ctx, `
		INSERT INTO messages (id, session_id, role, parts, model, provider, created_at, updated_at)
		VALUES
			(?, ?, 'user', '[{"type":"text","data":{"text":"hi"}}]', '', '', strftime('%s','now') - 9, strftime('%s','now') - 9),
			(?, ?, 'assistant', '[{"type":"tool_call","data":{"name":"bash"}}]', ?, ?, strftime('%s','now') - 8, strftime('%s','now') - 8)
	`, sessionID+"-m1", sessionID, sessionID+"-m2", sessionID, model, provider)
	require.NoError(t, err)
}

func TestCollectFromDataDirAndCollectAll(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	ws1 := filepath.Join(root, "proj-a-111111111111")
	ws2 := filepath.Join(root, "proj-b-222222222222")

	seedStatsDB(t, ws1, "sess-1", 1000, 500, 0.25, "claude-opus-4-6", "anthropic")
	seedStatsDB(t, ws2, "sess-2", 2000, 1500, 0.75, "gpt-5.4", "openai")

	single, err := CollectFromDataDir(ctx, ws1)
	require.NoError(t, err)
	require.Equal(t, 1, single.ProjectCount)
	require.Equal(t, int64(1), single.Total.TotalSessions)
	require.Equal(t, int64(1500), single.Total.TotalTokens)
	require.InDelta(t, 0.25, single.Total.TotalCost, 0.0001)
	require.Len(t, single.UsageByModel, 1)
	require.Equal(t, "claude-opus-4-6", single.UsageByModel[0].Model)
	require.Len(t, single.ToolUsage, 1)
	require.Equal(t, "bash", single.ToolUsage[0].ToolName)

	// CollectAll should merge both workspaces and deduplicate ws1.
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	all, err := CollectAll(ctx, root, ws1)
	require.NoError(t, err)
	require.Equal(t, 2, all.ProjectCount)
	require.Equal(t, int64(2), all.Total.TotalSessions)
	require.Equal(t, int64(5000), all.Total.TotalTokens)
	require.InDelta(t, 1.00, all.Total.TotalCost, 0.0001)
	require.Len(t, all.UsageByModel, 2)
}

func TestCollectAllCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	result, err := CollectAll(ctx, t.TempDir(), "")
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
}

func TestCollectFromMissingDataDirReturnsEmpty(t *testing.T) {
	t.Parallel()
	s, err := CollectFromDataDir(context.Background(), filepath.Join(t.TempDir(), "missing"))
	require.NoError(t, err)
	require.Equal(t, int64(0), s.Total.TotalSessions)
}

func TestFormatHelpers(t *testing.T) {
	t.Parallel()
	require.Equal(t, "850", FormatTokens(850))
	require.Equal(t, "12.5K", FormatTokens(12500))
	require.Equal(t, "1.50M", FormatTokens(1_500_000))
	require.Equal(t, "2.50B", FormatTokens(2_500_000_000))

	require.Equal(t, "512 B", FormatBytes(512))
	require.Equal(t, "2.0 KiB", FormatBytes(2048))
	require.Equal(t, "3.0 MiB", FormatBytes(3*1024*1024))
	require.Equal(t, "1.50 GiB", FormatBytes(1610612736))
}
