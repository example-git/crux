package dialog

import (
	"fmt"
	"image"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/mcpname"
)

type toolPolicyMode int

const (
	toolPolicyBlacklist toolPolicyMode = iota
	toolPolicyWhitelist
)

type toolToggleRowKind int

const (
	toolRowSection toolToggleRowKind = iota
	toolRowGroup
	toolRowMCPServer
	toolRowPattern
	toolRowTool
)

type toolToggleState int

const (
	toolStateOff toolToggleState = iota
	toolStatePartial
	toolStateOn
)

type toolToggleRow struct {
	kind         toolToggleRowKind
	id           string // pattern or tool name (empty for section headers)
	label        string
	summary      string
	primaryGroup string
	defaultOn    bool
	members      []string
	serverName   string
	state        toolToggleState
	inheritedVia string
}

type toolRowSpan struct {
	rowIdx int
	rect   uv.Rectangle
}

func (s *Settings) initToolsState(cfg *config.Config) {
	s.toolsScope = config.ScopeWorkspace
	s.toolsMode = toolPolicyBlacklist
	s.toolsGroupSpecs = config.ToolGroupSpecs()
	s.toolsBuiltinSpecs = config.BuiltinToolSpecs()
	s.toolsHoveredRow = -1
	s.toolsMCPServers = configuredMCPServerNames(cfg)
	s.rebuildToolRows()
}

func configuredMCPServerNames(cfg *config.Config) []string {
	if cfg == nil || len(cfg.MCP) == 0 {
		return nil
	}
	names := make([]string, 0, len(cfg.MCP))
	for name := range cfg.MCP {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (s *Settings) activeToolList() []string {
	if s.toolsMode == toolPolicyWhitelist {
		return s.projectAllowedTools
	}
	return s.projectBlockedTools
}

func (s *Settings) activeToolConfigKey() string {
	if s.toolsMode == toolPolicyWhitelist {
		return "options.enabled_tools"
	}
	return "options.blocked_tools"
}

func (s *Settings) activeToolModeLabel() string {
	if s.toolsMode == toolPolicyWhitelist {
		return "Whitelist"
	}
	return "Blacklist"
}

func (s *Settings) activeToolScopeLabel() string {
	if s.toolsScope == config.ScopeGlobal {
		return "Global"
	}
	return "Workspace"
}

func (s *Settings) setToolPolicyList(next []string) {
	clean := make([]string, 0, len(next))
	for _, p := range next {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" && !slices.Contains(clean, trimmed) {
			clean = append(clean, trimmed)
		}
	}
	slices.Sort(clean)
	if s.toolsMode == toolPolicyWhitelist {
		s.projectAllowedTools = clean
	} else {
		s.projectBlockedTools = clean
	}
}

func (s *Settings) saveActiveToolList(next []string) {
	key := s.activeToolConfigKey()
	clean := make([]string, 0, len(next))
	for _, p := range next {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" && !slices.Contains(clean, trimmed) {
			clean = append(clean, trimmed)
		}
	}
	slices.Sort(clean)
	if s.toolsScope == config.ScopeGlobal {
		if s.saveGlobalField(key, clean) != nil {
			return
		}
	} else {
		if s.saveWorkspaceField(key, clean) != nil {
			return
		}
	}
	s.setToolPolicyList(clean)
	s.rebuildToolRows()
}

func (s *Settings) mcpServerWildcard(serverName string) string {
	return "mcp__" + mcpname.ServerSegment(serverName) + "__*"
}

func (s *Settings) allKnownToolNames() []string {
	out := make([]string, 0, len(s.toolsBuiltinSpecs))
	for _, spec := range s.toolsBuiltinSpecs {
		out = append(out, spec.Name)
	}
	return out
}

func (s *Settings) groupToggleState(spec config.ToolGroupSpec, list []string) (toolToggleState, string) {
	if slices.Contains(list, spec.Name) {
		return toolStateOn, ""
	}
	if len(spec.Members) == 0 {
		return toolStateOff, ""
	}
	matched := 0
	for _, m := range spec.Members {
		if config.MatchAnyToolPattern(list, m) {
			matched++
		}
	}
	if matched == 0 {
		return toolStateOff, ""
	}
	if matched == len(spec.Members) {
		if spec.Name == "@mcp" && len(s.toolsMCPServers) > 0 {
			allServers := true
			for _, srv := range s.toolsMCPServers {
				if !slices.Contains(list, s.mcpServerWildcard(srv)) {
					allServers = false
					break
				}
			}
			if !allServers {
				return toolStatePartial, ""
			}
		}
		return toolStateOn, ""
	}
	return toolStatePartial, ""
}

func (s *Settings) toolToggleState(name string, list []string) (toolToggleState, string) {
	if slices.Contains(list, name) {
		return toolStateOn, ""
	}
	for _, p := range list {
		if p != name && config.MatchToolPattern(p, name) {
			return toolStateOn, p
		}
	}
	return toolStateOff, ""
}

func (s *Settings) rebuildToolRows() {
	list := s.activeToolList()
	filter := strings.ToLower(strings.TrimSpace(s.toolsFilter))
	matches := func(fields ...string) bool {
		if filter == "" {
			return true
		}
		for _, f := range fields {
			if strings.Contains(strings.ToLower(f), filter) {
				return true
			}
		}
		return false
	}

	knownGroups := make(map[string]bool, len(s.toolsGroupSpecs))
	for _, g := range s.toolsGroupSpecs {
		knownGroups[strings.ToLower(g.Name)] = true
	}
	knownMCPPatterns := make(map[string]bool, len(s.toolsMCPServers))
	for _, srv := range s.toolsMCPServers {
		knownMCPPatterns[s.mcpServerWildcard(srv)] = true
	}
	knownTools := make(map[string]bool, len(s.toolsBuiltinSpecs))
	for _, spec := range s.toolsBuiltinSpecs {
		knownTools[spec.Name] = true
	}

	var rows []toolToggleRow

	// 1. Tool groups (@group).
	var groupRows []toolToggleRow
	for _, g := range s.toolsGroupSpecs {
		if !matches(g.Name, g.Summary, strings.Join(g.Members, " ")) {
			continue
		}
		state, via := s.groupToggleState(g, list)
		groupRows = append(groupRows, toolToggleRow{
			kind:         toolRowGroup,
			id:           g.Name,
			label:        g.Name,
			summary:      g.Summary,
			members:      g.Members,
			state:        state,
			inheritedVia: via,
		})
	}
	if len(groupRows) > 0 {
		rows = append(rows, toolToggleRow{kind: toolRowSection, label: "Tool Groups (@group)"})
		rows = append(rows, groupRows...)
	}

	// 2. Configured MCP servers (mcp__<server>__*).
	var mcpRows []toolToggleRow
	for _, srv := range s.toolsMCPServers {
		pat := s.mcpServerWildcard(srv)
		if !matches(srv, pat, "@mcp") {
			continue
		}
		st := toolStateOff
		via := ""
		if slices.Contains(list, pat) {
			st = toolStateOn
		} else if slices.Contains(list, "@mcp") {
			st = toolStateOn
			via = "@mcp"
		}
		mcpRows = append(mcpRows, toolToggleRow{
			kind:         toolRowMCPServer,
			id:           pat,
			label:        pat,
			serverName:   srv,
			summary:      fmt.Sprintf("All tools exposed by configured MCP server %q.", srv),
			primaryGroup: "@mcp",
			state:        st,
			inheritedVia: via,
		})
	}
	if len(mcpRows) > 0 {
		rows = append(rows, toolToggleRow{kind: toolRowSection, label: "MCP Servers"})
		rows = append(rows, mcpRows...)
	}

	// 3. Custom patterns already present in config.
	var patternRows []toolToggleRow
	for _, pat := range list {
		if knownGroups[strings.ToLower(pat)] || knownMCPPatterns[pat] || knownTools[pat] {
			continue
		}
		if !matches(pat, "custom") {
			continue
		}
		patternRows = append(patternRows, toolToggleRow{
			kind:    toolRowPattern,
			id:      pat,
			label:   pat,
			summary: "Custom pattern from config. Toggle off to remove it from the active list.",
			state:   toolStateOn,
		})
	}
	if len(patternRows) > 0 {
		rows = append(rows, toolToggleRow{kind: toolRowSection, label: "Custom Patterns"})
		rows = append(rows, patternRows...)
	}

	// 4. Individual built-in tools.
	var toolRows []toolToggleRow
	for _, spec := range s.toolsBuiltinSpecs {
		if !matches(spec.Name, spec.PrimaryGroup, spec.Summary) {
			continue
		}
		st, via := s.toolToggleState(spec.Name, list)
		toolRows = append(toolRows, toolToggleRow{
			kind:         toolRowTool,
			id:           spec.Name,
			label:        spec.Name,
			summary:      spec.Summary,
			primaryGroup: spec.PrimaryGroup,
			defaultOn:    spec.DefaultActive,
			state:        st,
			inheritedVia: via,
		})
	}
	if len(toolRows) > 0 {
		rows = append(rows, toolToggleRow{kind: toolRowSection, label: "Individual Tools"})
		rows = append(rows, toolRows...)
	}

	s.toolsRows = rows
	if len(s.toolsRows) == 0 {
		s.toolsCursor = 0
		s.toolsScroll = 0
		return
	}
	if s.toolsCursor >= len(s.toolsRows) {
		s.toolsCursor = len(s.toolsRows) - 1
	}
	if s.toolsCursor < 0 {
		s.toolsCursor = 0
	}
	if s.toolsRows[s.toolsCursor].kind == toolRowSection {
		s.moveToolsCursor(1)
	}
}

func (s *Settings) moveToolsCursor(delta int) {
	if len(s.toolsRows) == 0 {
		return
	}
	start := s.toolsCursor
	idx := start
	for range len(s.toolsRows) {
		idx = (idx + delta + len(s.toolsRows)) % len(s.toolsRows)
		if s.toolsRows[idx].kind != toolRowSection {
			s.toolsCursor = idx
			return
		}
	}
}

func (s *Settings) toggleToolRow(idx int) {
	if idx < 0 || idx >= len(s.toolsRows) {
		return
	}
	row := s.toolsRows[idx]
	if row.kind == toolRowSection {
		return
	}

	cur := slices.Clone(s.activeToolList())
	var next []string

	switch row.kind {
	case toolRowGroup:
		memberSet := make(map[string]bool, len(row.members))
		for _, m := range row.members {
			memberSet[m] = true
		}
		if row.state == toolStateOn {
			// Remove @group and redundant explicit member entries.
			for _, pat := range cur {
				if strings.EqualFold(pat, row.id) || memberSet[pat] {
					continue
				}
				if row.id == "@mcp" {
					isSrv := false
					for _, srv := range s.toolsMCPServers {
						if pat == s.mcpServerWildcard(srv) {
							isSrv = true
							break
						}
					}
					if isSrv {
						continue
					}
				}
				next = append(next, pat)
			}
		} else {
			// Add @group and drop redundant explicit member entries.
			for _, pat := range cur {
				if memberSet[pat] || strings.EqualFold(pat, row.id) {
					continue
				}
				if row.id == "@mcp" {
					isSrv := false
					for _, srv := range s.toolsMCPServers {
						if pat == s.mcpServerWildcard(srv) {
							isSrv = true
							break
						}
					}
					if isSrv {
						continue
					}
				}
				next = append(next, pat)
			}
			next = append(next, row.id)
		}

	case toolRowMCPServer:
		switch {
		case row.state == toolStateOn && row.inheritedVia == "@mcp":
			// Expand @mcp into static members + other server wildcards minus this server.
			for _, pat := range cur {
				if strings.EqualFold(pat, "@mcp") {
					continue
				}
				next = append(next, pat)
			}
			next = append(next, config.ToolGroupMembers("@mcp")...)
			for _, srv := range s.toolsMCPServers {
				if srv == row.serverName {
					continue
				}
				next = append(next, s.mcpServerWildcard(srv))
			}
		case row.state == toolStateOn:
			for _, pat := range cur {
				if pat != row.id {
					next = append(next, pat)
				}
			}
		default:
			next = append(cur, row.id)
		}

	case toolRowPattern:
		for _, pat := range cur {
			if pat != row.id {
				next = append(next, pat)
			}
		}

	case toolRowTool:
		switch {
		case row.state == toolStateOff:
			next = append(cur, row.id)
		case row.inheritedVia == "":
			for _, pat := range cur {
				if pat != row.id {
					next = append(next, pat)
				}
			}
		default:
			// Unchecking a tool covered by a @group/wildcard: expand every covering
			// pattern into its known matching tools minus row.id.
			allTools := s.allKnownToolNames()
			covering := make([]string, 0)
			for _, pat := range cur {
				if pat != row.id && config.MatchToolPattern(pat, row.id) {
					covering = append(covering, pat)
				}
			}
			for _, pat := range cur {
				if pat == row.id || slices.Contains(covering, pat) {
					continue
				}
				next = append(next, pat)
			}
			for _, pat := range covering {
				for _, tName := range allTools {
					if tName != row.id && config.MatchToolPattern(pat, tName) {
						next = append(next, tName)
					}
				}
				if strings.EqualFold(pat, "@mcp") {
					for _, srv := range s.toolsMCPServers {
						next = append(next, s.mcpServerWildcard(srv))
					}
				}
			}
		}
	}

	s.saveActiveToolList(next)
}

func (s *Settings) handleToolsKey(press tea.KeyPressMsg) Action {
	if s.toolsFiltering {
		switch press.String() {
		case "esc":
			s.toolsFiltering = false
			s.toolsFilter = ""
			s.input.Blur()
			s.rebuildToolRows()
			return nil
		case "enter":
			s.toolsFiltering = false
			s.toolsFilter = strings.TrimSpace(s.input.Value())
			s.input.Blur()
			s.rebuildToolRows()
			return nil
		}
		var cmd tea.Cmd
		s.input, cmd = s.input.Update(press)
		s.toolsFilter = s.input.Value()
		s.rebuildToolRows()
		return ActionCmd{Cmd: cmd}
	}

	switch press.String() {
	case "up", "k":
		s.moveToolsCursor(-1)
	case "down", "j":
		s.moveToolsCursor(1)
	case "pgup", "ctrl+u":
		for range 8 {
			s.moveToolsCursor(-1)
		}
	case "pgdown", "ctrl+d":
		for range 8 {
			s.moveToolsCursor(1)
		}
	case "enter", "space", " ":
		s.toggleToolRow(s.toolsCursor)
	case "m", "left", "right":
		if s.toolsMode == toolPolicyBlacklist {
			s.toolsMode = toolPolicyWhitelist
		} else {
			s.toolsMode = toolPolicyBlacklist
		}
		s.rebuildToolRows()
	case "b":
		s.toolsMode = toolPolicyBlacklist
		s.rebuildToolRows()
	case "w":
		s.toolsMode = toolPolicyWhitelist
		s.rebuildToolRows()
	case "g":
		if s.toolsScope == config.ScopeWorkspace {
			s.toolsScope = config.ScopeGlobal
		} else {
			s.toolsScope = config.ScopeWorkspace
		}
		s.status = fmt.Sprintf("Editing %s %s rules.", s.activeToolScopeLabel(), s.activeToolModeLabel())
	case "/":
		s.toolsFiltering = true
		s.input.SetValue(s.toolsFilter)
		s.input.CursorEnd()
		return ActionCmd{Cmd: s.input.Focus()}
	case "x", "ctrl+x":
		s.saveActiveToolList([]string{})
	}
	return nil
}

func (s *Settings) handleToolsClick(x, y int) bool {
	pt := image.Pt(x, y)
	for i, r := range s.toolsModeSpans {
		if !r.Empty() && pt.In(r) {
			s.toolsMode = toolPolicyMode(i)
			s.rebuildToolRows()
			return true
		}
	}
	for i, r := range s.toolsScopeSpans {
		if !r.Empty() && pt.In(r) {
			if i == 0 {
				s.toolsScope = config.ScopeWorkspace
			} else {
				s.toolsScope = config.ScopeGlobal
			}
			s.status = fmt.Sprintf("Editing %s %s rules.", s.activeToolScopeLabel(), s.activeToolModeLabel())
			return true
		}
	}
	for _, span := range s.toolsRowSpans {
		if !span.rect.Empty() && pt.In(span.rect) {
			s.toolsCursor = span.rowIdx
			s.toggleToolRow(span.rowIdx)
			return true
		}
	}
	return false
}

func (s *Settings) handleToolsHover(x, y int) {
	pt := image.Pt(x, y)
	s.toolsHoveredRow = -1
	for _, span := range s.toolsRowSpans {
		if !span.rect.Empty() && pt.In(span.rect) {
			s.toolsHoveredRow = span.rowIdx
			return
		}
	}
}

func (s *Settings) toolsPointerAt(x, y int) bool {
	pt := image.Pt(x, y)
	for _, r := range s.toolsModeSpans {
		if !r.Empty() && pt.In(r) {
			return true
		}
	}
	for _, r := range s.toolsScopeSpans {
		if !r.Empty() && pt.In(r) {
			return true
		}
	}
	for _, span := range s.toolsRowSpans {
		if !span.rect.Empty() && pt.In(span.rect) {
			return true
		}
	}
	return false
}

func (s *Settings) handleToolsWheel(delta int) bool {
	if len(s.toolsRows) == 0 {
		return false
	}
	for range 3 {
		s.moveToolsCursor(delta)
	}
	return true
}

func toggleGlyph(st toolToggleState) string {
	switch st {
	case toolStateOn:
		return "[x]"
	case toolStatePartial:
		return "[-]"
	default:
		return "[ ]"
	}
}

func (s *Settings) drawToolsTab(innerWidth, bodyHeight, originX, bodyY int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}

	// Render clickable mode & scope header pills.
	blacklistLabel := fmt.Sprintf("Blacklist (%d)", len(s.projectBlockedTools))
	whitelistLabel := fmt.Sprintf("Whitelist (%d)", len(s.projectAllowedTools))
	pillX := originX
	renderPill := func(label string, active bool) (string, uv.Rectangle) {
		var r string
		if active {
			r = t.Dialog.SelectedItem.Padding(0, 1).Render(label)
		} else {
			r = t.Dialog.SecondaryText.Padding(0, 1).Render(label)
		}
		w := ansi.StringWidth(r)
		rect := image.Rect(pillX, bodyY, min(originX+innerWidth, pillX+w), bodyY+1)
		pillX += w + 1
		return r, rect
	}

	blPill, blRect := renderPill(blacklistLabel, s.toolsMode == toolPolicyBlacklist)
	wlPill, wlRect := renderPill(whitelistLabel, s.toolsMode == toolPolicyWhitelist)
	s.toolsModeSpans = []uv.Rectangle{blRect, wlRect}

	pillX += 2 // accounts for "│ " after the trailing space from renderPill
	wsPill, wsRect := renderPill("Workspace", s.toolsScope == config.ScopeWorkspace)
	glPill, glRect := renderPill("Global", s.toolsScope == config.ScopeGlobal)
	s.toolsScopeSpans = []uv.Rectangle{wsRect, glRect}

	controlsLine := ansi.Truncate(blPill+" "+wlPill+" "+t.Dialog.SecondaryText.Padding(0, 0).Render("│")+" "+wsPill+" "+glPill, innerWidth, "…")

	var headerParts []string
	headerParts = append(headerParts, controlsLine)
	if s.toolsFiltering {
		s.input.SetWidth(max(12, innerWidth-4))
		headerParts = append(headerParts, lipgloss.NewStyle().Padding(0, 1).Render(s.input.View()))
	} else if s.toolsFilter != "" {
		headerParts = append(headerParts, t.Dialog.SecondaryText.Render("Filter: "+s.toolsFilter+" (/ to edit)"))
	}
	headerParts = append(headerParts, fullScreenDivider(t, innerWidth))
	headerBlock := lipgloss.JoinVertical(lipgloss.Left, headerParts...)
	headerH := lipgloss.Height(headerBlock)
	listH := max(3, bodyHeight-headerH)

	// Keep cursor scrolled inside viewport.
	if s.toolsCursor < s.toolsScroll {
		s.toolsScroll = s.toolsCursor
	}
	if s.toolsCursor >= s.toolsScroll+listH {
		s.toolsScroll = s.toolsCursor - listH + 1
	}
	maxScroll := max(0, len(s.toolsRows)-listH)
	if s.toolsScroll > maxScroll {
		s.toolsScroll = maxScroll
	}

	var leftLines []string
	s.toolsRowSpans = s.toolsRowSpans[:0]
	if len(s.toolsRows) == 0 {
		leftLines = append(leftLines, t.Dialog.SecondaryText.Width(leftW).Render("No tools match filter."))
	} else {
		end := min(len(s.toolsRows), s.toolsScroll+listH)
		for idx := s.toolsScroll; idx < end; idx++ {
			row := s.toolsRows[idx]
			screenY := bodyY + headerH + (idx - s.toolsScroll)
			if row.kind == toolRowSection {
				leftLines = append(leftLines, t.Dialog.TitleText.Width(leftW).Render(" "+ansi.Truncate(row.label, max(6, leftW-2), "…")))
				continue
			}
			line := fmt.Sprintf(" %s %s", toggleGlyph(row.state), row.label)
			if row.inheritedVia != "" {
				line += " (via " + row.inheritedVia + ")"
			}
			line = ansi.Truncate(line, max(6, leftW), "…")
			if idx == s.toolsCursor {
				leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
			} else if idx == s.toolsHoveredRow {
				leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
			} else {
				leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
			}
			s.toolsRowSpans = append(s.toolsRowSpans, toolRowSpan{
				rowIdx: idx,
				rect:   image.Rect(originX, screenY, originX+leftW, screenY+1),
			})
		}
	}

	rightW := max(24, innerWidth-leftW-3)
	var rightLines []string
	if len(s.toolsRows) > 0 && s.toolsCursor >= 0 && s.toolsCursor < len(s.toolsRows) && s.toolsRows[s.toolsCursor].kind != toolRowSection {
		cur := s.toolsRows[s.toolsCursor]
		rightLines = append(rightLines,
			wrapPaneStyle(rightW, t.Dialog.TitleText, cur.label),
			"",
			wrapPaneStyle(rightW, t.Dialog.NormalItem, cur.summary),
			"",
		)
		if cur.kind == toolRowGroup && len(cur.members) > 0 {
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Members: "+strings.Join(cur.members, ", ")))
			if cur.id == "@mcp" {
				rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Also matches all mcp__* and mcp_* tools from connected MCP servers."))
			}
			rightLines = append(rightLines, "")
		}
		if cur.kind == toolRowTool {
			if cur.primaryGroup != "" {
				rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Primary group: "+cur.primaryGroup))
			}
			defaultDesc := "On-demand via tool_palette"
			if cur.defaultOn {
				defaultDesc = "Active by default at startup"
			}
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Startup default: "+defaultDesc))
			tmpOpts := &config.Options{
				EnabledTools: s.projectAllowedTools,
				BlockedTools: s.projectBlockedTools,
			}
			permText := "PERMITTED"
			if !tmpOpts.IsToolPermitted(cur.id) {
				permText = "BLOCKED"
			}
			rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Effective state: "+permText))
			if cur.inheritedVia != "" {
				rightLines = append(rightLines, wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Currently matched by: "+cur.inheritedVia+" (toggling off expands remaining members)."))
			}
			rightLines = append(rightLines, "")
		}
	}

	modeExplain := "Blacklist always overrides Whitelist and blocks matching tools even from tool_palette."
	if s.toolsMode == toolPolicyWhitelist {
		modeExplain = "Whitelist restricts permitted tools to checked entries (empty allows all non-blocked tools; tool_palette stays available unless blacklisted)."
	}
	rightLines = append(rightLines,
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, fmt.Sprintf("Editing: %s (%s)", s.activeToolModeLabel(), s.activeToolScopeLabel())),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, modeExplain),
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Blocked rules: "+formatCSVPreview(s.projectBlockedTools)),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Allowed rules: "+formatCSVPreview(s.projectAllowedTools)),
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Keys: space/enter toggle · m/b/w mode · g scope · / filter · x clear list."),
	)

	twoPane := s.drawTwoPane(innerWidth, listH, strings.Join(leftLines, "\n"), strings.Join(rightLines, "\n"))
	return lipgloss.JoinVertical(lipgloss.Left, headerBlock, twoPane)
}
