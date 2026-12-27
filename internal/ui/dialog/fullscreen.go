package dialog

import (
	"image"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/ui/styles"
)

// FullScreenDialog is implemented by views that occupy the entire terminal
// viewport instead of floating as a centered modal overlay.
type FullScreenDialog interface {
	FullScreen() bool
}

// PointerTargetDialog is implemented by dialogs that expose clickable mouse
// hit targets so the host UI can switch the cursor shape (OSC 22) on hover.
type PointerTargetDialog interface {
	PointerAt(x, y int) bool
}

// HasFullScreenDialog reports whether any active dialog in the stack is a
// full-screen view.
func (d *Overlay) HasFullScreenDialog() bool {
	for _, dlg := range d.dialogs {
		if fs, ok := dlg.(FullScreenDialog); ok && fs.FullScreen() {
			return true
		}
	}
	return false
}

type fullScreenGeom struct {
	width      int
	height     int
	padX       int
	padY       int
	innerWidth int
	innerH     int
	originX    int
	originY    int
}

func fullScreenGeometry(area uv.Rectangle) fullScreenGeom {
	w := max(1, area.Dx())
	h := max(1, area.Dy())
	padX := 1
	if w >= 72 {
		padX = 2
	}
	padY := 0
	if h >= 26 {
		padY = 1
	}
	innerW := max(20, w-2*padX)
	innerH := max(8, h-2*padY)
	return fullScreenGeom{
		width:      w,
		height:     h,
		padX:       padX,
		padY:       padY,
		innerWidth: innerW,
		innerH:     innerH,
		originX:    area.Min.X + padX,
		originY:    area.Min.Y + padY,
	}
}

func renderFullScreenTabs(t *styles.Styles, labels []string, active, hovered, innerWidth, originX, tabY int) (string, []uv.Rectangle) {
	parts := make([]string, 0, len(labels))
	spans := make([]uv.Rectangle, 0, len(labels))
	x := originX
	maxX := originX + innerWidth
	for i, label := range labels {
		var rendered string
		switch {
		case i == active:
			rendered = t.Dialog.SelectedItem.Padding(0, 1).Render(label)
		case i == hovered:
			rendered = t.Dialog.NormalItem.Padding(0, 1).Underline(true).Render(label)
		default:
			rendered = t.Dialog.SecondaryText.Padding(0, 1).Render(label)
		}
		w := ansi.StringWidth(rendered)
		if x < maxX {
			endX := min(maxX, x+w)
			spans = append(spans, image.Rect(x, tabY, endX, tabY+1))
		} else {
			spans = append(spans, image.Rectangle{})
		}
		parts = append(parts, rendered)
		x += w + 1
	}
	return ansi.Truncate(strings.Join(parts, " "), innerWidth, "…"), spans
}

func hitFullScreenTab(spans []uv.Rectangle, x, y int) int {
	pt := image.Pt(x, y)
	for i, r := range spans {
		if !r.Empty() && pt.In(r) {
			return i
		}
	}
	return -1
}

func fullScreenDivider(t *styles.Styles, innerWidth int) string {
	return t.Dialog.SecondaryText.Padding(0, 0).Render(strings.Repeat("─", max(1, innerWidth)))
}

func drawFullScreenView(scr uv.Screen, area uv.Rectangle, bg color.Color, padX, padY int, content string) {
	view := lipgloss.NewStyle().
		Padding(padY, padX).
		Width(area.Dx()).
		Height(area.Dy()).
		MaxHeight(area.Dy()).
		Render(content)
	uv.NewStyledString(view).Draw(scr, area)
	if bg == nil {
		return
	}
	bounds := area.Intersect(scr.Bounds())
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			cell := scr.CellAt(x, y)
			if cell == nil {
				continue
			}
			if cell.Style.Bg == nil {
				c := *cell
				c.Style.Bg = bg
				scr.SetCell(x, y, &c)
			}
		}
	}
}
