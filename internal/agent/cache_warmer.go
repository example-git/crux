package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/providers/anthropic"
	"github.com/example-git/crux/foundation/schema"
)

const (
	cacheWarmMaxOutputTokens   = int64(16)
	cacheWarmMaxPerRun         = 3
	cacheWarmThinkingBreakEven = 5
	cacheWarmCharsPerToken     = 4
)

type cacheWarmer struct {
	model           fantasy.LanguageModel
	messages        []fantasy.Message
	tools           []fantasy.Tool
	providerOptions fantasy.ProviderOptions
	userAgent       string
	headers         map[string]string
	maxOutputTokens int64
	warmEvery       time.Duration
	maxPerRun       int

	mu       sync.Mutex
	lastWarm time.Time
}

func newCacheWarmer(model Model, messages []fantasy.Message, tools []fantasy.AgentTool, providerOptions fantasy.ProviderOptions, headers map[string]string, warmEvery time.Duration) *cacheWarmer {
	if warmEvery <= 0 || len(messages) == 0 || model.FlatRate || model.Model == nil {
		return nil
	}
	warmTools := cacheWarmTools(tools)
	maxOutputTokens := cacheWarmMaxOutputTokens
	if budget := thinkingBudget(providerOptions); budget > 0 {
		maxOutputTokens = budget + 1
		if estimatePromptTokens(messages, warmTools) < cacheWarmThinkingBreakEven*maxOutputTokens {
			return nil
		}
	}
	return &cacheWarmer{
		model:           model.Model,
		messages:        cloneFantasyMessages(messages),
		tools:           warmTools,
		providerOptions: providerOptions,
		userAgent:       userAgent,
		headers:         headers,
		maxOutputTokens: maxOutputTokens,
		warmEvery:       warmEvery,
		maxPerRun:       cacheWarmMaxPerRun,
	}
}

func estimatePromptTokens(messages []fantasy.Message, tools []fantasy.Tool) int64 {
	var chars int
	if data, err := json.Marshal(messages); err == nil {
		chars += len(data)
	}
	if data, err := json.Marshal(tools); err == nil {
		chars += len(data)
	}
	return int64(chars / cacheWarmCharsPerToken)
}

func thinkingBudget(opts fantasy.ProviderOptions) int64 {
	o, ok := opts[anthropic.Name].(*anthropic.ProviderOptions)
	if !ok || o == nil || o.Thinking == nil {
		return 0
	}
	return o.Thinking.BudgetTokens
}

func cacheWarmTools(tools []fantasy.AgentTool) []fantasy.Tool {
	if len(tools) == 0 {
		return nil
	}
	prepared := make([]fantasy.Tool, 0, len(tools))
	for _, tool := range tools {
		info := tool.Info()
		inputSchema := map[string]any{
			"type":       "object",
			"properties": info.Parameters,
			"required":   info.Required,
		}
		schema.Normalize(inputSchema)
		prepared = append(prepared, fantasy.FunctionTool{
			Name:            info.Name,
			Description:     info.Description,
			InputSchema:     inputSchema,
			ProviderOptions: tool.ProviderOptions(),
		})
	}
	return prepared
}

func wrapToolsWithCacheWarmer(tools []fantasy.AgentTool, warmer *cacheWarmer) []fantasy.AgentTool {
	if warmer == nil || len(tools) == 0 {
		return tools
	}
	wrapped := make([]fantasy.AgentTool, len(tools))
	for i, tool := range tools {
		wrapped[i] = &cacheWarmingTool{AgentTool: tool, warmer: warmer}
	}
	return wrapped
}

type cacheWarmingTool struct {
	fantasy.AgentTool
	warmer *cacheWarmer
}

func (t *cacheWarmingTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	stop := t.warmer.start(ctx)
	defer stop()
	return t.AgentTool.Run(ctx, call)
}

func (w *cacheWarmer) start(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		timer := time.NewTimer(w.warmEvery)
		defer timer.Stop()
		for warms := 0; w.maxPerRun <= 0 || warms < w.maxPerRun; {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if w.warm(ctx) {
					warms++
				}
				timer.Reset(w.warmEvery)
			}
		}
	}()
	return cancel
}

func (w *cacheWarmer) warm(ctx context.Context) bool {
	if !w.reserveWarm(time.Now()) {
		return false
	}
	maxOutputTokens := w.maxOutputTokens
	if maxOutputTokens <= 0 {
		maxOutputTokens = cacheWarmMaxOutputTokens
	}
	_, err := w.model.Generate(ctx, fantasy.Call{
		Prompt:          append(fantasy.Prompt{}, w.messages...),
		Tools:           w.tools,
		MaxOutputTokens: &maxOutputTokens,
		UserAgent:       w.userAgent,
		Headers:         w.headers,
		ProviderOptions: w.providerOptions,
	})
	if err != nil {
		slog.Debug("Failed to warm provider cache", "error", err)
	}
	return true
}

func (w *cacheWarmer) reserveWarm(now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.lastWarm.IsZero() && now.Sub(w.lastWarm) < w.warmEvery {
		return false
	}
	w.lastWarm = now
	return true
}
