package agent

import (
	"context"
	"net/http"
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/message"
	"github.com/stretchr/testify/require"
)

type stubLanguageModel struct {
	streamFn   func(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error)
	generateFn func(ctx context.Context, call fantasy.Call) (*fantasy.Response, error)
}

func (s *stubLanguageModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	return s.generateFn(ctx, call)
}

func (s *stubLanguageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	return s.streamFn(ctx, call)
}

func (s *stubLanguageModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, nil
}

func (s *stubLanguageModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, nil
}

func (s *stubLanguageModel) Provider() string { return "stub" }
func (s *stubLanguageModel) Model() string    { return "stub-model" }

func TestUniqueToolCallIDsRenamesDuplicates(t *testing.T) {
	t.Parallel()
	msgs := []message.Message{
		{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: "call_1", Name: "bash"}}},
		{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{ToolCallID: "call_1", Content: "ok1"}}},
		{Role: message.Assistant, Parts: []message.ContentPart{message.ToolCall{ID: "call_1", Name: "bash"}}},
		{Role: message.Tool, Parts: []message.ContentPart{message.ToolResult{ToolCallID: "call_1", Content: "ok2"}}},
	}
	got := uniqueToolCallIDs(msgs)
	require.Equal(t, "call_1", got[0].Parts[0].(message.ToolCall).ID)
	require.Equal(t, "call_1", got[1].Parts[0].(message.ToolResult).ToolCallID)
	require.Equal(t, "call_1_1", got[2].Parts[0].(message.ToolCall).ID)
	require.Equal(t, "call_1_1", got[3].Parts[0].(message.ToolResult).ToolCallID)
}

func TestToolCallFinishModelNormalizesStopToToolCalls(t *testing.T) {
	t.Parallel()
	inner := &stubLanguageModel{
		streamFn: func(context.Context, fantasy.Call) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeToolCall, ID: "c1", ToolCallName: "view", ToolCallInput: `{"file_path":"a.go"}`})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}
	m := newToolCallFinishModel(inner)
	stream, err := m.Stream(context.Background(), fantasy.Call{})
	require.NoError(t, err)

	var finish fantasy.FinishReason
	for part := range stream {
		if part.Type == fantasy.StreamPartTypeFinish {
			finish = part.FinishReason
		}
	}
	require.Equal(t, fantasy.FinishReasonToolCalls, finish)
}

func TestDropEmptyToolMediaReplacesEmptyData(t *testing.T) {
	t.Parallel()
	msgs := []fantasy.Message{
		{
			Role: fantasy.MessageRoleTool,
			Content: []fantasy.MessagePart{
				fantasy.ToolResultPart{
					ToolCallID: "c1",
					Output:     fantasy.ToolResultOutputContentMedia{Text: "caption", Data: "", MediaType: "image/png"},
				},
			},
		},
	}
	got := dropEmptyToolMedia(msgs)
	tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](got[0].Content[0])
	require.True(t, ok)
	txt, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](tr.Output)
	require.True(t, ok)
	require.Contains(t, txt.Text, "caption")
	require.Contains(t, txt.Text, emptyMediaNote)
}

func TestThinkingReplayModelRetriesWithoutPriorReasoning(t *testing.T) {
	t.Parallel()
	calls := 0
	inner := &stubLanguageModel{
		generateFn: func(_ context.Context, call fantasy.Call) (*fantasy.Response, error) {
			calls++
			if calls == 1 {
				return nil, &fantasy.ProviderError{
					StatusCode: http.StatusBadRequest,
					Message:    "thinking block signature is invalid and cannot be modified",
				}
			}
			// Second call must have prior reasoning stripped.
			for _, part := range call.Prompt[1].Content {
				require.NotEqual(t, fantasy.ContentTypeReasoning, part.GetType())
			}
			return &fantasy.Response{FinishReason: fantasy.FinishReasonStop}, nil
		},
	}
	m := newThinkingReplayModel(inner)
	ctx := context.WithValue(context.Background(), tools.SessionIDContextKey, "sess-thinking-replay-test")
	resp, err := m.Generate(ctx, fantasy.Call{
		Prompt: fantasy.Prompt{
			fantasy.NewUserMessage("turn 1"),
			{
				Role: fantasy.MessageRoleAssistant,
				Content: []fantasy.MessagePart{
					fantasy.ReasoningPart{Text: "old thought"},
					fantasy.TextPart{Text: "answer 1"},
				},
			},
			fantasy.NewUserMessage("turn 2"),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, 2, calls)
}
