package tools

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/example-git/crux/internal/fsext"
)

// Do not retain entire minified lines or multiline buffers for each candidate.
func boundedSearchText(text string) string {
	const maxBytes = 4096
	if len(text) > maxBytes {
		return strings.ToValidUTF8(text[:maxBytes], "") + "..."
	}
	return strings.Clone(text)
}

func (p SearchParams) acceptsFile(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		rel = filepath.Base(path)
	}
	matches := func(glob string) bool { return fsext.MatchFileGlob(glob, rel) }
	if slices.ContainsFunc(p.Excludes, matches) {
		return false
	}
	if strings.HasPrefix(p.Include, "!") {
		return !matches(p.Include[1:]) && (len(p.Includes) == 0 || slices.ContainsFunc(p.Includes, matches))
	}
	return (p.Include == "" && len(p.Includes) == 0) || (p.Include != "" && matches(p.Include)) || slices.ContainsFunc(p.Includes, matches)
}

func collectSearchMatches(ctx context.Context, p SearchParams, roots []string, jail string) ([]grepMatch, bool, error) {
	var rows []grepMatch
	seen := make(map[string]bool)
	truncated := false
	for _, root := range roots {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		var batch []grepMatch
		var err error
		if getRg() != "" {
			batch, err = ripgrepMatches(ctx, p, root)
		} else {
			batch, err = regexMatches(ctx, p, root)
		}
		if err != nil {
			return nil, false, err
		}
		if len(batch) >= maxRipgrepCandidateMatches {
			truncated = true
		}
		last := ""
		keep := false
		for _, row := range batch {
			if last != row.path {
				last = row.path
				keep = !seen[last] && isWithinRoot(last, jail)
				if keep {
					seen[last] = true
				}
			}
			if !keep {
				continue
			}
			if len(rows) == maxRipgrepCandidateMatches {
				truncated = true
				break
			}
			rows = append(rows, row)
		}
		if len(rows) == maxRipgrepCandidateMatches {
			truncated = true
			break
		}
	}
	// Keep each file's context adjacent, even when several files have identical mtimes.
	slices.SortStableFunc(rows, func(a, b grepMatch) int { return b.modTime.Compare(a.modTime) })
	remaining := p.Limit
	end, after := 0, 0
	for i, row := range rows {
		if !row.context {
			cost := 1
			if p.OutputMode == "content" {
				cost = row.count
			}
			if cost > remaining {
				truncated = true
				if remaining > 0 || row.continuation {
					rows[i].count = remaining
					end = i + 1
				}
				break
			}
			remaining -= cost
			after = p.AfterContext
			end = i + 1
		} else if after > 0 && rows[end-1].path == row.path && row.lineNum == rows[end-1].lineNum+1 {
			after--
			end = i + 1
		}
	}
	return rows[:end], truncated, ctx.Err()
}

// The portable fallback streams ordinary searches. Only multiline matching
// requires a complete file, with a bound on the temporary buffer.
func regexFileRows(ctx context.Context, p SearchParams, re *regexp.Regexp, path string, capacity int) ([]grepMatch, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var source io.Reader = file
	var spans [][]int
	if p.Multiline {
		const maxFile = 8 << 20
		data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxFile {
			return nil, fmt.Errorf("multiline search without ripgrep supports files up to 8 MiB")
		}
		spans = re.FindAllIndex(data, 100001)
		if len(spans) > 100000 {
			return nil, fmt.Errorf("too many multiline matches without ripgrep; narrow the pattern")
		}
		// With -U, ripgrep counts matches rather than matching lines.
		if p.OutputMode == "count" && len(spans) > 0 {
			return []grepMatch{{count: len(spans)}}, nil
		}
		source = bytes.NewReader(data)
	}
	var rows, before []grepMatch
	line, offset, after, count := 0, 0, 0, 0
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	scanner.Split(func(data []byte, eof bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			return i + 1, data[:i], nil
		}
		if eof && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line++
		text := bytes.TrimSuffix(scanner.Bytes(), []byte{'\r'})
		column, starts := 0, 0
		continuation := false
		if p.Multiline {
			for len(spans) > 0 && spans[0][1] <= offset && spans[0][0] < offset {
				spans = spans[1:]
			}
			if len(spans) > 0 && spans[0][0] <= offset+len(scanner.Bytes()) {
				column = max(1, spans[0][0]-offset+1)
				continuation = spans[0][0] < offset
				for _, span := range spans {
					if span[0] > offset+len(scanner.Bytes()) {
						break
					}
					if span[0] >= offset {
						starts++
					}
				}
			}
			offset += len(scanner.Bytes()) + 1
		} else if loc := re.FindIndex(text); loc != nil {
			column = loc[0] + 1
			starts = 1
		}
		if column != 0 {
			count++
		}
		if p.OutputMode == "files_with_matches" && count > 0 {
			break
		}
		if p.OutputMode != "content" {
			continue
		}
		if column == 0 && after == 0 && p.BeforeContext == 0 {
			continue
		}
		row := grepMatch{lineNum: line, charNum: column, context: column == 0, lineText: boundedSearchText(string(text)), count: starts, continuation: continuation}
		if column != 0 {
			rows = append(rows, before...)
			before = before[:0]
			after = p.AfterContext
		} else if after > 0 {
			after--
		} else {
			if len(before) == p.BeforeContext {
				before = before[1:]
			}
			before = append(before, row)
			continue
		}
		rows = append(rows, row)
		if len(rows) >= capacity {
			return rows[:capacity], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if p.OutputMode != "content" && count > 0 {
		return []grepMatch{{count: count}}, nil
	}
	return rows, nil
}
