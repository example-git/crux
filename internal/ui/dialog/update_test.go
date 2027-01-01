package dialog

import (
	"image"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/selfupdate"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestReleaseNotesScrollAndIgnore(t *testing.T) {
	sty := styles.ThemeForProvider("")
	for _, staged := range []bool{false, true} {
		result := selfupdate.Result{Release: selfupdate.Release{Tag: "v2.1.0", Notes: "# Changes\n\n" + strings.Repeat("- New feature\n", 100) + "\nFinal change"}, Staged: staged}
		d := NewUpdateDialog(&common.Common{Styles: &sty}, result)
		d.HandleMsg(d.RenderNotes(120)())
		d.Draw(termbuf.NewScreenBuffer(120, 26), image.Rect(0, 0, 120, 26))
		require.NotContains(t, ansi.Strip(d.view.View()), "Final change")
		d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnd})
		require.Contains(t, ansi.Strip(d.view.View()), "Final change")
		d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyTab})
		require.Equal(t, ActionUpdate{Ignore: true, Selected: result.Release}, d.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter}))
	}
}
