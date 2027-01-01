package dialog

import (
	"context"
	"encoding/json"
	"image"
	"strings"
	"time"
	"unicode"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/ui/common"
)

const WorkspaceSettingsID = "workspace_settings"

type workspaceMenu struct {
	initialEditor        string
	sessionID            string
	privacy              *PathTranslation
	sections             []config.SettingsSection
	section, row, scroll int
	busy                 bool
	index                *CodebaseIndex
	mcp                  *MCPServers
	policies             map[string]config.SettingOption
	pending              tuiloop.Cmd
}

func (m *workspaceMenu) capturing() bool {
	return m != nil && (m.busy || m.editor() == "mcp" && m.mcp.mode == mcpServersFormMode || m.editor() == "session-privacy" && (m.privacy.browser != nil || m.privacy.editing >= 0))
}

func (m *workspaceMenu) editor() string {
	if m == nil || m.section >= len(m.sections) {
		return ""
	}
	return m.sections[m.section].Editor
}

func (s *Settings) queueToolChange(key string, list []string, reset bool) {
	m, ws := s.menu, s.com.Workspace
	o := m.policies[key]
	if !o.Editable || m.busy || (reset && !o.Overridden) {
		return
	}
	m.pending = s.loadMenu(func() error {
		if reset {
			return ws.RemoveConfigField(config.ScopeWorkspace, key)
		}
		return ws.SetConfigField(config.ScopeWorkspace, key, list)
	})
}

func (s *Settings) selectSection(n int) Action {
	m := s.menu
	m.section, m.row, m.scroll = n, 0, 0
	s.hoveredBodyRow = -1
	s.toolsFiltering = false
	s.input.Blur()
	s.bodyRowSpans = nil
	s.errMsg = ""
	switch m.editor() {
	case "session-privacy":
		if m.privacy == nil {
			var cmd tuiloop.Cmd
			m.privacy, cmd = NewPathTranslation(s.com, m.sessionID)
			if cmd != nil {
				return ActionCmd{Cmd: cmd}
			}
		}
	case "codebase-index":
		var cmd tuiloop.Cmd
		if m.index == nil {
			m.index, cmd = NewCodebaseIndex(s.com)
			m.index.busy = true
		}
		m.index.fields = make(map[string]bool)
		for _, field := range m.sections[n].Options {
			m.index.fields[field.Key] = field.Editable
		}
		if cmd != nil {
			return ActionCmd{Cmd: cmd}
		}
	case "mcp":
		if m.mcp == nil {
			var cmd tuiloop.Cmd
			m.mcp, cmd = NewMCPServers(s.com)
			return ActionCmd{Cmd: cmd}
		}
	}
	return nil
}

type menuLoaded struct {
	target *Settings
	doc    config.SettingsDocument
	err    error
}

func (s *Settings) FocusIndex() Action { return s.FocusEditor("codebase-index") }

func (s *Settings) FocusEditor(editor string) Action {
	s.nav.sidebar = false
	m := s.menu
	if m == nil {
		return nil
	}
	if len(m.sections) == 0 {
		m.initialEditor = editor
		return nil
	}
	for i, section := range m.sections {
		if section.Editor == editor {
			return s.selectSection(i)
		}
	}
	s.errMsg = editor + " is unavailable in this workspace"
	return nil
}

func (s *Settings) SetWorkspaceSession(id string) {
	if s.menu.sessionID != id {
		s.menu.sessionID = id
		s.menu.privacy = nil
	}
}

func NewWorkspaceSettings(com *common.Common) *Settings {
	s := newSettingsShell(com, SettingsTabGeneral, com.Config())
	s.menu = &workspaceMenu{}
	s.toolsScope = config.ScopeWorkspace
	s.toolsHoveredRow = -1
	s.input.CharLimit = 0
	s.km.Tab = key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab", "category"))
	s.km.Refresh = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reset"))
	return s
}

func (s *Settings) loadMenu(change func() error) tuiloop.Cmd {
	ws := s.com.Workspace
	load := ws.SettingsMenu
	if s.menu != nil {
		s.menu.busy = true
	} else if local, ok := ws.(interface {
		GlobalSettings(context.Context) (config.SettingsDocument, error)
	}); ok {
		load = local.GlobalSettings
	}
	s.errMsg = ""
	return func() tuiloop.Msg {
		result := menuLoaded{target: s}
		if change != nil {
			if err := change(); err != nil {
				result.err = err
				return result
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		result.doc, result.err = load(ctx)
		return result
	}
}

func (s *Settings) installMenu(msg menuLoaded) Action {
	if msg.target != s {
		return nil
	}
	m := s.menu
	if m != nil {
		m.busy = false
	}
	if msg.err != nil {
		s.errMsg = msg.err.Error()
		return nil
	}
	if m == nil {
		s.loadingPreferences = false
		s.setPreferences(msg.doc.Global.Config())
		s.toolsScope = config.ScopeGlobal
		s.globalAllowedTools = msg.doc.Global.EnabledTools
		s.globalBlockedTools = msg.doc.Global.BlockedTools
		s.globalDefaultActiveTools = msg.doc.Global.DefaultActiveTools
		s.syncMergedToolPreviews()
		s.rebuildToolRows()
		return ActionCmd{Cmd: s.loadDashboard()}
	}
	previous, row := "", m.row
	if len(m.sections) > 0 {
		previous = m.sections[m.section].ID
	}
	m.sections = nil
	m.policies = make(map[string]config.SettingOption)
	s.toolsGroupSpecs, s.toolsBuiltinSpecs = msg.doc.Tools.Groups, msg.doc.Tools.Builtins
	s.toolsMCPServers, s.toolsBaseline = msg.doc.Tools.MCPServers, msg.doc.Tools.DefaultBaseline
	s.wsAllowedTools, s.wsBlockedTools, s.wsDefaultActiveTools = nil, nil, nil
	selected := 0
	for _, section := range msg.doc.Sections {
		if len(section.Options) == 0 {
			continue
		}
		switch section.Editor {
		case "tool-policy":
			for _, o := range section.Options {
				var values []string
				if o.Type != "list" || json.Unmarshal(o.Value, &values) != nil {
					continue
				}
				m.policies[o.Key] = o
				switch o.Key {
				case "options.enabled_tools":
					s.wsAllowedTools = values
				case "options.blocked_tools":
					s.wsBlockedTools = values
				case "options.default_active_tools":
					s.wsDefaultActiveTools = values
				}
			}
		case "session-privacy":
			if section.Options[0].Key != "session_privacy" || !section.Options[0].Editable {
				continue
			}
		case "mcp":
			if !section.Options[0].Editable {
				continue
			}
		case "codebase-index", "":
		default:
			continue
		}
		if section.ID == previous {
			selected = len(m.sections)
		}
		m.sections = append(m.sections, section)
	}
	s.syncMergedToolPreviews()
	s.rebuildToolRows()
	if len(m.sections) == 0 {
		s.errMsg = "No workspace settings available"
		return nil
	}
	if editor := m.initialEditor; editor != "" {
		m.initialEditor = ""
		for i, section := range m.sections {
			if section.Editor == editor {
				return s.selectSection(i)
			}
		}
		act := s.selectSection(selected)
		s.errMsg = editor + " is unavailable in this workspace"
		return act
	}
	act := s.selectSection(selected)
	if previous == m.sections[selected].ID {
		m.row = min(row, len(m.sections[selected].Options)-1)
	}
	return act
}

func (s *Settings) handleMenu(msg tuiloop.Msg) Action {
	m := s.menu
	press, keyboard := msg.(tuiloop.KeyPressMsg)
	if m != nil {
		switch msg.(type) {
		case pathTranslationResultMsg:
			if m.privacy != nil {
				return m.privacy.HandleMsg(msg)
			}
		case codebaseIndexPollMsg, codebaseIndexResultMsg:
			if m.index != nil {
				return m.index.HandleMsg(msg)
			}
		case mcpServersResultMsg, mcpServersStatesMsg:
			if m.mcp != nil {
				action := m.mcp.HandleMsg(msg)
				if _, ok := msg.(mcpServersResultMsg); ok {
					s.toolsMCPServers = m.mcp.serverNames()
					s.rebuildToolRows()
				}
				return action
			}
		}
		if m.editor() == "session-privacy" {
			return m.privacy.HandleMsg(msg)
		}
		if m.editor() == "mcp" && m.mcp.mode == mcpServersFormMode {
			return m.mcp.HandleMsg(msg)
		}
		if s.toolsFiltering && keyboard {
			return s.handleToolsKey(press)
		}
	}
	if keyboard && key.Matches(press, CloseKey) {
		if !s.editing {
			return ActionClose{}
		}
		s.input.Blur()
		s.editing, s.errMsg = false, ""
		return nil
	}
	if !s.editing && s.errMsg != "" && keyboard && press.String() == "r" {
		return ActionCmd{Cmd: s.loadMenu(nil)}
	}
	if m == nil || len(m.sections) == 0 || m.busy {
		return nil
	}
	options := m.sections[m.section].Options
	o := options[m.row]
	ws := s.com.Workspace
	if s.editing {
		if keyboard && press.String() == "enter" {
			var list []string
			list = parseCSVList(s.input.Value())
			s.input.Blur()
			s.editing = false
			return ActionCmd{Cmd: s.loadMenu(func() error { return ws.SetConfigField(config.ScopeWorkspace, o.Key, list) })}
		}
		var cmd tuiloop.Cmd
		s.input, cmd = s.input.Update(msg)
		return ActionCmd{Cmd: cmd}
	}
	if click, ok := msg.(tuiloop.MouseClickMsg); ok && click.Button == termbuf.MouseLeft {
		for _, span := range s.bodyRowSpans {
			if !image.Pt(click.X, click.Y).In(span.rect) {
				continue
			}
			switch m.editor() {
			case "codebase-index":
				m.index.setFocus(span.rowIdx)
				if span.rowIdx == codebaseIndexEnabled || span.rowIdx >= codebaseIndexSave {
					return m.index.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
				}
				return nil
			case "mcp":
				m.mcp.selected = span.rowIdx
				return m.mcp.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
			}
		}
	}
	switch m.editor() {
	case "codebase-index":
		return m.index.HandleMsg(msg)
	case "mcp":
		return m.mcp.HandleMsg(msg)
	case "tool-policy":
		var action Action
		if delta, ok := wheelDeltaLines(msg); ok {
			if delta < 0 {
				s.handleToolsWheel(-1)
			} else {
				s.handleToolsWheel(1)
			}
		}
		switch ev := msg.(type) {
		case tuiloop.KeyPressMsg:
			action = s.handleToolsKey(ev)
		case tuiloop.MouseClickMsg:
			if ev.Button == termbuf.MouseLeft {
				s.handleToolsClick(ev.X, ev.Y)
			}
		case tuiloop.MouseMotionMsg:
			s.handleToolsHover(ev.X, ev.Y)
		}
		if m.pending != nil {
			action = ActionCmd{Cmd: m.pending}
			m.pending = nil
		}
		return action
	}
	if delta, ok := wheelDeltaLines(msg); ok {
		m.row = max(0, min(len(options)-1, m.row+delta))
		return nil
	}
	switch ev := msg.(type) {
	case tuiloop.MouseMotionMsg:
		s.hoveredBodyRow = -1
		for _, span := range s.bodyRowSpans {
			if image.Pt(ev.X, ev.Y).In(span.rect) {
				s.hoveredBodyRow = span.rowIdx
			}
		}
		return nil
	case tuiloop.MouseClickMsg:
		if ev.Button != termbuf.MouseLeft {
			return nil
		}
		for _, span := range s.bodyRowSpans {
			if span.rowIdx < len(options) && image.Pt(ev.X, ev.Y).In(span.rect) {
				m.row = span.rowIdx
				return s.activateOption(options[m.row])
			}
		}
	case tuiloop.KeyPressMsg:
		switch ev.String() {
		case "up", "k":
			m.row = (m.row + len(options) - 1) % len(options)
		case "down", "j":
			m.row = (m.row + 1) % len(options)
		case "enter", "space":
			return s.activateOption(o)
		case "r":
			if o.Editable && o.Overridden && (o.Type == "list" || o.Type == "boolean") {
				return ActionCmd{Cmd: s.loadMenu(func() error { return ws.RemoveConfigField(config.ScopeWorkspace, o.Key) })}
			}
		}
	}
	return nil
}

func (s *Settings) activateOption(o config.SettingOption) Action {
	if !o.Editable {
		return nil
	}
	switch o.Type {
	case "list":
		return s.startEdit(settingDisplay(o.Value))
	case "boolean":
		ws := s.com.Workspace
		return ActionCmd{Cmd: s.loadMenu(func() error { return ws.SetConfigField(config.ScopeWorkspace, o.Key, string(o.Value) != "true") })}
	}
	return nil
}

func settingDisplay(value json.RawMessage) string {
	var list []string
	if json.Unmarshal(value, &list) == nil {
		return strings.Join(list, ", ")
	}
	return string(value)
}

func menuText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, ansi.Strip(text))
}

func (s *Settings) drawMenu(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	t, g, m := s.com.Styles, fullScreenGeometry(area), s.menu
	name := "Global Settings"
	if m != nil {
		name = menuText(s.com.Workspace.WorkingDir())
		if len(m.sections) > 0 {
			name = menuText(m.sections[m.section].Title) + " · " + name
		}
	}
	title := common.DialogTitle(t, name, g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)
	lines := []string{title}
	s.bodyRowSpans = nil
	if m != nil && len(m.sections) > 0 {
		if m.editor() == "session-privacy" {
			if m.privacy.SessionID() == "" {
				drawFullScreenView(scr, area, t.Background, g.padX, g.padY, title+"\n\nOpen a session to configure path privacy.")
				return nil
			}
			return m.privacy.Draw(settingsPane{scr}, area)
		}
		y := g.originY + termstyle.Height(title)
		bodyHeight := max(1, g.innerH-(y-g.originY)-3)
		switch m.editor() {
		case "tool-policy":
			o := m.policies[s.activeToolConfigKey()]
			banner := "Inherited"
			if o.Overridden {
				banner = "Workspace override · r to inherit: " + settingDisplay(o.Inherited)
			}
			if !o.Editable {
				banner = "Unavailable for this workspace"
			}
			lines = append(lines, t.Dialog.SecondaryText.Render(ansi.Truncate(menuText(banner), g.innerWidth, "…")), s.drawToolsTab(g.innerWidth, bodyHeight-1, g.originX, y+1))
		case "codebase-index", "mcp":
			var rows []string
			var first, count, focus int
			if m.editor() == "codebase-index" {
				rows, first = m.index.contentRows(g.innerWidth)
				count, focus = codebaseIndexFieldCount, first+m.index.focus
			} else {
				rows = m.mcp.listRows(g.innerWidth)
				count, focus = len(m.mcp.servers)+1, m.mcp.selected
			}
			start := max(0, min(len(rows)-bodyHeight, focus-bodyHeight+1))
			for i := start; i < min(len(rows), start+bodyHeight); i++ {
				lines = append(lines, rows[i])
				if i >= first && i < first+count {
					s.bodyRowSpans = append(s.bodyRowSpans, toolRowSpan{rowIdx: i - first, rect: image.Rect(g.originX, y, g.originX+g.innerWidth, y+1)})
				}
				y++
			}
		default:
			opts := m.sections[m.section].Options
			height := max(1, g.innerH-(y-g.originY)-7)
			m.scroll = max(0, min(m.row, max(m.scroll, m.row-height+1)))
			for i := m.scroll; i < min(len(opts), m.scroll+height); i++ {
				o := opts[i]
				label := o.Label
				if o.Type != "panel" {
					if o.Overridden {
						label += " · workspace"
					} else {
						label += " · inherited"
					}
					label += "   " + settingDisplay(o.Value)
				}
				if !o.Editable {
					label = "[read only] " + label
				}
				style := t.Dialog.NormalItem
				if i == m.row {
					style = t.Dialog.SelectedItem
				} else if i == s.hoveredBodyRow {
					style = style.Underline(true)
				}
				lines = append(lines, style.Render(ansi.Truncate(menuText(label), g.innerWidth, "…")))
				s.bodyRowSpans = append(s.bodyRowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(g.originX, y, g.originX+g.innerWidth, y+1)})
				y++
			}
			o := opts[m.row]
			lines = append(lines, "", wrapPaneStyle(g.innerWidth, t.Dialog.SecondaryText, menuText(o.Description)))
			if o.Overridden {
				lines = append(lines, ansi.Truncate("Inherited: "+menuText(settingDisplay(o.Inherited)), g.innerWidth, "…"))
			}
			if s.editing {
				s.input.SetWidth(max(1, g.innerWidth-2))
				lines = append(lines, s.input.View())
			}
		}
	}
	if s.errMsg != "" {
		lines = append(lines, t.Tool.HookDenied.Render(menuText(s.errMsg)+" · r to retry"))
	} else if m == nil || m.busy {
		lines = append(lines, "Loading settings…")
	}
	lines = append(lines, renderDialogHelp(t, &s.help, s, g.innerWidth))
	drawFullScreenView(scr, area, t.Background, g.padX, g.padY, termstyle.JoinVertical(termstyle.Left, lines...))
	if m.editor() == "mcp" && m.mcp.mode == mcpServersFormMode {
		return m.mcp.drawForm(scr, area)
	}
	return nil
}
