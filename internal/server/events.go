package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/example-git/crux/internal/agent/notify"
	"github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/example-git/crux/internal/app"
	"github.com/example-git/crux/internal/backend"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/history"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/question"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/skills"
	managedtask "github.com/example-git/crux/internal/task"
)

// wrapPeerEvent converts a raw tea.Msg directly into its peer-channel message
// type and typed proto.PeerResourceEvent[T] without an intermediate JSON
// marshal/unmarshal round-trip.
func wrapPeerEvent(ev any) (proto.PeerMessageType, any, error) {
	switch e := ev.(type) {
	case pubsub.Event[app.LSPEvent]:
		return proto.PeerTypeEventLSP, proto.PeerResourceEvent[proto.LSPEvent]{
			Type: string(e.Type),
			Payload: proto.LSPEvent{
				Type:            proto.LSPEventType(e.Payload.Type),
				Name:            e.Payload.Name,
				State:           e.Payload.State,
				Error:           e.Payload.Error,
				DiagnosticCount: e.Payload.DiagnosticCount,
			},
		}, nil
	case pubsub.Event[mcp.Event]:
		pt := mcpEventTypeToProto(e.Payload.Type)
		if pt == "" {
			slog.Debug("Dropping unsupported MCP event type for workspace channel", "type", e.Payload.Type)
			return "", nil, errors.New("workspace event has no registered peer message type")
		}
		return proto.PeerTypeEventMCP, proto.PeerResourceEvent[proto.MCPEvent]{
			Type: string(e.Type),
			Payload: proto.MCPEvent{
				Type:      pt,
				Name:      e.Payload.Name,
				State:     proto.MCPState(e.Payload.State),
				Error:     e.Payload.Error,
				ToolCount: e.Payload.Counts.Tools,
			},
		}, nil
	case pubsub.Event[permission.PermissionRequest]:
		return proto.PeerTypeEventPermissionRequest, proto.PeerResourceEvent[proto.PermissionRequest]{
			Type: string(e.Type),
			Payload: proto.PermissionRequest{
				ID:          e.Payload.ID,
				SessionID:   e.Payload.SessionID,
				ToolCallID:  e.Payload.ToolCallID,
				ToolName:    e.Payload.ToolName,
				Description: e.Payload.Description,
				Action:      e.Payload.Action,
				Path:        e.Payload.Path,
				Params:      e.Payload.Params,
			},
		}, nil
	case pubsub.Event[permission.PermissionNotification]:
		return proto.PeerTypeEventPermissionResult, proto.PeerResourceEvent[proto.PermissionNotification]{
			Type: string(e.Type),
			Payload: proto.PermissionNotification{
				ToolCallID: e.Payload.ToolCallID,
				Granted:    e.Payload.Granted,
				Denied:     e.Payload.Denied,
			},
		}, nil
	case pubsub.Event[question.Request]:
		slog.Info("Wrapping question batch event for workspace channel", "id", e.Payload.ID, "questions", len(e.Payload.Questions))
		return proto.PeerTypeEventQuestionRequest, proto.PeerResourceEvent[proto.QuestionRequest]{
			Type: string(e.Type),
			Payload: proto.QuestionRequest{
				ID:                 e.Payload.ID,
				SessionID:          e.Payload.SessionID,
				ToolCallID:         e.Payload.ToolCallID,
				Questions:          questionsToProto(e.Payload.Questions),
				ConfirmTitle:       e.Payload.ConfirmTitle,
				ConfirmDescription: e.Payload.ConfirmDescription,
			},
		}, nil
	case pubsub.Event[question.Notification]:
		return proto.PeerTypeEventQuestionResult, proto.PeerResourceEvent[proto.QuestionNotification]{
			Type: string(e.Type),
			Payload: proto.QuestionNotification{
				BatchID: e.Payload.BatchID,
			},
		}, nil
	case pubsub.Event[message.Message]:
		return proto.PeerTypeEventMessage, proto.PeerResourceEvent[proto.Message]{
			Type:    string(e.Type),
			Payload: messageToProto(e.Payload),
		}, nil
	case pubsub.Event[session.Session]:
		return proto.PeerTypeEventSession, proto.PeerResourceEvent[proto.Session]{
			Type:    string(e.Type),
			Payload: sessionToProto(e.Payload),
		}, nil
	case pubsub.Event[history.File]:
		return proto.PeerTypeEventFile, proto.PeerResourceEvent[proto.File]{
			Type:    string(e.Type),
			Payload: fileToProto(e.Payload),
		}, nil
	case pubsub.Event[proto.AgentEvent]:
		return proto.PeerTypeEventAgent, proto.PeerResourceEvent[proto.AgentEvent]{
			Type:    string(e.Type),
			Payload: e.Payload,
		}, nil
	case pubsub.Event[notify.Notification]:
		payload := proto.AgentEvent{
			SessionID:    e.Payload.SessionID,
			SessionTitle: e.Payload.SessionTitle,
			RunID:        e.Payload.RunID,
			Type:         proto.AgentEventType(e.Payload.Type),
			ProviderID:   e.Payload.ProviderID,
		}
		if e.Payload.Owner.ProviderID != "" {
			owner := e.Payload.Owner
			payload.Owner = &owner
		}
		if e.Payload.Type == notify.TypeQueuePaused || e.Payload.Type == notify.TypeContextBlocked || e.Payload.Type == notify.TypeContextReady {
			payload.Progress = e.Payload.Message
		} else if e.Payload.Message != "" {
			payload.Error = errors.New(e.Payload.Message)
		}
		if e.Payload.Type == notify.TypeAgentError {
			payload.Type = proto.AgentEventTypeError
		}
		return proto.PeerTypeEventAgent, proto.PeerResourceEvent[proto.AgentEvent]{
			Type:    string(e.Type),
			Payload: payload,
		}, nil
	case pubsub.Event[managedtask.Notification]:
		return proto.PeerTypeEventTask, proto.PeerResourceEvent[proto.TaskNotification]{
			Type:    string(e.Type),
			Payload: proto.TaskNotification(e.Payload),
		}, nil
	case pubsub.Event[notify.RunComplete]:
		rc := proto.RunComplete{
			SessionID: e.Payload.SessionID,
			RunID:     e.Payload.RunID,
			MessageID: e.Payload.MessageID,
			Text:      e.Payload.Text,
			Error:     e.Payload.Error,
			Cancelled: e.Payload.Cancelled,
		}
		messageType := proto.PeerTypeRunCompleted
		if rc.Cancelled {
			messageType = proto.PeerTypeRunCancelled
		} else if rc.Error != "" {
			messageType = proto.PeerTypeRunFailed
		}
		return messageType, proto.PeerResourceEvent[proto.RunComplete]{
			Type:    string(e.Type),
			Payload: rc,
		}, nil
	case pubsub.Event[proto.ConfigChanged]:
		return proto.PeerTypeEventConfigChanged, proto.PeerResourceEvent[proto.ConfigChanged]{
			Type:    string(e.Type),
			Payload: e.Payload,
		}, nil
	case pubsub.Event[skills.Event]:
		return proto.PeerTypeEventSkills, proto.PeerResourceEvent[proto.SkillsEvent]{
			Type:    string(e.Type),
			Payload: skillsEventToProto(e.Payload),
		}, nil
	default:
		slog.Warn("Unrecognized event type for workspace channel wrapping", "type", fmt.Sprintf("%T", ev))
		return "", nil, errors.New("workspace event has no registered peer message type")
	}
}

// wrapEvent converts a raw tea.Msg (a pubsub.Event[T] from the app
// event fan-in) into a workspace-channel payload with the correct
// PayloadType discriminator and a proto-typed inner payload that has
// proper JSON tags. Returns nil if the event type is unrecognized.
func wrapEvent(ev any) *pubsub.Payload {
	switch e := ev.(type) {
	case pubsub.Event[config.ClientRefreshRequest]:
		return envelope(pubsub.PayloadTypeClientRefresh, e)
	case pubsub.Event[app.LSPEvent]:
		return envelope(pubsub.PayloadTypeLSPEvent, pubsub.Event[proto.LSPEvent]{
			Type: e.Type,
			Payload: proto.LSPEvent{
				Type:            proto.LSPEventType(e.Payload.Type),
				Name:            e.Payload.Name,
				State:           e.Payload.State,
				Error:           e.Payload.Error,
				DiagnosticCount: e.Payload.DiagnosticCount,
			},
		})
	case pubsub.Event[mcp.Event]:
		pt := mcpEventTypeToProto(e.Payload.Type)
		if pt == "" {
			// Unsupported MCP event type (e.g. EventChannelMessage, which
			// has no proto representation until session delivery is wired
			// up). Drop it instead of fabricating a state_changed event.
			slog.Debug("Dropping unsupported MCP event type for workspace channel", "type", e.Payload.Type)
			return nil
		}
		return envelope(pubsub.PayloadTypeMCPEvent, pubsub.Event[proto.MCPEvent]{
			Type: e.Type,
			Payload: proto.MCPEvent{
				Type:      pt,
				Name:      e.Payload.Name,
				State:     proto.MCPState(e.Payload.State),
				Error:     e.Payload.Error,
				ToolCount: e.Payload.Counts.Tools,
			},
		})
	case pubsub.Event[permission.PermissionRequest]:
		return envelope(pubsub.PayloadTypePermissionRequest, pubsub.Event[proto.PermissionRequest]{
			Type: e.Type,
			Payload: proto.PermissionRequest{
				ID:          e.Payload.ID,
				SessionID:   e.Payload.SessionID,
				ToolCallID:  e.Payload.ToolCallID,
				ToolName:    e.Payload.ToolName,
				Description: e.Payload.Description,
				Action:      e.Payload.Action,
				Path:        e.Payload.Path,
				Params:      e.Payload.Params,
			},
		})
	case pubsub.Event[permission.PermissionNotification]:
		return envelope(pubsub.PayloadTypePermissionNotification, pubsub.Event[proto.PermissionNotification]{
			Type: e.Type,
			Payload: proto.PermissionNotification{
				ToolCallID: e.Payload.ToolCallID,
				Granted:    e.Payload.Granted,
				Denied:     e.Payload.Denied,
			},
		})
	case pubsub.Event[question.Request]:
		slog.Info("Wrapping question batch event for workspace channel", "id", e.Payload.ID, "questions", len(e.Payload.Questions))
		return envelope(pubsub.PayloadTypeQuestionRequest, pubsub.Event[proto.QuestionRequest]{
			Type: e.Type,
			Payload: proto.QuestionRequest{
				ID:                 e.Payload.ID,
				SessionID:          e.Payload.SessionID,
				ToolCallID:         e.Payload.ToolCallID,
				Questions:          questionsToProto(e.Payload.Questions),
				ConfirmTitle:       e.Payload.ConfirmTitle,
				ConfirmDescription: e.Payload.ConfirmDescription,
			},
		})
	case pubsub.Event[question.Notification]:
		return envelope(pubsub.PayloadTypeQuestionNotification, pubsub.Event[proto.QuestionNotification]{
			Type: e.Type,
			Payload: proto.QuestionNotification{
				BatchID: e.Payload.BatchID,
			},
		})
	case pubsub.Event[message.Message]:
		return envelope(pubsub.PayloadTypeMessage, pubsub.Event[proto.Message]{
			Type:    e.Type,
			Payload: messageToProto(e.Payload),
		})
	case pubsub.Event[session.Session]:
		return envelope(pubsub.PayloadTypeSession, pubsub.Event[proto.Session]{
			Type:    e.Type,
			Payload: sessionToProto(e.Payload),
		})
	case pubsub.Event[history.File]:
		return envelope(pubsub.PayloadTypeFile, pubsub.Event[proto.File]{
			Type:    e.Type,
			Payload: fileToProto(e.Payload),
		})
	case pubsub.Event[proto.AgentEvent]:
		return envelope(pubsub.PayloadTypeAgentEvent, e)
	case pubsub.Event[notify.Notification]:
		payload := proto.AgentEvent{
			SessionID:    e.Payload.SessionID,
			SessionTitle: e.Payload.SessionTitle,
			RunID:        e.Payload.RunID,
			Type:         proto.AgentEventType(e.Payload.Type),
			ProviderID:   e.Payload.ProviderID,
		}
		if e.Payload.Owner.ProviderID != "" {
			owner := e.Payload.Owner
			payload.Owner = &owner
		}
		// Carry any human-readable message across the wire; the client
		// maps Error back into Notification.Message.
		if e.Payload.Type == notify.TypeQueuePaused || e.Payload.Type == notify.TypeContextBlocked || e.Payload.Type == notify.TypeContextReady {
			payload.Progress = e.Payload.Message
		} else if e.Payload.Message != "" {
			payload.Error = errors.New(e.Payload.Message)
		}
		if e.Payload.Type == notify.TypeAgentError {
			payload.Type = proto.AgentEventTypeError
		}
		return envelope(pubsub.PayloadTypeAgentEvent, pubsub.Event[proto.AgentEvent]{
			Type:    e.Type,
			Payload: payload,
		})
	case pubsub.Event[managedtask.Notification]:
		return envelope(pubsub.PayloadTypeTaskNotification, pubsub.Event[proto.TaskNotification](e))
	case pubsub.Event[notify.RunComplete]:
		return envelope(pubsub.PayloadTypeRunComplete, pubsub.Event[proto.RunComplete]{
			Type: e.Type,
			Payload: proto.RunComplete{
				SessionID: e.Payload.SessionID,
				RunID:     e.Payload.RunID,
				MessageID: e.Payload.MessageID,
				Text:      e.Payload.Text,
				Error:     e.Payload.Error,
				Cancelled: e.Payload.Cancelled,
			},
		})
	case pubsub.Event[proto.ConfigChanged]:
		return envelope(pubsub.PayloadTypeConfigChanged, e)
	case pubsub.Event[skills.Event]:
		return envelope(pubsub.PayloadTypeSkillsEvent, pubsub.Event[proto.SkillsEvent]{
			Type:    e.Type,
			Payload: skillsEventToProto(e.Payload),
		})
	default:
		slog.Warn("Unrecognized event type for workspace channel wrapping", "type", fmt.Sprintf("%T", ev))
		return nil
	}
}

// envelope marshals the inner event and wraps it in a pubsub.Payload.
func envelope(payloadType pubsub.PayloadType, inner any) *pubsub.Payload {
	raw, err := json.Marshal(inner)
	if err != nil {
		slog.Error("Failed to marshal event payload", "error", err)
		return nil
	}
	return &pubsub.Payload{
		Type:    payloadType,
		Payload: raw,
	}
}

func mcpEventTypeToProto(t mcp.EventType) proto.MCPEventType {
	switch t {
	case mcp.EventStateChanged:
		return proto.MCPEventStateChanged
	case mcp.EventToolsListChanged:
		return proto.MCPEventToolsListChanged
	case mcp.EventPromptsListChanged:
		return proto.MCPEventPromptsListChanged
	case mcp.EventResourcesListChanged:
		return proto.MCPEventResourcesListChanged
	default:
		// Unsupported type (e.g. EventChannelMessage). Return empty so
		// callers can drop it rather than coercing to state_changed.
		return ""
	}
}

func sessionToProto(s session.Session) proto.Session {
	return proto.Session{
		ID:                  s.ID,
		ParentSessionID:     s.ParentSessionID,
		ForkedFromSessionID: s.ForkedFromSessionID,
		Archived:            s.Archived,
		Title:               s.Title,
		SummaryMessageID:    s.SummaryMessageID,
		MessageCount:        s.MessageCount,
		PromptTokens:        s.PromptTokens,
		CompletionTokens:    s.CompletionTokens,
		EstimatedUsage:      s.EstimatedUsage,
		UnseenLocalTokens:   s.UnseenLocalTokens,
		Cost:                s.Cost,
		Todos:               todosToProto(s.Todos),
		Mode:                string(s.Mode),
		Plan:                s.Plan,
		Goal: proto.Goal{
			Objective:  s.Goal.Objective,
			Status:     string(s.Goal.Status),
			Generation: s.Goal.Generation,
			Error:      s.Goal.Error,
			UpdatedAt:  s.Goal.UpdatedAt,
		},
		AnalysisEffort: s.AnalysisEffort,
		Model:          s.Model,
		Models:         s.Models,
		ModelRevision:  s.ModelRevision,
		Instructions:   s.Instructions,
		Provider:       s.Provider,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      s.UpdatedAt,
	}
}

// isSessionBusy reports whether the given workspace has an in-flight
// agent run for sessionID. It tolerates a nil workspace (treating it as
// "not busy") so REST handlers can pass GetWorkspace's result through
// unconditionally — the workspace lookup error is already surfaced by
// the prior ListSessions/GetSession call when relevant.
func isSessionBusy(ws *backend.Workspace, sessionID string) bool {
	if ws == nil || ws.App == nil {
		return false
	}
	coordinator := ws.CurrentAgentCoordinator()
	return coordinator != nil && coordinator.IsSessionBusy(sessionID)
}

// attachedClients returns the number of clients currently viewing
// sessionID in ws. Hold-only clients (streams == 0) do not contribute.
// A nil workspace is treated as zero so handlers can pass GetWorkspace's
// result through without an extra guard.
func attachedClients(ws *backend.Workspace, sessionID string) int {
	if ws == nil {
		return 0
	}
	return ws.AttachedClientsForSession(sessionID)
}

func todosToProto(todos []session.Todo) []proto.Todo {
	if len(todos) == 0 {
		return nil
	}
	out := make([]proto.Todo, len(todos))
	for i, t := range todos {
		out[i] = proto.Todo{
			Content:    t.Content,
			Status:     string(t.Status),
			ActiveForm: t.ActiveForm,
		}
	}
	return out
}

func fileToProto(f history.File) proto.File {
	return proto.File{
		ID:        f.ID,
		SessionID: f.SessionID,
		Path:      f.Path,
		Content:   f.Content,
		Exists:    f.Exists,
		Version:   f.Version,
		CreatedAt: f.CreatedAt,
		UpdatedAt: f.UpdatedAt,
	}
}

func messageToProto(m message.Message) proto.Message {
	msg := proto.Message{
		ID:               m.ID,
		SessionID:        m.SessionID,
		SubmissionID:     m.SubmissionID,
		RunID:            m.RunID,
		ItemID:           m.ItemID,
		Role:             proto.MessageRole(m.Role),
		Model:            m.Model,
		Provider:         m.Provider,
		CreatedAt:        m.CreatedAt,
		UpdatedAt:        m.UpdatedAt,
		IsSummaryMessage: m.IsSummaryMessage,
	}

	for _, p := range m.Parts {
		switch v := p.(type) {
		case message.TextContent:
			msg.Parts = append(msg.Parts, proto.TextContent{
				Context:          v.Context,
				Text:             v.Text,
				TextElements:     v.TextElements,
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case message.SkillContent:
			msg.Parts = append(msg.Parts, proto.SkillContent{Name: v.Name, Path: v.Path, Content: v.Content})
		case message.ReasoningContent:
			msg.Parts = append(msg.Parts, proto.ReasoningContent{
				Thinking:         v.Thinking,
				ProviderMetadata: v.ProviderMetadata.Clone(),
				StartedAt:        v.StartedAt,
				FinishedAt:       v.FinishedAt,
			})
		case message.ToolCall:
			msg.Parts = append(msg.Parts, proto.ToolCall{
				ID:               v.ID,
				Name:             v.Name,
				Input:            v.Input,
				ProviderExecuted: v.ProviderExecuted,
				Finished:         v.Finished,
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case message.ToolResult:
			msg.Parts = append(msg.Parts, proto.ToolResult{
				ToolCallID:       v.ToolCallID,
				Name:             v.Name,
				Content:          v.Content,
				Data:             v.Data,
				MIMEType:         v.MIMEType,
				Metadata:         v.Metadata,
				IsError:          v.IsError,
				ProviderExecuted: v.ProviderExecuted,
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case message.Finish:
			msg.Parts = append(msg.Parts, proto.Finish{
				Reason:  proto.FinishReason(v.Reason),
				Time:    v.Time,
				Message: v.Message,
				Details: v.Details,
			})
		case message.ImageURLContent:
			msg.Parts = append(msg.Parts, proto.ImageURLContent{URL: v.URL, Detail: v.Detail})
		case message.BinaryContent:
			msg.Parts = append(msg.Parts, proto.BinaryContent{Path: v.Path, SourcePaths: v.SourcePaths, MIMEType: v.MIMEType, Data: v.Data})
		case message.ShellCommand:
			msg.Parts = append(msg.Parts, proto.ShellCommand{
				Command:  v.Command,
				Output:   v.Output,
				ExitCode: v.ExitCode,
			})
		case message.ProviderMetadataContent:
			msg.Parts = append(msg.Parts, proto.ProviderMetadataContent{
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case message.RetryingContent:
			msg.Parts = append(msg.Parts, proto.RetryingContent{})
		}
	}

	return msg
}

// skillsEventToProto converts a skills.Event into its wire form. Errors
// are flattened to strings because error does not round-trip over JSON.
func skillsEventToProto(e skills.Event) proto.SkillsEvent {
	if len(e.States) == 0 {
		return proto.SkillsEvent{}
	}
	out := proto.SkillsEvent{States: make([]proto.SkillState, len(e.States))}
	for i, s := range e.States {
		entry := proto.SkillState{
			Name:  s.Name,
			Path:  s.Path,
			State: proto.SkillDiscoveryState(s.State),
		}
		if s.Err != nil {
			entry.Error = s.Err.Error()
		}
		out.States[i] = entry
	}
	return out
}

func messagesToProto(msgs []message.Message) []proto.Message {
	out := make([]proto.Message, len(msgs))
	for i, m := range msgs {
		out[i] = messageToProto(m)
	}
	return out
}

func questionsToProto(qs []question.Question) []proto.QuestionItem {
	if len(qs) == 0 {
		return nil
	}
	out := make([]proto.QuestionItem, len(qs))
	for i, q := range qs {
		choices := make([]proto.QuestionChoice, len(q.Choices))
		for j, c := range q.Choices {
			choices[j] = proto.QuestionChoice{
				ID:          c.ID,
				Label:       c.Label,
				Description: c.Description,
			}
		}
		out[i] = proto.QuestionItem{
			ID:          q.ID,
			Type:        string(q.Type),
			Label:       q.Label,
			Question:    q.Text,
			Description: q.Description,
			Choices:     choices,
		}
	}
	return out
}
