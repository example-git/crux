package workspace_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/automemory"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/server"
	"github.com/example-git/crux/internal/workspace"
	"github.com/stretchr/testify/require"
)

func TestClientWorkspaceMemoryRoundTrip(t *testing.T) {
	xdgIsolate(t)
	t.Setenv("CRUX_DISABLE_AUTO_MEMORY", "")
	t.Setenv("CRUX_AUTO_MEMORY_DIR", "")
	t.Setenv("AI_CLI_DIR", t.TempDir())

	s := server.NewServer(nil, "tcp", "127.0.0.1:0")
	t.Cleanup(func() { _ = s.Close() })
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)

	c, err := client.NewClient(t.TempDir(), "tcp", strings.TrimPrefix(hs.URL, "http://"))
	require.NoError(t, err)
	ctx := t.Context()

	created, err := c.CreateWorkspace(ctx, proto.Workspace{Path: t.TempDir(), AuthorityMode: "server"})
	require.NoError(t, err)
	w := workspace.NewClientWorkspace(c, *created)
	t.Cleanup(w.Shutdown)

	saved, err := w.MemoryOperation(ctx, automemory.Operation{
		Action: automemory.OperationSave,
		Scope:  automemory.ScopeUser,
		Entry: &automemory.Entry{
			File:        "media-guard",
			Name:        "Media guard",
			Description: "Avoid recursive walks in media dirs",
			Type:        "feedback",
			Content:     "Do not run recursive find inside Downloads.",
			AppliesTo:   []string{"~/Downloads/**"},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, saved)
	require.Equal(t, "media-guard.md", saved.File)
	require.Equal(t, automemory.SourceUser, saved.Source)
	require.Equal(t, []string{"~/Downloads/**"}, saved.AppliesTo)

	pinned, err := w.MemoryOperation(ctx, automemory.Operation{
		Action: automemory.OperationPin,
		Scope:  automemory.ScopeUser,
		File:   "media-guard.md",
		Pinned: true,
	})
	require.NoError(t, err)
	require.True(t, pinned.Pinned)

	overview, err := w.MemoryOverview(ctx, automemory.ScopeUser)
	require.NoError(t, err)
	require.Len(t, overview.Entries, 1)
	require.True(t, overview.Entries[0].Pinned)
	require.NotEmpty(t, overview.History)

	topic, err := w.MemoryTopic(ctx, automemory.ScopeUser, "media-guard.md")
	require.NoError(t, err)
	require.Contains(t, topic.Content, "Downloads")

	moved, err := w.MemoryOperation(ctx, automemory.Operation{
		Action:  automemory.OperationMove,
		Scope:   automemory.ScopeUser,
		File:    "media-guard.md",
		ToScope: automemory.ScopeProject,
	})
	require.NoError(t, err)
	require.NotNil(t, moved)
	require.True(t, moved.Pinned)

	userOverview, err := w.MemoryOverview(ctx, automemory.ScopeUser)
	require.NoError(t, err)
	require.Empty(t, userOverview.Entries)

	projOverview, err := w.MemoryOverview(ctx, automemory.ScopeProject)
	require.NoError(t, err)
	require.Len(t, projOverview.Entries, 1)

	_, err = w.MemoryOperation(ctx, automemory.Operation{
		Action: automemory.OperationRemove,
		Scope:  automemory.ScopeProject,
		File:   "media-guard.md",
	})
	require.NoError(t, err)

	afterRemove, err := w.MemoryOverview(ctx, automemory.ScopeProject)
	require.NoError(t, err)
	require.Empty(t, afterRemove.Entries)
	require.NotEmpty(t, afterRemove.History)

	restored, err := w.MemoryOperation(ctx, automemory.Operation{
		Action:    automemory.OperationRevert,
		Scope:     automemory.ScopeProject,
		JournalID: afterRemove.History[0].ID,
		File:      "media-guard.md",
	})
	require.NoError(t, err)
	require.NotNil(t, restored)
	require.Equal(t, "media-guard.md", restored.File)
}
