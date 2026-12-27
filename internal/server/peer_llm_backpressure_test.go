package server

import (
	"testing"
	"time"

	"github.com/example-git/crux/internal/proto"
)

func TestPeerLLMHubUntrackUnblocksFullPartsBuffer(t *testing.T) {
	hub := newPeerLLMHub()
	peer := &serverPeerChannel{}
	flight := newServerInFlightLLMCall(peer)
	const reqID = "full-buffer-1"
	hub.track(reqID, flight)

	for i := range cap(flight.parts) {
		flight.parts <- proto.PeerLLMCallPart{RequestID: reqID, Sequence: uint64(i)}
	}

	done := make(chan struct{})
	go func() {
		hub.handlePart(peer, proto.PeerLLMCallPart{RequestID: reqID, Sequence: 9999})
		close(done)
	}()

	time.Sleep(20 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("handlePart should be blocked while parts buffer is full and call is active")
	default:
	}

	hub.untrack(reqID)

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("untrack must close call.done so handlePart unblocks without stalling the peer reader")
	}
}
