package chat

import (
	"image"
	"image/color"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/displaywidth"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
)

// CleanCopyable is implemented by chat items that can extract clean plain text
// (stripping markdown chrome, UI margins/gutters, and unwrapping soft-wrapped
// lines) and map visual lines back to logical wrapped line spans.
type CleanCopyable interface {
	ExtractSelection(width, startLine, startCol, endLine, endCol int) (string, bool)
	LogicalLineSpan(width, visualLine int) (startLine, endLine int)
}

var (
	atxHeadingPrefixRE  = regexp.MustCompile(`^\s{0,3}#{1,6}\s+`)
	atxHeadingSuffixRE  = regexp.MustCompile(`\s+#+\s*$`)
	setextUnderlineRE   = regexp.MustCompile(`^\s{0,3}(?:=+|-+)\s*$`)
	blockquotePrefixRE  = regexp.MustCompile(`^\s{0,3}(?:>\s?)+`)
	renderedHeadingRE   = regexp.MustCompile(`^(#{1,6})\s+`)
	renderedQuoteRE     = regexp.MustCompile(`^(\s*│\s?)`)
	codeLineGutterRE    = regexp.MustCompile(`^(\s*\d+\s+)`)
	disclosureFooterRE  = regexp.MustCompile(`^[▸▾]\s+Full (?:code|diff|output)\b`)
	hiddenLinesFooterRE = regexp.MustCompile(`^…\s*\(\d+\s+lines?\s+hidden\)`)
)

// MarkdownToPlainText converts markdown source into clean human-readable text
// without syntax markers (fences, heading hashes, emphasis delimiters,
// blockquote rails, or raw link brackets). Indentation inside fenced code
// blocks and inner characters inside inline code spans are preserved verbatim.
func MarkdownToPlainText(md string) string {
	if md == "" {
		return ""
	}
	md = strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(md, "\n")
	out := make([]string, 0, len(lines))

	inFence := false
	fenceChar := byte(0)
	fenceLen := 0

	for _, line := range lines {
		trimmedLeft := strings.TrimLeft(line, " \t")
		if !inFence {
			if n, ch, ok := parseFenceMarker(trimmedLeft); ok {
				inFence = true
				fenceChar = ch
				fenceLen = n
				continue
			}
			// Drop Setext heading underlines when following a non-blank text line.
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" && setextUnderlineRE.MatchString(line) {
				// Leave bare horizontal rules alone only if not a setext title;
				// in markdown a line directly under non-blank text is a setext underline.
				continue
			}
			// Strip ATX headings.
			if atxHeadingPrefixRE.MatchString(line) {
				line = atxHeadingPrefixRE.ReplaceAllString(line, "")
				line = atxHeadingSuffixRE.ReplaceAllString(line, "")
			} else if blockquotePrefixRE.MatchString(line) {
				line = blockquotePrefixRE.ReplaceAllString(line, "")
			}
			out = append(out, stripInlineMarkdown(line))
			continue
		}

		// Closing fence: same char, length >= fenceLen, trailing whitespace only.
		if n, ch, ok := parseFenceMarker(trimmedLeft); ok && ch == fenceChar && n >= fenceLen && strings.TrimSpace(trimmedLeft[n:]) == "" {
			inFence = false
			continue
		}
		out = append(out, line)
	}

	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func parseFenceMarker(trimmed string) (count int, ch byte, ok bool) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, false
	}
	ch = trimmed[0]
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	return count, ch, count >= 3
}

func stripInlineMarkdown(s string) string {
	if !strings.ContainsAny(s, "`[]<>!*_~") {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	for i < len(s) {
		ch := s[i]
		// Inline code spans: preserve verbatim.
		if ch == '`' {
			n := 0
			for i+n < len(s) && s[i+n] == '`' {
				n++
			}
			delim := s[i : i+n]
			if closeIdx := strings.Index(s[i+n:], delim); closeIdx >= 0 {
				inner := s[i+n : i+n+closeIdx]
				// CommonMark trims a single leading and trailing space when both present and non-all-space.
				if len(inner) >= 2 && inner[0] == ' ' && inner[len(inner)-1] == ' ' && strings.TrimSpace(inner) != "" {
					inner = inner[1 : len(inner)-1]
				}
				out.WriteString(inner)
				i += n + closeIdx + n
				continue
			}
			out.WriteString(delim)
			i += n
			continue
		}

		// Autolinks: <https://...>, <http://...>, or <file://...>
		if ch == '<' && (strings.HasPrefix(s[i+1:], "https://") || strings.HasPrefix(s[i+1:], "http://") || strings.HasPrefix(s[i+1:], "file://")) {
			if gt := strings.IndexByte(s[i+1:], '>'); gt >= 0 && !strings.ContainsAny(s[i+1:i+1+gt], " \t") {
				out.WriteString(s[i+1 : i+1+gt])
				i += gt + 2
				continue
			}
		}

		// Images ![alt](url) and Links [label](url)
		if (ch == '!' && i+1 < len(s) && s[i+1] == '[') || ch == '[' {
			isImg := ch == '!'
			bracketStart := i
			if isImg {
				bracketStart = i + 1
			}
			if closeBracket := findMatchingBracket(s, bracketStart); closeBracket >= 0 &&
				closeBracket+1 < len(s) && s[closeBracket+1] == '(' {
				if closeParen := findMatchingParen(s, closeBracket+1); closeParen >= 0 {
					label := stripInlineMarkdown(s[bracketStart+1 : closeBracket])
					target := strings.TrimSpace(s[closeBracket+2 : closeParen])
					// Strip optional markdown link title: url "title"
					if sp := strings.IndexAny(target, " \t"); sp >= 0 {
						target = target[:sp]
					}
					switch {
					case target == "" || strings.HasPrefix(target, "#"):
						out.WriteString(label)
					case label == "" || label == target:
						out.WriteString(target)
					default:
						out.WriteString(label + " (" + target + ")")
					}
					i = closeParen + 1
					continue
				}
			}
		}

		// Multi-char emphasis / strikethrough: ***, **, __, ~~
		for _, tok := range []string{"***", "**", "~~", "__"} {
			if strings.HasPrefix(s[i:], tok) {
				// For "__", don't strip inside snake_case identifiers.
				if tok == "__" && i > 0 && isIdentChar(s[i-1]) {
					continue
				}
				if closeIdx := strings.Index(s[i+len(tok):], tok); closeIdx > 0 {
					inner := s[i+len(tok) : i+len(tok)+closeIdx]
					if strings.TrimSpace(inner) != "" && inner[0] != ' ' && inner[len(inner)-1] != ' ' {
						out.WriteString(stripInlineMarkdown(inner))
						i += len(tok) + closeIdx + len(tok)
						goto next
					}
				}
			}
		}

		// Single * or _ emphasis at word boundaries (leaves a * b, *.go, snake_case untouched).
		if (ch == '*' || ch == '_') && i+1 < len(s) && s[i+1] != ' ' && s[i+1] != '\t' && s[i+1] != ch {
			if ch == '_' && i > 0 && isIdentChar(s[i-1]) {
				out.WriteByte(ch)
				i++
				continue
			}
			if closeIdx := findClosingEmph(s, i+1, ch); closeIdx > i+1 {
				inner := s[i+1 : closeIdx]
				if ch == '*' || closeIdx+1 >= len(s) || !isIdentChar(s[closeIdx+1]) {
					out.WriteString(stripInlineMarkdown(inner))
					i = closeIdx + 1
					continue
				}
			}
		}

		out.WriteByte(ch)
		i++
	next:
	}
	return out.String()
}

func findMatchingBracket(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findMatchingParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findClosingEmph(s string, start int, ch byte) int {
	for i := start; i < len(s); i++ {
		if s[i] == ch && s[i-1] != ' ' && s[i-1] != '\t' {
			// Avoid matching inside "**" or "__".
			if i+1 < len(s) && s[i+1] == ch {
				i++
				continue
			}
			return i
		}
	}
	return -1
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// FindSmartWordBoundaries selects a sysadmin-friendly token on double click:
// URLs, file paths (including :line:col), CLI flags (--foo-bar), host:port,
// kebab-case, snake_case, and dotted config keys are selected as one unit while
// outer quotes/brackets/parens and trailing sentence punctuation are trimmed.
type graphemeSpan struct {
	text  string
	start int
	end   int
}

func FindSmartWordBoundaries(line string, col int) (startCol, endCol int) {
	if line == "" || col < 0 {
		return 0, 0
	}
	var spans []graphemeSpan
	pos := 0
	it := displaywidth.StringGraphemes(line)
	for it.Next() {
		g := it.Value()
		w := displaywidth.String(g)
		if w <= 0 {
			w = 0
		}
		spans = append(spans, graphemeSpan{text: g, start: pos, end: pos + w})
		pos += w
	}
	if len(spans) == 0 {
		return 0, 0
	}

	idx := -1
	for i, sp := range spans {
		if col >= sp.start && col < sp.end {
			idx = i
			break
		}
	}
	if idx < 0 || strings.TrimSpace(spans[idx].text) == "" {
		return col, col
	}

	// Expand across non-whitespace to capture full URLs, paths, flags, etc.
	lo := idx
	for lo > 0 && !isSmartBreakSpace(spans[lo-1].text) {
		lo--
	}
	hi := idx
	for hi+1 < len(spans) && !isSmartBreakSpace(spans[hi+1].text) {
		hi++
	}

	// Trim enclosing quotes/brackets and trailing sentence punctuation.
	token := joinSpans(spans[lo : hi+1])
	hasScheme := strings.Contains(token, "://")
	for lo < hi {
		first := spans[lo].text
		if strings.ContainsAny(first, "\"'`<([{") {
			lo++
			continue
		}
		break
	}
	for hi > lo {
		last := spans[hi].text
		cur := joinSpans(spans[lo : hi+1])
		switch last {
		case "\"", "'", "`", ">", ",", ";", ":":
			hi--
			continue
		case ".":
			// Preserve hidden-file paths like "./foo" or "...".
			if !strings.HasPrefix(cur, ".") {
				hi--
				continue
			}
		case ")":
			if !hasScheme || strings.Count(cur, ")") > strings.Count(cur, "(") {
				hi--
				continue
			}
		case "]":
			if strings.Count(cur, "]") > strings.Count(cur, "[") {
				hi--
				continue
			}
		case "}":
			if strings.Count(cur, "}") > strings.Count(cur, "{") {
				hi--
				continue
			}
		}
		break
	}

	// If the user clicked inside a plain key=value pair (not a URL), narrow to
	// the clicked half when separated by '=' or '|' or ','.
	token = joinSpans(spans[lo : hi+1])
	if !hasScheme && strings.ContainsAny(token, "=|,") {
		subLo := idx
		for subLo > lo && !strings.ContainsAny(spans[subLo-1].text, "=|,") {
			subLo--
		}
		subHi := idx
		for subHi < hi && !strings.ContainsAny(spans[subHi+1].text, "=|,") {
			subHi++
		}
		if subLo <= subHi && !strings.ContainsAny(spans[idx].text, "=|,") {
			lo, hi = subLo, subHi
		}
	}

	return spans[lo].start, spans[hi].end
}

func isSmartBreakSpace(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func joinSpans(spans []graphemeSpan) string {
	var b strings.Builder
	for _, sp := range spans {
		b.WriteString(sp.text)
	}
	return b.String()
}

// bufRow holds a normalized visual row extracted from a decoded ScreenBuffer.
type bufRow struct {
	text         string
	rawColStart  int
	isCodeBlock  bool
	isBoxBorder  bool
	isBlank      bool
	gutterWidth  int
	isContGutter bool
}

func renderToScreenBuffer(content string, width int) (termbuf.ScreenBuffer, int) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(content, "\n")
	w := max(1, width)
	for _, line := range lines {
		w = max(w, ansi.GraphemeWidth.StringWidth(line))
	}
	h := max(1, len(lines))
	buf := termbuf.NewScreenBuffer(w, h)
	buf.Method = ansi.GraphemeWidth
	termbuf.NewStyledString(content).Draw(&buf, image.Rect(0, 0, w, h))
	return buf, len(lines)
}

func colorsEqual(a, b color.Color) bool {
	if a == nil || b == nil {
		return false
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

func rowSliceText(line termbuf.Line, startCol, endCol int, panelBg color.Color, stripInlineCodePad bool, isCodeBlock bool) string {
	if startCol < 0 {
		startCol = 0
	}
	if endCol < 0 || endCol > len(line) {
		endCol = len(line)
	}
	if startCol >= endCol {
		return ""
	}
	var sb strings.Builder
	for x := startCol; x < endCol; x++ {
		cell := line.At(x)
		if cell == nil || cell.Width == 0 {
			continue
		}
		if stripInlineCodePad && !isCodeBlock && cell.Content == " " && colorsEqual(cell.Style.Bg, panelBg) {
			prevBg := x > 0 && line.At(x-1) != nil && colorsEqual(line.At(x-1).Style.Bg, panelBg)
			nextBg := x+1 < len(line) && line.At(x+1) != nil && colorsEqual(line.At(x+1).Style.Bg, panelBg)
			if prevBg != nextBg {
				// Leading or trailing 1-space padding injected by Glamour inline code.
				continue
			}
		}
		sb.WriteString(cell.Content)
	}
	return strings.TrimRight(sb.String(), " ")
}

func detectMarkdownRowInfo(line termbuf.Line, panelBg color.Color) bufRow {
	full := rowSliceText(line, 0, len(line), nil, false, false)
	trimmed := strings.TrimSpace(full)
	if trimmed == "" {
		return bufRow{isBlank: true}
	}
	// Thinking-box top/bottom borders.
	if strings.HasPrefix(trimmed, "╭") && strings.HasSuffix(trimmed, "╮") && strings.Contains(trimmed, "─") {
		return bufRow{text: full, isBoxBorder: true}
	}
	if strings.HasPrefix(trimmed, "╰") && strings.HasSuffix(trimmed, "╯") && strings.Contains(trimmed, "─") {
		return bufRow{text: full, isBoxBorder: true}
	}
	// Glamour CodeBlock rows have a 2-col outer margin followed by panelBg cells.
	if panelBg != nil && len(line) > 3 {
		bgCols := 0
		for x := 2; x < len(line); x++ {
			c := line.At(x)
			if c != nil && colorsEqual(c.Style.Bg, panelBg) {
				bgCols++
			}
		}
		if bgCols >= 4 && (line.At(0) == nil || !colorsEqual(line.At(0).Style.Bg, panelBg)) &&
			line.At(2) != nil && colorsEqual(line.At(2).Style.Bg, panelBg) {
			return bufRow{
				text:        rowSliceText(line, 2, len(line), panelBg, false, true),
				rawColStart: 2,
				isCodeBlock: true,
			}
		}
	}
	return bufRow{text: rowSliceText(line, 0, len(line), panelBg, true, false)}
}

// cleanMarkdownVisualLine strips Glamour prose heading hashes, blockquote rails,
// and thinking-box frame borders/bullets from a rendered row.
func cleanMarkdownVisualLine(s string, isCodeBlock bool) string {
	if isCodeBlock {
		return s
	}
	trimmed := strings.TrimSpace(s)
	// Closed thinking box center row: │ THOUGHTS ▾ │
	if strings.HasPrefix(trimmed, "│") && strings.HasSuffix(trimmed, "│") && len([]rune(trimmed)) >= 2 {
		inner := strings.TrimPrefix(trimmed, "│")
		inner = strings.TrimSuffix(inner, "│")
		return strings.TrimSpace(inner)
	}
	// Open thinking box bullet row: • text
	if strings.HasPrefix(s, "• ") {
		s = s[len("• "):]
	}
	// Strip blockquote rails.
	for {
		m := renderedQuoteRE.FindStringIndex(s)
		if m == nil {
			break
		}
		s = s[m[1]:]
	}
	// Strip heading prefix hashes (`## Heading`).
	if loc := renderedHeadingRE.FindStringIndex(s); loc != nil {
		s = s[loc[1]:]
	}
	return s
}

// buildLogicalRowMap maps each visual row index to a logical line index from
// sourceLogicalLines and determines whether wrapping from y to y+1 requires a
// separating space (true) or should concatenate directly (false, e.g. long URL).
func buildLogicalRowMap(visualRows []bufRow, sourceLogicalLines []string) (rowToLogical []int, joinSpace []bool) {
	n := len(visualRows)
	rowToLogical = make([]int, n)
	joinSpace = make([]bool, n)
	for i := range rowToLogical {
		rowToLogical[i] = -1
	}

	nextSynthetic := len(sourceLogicalLines)
	logIdx := 0
	logPos := 0

	for y := range n {
		vr := visualRows[y]
		if vr.isBlank || vr.isBoxBorder {
			rowToLogical[y] = nextSynthetic
			nextSynthetic++
			if vr.isBlank && logIdx < len(sourceLogicalLines) && strings.TrimSpace(sourceLogicalLines[logIdx]) == "" {
				logIdx++
				logPos = 0
			}
			continue
		}

		clean := strings.TrimSpace(cleanMarkdownVisualLine(vr.text, vr.isCodeBlock))
		if clean == "" {
			rowToLogical[y] = nextSynthetic
			nextSynthetic++
			continue
		}

		// Try matching against current logical line remainder first.
		matched, newPos, hadSpace := matchFragment(sourceLogicalLines, logIdx, logPos, clean)
		if matched {
			rowToLogical[y] = logIdx
			if y > 0 && rowToLogical[y-1] == logIdx {
				joinSpace[y-1] = hadSpace
			}
			logPos = newPos
			if logPos >= len(strings.TrimRight(sourceLogicalLines[logIdx], " ")) {
				logIdx++
				logPos = 0
			}
			continue
		}

		// Look ahead a bounded window for the start of a matching logical line.
		foundIdx := -1
		foundPos := 0
		limit := min(len(sourceLogicalLines), logIdx+12)
		for candidate := logIdx; candidate < limit; candidate++ {
			if strings.TrimSpace(sourceLogicalLines[candidate]) == "" {
				continue
			}
			if ok, np, _ := matchFragment(sourceLogicalLines, candidate, 0, clean); ok {
				foundIdx = candidate
				foundPos = np
				break
			}
		}
		if foundIdx >= 0 {
			logIdx = foundIdx
			logPos = foundPos
			rowToLogical[y] = logIdx
			if logPos >= len(strings.TrimRight(sourceLogicalLines[logIdx], " ")) {
				logIdx++
				logPos = 0
			}
			continue
		}

		// Fallback: assign its own standalone logical line.
		rowToLogical[y] = nextSynthetic
		nextSynthetic++
	}
	return rowToLogical, joinSpace
}

// matchFragment checks whether clean appears at or immediately after pos inside
// logicalLines[idx] (tolerating Glamour list bullet prefixes like "• " or "1. ").
func matchFragment(logicalLines []string, idx, pos int, clean string) (matched bool, newPos int, hadSpace bool) {
	if idx < 0 || idx >= len(logicalLines) {
		return false, 0, false
	}
	line := strings.TrimRight(logicalLines[idx], " ")
	if pos >= len(line) {
		return false, 0, false
	}

	probe := clean
	rem := line[pos:]
	// Skip leading whitespace before matching.
	trimmedRem := strings.TrimLeft(rem, " \t")
	wsSkipped := len(rem) - len(trimmedRem)
	if pos > 0 && wsSkipped > 0 {
		hadSpace = true
	}

	tryMatch := func(target, p string) (int, bool) {
		if p == "" {
			return 0, false
		}
		if strings.HasPrefix(target, p) {
			return len(p), true
		}
		return 0, false
	}

	if adv, ok := tryMatch(trimmedRem, probe); ok {
		return true, pos + wsSkipped + adv, hadSpace
	}

	// Handle Glamour replacing markdown list markers ("- ", "* ") with "• ".
	if strings.HasPrefix(probe, "• ") && pos == 0 {
		for _, mdBullet := range []string{"- ", "* ", "+ "} {
			if strings.HasPrefix(trimmedRem, mdBullet) {
				if adv, ok := tryMatch(trimmedRem[len(mdBullet):], probe[len("• "):]); ok {
					return true, pos + wsSkipped + len(mdBullet) + adv, false
				}
			}
		}
	}

	// Handle leading spaces on continuation matching when source line had one space.
	if pos > 0 && !hadSpace {
		trimmed := strings.TrimLeft(probe, " \t")
		if adv, ok := tryMatch(trimmedRem, trimmed); ok {
			return true, pos + wsSkipped + adv, wsSkipped > 0
		}
	}

	return false, 0, false
}

// extractMarkdownSelection renders a markdown chat item's unhighlighted view,
// cleans Glamour artifacts, and unwraps soft-wrapped lines across both
// single-line and multi-line selections.
func extractMarkdownSelection(rendered, rawMarkdown string, panelBg color.Color, width, startLine, startCol, endLine, endCol int) (string, bool) {
	if startLine < 0 || startCol < 0 {
		return "", false
	}
	buf, lineCount := renderToScreenBuffer(rendered, width)
	if endLine < 0 || endLine >= lineCount {
		endLine = lineCount - 1
	}
	if startLine >= lineCount || startLine > endLine {
		return "", false
	}
	if endCol < 0 {
		endCol = buf.Width()
	}

	visualRows := make([]bufRow, lineCount)
	for y := range lineCount {
		visualRows[y] = detectMarkdownRowInfo(buf.Line(y), panelBg)
	}
	logicalLines := strings.Split(MarkdownToPlainText(rawMarkdown), "\n")
	rowToLogical, joinSpace := buildLogicalRowMap(visualRows, logicalLines)

	var out strings.Builder
	prevLogical := -1
	prevY := -1
	for y := startLine; y <= endLine; y++ {
		vr := visualRows[y]
		if vr.isBoxBorder {
			continue
		}
		line := buf.Line(y)
		cStart := 0
		if y == startLine {
			cStart = max(startCol, vr.rawColStart)
		} else {
			cStart = vr.rawColStart
		}
		cEnd := len(line)
		if y == endLine {
			cEnd = min(endCol, len(line))
		}
		seg := rowSliceText(line, cStart, cEnd, panelBg, true, vr.isCodeBlock)
		if y > startLine || cStart == vr.rawColStart {
			seg = cleanMarkdownVisualLine(seg, vr.isCodeBlock)
		}
		if vr.isBlank {
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			prevLogical = rowToLogical[y]
			prevY = y
			continue
		}
		if prevY >= 0 {
			if rowToLogical[y] == prevLogical && prevLogical >= 0 && !vr.isCodeBlock {
				// Soft-wrapped continuation of the same logical line.
				seg = strings.TrimLeft(seg, " \t")
				if joinSpace[prevY] && out.Len() > 0 && seg != "" {
					out.WriteByte(' ')
				}
			} else {
				out.WriteByte('\n')
			}
		}
		out.WriteString(seg)
		prevLogical = rowToLogical[y]
		prevY = y
	}
	return strings.TrimRight(out.String(), "\n"), true
}

func markdownLogicalLineSpan(rendered, rawMarkdown string, panelBg color.Color, width, visualLine int) (int, int) {
	buf, lineCount := renderToScreenBuffer(rendered, width)
	if visualLine < 0 || visualLine >= lineCount {
		return visualLine, visualLine
	}
	visualRows := make([]bufRow, lineCount)
	for y := range lineCount {
		visualRows[y] = detectMarkdownRowInfo(buf.Line(y), panelBg)
	}
	logicalLines := strings.Split(MarkdownToPlainText(rawMarkdown), "\n")
	rowToLogical, _ := buildLogicalRowMap(visualRows, logicalLines)
	target := rowToLogical[visualLine]
	if target < 0 {
		return visualLine, visualLine
	}
	lo, hi := visualLine, visualLine
	for lo > 0 && rowToLogical[lo-1] == target {
		lo--
	}
	for hi+1 < lineCount && rowToLogical[hi+1] == target {
		hi++
	}
	return lo, hi
}

// extractToolOrShellSelection cleans line-number gutters, diff prefixes (when
// only additions/context are selected), UI disclosure footers, and hardwrapped
// continuation lines for code, diff, bash, and plain tool outputs.
func extractToolOrShellSelection(rendered, rawSource string, width, startLine, startCol, endLine, endCol int) (string, bool) {
	if startLine < 0 || startCol < 0 {
		return "", false
	}
	buf, lineCount := renderToScreenBuffer(rendered, width)
	if endLine < 0 || endLine >= lineCount {
		endLine = lineCount - 1
	}
	if startLine >= lineCount || startLine > endLine {
		return "", false
	}
	if endCol < 0 {
		endCol = buf.Width()
	}

	origLines := strings.Split(strings.ReplaceAll(rendered, "\r\n", "\n"), "\n")
	rawLines := make([]string, lineCount)
	for y := range lineCount {
		rawLines[y] = rowSliceText(buf.Line(y), 0, buf.Width(), nil, false, true)
	}

	// Detect View-style code line number gutter across the selected lines.
	gutterW := detectLineNumberGutter(rawLines, startLine, endLine)
	// Detect diff-only-additions/context stripping when no gutter matched.
	stripDiffPlus := false
	if gutterW == 0 {
		stripDiffPlus = shouldStripUnifiedDiffAddPrefix(rawLines, startLine, endLine)
	}

	// If no gutter matched and we have rawSource, try logical wrap alignment.
	var visualRows []bufRow
	var rowToLogical []int
	var joinSpace []bool
	if gutterW == 0 && rawSource != "" {
		visualRows = make([]bufRow, lineCount)
		for y := range lineCount {
			visualRows[y] = bufRow{text: rawLines[y], isBlank: strings.TrimSpace(rawLines[y]) == ""}
		}
		sourceLines := strings.Split(strings.ReplaceAll(rawSource, "\r\n", "\n"), "\n")
		rowToLogical, joinSpace = buildLogicalRowMap(visualRows, sourceLines)
	}

	var out strings.Builder
	prevLogical := -1
	prevY := -1
	for y := startLine; y <= endLine; y++ {
		trimmed := strings.TrimSpace(rawLines[y])
		if y > startLine && (disclosureFooterRE.MatchString(trimmed) || hiddenLinesFooterRE.MatchString(trimmed)) {
			continue
		}
		if y == startLine && endLine > startLine && (disclosureFooterRE.MatchString(trimmed) || hiddenLinesFooterRE.MatchString(trimmed)) {
			continue
		}

		cStart := 0
		if y == startLine {
			cStart = startCol
		}
		cEnd := buf.Width()
		if y == endLine {
			cEnd = min(endCol, buf.Width())
		}

		isCont := false
		if gutterW > 0 {
			if cStart < gutterW {
				cStart = gutterW
			}
			// A row whose gutter slice is all spaces is a soft-wrapped continuation of the prior line.
			gutterSlice := rowSliceText(buf.Line(y), 0, gutterW, nil, false, true)
			isCont = strings.TrimSpace(gutterSlice) == ""
		}

		// Preserve trailing spaces inside a wrapped line when the next row is a continuation.
		nextIsCont := false
		if gutterW > 0 && y+1 <= endLine {
			nextGutter := rowSliceText(buf.Line(y+1), 0, gutterW, nil, false, true)
			nextTrim := strings.TrimSpace(rawLines[y+1])
			nextIsCont = nextTrim != "" && !disclosureFooterRE.MatchString(nextTrim) && strings.TrimSpace(nextGutter) == ""
		}
		seg := rowSliceText(buf.Line(y), cStart, cEnd, nil, false, true)
		if nextIsCont {
			lineEnd := min(cEnd, len(buf.Line(y)))
			if y < len(origLines) {
				lineEnd = min(lineEnd, ansi.GraphemeWidth.StringWidth(origLines[y]))
			}
			var rawSeg strings.Builder
			for x := max(0, cStart); x < lineEnd; x++ {
				if cell := buf.Line(y).At(x); cell != nil && cell.Width > 0 {
					rawSeg.WriteString(cell.Content)
				}
			}
			seg = rawSeg.String()
		}
		if stripDiffPlus && cStart == 0 {
			if strings.HasPrefix(seg, "+ ") || strings.HasPrefix(seg, "  ") {
				seg = seg[2:]
			} else if seg == "+" || seg == " " {
				seg = ""
			}
		}

		if prevY >= 0 {
			switch {
			case gutterW > 0 && isCont:
				// Hardwrapped code line continuation: join without newline or injected space.
			case rowToLogical != nil && rowToLogical[y] == prevLogical && prevLogical >= 0:
				if joinSpace[prevY] && out.Len() > 0 && seg != "" {
					out.WriteByte(' ')
				}
			default:
				out.WriteByte('\n')
			}
		}
		out.WriteString(seg)
		if rowToLogical != nil {
			prevLogical = rowToLogical[y]
		}
		prevY = y
	}
	return strings.TrimRight(out.String(), "\n"), true
}

func detectLineNumberGutter(rawLines []string, startLine, endLine int) int {
	numbered := 0
	minGutter := 0
	for y := startLine; y <= endLine; y++ {
		if strings.TrimSpace(rawLines[y]) == "" {
			continue
		}
		if disclosureFooterRE.MatchString(strings.TrimSpace(rawLines[y])) {
			continue
		}
		if m := codeLineGutterRE.FindString(rawLines[y]); m != "" {
			// Ensure gutter is left-aligned digit + space (at least 1 space separator after digits).
			w := termstyle.Width(m)
			if minGutter == 0 || w < minGutter {
				minGutter = w
			}
			numbered++
			continue
		}
		// Allow continuation rows with leading spaces matching gutter width.
		if minGutter > 0 && len(rawLines[y]) >= minGutter && strings.TrimSpace(rawLines[y][:minGutter]) == "" {
			continue
		}
		return 0
	}
	if numbered == 0 {
		return 0
	}
	return minGutter
}

func shouldStripUnifiedDiffAddPrefix(rawLines []string, startLine, endLine int) bool {
	additions := 0
	for y := startLine; y <= endLine; y++ {
		s := rawLines[y]
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || disclosureFooterRE.MatchString(trimmed) || hiddenLinesFooterRE.MatchString(trimmed) {
			continue
		}
		if strings.HasPrefix(s, "- ") || s == "-" || strings.HasPrefix(s, "@@") {
			return false
		}
		if strings.HasPrefix(s, "+ ") || s == "+" {
			additions++
			continue
		}
		if strings.HasPrefix(s, "  ") {
			continue
		}
		return false
	}
	return additions > 0
}
