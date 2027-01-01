package dialog

import (
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/workspace"
	"github.com/stretchr/testify/require"
)

func TestAuthenticationReconciliationDialogChoicesAndGates(t *testing.T) {
	theme := styles.ThemeForProvider("")
	com := &common.Common{Styles: &theme, Workspace: &struct{ workspace.Workspace }{}}
	d := NewAuthenticationReconciliation(com, "original partial result", []AuthenticationRow{{AccountID: "first", Label: "First"}, {AccountID: "second", Label: "Second"}})
	require.Nil(t, d.HandleMsg(tuiloop.KeyPressMsg{Code: 'y', Mod: tuiloop.ModCtrl}))
	action := d.HandleMsg(tuiloop.KeyPressMsg{Code: '2', Mod: tuiloop.ModAlt}).(ActionAuthenticationReconciliation)
	require.Equal(t, workspace.ProviderAuthenticationReviewChoice{Kind: "saved-account", AccountID: "first"}, action.Choice)
	action = d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyTab}).(ActionAuthenticationReconciliation)
	require.Equal(t, "second", action.Choice.AccountID)
	d.SetState("ready", "exact preview", false, true, true, false)
	require.Equal(t, "apply", d.HandleMsg(tuiloop.KeyPressMsg{Code: 'y', Mod: tuiloop.ModCtrl}).(ActionAuthenticationReconciliation).Kind)
	d.HandleMsg(tuiloop.KeyPressMsg{Code: '3', Mod: tuiloop.ModAlt})
	require.Nil(t, d.HandleMsg(tuiloop.KeyPressMsg{Code: 'y', Mod: tuiloop.ModCtrl}), "different choice invalidates displayed apply authority")
	d.HandleMsg(tuiloop.KeyPressMsg{Code: '2', Mod: tuiloop.ModAlt})
	d.SetState("ready", "exact preview", false, true, true, true)
	d.HandleMsg(tuiloop.PasteMsg{Content: "changed"})
	require.Nil(t, d.HandleMsg(tuiloop.KeyPressMsg{Code: 'y', Mod: tuiloop.ModCtrl}), "editing account input invalidates preview")
	d.SetState("waiting", "", true, true, true, true)
	for _, kp := range []tuiloop.KeyPressMsg{{Code: tuiloop.KeyEnter}, {Code: 'r', Mod: tuiloop.ModCtrl}, {Code: 'y', Mod: tuiloop.ModCtrl}, {Code: 't', Mod: tuiloop.ModCtrl}, {Code: '1', Mod: tuiloop.ModAlt}} {
		require.Nil(t, d.HandleMsg(kp))
	}
	require.IsType(t, ActionClose{}, d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape}))
	require.Equal(t, "cancel", d.HandleMsg(tuiloop.KeyPressMsg{Code: 'c', Mod: tuiloop.ModCtrl}).(ActionAuthenticationReconciliation).Kind)
	d.SetState("complete", "exact preview", false, false, false, false)
	d.SetFinished(true)
	require.Nil(t, d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter}))
	require.Len(t, d.ShortHelp(), 1, "completed records advertise only close, not inert review actions")
}

func TestAuthenticationReconciliationDialogFitsAndScrolls(t *testing.T) {
	theme := styles.ThemeForProvider("")
	d := NewAuthenticationReconciliation(&common.Common{Styles: &theme}, strings.Repeat("retained history ", 80), nil)
	d.SetState("Review ready", "Preview: exact saved account\nChanged: authentication\nReceiver revision: 3", false, true, true, false)
	for _, size := range [][2]int{{80, 24}, {40, 12}, {20, 8}, {5, 3}} {
		screen := termbuf.NewScreenBuffer(size[0], size[1])
		d.Draw(screen, termbuf.Rect(0, 0, size[0], size[1]))
		for _, line := range strings.Split(screen.String(), "\n") {
			require.LessOrEqual(t, ansi.StringWidth(line), size[0])
		}
	}
	screen := termbuf.NewScreenBuffer(80, 24)
	d.Draw(screen, termbuf.Rect(0, 0, 80, 24))
	output := ansi.Strip(screen.String())
	require.Contains(t, output, "Alt+1 original intent")
	require.Contains(t, output, "ctrl+y")
	require.Contains(t, output, "apply preview")
	for range 100 {
		d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyPgDown})
	}
	screen = termbuf.NewScreenBuffer(80, 24)
	d.Draw(screen, termbuf.Rect(0, 0, 80, 24))
	require.Contains(t, ansi.Strip(screen.String()), "No files are repaired or reloaded")
}
