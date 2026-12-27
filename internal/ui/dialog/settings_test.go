package dialog

import (
	"testing"

	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/stats"
	"github.com/example-git/crux/internal/storagecleanup"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/workspace"
	"github.com/stretchr/testify/require"
)

type settingsFieldWrite struct {
	scope config.Scope
	field string
	value any
}

type settingsTestWorkspace struct {
	workspace.Workspace
	cfg          *config.Config
	writes       []settingsFieldWrite
	compactCalls []struct {
		scope config.Scope
		value bool
	}
}

func (w *settingsTestWorkspace) Config() *config.Config {
	return w.cfg
}

func (w *settingsTestWorkspace) SetConfigField(scope config.Scope, field string, value any) error {
	w.writes = append(w.writes, settingsFieldWrite{scope: scope, field: field, value: value})
	return nil
}

func (w *settingsTestWorkspace) SetCompactMode(scope config.Scope, compact bool) error {
	w.compactCalls = append(w.compactCalls, struct {
		scope config.Scope
		value bool
	}{scope: scope, value: compact})
	return nil
}

func newSettingsTestDialog(t *testing.T, tab SettingsTab) (*Settings, *settingsTestWorkspace) {
	t.Helper()
	ws := &settingsTestWorkspace{
		cfg: &config.Config{
			Options: &config.Options{
				DataDirectory: t.TempDir(),
				TUI:           &config.TUIOptions{DeliveryMode: "queue"},
			},
			Permissions: &config.Permissions{},
		},
	}
	theme := styles.ThemeForProvider("")
	return NewSettings(&common.Common{Workspace: ws, Styles: &theme}, tab), ws
}

func TestSettingsTabSwitchingAndDraw(t *testing.T) {
	t.Parallel()
	dlg, _ := newSettingsTestDialog(t, SettingsTabGeneral)

	// Populate async messages so Storage and Stats tabs render rich content.
	dlg.HandleMsg(settingsStorageLoadedMsg{
		report: storagecleanup.UsageReport{
			WorkspacesRoot:     "/tmp/workspaces",
			CurrentDataDir:     "/tmp/workspaces/current",
			TotalBytes:         4 * 1024 * 1024,
			ConversationsBytes: 3 * 1024 * 1024,
			TasksBytes:         512 * 1024,
			SnapshotsBytes:     512 * 1024,
			WorkspaceCount:     2,
		},
	})
	dlg.HandleMsg(settingsStatsLoadedMsg{
		scopeAll: false,
		data: &stats.Stats{
			ProjectCount: 1,
			Total: stats.TotalStats{
				TotalSessions:         5,
				TotalMessages:         42,
				TotalPromptTokens:     10000,
				TotalCompletionTokens: 5000,
				TotalTokens:           15000,
				TotalCost:             0.42,
			},
			UsageByModel: []stats.ModelUsage{{Model: "claude-opus-4-6", Provider: "anthropic", MessageCount: 20}},
			ToolUsage:    []stats.ToolUsage{{ToolName: "bash", CallCount: 12}},
		},
	})

	area := uv.Rect(0, 0, 120, 40)
	for i, keyStr := range []string{"1", "2", "3", "4", "5"} {
		dlg.HandleMsg(tea.KeyPressMsg{Code: rune(keyStr[0]), Text: keyStr})
		require.Equal(t, SettingsTab(i), dlg.tab)
		scr := uv.NewScreenBuffer(120, 40)
		cur := dlg.Draw(scr, area)
		require.Nil(t, cur)
	}
}

func TestSettingsSavesToGlobalScope(t *testing.T) {
	t.Parallel()
	dlg, ws := newSettingsTestDialog(t, SettingsTabGeneral)

	// Row 0: Delivery mode toggle -> writes to ScopeGlobal and returns sync action.
	act := dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	syncAct, ok := act.(ActionSettingsSyncUI)
	require.True(t, ok)
	require.Equal(t, "steer", syncAct.DeliveryMode)
	require.Len(t, ws.writes, 1)
	require.Equal(t, config.ScopeGlobal, ws.writes[0].scope)
	require.Equal(t, "options.tui.delivery_mode", ws.writes[0].field)

	// Row 1: Default execution mode cycle -> writes options.execution_mode.
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.Equal(t, "options.execution_mode", ws.writes[len(ws.writes)-1].field)
	require.Equal(t, config.ExecutionModeLocalDaemon, ws.writes[len(ws.writes)-1].value)

	// Row 2: Compact mode toggle -> writes to ScopeGlobal via SetCompactMode.
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	act = dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	syncAct, ok = act.(ActionSettingsSyncUI)
	require.True(t, ok)
	require.NotNil(t, syncAct.CompactMode)
	require.True(t, *syncAct.CompactMode)
	require.Len(t, ws.compactCalls, 1)
	require.Equal(t, config.ScopeGlobal, ws.compactCalls[0].scope)
	require.True(t, ws.compactCalls[0].value)

	// Row 3: Adaptive terminal theme toggle -> writes to ScopeGlobal and returns sync action.
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	act = dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	syncAct, ok = act.(ActionSettingsSyncUI)
	require.True(t, ok)
	require.NotNil(t, syncAct.AdaptiveTheme)
	require.True(t, *syncAct.AdaptiveTheme)
	lastWrite := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, lastWrite.scope)
	require.Equal(t, "options.tui.adaptive_theme", lastWrite.field)
	require.Equal(t, true, lastWrite.value)

	// Switch to Summarization tab and toggle Auto-summarization -> ScopeGlobal.
	dlg.HandleMsg(tea.KeyPressMsg{Code: '2', Text: "2"})
	require.Equal(t, SettingsTabSummarization, dlg.tab)
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.GreaterOrEqual(t, len(ws.writes), 2)
	last := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, last.scope)
	require.Equal(t, "options.disable_auto_summarize", last.field)
	require.Equal(t, true, last.value)

	// Switch to Storage tab and toggle Auto-cleanup -> ScopeGlobal.
	dlg.HandleMsg(tea.KeyPressMsg{Code: '3', Text: "3"})
	require.Equal(t, SettingsTabStorage, dlg.tab)
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	last = ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, last.scope)
	require.Equal(t, "options.storage_cleanup.enabled", last.field)
	require.Equal(t, false, last.value)

	// Switch to Panels tab and open first panel (ServerConnections).
	dlg.HandleMsg(tea.KeyPressMsg{Code: '5', Text: "5"})
	require.Equal(t, SettingsTabPanels, dlg.tab)
	act = dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	openAct, ok := act.(ActionSettingsOpenPanel)
	require.True(t, ok)
	require.Equal(t, ServerConnectionsID, openAct.DialogID)
}

func TestSettingsProjectToolListsWriteWorkspaceScope(t *testing.T) {
	t.Parallel()
	dlg, ws := newSettingsTestDialog(t, SettingsTabGeneral)

	// Navigate to row 10 (Project Allowed Tools).
	for range 10 {
		dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, dlg.editing)
	dlg.input.SetValue("@readonly, mcp__docker__*")
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})

	require.NotEmpty(t, ws.writes)
	allowedWrite := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeWorkspace, allowedWrite.scope)
	require.Equal(t, "options.enabled_tools", allowedWrite.field)
	require.Equal(t, []string{"@readonly", "mcp__docker__*"}, allowedWrite.value)

	// Navigate to row 11 (Project Blocked Tools).
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.True(t, dlg.editing)
	dlg.input.SetValue("bash, write")
	dlg.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})

	blockedWrite := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeWorkspace, blockedWrite.scope)
	require.Equal(t, "options.blocked_tools", blockedWrite.field)
	require.Equal(t, []string{"bash", "write"}, blockedWrite.value)
}
