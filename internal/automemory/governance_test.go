package automemory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func governanceService(t *testing.T) (*Service, string) {
	t.Helper()
	t.Setenv("CRUX_DISABLE_AUTO_MEMORY", "")
	t.Setenv("CRUX_AUTO_MEMORY_DIR", "")
	t.Setenv("CRUX_GLOBAL_DATA", t.TempDir())
	workspace := t.TempDir()
	return NewService(workspace), workspace
}

func TestUpsertRecordsProvenanceAndPreservesControlFields(t *testing.T) {
	service, _ := governanceService(t)
	ctx := t.Context()
	entry, err := service.Upsert(ctx, ScopeUser, Entry{File: "style", Name: "Style", Description: "Terse replies", Type: "feedback", Content: "Be terse.", Source: SourceUser, Session: "s1", AppliesTo: []string{"~/work/**"}})
	require.NoError(t, err)
	require.Equal(t, SourceUser, entry.Source)
	require.Equal(t, "s1", entry.Session)
	require.False(t, entry.Created.IsZero())
	require.Equal(t, []string{"~/work/**"}, entry.AppliesTo)

	pinned, err := service.SetPinned(ctx, ScopeUser, "style", true)
	require.NoError(t, err)
	require.True(t, pinned.Pinned)
	require.Equal(t, SourceUser, pinned.Source, "pinning must not change authorship")

	updated, err := service.Upsert(ctx, ScopeUser, Entry{File: "style", Name: "Style", Description: "Terse replies", Type: "feedback", Content: "Be very terse."})
	require.NoError(t, err)
	require.True(t, updated.Pinned, "upsert preserves pin state")
	require.Equal(t, []string{"~/work/**"}, updated.AppliesTo, "nil applies_to preserves the current value")
	require.Equal(t, SourceAgent, updated.Source)
	require.Equal(t, entry.Created.Unix(), updated.Created.Unix())

	cleared, err := service.SetAppliesTo(ctx, ScopeUser, "style", nil)
	require.NoError(t, err)
	require.Empty(t, cleared.AppliesTo)
	_, err = service.SetAppliesTo(ctx, ScopeProject, "style", []string{"/x"})
	require.Error(t, err)
}

func TestBackgroundMutationsOnProtectedTopicsBecomeConflicts(t *testing.T) {
	service, _ := governanceService(t)
	ctx := t.Context()
	_, err := service.Upsert(ctx, ScopeProject, Entry{File: "decision", Name: "Decision", Description: "User decision", Type: "project", Content: "Keep it.", Source: SourceUser})
	require.NoError(t, err)
	_, err = service.Upsert(ctx, ScopeProject, Entry{File: "agent-note", Name: "Agent note", Description: "Agent fact", Type: "project", Content: "Old."})
	require.NoError(t, err)
	memory, err := service.resolve(ctx, ScopeProject, true)
	require.NoError(t, err)

	result, err := applyMemoryMutationsWithOptions(memory, []memoryMutation{
		{File: "decision.md", Action: "delete"},
		{File: "agent-note.md", Action: "upsert", Name: "Agent note", Description: "Agent fact", Type: "project", Content: "New."},
	}, applyOptions{source: SourceDream, background: true})
	require.NoError(t, err)
	require.Len(t, result.conflicts, 1)

	kept, err := service.Get(ctx, ScopeProject, "decision")
	require.NoError(t, err, "user-authored memory must survive background deletion")
	require.Equal(t, "Keep it.", kept.Content)
	note, err := service.Get(ctx, ScopeProject, "agent-note")
	require.NoError(t, err)
	require.Equal(t, "New.", note.Content)
	require.Equal(t, SourceDream, note.Source)

	conflicts, err := service.Conflicts(ctx, ScopeProject)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	require.Equal(t, []string{"decision.md"}, conflicts[0].Files)

	// Duplicate proposals do not pile up.
	_, err = applyMemoryMutationsWithOptions(memory, []memoryMutation{{File: "decision.md", Action: "delete"}}, applyOptions{source: SourceDream, background: true})
	require.NoError(t, err)
	conflicts, err = service.Conflicts(ctx, ScopeProject)
	require.NoError(t, err)
	require.Len(t, conflicts, 1)

	require.NoError(t, service.ResolveConflict(ctx, ScopeProject, conflicts[0].ID, ""))
	conflicts, err = service.Conflicts(ctx, ScopeProject)
	require.NoError(t, err)
	require.Empty(t, conflicts)
}

func TestResolveConflictKeepDeletesOtherReferencesAcrossScopes(t *testing.T) {
	service, _ := governanceService(t)
	ctx := t.Context()
	_, err := service.Upsert(ctx, ScopeProject, Entry{File: "search-ok", Name: "Search ok", Description: "Search allowed here", Type: "feedback", Content: "Search freely."})
	require.NoError(t, err)
	_, err = service.Upsert(ctx, ScopeUser, Entry{File: "no-search", Name: "No search", Description: "Never search", Type: "feedback", Content: "Never search."})
	require.NoError(t, err)
	memory, err := service.resolve(ctx, ScopeProject, true)
	require.NoError(t, err)
	_, err = applyMemoryMutationsWithOptions(memory, dreamMutations([]memoryMutation{
		{Action: "conflict", Files: []string{"search-ok.md", "user:no-search.md"}, Summary: "Search policy contradicts", Suggestion: "keep_a"},
		{File: "user:no-search.md", Action: "delete"},
	}), applyOptions{source: SourceDream, background: true})
	require.NoError(t, err)
	_, err = service.Get(ctx, ScopeUser, "no-search")
	require.NoError(t, err, "dream must never delete user-scope memory")

	conflicts, err := service.Conflicts(ctx, ScopeProject)
	require.NoError(t, err)
	require.Len(t, conflicts, 2)
	var pair Conflict
	for _, conflict := range conflicts {
		if len(conflict.Files) == 2 {
			pair = conflict
		}
	}
	require.Equal(t, []string{"search-ok.md", "user:no-search.md"}, pair.Files)
	require.NoError(t, service.ResolveConflict(ctx, ScopeProject, pair.ID, "search-ok.md"))
	_, err = service.Get(ctx, ScopeUser, "no-search")
	require.ErrorContains(t, err, "does not exist")
	_, err = service.Get(ctx, ScopeProject, "search-ok")
	require.NoError(t, err)
}

func TestAppliesToFiltersUserIndexAndRelevantMemories(t *testing.T) {
	service, workspace := governanceService(t)
	ctx := t.Context()
	other := t.TempDir()
	_, err := service.Upsert(ctx, ScopeUser, Entry{File: "media-rule", Name: "Media rule", Description: "Avoid recursive scans of media", Type: "feedback", Content: "No find.", AppliesTo: []string{filepath.Join(other, "**")}})
	require.NoError(t, err)
	_, err = service.Upsert(ctx, ScopeUser, Entry{File: "global-rule", Name: "Global rule", Description: "Prefer concise media summaries", Type: "feedback", Content: "Be concise."})
	require.NoError(t, err)

	memory, err := Load(ctx, workspace)
	require.NoError(t, err)
	require.NotContains(t, memory.UserContent, "media-rule.md")
	require.Contains(t, memory.UserContent, "global-rule.md")
	relevant, err := Relevant(ctx, workspace, "media scans", time.Now())
	require.NoError(t, err)
	require.NotContains(t, relevant, "No find.")

	inside := filepath.Join(other, "photos")
	require.NoError(t, os.MkdirAll(inside, 0o700))
	memory, err = Load(ctx, inside)
	require.NoError(t, err)
	require.Contains(t, memory.UserContent, "media-rule.md")

	entries, err := service.List(ctx, ScopeUser)
	require.NoError(t, err)
	for _, entry := range entries {
		require.Equal(t, entry.File == "media-rule.md", entry.Excluded, entry.File)
	}
}

func TestJournalHistoryAndRevert(t *testing.T) {
	service, _ := governanceService(t)
	ctx := t.Context()
	_, err := service.Upsert(ctx, ScopeProject, Entry{File: "topic", Name: "Topic", Description: "Original", Type: "project", Content: "v1"})
	require.NoError(t, err)
	_, err = service.Upsert(ctx, ScopeProject, Entry{File: "topic", Name: "Topic", Description: "Changed", Type: "project", Content: "v2"})
	require.NoError(t, err)
	history, err := service.History(ctx, ScopeProject, 10)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Contains(t, history[0].Changes[0].After, "v2")
	require.NoError(t, service.Revert(ctx, ScopeProject, history[0].ID, "topic.md"))
	restored, err := service.Get(ctx, ScopeProject, "topic")
	require.NoError(t, err)
	require.Equal(t, "v1", restored.Content)

	history, err = service.History(ctx, ScopeProject, 10)
	require.NoError(t, err)
	require.Len(t, history, 3)
	require.NotEmpty(t, history[0].RevertOf)
	// Reverting the creation removes the topic.
	require.NoError(t, service.Revert(ctx, ScopeProject, history[2].ID, "topic.md"))
	_, err = service.Get(ctx, ScopeProject, "topic")
	require.ErrorContains(t, err, "does not exist")
}

func TestMoveBetweenScopes(t *testing.T) {
	service, _ := governanceService(t)
	ctx := t.Context()
	_, err := service.Upsert(ctx, ScopeUser, Entry{File: "repo-rule", Name: "Repo rule", Description: "Only for one repo", Type: "feedback", Content: "Rule."})
	require.NoError(t, err)
	_, err = service.SetPinned(ctx, ScopeUser, "repo-rule", true)
	require.NoError(t, err)
	moved, err := service.Move(ctx, ScopeUser, "repo-rule", ScopeProject)
	require.NoError(t, err)
	require.True(t, moved.Pinned)
	require.Equal(t, SourceUser, moved.Source)
	_, err = service.Get(ctx, ScopeUser, "repo-rule")
	require.ErrorContains(t, err, "does not exist")
}

func TestExtractionUserScopeRequiresCrossProjectReason(t *testing.T) {
	service, workspace := governanceService(t)
	ctx := t.Context()
	memory, err := Load(ctx, workspace)
	require.NoError(t, err)
	worker := &Worker{memory: memory, now: time.Now}
	require.NoError(t, worker.applyExtraction([]memoryMutation{
		{File: "no-reason.md", Action: "upsert", Name: "No reason", Description: "Missing justification", Type: "feedback", Content: "x", Scope: "user"},
		{File: "with-reason.md", Action: "upsert", Name: "With reason", Description: "Justified", Type: "user", Content: "y", Scope: "user", CrossProjectReason: "User stated it for all work"},
	}, "s2"))
	_, err = service.Get(ctx, ScopeUser, "no-reason")
	require.Error(t, err)
	projectEntry, err := service.Get(ctx, ScopeProject, "no-reason")
	require.NoError(t, err)
	require.Equal(t, SourceExtraction, projectEntry.Source)
	userEntry, err := service.Get(ctx, ScopeUser, "with-reason")
	require.NoError(t, err)
	require.True(t, strings.Contains(userEntry.Content, crossProjectReasonLabel+" User stated it for all work"))
	require.Equal(t, "s2", userEntry.Session)
}

func TestPromptStatesPrecedence(t *testing.T) {
	prompt := Prompt(Memory{Directory: "/p", UserDirectory: "/u"})
	require.Contains(t, prompt, "Precedence and conflicts")
	require.Contains(t, prompt, "current conversation always win over any memory")
}
