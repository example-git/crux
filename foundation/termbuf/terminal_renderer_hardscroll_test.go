package termbuf

import (
	"bytes"
	"image/color"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/spectrum"
)

func copyPartialBuffer(dst, src *ScreenBuffer, forceFull bool) {
	h := min(dst.Height(), src.Height())
	w := min(dst.Width(), src.Width())
	if forceFull {
		dst.Clear()
		for y := range h {
			copy(dst.Lines[y][:w], src.Lines[y][:w])
			dst.TouchLine(0, y, w)
		}
		return
	}
	for y := range h {
		dl, sl := dst.Lines[y], src.Lines[y]
		first, last := -1, -1
		for x := range w {
			if !dl[x].Equal(&sl[x]) {
				if first == -1 {
					first = x
				}
				last = x
			}
		}
		if first >= 0 {
			copy(dl[first:last+1], sl[first:last+1])
			dst.TouchLine(first, y, last-first+1)
		}
	}
}

func TestScrollOptimizeRepaintsUntouchedRowsInScrolledRegion(t *testing.T) {
	const (
		width  = 80
		height = 22
	)
	sidebarBg := color.RGBA{R: 0x18, G: 0x17, B: 0x1D, A: 0xFF}
	borderStyle := Style{Fg: color.RGBA{R: 0x93, G: 0xE0, B: 0x94, A: 0xFF}, Bg: sidebarBg}
	blankSidebar := Style{Bg: sidebarBg}
	scrollStyle := Style{Fg: color.RGBA{R: 0x33, G: 0x32, B: 0x3A, A: 0xFF}}

	buildFrame := func(scrollOffset int, showSidebar bool) ScreenBuffer {
		buf := NewScreenBuffer(width, height)
		chatEnd := width - 1
		if showSidebar {
			chatEnd = 50
		}
		for y := range height {
			// Populate chat pane with distinct lines and a turn-separator + two blank margin rows around a prompt.
			lineIdx := y + scrollOffset
			var text string
			switch lineIdx {
			case 7:
				text = strings.Repeat("─", chatEnd)
			case 8, 10:
				text = "" // blank margin row immediately before/after prompt
			case 9:
				text = "> hello"
			default:
				text = strings.Repeat("x", (lineIdx%5)+4) + " row"
			}
			for x := 0; x < len(text) && x < chatEnd; x++ {
				buf.SetCell(x, y, &Cell{Content: string(text[x]), Width: 1})
			}
			// Scrollbar column.
			buf.SetCell(chatEnd, y, &Cell{Content: "│", Width: 1, Style: scrollStyle})
			// Bordered sidebar with non-default background and interior blank rows.
			if showSidebar {
				sbStart := chatEnd + 1
				sbEnd := width - 1
				for x := sbStart; x <= sbEnd; x++ {
					switch x {
					case sbStart, sbEnd:
						buf.SetCell(x, y, &Cell{Content: "│", Width: 1, Style: borderStyle})
					default:
						buf.SetCell(x, y, &Cell{Content: " ", Width: 1, Style: blankSidebar})
					}
				}
			}
		}
		return buf
	}

	for _, tc := range []struct {
		name        string
		showSidebar bool
	}{
		{name: "with_sidebar", showSidebar: true},
		{name: "hidden_sidebar", showSidebar: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			r := NewTerminalRenderer(&out, []string{"TERM=xterm-256color"})
			r.SetColorProfile(spectrum.TrueColor)
			r.SetFullscreen(true)
			r.SetScrollOptim(true)

			cellbuf := NewScreenBuffer(width, height)
			frame1 := buildFrame(0, tc.showSidebar)
			copyPartialBuffer(&cellbuf, &frame1, true)
			r.Render(cellbuf.RenderBuffer)
			if err := r.Flush(); err != nil {
				t.Fatal(err)
			}
			out.Reset()

			// Scroll up by 3 lines using partial per-row TouchLine diffing (identical to cursedRenderer).
			frame2 := buildFrame(3, tc.showSidebar)
			copyPartialBuffer(&cellbuf, &frame2, false)
			r.Render(cellbuf.RenderBuffer)
			if err := r.Flush(); err != nil {
				t.Fatal(err)
			}
			out.Reset()

			for y := range height {
				for x := range width {
					got := r.curbuf.CellAt(x, y)
					want := frame2.CellAt(x, y)
					if !cellEqual(got, want) {
						t.Fatalf("cell (%d,%d) mismatch after scroll: got=%+v want=%+v", x, y, got, want)
					}
				}
			}

			// An identical follow-up frame must emit zero bytes.
			copyPartialBuffer(&cellbuf, &frame2, false)
			r.Render(cellbuf.RenderBuffer)
			if err := r.Flush(); err != nil {
				t.Fatal(err)
			}
			if out.Len() != 0 {
				t.Fatalf("expected 0 bytes for unchanged follow-up frame, got %q", out.String())
			}
		})
	}
}

func TestUpdatePenNilResetsHyperlinkState(t *testing.T) {
	var out bytes.Buffer
	r := NewTerminalRenderer(&out, []string{"TERM=xterm-256color"})
	r.SetColorProfile(spectrum.TrueColor)

	link := Link{URL: "https://example.com"}
	cell := &Cell{Content: "A", Width: 1, Link: link}
	r.updatePen(cell)
	if !strings.Contains(r.buf.String(), "https://example.com") {
		t.Fatalf("expected initial SetHyperlink sequence, got %q", r.buf.String())
	}
	r.buf.Reset()

	r.updatePen(nil)
	if !r.cur.Link.IsZero() {
		t.Fatalf("expected updatePen(nil) to clear cur.Link, got %+v", r.cur.Link)
	}
	r.buf.Reset()

	r.updatePen(cell)
	if !strings.Contains(r.buf.String(), "https://example.com") {
		t.Fatalf("expected SetHyperlink to be re-emitted after updatePen(nil), got %q", r.buf.String())
	}
}
