package chat

import (
	"strings"

	"github.com/example-git/crux/foundation/mdrender"
)

// openFenceTail is how much of an open code block a flush re-renders before
// the lines above it are settled.
const openFenceTail = 2 << 10

// openFence caches the settled lines of a code block that is still streaming
// in. A settled chunk is highlighted on its own, so a comment or string
// spanning two chunks can be miscolored until the block closes and is
// rendered whole again, while keeping streaming O(1) per token instead of
// re-highlighting the entire growing code block on every flush.
type openFence struct {
	opener string
	text   string
	render string
}

// renderOpenFence renders trail, the text after stablePrefix, when it ends
// inside a long open code block. It reports false when trail does not, and the
// caller must then render trail whole.
func (s *streamingMarkdown) renderOpenFence(trail string, renderer *mdrender.TermRenderer) (string, bool) {
	rest, extends := strings.CutPrefix(trail, s.fence.text)
	bodyStart := 0
	if s.fence.text == "" {
		s.fence.opener, bodyStart = findOpenFence(trail)
		extends = bodyStart > 0 && len(trail) > openFenceTail
	} else if extends {
		extends = countFenceLines(rest) == 0
	}
	if !extends {
		s.fence = openFence{}
		return "", false
	}

	if len(rest) > openFenceTail {
		if cut := openFenceCut(rest, bodyStart, strings.Trim(s.fence.opener, "`~ ") == ""); cut > 0 {
			chunk, ok := s.renderFenceChunk(rest[:cut], renderer)
			if !ok {
				return "", false
			}
			if idx := strings.LastIndexByte(chunk, '\n'); idx >= 0 {
				chunk = chunk[:idx+1]
			}
			s.fence.text += rest[:cut]
			s.fence.render += chunk
			rest = rest[cut:]
		}
	}
	tail, ok := s.renderFenceChunk(rest, renderer)
	if !ok {
		return "", false
	}
	combined := trimMarkdownMargins(s.fence.render + tail)
	if s.stablePrefixRender == "" {
		return combined, true
	}
	return glueRenders(s.stablePrefixRender, combined), true
}

func (s *streamingMarkdown) renderFenceChunk(chunk string, renderer *mdrender.TermRenderer) (string, bool) {
	if s.fence.text == "" {
		out, err := renderMarkdownFragment(chunk, renderer)
		return out, err == nil
	}
	out, err := renderMarkdownFragment(s.fence.opener+"\n"+chunk, renderer)
	if err != nil {
		return "", false
	}
	return trimMarkdownMargins(out) + "\n", true
}

// findOpenFence returns the line opening the code block text ends in and the
// offset of the block's first line, or 0 when text is not known to end in one.
func findOpenFence(text string) (opener string, bodyStart int) {
	offset := 0
	for line := range splitLines(text) {
		next := offset + len(line) + 1
		if isFenceLine(line) {
			if bodyStart > 0 || (len(line) > 0 && line[0] == ' ') || deltaHasHTMLorRef(text[:offset]) {
				return "", 0
			}
			opener, bodyStart = line, next
		}
		offset = next
	}
	return opener, bodyStart
}

// openFenceCut returns where to settle code: after the last blank line
// followed by an unindented line, where a comment or string is least likely
// to be open. Plain text may be settled at any line break.
func openFenceCut(code string, after int, plain bool) int {
	for p := blankLineBefore(code, len(code)); p > after; p = blankLineBefore(code, p-1) {
		if p < len(code) && code[p] != ' ' && code[p] != '\t' {
			return p
		}
	}
	if plain {
		if p := strings.LastIndexByte(code[:len(code)-1], '\n'); p >= 0 && p+1 > after {
			return p + 1
		}
	}
	return 0
}
