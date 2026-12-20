package providerplugin

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManagerUninstallRemovesBundleAndAllowsReinstall(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	manager, err := NewManager(t.Context(), DefaultPaths(dataDir, cacheDir))
	require.NoError(t, err)
	defer manager.Close()

	source, err := filepath.Abs(filepath.Join("..", "..", "docs", "provider-plugins", "examples", "minimal.plugin"))
	require.NoError(t, err)

	snap, err := manager.Install(t.Context(), InstallRequest{Source: source, Trust: true})
	require.NoError(t, err)
	require.Len(t, snap.Plugins, 1)
	require.Equal(t, StateRegistered, snap.Plugins[0].State)

	// Path traversal targets are rejected.
	_, err = manager.Uninstall(t.Context(), "../minimal.plugin", UninstallRequest{RevokeTrust: true})
	require.Error(t, err)

	// Uninstall by provider ID removes the bundle and updates the snapshot.
	res, err := manager.Uninstall(t.Context(), "example-echo", UninstallRequest{RevokeTrust: true})
	require.NoError(t, err)
	require.Equal(t, "example.echo", res.RemovedPluginID)
	require.Equal(t, "example-echo", res.RemovedProviderID)
	require.Empty(t, res.Snapshot.Plugins)

	// Missing plugin returns ErrPluginMissing.
	_, err = manager.Uninstall(t.Context(), "example-echo", UninstallRequest{RevokeTrust: true})
	require.ErrorIs(t, err, ErrPluginMissing)

	// Re-installing after uninstall succeeds cleanly.
	snap, err = manager.Install(t.Context(), InstallRequest{Source: source, Trust: true})
	require.NoError(t, err)
	require.Len(t, snap.Plugins, 1)
	require.Equal(t, StateRegistered, snap.Plugins[0].State)
}
