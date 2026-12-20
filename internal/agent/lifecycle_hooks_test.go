package agent

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/hooks"
	"github.com/stretchr/testify/require"
)

func TestHookedToolForegroundSubagentEnforcesDenyAndPostToolUse(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	denyPre := hooks.NewRunner([]config.HookConfig{{Command: `echo "forbidden tool" >&2; exit 2`}}, dir, dir)
	inner := &fakeTool{name: "bash", resp: fantasy.NewTextResponse("should not run")}
	wrapped := wrapToolsWithLifecycleHooks([]fantasy.AgentTool{inner}, denyPre, nil, nil, true)[0]
	// Foreground subagent context (not detached) must still enforce PreToolUse deny.
	resp, err := wrapped.Run(t.Context(), fantasy.ToolCall{ID: "c1", Name: "bash", Input: `{}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "forbidden tool")
	require.False(t, inner.called)

	// PostToolUse injects linter/test feedback on exit code 2.
	postHook := hooks.NewRunner([]config.HookConfig{{Command: `echo "lint: unused var" >&2; exit 2`}}, dir, dir)
	okInner := &fakeTool{name: "edit", resp: fantasy.NewTextResponse("edited")}
	postWrapped := wrapToolsWithLifecycleHooks([]fantasy.AgentTool{okInner}, nil, postHook, nil, false)[0]
	resp, err = postWrapped.Run(t.Context(), fantasy.ToolCall{ID: "c2", Name: "edit", Input: `{}`})
	require.NoError(t, err)
	require.False(t, resp.IsError)
	require.Contains(t, resp.Content, "edited")
	require.Contains(t, resp.Content, "lint: unused var")

	// PostToolUseFailure fires when inner tool returns an error response.
	marker := filepath.Join(dir, "failure-fired")
	postFail := hooks.NewRunner([]config.HookConfig{{Command: `printf ok > ` + marker + `; printf '{"context":"check logs"}'`}}, dir, dir)
	failInner := &fakeTool{name: "bash", resp: fantasy.NewTextErrorResponse("command failed")}
	failWrapped := wrapToolsWithLifecycleHooks([]fantasy.AgentTool{failInner}, nil, nil, postFail, false)[0]
	resp, err = failWrapped.Run(t.Context(), fantasy.ToolCall{ID: "c3", Name: "bash", Input: `{}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "check logs")
	_, statErr := os.Stat(marker)
	require.NoError(t, statErr)
}

func TestLifecycleHooksUserPromptSubmitAndStopContinuation(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	dir := t.TempDir()

	// 1. UserPromptSubmit deny blocks turn before reaching model.
	denySession, err := env.sessions.Create(t.Context(), "deny-prompt")
	require.NoError(t, err)
	var modelCalled atomic.Int32
	captureModel := &capturePromptsModel{
		onStream: func(fantasy.Prompt) {
			modelCalled.Add(1)
		},
	}
	configured := Model{
		Model:        captureModel,
		CatalogModel: catalog.Model{ContextWindow: 200000, DefaultMaxTokens: 10000},
	}
	small := configured
	small.Model = &finishStreamModel{text: "title"}

	blockedAgent := NewSessionAgent(SessionAgentOptions{
		LargeModel: configured,
		SmallModel: small,
		Sessions:   env.sessions,
		Messages:   env.messages,
		LifecycleHooks: LifecycleHooks{
			UserPromptSubmit: hooks.NewRunner([]config.HookConfig{{Command: `echo "prompt policy denied" >&2; exit 2`}}, dir, dir),
		},
	})
	_, err = blockedAgent.Run(t.Context(), SessionAgentCall{SessionID: denySession.ID, Prompt: "do forbidden thing"})
	require.ErrorContains(t, err, "prompt policy denied")
	require.Zero(t, modelCalled.Load())

	// 2. Stop hook exit 2 forces continuation once, then allows completion.
	stopSession, err := env.sessions.Create(t.Context(), "stop-hook")
	require.NoError(t, err)
	flagFile := filepath.Join(dir, "stop-once")
	stopCmd := `if [ ! -f ` + flagFile + ` ]; then touch ` + flagFile + `; echo "run go test first" >&2; exit 2; fi; exit 0`
	var prompts []fantasy.Prompt
	stopModel := &capturePromptsModel{
		onStream: func(p fantasy.Prompt) {
			prompts = append(prompts, cloneFantasyMessages(p))
		},
	}
	stopConfigured := Model{
		Model:        stopModel,
		CatalogModel: catalog.Model{ContextWindow: 200000, DefaultMaxTokens: 10000},
	}
	stopAgent := NewSessionAgent(SessionAgentOptions{
		LargeModel: stopConfigured,
		SmallModel: small,
		Sessions:   env.sessions,
		Messages:   env.messages,
		LifecycleHooks: LifecycleHooks{
			Stop: hooks.NewRunner([]config.HookConfig{{Command: stopCmd}}, dir, dir),
		},
	})
	_, err = stopAgent.Run(t.Context(), SessionAgentCall{SessionID: stopSession.ID, Prompt: "finish task"})
	require.NoError(t, err)
	require.Len(t, prompts, 2, "Stop hook exit 2 must trigger one continuation step")
	require.Contains(t, promptRoleText(prompts[1], fantasy.MessageRoleUser), "run go test first")
}
