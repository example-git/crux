package dialog

import (
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestDiffDialogNavigationAndModeToggles(t *testing.T) {
	t.Parallel()

	sty := styles.CharmtonePantera()
	com := &common.Common{Styles: &sty}
	files := []DiffFile{
		{Path: "/workspace/a.go", Before: "package a\n", After: "package a\nfunc A() {}\n", Additions: 1},
		{Path: "/workspace/b.go", Before: "package b\nvar x = 1\n", After: "package b\nvar x = 2\n", Additions: 1, Deletions: 1},
	}

	d := NewDiff(com, files, 0)
	require.Equal(t, DiffID, d.ID())
	require.Equal(t, 0, d.SelectedIndex())

	scr := termbuf.NewScreenBuffer(120, 30)
	d.Draw(scr, scr.Bounds())
	rendered := ansi.Strip(scr.Render())
	require.Contains(t, rendered, "[1/2]")
	require.Contains(t, rendered, "a.go")
	require.Contains(t, rendered, "func A()")

	// Switch to next file with ']'.
	require.Nil(t, d.HandleMsg(tuiloop.KeyPressMsg{Code: ']', Text: "]"}))
	require.Equal(t, 1, d.SelectedIndex())
	scr = termbuf.NewScreenBuffer(120, 30)
	d.Draw(scr, scr.Bounds())
	require.Contains(t, ansi.Strip(scr.Render()), "b.go")

	// Toggle split/unified with 't' and fullscreen with 'f'.
	wasSplit := d.IsSplitMode()
	require.Nil(t, d.HandleMsg(tuiloop.KeyPressMsg{Code: 't', Text: "t"}))
	require.Equal(t, !wasSplit, d.IsSplitMode())
	require.Nil(t, d.HandleMsg(tuiloop.KeyPressMsg{Code: 'f', Text: "f"}))
	require.True(t, d.fullscreen)

	// Close with 'esc'.
	act := d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})
	_, isClose := act.(ActionClose)
	require.True(t, isClose)
}
