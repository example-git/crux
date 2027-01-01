package model

import (
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/ui/chat"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/stretchr/testify/require"
)

func TestChatTranscriptSearchMatchesAndCycles(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.dialog = dialog.NewOverlay()
	ui.keyMap = DefaultKeyMap()
	ui.state = uiChat
	ui.focus = uiFocusMain
	ui.chat.SetSize(80, 20)
	msg1 := &message.Message{
		ID:    "m1",
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "alpha target one"}},
	}
	msg2 := &message.Message{
		ID:    "m2",
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "beta target two"}},
	}
	msg3 := &message.Message{
		ID:    "m3",
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: "gamma target three"}},
	}
	ui.chat.SetMessages(
		chat.NewUserMessageItem(ui.com.Styles, msg1, nil),
		chat.NewAssistantMessageItem(ui.com.Styles, msg2),
		chat.NewAssistantMessageItem(ui.com.Styles, msg3),
	)

	// Opening search from the bottom anchors near the bottom (m3), not message #1 (m1).
	ui.openChatSearch()
	require.True(t, ui.chatSearchActive)
	for _, r := range "target" {
		ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: r, Text: string(r)})
		require.Empty(t, ui.chatSearchQuery)
		require.Empty(t, ui.chatSearchMatches)
	}
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	require.False(t, ui.chatSearchActive)
	require.Len(t, ui.chatSearchMatches, 3)
	ui.openChatSearch()
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyBackspace})
	require.Empty(t, ui.chatSearchMatches)
	require.Empty(t, ui.chat.searchMatchesByItem)
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 't', Text: "t"})
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyDown})
	require.Len(t, ui.chatSearchMatches, 3)
	require.Equal(t, 2, ui.chatSearchIdx)
	require.Equal(t, "m3", ui.chat.SelectedMessageID())

	// While typing in `/` search input, ^n (ctrl+n) wraps forward to m1 without mutating input or opening a new session.
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', Mod: tuiloop.ModCtrl})
	require.True(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchInput.Value())
	require.Equal(t, 0, ui.chatSearchIdx)
	require.Equal(t, "m1", ui.chat.SelectedMessageID())
	require.False(t, ui.dialog.HasDialogs())

	// While typing in `/` search input, ^N (ctrl+shift+n) steps backward to m3 without mutating input.
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Mod: tuiloop.ModCtrl | tuiloop.ModShift})
	require.True(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchInput.Value())
	require.Equal(t, 2, ui.chatSearchIdx)
	require.Equal(t, "m3", ui.chat.SelectedMessageID())

	// Stepping backward with ^p (legacy fallback) steps to m2 without opening Commands dialog.
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'p', Mod: tuiloop.ModCtrl})
	require.True(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchInput.Value())
	require.Equal(t, 1, ui.chatSearchIdx)
	require.Equal(t, "m2", ui.chat.SelectedMessageID())
	require.False(t, ui.dialog.HasDialogs())

	// Search bar hint advertises ^n/^N navigation while active.
	searchBarScr := termbuf.NewScreenBuffer(80, 1)
	ui.drawChatSearchBar(searchBarScr, searchBarScr.Bounds())
	require.Contains(t, ansi.Strip(searchBarScr.Render()), "^n/^N")

	// Pressing Enter locks the query; ^n/^N and n/N continue navigating matches.
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	require.False(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchQuery)

	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', Mod: tuiloop.ModCtrl})
	require.Equal(t, 2, ui.chatSearchIdx)
	require.Equal(t, "m3", ui.chat.SelectedMessageID())

	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Mod: tuiloop.ModCtrl | tuiloop.ModShift})
	require.Equal(t, 1, ui.chatSearchIdx)
	require.Equal(t, "m2", ui.chat.SelectedMessageID())

	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', Text: "n"})
	require.Equal(t, 2, ui.chatSearchIdx)
	require.Equal(t, "m3", ui.chat.SelectedMessageID())

	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Text: "N", Mod: tuiloop.ModShift})
	require.Equal(t, 1, ui.chatSearchIdx)
	require.Equal(t, "m2", ui.chat.SelectedMessageID())

	// Pressing Esc clears the search state.
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})
	require.False(t, ui.chatSearchActive)
	require.Empty(t, ui.chatSearchQuery)
	require.Empty(t, ui.chatSearchMatches)
}

func TestChatTranscriptSearchScrollsWithinTallMessageAndExpandsCollapsedTool(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.dialog = dialog.NewOverlay()
	ui.keyMap = DefaultKeyMap()
	ui.state = uiChat
	ui.focus = uiFocusEditor
	ui.chat.SetSize(80, 12)

	var tallLines []string
	tallLines = append(tallLines, "needle-top at line zero")
	for i := range 45 {
		tallLines = append(tallLines, fmt.Sprintf("filler line %d", i))
	}
	tallLines = append(tallLines, "needle-bottom near the end")
	tallMsg := &message.Message{
		ID:    "tall-1",
		Role:  message.Assistant,
		Parts: []message.ContentPart{message.TextContent{Text: strings.Join(tallLines, "\n\n")}},
	}

	// Build a collapsed Bash tool item whose hidden lines contain "hidden-needle".
	var bashLines []string
	for i := range 30 {
		bashLines = append(bashLines, fmt.Sprintf("stdout line %d", i))
	}
	bashLines = append(bashLines, "secret hidden-needle output")
	toolItem := chat.NewToolMessageItem(
		ui.com.Styles,
		"asst-2",
		message.ToolCall{ID: "tc-1", Name: tools.BashToolName, Input: `{"command":"echo test"}`, Finished: true},
		&message.ToolResult{ToolCallID: "tc-1", Content: strings.Join(bashLines, "\n")},
		false,
		"/workspace",
	)

	ui.chat.SetMessages(
		chat.NewAssistantMessageItem(ui.com.Styles, tallMsg),
		toolItem,
	)

	finishSearch := func(cmd tuiloop.Cmd) {
		for ui.pendingSearch != nil {
			require.NotNil(t, cmd)
			cmd = ui.acceptTranscriptBatch(cmd().(transcriptBatch))
		}
	}
	ui.chat.excludeToolsFromSearch = true
	finishSearch(ui.updateChatSearch("hidden-needle"))
	require.Empty(t, ui.chatSearchMatches)
	require.False(t, toolItem.(chat.SearchExpandable).IsExpanded())
	finishSearch(ui.updateChatSearch("needle"))
	require.NotEmpty(t, ui.chatSearchMatches)
	for _, match := range ui.chatSearchMatches {
		require.Equal(t, 0, match.ItemIdx)
	}
	ui.chat.excludeToolsFromSearch = false

	// Trigger search straight from the editor using /find hidden-needle -> auto-expands tool card!
	finishSearch(ui.openChatSearchFromEditor("hidden-needle"))
	require.Equal(t, uiFocusMain, ui.focus)
	require.Len(t, ui.chatSearchMatches, 1)
	exp, ok := toolItem.(chat.SearchExpandable)
	require.True(t, ok)
	require.True(t, exp.IsExpanded(), "jumping to a match inside a collapsed tool card must auto-expand it")

	// Searching for "needle" inside the tall assistant message scrolls between top and bottom lines.
	ui.openChatSearch()
	finishSearch(ui.updateChatSearch("needle"))
	require.GreaterOrEqual(t, len(ui.chatSearchMatches), 2)
	ui.focusChatSearchMatch(0)
	topOffset := ui.chat.list.Offset()
	ui.focusChatSearchMatch(1)
	bottomOffset := ui.chat.list.Offset()
	require.Greater(t, bottomOffset, topOffset, "stepping between matches inside a tall message must scroll the viewport")
}

func TestSubagentBreadcrumbRendering(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.session = &session.Session{ID: "child-1", Title: "Parser Audit"}
	ui.parentSessionStack = []sessionBreadcrumb{{sessionID: "parent-1", title: "Main Refactor"}}

	scr := termbuf.NewScreenBuffer(80, 1)
	ui.drawSubagentBreadcrumbBar(scr, scr.Bounds())
	rendered := ansi.Strip(scr.Render())
	require.Contains(t, rendered, "MAIN REFACTOR")
	require.Contains(t, rendered, headerDiag)
	require.Contains(t, rendered, "PARSER AUDIT")
}

func sameColor(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

func collectCellsWithBg(scr termbuf.ScreenBuffer, bg color.Color) []string {
	var runs []string
	for y := range scr.Height() {
		var cur strings.Builder
		for x := range scr.Width() {
			c := scr.CellAt(x, y)
			if c != nil && sameColor(c.Style.Bg, bg) {
				cur.WriteString(c.Content)
			} else if cur.Len() > 0 {
				runs = append(runs, cur.String())
				cur.Reset()
			}
		}
		if cur.Len() > 0 {
			runs = append(runs, cur.String())
		}
	}
	return runs
}

func TestChatTranscriptSearchRendersVisibleHighlightCellsAfterMouseClick(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.dialog = dialog.NewOverlay()
	ui.keyMap = DefaultKeyMap()
	ui.state = uiChat
	ui.focus = uiFocusMain
	ui.chat.SetSize(80, 20)

	now := time.Now().Unix()
	msg1 := &message.Message{
		ID:    "u1",
		Role:  message.User,
		Parts: []message.ContentPart{message.TextContent{Text: "first target word"}},
	}
	msg2 := &message.Message{
		ID:   "a1",
		Role: message.Assistant,
		Parts: []message.ContentPart{
			message.TextContent{Text: "    indented target line"},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: now},
		},
	}
	msg3 := &message.Message{
		ID:       "a2",
		Role:     message.Assistant,
		Provider: "target-provider",
		Model:    "demo",
		Parts: []message.ContentPart{
			message.TextContent{Text: "last target match"},
			message.Finish{Reason: message.FinishReasonEndTurn, Time: now + 2},
		},
	}
	cfg := &config.Config{Providers: csync.NewMap[string, config.ProviderConfig]()}
	ui.chat.SetMessages(
		chat.NewUserMessageItem(ui.com.Styles, msg1, nil),
		chat.NewAssistantMessageItem(ui.com.Styles, msg2),
		chat.NewAssistantMessageItem(ui.com.Styles, msg3),
		chat.NewAssistantInfoItem(ui.com.Styles, msg3, cfg, time.Unix(now, 0)),
	)

	draw := func() termbuf.ScreenBuffer {
		scr := termbuf.NewScreenBuffer(80, 20)
		scr.Method = ansi.GraphemeWidth
		ui.chat.Draw(scr, scr.Bounds())
		return scr
	}

	// Render once, then simulate a point click + mouse-up in the chat pane
	// (e.g. clicking to focus chat or expand an item). Previously this left
	// mouseDownItem >= 0 and suppressed all transcript search highlights.
	_ = draw()
	ui.chat.HandleMouseDown(4, 0)
	ui.chat.HandleMouseUp(4, 0)
	require.False(t, ui.chat.HasHighlight())

	// Open `/` search and type incrementally ("t", "ta", "target").
	ui.openChatSearch()
	for _, partial := range []string{"t", "ta", "target"} {
		ui.chatSearchInput.SetValue(partial)
		ui.updateChatSearch(partial)
	}
	require.Len(t, ui.chatSearchMatches, 4)

	activeBg := ui.com.Styles.SearchMatchActive.GetBackground()
	passiveBg := ui.com.Styles.SearchMatch.GetBackground()

	scr := draw()
	activeRuns := collectCellsWithBg(scr, activeBg)
	passiveRuns := collectCellsWithBg(scr, passiveBg)
	require.Equal(t, []string{"target"}, activeRuns, "active match cells must be highlighted with SearchMatchActive background")
	require.Equal(t, []string{"target", "target", "target"}, passiveRuns, "all other visible matches (including indented line and AssistantInfoItem) must be highlighted with SearchMatch background")

	// Step with ^n and ^N: active highlight must move cleanly and remain exactly "target".
	firstActiveIdx := ui.chatSearchIdx
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', Mod: tuiloop.ModCtrl})
	require.NotEqual(t, firstActiveIdx, ui.chatSearchIdx)
	scr = draw()
	require.Equal(t, []string{"target"}, collectCellsWithBg(scr, activeBg))
	require.Equal(t, []string{"target", "target", "target"}, collectCellsWithBg(scr, passiveBg))

	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Mod: tuiloop.ModCtrl | tuiloop.ModShift})
	require.Equal(t, firstActiveIdx, ui.chatSearchIdx)
	scr = draw()
	require.Equal(t, []string{"target"}, collectCellsWithBg(scr, activeBg))
	require.Equal(t, []string{"target", "target", "target"}, collectCellsWithBg(scr, passiveBg))

	// Pressing Esc clears all search highlight cells.
	ui.handleKeyPressMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})
	scr = draw()
	require.Empty(t, collectCellsWithBg(scr, activeBg))
	require.Empty(t, collectCellsWithBg(scr, passiveBg))
}
