package model

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/example-git/crux/foundation/ansi"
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
	m.chatSearchInput.SetValue("")
	m.chatSearchInput.Blur()
	m.clearChatSearchResults()
}

func (m *UI) clearChatSearchResults() {
	m.pendingSearch = nil
	m.chatSearchQuery = ""
	m.chatSearchMatches = nil
	m.chatSearchIdx = 0
	m.chat.ClearSearchMatch()
}

func nearestSearchMatchIndex(matches []chatSearchMatch, anchorItem, anchorLine int) int {
	if len(matches) == 0 {
		return 0
	}
	chosen := -1
	for i, match := range matches {
		if match.ItemIdx < anchorItem || (match.ItemIdx == anchorItem && match.Line <= anchorLine) {
			chosen = i
		}
	}
	if chosen < 0 {
		return len(matches) - 1
	}
	return chosen
}

func (m *UI) updateChatSearch(query string) tuiloop.Cmd {
	m.clearChatSearchResults()
	m.chatSearchQuery = query
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	c := m.chat
	n := c.list.Len()
	if len(c.searchIndex) < n {
		c.searchIndex = append(c.searchIndex, make([]searchEntry, n-len(c.searchIndex))...)
	}
	m.pendingSearch = &transcriptSearch{epoch: c.searchEpoch, width: c.searchWidth(), limit: n, query: q}
	return m.continueTranscriptSearch()
}

func (m *UI) stepChatSearch(delta int) tuiloop.Cmd {
	if m.chatSearchActive && m.chatSearchInput.Value() != m.chatSearchQuery {
		return m.updateChatSearch(m.chatSearchInput.Value())
	}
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
	if match.NeedsExpand && m.chat.ExpandItemForSearch(match.ItemIdx) {
		// The expanded render already supplied the match coordinates.
		first := index
		for first > 0 && m.chatSearchMatches[first-1].ItemIdx == match.ItemIdx {
			first--
		}
		for i := first; i < len(m.chatSearchMatches) && m.chatSearchMatches[i].ItemIdx == match.ItemIdx; i++ {
			m.chatSearchMatches[i].NeedsExpand = false
		}
	}
	m.chat.SetSearchMatches(m.chatSearchMatches, index)
	m.chat.SetSelected(match.ItemIdx)
	return m.chat.ScrollToItemLineAndAnimate(match.ItemIdx, match.Line)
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
		status = "enter search · esc cancel"
	case m.pendingSearch != nil:
		status = fmt.Sprintf("searching %d/%d · esc cancel", m.pendingSearch.next, m.pendingSearch.limit)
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
	scope := "tools on"
	if m.chat.excludeToolsFromSearch {
		scope = "tools off"
	}
	for _, hint := range []string{scope + " · Global Settings → Preferences", scope + " · Settings", scope} {
		if ansi.StringWidth(status)+ansi.StringWidth(hint)+max(14, ansi.StringWidth(m.chatSearchQuery)+2)+6 <= area.Dx() {
			status += " · " + hint
			break
		}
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
