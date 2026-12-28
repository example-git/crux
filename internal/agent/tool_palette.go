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
	"github.com/example-git/crux/internal/mcpname"
	"github.com/example-git/crux/internal/session"
)

type ToolPaletteParams struct {
	Action string   `json:"action" enum:"list,enable,disable,set,reset" description:"Action to perform: list available/active tools, enable tools, disable tools, set the exact active tool list, or reset to defaults"`
	Tools  []string `json:"tools,omitempty" description:"Tool names, * globs (e.g. mcp__docker__*), or @group aliases (@bg, @edit, @exec, @lsp, @mcp, @memory, @plan, @project, @readonly, @subagent, @traffic, @web)"`
}

type sessionToolPalette struct {
	mu                sync.Mutex
	active            map[string]bool
	initialized       bool
	initialMCPServers map[string]bool
	seededMCPServers  map[string]bool
	knownMCPTools     map[string]bool
	dynamicMCPTools   map[string]bool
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

func catalogHasToolPalette(catalog []fantasy.AgentTool) bool {
	for _, t := range catalog {
		if t.Info().Name == config.ToolPaletteName {
			return true
		}
	}
	return false
}

func enabledMCPServers(cfg *config.Config) map[string]bool {
	out := make(map[string]bool)
	if cfg == nil {
		return out
	}
	for name, mcpCfg := range cfg.MCP {
		if mcpCfg.Disabled {
			continue
		}
		out[mcpname.ServerSegment(name)] = true
	}
	return out
}

func initialPaletteActiveSet(catalog []fantasy.AgentTool, opts *config.Options, model Model) map[string]bool {
	active := make(map[string]bool, len(catalog))
	if !catalogHasToolPalette(catalog) {
		// Sessions without tool_palette (such as subagents) cannot re-enable
		// hidden tools, so activate every permitted tool in their catalog.
		for _, t := range catalog {
			active[t.Info().Name] = true
		}
		return active
	}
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
		if slices.Contains(config.DefaultBaselineActiveTools, name) {
			active[name] = true
		}
	}
	return active
}

func (p *sessionToolPalette) ensureMapsLocked() {
	if p.active == nil {
		p.active = make(map[string]bool)
	}
	if p.initialMCPServers == nil {
		p.initialMCPServers = make(map[string]bool)
	}
	if p.seededMCPServers == nil {
		p.seededMCPServers = make(map[string]bool)
	}
	if p.knownMCPTools == nil {
		p.knownMCPTools = make(map[string]bool)
	}
	if p.dynamicMCPTools == nil {
		p.dynamicMCPTools = make(map[string]bool)
	}
}

func (p *sessionToolPalette) initLocked(catalog []fantasy.AgentTool, cfg *config.Config, opts *config.Options, model Model) {
	p.active = initialPaletteActiveSet(catalog, opts, model)
	p.initialMCPServers = enabledMCPServers(cfg)
	p.seededMCPServers = make(map[string]bool)
	p.knownMCPTools = make(map[string]bool)
	p.dynamicMCPTools = make(map[string]bool)
	for _, t := range catalog {
		name := t.Info().Name
		if parts, ok := mcpname.Parse(name); ok {
			p.initialMCPServers[parts.Server] = true
			p.seededMCPServers[parts.Server] = true
			p.knownMCPTools[name] = true
		}
	}
	p.initialized = true
}

func (p *sessionToolPalette) reconcileDynamicMCPLocked(catalog []fantasy.AgentTool, cfg *config.Config, opts *config.Options) {
	p.ensureMapsLocked()
	if cfg != nil {
		currentEnabled := enabledMCPServers(cfg)
		for srv := range p.initialMCPServers {
			if !currentEnabled[srv] {
				delete(p.initialMCPServers, srv)
			}
		}
		for srv := range p.seededMCPServers {
			if !currentEnabled[srv] {
				delete(p.seededMCPServers, srv)
			}
		}
		for name := range p.knownMCPTools {
			parts, ok := mcpname.Parse(name)
			if !ok || !currentEnabled[parts.Server] {
				delete(p.knownMCPTools, name)
				delete(p.dynamicMCPTools, name)
				delete(p.active, name)
			}
		}
	}

	var defaultActive []string
	if opts != nil {
		defaultActive = opts.DefaultActiveTools
	}

	grouped := make(map[string][]string)
	for _, t := range catalog {
		name := t.Info().Name
		if !opts.IsToolPermitted(name) {
			continue
		}
		parts, ok := mcpname.Parse(name)
		if !ok {
			continue
		}
		grouped[parts.Server] = append(grouped[parts.Server], name)
	}

	for srv, names := range grouped {
		if p.initialMCPServers[srv] && !p.seededMCPServers[srv] {
			// Pre-configured startup MCP server finishing async connect: keep inactive by default.
			p.seededMCPServers[srv] = true
			for _, name := range names {
				p.knownMCPTools[name] = true
				if len(defaultActive) > 0 && config.MatchAnyToolPattern(defaultActive, name) {
					p.active[name] = true
				}
			}
			continue
		}
		// Either a mid-session added/enabled MCP server (!initialMCPServers[srv])
		// or a new tool dynamically added to an already-seeded server (e.g. tools/list_changed).
		p.seededMCPServers[srv] = true
		for _, name := range names {
			if p.knownMCPTools[name] {
				continue
			}
			p.knownMCPTools[name] = true
			p.dynamicMCPTools[name] = true
			p.active[name] = true
		}
	}
}

func isPlanLifecycleTool(name string) bool {
	switch name {
	case tools.EnterPlanToolName, tools.ExitPlanToolName, tools.CompletePlanToolName:
		return true
	default:
		return false
	}
}

func (a *sessionAgent) filterStepToolsForPalette(sessionID string, stepTools []fantasy.AgentTool, fullCatalog []fantasy.AgentTool, cfg *config.Config, opts *config.Options, model Model, mode session.Mode, goalActive bool) []fantasy.AgentTool {
	if opts == nil && cfg != nil {
		opts = cfg.Options
	}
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
		p.initLocked(fullCatalog, cfg, opts, model)
	} else {
		p.reconcileDynamicMCPLocked(fullCatalog, cfg, opts)
	}
	active := p.active
	p.mu.Unlock()

	inPlan := mode.IsPlan()
	out := make([]fantasy.AgentTool, 0, len(permitted))
	for _, t := range permitted {
		name := t.Info().Name
		if name == config.ToolPaletteName || active[name] || (inPlan && isPlanLifecycleTool(name)) || (goalActive && name == tools.UpdateGoalToolName) {
			out = append(out, t)
		}
	}
	return out
}

func sameAgentToolNames(a, b []fantasy.AgentTool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Info().Name != b[i].Info().Name {
			return false
		}
	}
	return true
}

func (c *coordinator) newCoordinatorToolPaletteTool() fantasy.AgentTool {
	return fantasy.NewAgentTool(
		config.ToolPaletteName,
		"Inspect and manage which permitted tools are active in subsequent steps of this session. Only core coding tools start active by default (specialized packs start inactive to save context; mid-session added MCP servers/tools auto-enable). Supports exact tool names, * globs (e.g. mcp__docker__*), and @group aliases (@bg, @edit, @exec, @lsp, @mcp, @memory, @plan, @project, @readonly, @subagent, @traffic, @web). Operator-blocked tools cannot be enabled, and tool_palette cannot be disabled.",
		func(ctx context.Context, params ToolPaletteParams, tc fantasy.ToolCall) (fantasy.ToolResponse, error) {
			sa, ok := c.currentAgent.(*sessionAgent)
			if !ok || sa == nil {
				return fantasy.NewTextErrorResponse("tool_palette is unavailable in this session"), nil
			}
			rt := sa.runtimeForContext(ctx)
			inner := sa.newToolPaletteTool(
				"",
				func() []fantasy.AgentTool { return rt.Tools },
				func() *config.Config {
					if cfg := rt.Snapshot.Config(); cfg != nil {
						return cfg
					}
					return c.cfg.Config()
				},
				func() *config.Options {
					if cfg := rt.Snapshot.Config(); cfg != nil {
						return cfg.Options
					}
					return c.cfg.Config().Options
				},
				func() Model { return rt.LargeModel },
			)
			return inner.Run(ctx, tc)
		},
	)
}

func (a *sessionAgent) newToolPaletteTool(_ string, fullCatalogFn func() []fantasy.AgentTool, cfgFn func() *config.Config, optsFn func() *config.Options, modelFn func() Model) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		config.ToolPaletteName,
		"Inspect and manage which permitted tools are active in subsequent steps of this session. Only core coding tools start active by default (specialized packs start inactive to save context; mid-session added MCP servers/tools auto-enable). Supports exact tool names, * globs (e.g. mcp__docker__*), and @group aliases (@bg, @edit, @exec, @lsp, @mcp, @memory, @plan, @project, @readonly, @subagent, @traffic, @web). Operator-blocked tools cannot be enabled, and tool_palette cannot be disabled.",
		func(ctx context.Context, params ToolPaletteParams, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			sessionID := tools.GetSessionFromContext(ctx)
			catalog := fullCatalogFn()
			var cfg *config.Config
			if cfgFn != nil {
				cfg = cfgFn()
			}
			var opts *config.Options
			if optsFn != nil {
				opts = optsFn()
			} else if cfg != nil {
				opts = cfg.Options
			}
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
				p.initLocked(catalog, cfg, opts, model)
			} else {
				p.reconcileDynamicMCPLocked(catalog, cfg, opts)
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
				next := initialPaletteActiveSet(catalog, opts, model)
				for name := range p.dynamicMCPTools {
					if opts.IsToolPermitted(name) && slices.Contains(permittedNames, name) {
						next[name] = true
					}
				}
				p.active = next
				return fantasy.NewTextResponse(formatStatus("Reset active tools to defaults.", nil)), nil
			default:
				return fantasy.NewTextErrorResponse(fmt.Sprintf("unknown action %q (expected list, enable, disable, set, or reset)", params.Action)), nil
			}
		},
	)
}
