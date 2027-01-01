package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/fsext"
)

// regexCache provides thread-safe caching of compiled regex patterns
type regexCache struct {
	*csync.Map[string, *regexp.Regexp]
}

// newRegexCache creates a new regex cache
func newRegexCache() *regexCache {
	return &regexCache{
		Map: csync.NewMap[string, *regexp.Regexp](),
	}
}

// get retrieves a compiled regex from cache or compiles and caches it
func (rc *regexCache) get(pattern string) (*regexp.Regexp, error) {
	re, ok := rc.Get(pattern)
	if ok && re != nil {
		return re, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	rc.Set(pattern, re)
	return re, nil
}

// ResetCache clears compiled regex caches to prevent unbounded growth across sessions.
func ResetCache() {
	searchRegexCache.Reset(map[string]*regexp.Regexp{})
}

var searchRegexCache = newRegexCache()

type grepMatch struct {
	context      bool
	continuation bool
	count        int // Match starts on this line, or the file total in count mode.
	path         string
	modTime      time.Time
	lineNum      int
	charNum      int
	lineText     string
}

const maxSearchContentWidth = 500

func searchFiles(ctx context.Context, pattern, rootPath, include string, limit int) ([]grepMatch, bool, error) {
	p := SearchParams{Pattern: pattern, Include: include, OutputMode: "content", Limit: limit}
	return collectSearchMatches(ctx, p, []string{rootPath}, "")
}

const maxRipgrepCandidateMatches = 5000

func ripgrepMatches(ctx context.Context, p SearchParams, path string) ([]grepMatch, error) {
	cmd := getRgSearchCmd(ctx, p.Pattern, path, p.Include)
	if cmd == nil {
		return nil, fmt.Errorf("embedded ripgrep is unavailable on this platform")
	}

	if filepath.IsAbs(path) {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			cmd.Dir = path
		}
	}
	if p.LiteralText {
		cmd.Args = append(cmd.Args, "--fixed-strings")
	}
	if p.IgnoreCase {
		cmd.Args = append(cmd.Args, "--ignore-case")
	}
	if p.WholeWord {
		cmd.Args = append(cmd.Args, "--word-regexp")
	}
	if p.Multiline {
		cmd.Args = append(cmd.Args, "--multiline")
	}
	if p.BeforeContext > 0 {
		cmd.Args = append(cmd.Args, fmt.Sprintf("--before-context=%d", p.BeforeContext))
	}
	if p.AfterContext > 0 {
		cmd.Args = append(cmd.Args, fmt.Sprintf("--after-context=%d", p.AfterContext))
	}
	for _, glob := range p.Includes {
		cmd.Args = append(cmd.Args, "--glob="+glob)
	}
	for _, glob := range p.Excludes {
		cmd.Args = append(cmd.Args, "--glob=!"+glob)
	}
	if p.OutputMode == "content" {
		cmd.Args = append(cmd.Args, "--json", "--line-number")
	} else {
		// Count directly in rg instead of decoding every matching line.
		if p.Multiline {
			cmd.Args = append(cmd.Args, "--count-matches")
		} else {
			cmd.Args = append(cmd.Args, "--count")
		}
		if p.OutputMode == "files_with_matches" {
			cmd.Args = append(cmd.Args, "--max-count=1")
		}
	}
	// Only add ignore files if they exist
	for _, ignoreFile := range []string{".gitignore", ".cruxignore"} {
		ignorePath := filepath.Join(path, ignoreFile)
		if _, err := os.Stat(ignorePath); err == nil {
			cmd.Args = append(cmd.Args, "--ignore-file", ignorePath)
		}
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return regexMatches(ctx, p, path)
	}

	var matches []grepMatch
	modTimes := make(map[string]time.Time)
	skipped := make(map[string]bool)
	walker := fsext.NewFastGlobWalker(path)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	if p.OutputMode != "content" {
		scanner.Split(splitRipgrepCount)
	}
	capped := false
	var parseErr error
	for scanner.Scan() {
		var match ripgrepMatch
		var count int
		if p.OutputMode != "content" {
			name, n, _ := strings.Cut(scanner.Text(), "\x00")
			match.Data.Path.Text = name
			count, parseErr = strconv.Atoi(strings.TrimSpace(n))
			if parseErr != nil {
				break
			}
		} else {
			if parseErr = json.Unmarshal(scanner.Bytes(), &match); parseErr != nil {
				break
			}
			if match.Type != "match" && match.Type != "context" {
				continue
			}
		}
		filePath := match.Data.Path.Text
		if filePath == "" || skipped[filePath] {
			continue
		}
		modTime, ok := modTimes[filePath]
		if !ok {
			fi, statErr := os.Stat(filePath)
			if statErr != nil || walker.ShouldSkip(filePath) || (filePath == path && !p.acceptsFile(path, filePath)) {
				skipped[filePath] = true
				continue
			}
			modTime = fi.ModTime()
			modTimes[filePath] = modTime
		}
		if p.OutputMode != "content" {
			matches = append(matches, grepMatch{path: filePath, modTime: modTime, count: count})
			if len(matches) >= maxRipgrepCandidateMatches {
				capped = true
				break
			}
			continue
		}
		column := 0
		if len(match.Data.Submatches) > 0 {
			column = match.Data.Submatches[0].Start + 1
		}
		text := strings.TrimSuffix(match.Data.Lines.Text, "\n")
		if !p.Multiline && p.BeforeContext+p.AfterContext == 0 {
			text = strings.TrimSpace(text)
		}
		lineNum := match.Data.LineNumber
		offset, next := 0, 0
		for line := range strings.SplitSeq(text, "\n") {
			row := grepMatch{path: filePath, modTime: modTime, lineNum: lineNum, charNum: column, lineText: boundedSearchText(strings.TrimSuffix(line, "\r")), context: match.Type == "context"}
			if p.Multiline && !row.context {
				spans := match.Data.Submatches
				row.continuation = next > 0 && spans[next-1].End > offset
				for next < len(spans) && spans[next].Start <= offset+len(line) {
					row.count++
					next++
				}
				offset += len(line) + 1
			} else if !row.context {
				row.count = 1
			}
			matches = append(matches, row)
			if len(matches) >= maxRipgrepCandidateMatches {
				break
			}
			lineNum++
			column = 1
		}
		if len(matches) >= maxRipgrepCandidateMatches {
			capped = true
			break
		}
	}
	scanErr := scanner.Err()
	_ = stdout.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if capped {
		return matches, nil
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if scanErr != nil {
		return nil, scanErr
	}
	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return []grepMatch{}, nil
		}
		return nil, fmt.Errorf("ripgrep: %w", waitErr)
	}
	return matches, nil
}

// --count -H -0 separates the path from the count with NUL. Paths may contain newlines.
func splitRipgrepCount(data []byte, eof bool) (int, []byte, error) {
	if sep := bytes.IndexByte(data, 0); sep >= 0 {
		if n := bytes.IndexByte(data[sep:], '\n'); n >= 0 {
			return sep + n + 1, data[:sep+n], nil
		}
	}
	if eof && len(data) > 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

type ripgrepMatch struct {
	Type string `json:"type"`
	Data struct {
		Path struct {
			Text string `json:"text"`
		} `json:"path"`
		Lines struct {
			Text string `json:"text"`
		} `json:"lines"`
		LineNumber int `json:"line_number"`
		Submatches []struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"submatches"`
	} `json:"data"`
}

func regexMatches(ctx context.Context, p SearchParams, rootPath string) ([]grepMatch, error) {
	var matches []grepMatch
	pattern := p.Pattern
	if p.LiteralText {
		pattern = regexp.QuoteMeta(pattern)
	}
	if p.WholeWord {
		pattern = `\b(?:` + pattern + `)\b`
	}
	if p.IgnoreCase {
		pattern = "(?i)" + pattern
	}
	if p.Multiline {
		pattern = "(?m)" + pattern
	}
	// Use cached regex compilation
	regex, err := searchRegexCache.get(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid regex pattern: %w", err)
	}

	// Create walker with gitignore and cruxignore support
	walker := fsext.NewFastGlobWalker(rootPath)

	err = filepath.Walk(rootPath, func(path string, info os.FileInfo, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // Skip errors
		}

		if info.IsDir() {
			// Check if directory should be skipped
			if walker.ShouldSkip(path) {
				return filepath.SkipDir
			}
			return nil // Continue into directory
		}

		// Use walker's shouldSkip method for files
		if walker.ShouldSkip(path) {
			return nil
		}

		// Skip hidden files (starting with a dot) to match ripgrep's default behavior
		base := filepath.Base(path)
		if base != "." && strings.HasPrefix(base, ".") {
			return nil
		}

		if !info.Mode().IsRegular() || !p.acceptsFile(rootPath, path) || !isTextFile(path) {
			return nil
		}
		rows, err := regexFileRows(ctx, p, regex, path, maxRipgrepCandidateMatches-len(matches))
		if err != nil {
			return err
		}
		for i := range rows {
			rows[i].path = path
			rows[i].modTime = info.ModTime()
		}
		matches = append(matches, rows...)
		if len(matches) >= maxRipgrepCandidateMatches {
			return filepath.SkipAll
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return matches, nil
}

// isTextFile checks if a file is a text file by examining its MIME type.
func isTextFile(filePath string) bool {
	file, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer file.Close()

	// Read first 512 bytes for MIME type detection.
	buffer := make([]byte, 512)
	n, err := file.Read(buffer)
	if err != nil && err != io.EOF {
		return false
	}

	// Detect content type.
	contentType := http.DetectContentType(buffer[:n])

	// Check if it's a text MIME type.
	return strings.HasPrefix(contentType, "text/") ||
		contentType == "application/json" ||
		contentType == "application/xml" ||
		contentType == "application/javascript" ||
		contentType == "application/x-sh"
}
