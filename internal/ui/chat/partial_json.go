package chat

import (
	"strconv"
	"strings"
)

// partialJSONString extracts the decoded prefix of a string field from a
// potentially incomplete JSON object string (used for live streaming tool
// headers before json.Unmarshal succeeds).
func partialJSONString(raw, key string) string {
	valStart := findPartialJSONValue(raw, key)
	if valStart < 0 || valStart >= len(raw) || raw[valStart] != '"' {
		return ""
	}
	return readPartialJSONString(raw[valStart+1:])
}

// partialJSONStringList extracts decoded string elements from a potentially
// incomplete JSON string-array field.
func partialJSONStringList(raw, key string) []string {
	valStart := findPartialJSONValue(raw, key)
	if valStart < 0 || valStart >= len(raw) || raw[valStart] != '[' {
		return nil
	}
	var out []string
	i := valStart + 1
	for i < len(raw) {
		for i < len(raw) && isJSONSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] == ']' {
			break
		}
		if raw[i] == ',' {
			i++
			continue
		}
		if raw[i] != '"' {
			break
		}
		start := i + 1
		item, next := readPartialJSONStringEnd(raw[start:])
		if item != "" {
			out = append(out, item)
		}
		if next < 0 {
			break
		}
		i = start + next + 1
	}
	return out
}

func findPartialJSONValue(raw, key string) int {
	needle := `"` + key + `"`
	idx := 0
	for {
		pos := strings.Index(raw[idx:], needle)
		if pos < 0 {
			return -1
		}
		pos += idx
		// Ensure this isn't the suffix of another key or preceded by an escape.
		if pos > 0 && raw[pos-1] == '\\' {
			idx = pos + len(needle)
			continue
		}
		i := pos + len(needle)
		for i < len(raw) && isJSONSpace(raw[i]) {
			i++
		}
		if i < len(raw) && raw[i] == ':' {
			i++
			for i < len(raw) && isJSONSpace(raw[i]) {
				i++
			}
			return i
		}
		idx = pos + len(needle)
	}
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func readPartialJSONString(s string) string {
	val, _ := readPartialJSONStringEnd(s)
	return val
}

func readPartialJSONStringEnd(s string) (string, int) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '"' {
			return b.String(), i
		}
		if ch == '\\' {
			if i+1 >= len(s) {
				break
			}
			i++
			switch s[i] {
			case '"', '\\', '/':
				b.WriteByte(s[i])
			case 'n':
				b.WriteByte(' ')
			case 'r':
				// drop CR in single-line headers
			case 't':
				b.WriteByte(' ')
			case 'u':
				if i+4 < len(s) {
					if r, err := strconv.ParseInt(s[i+1:i+5], 16, 32); err == nil {
						b.WriteRune(rune(r))
						i += 4
						continue
					}
				}
				return b.String(), -1
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(ch)
	}
	return b.String(), -1
}
