package sqlitedriver

import (
	"net/url"
	"path/filepath"
	"strings"
)

// Pragma configures a single SQLite PRAGMA on opened connections.
type Pragma struct {
	Name  string
	Value string
}

// Options configures a SQLite database connection across supported drivers.
type Options struct {
	ReadOnly        bool
	CreateIfMissing bool
	TxLockImmediate bool
	Pragmas         []Pragma
}

func fileURI(path string) string {
	if strings.HasPrefix(path, "file:") {
		return path
	}
	normalized := filepath.ToSlash(path)
	if len(normalized) >= 3 && normalized[1] == ':' && (normalized[2] == '/' || normalized[2] == '\\') {
		normalized = "/" + strings.ReplaceAll(normalized, "\\", "/")
	} else if strings.HasPrefix(normalized, `\\`) {
		normalized = strings.ReplaceAll(normalized, "\\", "/")
	} else if !strings.HasPrefix(normalized, "/") {
		if abs, err := filepath.Abs(path); err == nil {
			normalized = filepath.ToSlash(abs)
			if !strings.HasPrefix(normalized, "/") {
				normalized = "/" + normalized
			}
		}
	}
	return (&url.URL{Scheme: "file", Path: normalized}).String()
}
