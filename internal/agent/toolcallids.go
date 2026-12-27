package agent

import (
	"fmt"
	"log/slog"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/message"
)

// toolCallIDs gives every repeated tool call ID a fresh one, along with the
// result that answers it. Providers require unique call IDs, and a repeated
// one would be answered twice in the history. Generated IDs only depend on
// the calls before them, so they stay stable as a transcript grows.
type toolCallIDs struct {
	seen       map[string]struct{}
	latest     map[string]string
	unanswered map[string][]string
}

func newToolCallIDs() *toolCallIDs {
	return &toolCallIDs{
		seen:       make(map[string]struct{}),
		latest:     make(map[string]string),
		unanswered: make(map[string][]string),
	}
}

func (t *toolCallIDs) startAssistant() {
	clear(t.unanswered)
}

func (t *toolCallIDs) call(id string) string {
	renamed := id
	if _, dup := t.seen[id]; dup {
		for n := 1; ; n++ {
			renamed = fmt.Sprintf("%s_%d", id, n)
			if _, taken := t.seen[renamed]; !taken {
				break
			}
		}
		slog.Warn("Renaming duplicate tool call ID", "tool_call_id", id, "new_tool_call_id", renamed)
	}
	t.seen[renamed] = struct{}{}
	t.latest[id] = renamed
	t.unanswered[id] = append(t.unanswered[id], renamed)
	return renamed
}

func (t *toolCallIDs) result(id string) string {
	if ids := t.unanswered[id]; len(ids) > 0 {
		t.unanswered[id] = ids[1:]
		return ids[0]
	}
	if renamed, ok := t.latest[id]; ok {
		return renamed
	}
	return id
}

// uniqueToolCallIDs renames repeated tool call IDs in a stored transcript.
// Messages are copied, not mutated.
func uniqueToolCallIDs(msgs []message.Message) []message.Message {
	ids := newToolCallIDs()
	out := make([]message.Message, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if m.Role == message.Assistant {
			ids.startAssistant()
		}
		parts := make([]message.ContentPart, len(m.Parts))
		for j, part := range m.Parts {
			switch p := part.(type) {
			case message.ToolCall:
				p.ID = ids.call(p.ID)
				part = p
			case message.ToolResult:
				p.ToolCallID = ids.result(p.ToolCallID)
				part = p
			}
			parts[j] = part
		}
		out[i].Parts = parts
	}
	return out
}

// uniqueMessageToolCallIDs renames repeated tool call IDs in a prompt,
// including repeats within one assistant message. Messages are copied, not
// mutated.
func uniqueMessageToolCallIDs(msgs []fantasy.Message) []fantasy.Message {
	ids := newToolCallIDs()
	out := make([]fantasy.Message, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if m.Role == fantasy.MessageRoleAssistant {
			ids.startAssistant()
		}
		content := make([]fantasy.MessagePart, len(m.Content))
		for j, part := range m.Content {
			if tc, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part); ok {
				tc.ToolCallID = ids.call(tc.ToolCallID)
				part = tc
			} else if tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
				tr.ToolCallID = ids.result(tr.ToolCallID)
				part = tr
			}
			content[j] = part
		}
		out[i].Content = content
	}
	return out
}
