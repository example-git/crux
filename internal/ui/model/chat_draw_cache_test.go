package model

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/ui/chat"
	fimage "github.com/example-git/crux/internal/ui/image"
	"github.com/stretchr/testify/require"
)

// drawTestArea is a fixed area used by the cache tests; it must be at least
// as large as the test items so we can compare every cell.
func drawTestArea(width, height int) termbuf.Rectangle {
	return termbuf.Rect(0, 0, width, height)
}

// renderToBuffer mirrors what Chat.Draw does at the screen layer so tests
// can assert byte-equivalence with a fresh uv.NewStyledString render.
func renderToBuffer(t *testing.T, c *Chat, w, h int) string {
	t.Helper()
	scr := termbuf.NewScreenBuffer(w, h)
	c.Draw(scr, drawTestArea(w, h))
	return scr.Render()
}

// TestChatDrawCache_HitOnIdenticalRender asserts that two consecutive Draws
// against the same list output reuse the same chatDrawCache rather than
// allocating a fresh one. Both the wrapper pointer and the embedded
// RenderBuffer pointer must be stable across the second Draw — that's what
// proves no re-decoding happened.
func TestChatDrawCache_HitOnIdenticalRender(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.chat.SetMessages(
		testMessageItem{id: "a", text: "alpha"},
		testMessageItem{id: "b", text: "beta"},
	)
	u.updateLayoutAndSize()

	w, h := 80, 20
	_ = renderToBuffer(t, u.chat, w, h)
	require.NotEmpty(t, u.chat.drawCaches, "first draw should populate cache")
	firstCache := u.chat.drawCaches[0]
	firstBuf := firstCache.buf.RenderBuffer

	_ = renderToBuffer(t, u.chat, w, h)
	require.Same(t, firstCache, u.chat.drawCaches[0],
		"identical rendered string must reuse the same cache pointer")
	require.Same(t, firstBuf, u.chat.drawCaches[0].buf.RenderBuffer,
		"identical rendered string must reuse the same RenderBuffer pointer")
}

// TestChatDrawCache_MissOnDifferentRender asserts that when the list output
// changes, the cache is rebuilt and the new draw output matches a fresh
// uv.NewStyledString render byte-for-byte.
func TestChatDrawCache_MissOnDifferentRender(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.chat.SetMessages(
		testMessageItem{id: "a", text: "alpha"},
	)
	u.updateLayoutAndSize()

	w, h := 80, 20
	_ = renderToBuffer(t, u.chat, w, h)
	require.NotEmpty(t, u.chat.drawCaches)
	firstCache := u.chat.drawCaches[0]

	// Replace the items so the rendered string differs.
	u.chat.SetMessages(
		testMessageItem{id: "c", text: "gamma delta"},
	)
	u.updateLayoutAndSize()

	got := renderToBuffer(t, u.chat, w, h)
	require.NotSame(t, firstCache, u.chat.drawCaches[0],
		"changed rendered string must insert a new MRU cache entry")

	// Output must match a fresh uv.NewStyledString render of the current
	// list output for the same area. This is the byte-equivalence guard
	// that protects against blit drift from StyledString.Draw.
	want := freshStyledRender(u.chat.list.Render(), w, h)
	require.Equal(t, want, got)
}

// TestChatDrawCache_ReusedAcrossDifferentArea asserts that the cached
// decoded lines do not depend on the screen / area: the same string drawn
// into a smaller area must hit the cache, and the output must match a fresh
// uv.NewStyledString render against the new area.
func TestChatDrawCache_ReusedAcrossDifferentArea(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.chat.SetMessages(
		testMessageItem{id: "a", text: "alpha"},
		testMessageItem{id: "b", text: "beta"},
	)
	u.updateLayoutAndSize()

	w, h := 80, 20
	_ = renderToBuffer(t, u.chat, w, h)
	require.NotEmpty(t, u.chat.drawCaches)
	firstCache := u.chat.drawCaches[0]
	firstBuf := firstCache.buf.RenderBuffer

	// Draw the same content into a smaller buffer. The list output is
	// width-sensitive in production (list.Render depends on width), so we
	// hold the list width fixed via updateLayoutAndSize and only shrink
	// the destination area. The cache key is the rendered string + width
	// method, both unchanged here.
	smallScr := termbuf.NewScreenBuffer(40, 10)
	u.chat.Draw(smallScr, termbuf.Rect(0, 0, 40, 10))

	require.Same(t, firstCache, u.chat.drawCaches[0],
		"smaller area must still hit the cache")
	require.Same(t, firstBuf, u.chat.drawCaches[0].buf.RenderBuffer,
		"cached RenderBuffer must be reused across area changes")

	want := freshStyledRender(u.chat.list.Render(), 40, 10)
	require.Equal(t, want, smallScr.Render())
}

func TestImageLayoutDoesNotPopulatePreviewCache(t *testing.T) {
	fimage.ResetCache()
	t.Cleanup(fimage.ResetCache)
	for i, size := range []image.Point{{X: 173, Y: 29}, {X: 32, Y: 120}, {X: 1801, Y: 553}} {
		u := newTestUI()
		var data bytes.Buffer
		require.NoError(t, png.Encode(&data, image.NewGray(image.Rectangle{Max: size})))
		id := t.Name() + strconv.Itoa(i)
		item := chat.NewViewToolMessageItem(u.com.Styles,
			message.ToolCall{ID: id, Name: "view", Input: `{"file_path":"preview.png"}`, Finished: true},
			&message.ToolResult{Data: base64.StdEncoding.EncodeToString(data.Bytes()), MIMEType: "image/png"}, false)
		l := u.chat.list
		l.SetSize(80, 100)
		l.SetGap(0)
		l.SetItems(item)
		height := l.TotalHeight()
		require.False(t, fimage.HasPreviewSource("tool:"+id))
		rendered := l.Render()
		require.True(t, fimage.HasPreviewSource("tool:"+id))
		require.Contains(t, rendered, "▀")
		require.Equal(t, height, strings.Count(rendered, "\n")+1)
	}
}

func TestChatDrawCacheRecyclesEvictedBuffer(t *testing.T) {
	c := &Chat{}
	first := c.lookupDrawCache("abcd\n界界", ansi.WcWidth).buf.RenderBuffer
	for i := 1; i < maxChatDrawCacheEntries; i++ {
		c.lookupDrawCache(strconv.Itoa(i), ansi.WcWidth)
	}
	entry := c.lookupDrawCache("abcd\nx", ansi.GraphemeWidth)
	require.Same(t, first, entry.buf.RenderBuffer)
	require.Equal(t, freshStyledRender("abcd\nx", 4, 2), entry.buf.Render())
}

func TestSurfaceBackgroundPreservesWideAndStyledCells(t *testing.T) {
	scr := termbuf.NewScreenBuffer(4, 1)
	wide := termbuf.Cell{Content: "界", Width: 2}
	scr.SetCell(0, 0, &wide)
	styled := termbuf.Cell{Content: "a", Width: 1}
	styled.Style.Bg = color.White
	scr.SetCell(2, 0, &styled)
	fillSurfaceBackground(scr, scr.Bounds(), color.Black)
	wide.Style.Bg = color.Black
	require.Equal(t, wide, *scr.CellAt(0, 0))
	require.Equal(t, styled, *scr.CellAt(2, 0))
	require.Equal(t, color.Black, scr.CellAt(3, 0).Style.Bg)
}

// TestChatDrawCache_BoundedSize asserts the draw cache is a bounded LRU of at
// most maxChatDrawCacheEntries entries with MRU ordering on draw.
func TestChatDrawCache_BoundedSize(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	w, h := 80, 20

	for i := range maxChatDrawCacheEntries + 5 {
		u.chat.SetMessages(
			testMessageItem{id: "x", text: "tick " + strconv.Itoa(i)},
		)
		u.updateLayoutAndSize()
		_ = renderToBuffer(t, u.chat, w, h)
		require.NotEmpty(t, u.chat.drawCaches)
		require.Equal(t, u.chat.list.Render(), u.chat.drawCaches[0].rendered,
			"MRU entry rendered must always match the most recent list output")
		require.LessOrEqual(t, len(u.chat.drawCaches), maxChatDrawCacheEntries)
	}
	require.Len(t, u.chat.drawCaches, maxChatDrawCacheEntries)

	// Re-drawing the oldest cached entry promotes it to MRU without growing.
	oldest := u.chat.drawCaches[len(u.chat.drawCaches)-1]
	_ = u.chat.lookupDrawCache(oldest.rendered, oldest.method)
	require.Same(t, oldest, u.chat.drawCaches[0])
	require.Len(t, u.chat.drawCaches, maxChatDrawCacheEntries)
}

// freshStyledRender renders the same string through uv.NewStyledString into
// a fresh ScreenBuffer of the given size. It's the reference implementation
// used by the cache tests to detect blit drift.
func freshStyledRender(s string, w, h int) string {
	scr := termbuf.NewScreenBuffer(w, h)
	termbuf.NewStyledString(s).Draw(scr, termbuf.Rect(0, 0, w, h))
	return scr.Render()
}

// TestChatDrawCache_InvalidatedByWidthMethodSwap asserts the cache rebuilds
// when the destination screen's width method changes between frames.
// GraphemeWidth and WcWidth disagree on emoji ZWJ sequences and other
// modern unicode, so the decoded buffer is only valid for the method it
// was decoded with. Reusing across methods would corrupt cell widths.
func TestChatDrawCache_InvalidatedByWidthMethodSwap(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	// Use content where the two methods disagree so any accidental
	// reuse would surface as a different rendered cell layout. The
	// woman-technologist ZWJ sequence is one cell under GraphemeWidth
	// but two under WcWidth (the components combine).
	u.chat.SetMessages(
		testMessageItem{id: "a", text: "hi 👩\u200d💻 there"},
	)
	u.updateLayoutAndSize()

	w, h := 80, 5

	// First draw under GraphemeWidth.
	scrA := termbuf.ScreenBuffer{
		RenderBuffer: termbuf.NewRenderBuffer(w, h),
		Method:       ansi.GraphemeWidth,
	}
	u.chat.Draw(scrA, termbuf.Rect(0, 0, w, h))
	require.NotEmpty(t, u.chat.drawCaches)
	require.Equal(t, ansi.GraphemeWidth, u.chat.drawCaches[0].method)
	firstCache := u.chat.drawCaches[0]

	// Same string, swap the method. The cache key includes method, so
	// this must rebuild even though `rendered` is byte-identical.
	scrB := termbuf.ScreenBuffer{
		RenderBuffer: termbuf.NewRenderBuffer(w, h),
		Method:       ansi.WcWidth,
	}
	u.chat.Draw(scrB, termbuf.Rect(0, 0, w, h))
	require.NotSame(t, firstCache, u.chat.drawCaches[0],
		"width method change must invalidate the cache")
	require.Equal(t, ansi.WcWidth, u.chat.drawCaches[0].method)
}

// fixedMethodScreen wraps a uv.ScreenBuffer but reports a custom (non
// ansi.Method) WidthMethod implementation. Chat.Draw is expected to
// detect the type-assertion miss and fall through to the uncached path.
type fixedMethodScreen struct {
	termbuf.ScreenBuffer
	method termbuf.WidthMethod
}

func (s fixedMethodScreen) WidthMethod() termbuf.WidthMethod { return s.method }

// customWidth is a WidthMethod whose concrete type is intentionally NOT
// ansi.Method, so the type assertion in Chat.Draw fails. The actual
// width math just delegates to ansi.GraphemeWidth so the rendered
// output is well-defined and comparable.
type customWidth struct{}

func (customWidth) StringWidth(s string) int {
	return ansi.GraphemeWidth.StringWidth(s)
}

// TestChatDrawCache_FallbackOnNonAnsiMethod asserts that when the screen
// reports a WidthMethod whose concrete type is not ansi.Method, Chat.Draw
// skips the cache (it has no comparable key for an arbitrary interface)
// and falls through to a direct uv.NewStyledString.Draw, producing the
// same output as the upstream uncached path.
func TestChatDrawCache_FallbackOnNonAnsiMethod(t *testing.T) {
	t.Parallel()

	u := newTestUI()
	u.chat.SetMessages(
		testMessageItem{id: "a", text: "alpha"},
		testMessageItem{id: "b", text: "beta"},
	)
	u.updateLayoutAndSize()

	w, h := 40, 10
	scr := fixedMethodScreen{
		ScreenBuffer: termbuf.ScreenBuffer{
			RenderBuffer: termbuf.NewRenderBuffer(w, h),
			Method:       ansi.GraphemeWidth,
		},
		method: customWidth{},
	}
	// Sanity: the wrapper actually returns a non-ansi.Method type so
	// the fallback path is exercised end-to-end.
	_, isAnsiMethod := scr.WidthMethod().(ansi.Method)
	require.False(t, isAnsiMethod,
		"test setup must hand Draw a non-ansi.Method WidthMethod")

	u.chat.Draw(scr, termbuf.Rect(0, 0, w, h))

	// The fallback path uses uv.NewStyledString(rendered).Draw — same
	// thing freshStyledRender does — so output must match the
	// reference render byte-for-byte.
	want := freshStyledRender(u.chat.list.Render(), w, h)
	require.Equal(t, want, scr.Render())

	// And no cache was populated (or if it was, it wasn't used for
	// this draw). Either way: drawing through the fallback must never
	// leave a stale cache that future draws would reuse incorrectly.
	require.Empty(t, u.chat.drawCaches,
		"fallback path must not populate the cache")
}

// TestRenderedBounds_MatchesPrintStringTallyForZWJ pins the invariant
// that renderedBounds (used to size the cache buffer) returns the same
// width as the cell tally StyledString.Draw will write into a buffer
// using the same WidthMethod. We compare the computed width to a
// reference render: lay the string into an oversized buffer, then count
// non-empty cells per row. A divergent-width sample (woman-technologist
// ZWJ sequence) is the canonical case that would expose a Bounds()
// vs printString mismatch — under GraphemeWidth the sequence is one
// cell, under WcWidth it's two — so the same string must produce two
// different widths under the two methods, both matching the tally.
func TestRenderedBounds_MatchesPrintStringTallyForZWJ(t *testing.T) {
	t.Parallel()

	const sample = "x 👩\u200d💻 y"

	for _, m := range []ansi.Method{ansi.GraphemeWidth, ansi.WcWidth} {
		w, h := renderedBounds(sample, m)
		// Tally what printString would actually write.
		// Use an oversized buffer so nothing gets clipped.
		scr := termbuf.ScreenBuffer{
			RenderBuffer: termbuf.NewRenderBuffer(64, 4),
			Method:       m,
		}
		termbuf.NewStyledString(sample).Draw(scr, termbuf.Rect(0, 0, 64, 4))

		// Tally width: rightmost non-empty cell + its width, per row.
		gotW := 0
		gotH := 0
		for y := 0; y < 4; y++ {
			rowW := 0
			rowHasContent := false
			for x := 0; x < 64; x++ {
				cell := scr.CellAt(x, y)
				if cell == nil || cell.IsZero() ||
					cell.Content == " " && cell.Width == 1 &&
						cell.Style == (termbuf.Style{}) {
					continue
				}
				rowHasContent = true
				if x+cell.Width > rowW {
					rowW = x + cell.Width
				}
			}
			if rowHasContent {
				gotH = y + 1
				if rowW > gotW {
					gotW = rowW
				}
			}
		}

		require.Equal(t, gotW, w,
			"renderedBounds width must match printString cell tally for method %v", m)
		// Height is just '\n' count + 1 — no special-casing needed
		// here, but pin it so future regressions on multi-line
		// inputs don't sneak by.
		require.Equal(t, gotH, h,
			"renderedBounds height must match printString row tally for method %v", m)
	}
}

// Compile-time guard: testMessageItem is reused from layout_test.go and
// satisfies chat.MessageItem there. We rely on the same shape here.
var _ chat.MessageItem = testMessageItem{}
