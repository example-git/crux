package chat

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
)

// WrapOSC8FilePath wraps display in an OSC 8 file:// hyperlink when absPath is
// an absolute filesystem path. Otherwise it returns display unchanged.
func WrapOSC8FilePath(display, absPath string) string {
	if display == "" || absPath == "" || !filepath.IsAbs(absPath) {
		return display
	}
	slashPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	u := (&url.URL{
		Scheme: "file",
		Path:   slashPath,
	}).String()
	return ansi.SetHyperlink(u) + display + ansi.ResetHyperlink()
}

// WrapOSC8URLs scans rendered ANSI text and wraps bare http://, https://, and
// file:// URLs outside existing OSC 8 hyperlinks with OSC 8 sequences so
// terminals support native Cmd/Ctrl+Click and in-TUI hyperlink clicking.
func WrapOSC8URLs(rendered string) string {
	if !strings.Contains(rendered, "http://") && !strings.Contains(rendered, "https://") && !strings.Contains(rendered, "file://") {
		return rendered
	}

	var out strings.Builder
	out.Grow(len(rendered) + 64)

	inOSC8 := false
	prevWasEscape := false
	i := 0
	for i < len(rendered) {
		// Copy ANSI escape sequences verbatim while tracking OSC 8 state.
		if rendered[i] == '\x1b' {
			end, osc8State, changed := scanEscapeSeq(rendered, i)
			if changed {
				inOSC8 = osc8State
			}
			out.WriteString(rendered[i:end])
			prevWasEscape = true
			i = end
			continue
		}

		if !inOSC8 && (strings.HasPrefix(rendered[i:], "https://") || strings.HasPrefix(rendered[i:], "http://") || strings.HasPrefix(rendered[i:], "file://")) {
			// Require a plausible boundary before the scheme so strings like
			// "foohttps://..." aren't linked mid-word. Ignore ANSI escape end
			// bytes (e.g. 'm' in "\x1b[34m") immediately preceding a URL.
			if !prevWasEscape && i > 0 && isURLWordChar(rendered[i-1]) {
				out.WriteByte(rendered[i])
				prevWasEscape = false
				i++
				continue
			}
			end := i
			for end < len(rendered) && isURLBodyByte(rendered[end]) {
				end++
			}
			rawURL := rendered[i:end]
			cleanURL := trimTrailingURLPunct(rawURL)
			valid := false
			switch {
			case strings.HasPrefix(cleanURL, "https://"):
				valid = len(cleanURL) > len("https://")
			case strings.HasPrefix(cleanURL, "http://"):
				valid = len(cleanURL) > len("http://")
			case strings.HasPrefix(cleanURL, "file:///"):
				valid = len(cleanURL) > len("file:///")
			case strings.HasPrefix(cleanURL, "file://"):
				valid = len(cleanURL) > len("file://")
			}
			if valid {
				out.WriteString(ansi.SetHyperlink(cleanURL))
				out.WriteString(cleanURL)
				out.WriteString(ansi.ResetHyperlink())
				out.WriteString(rawURL[len(cleanURL):])
			} else {
				out.WriteString(rawURL)
			}
			prevWasEscape = false
			i = end
			continue
		}

		out.WriteByte(rendered[i])
		prevWasEscape = false
		i++
	}
	return out.String()
}

// scanEscapeSeq advances past an ANSI escape sequence beginning at rendered[start]
// and reports whether it opens or closes an OSC 8 hyperlink.
func scanEscapeSeq(rendered string, start int) (end int, osc8Open bool, changed bool) {
	if start+1 >= len(rendered) {
		return start + 1, false, false
	}
	switch rendered[start+1] {
	case '[': // CSI
		i := start + 2
		for i < len(rendered) && (rendered[i] < 0x40 || rendered[i] > 0x7E) {
			i++
		}
		if i < len(rendered) {
			i++
		}
		return i, false, false
	case ']': // OSC
		i := start + 2
		termStart := -1
		for i < len(rendered) {
			if rendered[i] == '\x07' {
				termStart = i
				i++
				break
			}
			if rendered[i] == '\x1b' && i+1 < len(rendered) && rendered[i+1] == '\\' {
				termStart = i
				i += 2
				break
			}
			i++
		}
		if termStart >= start+4 && strings.HasPrefix(rendered[start+2:termStart], "8;") {
			payload := rendered[start+4 : termStart]
			// Format: 8;<params>;<uri>
			if semi := strings.IndexByte(payload, ';'); semi >= 0 {
				uri := payload[semi+1:]
				return i, uri != "", true
			}
		}
		return i, false, false
	default:
		return start + 2, false, false
	}
}

func isURLWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isURLBodyByte(b byte) bool {
	if b <= 0x20 || b == 0x7f {
		return false
	}
	switch b {
	case '<', '>', '"', '\'', '`', '\\':
		return false
	default:
		return true
	}
}

func trimTrailingURLPunct(u string) string {
	for len(u) > 0 {
		last := u[len(u)-1]
		switch last {
		case '.', ',', ';', ':', '!', '?', '>', ']', '"', '\'':
			u = u[:len(u)-1]
		case ')':
			if strings.Count(u, ")") > strings.Count(u, "(") {
				u = u[:len(u)-1]
			} else {
				return u
			}
		case '}':
			if strings.Count(u, "}") > strings.Count(u, "{") {
				u = u[:len(u)-1]
			} else {
				return u
			}
		default:
			return u
		}
	}
	return u
}
