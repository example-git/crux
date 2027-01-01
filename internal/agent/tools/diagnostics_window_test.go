package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/liaison/protocol"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/lsp"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticWindowBoundsEntriesAndPreservesCounts(t *testing.T) {
	var window diagnosticWindow
	for i := range 100 {
		severity := protocol.SeverityWarning
		if i%2 == 0 {
			severity = protocol.SeverityError
		}
		window.add(diagnosticEntry{path: fmt.Sprintf("file-%03d.go", i), source: "test", diagnostic: protocol.Diagnostic{Severity: severity, Message: "diagnostic"}})
	}
	require.Len(t, window.entries, 10)
	require.Equal(t, 100, window.total)
	require.Equal(t, 50, window.errors)
	require.Equal(t, 50, window.warnings)
	for _, entry := range window.entries {
		require.Equal(t, protocol.SeverityError, entry.diagnostic.Severity)
	}
	var output strings.Builder
	window.write(&output, "project_diagnostics")
	require.Contains(t, output.String(), "... and 90 more diagnostics")
	require.Equal(t, 10, strings.Count(output.String(), "Error:"))
}

func TestNotifyAndCollectFastFileErrors(t *testing.T) {
	t.Parallel()

	workingDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	filePath := filepath.Join(workingDir, "main.go")
	require.NoError(t, os.WriteFile(filePath, []byte("package main\n"), 0o644))

	// 1. Nil manager returns "" immediately.
	require.Empty(t, notifyAndCollectFastFileErrors(t.Context(), nil, filePath))

	autoFalse := false
	store := config.NewTestStore(&config.Config{
		Options: &config.Options{
			AutoLSP: &autoFalse,
		},
	})
	mgr := lsp.NewManager(store)

	client := lsp.NewHeadlessClient("gopls", workingDir, []string{"go"})
	client.SetServerState(lsp.StateStarting)
	mgr.Clients().Set("gopls", client)

	// 2. Client still starting returns "" in <50ms without blocking.
	start := time.Now()
	require.Empty(t, notifyAndCollectFastFileErrors(t.Context(), mgr, filePath))
	require.Less(t, time.Since(start), 50*time.Millisecond)

	// 3. Ready client with warning-only diagnostics returns "".
	client.SetServerState(lsp.StateReady)
	uri := protocol.DocumentURI(protocol.URIFromPath(filePath))
	warnParams, err := json.Marshal(protocol.PublishDiagnosticsParams{
		URI: uri,
		Diagnostics: []protocol.Diagnostic{
			{Severity: protocol.SeverityWarning, Message: "unused import"},
		},
	})
	require.NoError(t, err)
	lsp.HandleDiagnostics(client, warnParams)
	require.Empty(t, notifyAndCollectFastFileErrors(t.Context(), mgr, filePath))

	// 4. Ready client with SeverityError returns <file_diagnostics> within <=500ms,
	//    and NewWriteTool appends it to the tool response.
	errParams, err := json.Marshal(protocol.PublishDiagnosticsParams{
		URI: uri,
		Diagnostics: []protocol.Diagnostic{
			{
				Severity: protocol.SeverityError,
				Message:  "undefined: brokenSymbol",
				Range: protocol.Range{
					Start: protocol.Position{Line: 1, Character: 0},
				},
			},
		},
	})
	require.NoError(t, err)
	lsp.HandleDiagnostics(client, errParams)

	start = time.Now()
	diagOut := notifyAndCollectFastFileErrors(t.Context(), mgr, filePath)
	require.Less(t, time.Since(start), 500*time.Millisecond)
	require.Contains(t, diagOut, "<file_diagnostics>")
	require.Contains(t, diagOut, "Error:")
	require.Contains(t, diagOut, "undefined: brokenSymbol")

	writeTool := NewWriteTool(mgr, &mockPermissionService{}, &mockHistoryService{}, mockFileTrackerService{}, workingDir)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, "sess-fast-lsp")
	input, err := json.Marshal(WriteParams{
		FilePath: filePath,
		Content:  "package main\nfunc main() { brokenSymbol() }\n",
	})
	require.NoError(t, err)
	resp, err := writeTool.Run(ctx, fantasy.ToolCall{ID: "call-1", Name: WriteToolName, Input: string(input)})
	require.NoError(t, err)
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "<result>")
	require.Contains(t, resp.Content, "<file_diagnostics>")
	require.Contains(t, resp.Content, "undefined: brokenSymbol")
}
