package pubsub

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCoalescingBrokerReplacesPendingByKey(t *testing.T) {
	t.Parallel()

	b := NewCoalescingBroker(func(e Event[string]) string {
		if e.Type == UpdatedEvent {
			return "k"
		}
		return ""
	})
	defer b.Shutdown()

	ch := b.Subscribe(t.Context())
	b.Publish(UpdatedEvent, "v1")
	b.Publish(UpdatedEvent, "v2")
	b.Publish(UpdatedEvent, "v3")
	b.Publish(CreatedEvent, "created")

	// Give the pump goroutine a brief tick to settle or read queued items.
	time.Sleep(15 * time.Millisecond)

	var got []string
	for len(got) < 2 {
		select {
		case ev := <-ch:
			got = append(got, ev.Payload)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for events, got %v", got)
		}
	}
	require.Equal(t, "created", got[len(got)-1])
	require.NotEqual(t, "v1", got[0])
}

func TestSubscribeWithOverflowSignalsDrop(t *testing.T) {
	t.Parallel()

	b := NewBrokerWithOptions[int](1)
	defer b.Shutdown()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, overflow := b.SubscribeWithOverflow(ctx)

	for i := range 20 {
		b.Publish(UpdatedEvent, i)
	}

	select {
	case <-overflow:
	case <-time.After(time.Second):
		t.Fatal("expected overflow channel to close when subscriber buffer filled")
	}
	require.Greater(t, b.DropCount(), uint64(0))
}

func TestBrokerShutdownDrainsAndCloses(t *testing.T) {
	t.Parallel()

	b := NewBroker[int]()
	ch := b.Subscribe(t.Context())
	b.Publish(CreatedEvent, 42)
	b.Shutdown()
	// Idempotent shutdown.
	b.Shutdown()

	var seen int
	for ev := range ch {
		seen = ev.Payload
	}
	require.Equal(t, 42, seen)
}
