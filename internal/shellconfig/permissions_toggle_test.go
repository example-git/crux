package shellconfig

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPermissionsShellConfigToggles(t *testing.T) {
	t.Parallel()

	rc := filepath.Join(t.TempDir(), "cruxrc")
	script := `
permissions allow bash
permissions unblock curl systemctl
permissions block rm
permissions safe "docker ps"
permissions blocklist off
permissions allow-metadata-fetch on
`
	raw, err := LoadShellConfig(context.Background(), rc, []byte(script))
	require.NoError(t, err)

	var data map[string]any
	require.NoError(t, json.Unmarshal(raw, &data))

	perms, ok := data["permissions"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []any{"bash"}, perms["allowed_tools"])
	require.Equal(t, []any{"curl", "systemctl"}, perms["allowed_commands"])
	require.Equal(t, []any{"rm"}, perms["blocked_commands"])
	require.Equal(t, []any{"docker ps"}, perms["safe_commands"])
	require.Equal(t, true, perms["disable_command_blocklist"])
	require.Equal(t, true, perms["allow_metadata_fetch"])
}
