package model

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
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

	ui.openChatSearch()
	require.True(t, ui.chatSearchActive)
	ui.chatSearchInput.SetValue("target")
	ui.updateChatSearch("target")
	require.Len(t, ui.chatSearchMatches, 3)
	require.Equal(t, 0, ui.chatSearchMatches[0].itemIdx)
	require.Equal(t, 1, ui.chatSearchMatches[1].itemIdx)
	require.Equal(t, 2, ui.chatSearchMatches[2].itemIdx)

	// While typing in `/` search input, ^n (ctrl+n) steps forward without mutating input or opening a new session.
	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	require.True(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchInput.Value())
	require.Equal(t, 1, ui.chatSearchIdx)
	require.Equal(t, "m2", ui.chat.SelectedMessageID())
	require.False(t, ui.dialog.HasDialogs())

	// While typing in `/` search input, ^N (ctrl+shift+n) steps backward without mutating input.
	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Mod: tea.ModCtrl | tea.ModShift})
	require.True(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchInput.Value())
	require.Equal(t, 0, ui.chatSearchIdx)
	require.Equal(t, "m1", ui.chat.SelectedMessageID())

	// Wrapping backward with ^p (legacy fallback for terminals without CSI-u) also steps cleanly without opening Commands dialog.
	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	require.True(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchInput.Value())
	require.Equal(t, 2, ui.chatSearchIdx)
	require.Equal(t, "m3", ui.chat.SelectedMessageID())
	require.False(t, ui.dialog.HasDialogs())

	// Search bar hint advertises ^n/^N navigation while active.
	searchBarScr := uv.NewScreenBuffer(80, 1)
	ui.drawChatSearchBar(searchBarScr, searchBarScr.Bounds())
	require.Contains(t, ansi.Strip(searchBarScr.Render()), "^n/^N")

	// Pressing Enter locks the query; ^n/^N and n/N continue navigating matches.
	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	require.False(t, ui.chatSearchActive)
	require.Equal(t, "target", ui.chatSearchQuery)

	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	require.Equal(t, 0, ui.chatSearchIdx)
	require.Equal(t, "m1", ui.chat.SelectedMessageID())

	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Mod: tea.ModCtrl | tea.ModShift})
	require.Equal(t, 2, ui.chatSearchIdx)
	require.Equal(t, "m3", ui.chat.SelectedMessageID())

	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: 'n', Text: "n"})
	require.Equal(t, 0, ui.chatSearchIdx)
	require.Equal(t, "m1", ui.chat.SelectedMessageID())

	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Text: "N", Mod: tea.ModShift})
	require.Equal(t, 2, ui.chatSearchIdx)
	require.Equal(t, "m3", ui.chat.SelectedMessageID())

	// Pressing Esc clears the search state.
	ui.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEscape})
	require.False(t, ui.chatSearchActive)
	require.Empty(t, ui.chatSearchQuery)
	require.Empty(t, ui.chatSearchMatches)
}

func TestSubagentBreadcrumbRendering(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.session = &session.Session{ID: "child-1", Title: "Parser Audit"}
	ui.parentSessionStack = []sessionBreadcrumb{{sessionID: "parent-1", title: "Main Refactor"}}

	scr := uv.NewScreenBuffer(80, 1)
	ui.drawSubagentBreadcrumbBar(scr, scr.Bounds())
	rendered := ansi.Strip(scr.Render())
	require.Contains(t, rendered, "MAIN REFACTOR")
	require.Contains(t, rendered, headerDiag)
	require.Contains(t, rendered, "PARSER AUDIT")
}
