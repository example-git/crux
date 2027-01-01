package agent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/internal/agent/notify"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/stretchr/testify/require"
)

// gatedStreamModel streams a single text part followed by a clean finish,
// but blocks the very first Stream call until its gate is released. That
// lets a test hold a run "active" (past PrepareStep, inside Stream) just
// long enough to enqueue a follow-up prompt behind the busy session.
// Subsequent Stream calls proceed immediately.
type gatedStreamModel struct {
	text    string
	gate    chan struct{}
	entered chan struct{}
	calls   atomic.Int64
}

func (m *gatedStreamModel) Provider() string { return "fake" }
func (m *gatedStreamModel) Model() string    { return "fake-model" }

func (m *gatedStreamModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	return &fantasy.Response{
		Content:      fantasy.ResponseContent{fantasy.TextContent{Text: m.text}},
		FinishReason: fantasy.FinishReasonStop,
	}, nil
}

func (m *gatedStreamModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if m.calls.Add(1) == 1 {
		close(m.entered)
		select {
		case <-m.gate:
		case <-ctx.Done():
		}
	}
	text := m.text
	return func(yield func(fantasy.StreamPart) bool) {
		if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "1"}) {
			return
		}
		if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "1", Delta: text}) {
			return
		}
		if !yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "1"}) {
			return
		}
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
	}, nil
}

func (m *gatedStreamModel) GenerateObject(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *gatedStreamModel) StreamObject(ctx context.Context, call fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, errors.New("not implemented")
}

func TestRun_QueuedRunIDPromptPublishesSeparateRunComplete(t *testing.T) {
	t.Parallel()

	env := testEnv(t)
	broker := pubsub.NewBroker[notify.RunComplete]()
	t.Cleanup(broker.Shutdown)

	large := &gatedStreamModel{
		text:    "done",
		gate:    make(chan struct{}),
		entered: make(chan struct{}),
	}
	small := &finishStreamModel{text: "title"}

	sa := NewSessionAgent(SessionAgentOptions{
		LargeModel:  Model{Model: large, CatalogModel: catalog.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}},
		SmallModel:  Model{Model: small, CatalogModel: catalog.Model{ContextWindow: 200000, DefaultMaxTokens: 10000}},
		IsYolo:      true,
		Sessions:    env.sessions,
		Messages:    env.messages,
		RunComplete: broker,
	}).(*sessionAgent)

	sess, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)

	subCtx, subCancel := context.WithCancel(t.Context())
	defer subCancel()
	ch := broker.Subscribe(subCtx)

	// Start the main turn; it blocks inside Stream once active.
	mainDone := make(chan error, 1)
	go func() {
		_, runErr := sa.Run(t.Context(), SessionAgentCall{
			SessionID: sess.ID,
			RunID:     "run-main",
			Prompt:    "main",
		})
		mainDone <- runErr
	}()

	// Wait until the main turn is active (inside Stream).
	select {
	case <-large.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("main run never entered Stream")
	}
	require.True(t, sa.IsSessionBusy(sess.ID), "main run must be active before enqueueing the follow-up")

	// Enqueue a RunID-bearing follow-up behind the busy session.
	res, err := sa.Run(t.Context(), SessionAgentCall{
		SessionID: sess.ID,
		RunID:     "run-follow",
		Prompt:    "follow",
	})
	require.NoError(t, err)
	require.Nil(t, res, "a busy-session follow-up must enqueue and return (nil, nil)")
	require.Equal(t, 1, sa.QueuedPrompts(sess.ID), "the follow-up must be queued, not folded")

	// Release the main turn so it completes and hands off to the queue.
	close(large.gate)
	require.NoError(t, <-mainDone)

	// Both turns must publish their own terminal RunComplete.
	got := map[string]notify.RunComplete{}
	deadline := time.After(5 * time.Second)
	for len(got) < 2 {
		select {
		case ev := <-ch:
			got[ev.Payload.RunID] = ev.Payload
		case <-deadline:
			t.Fatalf("timed out waiting for both RunCompletes; got %v", got)
		}
	}

	main, ok := got["run-main"]
	require.True(t, ok, "the active turn must publish its own RunComplete")
	require.Empty(t, main.Error)
	require.False(t, main.Cancelled)

	follow, ok := got["run-follow"]
	require.True(t, ok,
		"the queued RunID prompt must publish its own RunComplete instead of being folded silently")
	require.Empty(t, follow.Error)
	require.False(t, follow.Cancelled)
	require.Equal(t, "done", follow.Text, "the queued prompt ran as its own turn")

	// Two distinct assistant turns prove the follow-up was not folded.
	msgs, err := env.messages.List(t.Context(), sess.ID)
	require.NoError(t, err)
	var assistants, follows int
	for _, m := range msgs {
		switch m.Role {
		case message.Assistant:
			assistants++
		case message.User:
			if m.Content().String() == "follow" {
				follows++
			}
		}
	}
	require.Equal(t, 2, assistants, "each turn produces one assistant message")
	require.Equal(t, 1, follows, "the follow-up prompt is its own user turn")
}

func TestQueuedTurnOwnsSessionDuringCompletion(t *testing.T) {
	a, env := newStreamTestAgent(t)
	s, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	var order []string
	submit := func(prompt string) {
		result, err := a.Run(t.Context(), SessionAgentCall{
			SessionID: s.ID, Prompt: prompt, RunID: prompt,
			OnAdmitted: func(err error) {
				require.NoError(t, err)
				order = append(order, prompt)
			},
		})
		require.NoError(t, err)
		require.Nil(t, result)
	}
	_, err = a.Run(t.Context(), SessionAgentCall{
		SessionID: s.ID, Prompt: "first", RunID: "first",
		OnAdmitted: func(err error) {
			require.NoError(t, err)
			submit("second")
			submit("third")
		},
		OnComplete: func(rc notify.RunComplete) {
			require.Equal(t, "first", rc.RunID)
			require.True(t, a.IsSessionBusy(s.ID))
			order = append(order, "first complete")
			submit("fourth")
			queue := a.QueuedPromptsList(s.ID)
			require.Len(t, queue, 2)
			require.Equal(t, "third", queue[0].Prompt)
			require.Equal(t, "fourth", queue[1].Prompt)
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"first complete", "second", "third", "fourth"}, order)
	require.False(t, a.IsSessionBusy(s.ID))
}

type recoveringQueueModel struct {
	finishStreamModel
	attempts int
}

func (m *recoveringQueueModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.attempts++
	if m.attempts <= 4 {
		err := fantasy.NewServerOverloadError()
		err.ResponseHeaders = map[string]string{"retry-after-ms": "1"}
		return nil, err
	}
	return m.finishStreamModel.Stream(ctx, call)
}

func TestProviderRetryExhaustionPausesQueue(t *testing.T) {
	for _, action := range []string{"resume", "clear"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			env := testEnv(t)
			s, err := env.sessions.Create(ctx, "retry")
			require.NoError(t, err)
			model := &recoveringQueueModel{finishStreamModel: finishStreamModel{text: "done"}}
			a := testSessionAgent(env, model, fastModel{}, "system")
			var admissions []error
			_, err = a.Run(ctx, SessionAgentCall{
				SessionID: s.ID, Prompt: "first",
				OnAdmitted: func(err error) {
					require.NoError(t, err)
					_, err = a.Run(ctx, SessionAgentCall{
						SessionID: s.ID, Prompt: "waiting", RunID: "waiting",
						OnAdmitted: func(err error) { admissions = append(admissions, err) },
					})
					require.NoError(t, err)
				},
			})
			require.Error(t, err)
			require.Equal(t, 4, model.attempts)
			require.False(t, a.IsSessionBusy(s.ID))
			require.Equal(t, 1, a.QueuedPrompts(s.ID))
			require.Len(t, admissions, 1)
			require.ErrorIs(t, admissions[0], ErrQueuePaused)
			want := []string{"first", "follow-up"}
			if action == "clear" {
				a.ClearQueue(s.ID)
			} else {
				want = append(want, "waiting")
			}
			_, err = a.Run(ctx, SessionAgentCall{SessionID: s.ID, Prompt: "follow-up"})
			require.NoError(t, err)
			require.Zero(t, a.QueuedPrompts(s.ID))
			require.Len(t, admissions, 1)
			msgs, err := env.messages.List(ctx, s.ID)
			require.NoError(t, err)
			var prompts []string
			for _, msg := range msgs {
				if msg.Role == message.User {
					prompts = append(prompts, msg.Content().String())
				}
			}
			require.Equal(t, want, prompts)
		})
	}
}

type queuedPermissionModel struct {
	finishStreamModel
	seen chan permission.RunOverrides
}

func (m *queuedPermissionModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	m.seen <- permission.CaptureRunOverrides(ctx)
	return m.finishStreamModel.Stream(ctx, call)
}

func TestQueuedTurnUsesSubmittingRunOverrides(t *testing.T) {
	ctx := t.Context()
	env := testEnv(t)
	s, err := env.sessions.Create(ctx, "run permissions")
	require.NoError(t, err)
	model := &queuedPermissionModel{finishStreamModel: finishStreamModel{text: "done"}, seen: make(chan permission.RunOverrides, 8)}
	a := testSessionAgent(env, model, fastModel{}, "system")
	contexts := []context.Context{permission.WithRunApproval(ctx), ctx, permission.WithDetachedAgent(ctx), permission.WithRunApproval(ctx), ctx}
	_, err = a.Run(contexts[0], SessionAgentCall{
		SessionID: s.ID, Prompt: "first",
		OnAdmitted: func(err error) {
			require.NoError(t, err)
			for _, next := range contexts[1:] {
				_, err := a.Run(next, SessionAgentCall{SessionID: s.ID, Prompt: "queued"})
				require.NoError(t, err)
			}
		},
	})
	require.NoError(t, err)
	require.Len(t, model.seen, len(contexts))
	for _, submitted := range contexts {
		require.Equal(t, permission.CaptureRunOverrides(submitted), <-model.seen)
	}
}

func TestCancelInterruptsInputMaterialization(t *testing.T) {
	a, env := newStreamTestAgent(t)
	s, err := env.sessions.Create(t.Context(), "cancel preparation")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	admitted := make(chan error, 2)
	_, err = a.Run(ctx, SessionAgentCall{
		SessionID: s.ID, Prompt: "materialize",
		OnAdmitted: func(err error) { admitted <- err },
		InputMaterializer: func(work context.Context) ([]message.ContentPart, []message.Attachment, error) {
			a.Cancel(s.ID)
			<-work.Done()
			return nil, nil, work.Err()
		},
	})
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, ctx.Err())
	require.Len(t, admitted, 1)
	require.ErrorIs(t, <-admitted, context.Canceled)
	require.False(t, a.IsSessionBusy(s.ID))
}

func TestQueuedPreparationErrorCompletesOnlyItsOwnRun(t *testing.T) {
	a, env := newStreamTestAgent(t)
	s, err := env.sessions.Create(t.Context(), "session")
	require.NoError(t, err)
	broker := pubsub.NewBroker[notify.RunComplete]()
	t.Cleanup(broker.Shutdown)
	a.runComplete = broker
	events := broker.Subscribe(t.Context())
	result, err := a.Run(t.Context(), SessionAgentCall{
		SessionID: s.ID, Prompt: "first", RunID: "first",
		OnAdmitted: func(err error) {
			require.NoError(t, err)
			_, err = a.Run(t.Context(), SessionAgentCall{
				SessionID: s.ID, RunID: "second", Prompt: "second",
				InstructionIsolation: true, InstructionIsolationTools: []string{"missing-tool"},
			})
			require.NoError(t, err)
		},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	for _, id := range []string{"first", "second"} {
		select {
		case event := <-events:
			require.Equal(t, id, event.Payload.RunID)
			if id == "first" {
				require.Empty(t, event.Payload.Error)
			} else {
				require.Contains(t, event.Payload.Error, "missing-tool")
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing completion for %s", id)
		}
	}
}
