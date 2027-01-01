// Package logo renders Crux and provider wordmarks.
package logo

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/internal/ui/styles"
)

// letterform represents a letterform. It can be stretched horizontally by
// a given amount via the boolean argument.
type letterform func(bool) string

const diag = `╱`

// Opts are the options for rendering the Crux title art.
type Opts struct {
	FieldColor   color.Color // diagonal lines
	TitleColorA  color.Color // left gradient ramp point
	TitleColorB  color.Color // right gradient ramp point
	VersionColor color.Color // version text color
	Width        int         // width of the rendered logo, used for truncation
	Sidebar      bool

	// Title overrides the rendered wordmark (e.g. a provider name such as
	// "CLAUDE"). When set, the word is rendered as bold gradient text
	// instead of the Crux glyph.
	Title string
}

// Render renders the Crux logo. Set the argument to true to render the narrow
// version, intended for use in a sidebar.
//
// The compact argument determines whether it renders compact for the sidebar
// or wider for the main pane.
func Render(base termstyle.Style, version string, compact bool, o Opts) string {
	fg := func(c color.Color, s string) string {
		return termstyle.NewStyle().Foreground(c).Render(s)
	}

	// Title.
	const spacing = 1
	wordLetterforms := []letterform{LetterC, LetterR, LetterU, LetterX}
	// Custom wordmark (provider branding): use the letterform art when
	// every letter has a form, otherwise fall back to plain text below.
	var plainTitle string
	var shortTitle string
	if o.Title != "" {
		title := strings.ToUpper(o.Title)
		if IsShortTitle(title) {
			wordmark, err := ConvertASCIIArt(title, "blocks-in-two-lines-filled")
			if err == nil {
				shortTitle = wordmark
			}
		}
		if shortTitle == "" {
			if forms, ok := lettersFor(title); ok && len([]rune(title)) <= 5 {
				wordLetterforms = forms
			} else if len([]rune(title)) <= 5 {
				wordmark, err := ConvertASCIIArt(title, "blurred-black")
				if err == nil {
					shortTitle = wordmark
				} else {
					plainTitle = title
				}
			} else {
				plainTitle = title
			}
		}
	}

	wordmark := renderWord(spacing, -1, wordLetterforms...)
	if shortTitle != "" {
		wordmark = shortTitle
	}
	if plainTitle != "" {
		wordmark = plainTitle
	}
	wordmarkWidth := termstyle.Width(wordmark)
	centerSidebarContent := compact && (o.Title == "" || plainTitle != "" || o.Sidebar)
	contentWidth := wordmarkWidth
	if centerSidebarContent {
		contentWidth = max(contentWidth, o.Width)
	}
	b := new(strings.Builder)
	for r := range strings.SplitSeq(wordmark, "\n") {
		if centerSidebarContent {
			r = termstyle.PlaceHorizontal(contentWidth, termstyle.Center, r)
		}
		fmt.Fprintln(b, styles.ApplyForegroundGrad(base, r, o.TitleColorA, o.TitleColorB))
	}
	wordmark = b.String()

	version = ansi.Truncate(version, contentWidth, "…") // truncate version if too long.
	gap := max(0, wordmarkWidth-termstyle.Width(version))
	metaRow := strings.Repeat(" ", gap) + fg(o.VersionColor, version)
	if centerSidebarContent {
		metaRow = termstyle.PlaceHorizontal(contentWidth, termstyle.Center, fg(o.VersionColor, version))
	}

	// Join the meta row and big title.
	wordmark = strings.TrimSuffix(metaRow+"\n"+wordmark, "\n")

	// Narrow version. Fields above and below span the full requested
	// width so the logo block fills its container (e.g. the sidebar).
	if compact {
		fieldWidth := max(wordmarkWidth, o.Width)
		field := fg(o.FieldColor, strings.Repeat(diag, fieldWidth))
		return strings.Join([]string{field, field, wordmark, field, ""}, "\n")
	}

	fieldHeight := termstyle.Height(wordmark)

	// Left field.
	leftWidth := 6
	rightWidth := 15
	if o.Width > 0 {
		available := max(0, o.Width-wordmarkWidth-2)
		leftWidth = available / 2
		rightWidth = available - leftWidth
	}
	leftFieldRow := fg(o.FieldColor, strings.Repeat(diag, leftWidth))
	leftField := new(strings.Builder)
	for range fieldHeight {
		fmt.Fprintln(leftField, leftFieldRow)
	}

	// Right field.
	const stepDownAt = 0
	rightField := new(strings.Builder)
	for i := range fieldHeight {
		width := rightWidth
		if i >= stepDownAt {
			width = max(0, rightWidth-(i-stepDownAt))
		}
		fmt.Fprint(rightField, fg(o.FieldColor, strings.Repeat(diag, width)), "\n")
	}

	// Return the wide version.
	const hGap = " "
	logo := termstyle.JoinHorizontal(termstyle.Top, leftField.String(), hGap, wordmark, hGap, rightField.String())
	if o.Width > 0 {
		// Truncate the logo to the specified width.
		lines := strings.Split(logo, "\n")
		for i, line := range lines {
			lines[i] = ansi.Truncate(line, o.Width, "")
		}
		logo = strings.Join(lines, "\n")
	}
	return logo
}

func IsShortTitle(title string) bool {
	length := len([]rune(title))
	return length > 5 && length < 8
}

// SmallRender renders a smaller version of the Crux logo, suitable for
// smaller windows or sidebar usage.
func SmallRender(t *styles.Styles, width int, o Opts) string {
	name := "Crux"
	if o.Title != "" {
		name = o.Title
	}
	gradA, gradB := t.Logo.SmallGradFromColor, t.Logo.SmallGradToColor
	if o.TitleColorA != nil && o.TitleColorB != nil {
		gradA, gradB = o.TitleColorA, o.TitleColorB
	}
	title := styles.ApplyBoldForegroundGrad(t.Logo.GradCanvas, name, gradA, gradB)
	if o.Sidebar {
		title = ansi.Truncate(title, max(0, width), "")
		remaining := max(0, width-ansi.StringWidth(title)-2)
		if remaining > 0 {
			return t.Logo.SmallDiagonals.Render(strings.Repeat("╱", remaining/2)) + " " + title + " " + t.Logo.SmallDiagonals.Render(strings.Repeat("╱", remaining-remaining/2))
		}
		return termstyle.PlaceHorizontal(width, termstyle.Center, title)
	}
	remainingWidth := width - termstyle.Width(title) - 1 // 1 for the space after the name
	if remainingWidth > 0 {
		lines := strings.Repeat("╱", remainingWidth)
		title = fmt.Sprintf("%s %s", title, t.Logo.SmallDiagonals.Render(lines))
	}
	return title
}
