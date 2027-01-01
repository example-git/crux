package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/session"
	"github.com/stretchr/testify/require"
)

func TestConversationHistory(t *testing.T) {
	conn, err := db.Connect(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.ReleaseConnection(conn) })
	q := db.New(conn)
	sessions := session.NewService(q, conn)
	messages := message.NewService(q, message.WithCompactionStore(conn, sessions))
	current, err := sessions.Create(t.Context(), "first")
	require.NoError(t, err)
	other, err := sessions.Create(t.Context(), "second")
	require.NoError(t, err)
	ctx := context.WithValue(t.Context(), SessionIDContextKey, current.ID)
	tool := NewConversationHistoryTool(messages, sessions)
	read := func(params ConversationHistoryParams) historyPage {
		t.Helper()
		response := runTaskTool(t, tool, ctx, ConversationHistoryToolName, params)
		require.False(t, response.IsError, response.Content)
		require.NotContains(t, response.Content, "hidden")
		var page historyPage
		require.NoError(t, json.Unmarshal([]byte(response.Content), &page))
		return page
	}
	add := func(id string, role message.MessageRole, parts ...message.ContentPart) message.Message {
		t.Helper()
		m, err := messages.Create(ctx, id, message.CreateMessageParams{
			Role: role, Parts: parts, Model: "hidden-model", Provider: "hidden-provider",
		})
		require.NoError(t, err)
		return m
	}
	first := add(current.ID, message.User, message.TextContent{Text: "Keep", Context: message.UserTurnContext{RelevantMemories: "hidden memory", CodebaseContext: "hidden code"}})
	add(current.ID, message.Assistant, message.ReasoningContent{Thinking: "hidden reasoning"}, message.TextContent{Text: "Visible refusal"})
	cut := add(current.ID, message.User, message.TextContent{Text: "Discard this exchange"})
	add(current.ID, message.Assistant, message.ToolCall{Name: "view", Input: "tool-only"})
	add(current.ID, message.Tool, message.ToolResult{Name: "view", Content: "result-only", Metadata: "hidden metadata"})
	add(current.ID, message.Tool, message.ToolResult{Name: ConversationHistoryToolName, Content: "hidden previous search"})
	add(current.ID, message.User, message.TextContent{Text: "<task-notification>hidden</task-notification>"})
	last := add(current.ID, message.Assistant, message.TextContent{Text: strings.Repeat("界", 6001) + " Discard"})
	_, err = messages.Create(ctx, current.ID, message.CreateMessageParams{
		Role: message.Assistant, IsSummaryMessage: true,
		Parts: []message.ContentPart{message.TextContent{Text: "Summary-only"}},
	})
	require.NoError(t, err)
	require.Empty(t, read(ConversationHistoryParams{Action: "search", Query: "summary-only"}).Entries)
	summaries := read(ConversationHistoryParams{Action: "search", Query: "summary-only", IncludeSummaries: true})
	require.Len(t, summaries.Entries, 1)
	require.True(t, summaries.Entries[0].Summary)
	foreign := add(other.ID, message.User, message.TextContent{Text: "Other conversation"})
	require.Len(t, read(ConversationHistoryParams{Action: "list"}).Entries, 2)
	require.Empty(t, read(ConversationHistoryParams{Action: "search", Query: "hidden"}).Entries)
	require.Empty(t, read(ConversationHistoryParams{Action: "search", Query: "other"}).Entries)
	workspace := read(ConversationHistoryParams{Action: "search", Scope: "workspace", Query: "CONVERSATION other"})
	require.Len(t, workspace.Entries, 1)
	require.Equal(t, other.ID, workspace.Entries[0].SessionID)
	request := ConversationHistoryParams{Action: "read", MessageID: foreign.ID}
	require.True(t, runTaskTool(t, tool, ctx, ConversationHistoryToolName, request).IsError)
	request.SessionID = other.ID
	require.Equal(t, "Other conversation", read(request).Entries[0].Text)
	around := read(ConversationHistoryParams{Action: "around", MessageID: cut.ID})
	require.Len(t, around.Entries, 4)
	require.Equal(t, first.ID, around.Entries[0].MessageID)
	require.Equal(t, "Visible refusal", around.Entries[1].Text)
	require.Equal(t, last.ID, around.Entries[3].MessageID)
	require.Len(t, read(ConversationHistoryParams{Action: "recent", IncludeTools: true}).Entries, 6)
	require.Equal(t, 6000, read(ConversationHistoryParams{Action: "read", MessageID: last.ID}).Next)
	require.Equal(t, "界 Discard", read(ConversationHistoryParams{Action: "read", MessageID: last.ID, Offset: 6000}).Entries[0].Text)
	search := ConversationHistoryParams{Action: "search", Query: "discard", Limit: 1}
	page := read(search)
	require.Equal(t, 1, page.Next)
	require.Contains(t, page.Entries[0].Text, "Discard")
	search.Offset = page.Next
	require.Equal(t, cut.ID, read(search).Entries[0].MessageID)
	_, err = messages.Rollback(ctx, current.ID, cut.ID)
	require.NoError(t, err)
	search.Offset = 0
	search.Scope = "workspace"
	require.Empty(t, read(search).Entries)
	require.True(t, runTaskTool(t, tool, ctx, ConversationHistoryToolName, ConversationHistoryParams{Action: "around", MessageID: cut.ID}).IsError)
	require.Len(t, read(ConversationHistoryParams{Action: "recent", IncludeTools: true}).Entries, 2)

	t.Run("subagent actions", func(t *testing.T) {
		child, err := sessions.CreateTaskSession(ctx, sessions.CreateAgentToolSessionID(first.ID, "worker"), current.ID, "Worker")
		require.NoError(t, err)
		otherChild, err := sessions.CreateTaskSession(ctx, sessions.CreateAgentToolSessionID(foreign.ID, "worker"), other.ID, "hidden worker")
		require.NoError(t, err)
		title, err := sessions.CreateTitleSession(ctx, current.ID)
		require.NoError(t, err)
		for _, id := range []string{otherChild.ID, title.ID} {
			add(id, message.Assistant, message.TextContent{Text: "hidden failure"})
		}
		call := add(child.ID, message.Assistant, message.ReasoningContent{Thinking: "hidden"}, message.ToolCall{ID: "cmd", Name: "bash", Input: `{"command":"pwd"}`})
		result := add(child.ID, message.Tool, message.ToolResult{ToolCallID: "cmd", Name: "bash", IsError: true, Content: strings.Repeat("界", 6100) + "failure", Metadata: "hidden"})
		listed := read(ConversationHistoryParams{Action: "list", Scope: "subagents"})
		require.Len(t, listed.Entries, 1)
		require.Equal(t, child.ID, listed.Entries[0].SessionID)
		p := ConversationHistoryParams{Action: "search", Scope: "subagents", Query: "failure"}
		hits := read(p)
		require.Len(t, hits.Entries, 1)
		require.Equal(t, result.ID, hits.Entries[0].MessageID)
		require.Contains(t, hits.Entries[0].Text, "failure")
		p.Scope, p.IncludeTools = "workspace", true
		require.Empty(t, read(p).Entries)
		p = ConversationHistoryParams{Action: "around", Scope: "subagents", SessionID: child.ID, MessageID: result.ID}
		contextPage := read(p)
		require.Len(t, contextPage.Entries, 2)
		require.Equal(t, call.ID, contextPage.Entries[0].MessageID)
		require.Contains(t, contextPage.Entries[0].Text, `bash call cmd: {"command":"pwd"}`)
		require.Contains(t, contextPage.Entries[1].Text, "bash result cmd (error)")
		p.Action = "read"
		p.Offset = read(p).Next
		require.Equal(t, 6000, p.Offset)
		require.Contains(t, read(p).Entries[0].Text, "failure")
		p = ConversationHistoryParams{Action: "recent", Scope: "subagents", SessionID: otherChild.ID}
		require.Empty(t, read(p).Entries)
		p.SessionID = child.ID
		p.Limit = 1
		require.Equal(t, 1, read(p).Next)
		_, err = messages.Rollback(ctx, child.ID, result.ID)
		require.NoError(t, err)
		require.Equal(t, call.ID, read(p).Entries[0].MessageID)
	})
}
