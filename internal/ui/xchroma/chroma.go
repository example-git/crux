package xchroma

import (
	"image/color"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// lexers.Match glob-matches the filename against every registered lexer's
// patterns, which is surprisingly expensive (hundreds of filepath.Match
// calls per lookup). The result for a given filename is stable, so we
// memoize it. This dominated resize cost in large, code-heavy sessions
// where every diff and code view re-matched on each frame.
var (
	lexerCacheMu sync.RWMutex
	lexerCache   = map[string]chroma.Lexer{}
)

// MatchLexer returns the chroma lexer for the given filename, coalesced and
// memoized. It returns nil when no lexer matches (callers can fall back to
// content analysis). The returned lexer is safe to reuse across calls.
func MatchLexer(fileName string) chroma.Lexer {
	lexerCacheMu.RLock()
	l, ok := lexerCache[fileName]
	lexerCacheMu.RUnlock()
	if ok {
		return l
	}

	l = lexers.Match(fileName)
	if l != nil {
		l = chroma.Coalesce(l)
	}

	lexerCacheMu.Lock()
	lexerCache[fileName] = l
	lexerCacheMu.Unlock()
	return l
}

// Formatter returns a custom Chroma formatter that emits 24-bit ANSI SGR
// sequences directly without per-token Lip Gloss style allocations, while
// preserving a forced background color when supplied.
func Formatter(bgColor color.Color, processValue func(string) string) chroma.Formatter {
	var forcedBgR, forcedBgG, forcedBgB uint8
	hasForcedBg := false
	if bgColor != nil {
		r, g, b, a := bgColor.RGBA()
		if a > 0 {
			forcedBgR = uint8(r >> 8)
			forcedBgG = uint8(g >> 8)
			forcedBgB = uint8(b >> 8)
			hasForcedBg = true
		}
	}

	return chroma.FormatterFunc(func(w io.Writer, style *chroma.Style, it chroma.Iterator) error {
		var sgrBuf [64]byte
		for token := it(); token != chroma.EOF; token = it() {
			value := token.Value
			if processValue != nil {
				value = processValue(value)
			}
			if value == "" {
				continue
			}

			entry := style.Get(token.Type)
			if entry.IsZero() {
				if _, err := io.WriteString(w, value); err != nil {
					return err
				}
				continue
			}

			buf := sgrBuf[:0]
			buf = append(buf, '\x1b', '[')
			first := true
			addSep := func() {
				if !first {
					buf = append(buf, ';')
				}
				first = false
			}
			if entry.Bold == chroma.Yes {
				addSep()
				buf = append(buf, '1')
			}
			if entry.Italic == chroma.Yes {
				addSep()
				buf = append(buf, '3')
			}
			if entry.Underline == chroma.Yes {
				addSep()
				buf = append(buf, '4')
			}
			if entry.Colour.IsSet() {
				addSep()
				buf = append(buf, "38;2;"...)
				buf = strconv.AppendUint(buf, uint64(entry.Colour.Red()), 10)
				buf = append(buf, ';')
				buf = strconv.AppendUint(buf, uint64(entry.Colour.Green()), 10)
				buf = append(buf, ';')
				buf = strconv.AppendUint(buf, uint64(entry.Colour.Blue()), 10)
			}
			if hasForcedBg {
				addSep()
				buf = append(buf, "48;2;"...)
				buf = strconv.AppendUint(buf, uint64(forcedBgR), 10)
				buf = append(buf, ';')
				buf = strconv.AppendUint(buf, uint64(forcedBgG), 10)
				buf = append(buf, ';')
				buf = strconv.AppendUint(buf, uint64(forcedBgB), 10)
			} else if entry.Background.IsSet() {
				addSep()
				buf = append(buf, "48;2;"...)
				buf = strconv.AppendUint(buf, uint64(entry.Background.Red()), 10)
				buf = append(buf, ';')
				buf = strconv.AppendUint(buf, uint64(entry.Background.Green()), 10)
				buf = append(buf, ';')
				buf = strconv.AppendUint(buf, uint64(entry.Background.Blue()), 10)
			}
			if first {
				if _, err := io.WriteString(w, value); err != nil {
					return err
				}
				continue
			}
			buf = append(buf, 'm')

			// Wrap each newline-delimited segment independently to match
			// Lip Gloss's per-line reset semantics.
			if !strings.ContainsRune(value, '\n') {
				if _, err := w.Write(buf); err != nil {
					return err
				}
				if _, err := io.WriteString(w, value); err != nil {
					return err
				}
				if _, err := io.WriteString(w, "\x1b[m"); err != nil {
					return err
				}
				continue
			}

			for i, segment := range strings.Split(value, "\n") {
				if i > 0 {
					if _, err := io.WriteString(w, "\n"); err != nil {
						return err
					}
				}
				if segment == "" {
					continue
				}
				if _, err := w.Write(buf); err != nil {
					return err
				}
				if _, err := io.WriteString(w, segment); err != nil {
					return err
				}
				if _, err := io.WriteString(w, "\x1b[m"); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
