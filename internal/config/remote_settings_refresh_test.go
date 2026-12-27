package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/env"
	"github.com/stretchr/testify/require"
)

func TestClientSettingsKeysAndControlsPropagation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	presentationKeys := map[string]any{
		"options.tui.delivery_mode":                           "steer",
		"options.tui.compact_mode":                            true,
		"options.tui.transparent":                             true,
		"options.tui.adaptive_theme":                          true,
		"options.notifications":                               "disabled",
		"options.execution_mode":                              ExecutionModeRemote,
		"options.default_connection":                          "ai-pc",
		"options.storage_cleanup.enabled":                     false,
		"options.storage_cleanup.max_total_size_mb":           2048,
		"options.storage_cleanup.task_retention_days":         3,
		"options.storage_cleanup.traffic_retention_days":      5,
		"options.storage_cleanup.snapshot_retention_days":     10,
		"options.storage_cleanup.log_retention_days":          7,
		"options.storage_cleanup.archived_session_prune_days": 30,
	}
	for k, v := range presentationKeys {
		require.True(t, ClientPresentationSetting(k), k)
		require.True(t, ClientRuntimeSetting(k), k)
		require.NoError(t, ValidateClientRuntimeSetting(k, v), k)
	}

	controlKeys := map[string]any{
		"options.network_tracing":               true,
		"options.enabled_tools":                 []string{"view", "bash"},
		"options.blocked_tools":                 []string{"imagegen"},
		"options.default_active_tools":          []string{"view", "tool_palette"},
		"permissions.disable_command_blocklist": true,
		"permissions.allow_metadata_fetch":      true,
		"permissions.allowed_commands":          []string{"curl"},
		"permissions.safe_commands":             []string{"docker ps"},
		"permissions.blocked_commands":          []string{"rm -rf /"},
	}
	for k, v := range controlKeys {
		require.False(t, ClientPresentationSetting(k), k)
		require.True(t, ClientRuntimeSetting(k), k)
		require.NoError(t, ValidateClientRuntimeSetting(k, v), k)
	}

	require.Error(t, ValidateClientRuntimeSetting("options.execution_mode", "bogus"))
	require.Error(t, ValidateClientRuntimeSetting("options.storage_cleanup.task_retention_days", -1))
	require.Error(t, ValidateClientRuntimeSetting("options.tui.adaptive_theme", "yes"))
	require.Error(t, ValidateClientRuntimeSetting("permissions.disable_command_blocklist", "yes"))

	store, _, _, _ := setupReloadPluginStore(t)
	require.NoError(t, store.SetConfigFields(ScopeGlobal, map[string]any{
		"options.network_tracing":               true,
		"options.enabled_tools":                 []string{"view", "bash"},
		"options.blocked_tools":                 []string{"imagegen"},
		"options.default_active_tools":          []string{"view", "tool_palette"},
		"permissions.disable_command_blocklist": true,
		"permissions.allow_metadata_fetch":      true,
		"permissions.allowed_commands":          []string{"curl"},
		"permissions.safe_commands":             []string{"docker ps"},
		"permissions.blocked_commands":          []string{"custom-ban"},
	}))
	proposal, err := store.CollectRemoteRuntime(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, proposal.Controls.NetworkTracing)
	require.Equal(t, []string{"view", "bash"}, proposal.Controls.EnabledTools)
	require.Equal(t, []string{"imagegen"}, proposal.Controls.BlockedTools)
	require.Equal(t, []string{"view", "tool_palette"}, proposal.Controls.DefaultActiveTools)
	require.NotNil(t, proposal.Controls.Permissions)
	require.True(t, proposal.Controls.Permissions.CommandBlocklistDisabled())
	require.True(t, proposal.Controls.Permissions.MetadataFetchAllowed())
	require.Equal(t, []string{"curl"}, proposal.Controls.Permissions.AllowedCommands)
	require.Equal(t, []string{"docker ps"}, proposal.Controls.Permissions.SafeCommands)
	require.Equal(t, []string{"custom-ban"}, proposal.Controls.Permissions.BlockedCommands)

	root := t.TempDir()
	receiver, err := CompileRemoteRuntime(root, filepath.Join(root, "data"), false, proposal, strings.Repeat("a", 64), env.NewFromMap(map[string]string{}))
	require.NoError(t, err)
	require.True(t, receiver.Config().Options.NetworkTracing)
	require.Equal(t, []string{"view", "bash"}, receiver.Config().Options.EnabledTools)
	require.Equal(t, []string{"imagegen"}, receiver.Config().Options.BlockedTools)
	require.Equal(t, []string{"view", "tool_palette"}, receiver.Config().Options.DefaultActiveTools)
	require.NotNil(t, receiver.Config().Permissions)
	require.True(t, receiver.Config().Permissions.CommandBlocklistDisabled())
	require.True(t, receiver.Config().Permissions.MetadataFetchAllowed())

	// WithClientPresentation copies execution_mode, default_connection, and storage_cleanup.
	enabled := false
	maxMB := 4096
	local := &Config{Options: &Options{
		ExecutionMode:     ExecutionModeRemote,
		DefaultConnection: "ai-pc",
		StorageCleanup:    &StorageCleanupConfig{Enabled: &enabled, MaxTotalSizeMB: &maxMB},
	}}
	merged := receiver.Config().WithClientPresentation(local)
	require.Equal(t, ExecutionModeRemote, merged.Options.ExecutionMode)
	require.Equal(t, "ai-pc", merged.Options.DefaultConnection)
	require.NotNil(t, merged.Options.StorageCleanup)
	require.False(t, merged.Options.StorageCleanup.IsEnabled())
	require.Equal(t, 4096, merged.Options.StorageCleanup.EffectiveMaxTotalSizeMB())
}

func TestRefreshIdentityDigestIgnoresGeminiProjectIDTransition(t *testing.T) {
	emptyProject := ""
	resolvedProject := "resolved-gcp-project"
	before := RemoteProviderDefinition{
		Config:          ProviderConfig{ID: "gemini-ag", BaseURL: "https://example.invalid"},
		GeminiProjectID: &emptyProject,
	}
	after := RemoteProviderDefinition{
		Config:          ProviderConfig{ID: "gemini-ag", BaseURL: "https://example.invalid"},
		GeminiProjectID: &resolvedProject,
	}
	dBefore, err := before.RefreshIdentityDigest()
	require.NoError(t, err)
	dAfter, err := after.RefreshIdentityDigest()
	require.NoError(t, err)
	require.Equal(t, dBefore, dAfter, "credential-derived GeminiProjectID change must not reject OAuth refresh completion")

	changed := after
	changed.Config.BaseURL = "https://other.invalid"
	dChanged, err := changed.RefreshIdentityDigest()
	require.NoError(t, err)
	require.NotEqual(t, dBefore, dChanged, "real provider definition edits must still invalidate refresh identity")
}
