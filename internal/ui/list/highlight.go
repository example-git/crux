package list

import (
	"image"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/internal/stringext"
)

// DefaultHighlighter is the default highlighter function that applies inverse style.
var DefaultHighlighter Highlighter = func(x, y int, c *termbuf.Cell) *termbuf.Cell {
	if c == nil {
		return c
	}
	c.Style.Attrs |= termbuf.AttrReverse
	return c
}

// Highlighter represents a function that defines how to highlight text.
type Highlighter func(x, y int, c *termbuf.Cell) *termbuf.Cell

// HighlightContent returns the content with highlighted regions based on the specified parameters.
func HighlightContent(content string, area image.Rectangle, startLine, startCol, endLine, endCol int) string {
	var sb strings.Builder
	var row strings.Builder
	pos := image.Pt(-1, -1)
	flushRow := func() {
		sb.WriteString(strings.TrimRight(row.String(), " "))
		row.Reset()
	}
	HighlightBuffer(content, area, startLine, startCol, endLine, endCol, func(x, y int, c *termbuf.Cell) *termbuf.Cell {
		pos.X = x
		if pos.Y == -1 {
			pos.Y = y
		} else if y > pos.Y {
			flushRow()
			sb.WriteString(strings.Repeat("\n", y-pos.Y))
			pos.Y = y
		}
		row.WriteString(c.Content)
		return c
	})
	if row.Len() > 0 {
		flushRow()
	}
	if sb.Len() > 0 {
		sb.WriteString("\n")
	}
	return sb.String()
}

// HighlightSpan describes a single-line highlighted column range.
type HighlightSpan struct {
	Line     int
	StartCol int
	EndCol   int
	Style    termbuf.Style
}

// HighlightSpans renders content with multiple single-line highlighted spans
// using a single ScreenBuffer pass.
func HighlightSpans(content string, area image.Rectangle, spans []HighlightSpan) string {
	if len(spans) == 0 || area.Dx() <= 0 || area.Dy() <= 0 {
		return content
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(content, "\n")
	w := area.Dx()
	h := max(area.Dy(), len(lines))
	for _, line := range lines {
		w = max(w, ansi.GraphemeWidth.StringWidth(line))
	}
	drawArea := image.Rect(0, 0, w, h)
	buf := termbuf.NewScreenBuffer(w, h)
	buf.Method = ansi.GraphemeWidth
	termbuf.NewStyledString(content).Draw(&buf, drawArea)

	for _, span := range spans {
		if span.Line < 0 || span.Line >= buf.Height() || span.StartCol < 0 || span.EndCol <= span.StartCol {
			continue
		}
		line := buf.Line(span.Line)
		colStart := min(span.StartCol, len(line))
		colEnd := min(span.EndCol, len(line))
		for x := colStart; x < colEnd; x++ {
			if !image.Pt(x, span.Line).In(drawArea) {
				continue
			}
			if cell := line.At(x); cell != nil {
				cell.Style = span.Style
			}
		}
	}
	return buf.Render()
}

// Highlight highlights a region of text within the given content and region.
func Highlight(content string, area image.Rectangle, startLine, startCol, endLine, endCol int, highlighter Highlighter) string {
	buf := HighlightBuffer(content, area, startLine, startCol, endLine, endCol, highlighter)
	if buf == nil {
		return content
	}
	return buf.Render()
}

// HighlightBuffer highlights a region of text within the given content and
// region, returning a [termbuf.ScreenBuffer].
func HighlightBuffer(content string, area image.Rectangle, startLine, startCol, endLine, endCol int, highlighter Highlighter) *termbuf.ScreenBuffer {
	content = stringext.NormalizeSpace(content)

	if startLine < 0 || startCol < 0 {
		return nil
	}

	if highlighter == nil {
		highlighter = DefaultHighlighter
	}

	width, height := area.Dx(), area.Dy()
	buf := termbuf.NewScreenBuffer(width, height)
	styled := termbuf.NewStyledString(content)
	styled.Draw(&buf, area)

	// Treat -1 as "end of content"
	if endLine < 0 {
		endLine = height - 1
	}
	if endCol < 0 {
		endCol = width
	}

	for y := startLine; y <= endLine && y < height; y++ {
		if y >= buf.Height() {
			break
		}

		line := buf.Line(y)

		// Determine column range for this line
		colStart := 0
		if y == startLine {
			colStart = min(startCol, len(line))
		}

		colEnd := len(line)
		if y == endLine {
			colEnd = min(endCol, len(line))
		}

		// Track last non-empty position as we go
		lastContentX := -1

		// Single pass: check content and track last non-empty position
		for x := colStart; x < colEnd; x++ {
			cell := line.At(x)
			if cell == nil {
				continue
			}

			// Update last content position if non-empty
			if cell.Content != "" && cell.Content != " " {
				lastContentX = x
			}
		}

		// Only apply highlight up to last content position
		highlightEnd := colEnd
		if lastContentX >= 0 {
			highlightEnd = lastContentX + 1
		} else if lastContentX == -1 {
			highlightEnd = colStart // No content on this line
		}

		// Apply highlight style only to cells with content
		for x := colStart; x < highlightEnd; x++ {
			if !image.Pt(x, y).In(area) {
				continue
			}
			cell := line.At(x)
			if cell != nil {
				highlighter(x, y, cell)
			}
		}
	}

	return &buf
}

// ToHighlighter converts a [termstyle.Style] to a [Highlighter].
func ToHighlighter(lgStyle termstyle.Style) Highlighter {
	return func(_ int, _ int, c *termbuf.Cell) *termbuf.Cell {
		if c != nil {
			c.Style = ToStyle(lgStyle)
		}
		return c
	}
}

// ToStyle converts an inline [termstyle.Style] to a [termbuf.Style].
func ToStyle(lgStyle termstyle.Style) termbuf.Style {
	var uvStyle termbuf.Style

	// Colors are already color.Color
	uvStyle.Fg = lgStyle.GetForeground()
	uvStyle.Bg = lgStyle.GetBackground()

	// Build attributes using bitwise OR
	var attrs uint8

	if lgStyle.GetBold() {
		attrs |= termbuf.AttrBold
	}

	if lgStyle.GetItalic() {
		attrs |= termbuf.AttrItalic
	}

	if lgStyle.GetUnderline() {
		uvStyle.Underline = termbuf.UnderlineSingle
	}

	if lgStyle.GetStrikethrough() {
		attrs |= termbuf.AttrStrikethrough
	}

	if lgStyle.GetFaint() {
		attrs |= termbuf.AttrFaint
	}

	if lgStyle.GetBlink() {
		attrs |= termbuf.AttrBlink
	}

	if lgStyle.GetReverse() {
		attrs |= termbuf.AttrReverse
	}

	uvStyle.Attrs = attrs

	return uvStyle
}

// AdjustArea adjusts the given area rectangle by subtracting margins, borders,
// and padding from the style.
func AdjustArea(area image.Rectangle, style termstyle.Style) image.Rectangle {
	topMargin, rightMargin, bottomMargin, leftMargin := style.GetMargin()
	topBorder, rightBorder, bottomBorder, leftBorder := style.GetBorderTopSize(),
		style.GetBorderRightSize(),
		style.GetBorderBottomSize(),
		style.GetBorderLeftSize()
	topPadding, rightPadding, bottomPadding, leftPadding := style.GetPadding()

	return image.Rectangle{
		Min: image.Point{
			X: area.Min.X + leftMargin + leftBorder + leftPadding,
			Y: area.Min.Y + topMargin + topBorder + topPadding,
		},
		Max: image.Point{
			X: area.Max.X - (rightMargin + rightBorder + rightPadding),
			Y: area.Max.Y - (bottomMargin + bottomBorder + bottomPadding),
		},
	}
}
