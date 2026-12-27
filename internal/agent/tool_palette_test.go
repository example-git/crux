package agent

import (
	"context"
	"encoding/json"
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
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
	model := Model{}

	// Initial active set respects DefaultActiveTools + keeps tool_palette.
	initial := sa.filterStepToolsForPalette("sess-1", catalog, catalog, opts, model)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view"}, toolNames(initial))

	pt := sa.newToolPaletteTool("sess-1", func() []fantasy.AgentTool { return catalog }, func() *config.Options { return opts }, func() Model { return model })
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
	afterEnable := sa.filterStepToolsForPalette("sess-1", catalog, catalog, opts, model)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view", "search"}, toolNames(afterEnable))

	// Attempt to disable tool_palette itself + view.
	resp = run(ToolPaletteParams{Action: "disable", Tools: []string{config.ToolPaletteName, "view"}})
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "cannot be disabled")
	afterDisable := sa.filterStepToolsForPalette("sess-1", catalog, catalog, opts, model)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "search"}, toolNames(afterDisable))

	// Plan mode enforcement: even if write is enabled in palette, passing only plan-safe stepTools keeps write out.
	run(ToolPaletteParams{Action: "enable", Tools: []string{"write"}})
	planStepTools := []fantasy.AgentTool{dummyTool(config.ToolPaletteName), dummyTool("view"), dummyTool("search")}
	planFiltered := sa.filterStepToolsForPalette("sess-1", planStepTools, catalog, opts, model)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "search"}, toolNames(planFiltered))

	// Reset restores DefaultActiveTools.
	run(ToolPaletteParams{Action: "reset"})
	afterReset := sa.filterStepToolsForPalette("sess-1", catalog, catalog, opts, model)
	require.ElementsMatch(t, []string{config.ToolPaletteName, "view"}, toolNames(afterReset))
}
