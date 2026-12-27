package dialog

import (
	"testing"

	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/workspace"
	"github.com/stretchr/testify/require"
)

func TestServerConnectionsTabsAndDraw(t *testing.T) {
	t.Parallel()
	theme := styles.ThemeForProvider("")
	d := NewServerConnections(&common.Common{Styles: &theme}, ServerTabConnections)

	d.HandleMsg(scConnectionsLoadedMsg{
		items: []connection.Summary{{Name: "lab-01", Address: "tcp://192.0.2.10:9090"}},
		probes: map[string]connection.ProbeResult{
			"lab-01": {Name: "lab-01", Authorized: true, Reachable: true},
		},
	})
	d.HandleMsg(scClientsLoadedMsg{
		records: []connection.AuthorizationRecord{{Name: "laptop", Fingerprint: "abcdef1234567890", Authorized: true, LiveUseState: "idle"}},
		ifaces:  []connection.NetworkInterfaceAddr{{Interface: "en0", IP: "192.0.2.10"}},
	})

	area := uv.Rect(0, 0, 110, 32)
	for i, k := range []string{"1", "2", "3", "4"} {
		d.HandleMsg(tea.KeyPressMsg{Code: rune(k[0]), Text: k})
		require.Equal(t, ServerConnectionsTab(i), d.tab)
		scr := uv.NewScreenBuffer(110, 32)
		require.Nil(t, d.Draw(scr, area))
	}
	require.True(t, d.FullScreen())
	require.Len(t, d.tabSpans, 4)
	target := d.tabSpans[int(ServerTabLocalDaemon)]
	require.True(t, d.PointerAt(target.Min.X, target.Min.Y))
	d.HandleMsg(tea.MouseClickMsg{X: target.Min.X, Y: target.Min.Y, Button: uv.MouseLeft})
	require.Equal(t, ServerTabLocalDaemon, d.tab)
}

func TestServerConnectionsWorkspaceQuickSwitch(t *testing.T) {
	t.Parallel()
	theme := styles.ThemeForProvider("")
	d := NewServerConnections(&common.Common{Styles: &theme}, ServerTabWorkspaces)

	// Row 0 -> Local In-Process
	act := d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	sw, ok := act.(ActionSwitchWorkspaceTarget)
	require.True(t, ok)
	require.Equal(t, workspace.EndpointInProcess, sw.Mode)

	// Row 1 -> Local Persistent Daemon
	d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	act = d.HandleMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	sw, ok = act.(ActionSwitchWorkspaceTarget)
	require.True(t, ok)
	require.Equal(t, workspace.EndpointLocalDaemon, sw.Mode)
	require.Equal(t, config.ExecutionModeInProcess, d.execMode)
}
