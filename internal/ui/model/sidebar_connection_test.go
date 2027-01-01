package model

import (
	"image"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/workspace"
	"github.com/stretchr/testify/require"
)

type endpointTestWorkspace struct {
	*authoritySessionWorkspace
	endpoint workspace.EndpointInfo
	cfg      *config.Config
}

func (w *endpointTestWorkspace) EndpointInfo() workspace.EndpointInfo {
	return w.endpoint
}

func (w *endpointTestWorkspace) Config() *config.Config {
	if w.cfg == nil {
		w.cfg = &config.Config{
			Options:   &config.Options{TUI: &config.TUIOptions{}},
			Providers: csync.NewMap[string, config.ProviderConfig](),
			Models:    map[config.SelectedModelType]config.SelectedModel{config.SelectedModelTypeLarge: {Provider: "exact-provider"}},
		}
	}
	return w.cfg
}

func TestSidebarConnectionMinimalistRemote(t *testing.T) {
	ui, base := newAuthoritySessionUI(t, "ws-remote")
	base.authority = &config.RemoteAuthority{
		Mode:      "client",
		Principal: strings.Repeat("7d26de8c", 8),
		Revision:  1,
		Accounts: []config.RemoteAccountIdentity{
			{ProviderID: "exact-provider", AccountID: "fbf66919-134b-4ef4-a871-9d1801809fde"},
		},
	}
	ws := &endpointTestWorkspace{
		authoritySessionWorkspace: base,
		endpoint: workspace.EndpointInfo{
			Mode:             workspace.EndpointRemote,
			ConnectionName:   "example-standardpc.local",
			Address:          "tcp://192.168.1.117:9090",
			WorkspaceID:      "ws-remote",
			ConnectedClients: 2,
		},
	}
	ui.com.Workspace = ws
	ui.session = &session.Session{ID: "sess-1", Title: "Remote session"}
	ui.layout.sidebar = image.Rect(0, 0, 32, 40)

	rendered := ansi.Strip(ui.workspaceConnectionInfo(28))
	lines := strings.Split(rendered, "\n")
	require.Len(t, lines, 3)
	require.Contains(t, lines[0], "example-standardpc.local")
	require.Contains(t, lines[1], "192.168.1.117:9090")
	require.Contains(t, lines[2], "Users: 2")
	for _, line := range lines {
		require.LessOrEqual(t, ansi.StringWidth(line), 28)
	}
	for _, unwanted := range []string{
		"Mode:",
		"Connection:",
		"Server:",
		"Link:",
		"Client fingerprint:",
		"Credentials:",
		"Selected account:",
		"Client providers",
		"tcp://",
	} {
		require.NotContains(t, rendered, unwanted)
	}

	ui.updateSidebarScrollState()
	sidebar := ansi.Strip(ui.sidebarContent)
	require.Contains(t, sidebar, "Connection")
	require.Contains(t, sidebar, "Users: 2")
	require.NotContains(t, sidebar, "Client fingerprint:")

	// Degraded transition updates immediately with zero workspace IO.
	_ = ui.handleConnectionEvent(workspace.ConnectionEvent{
		Source:      ws,
		WorkspaceID: "ws-remote",
		State:       workspace.ConnectionDegraded,
	})
	sidebar = ansi.Strip(ui.sidebarContent)
	require.Contains(t, sidebar, "Reconnecting…")
	require.NotContains(t, sidebar, "Users: 2")
	require.Empty(t, base.reads)

	// Recovered transition restores live user count.
	_ = ui.handleConnectionEvent(workspace.ConnectionEvent{
		Source:      ws,
		WorkspaceID: "ws-remote",
		State:       workspace.ConnectionRecovered,
	})
	require.Contains(t, ansi.Strip(ui.sidebarContent), "Users: 2")

	// PresenceEvent refreshes the rendered user count with zero workspace IO.
	ws.endpoint.ConnectedClients = 3
	_, _ = ui.Update(workspace.PresenceEvent{
		Source:           ws,
		WorkspaceID:      "ws-remote",
		ConnectedClients: 3,
	})
	require.Contains(t, ansi.Strip(ui.sidebarContent), "Users: 3")
	require.Empty(t, base.reads)
}

func TestSidebarConnectionMinimalistLocalDaemon(t *testing.T) {
	ui, base := newAuthoritySessionUI(t, "ws-local")
	ws := &endpointTestWorkspace{
		authoritySessionWorkspace: base,
		endpoint: workspace.EndpointInfo{
			Mode:             workspace.EndpointLocalDaemon,
			Address:          "unix:///var/folders/xx/crux-501.sock",
			WorkspaceID:      "ws-local",
			ConnectedClients: 1,
		},
	}
	ui.com.Workspace = ws

	rendered := ansi.Strip(ui.workspaceConnectionInfo(28))
	lines := strings.Split(rendered, "\n")
	require.Len(t, lines, 3)
	require.Contains(t, lines[0], "local-daemon")
	require.Contains(t, lines[1], "crux-501.sock")
	require.Contains(t, lines[2], "Users: 1")
	require.NotContains(t, rendered, "unix://")
	require.NotContains(t, rendered, "/var/folders/")
}
