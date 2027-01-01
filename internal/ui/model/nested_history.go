package model

import (
	"context"

	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/ui/chat"
	"github.com/example-git/crux/internal/ui/util"
	"github.com/example-git/crux/internal/workspace"
)

type nestedCard interface {
	chat.ToolMessageItem
	chat.NestedToolContainer
	chat.SearchExpandable
}

type nestedLoad struct {
	cancel  context.CancelFunc
	updates []message.Message
}

type nestedHistoryMsg struct {
	source      workspace.Workspace
	workspaceID string
	generation  uint64
	parent      nestedCard
	load        *nestedLoad
	calls       []nestedCall
	results     map[string]message.ToolResult
	err         error
}

type nestedCall struct {
	messageID string
	call      message.ToolCall
	canceled  bool
}

func (m *UI) cancelNestedLoads() {
	for _, load := range m.nestedLoads {
		load.cancel()
	}
	clear(m.nestedLoads)
}

func (m *UI) syncNestedHistory(item any) tuiloop.Cmd {
	parent, ok := item.(nestedCard)
	if !ok {
		return nil
	}
	pending := m.nestedLoads[parent]
	if !parent.IsExpanded() {
		if pending != nil {
			pending.cancel()
			delete(m.nestedLoads, parent)
		}
		for _, child := range parent.NestedTools() {
			if m.chat.MessageItem(child.ID()) == parent {
				delete(m.chat.idInxMap, child.ID())
				delete(m.chat.pausedAnimations, child.ID())
			}
		}
		parent.SetNestedTools(nil)
		return nil
	}
	if pending != nil || parent.NestedTools() != nil {
		return nil
	}
	ws := m.com.Workspace
	var id string
	if agent, ok := parent.(*chat.AgentToolMessageItem); ok {
		id = agent.ChildSessionID(ws.CreateAgentToolSessionID)
	} else {
		id = ws.CreateAgentToolSessionID(parent.MessageID(), parent.ID())
	}
	if id == "" {
		return nil
	}
	workspaceID := ws.AuthenticationWorkspaceID()
	ctx, cancel := context.WithCancel(workspace.ContextWithSessionWorkspace(context.Background(), workspaceID))
	load := &nestedLoad{cancel: cancel}
	if m.nestedLoads == nil {
		m.nestedLoads = make(map[nestedCard]*nestedLoad)
	}
	m.nestedLoads[parent] = load
	generation := m.sessionLoadGeneration
	return func() tuiloop.Msg {
		rows, err := ws.ListMessages(ctx, id)
		msg := nestedHistoryMsg{source: ws, workspaceID: workspaceID, generation: generation, parent: parent, load: load, err: err}
		if err != nil {
			return msg
		}
		msg.results = make(map[string]message.ToolResult)
		for _, row := range rows {
			if ctx.Err() != nil {
				return nil
			}
			switch row.Role {
			case message.Assistant:
				for _, call := range row.ToolCalls() {
					msg.calls = append(msg.calls, nestedCall{row.ID, call, row.FinishReason() == message.FinishReasonCanceled})
				}
			case message.Tool:
				for _, result := range row.ToolResults() {
					result.Data = ""
					msg.results[result.ToolCallID] = result
				}
			}
		}
		return msg
	}
}

func (m *UI) acceptNestedHistory(msg nestedHistoryMsg) tuiloop.Cmd {
	parent := msg.parent
	if m.nestedLoads[parent] != msg.load {
		return nil
	}
	delete(m.nestedLoads, parent)
	msg.load.cancel()
	if msg.source != m.com.Workspace || msg.workspaceID != msg.source.AuthenticationWorkspaceID() || msg.generation != m.sessionLoadGeneration || m.chat.MessageItem(parent.ID()) != parent || !parent.IsExpanded() {
		return nil
	}
	if msg.err != nil {
		return util.ReportError(msg.err)
	}
	items := make([]chat.ToolMessageItem, 0, len(msg.calls))
	for _, entry := range msg.calls {
		var result *message.ToolResult
		if r, ok := msg.results[entry.call.ID]; ok {
			result = &r
		}
		item := chat.NewToolMessageItem(m.com.Styles, entry.messageID, entry.call, result, entry.canceled, m.com.Workspace.WorkingDir())
		if compact, ok := item.(chat.Compactable); ok {
			compact.SetCompact(true)
		}
		items = append(items, item)
	}
	parent.SetNestedTools(items)
	m.chat.UpdateNestedToolIDs(parent.ID())
	// Replay events received after the read began so the snapshot cannot roll back live progress.
	var cmds []tuiloop.Cmd
	for _, update := range msg.load.updates {
		cmds = append(cmds, m.updateNestedTools(parent, update))
	}
	return tuiloop.Batch(cmds...)
}
