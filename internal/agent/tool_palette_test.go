package agent

import (
	"context"
	"encoding/json"
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/session"
	"github.com/stretchr/testify/require"
)

func dummyTool(name string) fantasy.AgentTool {
	return fantasy.NewAgentTool(name, "dummy "+name, func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return fantasy.NewTextResponse(name), nil
	})
}

func TestToolPaletteLifecycleAndPolicyEnforcement(t *testing.T) {
	t.Parallel()

	sa := &sessionAgent{
		toolPalettes: csync.NewMap[string, *sessionToolPalette](),
	}
	catalog := []fantasy.AgentTool{
		dummyTool(config.ToolPaletteName),
		dummyTool("view"),
		dummyTool("search"),
		dummyTool("bash"),
		dummyTool("write"),
		dummyTool("lsp_symbols"),
	}
	opts := &config.Options{
		BlockedTools:       []string{"bash"},
		DefaultActiveTools: []string{"view"},
	}
	cfg := &config.Config{Options: opts}
	model := Model{}

	// Initial active set respects DefaultActiveTools + keeps tool_palette.
	initial := sa.filterStepToolsForPalette("sess-1", catalog, catalog, cfg, opts, model, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view"}, toolNames(initial))

	pt := sa.newToolPaletteTool("sess-1", func() []fantasy.AgentTool { return catalog }, func() *config.Config { return cfg }, func() *config.Options { return opts }, func() Model { return model })
	run := func(params ToolPaletteParams) fantasy.ToolResponse {
		t.Helper()
		b, err := json.Marshal(params)
		require.NoError(t, err)
		ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "sess-1")
		resp, err := pt.Run(ctx, fantasy.ToolCall{ID: "tc", Name: config.ToolPaletteName, Input: string(b)})
		require.NoError(t, err)
		return resp
	}

	// Attempt to enable blocked tool "bash" + permitted "search".
	resp := run(ToolPaletteParams{Action: "enable", Tools: []string{"bash", "search"}})
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "Skipped")
	require.Contains(t, resp.Content, "bash")
	afterEnable := sa.filterStepToolsForPalette("sess-1", catalog, catalog, cfg, opts, model, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view", "search"}, toolNames(afterEnable))

	// Attempt to disable tool_palette itself + view.
	resp = run(ToolPaletteParams{Action: "disable", Tools: []string{config.ToolPaletteName, "view"}})
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "cannot be disabled")
	afterDisable := sa.filterStepToolsForPalette("sess-1", catalog, catalog, cfg, opts, model, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "search"}, toolNames(afterDisable))

	// Plan mode enforcement: even if write is enabled in palette, passing only plan-safe stepTools keeps write out.
	run(ToolPaletteParams{Action: "enable", Tools: []string{"write"}})
	planStepTools := []fantasy.AgentTool{dummyTool(config.ToolPaletteName), dummyTool("view"), dummyTool("search")}
	planFiltered := sa.filterStepToolsForPalette("sess-1", planStepTools, catalog, cfg, opts, model, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "search"}, toolNames(planFiltered))

	// Reset restores DefaultActiveTools.
	run(ToolPaletteParams{Action: "reset"})
	afterReset := sa.filterStepToolsForPalette("sess-1", catalog, catalog, cfg, opts, model, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view"}, toolNames(afterReset))
}

func TestToolPaletteLeanBaselineAndModeAutoInclusion(t *testing.T) {
	t.Parallel()

	sa := &sessionAgent{
		toolPalettes: csync.NewMap[string, *sessionToolPalette](),
	}
	var fullCatalog []fantasy.AgentTool
	for _, spec := range config.BuiltinToolSpecs() {
		fullCatalog = append(fullCatalog, dummyTool(spec.Name))
	}
	opts := &config.Options{}
	cfg := &config.Config{Options: opts}

	// Default baseline activates only the 14 core coding tools when tool_palette is present.
	initial := sa.filterStepToolsForPalette("sess-lean", fullCatalog, fullCatalog, cfg, opts, Model{}, session.ModeDefault, false)
	require.ElementsMatch(t, config.DefaultBaselineActiveTools, toolNames(initial))

	// Plan mode auto-surfaces plan lifecycle tools without needing tool_palette.
	inPlan := sa.filterStepToolsForPalette("sess-lean", fullCatalog, fullCatalog, cfg, opts, Model{}, session.ModePlan, false)
	namesInPlan := toolNames(inPlan)
	require.Contains(t, namesInPlan, tools.EnterPlanToolName)
	require.Contains(t, namesInPlan, tools.ExitPlanToolName)
	require.Contains(t, namesInPlan, tools.CompletePlanToolName)
	require.NotContains(t, namesInPlan, tools.UpdateGoalToolName)

	// Active Goal auto-surfaces update_goal.
	inGoal := sa.filterStepToolsForPalette("sess-lean", fullCatalog, fullCatalog, cfg, opts, Model{}, session.ModeDefault, true)
	require.Contains(t, toolNames(inGoal), tools.UpdateGoalToolName)

	// Explicit "*" override activates all permitted tools.
	starOpts := &config.Options{DefaultActiveTools: []string{"*"}}
	starCfg := &config.Config{Options: starOpts}
	starSet := sa.filterStepToolsForPalette("sess-star", fullCatalog, fullCatalog, starCfg, starOpts, Model{}, session.ModeDefault, false)
	require.Len(t, starSet, len(fullCatalog))

	// Sessions without tool_palette (subagents / mock tests) activate all permitted tools
	// even when DefaultActiveTools is configured or the model has a small context window.
	noPalette := []fantasy.AgentTool{dummyTool("view"), dummyTool("fetch"), dummyTool("lsp_symbols"), dummyTool("bash")}
	subOpts := &config.Options{
		DefaultActiveTools: []string{"edit", config.ToolPaletteName},
		BlockedTools:       []string{"bash"},
	}
	subCfg := &config.Config{Options: subOpts}
	smallModel := Model{}
	smallModel.CatalogModel.ContextWindow = 32 * 1024
	full := sa.filterStepToolsForPalette("sess-sub", noPalette, noPalette, subCfg, subOpts, smallModel, session.ModeDefault, false)
	require.ElementsMatch(t, []string{"view", "fetch", "lsp_symbols"}, toolNames(full))
}

func TestToolPaletteAutoEnablesMidSessionMCP(t *testing.T) {
	t.Parallel()

	sa := &sessionAgent{
		toolPalettes: csync.NewMap[string, *sessionToolPalette](),
	}
	cfg := &config.Config{
		Options: &config.Options{},
		MCP: map[string]config.MCPConfig{
			"startup":     {},
			"slow.server": {},
			"disabled_s":  {Disabled: true},
		},
	}
	catalog := []fantasy.AgentTool{
		dummyTool(config.ToolPaletteName),
		dummyTool("view"),
		dummyTool("mcp__startup__ping"),
	}

	// Turn 1: pre-configured startup MCP tool starts inactive.
	t1 := sa.filterStepToolsForPalette("sess-mcp", catalog, catalog, cfg, cfg.Options, Model{}, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view"}, toolNames(t1))

	// Turn 2: slow pre-configured server finishes connecting -> stays inactive.
	catalog = append(catalog, dummyTool("mcp__slow_server__query"))
	t2 := sa.filterStepToolsForPalette("sess-mcp", catalog, catalog, cfg, cfg.Options, Model{}, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view"}, toolNames(t2))

	// Turn 3: new MCP server added mid-session -> auto-enables!
	cfg.MCP["docker"] = config.MCPConfig{}
	catalog = append(catalog, dummyTool("mcp__docker__ps"))
	t3 := sa.filterStepToolsForPalette("sess-mcp", catalog, catalog, cfg, cfg.Options, Model{}, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view", "mcp__docker__ps"}, toolNames(t3))

	// Turn 4: previously disabled server enabled mid-session -> auto-enables!
	cfg.MCP["disabled_s"] = config.MCPConfig{Disabled: false}
	catalog = append(catalog, dummyTool("mcp__disabled_s__run"))
	t4 := sa.filterStepToolsForPalette("sess-mcp", catalog, catalog, cfg, cfg.Options, Model{}, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view", "mcp__docker__ps", "mcp__disabled_s__run"}, toolNames(t4))

	// Turn 5: existing seeded server gains a brand new dynamic tool mid-session -> auto-enables!
	catalog = append(catalog, dummyTool("mcp__startup__added_later"))
	t5 := sa.filterStepToolsForPalette("sess-mcp", catalog, catalog, cfg, cfg.Options, Model{}, session.ModeDefault, false)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view", "mcp__docker__ps", "mcp__disabled_s__run", "mcp__startup__added_later"}, toolNames(t5))

	// Explicitly disabling the dynamic tool sticks on subsequent steps.
	pt := sa.newToolPaletteTool("sess-mcp", func() []fantasy.AgentTool { return catalog }, func() *config.Config { return cfg }, func() *config.Options { return cfg.Options }, func() Model { return Model{} })
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "sess-mcp")
	input, err := json.Marshal(ToolPaletteParams{Action: "disable", Tools: []string{"mcp__docker__ps"}})
	require.NoError(t, err)
	_, err = pt.Run(ctx, fantasy.ToolCall{ID: "tc", Name: config.ToolPaletteName, Input: string(input)})
	require.NoError(t, err)

	t6 := sa.filterStepToolsForPalette("sess-mcp", catalog, catalog, cfg, cfg.Options, Model{}, session.ModeDefault, false)
	require.NotContains(t, toolNames(t6), "mcp__docker__ps")
	require.Contains(t, toolNames(t6), "mcp__startup__added_later")

	// BlockedTools still blocks even dynamically added MCP tools.
	cfg.Options.BlockedTools = []string{"mcp__startup__added_later"}
	t7 := sa.filterStepToolsForPalette("sess-mcp", catalog, catalog, cfg, cfg.Options, Model{}, session.ModeDefault, false)
	require.NotContains(t, toolNames(t7), "mcp__startup__added_later")
}
