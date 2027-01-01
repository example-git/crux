package model

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/clipboard"
	"github.com/example-git/crux/internal/session"
	"github.com/stretchr/testify/require"
)

// This opt-in test writes the native clipboard. Its caller must preserve and
// restore all clipboard formats; ordinary unit tests never mutate it.
func TestSidebarSessionIDNativeClipboard(t *testing.T) {
	if os.Getenv("CRUX_VERIFY_SID_CLIPBOARD") != "1" {
		t.Skip("requires a caller-managed native clipboard snapshot")
	}
	require.NoError(t, clipboard.Init())
	u := sidebarSessionPreview(t, map[string]any{"directory": "/short"}, 80)
	m := sidebarClipboardProgram{ui: u}
	var output bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := tuiloop.NewProgram(m, tuiloop.WithContext(ctx), tuiloop.WithInput(nil), tuiloop.WithOutput(&output), tuiloop.WithoutSignalHandler(), tuiloop.WithoutRenderer()).Run()
	require.NoError(t, err)
	id := session.ShortID(u.session.ID)
	actual, err := clipboard.Read(clipboard.FormatText)
	require.NoError(t, err)
	require.Equal(t, id, string(actual))
	require.Contains(t, output.String(), ansi.SetSystemClipboard(id))
	require.Empty(t, u.sidebarSession.selectedID())
}

type sidebarClipboardProgram struct{ ui *UI }

func (m sidebarClipboardProgram) Init() tuiloop.Cmd {
	r := m.ui.sidebarSession.idRect
	return tuiloop.Sequence(
		func() tuiloop.Msg { return tuiloop.MouseClickMsg{X: r.Min.X, Y: r.Min.Y, Button: termbuf.MouseLeft} },
		func() tuiloop.Msg { return tuiloop.MouseMotionMsg{X: r.Max.X, Y: r.Min.Y, Button: termbuf.MouseLeft} },
		func() tuiloop.Msg { return tuiloop.MouseReleaseMsg{X: r.Max.X, Y: r.Min.Y, Button: termbuf.MouseLeft} },
	)
}

func (m sidebarClipboardProgram) Update(msg tuiloop.Msg) (tuiloop.Model, tuiloop.Cmd) {
	switch msg.(type) {
	case tuiloop.MouseClickMsg, tuiloop.MouseMotionMsg, tuiloop.MouseReleaseMsg, copySidebarSessionIDMsg:
		_, cmd := m.ui.Update(msg)
		return m, cmd
	case sidebarSessionIDCopiedMsg:
		m.ui.Update(msg)
		return m, tuiloop.Quit
	}
	return m, nil
}

func (m sidebarClipboardProgram) View() tuiloop.View { return m.ui.View() }
