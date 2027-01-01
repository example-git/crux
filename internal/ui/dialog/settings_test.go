package dialog

import (
	"context"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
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
	workDir      string
	writes       []settingsFieldWrite
	compactCalls []struct {
		scope config.Scope
		value bool
	}
}

func (w *settingsTestWorkspace) SettingsMenu(context.Context) (config.SettingsDocument, error) {
	return config.SettingsDocument{Version: config.SettingsVersion, Sections: []config.SettingsSection{
		config.PreviewSettingsMenu(w.cfg).Sections[0],
		{ID: "permissions", Options: []config.SettingOption{{Key: "permissions.allow_metadata_fetch", Type: "boolean", Value: []byte("true"), Editable: true}}},
	}}, nil
}

func TestWorkspaceSettingsUsesAdvertisedSections(t *testing.T) {
	global, ws := newSettingsTestDialog(t, SettingsTabGeneral)
	d := NewWorkspaceSettings(global.com)
	d.HandleMsg(d.InitialCmd()())
	enter := tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter}
	require.NotNil(t, d.menu.index)
	d.HandleMsg(enter)
	require.True(t, d.menu.index.enabled)
	d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyTab})
	action := d.HandleMsg(enter).(ActionCmd)
	require.Empty(t, ws.writes)
	d.HandleMsg(action.Cmd())
	require.Equal(t, []settingsFieldWrite{{config.ScopeWorkspace, "permissions.allow_metadata_fetch", false}}, ws.writes)
}

func (w *settingsTestWorkspace) Config() *config.Config {
	return w.cfg
}

func (w *settingsTestWorkspace) WorkingDir() string {
	return w.workDir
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

	area := termbuf.Rect(0, 0, 120, 40)
	for keyStr, expected := range map[string]SettingsTab{"1": SettingsTabGeneral, "3": SettingsTabSummarization, "4": SettingsTabTools, "6": SettingsTabStats} {
		dlg.HandleMsg(tuiloop.KeyPressMsg{Code: rune(keyStr[0]), Text: keyStr})
		require.Equal(t, expected, dlg.tab)
		scr := termbuf.NewScreenBuffer(120, 40)
		cur := dlg.Draw(scr, area)
		require.Nil(t, cur)
	}
	require.True(t, dlg.FullScreen())

	// Clicking tab headers switches tabs and PointerAt marks tab targets.
	scr := termbuf.NewScreenBuffer(160, 50)
	dlg.Draw(scr, termbuf.Rect(0, 0, 160, 50))
	require.Len(t, dlg.nav.tabs, len(globalPages))
	var target termbuf.Rectangle
	for i, page := range globalPages {
		if page.PreviewID == "settings-tools" {
			target = dlg.nav.tabs[i]
		}
	}
	require.False(t, target.Empty())
	require.True(t, dlg.PointerAt(target.Min.X, target.Min.Y))
	dlg.HandleMsg(tuiloop.MouseClickMsg{X: target.Min.X, Y: target.Min.Y, Button: termbuf.MouseLeft})
	require.Equal(t, SettingsTabTools, dlg.tab)
}

func TestMemoryArrowNavigation(t *testing.T) {
	t.Parallel()
	dlg, _ := newSettingsTestDialog(t, SettingsTabMemory)
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyLeft})
	require.Equal(t, memoryViewHistory, dlg.mem.view)
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyRight})
	require.Equal(t, memoryViewTopics, dlg.mem.view)
	require.Equal(t, SettingsTabMemory, dlg.tab)
}

func TestGeneralNotificationCycle(t *testing.T) {
	t.Parallel()
	dlg, ws := newSettingsTestDialog(t, SettingsTabGeneral)
	ws.cfg.Options.Notifications = "bell"
	dlg.setPreferences(ws.cfg)
	dlg.FocusNotifications()
	for _, style := range []string{"disabled", "auto"} {
		action := dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
		require.Equal(t, ActionSelectNotificationStyle{Style: style}, action)
		require.Equal(t, settingsFieldWrite{config.ScopeGlobal, "options.notifications", style}, ws.writes[len(ws.writes)-1])
	}
	require.Len(t, ws.writes, 2)
}

func TestSettingsSubagentLimit(t *testing.T) {
	dlg, ws := newSettingsTestDialog(t, SettingsTabGeneral)
	dlg.genCursor = subagentLimitRow
	enter := tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter}
	dlg.HandleMsg(enter)
	dlg.input.SetValue("-1")
	dlg.HandleMsg(enter)
	require.NotEmpty(t, dlg.errMsg)
	require.Empty(t, ws.writes)
	for _, value := range []string{"12", "0"} {
		dlg.HandleMsg(enter)
		require.True(t, dlg.editing)
		dlg.input.SetValue(value)
		save := dlg.HandleMsg(enter).(ActionCmd)
		dlg.HandleMsg(save.Cmd())
		require.Empty(t, dlg.errMsg)
	}
	require.Equal(t, []settingsFieldWrite{
		{config.ScopeGlobal, "options.max_concurrent_subagents", 12},
		{config.ScopeGlobal, "options.max_concurrent_subagents", 0},
	}, ws.writes)
	require.Zero(t, dlg.subagentLimit)
}

func TestSettingsSavesToGlobalScope(t *testing.T) {
	t.Parallel()
	dlg, ws := newSettingsTestDialog(t, SettingsTabGeneral)

	// Row 0: Delivery mode toggle -> writes to ScopeGlobal and returns sync action.
	act := dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	syncAct, ok := act.(ActionSettingsSyncUI)
	require.True(t, ok)
	require.Equal(t, "steer", syncAct.DeliveryMode)
	require.Len(t, ws.writes, 1)
	require.Equal(t, config.ScopeGlobal, ws.writes[0].scope)
	require.Equal(t, "options.tui.delivery_mode", ws.writes[0].field)

	// Row 1: Default execution mode cycle -> writes options.execution_mode.
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyDown})
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	require.Equal(t, "options.execution_mode", ws.writes[len(ws.writes)-1].field)
	require.Equal(t, config.ExecutionModeLocalDaemon, ws.writes[len(ws.writes)-1].value)

	// Row 2: Compact mode toggle -> writes to ScopeGlobal via SetCompactMode.
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyDown})
	act = dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	syncAct, ok = act.(ActionSettingsSyncUI)
	require.True(t, ok)
	require.NotNil(t, syncAct.CompactMode)
	require.True(t, *syncAct.CompactMode)
	require.Len(t, ws.compactCalls, 1)
	require.Equal(t, config.ScopeGlobal, ws.compactCalls[0].scope)
	require.True(t, ws.compactCalls[0].value)

	// Row 3: Adaptive terminal theme toggle -> writes to ScopeGlobal and returns sync action.
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyDown})
	act = dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	syncAct, ok = act.(ActionSettingsSyncUI)
	require.True(t, ok)
	require.NotNil(t, syncAct.AdaptiveTheme)
	require.True(t, *syncAct.AdaptiveTheme)
	lastWrite := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, lastWrite.scope)
	require.Equal(t, "options.tui.adaptive_theme", lastWrite.field)
	require.Equal(t, true, lastWrite.value)

	dlg.genCursor = searchToolsRow
	for _, excluded := range []bool{true, false} {
		act = dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
		syncAct, ok = act.(ActionSettingsSyncUI)
		require.True(t, ok)
		require.NotNil(t, syncAct.ExcludeToolsFromSearch)
		require.Equal(t, excluded, *syncAct.ExcludeToolsFromSearch)
		lastWrite = ws.writes[len(ws.writes)-1]
		require.Equal(t, config.ScopeGlobal, lastWrite.scope)
		require.Equal(t, "options.tui.exclude_tools_from_search", lastWrite.field)
		require.Equal(t, excluded, lastWrite.value)
	}

	// Switch to Summarization tab (3) and toggle Auto-summarization -> ScopeGlobal.
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: '3', Text: "3"})
	require.Equal(t, SettingsTabSummarization, dlg.tab)
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	require.GreaterOrEqual(t, len(ws.writes), 2)
	last := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, last.scope)
	require.Equal(t, "options.disable_auto_summarize", last.field)
	require.Equal(t, true, last.value)

	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: '6', Text: "6"})
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyDown})
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	require.Equal(t, SettingsTabStorage, dlg.tab)
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	last = ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, last.scope)
	require.Equal(t, "options.storage_cleanup.enabled", last.field)
	require.Equal(t, false, last.value)

	act = dlg.HandleMsg(tuiloop.KeyPressMsg{Code: '5', Text: "5"})
	openAct, ok := act.(ActionSettingsSection)
	require.True(t, ok)
	require.Equal(t, ServerConnectionsID, openAct.Page.DialogID)
}

func TestSettingsToolsToggleGroupsAndIndividualExpand(t *testing.T) {
	t.Parallel()
	dlg, ws := newSettingsTestDialog(t, SettingsTabTools)
	ws.cfg.MCP = map[string]config.MCPConfig{"docker": {}}
	dlg.initToolsState(ws.cfg)

	// Navigate to @edit and toggle it on in the global blacklist.
	editIdx := -1
	for i, r := range dlg.toolsRows {
		if r.kind == toolRowGroup && r.id == "@edit" {
			editIdx = i
			break
		}
	}
	require.GreaterOrEqual(t, editIdx, 0)
	dlg.toolsCursor = editIdx
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	require.NotEmpty(t, ws.writes)
	w := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, w.scope)
	require.Equal(t, "options.blocked_tools", w.field)
	require.Equal(t, []string{"@edit"}, w.value)

	// Toggle individual tool "write" (currently covered by @edit) off -> expands @edit minus "write".
	writeIdx := -1
	for i, r := range dlg.toolsRows {
		if r.kind == toolRowTool && r.id == "write" {
			writeIdx = i
			break
		}
	}
	require.GreaterOrEqual(t, writeIdx, 0)
	require.Equal(t, toolStateOn, dlg.toolsRows[writeIdx].state)
	require.Equal(t, "@edit", dlg.toolsRows[writeIdx].inheritedVia)
	dlg.toolsCursor = writeIdx
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: ' ', Text: " "})
	w = ws.writes[len(ws.writes)-1]
	require.Equal(t, "options.blocked_tools", w.field)
	got := w.value.([]string)
	require.NotContains(t, got, "@edit")
	require.NotContains(t, got, "write")
	require.Contains(t, got, "edit")
	require.Contains(t, got, "multiedit")

	// Changing mode must not change the owning scope.
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: 'w', Text: "w"})
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: 'g', Text: "g"})
	webIdx := -1
	for i, r := range dlg.toolsRows {
		if r.kind == toolRowGroup && r.id == "@web" {
			webIdx = i
			break
		}
	}
	require.GreaterOrEqual(t, webIdx, 0)
	dlg.toolsCursor = webIdx
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	w = ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, w.scope)
	require.Equal(t, "options.enabled_tools", w.field)
	require.Equal(t, []string{"@web"}, w.value)

	// Clicking row 10 in General opens Tools tab in Whitelist mode.
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: '1', Text: "1"})
	dlg.genCursor = 10
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	require.Equal(t, SettingsTabTools, dlg.tab)
	require.Equal(t, toolPolicyWhitelist, dlg.toolsMode)
}

func TestSettingsDetailWrapStaysRightOfDivider(t *testing.T) {
	t.Parallel()
	dlg, _ := newSettingsTestDialog(t, SettingsTabGeneral)
	studio := NewProviderStudio(dlg.com, false)
	detail := strings.Repeat("detail ", 12) + "end"
	for _, draw := range []func(int, int, string, string) string{dlg.drawTwoPane, studio.drawTwoPane} {
		for _, width := range []int{68, 81, 120} {
			body := draw(width, 6, "Selection", dlg.com.Styles.Dialog.NormalItem.Render(detail))
			var words []string
			for i, line := range strings.Split(ansi.Strip(body), "\n") {
				require.Equal(t, width, ansi.StringWidth(line))
				left, right, ok := strings.Cut(line, "│")
				require.True(t, ok)
				if i == 0 {
					require.Equal(t, "Selection", strings.TrimSpace(left))
				} else {
					require.Empty(t, strings.TrimSpace(left))
				}
				words = append(words, strings.Fields(right)...)
			}
			require.Equal(t, strings.Fields(detail), words)
		}
	}
}

func TestSettingsRightPaneWordWrapsWithoutTruncation(t *testing.T) {
	t.Parallel()
	dlg, _ := newSettingsTestDialog(t, SettingsTabGeneral)
	dlg.genCursor = 10
	scr := termbuf.NewScreenBuffer(80, 28)
	dlg.Draw(scr, termbuf.Rect(0, 0, 80, 28))
	rendered := scr.Render()
	require.Contains(t, rendered, "Global Allowed Tools")
	require.Contains(t, rendered, "toggle")
	require.Contains(t, rendered, "UI.")
}

func TestSettingsToolsClickablePillsAndRows(t *testing.T) {
	t.Parallel()
	dlg, ws := newSettingsTestDialog(t, SettingsTabTools)
	scr := termbuf.NewScreenBuffer(140, 40)
	dlg.Draw(scr, termbuf.Rect(0, 0, 140, 40))

	require.Len(t, dlg.toolsModeSpans, 3)
	require.NotEmpty(t, dlg.toolsRowSpans)

	// Click Whitelist pill.
	wl := dlg.toolsModeSpans[1]
	require.True(t, dlg.PointerAt(wl.Min.X, wl.Min.Y))
	dlg.HandleMsg(tuiloop.MouseClickMsg{X: wl.Min.X, Y: wl.Min.Y, Button: termbuf.MouseLeft})
	require.Equal(t, toolPolicyWhitelist, dlg.toolsMode)

	require.Equal(t, config.ScopeGlobal, dlg.toolsScope)

	// Click first selectable tool row.
	rowSpan := dlg.toolsRowSpans[0]
	require.True(t, dlg.PointerAt(rowSpan.rect.Min.X, rowSpan.rect.Min.Y))
	dlg.HandleMsg(tuiloop.MouseClickMsg{X: rowSpan.rect.Min.X, Y: rowSpan.rect.Min.Y, Button: termbuf.MouseLeft})
	require.NotEmpty(t, ws.writes)
	last := ws.writes[len(ws.writes)-1]
	require.Equal(t, config.ScopeGlobal, last.scope)
	require.Equal(t, "options.enabled_tools", last.field)
}

func TestProviderStudioFullScreenClickableTabs(t *testing.T) {
	t.Parallel()
	_, ws := newSettingsTestDialog(t, SettingsTabGeneral)
	theme := styles.ThemeForProvider("")
	studio := NewProviderStudio(&common.Common{Workspace: ws, Styles: &theme}, false)
	require.True(t, studio.FullScreen())

	scr := termbuf.NewScreenBuffer(140, 40)
	studio.Draw(scr, termbuf.Rect(0, 0, 140, 40))
	require.Len(t, studio.tabSpans, len(studioTabLabels))

	target := studio.tabSpans[int(studioTabQuickSetup)]
	require.True(t, studio.PointerAt(target.Min.X, target.Min.Y))
	studio.HandleMsg(tuiloop.MouseClickMsg{X: target.Min.X, Y: target.Min.Y, Button: termbuf.MouseLeft})
	require.Equal(t, studioTabQuickSetup, studio.tab)
}

func TestSettingsStartupActivePillAndMouseRows(t *testing.T) {
	t.Parallel()
	dlg, ws := newSettingsTestDialog(t, SettingsTabTools)
	scr := termbuf.NewScreenBuffer(140, 40)
	dlg.Draw(scr, termbuf.Rect(0, 0, 140, 40))
	require.Len(t, dlg.toolsModeSpans, 3)

	// Switch to 3rd pill (Startup Active) and verify 'a' sets ["*"] and 'r' resets to baseline.
	st := dlg.toolsModeSpans[2]
	dlg.HandleMsg(tuiloop.MouseClickMsg{X: st.Min.X, Y: st.Min.Y, Button: termbuf.MouseLeft})
	require.Equal(t, toolPolicyStartup, dlg.toolsMode)
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: 'a', Text: "a"})
	w := ws.writes[len(ws.writes)-1]
	require.Equal(t, "options.default_active_tools", w.field)
	require.Equal(t, []string{"*"}, w.value)
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: 'r', Text: "r"})
	w = ws.writes[len(ws.writes)-1]
	require.Equal(t, "options.default_active_tools", w.field)
	require.Equal(t, []string{}, w.value)

	// Click row 0 on General tab to toggle delivery mode.
	dlg.HandleMsg(tuiloop.KeyPressMsg{Code: '1', Text: "1"})
	dlg.Draw(scr, termbuf.Rect(0, 0, 140, 40))
	require.NotEmpty(t, dlg.bodyRowSpans)
	r0 := dlg.bodyRowSpans[0]
	require.True(t, dlg.PointerAt(r0.rect.Min.X, r0.rect.Min.Y))
	act := dlg.HandleMsg(tuiloop.MouseClickMsg{X: r0.rect.Min.X, Y: r0.rect.Min.Y, Button: termbuf.MouseLeft})
	syncAct, ok := act.(ActionSettingsSyncUI)
	require.True(t, ok)
	require.Equal(t, "steer", syncAct.DeliveryMode)
}
