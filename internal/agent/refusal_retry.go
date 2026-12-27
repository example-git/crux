package agent

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"

	fantasy "github.com/example-git/crux/foundation"
)

const (
	refusalMessage        = "The provider's safety classifier refused this response. Rephrase the request or try a different model."
	refusalRetriesPerTurn = 1
)

type refusalBudgetKey struct{}

func withRefusalRetries(ctx context.Context, n int32) context.Context {
	budget := new(atomic.Int32)
	budget.Store(n)
	return context.WithValue(ctx, refusalBudgetKey{}, budget)
}

func takeRefusalRetry(ctx context.Context) bool {
	budget, ok := ctx.Value(refusalBudgetKey{}).(*atomic.Int32)
	return ok && budget.Add(-1) >= 0
}

var errRefused = errors.New("response refused by the provider's safety classifier")

type refusalRetryModel struct {
	fantasy.LanguageModel
}

func newRefusalRetryModel(m fantasy.LanguageModel) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	return refusalRetryModel{LanguageModel: m}
}

func (m refusalRetryModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	inner, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		inner(func(part fantasy.StreamPart) bool {
			if part.Type == fantasy.StreamPartTypeFinish && part.FinishReason == fantasy.FinishReasonContentFilter {
				retry := takeRefusalRetry(ctx)
				if !retry && !hasRefusalBudget(ctx) {
					// Preserve Crux's native FinishReasonContentFilter handling
					// (REFUSED banner and goal blocking) when no retry budget is armed.
					return yield(part)
				}
				slog.Warn("Provider safety classifier refused the response", "retrying", retry)
				return yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: refusedError(retry)})
			}
			return yield(part)
		})
	}, nil
}

func hasRefusalBudget(ctx context.Context) bool {
	_, ok := ctx.Value(refusalBudgetKey{}).(*atomic.Int32)
	return ok
}

func refusedError(retryable bool) *fantasy.ProviderError {
	return &fantasy.ProviderError{
		Title:          "Refused",
		Message:        refusalMessage,
		Cause:          errRefused,
		TransientError: retryable,
	}
}
