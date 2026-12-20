package server

import (
	"reflect"
	"slices"
	"strings"

	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/redact"
)

const peerMessageDeltaTrackLimit = 64

type trackedPeerMessage struct {
	msg      proto.Message
	revision uint64
	used     uint64
}

type peerMessageDeltaEncoder struct {
	messages map[string]*trackedPeerMessage
	clock    uint64
}

func newPeerMessageDeltaEncoder() *peerMessageDeltaEncoder {
	return &peerMessageDeltaEncoder{messages: make(map[string]*trackedPeerMessage)}
}

func (e *peerMessageDeltaEncoder) encode(workspaceID string, event proto.PeerResourceEvent[proto.Message]) (proto.PeerMessageType, any) {
	redacted := redactProtoMessageCopy(event.Payload)
	event.Payload = redacted
	if redacted.ID == "" {
		return proto.PeerTypeEventMessage, event
	}
	key := workspaceID + "\x00" + redacted.SessionID + "\x00" + redacted.ID
	if event.Type == string(pubsub.DeletedEvent) {
		delete(e.messages, key)
		return proto.PeerTypeEventMessage, event
	}
	e.clock++
	prev := e.messages[key]
	if prev == nil ||
		event.Type != string(pubsub.UpdatedEvent) ||
		!peerMessageHeaderEqual(prev.msg, redacted) ||
		len(prev.msg.Parts) != len(redacted.Parts) ||
		hasProtoFinishPart(redacted.Parts) {
		e.storeFull(key, redacted)
		return proto.PeerTypeEventMessage, event
	}

	var changes []proto.MessageDeltaPart
	for i := range redacted.Parts {
		prevPart := prev.msg.Parts[i]
		currPart := redacted.Parts[i]
		switch curr := currPart.(type) {
		case proto.TextContent:
			old, ok := prevPart.(proto.TextContent)
			if !ok || !reflect.DeepEqual(old.Context, curr.Context) || !reflect.DeepEqual(old.TextElements, curr.TextElements) || !reflect.DeepEqual(old.ProviderMetadata, curr.ProviderMetadata) {
				e.storeFull(key, redacted)
				return proto.PeerTypeEventMessage, event
			}
			if curr.Text == old.Text {
				continue
			}
			if !strings.HasPrefix(curr.Text, old.Text) {
				e.storeFull(key, redacted)
				return proto.PeerTypeEventMessage, event
			}
			changes = append(changes, proto.MessageDeltaPart{
				Index:  i,
				Field:  "text",
				Append: curr.Text[len(old.Text):],
			})
		case proto.ReasoningContent:
			old, ok := prevPart.(proto.ReasoningContent)
			if !ok || old.StartedAt != curr.StartedAt || old.FinishedAt != curr.FinishedAt || !reflect.DeepEqual(old.ProviderMetadata, curr.ProviderMetadata) {
				e.storeFull(key, redacted)
				return proto.PeerTypeEventMessage, event
			}
			if curr.Thinking == old.Thinking {
				continue
			}
			if !strings.HasPrefix(curr.Thinking, old.Thinking) {
				e.storeFull(key, redacted)
				return proto.PeerTypeEventMessage, event
			}
			changes = append(changes, proto.MessageDeltaPart{
				Index:  i,
				Field:  "thinking",
				Append: curr.Thinking[len(old.Thinking):],
			})
		default:
			if !reflect.DeepEqual(prevPart, currPart) {
				e.storeFull(key, redacted)
				return proto.PeerTypeEventMessage, event
			}
		}
	}

	delta := proto.MessageDelta{
		ID:        redacted.ID,
		SessionID: redacted.SessionID,
		UpdatedAt: redacted.UpdatedAt,
		Base:      prev.revision,
		Revision:  prev.revision + 1,
		Parts:     changes,
	}
	prev.revision = delta.Revision
	prev.msg = redacted
	prev.used = e.clock
	return proto.PeerTypeEventMessageDelta, proto.PeerResourceEvent[proto.MessageDelta]{
		Type:    event.Type,
		Payload: delta,
	}
}

func (e *peerMessageDeltaEncoder) storeFull(key string, msg proto.Message) {
	if hasProtoFinishPart(msg.Parts) {
		delete(e.messages, key)
		return
	}
	if tracked, ok := e.messages[key]; ok {
		tracked.msg = msg
		tracked.revision = 1
		tracked.used = e.clock
		return
	}
	if len(e.messages) >= peerMessageDeltaTrackLimit {
		var oldestKey string
		var oldestUsed uint64
		for k, v := range e.messages {
			if oldestKey == "" || v.used < oldestUsed {
				oldestKey = k
				oldestUsed = v.used
			}
		}
		if oldestKey != "" {
			delete(e.messages, oldestKey)
		}
	}
	e.messages[key] = &trackedPeerMessage{
		msg:      msg,
		revision: 1,
		used:     e.clock,
	}
}

func redactProtoMessageCopy(msg proto.Message) proto.Message {
	if len(msg.Parts) == 0 {
		return msg
	}
	cloned := msg
	cloned.Parts = slices.Clone(msg.Parts)
	for i, part := range cloned.Parts {
		switch value := part.(type) {
		case proto.TextContent:
			value.Text = redact.String(value.Text)
			cloned.Parts[i] = value
		case proto.ReasoningContent:
			value.Thinking = redact.String(value.Thinking)
			cloned.Parts[i] = value
		}
	}
	return cloned
}

func peerMessageHeaderEqual(a, b proto.Message) bool {
	return a.ID == b.ID &&
		a.Role == b.Role &&
		a.SessionID == b.SessionID &&
		a.SubmissionID == b.SubmissionID &&
		a.RunID == b.RunID &&
		a.ItemID == b.ItemID &&
		a.Model == b.Model &&
		a.Provider == b.Provider &&
		a.CreatedAt == b.CreatedAt &&
		a.IsSummaryMessage == b.IsSummaryMessage
}

func hasProtoFinishPart(parts []proto.ContentPart) bool {
	for _, part := range parts {
		if _, ok := part.(proto.Finish); ok {
			return true
		}
	}
	return false
}
