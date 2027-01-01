package termstyle

import (
	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
)

// Canvas is a cell-buffer that can be used to compose and draw [termbuf.Drawable]s
// like [Layer]s.
//
// Composed drawables are drawn onto the canvas in the order they were
// composed, meaning later drawables will appear "on top" of earlier ones.
//
// A canvas can read, modify, and render its cell contents.
//
// It implements [termbuf.Screen] and [termbuf.Drawable].
type Canvas struct {
	scr termbuf.ScreenBuffer
}

var _ termbuf.Screen = (*Canvas)(nil)

// NewCanvas creates a new [Canvas] with the given size.
func NewCanvas(width, height int) *Canvas {
	c := new(Canvas)
	c.scr = termbuf.NewScreenBuffer(width, height)
	c.scr.Method = ansi.GraphemeWidth
	return c
}

// Resize resizes the canvas to the given width and height.
func (c *Canvas) Resize(width, height int) {
	c.scr.Resize(width, height)
}

// Clear clears the canvas.
func (c *Canvas) Clear() {
	c.scr.Clear()
}

// Bounds implements [termbuf.Screen].
func (c *Canvas) Bounds() termbuf.Rectangle {
	return c.scr.Bounds()
}

// Width returns the width of the canvas.
func (c *Canvas) Width() int {
	return c.scr.Width()
}

// Height returns the height of the canvas.
func (c *Canvas) Height() int {
	return c.scr.Height()
}

// CellAt implements [termbuf.Screen].
func (c *Canvas) CellAt(x int, y int) *termbuf.Cell {
	return c.scr.CellAt(x, y)
}

// SetCell implements [termbuf.Screen].
func (c *Canvas) SetCell(x int, y int, cell *termbuf.Cell) {
	c.scr.SetCell(x, y, cell)
}

// WidthMethod implements [termbuf.Screen].
func (c *Canvas) WidthMethod() termbuf.WidthMethod {
	return c.scr.WidthMethod()
}

// Compose composes a [Layer] or any [termbuf.Drawable] onto the [Canvas].
func (c *Canvas) Compose(drawer termbuf.Drawable) *Canvas {
	drawer.Draw(c, c.Bounds())
	return c
}

// Draw draws the [Canvas] onto the given [termbuf.Screen] within the specified
// area.
//
// It implements [termbuf.Drawable].
func (c *Canvas) Draw(scr termbuf.Screen, area termbuf.Rectangle) {
	c.scr.Draw(scr, area)
}

// Render renders the canvas into a styled string.
func (c *Canvas) Render() string {
	return c.scr.Render()
}
