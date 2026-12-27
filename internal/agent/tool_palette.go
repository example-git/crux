package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/config"
)

type ToolPaletteParams struct {
	Action string   `json:"action" enum:"list,enable,disable,set,reset" description:"Action to perform: list available/active tools, enable tools, disable tools, set the exact active tool list, or reset to defaults"`
	Tools  []string `json:"tools,omitempty" description:"Tool names, * globs (e.g. mcp__docker__*), or @group aliases (@readonly, @edit, @exec, @web, @lsp, @mcp, @memory, @project, @subagent, @traffic)"`
}

type sessionToolPalette struct {
	mu          sync.Mutex
	active      map[string]bool
	initialized bool
}

func (a *sessionAgent) paletteForSession(sessionID string) *sessionToolPalette {
	if a.toolPalettes == nil {
		return nil
	}
	if p, _ := a.toolPalettes.Get(sessionID); p != nil {
		return p
	}
	a.toolPaletteMu.Lock()
	defer a.toolPaletteMu.Unlock()
	if p, _ := a.toolPalettes.Get(sessionID); p != nil {
		return p
	}
	created := &sessionToolPalette{}
	a.toolPalettes.Set(sessionID, created)
	return created
}

func initialPaletteActiveSet(catalog []fantasy.AgentTool, opts *config.Options, model Model) map[string]bool {
	active := make(map[string]bool, len(catalog))
	var defaultActive []string
	if opts != nil {
		defaultActive = opts.DefaultActiveTools
	}
	trimmed := compactOmittedToolsForModel(model)
	for _, t := range catalog {
		name := t.Info().Name
		if name == config.ToolPaletteName {
			active[name] = true
			continue
		}
		if len(defaultActive) > 0 {
			if config.MatchAnyToolPattern(defaultActive, name) {
				active[name] = true
			}
			continue
		}
		if slices.Contains(trimmed, name) {
			continue
		}
		active[name] = true
	}
	return active
}

func (a *sessionAgent) filterStepToolsForPalette(sessionID string, stepTools []fantasy.AgentTool, fullCatalog []fantasy.AgentTool, opts *config.Options, model Model) []fantasy.AgentTool {
	p := a.paletteForSession(sessionID)
	permitted := make([]fantasy.AgentTool, 0, len(stepTools))
	for _, t := range stepTools {
		if opts.IsToolPermitted(t.Info().Name) {
			permitted = append(permitted, t)
		}
	}
	if p == nil {
		return permitted
	}
	p.mu.Lock()
	if !p.initialized {
		p.active = initialPaletteActiveSet(fullCatalog, opts, model)
		p.initialized = true
	}
	active := p.active
	p.mu.Unlock()

	out := make([]fantasy.AgentTool, 0, len(permitted))
	for _, t := range permitted {
		name := t.Info().Name
		if name == config.ToolPaletteName || active[name] {
			out = append(out, t)
		}
	}
	return out
}

func (a *sessionAgent) newToolPaletteTool(_ string, fullCatalogFn func() []fantasy.AgentTool, optsFn func() *config.Options, modelFn func() Model) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		config.ToolPaletteName,
		"Inspect and manage which permitted tools are active in subsequent steps of this session. Supports exact tool names, * globs (e.g. mcp__docker__*), and @group aliases (@readonly, @edit, @exec, @web, @lsp, @mcp, @memory, @project, @subagent, @traffic). Operator-blocked tools cannot be enabled, and tool_palette cannot be disabled.",
		func(ctx context.Context, params ToolPaletteParams, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			sessionID := tools.GetSessionFromContext(ctx)
			catalog := fullCatalogFn()
			opts := optsFn()
			model := modelFn()
			p := a.paletteForSession(sessionID)
			if p == nil {
				return fantasy.NewTextErrorResponse("tool_palette is unavailable in this session"), nil
			}

			permittedNames := make([]string, 0, len(catalog))
			restrictedCount := 0
			for _, t := range catalog {
				name := t.Info().Name
				if opts.IsToolPermitted(name) {
					permittedNames = append(permittedNames, name)
				} else {
					restrictedCount++
				}
			}
			slices.Sort(permittedNames)

			p.mu.Lock()
			defer p.mu.Unlock()
			if !p.initialized {
				p.active = initialPaletteActiveSet(catalog, opts, model)
				p.initialized = true
			}

			matchPermitted := func(patterns []string) (matched []string, unmatched []string) {
				seen := make(map[string]bool)
				for _, pat := range patterns {
					pat = strings.TrimSpace(pat)
					if pat == "" {
						continue
					}
					hit := false
					for _, name := range permittedNames {
						if config.MatchToolPattern(pat, name) {
							hit = true
							if !seen[name] {
								seen[name] = true
								matched = append(matched, name)
							}
						}
					}
					if !hit {
						unmatched = append(unmatched, pat)
					}
				}
				slices.Sort(matched)
				return matched, unmatched
			}

			formatStatus := func(header string, unmatched []string) string {
				var activeList, inactiveList []string
				for _, name := range permittedNames {
					if name == config.ToolPaletteName || p.active[name] {
						activeList = append(activeList, name)
					} else {
						inactiveList = append(inactiveList, name)
					}
				}
				var sb strings.Builder
				if header != "" {
					sb.WriteString(header)
					sb.WriteString("\n\n")
				}
				fmt.Fprintf(&sb, "Active (%d): %s\n", len(activeList), strings.Join(activeList, ", "))
				if len(inactiveList) > 0 {
					fmt.Fprintf(&sb, "Inactive (%d): %s\n", len(inactiveList), strings.Join(inactiveList, ", "))
				} else {
					sb.WriteString("Inactive (0): none\n")
				}
				fmt.Fprintf(&sb, "Groups: %s\n", strings.Join(config.ToolGroupNames(), ", "))
				if len(unmatched) > 0 {
					fmt.Fprintf(&sb, "Skipped (unknown or restricted by operator policy): %s\n", strings.Join(unmatched, ", "))
				}
				if restrictedCount > 0 {
					fmt.Fprintf(&sb, "Note: %d tool(s) are restricted by operator/project policy and cannot be enabled.\n", restrictedCount)
				}
				return strings.TrimSpace(sb.String())
			}

			switch params.Action {
			case "list":
				return fantasy.NewTextResponse(formatStatus("", nil)), nil
			case "enable":
				if len(params.Tools) == 0 {
					return fantasy.NewTextErrorResponse("tools is required for enable"), nil
				}
				matched, unmatched := matchPermitted(params.Tools)
				for _, name := range matched {
					p.active[name] = true
				}
				return fantasy.NewTextResponse(formatStatus(fmt.Sprintf("Enabled %d tool(s): %s", len(matched), strings.Join(matched, ", ")), unmatched)), nil
			case "disable":
				if len(params.Tools) == 0 {
					return fantasy.NewTextErrorResponse("tools is required for disable"), nil
				}
				matched, unmatched := matchPermitted(params.Tools)
				var disabled []string
				keptSelf := false
				for _, name := range matched {
					if name == config.ToolPaletteName {
						keptSelf = true
						continue
					}
					delete(p.active, name)
					disabled = append(disabled, name)
				}
				header := fmt.Sprintf("Disabled %d tool(s): %s", len(disabled), strings.Join(disabled, ", "))
				if keptSelf {
					header += " (tool_palette cannot be disabled)"
				}
				return fantasy.NewTextResponse(formatStatus(header, unmatched)), nil
			case "set":
				matched, unmatched := matchPermitted(params.Tools)
				next := map[string]bool{config.ToolPaletteName: true}
				for _, name := range matched {
					next[name] = true
				}
				p.active = next
				return fantasy.NewTextResponse(formatStatus(fmt.Sprintf("Set active tools (%d matched)", len(matched)), unmatched)), nil
			case "reset":
				p.active = initialPaletteActiveSet(catalog, opts, model)
				return fantasy.NewTextResponse(formatStatus("Reset active tools to defaults.", nil)), nil
			default:
				return fantasy.NewTextErrorResponse(fmt.Sprintf("unknown action %q (expected list, enable, disable, set, or reset)", params.Action)), nil
			}
		},
	)
}
