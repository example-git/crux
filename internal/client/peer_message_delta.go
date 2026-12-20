package client

import (
	"fmt"
	"slices"
	"sync"

	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/pubsub"
)

const clientPeerMessageDeltaTrackLimit = 64

type clientTrackedMessage struct {
	msg      proto.Message
	revision uint64
	used     uint64
}

type peerMessageDeltaAssembler struct {
	mu       sync.Mutex
	messages map[string]*clientTrackedMessage
	clock    uint64
}

func newPeerMessageDeltaAssembler() *peerMessageDeltaAssembler {
	return &peerMessageDeltaAssembler{messages: make(map[string]*clientTrackedMessage)}
}

func (a *peerMessageDeltaAssembler) recordFull(workspaceID string, eventType pubsub.EventType, msg proto.Message) {
	if msg.ID == "" {
		return
	}
	key := workspaceID + "\x00" + msg.SessionID + "\x00" + msg.ID
	a.mu.Lock()
	defer a.mu.Unlock()
	if eventType == pubsub.DeletedEvent || clientHasProtoFinishPart(msg.Parts) {
		delete(a.messages, key)
		return
	}
	a.clock++
	if tracked, ok := a.messages[key]; ok {
		tracked.msg = cloneClientProtoMessage(msg)
		tracked.revision = 1
		tracked.used = a.clock
		return
	}
	if len(a.messages) >= clientPeerMessageDeltaTrackLimit {
		var oldestKey string
		var oldestUsed uint64
		for k, v := range a.messages {
			if oldestKey == "" || v.used < oldestUsed {
				oldestKey = k
				oldestUsed = v.used
			}
		}
		if oldestKey != "" {
			delete(a.messages, oldestKey)
		}
	}
	a.messages[key] = &clientTrackedMessage{
		msg:      cloneClientProtoMessage(msg),
		revision: 1,
		used:     a.clock,
	}
}

func (a *peerMessageDeltaAssembler) applyDelta(workspaceID string, eventType pubsub.EventType, delta proto.MessageDelta) (pubsub.Event[proto.Message], error) {
	key := workspaceID + "\x00" + delta.SessionID + "\x00" + delta.ID
	a.mu.Lock()
	defer a.mu.Unlock()
	tracked, ok := a.messages[key]
	if !ok {
		return pubsub.Event[proto.Message]{}, fmt.Errorf("peer message delta for unknown message %q", delta.ID)
	}
	if delta.Base != tracked.revision {
		return pubsub.Event[proto.Message]{}, fmt.Errorf("peer message delta revision mismatch for %q: base %d != %d", delta.ID, delta.Base, tracked.revision)
	}
	for _, part := range delta.Parts {
		if part.Index < 0 || part.Index >= len(tracked.msg.Parts) {
			return pubsub.Event[proto.Message]{}, fmt.Errorf("peer message delta index %d out of range", part.Index)
		}
		switch part.Field {
		case "text":
			textPart, ok := tracked.msg.Parts[part.Index].(proto.TextContent)
			if !ok {
				return pubsub.Event[proto.Message]{}, fmt.Errorf("peer message delta index %d is not text", part.Index)
			}
			textPart.Text += part.Append
			tracked.msg.Parts[part.Index] = textPart
		case "thinking":
			reasoningPart, ok := tracked.msg.Parts[part.Index].(proto.ReasoningContent)
			if !ok {
				return pubsub.Event[proto.Message]{}, fmt.Errorf("peer message delta index %d is not reasoning", part.Index)
			}
			reasoningPart.Thinking += part.Append
			tracked.msg.Parts[part.Index] = reasoningPart
		default:
			return pubsub.Event[proto.Message]{}, fmt.Errorf("unsupported peer message delta field %q", part.Field)
		}
	}
	tracked.msg.UpdatedAt = delta.UpdatedAt
	tracked.revision = delta.Revision
	a.clock++
	tracked.used = a.clock
	return pubsub.Event[proto.Message]{
		Type:    eventType,
		Payload: cloneClientProtoMessage(tracked.msg),
	}, nil
}

func cloneClientProtoMessage(msg proto.Message) proto.Message {
	cloned := msg
	cloned.Parts = slices.Clone(msg.Parts)
	return cloned
}

func clientHasProtoFinishPart(parts []proto.ContentPart) bool {
	for _, part := range parts {
		if _, ok := part.(proto.Finish); ok {
			return true
		}
	}
	return false
}
