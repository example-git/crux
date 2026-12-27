package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/csync"
)

// thinkingReplaySessions holds sessions whose stored reasoning the provider
// refused. Their subsequent requests drop earlier reasoning up front instead
// of failing once per request.
var thinkingReplaySessions = csync.NewMap[string, struct{}]()

// thinkingReplayModel recovers a session whose stored reasoning the provider
// no longer accepts (for example, Anthropic rejecting a thinking signature
// after the MCP tool list or system prompt changed).
type thinkingReplayModel struct {
	fantasy.LanguageModel
}

func newThinkingReplayModel(m fantasy.LanguageModel) fantasy.LanguageModel {
	if m == nil {
		return nil
	}
	if _, ok := m.(thinkingReplayModel); ok {
		return m
	}
	return thinkingReplayModel{LanguageModel: m}
}

// Generate implements [fantasy.LanguageModel].
func (m thinkingReplayModel) Generate(ctx context.Context, call fantasy.Call) (*fantasy.Response, error) {
	call = stripKnownSession(ctx, call)
	resp, err := m.LanguageModel.Generate(ctx, call)
	if err != nil {
		if stripped, ok := withoutPriorReasoning(ctx, call, err); ok {
			return m.LanguageModel.Generate(ctx, stripped)
		}
	}
	return resp, err
}

// Stream implements [fantasy.LanguageModel].
func (m thinkingReplayModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	call = stripKnownSession(ctx, call)
	inner, err := m.LanguageModel.Stream(ctx, call)
	if err != nil {
		if stripped, ok := withoutPriorReasoning(ctx, call, err); ok {
			return m.LanguageModel.Stream(ctx, stripped)
		}
		return nil, err
	}
	return func(yield func(fantasy.StreamPart) bool) {
		var retry *fantasy.Call
		started := false
		inner(func(part fantasy.StreamPart) bool {
			if part.Type == fantasy.StreamPartTypeError && !started {
				if stripped, ok := withoutPriorReasoning(ctx, call, part.Error); ok {
					retry = &stripped
					return false
				}
			}
			started = started || part.Type != fantasy.StreamPartTypeWarnings
			return yield(part)
		})
		if retry == nil {
			return
		}
		again, err := m.LanguageModel.Stream(ctx, *retry)
		if err != nil {
			yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeError, Error: err})
			return
		}
		again(yield)
	}, nil
}

func stripKnownSession(ctx context.Context, call fantasy.Call) fantasy.Call {
	if _, ok := thinkingReplaySessions.Get(tools.GetSessionFromContext(ctx)); ok {
		call, _ = stripPriorReasoning(call)
	}
	return call
}

func withoutPriorReasoning(ctx context.Context, call fantasy.Call, err error) (fantasy.Call, bool) {
	if !isThinkingReplayError(err) {
		return call, false
	}
	stripped, ok := stripPriorReasoning(call)
	if !ok {
		return call, false
	}
	if sessionID := tools.GetSessionFromContext(ctx); sessionID != "" {
		thinkingReplaySessions.Set(sessionID, struct{}{})
	}
	slog.Warn("Provider rejected replayed reasoning, retrying without it", "error", err)
	return stripped, true
}

func stripPriorReasoning(call fantasy.Call) (fantasy.Call, bool) {
	lastUser, lastAssistant := -1, -1
	for i, msg := range call.Prompt {
		switch {
		case msg.Role == fantasy.MessageRoleUser && (i == 0 || call.Prompt[i-1].Role != fantasy.MessageRoleTool):
			lastUser = i
		case msg.Role == fantasy.MessageRoleAssistant:
			lastAssistant = i
		}
	}
	stripped := make(fantasy.Prompt, 0, len(call.Prompt))
	dropped := false
	for i, msg := range call.Prompt {
		if i < lastUser && msg.Role == fantasy.MessageRoleAssistant && (i != lastAssistant || !hasToolCall(msg)) {
			kept := slices.DeleteFunc(slices.Clone(msg.Content), func(part fantasy.MessagePart) bool {
				return part.GetType() == fantasy.ContentTypeReasoning
			})
			if len(kept) != len(msg.Content) {
				dropped = true
				if len(kept) == 0 {
					continue
				}
				msg.Content = kept
			}
		}
		stripped = append(stripped, msg)
	}
	if !dropped {
		return call, false
	}
	call.Prompt = stripped
	return call, true
}

func hasToolCall(msg fantasy.Message) bool {
	return slices.ContainsFunc(msg.Content, func(part fantasy.MessagePart) bool {
		return part.GetType() == fantasy.ContentTypeToolCall
	})
}

func isThinkingReplayError(err error) bool {
	var providerErr *fantasy.ProviderError
	if !errors.As(err, &providerErr) || providerErr.StatusCode != http.StatusBadRequest {
		return false
	}
	msg := strings.ToLower(providerErr.Message)
	return strings.Contains(msg, "thinking") &&
		(strings.Contains(msg, "signature") || strings.Contains(msg, "cannot be modified"))
}
