package model

import (
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/ui/util"
	"github.com/stretchr/testify/require"
)

func TestFrameCacheHitMissAndInvalidation(t *testing.T) {
	t.Parallel()
	var fc frameCache
	src := termbuf.NewScreenBuffer(12, 3)
	termbuf.NewStyledString("cached line").Draw(&src, src.Bounds())

	k1 := frameCacheKey{mutationGen: 1, width: 12, height: 3, chatAnchorIdx: 5}
	cur := tuiloop.NewCursor(2, 1)
	fc.put(k1, &src, cur)

	dst := termbuf.NewScreenBuffer(12, 3)
	gotCur, hit := fc.get(k1, &dst)
	require.True(t, hit)
	require.NotNil(t, gotCur)
	require.Equal(t, 2, gotCur.X)
	require.Equal(t, "c", dst.CellAt(0, 0).Content)

	// Mutation bump misses cache.
	k2 := k1
	k2.mutationGen = 2
	_, hit = fc.get(k2, &dst)
	require.False(t, hit)
}

func TestActiveProgressBarFourStates(t *testing.T) {
	t.Parallel()
	u := &UI{
		progressBarEnabled: true,
		sendProgressBar:    true,
		dialog:             dialog.NewOverlay(),
	}

	// Idle with no errors -> nil.
	require.Nil(t, u.activeProgressBar())

	// Unfocused error -> ProgressBarError (red).
	u.unfocusedError = true
	pb := u.activeProgressBar()
	require.NotNil(t, pb)
	require.Equal(t, tuiloop.ProgressBarError, pb.State)
	u.unfocusedError = false

	// Active QuestionForm -> ProgressBarWarning (amber).
	u.activeInline = &dialog.QuestionForm{}
	pb = u.activeProgressBar()
	require.NotNil(t, pb)
	require.Equal(t, tuiloop.ProgressBarWarning, pb.State)
	u.activeInline = nil

	// Busy without todos -> Indeterminate.
	u.agentBusyCache.val = true
	u.session = &session.Session{}
	pb = u.activeProgressBar()
	require.NotNil(t, pb)
	require.Equal(t, tuiloop.ProgressBarIndeterminate, pb.State)

	// Busy with todos -> Default percentage.
	u.session.Todos = []session.Todo{
		{Content: "one", Status: session.TodoStatusCompleted},
		{Content: "two", Status: session.TodoStatusInProgress},
		{Content: "three", Status: session.TodoStatusPending},
		{Content: "four", Status: session.TodoStatusPending},
	}
	pb = u.activeProgressBar()
	require.NotNil(t, pb)
	require.Equal(t, tuiloop.ProgressBarDefault, pb.State)
	require.Equal(t, 37, pb.Value)
}

func TestMouseCursorShapesAndHyperlinkLookup(t *testing.T) {
	t.Parallel()
	u := &UI{
		state:  uiChat,
		dialog: dialog.NewOverlay(),
		layout: uiLayout{
			editor: image.Rect(0, 10, 40, 15),
		},
		canvas: termbuf.NewScreenBuffer(40, 20),
	}
	// Link cell -> pointer cursor and hyperlinkAt match.
	cell := termbuf.NewCell(u.canvas.WidthMethod(), "x")
	cell.Link.URL = "https://example.com"
	u.canvas.SetCell(5, 2, cell)
	require.Equal(t, "https://example.com", u.hyperlinkAt(5, 2))
	require.Equal(t, tuiloop.MouseCursorPointer, u.mouseCursorAt(5, 2))

	// file:// link cell -> pointer cursor and hyperlinkAt match.
	fileCell := termbuf.NewCell(u.canvas.WidthMethod(), "f")
	fileCell.Link.URL = "file:///tmp/sample.go#L27"
	u.canvas.SetCell(6, 2, fileCell)
	require.Equal(t, "file:///tmp/sample.go#L27", u.hyperlinkAt(6, 2))
	require.Equal(t, tuiloop.MouseCursorPointer, u.mouseCursorAt(6, 2))

	// Editor area -> text cursor.
	require.Equal(t, tuiloop.MouseCursorText, u.mouseCursorAt(10, 12))

	// Empty area -> default cursor.
	require.Equal(t, tuiloop.MouseCursorDefault, u.mouseCursorAt(35, 1))

	// Blurred window -> default cursor.
	u.terminalBlurred = true
	require.Equal(t, tuiloop.MouseCursorDefault, u.mouseCursorAt(5, 2))
}

func TestOpenFileLinkUsesImageViewer(t *testing.T) {
	dir := t.TempDir()
	sample := filepath.Join(dir, "render #1.PNG")
	require.NoError(t, os.WriteFile(sample, nil, 0o600))

	var opened string
	u := &UI{
		imageOpenPath: func(path string) error {
			opened = path
			return nil
		},
		fileEditorExec: func(*exec.Cmd, tuiloop.ExecCallback) tuiloop.Cmd {
			t.Fatal("image link invoked the editor")
			return nil
		},
	}
	cmd := u.openLinkURL("file:///" + strings.TrimPrefix(filepath.ToSlash(dir), "/") + "/render%20%231.PNG#L27")
	require.NotNil(t, cmd)
	require.Empty(t, opened)
	require.Nil(t, cmd())
	require.Equal(t, sample, opened)
}

func TestOpenFileLinkUsesEditorAtLineAndChecksExistence(t *testing.T) {
	t.Setenv("EDITOR", "nvim")
	t.Setenv("VISUAL", "")

	dir := t.TempDir()
	sample := filepath.Join(dir, "sample.go")
	require.NoError(t, os.WriteFile(sample, []byte("package main\n"), 0o644))

	var captured *exec.Cmd
	u := &UI{
		fileEditorExec: func(cmd *exec.Cmd, _ tuiloop.ExecCallback) tuiloop.Cmd {
			captured = cmd
			return nil
		},
	}

	_ = u.openLinkURL("file:///" + strings.TrimPrefix(filepath.ToSlash(sample), "/") + "#L27")
	require.NotNil(t, captured)
	require.Equal(t, []string{"nvim", "+27", sample}, captured.Args)

	// Missing file returns warning and does not invoke editor.
	captured = nil
	missing := filepath.Join(dir, "missing.go")
	cmd := u.openLinkURL("file:///" + strings.TrimPrefix(filepath.ToSlash(missing), "/") + "#L10")
	require.Nil(t, captured)
	require.NotNil(t, cmd)
	msg, ok := cmd().(util.InfoMsg)
	require.True(t, ok)
	require.Equal(t, util.InfoTypeWarn, msg.Type)
}

func TestAdaptiveThemeEffectiveLightMode(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Options: &config.Options{
			TUI: &config.TUIOptions{AdaptiveTheme: false},
		},
	}
	ws := &previewWorkspace{cfg: cfg}
	th := styles.ThemeForProvider("")
	u := &UI{
		com:               &common.Common{Workspace: ws, Styles: &th},
		terminalLightMode: true,
	}
	require.False(t, u.adaptiveThemeEnabled())
	require.False(t, u.effectiveLightMode())

	cfg.Options.TUI.AdaptiveTheme = true
	require.True(t, u.adaptiveThemeEnabled())
	require.True(t, u.effectiveLightMode())

	u.terminalLightMode = false
	require.False(t, u.effectiveLightMode())
}
