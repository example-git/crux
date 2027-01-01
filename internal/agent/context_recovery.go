package agent

import (
	"context"
	"errors"
	"fmt"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/notify"
	"github.com/example-git/crux/internal/pubsub"
)

// ErrContextPending denotes accepted input, not a failed submission.
var ErrContextPending = errors.New("input queued pending context recovery; retry summarization or switch models")

type summaryResolver func(context.Context, string) (summaryRequest, error)

type summaryRequest struct {
	runtime InstalledRuntime
	options fantasy.ProviderOptions
	refresh func(context.Context, *fantasy.ProviderError) error
	onError func(error)
	result  chan error
}

type contextRecovery struct {
	requests chan summaryRequest
	done     chan struct{}
}

func newContextRecovery() *contextRecovery {
	return &contextRecovery{requests: make(chan summaryRequest), done: make(chan struct{})}
}

func (r *contextRecovery) retry(ctx context.Context, req summaryRequest) error {
	req.result = make(chan error, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		return ErrSessionBusy
	case r.requests <- req:
	}
	select {
	case err := <-req.result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func compactionReserve(model Model, runtime InstalledRuntime) int64 {
	if policy := model.Compaction; policy != nil && (policy.Mode == "local-summary" || policy.Mode == "remote-operation") && policy.RetainedTokenBudget != 0 {
		return policy.RetainedTokenBudget
	}
	if model.AnthropicEfficiency != nil {
		return anthropicCompactionReserve(model, runtime.SummarizationMaxTokens)
	}
	return 0
}

func contextFits(runtime InstalledRuntime, tokens int64) bool {
	model := runtime.LargeModel
	window := effectiveSummarizationWindow(int64(model.CatalogModel.ContextWindow), runtime.SummarizationContextCap)
	compact, _ := shouldAutoCompact(window, tokens, compactionReserve(model, runtime), false)
	return window > 0 && !compact
}

func (a *sessionAgent) compactTurn(ctx context.Context, call SessionAgentCall, owner *activeCancel, runtime InstalledRuntime, requireCheckpoint bool) error {
	err := a.summarizeWithRuntime(ctx, call.SessionID, call.ProviderOptions, call.OnAuthRefresh, fantasy.Instructions{}, owner, runtime)
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || call.Internal || call.NonInteractive || a.isSubAgent {
		return err
	}
	if err := a.awaitRecovery(ctx, call.SessionID, call.RunID, owner, runtime, err, requireCheckpoint); err != nil {
		return err
	}
	a.recoveryNotice(call.SessionID, call.RunID, nil)
	return ctx.Err()
}

// Manual requests end when the failure is reported. Transfer ownership to
// workspace-tracked work before the request context is released.
func (a *sessionAgent) suspendManualSummary(ctx context.Context, id string, runtime InstalledRuntime, cause error) error {
	work, finish, err := a.beginAuxiliaryWork(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	work, cancel := context.WithCancel(work)
	waiting := &activeCancel{cancel: cancel, recovery: newContextRecovery()}
	mu := a.sessionMu(id)
	mu.Lock()
	if ctx.Err() != nil {
		mu.Unlock()
		cancel()
		finish()
		return ctx.Err()
	}
	a.activeRequests.Set(id, waiting)
	mu.Unlock()
	go func() {
		defer finish()
		defer cancel()
		err := a.awaitRecovery(work, id, "", waiting, runtime, cause, false)
		mu.Lock()
		if err != nil || work.Err() != nil {
			a.activeRequests.CompareAndDelete(id, waiting)
			mu.Unlock()
			return
		}
		next, dropped := a.handoffLocked(work, id, waiting)
		mu.Unlock()
		a.publishCanceledQueueDrops(dropped)
		a.recoveryNotice(id, "", nil)
		a.drainTurns(work, next)
	}()
	return fmt.Errorf("context recovery required: %w", cause)
}

func (a *sessionAgent) recoveryNotice(id, runID string, cause error) {
	if a.notify == nil {
		return
	}
	n := notify.Notification{SessionID: id, RunID: runID, Type: notify.TypeContextReady, Message: "Context recovered"}
	if cause != nil {
		n.Type = notify.TypeContextBlocked
		n.Message = fmt.Sprintf("Context blocked. Retry summarization or switch models. Queued input is retained. %v", cause)
	}
	a.notify.Publish(pubsub.CreatedEvent, n)
}

// Only the owner executes recovery. Keep its stack, pending tool results and
// queue intact; a retry never starts a second copy of the original prompt.
func (a *sessionAgent) awaitRecovery(ctx context.Context, id, runID string, owner *activeCancel, runtime InstalledRuntime, cause error, requireCheckpoint bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := a.sessions.Subscribe(ctx)
	mu := a.sessionMu(id)
	mu.Lock()
	if owner.recovery == nil {
		owner.recovery = newContextRecovery()
	}
	r := owner.recovery
	var pending []func(error)
	queued, _ := a.messageQueue.Get(id)
	for i := range queued {
		if queued[i].OnAdmitted != nil {
			pending = append(pending, queued[i].OnAdmitted)
			queued[i].OnAdmitted = nil
		}
	}
	mu.Unlock()
	defer func() {
		mu.Lock()
		owner.recovery = nil
		close(r.done)
		mu.Unlock()
	}()
	if ctx.Err() != nil {
		for _, callback := range pending {
			callback(ctx.Err())
		}
		return ctx.Err()
	}
	a.recoveryNotice(id, runID, cause)
	for _, callback := range pending {
		callback(ErrContextPending)
	}

	// Subscribe before reading the revision so a switch during compaction
	// or registration cannot be lost.
	seen := runtime.ModelRevision
	previous := runtime.LargeModel.ModelCfg
checkRevision:
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		current, err := a.sessions.Get(ctx, id)
		var req summaryRequest
		if err == nil && current.ModelRevision > seen && a.resolveSummary != nil {
			seen = current.ModelRevision
			req, err = a.resolveSummary(ctx, id)
			if err != nil {
				a.recoveryNotice(id, runID, err)
				continue
			}
			seen = max(seen, req.runtime.ModelRevision)
			selected := req.runtime.LargeModel.ModelCfg
			if selected.Model == previous.Model && selected.Provider == previous.Provider {
				continue
			}
			previous = selected
			if !requireCheckpoint && contextFits(req.runtime, current.ContextTokens()) {
				return ctx.Err()
			}
		} else {
		wait:
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case event, ok := <-events:
					if !ok {
						return context.Canceled
					}
					if event.Payload.ID == id && event.Payload.ModelRevision > seen {
						continue checkRevision
					}
				case req = <-r.requests:
					break wait
				}
			}
		}
		err = a.summarizeWithRuntime(ctx, id, req.options, req.refresh, fantasy.Instructions{}, owner, req.runtime)
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if req.result != nil {
			req.result <- err
		}
		if err == nil || ctx.Err() != nil {
			return err
		}
		if req.onError != nil {
			req.onError(err)
		}
		a.recoveryNotice(id, runID, err)
	}
}
