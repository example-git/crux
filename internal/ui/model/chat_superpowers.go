package model

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/ui/chat"
	"github.com/example-git/crux/internal/ui/util"
)

type sessionBreadcrumb struct {
	sessionID string
	title     string
}

type branchSessionMsg struct {
	session session.Session
	err     error
}

func parseTranscriptSearchCommand(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"/find", "/search"} {
		if lower == prefix {
			return "", true
		}
		if strings.HasPrefix(lower, prefix+" ") {
			return strings.TrimSpace(trimmed[len(prefix):]), true
		}
	}
	return "", false
}

func (m *UI) openChatSearch() {
	if m.chatSearchInput.Prompt == "" {
		ti := textinput.New()
		ti.Prompt = "/ "
		ti.Placeholder = "Search transcript..."
		ti.SetStyles(m.com.Styles.TextInput)
		m.chatSearchInput = ti
	}
	m.chatSearchAnchorItem, m.chatSearchAnchorLine = m.chat.ViewportBottomAnchor()
	m.chatSearchActive = true
	m.chatSearchInput.SetValue(m.chatSearchQuery)
	m.chatSearchInput.CursorEnd()
	m.chatSearchInput.Focus()
}

func (m *UI) openChatSearchFromEditor(query string) tuiloop.Cmd {
	if m.state != uiChat && !m.hasSession() {
		return util.ReportInfo("Start or open a session to search the transcript")
	}
	m.setState(uiChat, uiFocusMain)
	m.textarea.Blur()
	m.chat.Focus()
	m.openChatSearch()
	trimmed := strings.TrimSpace(query)
	if trimmed != "" {
		m.chatSearchInput.SetValue(trimmed)
		m.chatSearchInput.CursorEnd()
		m.chatSearchActive = false
		m.chatSearchInput.Blur()
		return m.updateChatSearch(trimmed)
	}
	return nil
}

func (m *UI) clearChatSearch() {
	m.chatSearchActive = false
	m.chatSearchQuery = ""
	m.chatSearchMatches = nil
	m.chatSearchIdx = 0
	m.chatSearchInput.SetValue("")
	m.chatSearchInput.Blur()
	m.chat.ClearSearchMatch()
}

func nearestSearchMatchIndex(matches []chatSearchMatch, anchorItem, anchorLine int) int {
	if len(matches) == 0 {
		return 0
	}
	chosen := -1
	for i, match := range matches {
		if match.itemIdx < anchorItem || (match.itemIdx == anchorItem && match.startLine <= anchorLine) {
			chosen = i
		}
	}
	if chosen < 0 {
		return len(matches) - 1
	}
	return chosen
}

func (m *UI) updateChatSearch(query string) tuiloop.Cmd {
	m.chatSearchQuery = query
	m.chatSearchMatches = m.chat.SearchMatches(query)
	if len(m.chatSearchMatches) == 0 {
		m.chatSearchIdx = 0
		m.chat.ClearSearchMatch()
		return nil
	}
	m.chatSearchIdx = nearestSearchMatchIndex(m.chatSearchMatches, m.chatSearchAnchorItem, m.chatSearchAnchorLine)
	return m.focusChatSearchMatch(m.chatSearchIdx)
}

func (m *UI) stepChatSearch(delta int) tuiloop.Cmd {
	if len(m.chatSearchMatches) == 0 {
		return nil
	}
	n := len(m.chatSearchMatches)
	m.chatSearchIdx = (m.chatSearchIdx + delta%n + n) % n
	return m.focusChatSearchMatch(m.chatSearchIdx)
}

func (m *UI) focusChatSearchMatch(index int) tuiloop.Cmd {
	if index < 0 || index >= len(m.chatSearchMatches) {
		return nil
	}
	match := m.chatSearchMatches[index]
	if match.needsExpand && m.chat.ExpandItemForSearch(match.itemIdx) {
		targetItem := match.itemIdx
		targetOcc := match.occurrenceInItem
		m.chatSearchMatches = m.chat.SearchMatches(m.chatSearchQuery)
		if len(m.chatSearchMatches) == 0 {
			m.chatSearchIdx = 0
			m.chat.ClearSearchMatch()
			return nil
		}
		found := -1
		for i, candidate := range m.chatSearchMatches {
			if candidate.itemIdx == targetItem && candidate.occurrenceInItem == targetOcc {
				found = i
				break
			}
		}
		if found >= 0 {
			index = found
		} else if index >= len(m.chatSearchMatches) {
			index = len(m.chatSearchMatches) - 1
		}
		m.chatSearchIdx = index
		match = m.chatSearchMatches[index]
	}
	m.chat.SetSearchMatches(m.chatSearchMatches, index)
	m.chat.SetSelected(match.itemIdx)
	return m.chat.ScrollToItemLineAndAnimate(match.itemIdx, match.startLine)
}

func isChatSearchNextKey(msg tuiloop.KeyPressMsg, inputFocused bool) bool {
	switch msg.String() {
	case "ctrl+n":
		return true
	case "down":
		return inputFocused
	case "n":
		return !inputFocused
	default:
		return false
	}
}

func isChatSearchPrevKey(msg tuiloop.KeyPressMsg, inputFocused bool) bool {
	if msg.Mod.Contains(tuiloop.ModCtrl|tuiloop.ModShift) && (unicode.ToLower(msg.Code) == 'n' || unicode.ToLower(msg.BaseCode) == 'n') {
		return true
	}
	switch msg.String() {
	case "ctrl+shift+n", "ctrl+shift+N", "ctrl+N", "ctrl+p", "alt+n":
		return true
	case "up":
		return inputFocused
	case "N":
		return !inputFocused
	default:
		return false
	}
}

func (m *UI) drawChatSearchBar(scr termbuf.Screen, area termbuf.Rectangle) {
	if area.Dx() < 4 || area.Dy() < 1 {
		return
	}
	t := m.com.Styles
	var status string
	switch {
	case strings.TrimSpace(m.chatSearchQuery) == "":
		status = "type to search · esc cancel"
	case len(m.chatSearchMatches) == 0:
		status = "no matches · esc clear"
	case m.chatSearchActive:
		status = fmt.Sprintf("%d/%d · ^n/^N next/prev · enter lock · esc clear", m.chatSearchIdx+1, len(m.chatSearchMatches))
	default:
		status = fmt.Sprintf("%d/%d · ^n/^N or n/N next/prev · esc clear", m.chatSearchIdx+1, len(m.chatSearchMatches))
	}
	left := "/ " + m.chatSearchQuery
	if m.chatSearchActive {
		left = m.chatSearchInput.View()
	}
	rightStyled := t.Resource.AdditionalText.Render(status)
	availLeft := max(1, area.Dx()-termstyle.Width(rightStyled)-3)
	left = ansi.Truncate(left, availLeft, "…")
	gap := max(1, area.Dx()-termstyle.Width(left)-termstyle.Width(rightStyled)-2)
	bar := termstyle.NewStyle().
		Background(t.PanelBackground).
		Width(area.Dx()).
		Render(" " + left + strings.Repeat(" ", gap) + rightStyled + " ")
	termbuf.NewStyledString(bar).Draw(scr, area)
}

func (m *UI) branchFromSelectedTurn() tuiloop.Cmd {
	if !m.hasSession() {
		return nil
	}
	if m.isAgentBusy() {
		return util.ReportWarn("Agent is busy, please wait before branching...")
	}
	msgID := m.chat.SelectedMessageID()
	if msgID == "" {
		return util.ReportInfo("Select a message to branch from")
	}
	ws := m.com.Workspace
	sessionID := m.session.ID
	return func() tuiloop.Msg {
		forked, err := ws.BranchSession(context.Background(), sessionID, msgID)
		return branchSessionMsg{session: forked, err: err}
	}
}

func (m *UI) drillIntoSubagent(agentItem *chat.AgentToolMessageItem) tuiloop.Cmd {
	if !m.hasSession() || agentItem == nil {
		return nil
	}
	childID := agentItem.ChildSessionID(m.com.Workspace.CreateAgentToolSessionID)
	if childID == "" || childID == m.session.ID {
		return nil
	}
	parentTitle := cmp.Or(strings.TrimSpace(m.session.Title), "PARENT")
	m.parentSessionStack = append(m.parentSessionStack, sessionBreadcrumb{
		sessionID: m.session.ID,
		title:     parentTitle,
	})
	m.clearChatSearch()
	return m.loadSession(childID)
}

func (m *UI) popSubagentDrillIn() tuiloop.Cmd {
	if len(m.parentSessionStack) == 0 {
		return nil
	}
	parent := m.parentSessionStack[len(m.parentSessionStack)-1]
	m.parentSessionStack = m.parentSessionStack[:len(m.parentSessionStack)-1]
	m.clearChatSearch()
	return m.loadSession(parent.sessionID)
}

func (m *UI) drawSubagentBreadcrumbBar(scr termbuf.Screen, area termbuf.Rectangle) {
	if area.Dx() < 4 || area.Dy() < 1 || len(m.parentSessionStack) == 0 {
		return
	}
	t := m.com.Styles
	parent := strings.ToUpper(m.parentSessionStack[len(m.parentSessionStack)-1].title)
	child := "SUBAGENT"
	if m.session != nil && strings.TrimSpace(m.session.Title) != "" {
		child = strings.ToUpper(strings.TrimSpace(m.session.Title))
	}
	crumb := fmt.Sprintf(" %s %s %s ", ansi.Truncate(parent, 24, "…"), headerDiag, ansi.Truncate(child, 24, "…"))
	hint := t.Resource.AdditionalText.Render("esc/backspace return ")
	left := t.Header.Percentage.Bold(true).Render(crumb)
	gap := max(1, area.Dx()-termstyle.Width(left)-termstyle.Width(hint))
	bar := termstyle.NewStyle().
		Background(t.PanelBackground).
		Width(area.Dx()).
		Render(left + strings.Repeat(" ", gap) + hint)
	termbuf.NewStyledString(bar).Draw(scr, area)
}
