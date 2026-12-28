package chat

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/shell"
)

// FileLinkTarget describes a local filesystem target parsed from a file:// URI.
type FileLinkTarget struct {
	Path   string
	Line   int
	Column int
}

var (
	fragmentLineColRe = regexp.MustCompile(`^(?:[lL])?(\d+)(?:(?:[cC:]|,)?(\d+))?(?:-(?:[lL])?\d+(?:[cC:]\d+)?)?$`)
	pathLineColRe     = regexp.MustCompile(`^(.*?):(\d+)(?::(\d+)|-\d+)?$`)
)

// ParseFileLinkTarget parses a file:// URI into a local filesystem path and
// optional 1-based line and column numbers.
func ParseFileLinkTarget(rawURL, workingDir string) (FileLinkTarget, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return FileLinkTarget{}, fmt.Errorf("invalid file URL %q: %w", rawURL, err)
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return FileLinkTarget{}, fmt.Errorf("unsupported scheme %q (expected file://)", u.Scheme)
	}

	line, col := parseFragmentLocation(u.Fragment)
	if line == 0 && u.RawQuery != "" {
		line, col = parseQueryLocation(u.Query())
	}

	rawPath := normalizeURIPath(u.Path)
	if rawPath == "" {
		return FileLinkTarget{}, fmt.Errorf("file URL %q has an empty path", rawURL)
	}

	var localPath string
	switch {
	case u.Host == "" || strings.EqualFold(u.Host, "localhost"):
		localPath = filepath.FromSlash(rawPath)
	case isWindowsDriveHost(u.Host):
		localPath = filepath.FromSlash(u.Host + "/" + strings.TrimPrefix(rawPath, "/"))
	case u.Host == "~":
		homeDir, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return FileLinkTarget{}, fmt.Errorf("resolve home directory for %q: %w", rawURL, homeErr)
		}
		rel := strings.TrimPrefix(rawPath, "/")
		localPath = filepath.Join(homeDir, filepath.FromSlash(rel))
	default:
		if workingDir == "" {
			return FileLinkTarget{}, fmt.Errorf("unsupported non-local file:// host %q", u.Host)
		}
		rel := strings.TrimPrefix(rawPath, "/")
		candidate := filepath.Join(workingDir, u.Host, filepath.FromSlash(rel))
		candPath, candLine, candCol := stripPathLineSuffix(candidate, line, col)
		if _, statErr := os.Stat(candPath); statErr != nil {
			return FileLinkTarget{}, fmt.Errorf("unsupported non-local file:// host %q", u.Host)
		}
		return FileLinkTarget{Path: candPath, Line: candLine, Column: candCol}, nil
	}

	localPath, line, col = stripPathLineSuffix(localPath, line, col)
	return FileLinkTarget{Path: localPath, Line: line, Column: col}, nil
}

func isWindowsDriveHost(host string) bool {
	return len(host) == 2 && isASCIILetter(host[0]) && host[1] == ':'
}

func normalizeURIPath(p string) string {
	// Convert Windows file:///C:/... paths into C:/...
	if len(p) >= 3 && p[0] == '/' && isASCIILetter(p[1]) && p[2] == ':' {
		return p[1:]
	}
	return p
}

func parseFragmentLocation(frag string) (line, col int) {
	f := strings.TrimSpace(frag)
	if f == "" {
		return 0, 0
	}
	if strings.HasPrefix(strings.ToLower(f), "line=") {
		rest := f[len("line="):]
		if n, err := strconv.Atoi(rest); err == nil && n > 0 {
			return n, 0
		}
	}
	m := fragmentLineColRe.FindStringSubmatch(f)
	if len(m) == 0 {
		return 0, 0
	}
	if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
		line = n
	}
	if len(m) >= 3 && m[2] != "" {
		if c, err := strconv.Atoi(m[2]); err == nil && c > 0 {
			col = c
		}
	}
	return line, col
}

func parseQueryLocation(q url.Values) (line, col int) {
	if rawLine := strings.TrimSpace(q.Get("line")); rawLine != "" {
		if n, err := strconv.Atoi(rawLine); err == nil && n > 0 {
			line = n
		}
	}
	rawCol := strings.TrimSpace(q.Get("col"))
	if rawCol == "" {
		rawCol = strings.TrimSpace(q.Get("column"))
	}
	if rawCol != "" && line > 0 {
		if c, err := strconv.Atoi(rawCol); err == nil && c > 0 {
			col = c
		}
	}
	return line, col
}

func stripPathLineSuffix(p string, line, col int) (string, int, int) {
	if line > 0 {
		return p, line, col
	}
	if _, err := os.Stat(p); err == nil {
		return p, 0, 0
	}
	m := pathLineColRe.FindStringSubmatch(p)
	if len(m) == 0 || m[1] == "" {
		return p, 0, 0
	}
	parsedLine, err := strconv.Atoi(m[2])
	if err != nil || parsedLine <= 0 {
		return p, 0, 0
	}
	parsedCol := 0
	if len(m) >= 4 && m[3] != "" {
		if c, colErr := strconv.Atoi(m[3]); colErr == nil && c > 0 {
			parsedCol = c
		}
	}
	return m[1], parsedLine, parsedCol
}

func formatPathLineCol(path string, line, col int) string {
	if col > 0 {
		return fmt.Sprintf("%s:%d:%d", path, line, col)
	}
	return fmt.Sprintf("%s:%d", path, line)
}

// BuildFileEditorCommand constructs an *exec.Cmd that opens target in $EDITOR
// (falling back to $VISUAL, then nano/notepad), jumping to target.Line (and
// target.Column when supported) only when target.Line > 0.
func BuildFileEditorCommand(ctx context.Context, target FileLinkTarget) (*exec.Cmd, error) {
	if strings.TrimSpace(target.Path) == "" {
		return nil, errors.New("empty file path")
	}
	editorStr := strings.TrimSpace(os.Getenv("EDITOR"))
	if editorStr == "" {
		editorStr = strings.TrimSpace(os.Getenv("VISUAL"))
	}
	if editorStr == "" {
		if runtime.GOOS == "windows" {
			editorStr = "notepad"
		} else {
			editorStr = "nano"
		}
	}

	fields, err := shell.Fields(editorStr, nil)
	if err != nil || len(fields) == 0 {
		fields = strings.Fields(editorStr)
	}
	if len(fields) == 0 {
		return nil, errors.New("empty $EDITOR command")
	}

	bin := fields[0]
	args := append([]string(nil), fields[1:]...)
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(bin)), ".exe")

	if target.Line > 0 {
		switch base {
		case "vi", "vim", "nvim":
			if target.Column > 0 {
				args = append(args, fmt.Sprintf("+call cursor(%d,%d)", target.Line, target.Column), target.Path)
			} else {
				args = append(args, fmt.Sprintf("+%d", target.Line), target.Path)
			}
		case "nano":
			if target.Column > 0 {
				args = append(args, fmt.Sprintf("+%d,%d", target.Line, target.Column), target.Path)
			} else {
				args = append(args, fmt.Sprintf("+%d", target.Line), target.Path)
			}
		case "emacs", "emacsclient", "kak", "micro":
			if target.Column > 0 {
				args = append(args, fmt.Sprintf("+%d:%d", target.Line, target.Column), target.Path)
			} else {
				args = append(args, fmt.Sprintf("+%d", target.Line), target.Path)
			}
		case "gedit", "kate", "less", "more":
			args = append(args, fmt.Sprintf("+%d", target.Line), target.Path)
		case "code", "code-insiders", "codium", "cursor", "windsurf":
			args = append(args, "--goto", formatPathLineCol(target.Path, target.Line, target.Column))
		case "hx", "helix", "zed", "subl", "sublime_text":
			args = append(args, formatPathLineCol(target.Path, target.Line, target.Column))
		default:
			args = append(args, target.Path)
		}
	} else {
		args = append(args, target.Path)
	}

	return exec.CommandContext(ctx, bin, args...), nil
}
