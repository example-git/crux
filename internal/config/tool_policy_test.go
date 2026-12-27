package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMatchToolPatternAndGroups(t *testing.T) {
	t.Parallel()

	require.True(t, MatchToolPattern("bash", "bash"))
	require.False(t, MatchToolPattern("bash", "view"))
	require.True(t, MatchToolPattern("mcp__docker__*", "mcp__docker__ps"))
	require.False(t, MatchToolPattern("mcp__docker__*", "mcp__github__list"))
	require.True(t, MatchToolPattern("@readonly", "view"))
	require.False(t, MatchToolPattern("@readonly", "bash"))
	require.True(t, MatchToolPattern("@mcp", "mcp__docker__ps"))
	require.True(t, MatchToolPattern("@mcp", "mcp_docker_ps"))
	require.True(t, MatchToolPattern("@edit", "multiedit"))
}

func TestIsToolPermittedPrecedence(t *testing.T) {
	t.Parallel()

	// Empty lists permit everything.
	opts := &Options{}
	require.True(t, opts.IsToolPermitted("bash"))
	require.True(t, opts.IsToolPermitted("view"))

	// EnabledTools restricts to matching tools plus tool_palette.
	opts = &Options{EnabledTools: []string{"@readonly", "mcp__docker__*"}}
	require.True(t, opts.IsToolPermitted("view"))
	require.True(t, opts.IsToolPermitted("mcp__docker__ps"))
	require.True(t, opts.IsToolPermitted(ToolPaletteName))
	require.False(t, opts.IsToolPermitted("bash"))

	// BlockedTools and legacy DisabledTools always override EnabledTools.
	opts = &Options{
		EnabledTools:  []string{"@readonly", "bash"},
		BlockedTools:  []string{"bash"},
		DisabledTools: []string{"ls"},
	}
	require.False(t, opts.IsToolPermitted("bash"))
	require.False(t, opts.IsToolPermitted("ls"))
	require.True(t, opts.IsToolPermitted("view"))

	// Explicitly blocking tool_palette hides it too.
	opts = &Options{BlockedTools: []string{ToolPaletteName}}
	require.False(t, opts.IsToolPermitted(ToolPaletteName))
}

func TestParseToolListCSV(t *testing.T) {
	t.Parallel()
	require.Nil(t, ParseToolListCSV("  "))
	require.Equal(t, []string{"@readonly", "bash", "mcp__docker__*"}, ParseToolListCSV(" @readonly, bash , mcp__docker__*, bash "))
}

func TestDefaultBaselineAndCatalogSpecs(t *testing.T) {
	t.Parallel()

	require.Len(t, DefaultBaselineActiveTools, 14)
	for _, name := range []string{"view", "ls", "search", "codebase_search", "edit", "multiedit", "write", "bash", "question", "todos", "skill_load", ToolPaletteName, "agent", "lsp_diagnostics"} {
		require.Contains(t, DefaultBaselineActiveTools, name)
	}

	require.True(t, MatchToolPattern("@bg", "job_list"))
	require.True(t, MatchToolPattern("@bg", "task_continue"))
	require.True(t, MatchToolPattern("@bg", "subagent_script"))
	require.True(t, MatchToolPattern("@plan", "enter_plan"))
	require.True(t, MatchToolPattern("@plan", "exit_plan"))
	require.True(t, MatchToolPattern("@plan", "complete_plan"))

	groups := ToolGroupSpecs()
	require.GreaterOrEqual(t, len(groups), 12)
	for _, g := range groups {
		require.NotEmpty(t, g.Name)
		require.NotEmpty(t, g.Summary)
		require.NotEmpty(t, g.Members)
	}

	builtins := BuiltinToolSpecs()
	require.GreaterOrEqual(t, len(builtins), 50)
	var defaultCount int
	for _, spec := range builtins {
		require.NotEmpty(t, spec.Name)
		require.NotEmpty(t, spec.Summary)
		if spec.DefaultActive {
			defaultCount++
		}
	}
	require.Equal(t, len(DefaultBaselineActiveTools), defaultCount)
}
