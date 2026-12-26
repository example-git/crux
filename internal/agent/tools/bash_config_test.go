package tools

import (
	"testing"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/shell"
	"github.com/stretchr/testify/require"
)

func boolPtr(v bool) *bool { return &v }

func isBlockedBy(fns []shell.BlockFunc, args []string) bool {
	for _, fn := range fns {
		if fn(args) {
			return true
		}
	}
	return false
}

func TestResolveBlockFuncsConfigurableToggles(t *testing.T) {
	t.Parallel()

	// Default blocks curl and brew install.
	defaultFns, defaultBanned := resolveBlockFuncs(nil)
	require.Contains(t, defaultBanned, "curl")
	require.True(t, isBlockedBy(defaultFns, []string{"curl", "https://example.com"}))
	require.True(t, isBlockedBy(defaultFns, []string{"brew", "install", "jq"}))

	// Unblocking specific commands removes both command and argument blockers.
	unblockedFns, unblockedBanned := resolveBlockFuncs(&config.Permissions{
		AllowedCommands: []string{"curl", "brew"},
		BlockedCommands: []string{"custom-danger"},
	})
	require.NotContains(t, unblockedBanned, "curl")
	require.Contains(t, unblockedBanned, "custom-danger")
	require.False(t, isBlockedBy(unblockedFns, []string{"curl", "https://example.com"}))
	require.False(t, isBlockedBy(unblockedFns, []string{"brew", "install", "jq"}))
	require.True(t, isBlockedBy(unblockedFns, []string{"wget", "https://example.com"}))
	require.True(t, isBlockedBy(unblockedFns, []string{"custom-danger"}))

	// Disabling the built-in blocklist clears all default bans while still
	// honoring explicit user-added BlockedCommands.
	disabledFns, disabledBanned := resolveBlockFuncs(&config.Permissions{
		DisableCommandBlocklist: boolPtr(true),
		BlockedCommands:         []string{"only-this"},
	})
	require.Equal(t, []string{"only-this"}, disabledBanned)
	require.False(t, isBlockedBy(disabledFns, []string{"curl", "https://example.com"}))
	require.False(t, isBlockedBy(disabledFns, []string{"systemctl", "restart", "nginx"}))
	require.False(t, isBlockedBy(disabledFns, []string{"brew", "install", "jq"}))
	require.True(t, isBlockedBy(disabledFns, []string{"only-this"}))

	// Fully disabled with no custom blocks => empty block func list.
	allOffFns, allOffBanned := resolveBlockFuncs(&config.Permissions{
		DisableCommandBlocklist: boolPtr(true),
	})
	require.Empty(t, allOffBanned)
	require.Empty(t, allOffFns)
}

func TestResolveSafeCommands(t *testing.T) {
	t.Parallel()

	cmds := resolveSafeCommands(&config.Permissions{
		SafeCommands: []string{"docker ps", "kubectl get"},
	})
	require.Contains(t, cmds, "docker ps")
	require.Contains(t, cmds, "kubectl get")
	require.Contains(t, cmds, "git status")
}
