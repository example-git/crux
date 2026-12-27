package tuiloop

import (
	"context"
	"testing"
	"time"

	"github.com/example-git/crux/foundation/termbuf"
)

func TestForwardInputCoalescesWhileModelBlocked(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	program := &Program{
		ctx:  ctx,
		msgs: make(chan Msg),
		inputCoalescer: func(previous, next Msg) (Msg, bool) {
			left, leftOK := previous.(int)
			right, rightOK := next.(int)
			return left + right, leftOK && rightOK
		},
	}
	events := make(chan termbuf.Event)
	done := make(chan struct{})
	go func() {
		defer close(done)
		program.forwardInput(events)
	}()
	fed := make(chan struct{})
	go func() {
		defer close(fed)
		defer close(events)
		for range 1000 {
			select {
			case events <- 1:
			case <-ctx.Done():
				return
			}
		}
		select {
		case events <- termbuf.KeyPressEvent{Code: 'a'}:
		case <-ctx.Done():
		}
	}()
	select {
	case <-fed:
	case <-time.After(3 * time.Second):
		t.Fatal("input could not advance while model was blocked")
	}
	for _, expected := range []Msg{1000, KeyPressMsg{Code: 'a'}} {
		select {
		case actual := <-program.msgs:
			if actual != expected {
				t.Fatalf("got %#v, want %#v", actual, expected)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("pending input was not delivered")
		}
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("input forwarding did not finish")
	}
}

func TestForwardInputPreservesOrderedEvents(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	program := &Program{
		ctx:            ctx,
		msgs:           make(chan Msg),
		inputCoalescer: func(Msg, Msg) (Msg, bool) { return nil, false },
	}
	events := make(chan termbuf.Event)
	go func() {
		defer close(events)
		for index := range 1000 {
			select {
			case events <- index:
			case <-ctx.Done():
				return
			}
		}
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		program.forwardInput(events)
	}()
	for expected := range 1000 {
		select {
		case actual := <-program.msgs:
			if actual != expected {
				t.Fatalf("got %#v, want %d", actual, expected)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("ordered input was not delivered")
		}
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("input forwarding did not finish")
	}
}

func TestForwardInputCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	program := &Program{
		ctx:            ctx,
		msgs:           make(chan Msg),
		inputCoalescer: func(Msg, Msg) (Msg, bool) { return nil, false },
	}
	events := make(chan termbuf.Event, 1)
	events <- termbuf.KeyPressEvent{Code: 'a'}
	done := make(chan struct{})
	go func() {
		defer close(done)
		program.forwardInput(events)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("input forwarding did not stop")
	}
}
