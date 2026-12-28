package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/connection"
	"github.com/stretchr/testify/require"
)

func TestServerResetCommandAndConnectionsBulkRemove(t *testing.T) {
	homeDir := t.TempDir()
	dataDir := filepath.Join(homeDir, "data", "crux")
	cfgDir := filepath.Join(homeDir, "cfg", "crux")
	require.NoError(t, os.MkdirAll(dataDir, 0o700))
	require.NoError(t, os.MkdirAll(cfgDir, 0o700))

	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("LOCALAPPDATA", filepath.Join(homeDir, "data"))
	t.Setenv("CRUX_GLOBAL_DATA", dataDir)
	t.Setenv("CRUX_GLOBAL_CONFIG", cfgDir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(homeDir, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeDir, "cfg"))
	t.Setenv("AI_CLI_DIR", homeDir)

	prevAllConfig := serverResetAllConfig
	prevKeepService := serverResetKeepService
	prevResetForce := serverResetForce
	prevRmAll := connectionsRemoveAll
	prevRmOffline := connectionsRemoveOffline
	prevRmForce := connectionsRemoveForce
	t.Cleanup(func() {
		serverResetAllConfig = prevAllConfig
		serverResetKeepService = prevKeepService
		serverResetForce = prevResetForce
		connectionsRemoveAll = prevRmAll
		connectionsRemoveOffline = prevRmOffline
		connectionsRemoveForce = prevRmForce
	})

	ctx := context.Background()
	serverCode, err := connection.EnsureServerIdentity(ctx)
	require.NoError(t, err)
	_, clientCode, err := connection.Add(ctx, "box-1", "tcp://127.0.0.1:19301", serverCode)
	require.NoError(t, err)
	_, _, err = connection.Add(ctx, "box-2", "tcp://127.0.0.1:19302", serverCode)
	require.NoError(t, err)
	require.NoError(t, connection.AuthorizeClient(ctx, "laptop", clientCode))

	// Non-interactive server reset requires --force.
	serverResetAllConfig = false
	serverResetKeepService = true
	serverResetForce = false
	serverResetCmd.SetIn(strings.NewReader(""))
	serverResetCmd.SetOut(&bytes.Buffer{})
	serverResetCmd.SetErr(&bytes.Buffer{})
	err = serverResetCmd.RunE(serverResetCmd, nil)
	require.ErrorContains(t, err, "--force")

	// Server-only reset clears server identity & clients while keeping box-1/box-2.
	serverResetForce = true
	var out bytes.Buffer
	serverResetCmd.SetOut(&out)
	require.NoError(t, serverResetCmd.RunE(serverResetCmd, nil))
	require.Contains(t, out.String(), "server-identity=true")
	require.Contains(t, out.String(), "authorized=1")
	_, hasServer, err := connection.ServerIdentity(ctx)
	require.NoError(t, err)
	require.False(t, hasServer)
	conns, err := connection.List(ctx)
	require.NoError(t, err)
	require.Len(t, conns, 2)

	// Bulk remove multiple names in one call.
	connectionsRemoveAll = false
	connectionsRemoveOffline = false
	connectionsRemoveForce = false
	out.Reset()
	connectionsRemoveCmd.SetOut(&out)
	require.NoError(t, connectionsRemoveCmd.RunE(connectionsRemoveCmd, []string{"box-1", "box-2"}))
	require.Contains(t, out.String(), "Removed 2 saved connection(s)")
	conns, err = connection.List(ctx)
	require.NoError(t, err)
	require.Empty(t, conns)

	// Full reset (--all-config --force) backs up and resets global user config.
	serverCode, err = connection.EnsureServerIdentity(ctx)
	require.NoError(t, err)
	_, _, err = connection.Add(ctx, "box-3", "tcp://127.0.0.1:19303", serverCode)
	require.NoError(t, err)
	dataJSON := filepath.Join(dataDir, "crux.json")
	require.NoError(t, os.WriteFile(dataJSON, []byte(`{"options":{"execution_mode":"remote"}}`), 0o600))

	serverResetAllConfig = true
	serverResetForce = true
	out.Reset()
	serverResetCmd.SetOut(&out)
	require.NoError(t, serverResetCmd.RunE(serverResetCmd, nil))
	require.Contains(t, out.String(), "Backed up and reset 1 user config file(s)")
	_, statErr := os.Stat(dataJSON)
	require.True(t, os.IsNotExist(statErr))
	conns, err = connection.List(ctx)
	require.NoError(t, err)
	require.Empty(t, conns)
}
