package tools

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"path/filepath"
	"slices"
	"strings"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/pathtranslate"
	"github.com/example-git/crux/internal/permission"
)

const (
	SearchToolName       = "search"
	SearchModeFiles      = "files"
	SearchModeContent    = "content"
	defaultSearchResults = 100
	maxSearchResults     = 1000
	maxSearchContext     = 100
)

//go:embed search.md.tpl
var workspaceSearchDescriptionTmpl []byte

var workspaceSearchDescriptionTpl = template.Must(template.New("workspaceSearchDescription").Parse(string(workspaceSearchDescriptionTmpl)))

type workspaceSearchDescriptionData struct {
	MaxResults     int
	DefaultResults int
}

func workspaceSearchDescription() string {
	return renderTemplate(workspaceSearchDescriptionTpl, workspaceSearchDescriptionData{MaxResults: maxSearchResults, DefaultResults: defaultSearchResults})
}

type SearchParams struct {
	Mode          string   `json:"mode" enum:"files,content" description:"Search mode: files matches file paths by glob pattern; content searches inside files by regex or literal text"`
	Pattern       string   `json:"pattern" description:"File glob in files mode; regex or literal text in content mode"`
	Path          string   `json:"path,omitempty" description:"Search root (default: working directory). Use paths instead for multiple roots."`
	Paths         []string `json:"paths,omitempty" description:"Search several directories or content files in one call, instead of path"`
	Include       string   `json:"include,omitempty" description:"Content mode: include a file glob, e.g. *.{ts,tsx}"`
	Includes      []string `json:"includes,omitempty" description:"Content mode: include files matching any of these globs or include"`
	Excludes      []string `json:"excludes,omitempty" description:"Exclude file globs, e.g. **/vendor/** or *_test.go"`
	LiteralText   bool     `json:"literal_text,omitempty" description:"Content mode: fixed string instead of regex (-F)"`
	IgnoreCase    bool     `json:"ignore_case,omitempty" description:"Content mode: case-insensitive matching (-i)"`
	WholeWord     bool     `json:"whole_word,omitempty" description:"Content mode: match whole words (-w)"`
	Multiline     bool     `json:"multiline,omitempty" description:"Content mode: allow matches across lines (-U); use (?s) for dot to match newlines"`
	Context       int      `json:"context,omitempty" description:"Lines before and after each match (-C, 0-100)"`
	BeforeContext int      `json:"before_context,omitempty" description:"Lines before each match (-B, 0-100)"`
	AfterContext  int      `json:"after_context,omitempty" description:"Lines after each match (-A, 0-100)"`
	OutputMode    string   `json:"output_mode,omitempty" enum:"content,files_with_matches,count" description:"Content mode: matching lines (default), matching paths (-l), or per-file counts (-c)"`
	Limit         int      `json:"limit,omitempty" description:"Maximum results across all paths (default 100, maximum 1000); context lines do not count"`
}

type SearchResponseMetadata struct {
	pathtranslate.PathReferences
	Mode            string `json:"mode"`
	NumberOfFiles   int    `json:"number_of_files,omitempty"`
	NumberOfMatches int    `json:"number_of_matches,omitempty"`
	Truncated       bool   `json:"truncated"`
}

func (p *SearchParams) normalize() error {
	if p.Mode != SearchModeFiles && p.Mode != SearchModeContent {
		return fmt.Errorf(`mode must be "files" or "content"`)
	}
	if p.Pattern == "" {
		return fmt.Errorf("pattern is required")
	}
	if p.Path != "" && len(p.Paths) > 0 {
		return fmt.Errorf("use either path or paths")
	}
	if slices.Contains(p.Paths, "") {
		return fmt.Errorf("paths cannot contain an empty path")
	}
	if p.Limit < 0 || p.Limit > maxSearchResults {
		return fmt.Errorf("limit must be between 0 and %d", maxSearchResults)
	}
	if p.Limit == 0 {
		p.Limit = defaultSearchResults
	}
	for _, n := range []int{p.Context, p.BeforeContext, p.AfterContext} {
		if n < 0 || n > maxSearchContext {
			return fmt.Errorf("context must be between 0 and %d", maxSearchContext)
		}
	}
	p.BeforeContext = cmp.Or(p.BeforeContext, p.Context)
	p.AfterContext = cmp.Or(p.AfterContext, p.Context)
	if p.Mode == SearchModeFiles {
		if p.Include != "" || len(p.Includes) > 0 {
			return fmt.Errorf("include is only valid in content mode")
		}
		if p.LiteralText {
			return fmt.Errorf("literal_text is only valid in content mode")
		}
		if p.IgnoreCase || p.WholeWord || p.Multiline || p.OutputMode != "" || p.BeforeContext+p.AfterContext > 0 {
			return fmt.Errorf("text matching, context and output_mode require content mode")
		}
	} else {
		switch p.OutputMode {
		case "", "content":
			p.OutputMode = "content"
		case "count", "files_with_matches":
			if p.BeforeContext+p.AfterContext > 0 {
				return fmt.Errorf("context requires content output")
			}
		default:
			return fmt.Errorf("output_mode must be content, files_with_matches or count")
		}
	}
	for _, globs := range [][]string{p.Includes, p.Excludes} {
		for _, glob := range globs {
			if glob == "" || strings.HasPrefix(glob, "!") {
				return fmt.Errorf("use non-empty globs without ! in includes and excludes")
			}
		}
	}
	return nil
}

func NewSearchTool(permissions permission.Service, workingDir string, cfg config.ToolSearch) fantasy.AgentTool {
	return newSearchTool(permissions, workingDir, cfg, false)
}

// NewRootedSearchTool confines both search roots and returned paths to rootDir.
func NewRootedSearchTool(permissions permission.Service, rootDir string, cfg config.ToolSearch) fantasy.AgentTool {
	return newSearchTool(permissions, rootDir, cfg, true)
}

func newSearchTool(permissions permission.Service, workingDir string, cfg config.ToolSearch, rooted bool) fantasy.AgentTool {
	return fantasy.NewParallelAgentTool(SearchToolName, workspaceSearchDescription(), func(ctx context.Context, params SearchParams, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
		if err := params.normalize(); err != nil {
			return fantasy.NewTextErrorResponse(err.Error()), nil
		}
		var resolvedRoot string
		if rooted {
			root, err := canonicalToolPath(workingDir, ".")
			if err != nil {
				return fantasy.ToolResponse{}, err
			}
			resolvedRoot = root
		}
		action, description, timeout := "list", "Search files outside working directory: ", cfg.GetFilesTimeout()
		if params.Mode == SearchModeContent {
			action, description, timeout = "read", "Search file contents outside working directory: ", cfg.GetContentTimeout()
		}
		paths := params.Paths
		if len(paths) == 0 {
			paths = []string{cmp.Or(params.Path, ".")}
		}
		var roots []string
		for _, path := range paths {
			root, err := canonicalToolPath(workingDir, path)
			if err != nil {
				if rooted {
					return NewPermissionDeniedResponse(), nil
				}
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}
			if slices.Contains(roots, root) {
				continue
			}
			if rooted {
				if !fsext.HasPrefix(root, resolvedRoot) {
					return NewPermissionDeniedResponse(), nil
				}
			} else {
				granted, err := authorizeExternalPath(ctx, permissions, workingDir, root, call.ID, SearchToolName, action, description+root, params)
				if err != nil {
					return fantasy.ToolResponse{}, err
				}
				if !granted {
					return NewPermissionDeniedResponse(), nil
				}
			}
			roots = append(roots, root)
		}
		searchCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if params.Mode == SearchModeFiles {
			return searchFilePaths(searchCtx, params, roots, resolvedRoot)
		}
		return searchFileContents(searchCtx, params, roots, resolvedRoot)
	})
}

func isWithinRoot(path, resolvedRoot string) bool {
	if resolvedRoot == "" {
		return true
	}
	canonical, err := fsext.CanonicalPath(path)
	return err == nil && fsext.HasPrefix(canonical, resolvedRoot)
}

type searchOutput struct {
	strings.Builder
	metadata SearchResponseMetadata
}

func (out *searchOutput) path(path string) {
	path = filepath.ToSlash(path)
	out.metadata.Paths = append(out.metadata.Paths, pathtranslate.PathReference{Start: out.Len(), End: out.Len() + len(path), Path: path})
	out.WriteString(path)
	out.metadata.NumberOfFiles++
}

func (out *searchOutput) response() (fantasy.ToolResponse, error) {
	if out.Len() == 0 {
		out.WriteString("No files found")
	}
	if out.metadata.Truncated {
		out.WriteString("\n\n(Results are truncated. Consider using a more specific path or pattern.)")
	}
	return fantasy.WithResponseMetadata(fantasy.NewTextResponse(strings.TrimSuffix(out.String(), "\n")), out.metadata), nil
}

func searchFilePaths(ctx context.Context, p SearchParams, roots []string, resolvedRoot string) (fantasy.ToolResponse, error) {
	var out searchOutput
	out.metadata.Mode = SearchModeFiles
	seen := make(map[string]bool)
	for _, root := range roots {
		files, truncated, err := globFiles(ctx, p.Pattern, root, p.Limit+1, p.Excludes)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			return fantasy.NewTextErrorResponse(fmt.Sprintf("error finding files: %v", err)), nil
		}
		out.metadata.Truncated = out.metadata.Truncated || truncated
		for _, file := range files {
			if seen[file] || !isWithinRoot(file, resolvedRoot) {
				continue
			}
			if len(seen) == p.Limit {
				out.metadata.Truncated = true
				return out.response()
			}
			seen[file] = true
			out.path(file)
			out.WriteByte('\n')
		}
	}
	return out.response()
}

func searchFileContents(ctx context.Context, p SearchParams, roots []string, resolvedRoot string) (fantasy.ToolResponse, error) {
	var out searchOutput
	out.metadata.Mode = SearchModeContent
	matches, truncated, err := collectSearchMatches(ctx, p, roots, resolvedRoot)
	if err != nil {
		return fantasy.NewTextErrorResponse(fmt.Sprintf("error searching files: %v", err)), nil
	}
	out.metadata.Truncated = truncated
	if p.OutputMode != "content" {
		for _, m := range matches {
			out.path(m.path)
			if p.OutputMode == "count" {
				fmt.Fprintf(&out, ":%d", m.count)
				out.metadata.NumberOfMatches += m.count
			}
			out.WriteByte('\n')
		}
		return out.response()
	}
	for _, m := range matches {
		out.metadata.NumberOfMatches += m.count
	}
	if len(matches) > 0 {
		fmt.Fprintf(&out, "Found %d matches\n", out.metadata.NumberOfMatches)
	}
	currentFile := ""
	for _, m := range matches {
		if currentFile != m.path {
			if currentFile != "" {
				out.WriteByte('\n')
			}
			currentFile = m.path
			out.path(m.path)
			out.WriteString(":\n")
		}
		text := m.lineText
		if ansi.StringWidth(text) > maxSearchContentWidth {
			text = ansi.Truncate(text, maxSearchContentWidth, "...")
		}
		if m.context {
			fmt.Fprintf(&out, "  Context %d: %s\n", m.lineNum, text)
		} else {
			fmt.Fprintf(&out, "  Line %d, Char %d: %s\n", m.lineNum, m.charNum, text)
		}
	}
	return out.response()
}
