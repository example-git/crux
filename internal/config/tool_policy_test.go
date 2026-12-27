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
