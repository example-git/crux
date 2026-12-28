package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/example-git/crux/internal/agent/prompt"
	"github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/example-git/crux/internal/config"
	"github.com/stretchr/testify/require"
)

// TestBuildAgentReadinessSurvivesCallerCancellation is a regression test for
// the CRUX_CLIENT_SERVER=1 "new session hangs" bug.
//
// buildAgent starts readiness goroutines that build the system prompt and the
// initial tool list. Several server entry points build an agent from a
// short-lived HTTP request context — the InitAgent/UpdateAgent handlers, and
// the sub-agent build reached through UpdateModels -> buildTools -> agentTool.
// When that request context was canceled the moment the handler returned, the
// readyWg errgroup recorded context.Canceled and every later coordinator.run
// failed at readyWg.Wait() before emitting anything — the session hung with
// no visible LLM response. (This was made worse while the tool-list goroutine
// also blocked in mcp.WaitForInit, which kept it parked long enough to
// observe the cancellation; the readiness work no longer waits on MCP init —
// see coordinator.run — but the cancellation detachment still matters.)
//
// The fix detaches the readiness work from the caller context via
// context.WithoutCancel, so canceling the context that triggered the build no
// longer poisons readyWg. Here we build an agent with a cancelable context,
// cancel it, and require that readyWg still completes cleanly.
func TestBuildAgentReadinessSurvivesCallerCancellation(t *testing.T) {
	t.Setenv("CRUX_DISABLE_AUTO_MEMORY", "true")
	env := testEnv(t)

	// Minimal hermetic config: one OpenAI-compatible provider with selected large
	// and small models so buildAgentModels and the system-prompt build both
	// succeed. No MCP servers are configured, so initialization would complete
	// instantly if we let it — we arm the gate anyway to prove the readiness
	// goroutines no longer block on it.
	cruxJSON := `{
  "options": {"disable_default_providers": true},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai-compat",
    "base_url": "http://127.0.0.1:9/v1", "api_key": "test-key",
    "models": [{"id": "mock-model", "name": "Mock", "context_window": 8192, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "mock-model"},
             "small": {"provider": "mock", "model": "mock-model"}}
}`
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crux.json"), []byte(cruxJSON), 0o644))

	cfg := initTestConfig(t, env.workingDir)
	cfg.SetupAgents()

	coord := &coordinator{
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
		history:     env.history,
		filetracker: *env.filetracker,
	}

	// Arm the MCP init gate. We never complete init; the readiness goroutines
	// must not care, since they build the tool list from the registry as it
	// stands rather than waiting for initialization to finish.
	mcp.For(cfg).ArmInit()
	t.Cleanup(mcp.For(cfg).DisarmInit)
	t.Cleanup(coord.stopReadiness)

	p, err := coderPrompt(prompt.WithWorkingDir(env.workingDir))
	require.NoError(t, err)
	agentCfg := cfg.Config().Agents[config.AgentCoder]

	ctx, cancel := context.WithCancel(context.Background())
	_, err = coord.buildAgent(ctx, p, agentCfg, false)
	require.NoError(t, err)

	// The caller goes away, mirroring an HTTP handler returning and canceling
	// its request context.
	cancel()

	done := make(chan error, 1)
	go func() { done <- coord.readyWg.Wait() }()

	select {
	case err := <-done:
		// context.Canceled is the regression: the caller's cancellation
		// leaked into the readiness work and poisoned the errgroup.
		require.NotErrorIs(t, err, context.Canceled,
			"readyWg was poisoned by caller cancellation (client/server new-session hang regression)")
		require.NoError(t, err, "unexpected buildAgent readiness error")
	case <-time.After(2 * time.Second):
		t.Fatal("readyWg did not complete; the readiness goroutines must not block on MCP init")
	}
}

// The parent must not finish shutdown while an admitted constructor is still
// unwinding, and that constructor cannot admit a new asynchronous child.
func TestCoordinatorShutdownJoinsReadinessAndRejectsChildren(t *testing.T) {
	c := &coordinator{}
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	require.NoError(t, c.startReadiness(context.Background(), func(ctx context.Context) error {
		entered <- ctx
		<-release
		return nil
	}))
	buildCtx := <-entered
	done := make(chan struct{})
	go func() { c.stopReadiness(); close(done) }()
	select {
	case <-buildCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not cancel readiness")
	}
	require.ErrorIs(t, c.startReadiness(context.Background(), func(context.Context) error {
		t.Error("shutdown admitted new work")
		return nil
	}), context.Canceled)
	select {
	case <-done:
		t.Fatal("shutdown returned before the admitted task exited")
	default:
	}
	// Release without closing here so the deferred close also handles failures.
	release <- struct{}{}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not join completed readiness")
	}
	c.stopReadiness()
}

func TestCoordinatorShutdownJoinsSynchronousConstruction(t *testing.T) {
	c := &coordinator{}
	ctx, finish, err := c.beginReadiness(context.Background(), false)
	require.NoError(t, err)
	done := make(chan struct{})
	go func() { c.stopReadiness(); close(done) }()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not cancel constructor")
	}
	select {
	case <-done:
		t.Fatal("shutdown returned before constructor exited")
	default:
	}
	finish()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not join constructor")
	}
}

// TestBuildSubagentPopulatesToolsAndInstructionsSynchronously verifies that
// subagents built on demand (generic task continuations / subagent_script,
// custom subagents, and the embedded task agent inside buildRuntimeGeneration)
// have their tools and instructions populated before returning, without
// requiring callers to wait on coordinator.readyWg.
func TestBuildSubagentPopulatesToolsAndInstructionsSynchronously(t *testing.T) {
	t.Setenv("CRUX_DISABLE_AUTO_MEMORY", "true")
	env := testEnv(t)

	cruxJSON := `{
  "options": {"disable_default_providers": true},
  "providers": {"mock": {"id": "mock", "name": "Mock", "type": "openai-compat",
    "base_url": "http://127.0.0.1:9/v1", "api_key": "test-key",
    "models": [{"id": "mock-model", "name": "Mock", "context_window": 8192, "default_max_tokens": 128}]}},
  "models": {"large": {"provider": "mock", "model": "mock-model"},
             "small": {"provider": "mock", "model": "mock-model"}}
}`
	require.NoError(t, os.WriteFile(filepath.Join(env.workingDir, "crux.json"), []byte(cruxJSON), 0o644))

	cfg := initTestConfig(t, env.workingDir)
	cfg.SetupAgents()

	coord := &coordinator{
		cfg:         cfg,
		sessions:    env.sessions,
		messages:    env.messages,
		permissions: env.permissions,
		history:     env.history,
		filetracker: *env.filetracker,
	}
	t.Cleanup(coord.stopReadiness)

	// 1. Generic task subagent via buildContinuationAgentWithWorkingDir
	// (used by subagent_script and ContinueTask).
	generic, err := coord.buildContinuationAgentWithWorkingDir(t.Context(), config.AgentTask, "")
	require.NoError(t, err)
	genericRuntime := generic.agent.Runtime()
	require.False(t, genericRuntime.Instructions.Empty(), "generic subagent instructions must be populated synchronously")
	require.Contains(t, toolNames(genericRuntime.Tools), "view")
	require.Contains(t, toolNames(genericRuntime.Tools), "ls")
	require.Contains(t, toolNames(genericRuntime.Tools), "search")
	require.Contains(t, toolNames(genericRuntime.Tools), "fetch")

	// 2. Custom subagent via buildCustomAgentPresetWithWorkingDir.
	customDef := agentDefinition{
		Name:         "auditor",
		Description:  "Read-only auditor",
		Model:        config.SelectedModel{Provider: "mock", Model: "mock-model"},
		Tools:        []string{"view", "ls"},
		Instructions: "Audit files only.",
	}
	custom, err := coord.buildCustomAgentPresetWithWorkingDir(t.Context(), customDef, "")
	require.NoError(t, err)
	customRuntime := custom.agent.Runtime()
	require.False(t, customRuntime.Instructions.Empty(), "custom subagent instructions must be populated synchronously")
	require.ElementsMatch(t, []string{"view", "ls"}, toolNames(customRuntime.Tools))

	// 3. Generic task subagent built via agentToolWithSnapshot (used by UpdateModels).
	promptTemplate, err := coderPrompt(prompt.WithWorkingDir(env.workingDir))
	require.NoError(t, err)
	agentTool, err := coord.agentToolWithSnapshot(t.Context(), promptTemplate, cfg.RuntimeSnapshot())
	require.NoError(t, err)
	refreshing, ok := agentTool.(*refreshingAgentTool)
	require.True(t, ok)
	require.NotNil(t, refreshing)
	// Confirm UpdateModels' buildRuntimeGeneration also produces tools cleanly without pending readyWg work.
	gen, err := coord.buildRuntimeGeneration(t.Context(), cfg.RuntimeSnapshot())
	require.NoError(t, err)
	require.Contains(t, toolNames(gen.installed.Tools), AgentToolName)
}
