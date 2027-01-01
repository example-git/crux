package agent

import (
	"context"
	"testing"

	"github.com/example-git/crux/internal/message"
	"github.com/stretchr/testify/require"
)

type noTranscriptMessages struct {
	message.Service
	t *testing.T
}

func (s noTranscriptMessages) List(context.Context, string) ([]message.Message, error) {
	s.t.Fatal("unexpected full child transcript read")
	return nil, nil
}

func TestBackgroundAgentUsageWithoutTranscript(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()
	child, err := env.sessions.Create(ctx, "child")
	require.NoError(t, err)
	other, err := env.sessions.Create(ctx, "other")
	require.NoError(t, err)
	for _, id := range []string{child.ID, other.ID} {
		_, err := env.messages.Create(ctx, id, message.CreateMessageParams{
			Role: message.Assistant,
			Parts: []message.ContentPart{
				message.TextContent{Text: `{"type":"tool_call"}`},
				message.ToolCall{ID: "one", Name: "view", Input: "{}", Finished: true},
				message.ToolCall{ID: "two", Name: "view", Input: "{}", Finished: true},
			},
		})
		require.NoError(t, err)
	}
	_, err = env.messages.Create(ctx, child.ID, message.CreateMessageParams{
		Role:  message.Tool,
		Parts: []message.ContentPart{message.ToolResult{ToolCallID: "one", Content: "done"}},
	})
	require.NoError(t, err)
	c := &coordinator{sessions: env.sessions, messages: noTranscriptMessages{env.messages, t}}
	require.Equal(t, 2, c.backgroundAgentUsage(child.ID).ToolUseCount)
}

func TestCompactedChildContinuationReadsOnlySummaryAndTail(t *testing.T) {
	env := testEnv(t)
	ctx := t.Context()
	child, err := env.sessions.Create(ctx, "child")
	require.NoError(t, err)
	add := func(text string, summary bool) string {
		t.Helper()
		msg, err := env.messages.Create(ctx, child.ID, message.CreateMessageParams{
			Role: message.User, IsSummaryMessage: summary,
			Parts: []message.ContentPart{message.TextContent{Text: text}},
		})
		require.NoError(t, err)
		return msg.ID
	}
	add("old", false)
	child.SummaryCutMessageID = add("retained", false)
	child.SummaryMessageID = add("summary", true)
	prompt := add("continue", false)
	a := &sessionAgent{messages: noTranscriptMessages{env.messages, t}}
	rows, err := a.getSessionMessages(ctx, child)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Equal(t, child.SummaryMessageID, rows[0].ID)
	require.Equal(t, child.SummaryCutMessageID, rows[1].ID)
	require.Equal(t, prompt, rows[2].ID)
}
