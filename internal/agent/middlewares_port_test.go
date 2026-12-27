package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/stretchr/testify/require"
)

type stubStreamModel struct {
	fantasy.LanguageModel
	streamFn func(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error)
}

func (s stubStreamModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	return s.streamFn(ctx, call)
}

func TestRequestGuardIdleTimeout(t *testing.T) {
	t.Parallel()

	inner := stubStreamModel{
		streamFn: func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"}) {
					return
				}
				<-ctx.Done()
			}, nil
		},
	}

	m := newRequestGuardModel(inner, 40*time.Millisecond)
	stream, err := m.Stream(t.Context(), fantasy.Call{})
	require.NoError(t, err)

	var gotErr error
	stream(func(part fantasy.StreamPart) bool {
		if part.Type == fantasy.StreamPartTypeError {
			gotErr = part.Error
		}
		return true
	})
	var timeoutErr *requestTimeoutError
	require.True(t, errors.As(gotErr, &timeoutErr))
	require.True(t, timeoutErr.IsRetryable())
	require.Equal(t, timeoutIdle, timeoutErr.kind)
}

func TestRefusalRetryModelBudget(t *testing.T) {
	t.Parallel()

	inner := stubStreamModel{
		streamFn: func(_ context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonContentFilter})
			}, nil
		},
	}

	m := newRefusalRetryModel(inner)
	ctx := withRefusalRetries(t.Context(), 1)

	runOnce := func() *fantasy.ProviderError {
		stream, err := m.Stream(ctx, fantasy.Call{})
		require.NoError(t, err)
		var out *fantasy.ProviderError
		stream(func(part fantasy.StreamPart) bool {
			if part.Type == fantasy.StreamPartTypeError {
				errors.As(part.Error, &out)
			}
			return true
		})
		return out
	}

	first := runOnce()
	require.NotNil(t, first)
	require.True(t, first.TransientError)

	second := runOnce()
	require.NotNil(t, second)
	require.False(t, second.TransientError)
}

func TestToolRepairAliasesAndJSON(t *testing.T) {
	t.Parallel()

	available := []fantasy.AgentTool{dummyTool("view"), dummyTool("search"), dummyTool("tool_palette")}
	repaired, err := repairToolCall(t.Context(), fantasy.ToolCallRepairOptions{
		AvailableTools:   available,
		OriginalToolCall: fantasy.ToolCallContent{ToolCallID: "1", ToolName: "grep<|channel|>call", Input: `{pattern: "foo"}`},
	})
	require.NoError(t, err)
	require.Equal(t, "search", repaired.ToolName)
	require.Contains(t, repaired.Input, `"pattern"`)

	repaired, err = repairToolCall(t.Context(), fantasy.ToolCallRepairOptions{
		AvailableTools:   available,
		OriginalToolCall: fantasy.ToolCallContent{ToolCallID: "2", ToolName: "manage_tools", Input: `{"action":"list"}`},
	})
	require.NoError(t, err)
	require.Equal(t, "tool_palette", repaired.ToolName)
}

func TestTextToolCallDetection(t *testing.T) {
	t.Parallel()

	names := []string{"view", "search"}
	require.True(t, textToolCall(`view /tmp/foo.go`, names))
	require.True(t, textToolCall(`search {"mode":"files","pattern":"*.go"}`, names))
	require.False(t, textToolCall(`Here is a normal explanation about how to view files in the repo.`, names))
}

func TestCappedToolSpillsOversizedOutput(t *testing.T) {
	t.Parallel()

	spillDir := t.TempDir()
	big := strings.Repeat("a", 5000)
	got := capToolResult(big, spillDir, 1000)
	require.Contains(t, got, "bytes cut from the middle")
	require.Contains(t, got, "Full output:")
	require.Less(t, len(got), len(big))
}

func TestCompactOmittedToolsForModel(t *testing.T) {
	t.Parallel()

	require.NotEmpty(t, compactOmittedToolsForModel(Model{CatalogModel: catalog.Model{ContextWindow: 32000}}))
	require.Empty(t, compactOmittedToolsForModel(Model{CatalogModel: catalog.Model{ContextWindow: 200000}}))
}

func TestIsContextOverflowPhrases(t *testing.T) {
	t.Parallel()

	require.True(t, isContextOverflow(&fantasy.ProviderError{Message: "context window exceeds limit"}))
	require.True(t, isContextOverflow(&fantasy.ProviderError{ContextTooLargeErr: true}))
	require.True(t, isContextOverflow(errors.New("This model's maximum context length is 128000 tokens")))
	require.False(t, isContextOverflow(errors.New("connection refused")))
}
