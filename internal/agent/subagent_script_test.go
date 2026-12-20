package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/subagentscript"
	managedtask "github.com/example-git/crux/internal/task"
	"github.com/stretchr/testify/require"
)

func TestSubagentScriptServiceEnforcesSessionOwnership(t *testing.T) {
	env := testEnv(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	other, err := env.sessions.Create(t.Context(), "other")
	require.NoError(t, err)
	child, err := env.sessions.CreateTaskSession(t.Context(), "child", parent.ID, "child")
	require.NoError(t, err)
	coord := &coordinator{sessions: env.sessions, backgroundAgents: &BackgroundAgentManager{
		tasks: map[string]*BackgroundAgentTask{
			"a12345678": {ID: "a12345678", Ownership: managedtask.Ownership{ParentSessionID: parent.ID}, childSessionID: child.ID, state: managedtask.State{Status: managedtask.StatusCompleted}},
			"a87654321": {ID: "a87654321", Ownership: managedtask.Ownership{ParentSessionID: other.ID}, childSessionID: "other-child", state: managedtask.State{Status: managedtask.StatusCompleted}},
			"a11111111": {ID: "a11111111", Ownership: managedtask.Ownership{ParentSessionID: parent.ID}, childSessionID: "sibling", state: managedtask.State{Status: managedtask.StatusCompleted}},
		},
	}}
	for _, sessionID := range []string{parent.ID, child.ID} {
		ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, sessionID)
		service, err := coord.scriptService(ctx)
		require.NoError(t, err)
		listed, err := service.Call(t.Context(), subagentscript.Request{Action: "list"})
		require.NoError(t, err)
		if sessionID == parent.ID {
			require.Len(t, listed, 2)
		} else {
			require.Len(t, listed, 1)
			_, err = service.Call(t.Context(), subagentscript.Request{Action: "start", Prompt: "nested"})
			require.Error(t, err)
			_, err = service.Call(t.Context(), subagentscript.Request{Action: "output", TaskID: "a11111111"})
			require.ErrorContains(t, err, "not owned")
		}
		for _, action := range []string{"output", "wait", "stop", "continue"} {
			request := subagentscript.Request{Action: action, TaskID: "a87654321"}
			if action == "continue" {
				request.Prompt = "continue"
			}
			_, err := service.Call(t.Context(), request)
			require.ErrorContains(t, err, "not owned")
		}
	}
}

func TestSubagentScriptToolIsAvailableOnlyToMainAgent(t *testing.T) {
	coord := newGateTestCoordinator(t, true)
	main, err := coord.buildTools(t.Context(), coord.cfg.Config().Agents["coder"], false)
	require.NoError(t, err)
	require.Contains(t, paletteToolNames(main, false), SubagentScriptToolName)
	require.NotContains(t, paletteToolNames(main, true), SubagentScriptToolName)
	child, err := coord.buildTools(t.Context(), coord.cfg.Config().Agents["task"], true)
	require.NoError(t, err)
	require.NotContains(t, paletteToolNames(child, false), SubagentScriptToolName)
}

func TestSubagentScriptWaitAnyReactsToCompletion(t *testing.T) {
	env := testEnv(t)
	parent, err := env.sessions.Create(t.Context(), "parent")
	require.NoError(t, err)
	other, err := env.sessions.Create(t.Context(), "other")
	require.NoError(t, err)
	child1, err := env.sessions.CreateTaskSession(t.Context(), "child-1", parent.ID, "child-1")
	require.NoError(t, err)
	child2, err := env.sessions.CreateTaskSession(t.Context(), "child-2", parent.ID, "child-2")
	require.NoError(t, err)

	task1 := &BackgroundAgentTask{
		ID:             "a11111111",
		Ownership:      managedtask.Ownership{ParentSessionID: parent.ID},
		childSessionID: child1.ID,
		state:          managedtask.State{Status: managedtask.StatusRunning},
		done:           make(chan struct{}),
	}
	task2 := &BackgroundAgentTask{
		ID:             "a22222222",
		Ownership:      managedtask.Ownership{ParentSessionID: parent.ID},
		childSessionID: child2.ID,
		state:          managedtask.State{Status: managedtask.StatusRunning},
		done:           make(chan struct{}),
	}
	otherTask := &BackgroundAgentTask{
		ID:             "a87654321",
		Ownership:      managedtask.Ownership{ParentSessionID: other.ID},
		childSessionID: "other-child",
		state:          managedtask.State{Status: managedtask.StatusRunning},
		done:           make(chan struct{}),
	}
	coord := &coordinator{
		sessions: env.sessions,
		messages: env.messages,
		backgroundAgents: &BackgroundAgentManager{
			tasks: map[string]*BackgroundAgentTask{
				task1.ID:     task1,
				task2.ID:     task2,
				otherTask.ID: otherTask,
			},
		},
	}

	ctx := context.WithValue(t.Context(), tools.SessionIDContextKey, parent.ID)
	service, err := coord.scriptService(ctx)
	require.NoError(t, err)

	// Reject unowned task IDs in wait_any.
	_, err = service.Call(t.Context(), subagentscript.Request{
		Action:  "wait_any",
		TaskIDs: []string{task1.ID, otherTask.ID},
	})
	require.ErrorContains(t, err, "not owned")

	go func() {
		time.Sleep(30 * time.Millisecond)
		task2.mu.Lock()
		task2.state.Status = managedtask.StatusCompleted
		task2.finalOutput = "done-2"
		task2.mu.Unlock()
		close(task2.done)
	}()

	start := time.Now()
	raw, err := service.Call(t.Context(), subagentscript.Request{
		Action:  "wait_any",
		TaskIDs: []string{task1.ID, task2.ID},
	})
	require.NoError(t, err)
	require.Less(t, time.Since(start), time.Second)

	res, ok := raw.(map[string]any)
	require.True(t, ok)
	completed, ok := res["completed"].([]managedtask.OutputResult)
	require.True(t, ok)
	pending, ok := res["pending"].([]managedtask.View)
	require.True(t, ok)
	require.Len(t, completed, 1)
	require.Equal(t, task2.ID, completed[0].Task.ID)
	require.Equal(t, "done-2", completed[0].Output)
	require.Len(t, pending, 1)
	require.Equal(t, task1.ID, pending[0].ID)
}

func TestSubagentWorktreeCreateFinalizeAndCleanup(t *testing.T) {
	ctx := t.Context()
	repoDir := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "data")

	_, err := runGitInDir(ctx, repoDir, "init")
	require.NoError(t, err)
	_, err = runGitInDir(ctx, repoDir, "config", "user.email", "test@example.com")
	require.NoError(t, err)
	_, err = runGitInDir(ctx, repoDir, "config", "user.name", "Test User")
	require.NoError(t, err)
	_, err = runGitInDir(ctx, repoDir, "config", "commit.gpgsign", "false")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644))
	_, err = runGitInDir(ctx, repoDir, "add", "README.md")
	require.NoError(t, err)
	_, err = runGitInDir(ctx, repoDir, "commit", "--no-gpg-sign", "-m", "initial")
	require.NoError(t, err)

	// Case A: empty no-op worktree auto-cleans on finalize.
	wtPathA, branchA, err := createSubagentWorktree(ctx, repoDir, dataDir, "aaaa1111")
	require.NoError(t, err)
	require.DirExists(t, wtPathA)
	require.Equal(t, "crux/subagent/aaaa1111", branchA)

	summaryA, cleanedA := finalizeSubagentWorktree(ctx, repoDir, wtPathA, branchA)
	require.True(t, cleanedA)
	require.Empty(t, summaryA)
	require.NoDirExists(t, wtPathA)
	_, branchErr := runGitInDir(ctx, repoDir, "rev-parse", "--verify", branchA)
	require.Error(t, branchErr)

	// Case B: modified worktree is preserved with diff summary until explicit cleanup.
	wtPathB, branchB, err := createSubagentWorktree(ctx, repoDir, dataDir, "bbbb2222")
	require.NoError(t, err)
	require.DirExists(t, wtPathB)
	require.NoError(t, os.WriteFile(filepath.Join(wtPathB, "README.md"), []byte("hello\nupdated\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wtPathB, "extra.txt"), []byte("new file\n"), 0o644))

	summaryB, cleanedB := finalizeSubagentWorktree(ctx, repoDir, wtPathB, branchB)
	require.False(t, cleanedB)
	require.NotEmpty(t, summaryB)
	require.Contains(t, summaryB, "untracked file")
	require.DirExists(t, wtPathB)

	require.NoError(t, removeSubagentWorktree(ctx, repoDir, wtPathB, branchB))
	require.NoDirExists(t, wtPathB)
	_, branchErr = runGitInDir(ctx, repoDir, "rev-parse", "--verify", branchB)
	require.Error(t, branchErr)
}
