package dialog

import (
	"image"
	"image/color"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/common"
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
		if _, i := settingsEditor(dlg); i >= 0 {
			return true
		}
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

func fullScreenGeometry(area termbuf.Rectangle) fullScreenGeom {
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

func renderFullScreenTabs(t *styles.Styles, labels []string, active, hovered, innerWidth, originX, tabY int) (string, []termbuf.Rectangle) {
	parts := make([]string, 0, len(labels))
	spans := make([]termbuf.Rectangle, 0, len(labels))
	x := originX
	maxX := originX + innerWidth
	for i, label := range labels {
		var rendered string
		switch i {
		case active:
			rendered = t.Dialog.SelectedItem.Padding(0, 1).Render(label)
		case hovered:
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

func hitFullScreenTab(spans []termbuf.Rectangle, x, y int) int {
	pt := image.Pt(x, y)
	for i, r := range spans {
		if !r.Empty() && pt.In(r) {
			return i
		}
	}
	return -1
}

// wheelDeltaLines extracts a vertical line delta (negative = up, positive = down)
// from either a coalesced wheel event (inside ui.UI) or a raw MouseWheelMsg
// (inside standalone menushell programs or unit tests).
func wheelDeltaLines(msg tuiloop.Msg) (int, bool) {
	switch m := msg.(type) {
	case common.CoalescedWheelMsg:
		dy := int(m.DeltaY)
		if dy == 0 {
			if m.DeltaY < 0 {
				dy = -1
			} else if m.DeltaY > 0 {
				dy = 1
			}
		}
		if dy == 0 {
			return 0, false
		}
		return dy, true
	case tuiloop.MouseWheelMsg:
		switch m.Button {
		case termbuf.MouseWheelUp:
			return -3, true
		case termbuf.MouseWheelDown:
			return 3, true
		}
	}
	return 0, false
}

// clampScrollForCursor keeps scroll within [0, max(0, total-visible)] and
// adjusts it so cursor is always visible inside [scroll, scroll+visible-1].
func clampScrollForCursor(scroll, cursor, visible, total int) int {
	if total <= 0 || visible <= 0 || total <= visible {
		return 0
	}
	maxScroll := total - visible
	if scroll < 0 {
		scroll = 0
	} else if scroll > maxScroll {
		scroll = maxScroll
	}
	if cursor < scroll {
		scroll = cursor
	} else if cursor >= scroll+visible {
		scroll = cursor - visible + 1
	}
	if scroll < 0 {
		return 0
	}
	if scroll > maxScroll {
		return maxScroll
	}
	return scroll
}

// applyWheelScroll scrolls a viewport by delta lines while keeping cursor
// within the visible window. When all items fit, the wheel moves cursor instead.
func applyWheelScroll(scroll, cursor, delta, visible, total int) (int, int) {
	if total <= 0 || delta == 0 {
		return 0, max(0, min(cursor, max(0, total-1)))
	}
	if visible <= 0 || total <= visible {
		step := 1
		if delta < 0 {
			step = -1
		}
		nextCursor := max(0, min(total-1, cursor+step))
		return 0, nextCursor
	}
	maxScroll := total - visible
	newScroll := max(0, min(maxScroll, scroll+delta))
	newCursor := cursor
	if newCursor < newScroll {
		newCursor = newScroll
	} else if newCursor >= newScroll+visible {
		newCursor = newScroll + visible - 1
	}
	return newScroll, newCursor
}

func formatScrollRange(scroll, visible, total int) string {
	if total <= visible || visible <= 0 {
		return ""
	}
	start := scroll + 1
	end := min(total, scroll+visible)
	return "  [" + itoaInt(start) + "–" + itoaInt(end) + " of " + itoaInt(total) + "]"
}

func itoaInt(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func fullScreenDivider(t *styles.Styles, innerWidth int) string {
	return t.Dialog.SecondaryText.Padding(0, 0).Render(strings.Repeat("─", max(1, innerWidth)))
}

func drawFullScreenView(scr termbuf.Screen, area termbuf.Rectangle, bg color.Color, padX, padY int, content string) {
	view := termstyle.NewStyle().
		Padding(padY, padX).
		Width(area.Dx()).
		Height(area.Dy()).
		MaxHeight(area.Dy()).
		Render(content)
	termbuf.NewStyledString(view).Draw(scr, area)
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
