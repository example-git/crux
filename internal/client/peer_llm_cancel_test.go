package client

import (
	"context"
	"testing"
	"time"

	"github.com/example-git/crux/internal/proto"
	"github.com/stretchr/testify/require"
)

func TestPeerLLMHandleCancelBeforeStartDropsCall(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)

	peer := &peerChannel{
		ctx:       ctx,
		cancel:    cancel,
		llm:       make(chan peerChannelWrite, 8),
		critical:  make(chan peerChannelWrite, 8),
		state:     make(chan peerChannelWrite, 8),
		workspace: make(chan peerChannelWrite, 8),
		telemetry: make(chan peerChannelWrite, 8),
	}

	const reqID = "cancel-before-start-1"
	peer.handleLLMCallCancel(proto.PeerLLMCallCancel{RequestID: reqID, Reason: "user canceled"})
	peer.handleLLMCallStart("ws-1", proto.PeerLLMCallStart{
		RequestID: reqID,
		Operation: proto.PeerLLMOpGenerate,
	})

	select {
	case msg := <-peer.llm:
		require.Equal(t, proto.PeerTypeLLMCallError, msg.messageType)
		payload, ok := msg.payload.(proto.PeerLLMCallError)
		require.True(t, ok)
		require.Equal(t, reqID, payload.RequestID)
		require.True(t, payload.Error.Canceled)
	case <-time.After(time.Second):
		t.Fatal("expected pre-canceled call to emit PeerTypeLLMCallError immediately")
	}

	peer.llmMu.Lock()
	_, active := peer.activeLLMCalls[reqID]
	_, tombstoned := peer.canceledLLMCalls[reqID]
	peer.llmMu.Unlock()
	require.False(t, active)
	require.False(t, tombstoned, "tombstone must be consumed when start is dropped")
}
