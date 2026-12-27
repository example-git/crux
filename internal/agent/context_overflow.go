package agent

import (
	"context"
	"errors"
	"strings"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/message"
)

var contextOverflowPhrases = []string{
	"context window exceeds",
	"context length exceeded",
	"maximum context length",
	"prompt is too long",
	"exceeds the maximum number of tokens",
	"input length and `max_tokens` exceed context limit",
	"request_too_large",
	"exceed_context_size_error",
	"token count exceeds",
}

// isContextOverflow reports a provider rejection because the request exceeds
// the model's context window across cloud and local inference engines.
func isContextOverflow(err error) bool {
	if err == nil {
		return false
	}
	var providerErr *fantasy.ProviderError
	if errors.As(err, &providerErr) {
		if providerErr.IsContextTooLarge() || providerErr.Class == fantasy.ProviderErrorClassContextOverflow {
			return true
		}
		lower := strings.ToLower(providerErr.Message)
		for _, phrase := range contextOverflowPhrases {
			if strings.Contains(lower, phrase) {
				return true
			}
		}
	}
	lower := strings.ToLower(err.Error())
	for _, phrase := range contextOverflowPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func (a *sessionAgent) finishOverflowed(ctx context.Context, assistant *message.Message) error {
	if assistant == nil {
		return nil
	}
	assistant.FinishThinking()
	assistant.AddFinish(message.FinishReasonEndTurn, "Context too large", "Compacted the session and retrying.")
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return a.messages.Update(writeCtx, *assistant)
}
