package model

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/ui/chat"
	"github.com/stretchr/testify/require"
)

func TestChatTranscriptSearchMatchesAndCycles(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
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
	ui.chat.SetMessages(
		chat.NewUserMessageItem(ui.com.Styles, msg1, nil),
		chat.NewAssistantMessageItem(ui.com.Styles, msg2),
	)

	ui.openChatSearch()
	require.True(t, ui.chatSearchActive)
	ui.updateChatSearch("target")
	require.Len(t, ui.chatSearchMatches, 2)
	require.Equal(t, 0, ui.chatSearchMatches[0].itemIdx)
	require.Equal(t, 1, ui.chatSearchMatches[1].itemIdx)

	ui.stepChatSearch(1)
	require.Equal(t, 1, ui.chatSearchIdx)
	require.Equal(t, "m2", ui.chat.SelectedMessageID())

	ui.stepChatSearch(-1)
	require.Equal(t, 0, ui.chatSearchIdx)
	require.Equal(t, "m1", ui.chat.SelectedMessageID())

	ui.clearChatSearch()
	require.False(t, ui.chatSearchActive)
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
