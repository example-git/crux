package dialog

import (
	"context"
	"testing"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestServerConnectionsQuickDeleteShortcutsAndReset(t *testing.T) {
	t.Setenv("AI_CLI_DIR", t.TempDir())
	t.Setenv("CRUX_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUX_GLOBAL_CONFIG", t.TempDir())
	ctx := context.Background()

	serverCode, err := connection.EnsureServerIdentity(ctx)
	require.NoError(t, err)
	_, _, err = connection.Add(ctx, "alpha", "tcp://127.0.0.1:19201", serverCode)
	require.NoError(t, err)
	_, _, err = connection.Add(ctx, "beta", "tcp://127.0.0.1:19202", serverCode)
	require.NoError(t, err)
	_, _, err = connection.Add(ctx, "gamma", "tcp://127.0.0.1:19203", serverCode)
	require.NoError(t, err)

	theme := styles.ThemeForProvider("")
	d := NewServerConnections(&common.Common{Styles: &theme}, ServerTabConnections)
	d.HandleMsg(scConnectionsLoadedMsg{
		items: []connection.Summary{
			{Name: "alpha", Address: "tcp://127.0.0.1:19201"},
			{Name: "beta", Address: "tcp://127.0.0.1:19202"},
			{Name: "gamma", Address: "tcp://127.0.0.1:19203"},
		},
		probes: map[string]connection.ProbeResult{
			"alpha": {Name: "alpha", Authorized: true, Reachable: true},
			"beta":  {Name: "beta", Authorized: false, Reachable: false},
			"gamma": {Name: "gamma", Authorized: false, Reachable: false},
		},
	})

	area := termbuf.Rect(0, 0, 120, 30)
	scr := termbuf.NewScreenBuffer(120, 30)
	d.Draw(scr, area)
	require.Len(t, d.deleteSpans, 3)

	// del / backspace / x all open delete confirmation.
	for _, msg := range []tuiloop.KeyPressMsg{
		{Code: tuiloop.KeyDelete},
		{Code: tuiloop.KeyBackspace},
		{Code: 'x', Text: "x"},
	} {
		d.HandleMsg(msg)
		require.Equal(t, "delete-conn", d.confirmAction)
		require.Equal(t, "alpha", d.confirmTarget)
		d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})
		require.Empty(t, d.confirmAction)
	}

	// X performs instant quick-delete without confirmation banner.
	act := d.HandleMsg(tuiloop.KeyPressMsg{Code: 'X', Text: "X"})
	require.Empty(t, d.confirmAction)
	cmdAct, ok := act.(ActionCmd)
	require.True(t, ok)
	doneMsg, ok := cmdAct.Cmd().(scActionDoneMsg)
	require.True(t, ok)
	require.NoError(t, doneMsg.err)
	require.Equal(t, []string{"alpha"}, doneMsg.removedConns)
	d.HandleMsg(doneMsg)

	_, exists, err := connection.Get(ctx, "alpha")
	require.NoError(t, err)
	require.False(t, exists)

	// C opens offline prune confirmation targeting beta & gamma.
	d.HandleMsg(scConnectionsLoadedMsg{
		items: []connection.Summary{
			{Name: "beta", Address: "tcp://127.0.0.1:19202"},
			{Name: "gamma", Address: "tcp://127.0.0.1:19203"},
		},
		probes: map[string]connection.ProbeResult{
			"beta":  {Name: "beta", Authorized: false, Reachable: false},
			"gamma": {Name: "gamma", Authorized: false, Reachable: false},
		},
	})
	d.Draw(scr, area)
	d.HandleMsg(tuiloop.KeyPressMsg{Code: 'C', Text: "C"})
	require.Equal(t, "prune-offline-conns", d.confirmAction)
	require.Equal(t, []string{"beta", "gamma"}, d.confirmTargets)
	d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})

	// Clicking [✕] on row 0 removes beta immediately.
	delRect := d.deleteSpans[0].rect
	act = d.HandleMsg(tuiloop.MouseClickMsg{X: delRect.Min.X, Y: delRect.Min.Y, Button: termbuf.MouseLeft})
	cmdAct, ok = act.(ActionCmd)
	require.True(t, ok)
	doneMsg, ok = cmdAct.Cmd().(scActionDoneMsg)
	require.True(t, ok)
	require.NoError(t, doneMsg.err)
	require.Equal(t, []string{"beta"}, doneMsg.removedConns)

	// Tab 3 [X] opens two-choice reset banner; esc cancels, y confirms server-only.
	d.HandleMsg(tuiloop.KeyPressMsg{Code: '3', Text: "3"})
	d.HandleMsg(tuiloop.KeyPressMsg{Code: 'X', Text: "X"})
	require.Equal(t, "reset-server", d.confirmAction)
	d.Draw(scr, area)
	d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})
	require.Empty(t, d.confirmAction)

	d.HandleMsg(tuiloop.KeyPressMsg{Code: 'X', Text: "X"})
	act = d.HandleMsg(tuiloop.KeyPressMsg{Code: 'y', Text: "y"})
	require.Empty(t, d.confirmAction)
	cmdAct, ok = act.(ActionCmd)
	require.True(t, ok)
	require.NotNil(t, cmdAct.Cmd)
}
