package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/skills"
	"github.com/stretchr/testify/require"
)

func TestAgenticFetchRootedViewToolJail(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	outsideDir := t.TempDir()

	insideFile := filepath.Join(tmpDir, "page-1.md")
	require.NoError(t, os.WriteFile(insideFile, []byte("hello inside"), 0o600))

	outsideFile := filepath.Join(outsideDir, "secret.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte("TOP_SECRET"), 0o600))

	symlinkPath := filepath.Join(tmpDir, "escape.md")
	require.NoError(t, os.Symlink(outsideFile, symlinkPath))

	viewTool := tools.NewRootedViewTool(nil, nil, nil, nil, tmpDir)
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "sess-1")

	callView := func(path string) fantasy.ToolResponse {
		t.Helper()
		input, err := json.Marshal(tools.ViewParams{FilePath: path})
		require.NoError(t, err)
		resp, err := viewTool.Run(ctx, fantasy.ToolCall{ID: "tc-1", Name: tools.ViewToolName, Input: string(input)})
		require.NoError(t, err)
		return resp
	}

	okResp := callView(insideFile)
	require.False(t, okResp.IsError)
	require.Contains(t, okResp.Content, "hello inside")

	for _, denied := range []string{
		filepath.Join(tmpDir, "..", filepath.Base(outsideDir), "secret.txt"),
		outsideFile,
		symlinkPath,
		skills.BuiltinPrefix + "foo/SKILL.md",
	} {
		resp := callView(denied)
		require.Truef(t, resp.IsError, "expected %s to be denied", denied)
		require.NotContains(t, resp.Content, "TOP_SECRET")
	}
}

func TestAgenticFetchRootedSearchToolJail(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	outsideDir := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "page-1.md"), []byte("NEEDLE inside"), 0o600))
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte("NEEDLE outside secret"), 0o600))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(tmpDir, "leak.md")))

	searchTool := tools.NewRootedSearchTool(nil, tmpDir, config.ToolSearch{})
	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, "sess-1")

	callSearch := func(params tools.SearchParams) fantasy.ToolResponse {
		t.Helper()
		input, err := json.Marshal(params)
		require.NoError(t, err)
		resp, err := searchTool.Run(ctx, fantasy.ToolCall{ID: "tc-1", Name: tools.SearchToolName, Input: string(input)})
		require.NoError(t, err)
		return resp
	}

	// Content search inside tmpDir succeeds and excludes symlink pointing outside.
	resp := callSearch(tools.SearchParams{Mode: tools.SearchModeContent, Pattern: "NEEDLE"})
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "page-1.md")
	require.NotContains(t, resp.Content, "outside secret")
	require.NotContains(t, resp.Content, "leak.md")

	// Files search excludes symlink pointing outside.
	filesResp := callSearch(tools.SearchParams{Mode: tools.SearchModeFiles, Pattern: "*.md"})
	require.False(t, filesResp.IsError)
	require.Contains(t, filesResp.Content, "page-1.md")
	require.NotContains(t, filesResp.Content, "leak.md")

	// Explicit path outside tmpDir is hard-denied.
	for _, path := range []string{
		outsideDir,
		filepath.Join(tmpDir, "..", filepath.Base(outsideDir)),
	} {
		denied := callSearch(tools.SearchParams{Mode: tools.SearchModeContent, Pattern: "NEEDLE", Path: path})
		require.Truef(t, denied.IsError, "expected path %s to be denied", path)
		require.NotContains(t, denied.Content, "outside secret")
	}
}

func TestWebFetchSSRFMetadataGuardAndDelimiters(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	blockedClient := tools.NewFetchHTTPClient(150*time.Millisecond, false)
	blockedTool := tools.NewWebFetchToolWithIdentity(tmpDir, blockedClient, tools.FetchIdentity{})
	input, err := json.Marshal(tools.WebFetchParams{URL: "http://169.254.169.254/latest/meta-data/"})
	require.NoError(t, err)

	resp, err := blockedTool.Run(t.Context(), fantasy.ToolCall{ID: "tc-1", Name: tools.WebFetchToolName, Input: string(input)})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "refusing to connect to cloud metadata address")

	// With allowMetadata=true, the dialer does not refuse with the metadata SSRF error.
	allowedClient := tools.NewFetchHTTPClient(100*time.Millisecond, true)
	allowedTool := tools.NewWebFetchToolWithIdentity(tmpDir, allowedClient, tools.FetchIdentity{})
	allowedResp, err := allowedTool.Run(t.Context(), fantasy.ToolCall{ID: "tc-2", Name: tools.WebFetchToolName, Input: string(input)})
	require.NoError(t, err)
	require.NotContains(t, allowedResp.Content, "refusing to connect to cloud metadata address")
}
