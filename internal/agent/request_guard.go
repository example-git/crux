package agent

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	fantasy "github.com/example-git/crux/foundation"
)

type timeoutKind int

const (
	timeoutDeadline timeoutKind = iota
	timeoutFirstPart
	timeoutIdle
	timeoutStalled
)

var timeoutMessages = [...]struct{ log, user string }{
	timeoutDeadline:  {"LLM request timed out after %s", "The model did not respond within %s."},
	timeoutFirstPart: {"LLM stream sent no first part within %s", "The model did not send any data within %s."},
	timeoutIdle:      {"LLM stream received no data for %s", "The model stopped sending data for %s."},
	timeoutStalled:   {"LLM stream sent only keepalives for %s", "The connection stayed open but the model sent nothing for %s."},
}

// requestTimeoutError reports an exhausted budget; it never wraps a context error.
type requestTimeoutError struct {
	timeout time.Duration
	kind    timeoutKind
	cause   error
}

func (e *requestTimeoutError) Error() string {
	msg := fmt.Sprintf(timeoutMessages[e.kind].log, e.timeout)
	if e.cause != nil {
		return fmt.Sprintf("%s: %v", msg, e.cause)
	}
	return msg
}

func (e *requestTimeoutError) Unwrap() error { return e.cause }

// IsRetryable implements fantasy.RetryableError: silence usually means the network dropped.
func (e *requestTimeoutError) IsRetryable() bool { return true }

const (
	defaultFirstPartTimeout = 5 * time.Minute
	keepaliveGraceFactor    = 10
)

type requestGuardModel struct {
	fantasy.LanguageModel
	timeout   time.Duration
	firstPart time.Duration
}

func newRequestGuardModel(m fantasy.LanguageModel, timeout time.Duration) fantasy.LanguageModel {
	if m == nil {
		return m
	}
	return requestGuardModel{
		LanguageModel: m,
		timeout:       max(timeout, 0),
		firstPart:     max(timeout, defaultFirstPartTimeout),
	}
}

func wrapTimedOut(ctx context.Context, err error) error {
	timeoutErr, ok := context.Cause(ctx).(*requestTimeoutError)
	if err == nil || !ok {
		return err
	}
	wrapped := *timeoutErr
	if !isContextErr(err) && !errors.Is(err, timeoutErr) {
		wrapped.cause = err
	}
	return &wrapped
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (m requestGuardModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	if m.timeout == 0 {
		return m.LanguageModel.Generate(ctx, call)
	}
	ctx, cancel := context.WithTimeoutCause(ctx, m.timeout, &requestTimeoutError{timeout: m.timeout, kind: timeoutDeadline})
	defer cancel()
	resp, err := m.LanguageModel.Generate(ctx, call)
	return resp, wrapTimedOut(ctx, err)
}

func (m requestGuardModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	watchdog := newStreamWatchdog(cancel, m.timeout, m.firstPart)
	inner, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		watchdog.stop()
		err = wrapTimedOut(ctx, err)
		cancel(nil)
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		defer cancel(nil)
		defer watchdog.stop()
		ended := false
		inner(func(part fantasy.StreamPart) bool {
			if context.Cause(ctx) != nil {
				return false
			}
			watchdog.received(part)
			keepGoing := yield(part)
			if !keepGoing || part.Type == fantasy.StreamPartTypeError || part.Type == fantasy.StreamPartTypeFinish {
				ended = true
			}
			if keepGoing {
				watchdog.waiting()
			}
			return keepGoing
		})
		if cause := context.Cause(ctx); cause != nil && !ended {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: wrapTimedOut(ctx, cause)})
		}
	}, nil
}

type streamWatchdog struct {
	idle, stall           time.Duration
	idleTimer, stallTimer *time.Timer
	arrived               atomic.Bool
	stallHeld             bool
}

func newStreamWatchdog(cancel context.CancelCauseFunc, idle, firstPart time.Duration) *streamWatchdog {
	if idle <= 0 {
		return nil
	}
	w := &streamWatchdog{idle: idle, stall: max(idle*keepaliveGraceFactor, firstPart)}
	w.idleTimer = time.AfterFunc(firstPart, func() {
		if w.arrived.Load() {
			cancel(&requestTimeoutError{timeout: w.idle, kind: timeoutIdle})
			return
		}
		cancel(&requestTimeoutError{timeout: firstPart, kind: timeoutFirstPart})
	})
	w.stallTimer = time.AfterFunc(w.stall, func() {
		cancel(&requestTimeoutError{timeout: w.stall, kind: timeoutStalled})
	})
	return w
}

func (w *streamWatchdog) received(part fantasy.StreamPart) {
	if w == nil {
		return
	}
	w.arrived.Store(true)
	w.idleTimer.Stop()
	w.stallHeld = part.Type != fantasy.StreamPartTypeKeepalive
	if w.stallHeld {
		w.stallTimer.Stop()
	}
}

func (w *streamWatchdog) waiting() {
	if w == nil {
		return
	}
	w.idleTimer.Reset(w.idle)
	if w.stallHeld {
		w.stallTimer.Reset(w.stall)
	}
}

func (w *streamWatchdog) stop() {
	if w == nil {
		return
	}
	w.idleTimer.Stop()
	w.stallTimer.Stop()
}
