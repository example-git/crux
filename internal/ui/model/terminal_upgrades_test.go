package model

import (
	"image"
	"testing"

	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestFrameCacheHitMissAndInvalidation(t *testing.T) {
	t.Parallel()
	var fc frameCache
	src := uv.NewScreenBuffer(12, 3)
	uv.NewStyledString("cached line").Draw(&src, src.Bounds())

	k1 := frameCacheKey{mutationGen: 1, width: 12, height: 3, chatAnchorIdx: 5}
	cur := tea.NewCursor(2, 1)
	fc.put(k1, &src, cur)

	dst := uv.NewScreenBuffer(12, 3)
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
	require.Equal(t, tea.ProgressBarError, pb.State)
	u.unfocusedError = false

	// Active QuestionForm -> ProgressBarWarning (amber).
	u.activeInline = &dialog.QuestionForm{}
	pb = u.activeProgressBar()
	require.NotNil(t, pb)
	require.Equal(t, tea.ProgressBarWarning, pb.State)
	u.activeInline = nil

	// Busy without todos -> Indeterminate.
	u.agentBusyCache.val = true
	u.session = &session.Session{}
	pb = u.activeProgressBar()
	require.NotNil(t, pb)
	require.Equal(t, tea.ProgressBarIndeterminate, pb.State)

	// Busy with todos -> Default percentage.
	u.session.Todos = []session.Todo{
		{Content: "one", Status: session.TodoStatusCompleted},
		{Content: "two", Status: session.TodoStatusInProgress},
		{Content: "three", Status: session.TodoStatusPending},
		{Content: "four", Status: session.TodoStatusPending},
	}
	pb = u.activeProgressBar()
	require.NotNil(t, pb)
	require.Equal(t, tea.ProgressBarDefault, pb.State)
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
		canvas: uv.NewScreenBuffer(40, 20),
	}
	// Link cell -> pointer cursor and hyperlinkAt match.
	cell := uv.NewCell(u.canvas.WidthMethod(), "x")
	cell.Link.URL = "https://example.com"
	u.canvas.SetCell(5, 2, cell)
	require.Equal(t, "https://example.com", u.hyperlinkAt(5, 2))
	require.Equal(t, tea.MouseCursorPointer, u.mouseCursorAt(5, 2))

	// Editor area -> text cursor.
	require.Equal(t, tea.MouseCursorText, u.mouseCursorAt(10, 12))

	// Empty area -> default cursor.
	require.Equal(t, tea.MouseCursorDefault, u.mouseCursorAt(35, 1))

	// Blurred window -> default cursor.
	u.terminalBlurred = true
	require.Equal(t, tea.MouseCursorDefault, u.mouseCursorAt(5, 2))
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
