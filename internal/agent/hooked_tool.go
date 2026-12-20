package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/hooks"
	"github.com/example-git/crux/internal/permission"
	"github.com/tidwall/sjson"
)

// hookedTool wraps a fantasy.AgentTool to run PreToolUse, PostToolUse, and
// PostToolUseFailure hooks around the inner tool.
type hookedTool struct {
	inner             fantasy.AgentTool
	runner            *hooks.Runner
	postRunner        *hooks.Runner
	postFailureRunner *hooks.Runner
	detachedOnly      bool
}

func newHookedTool(inner fantasy.AgentTool, runner *hooks.Runner) *hookedTool {
	return &hookedTool{inner: inner, runner: runner}
}

func newDetachedHookedTool(inner fantasy.AgentTool, runner *hooks.Runner) *hookedTool {
	return &hookedTool{inner: inner, runner: runner, detachedOnly: true}
}

// wrapToolsWithHooks returns a tool slice with each entry wrapped in a
// hookedTool. Sub-agent wrappers enforce policy/deny hooks even in foreground
// execution while restricting allow-based permission bypass to detached runs.
func wrapToolsWithHooks(tools []fantasy.AgentTool, runner *hooks.Runner, isSubAgent bool) []fantasy.AgentTool {
	return wrapToolsWithLifecycleHooks(tools, runner, nil, nil, isSubAgent)
}

func wrapToolsWithLifecycleHooks(tools []fantasy.AgentTool, preRunner, postRunner, postFailureRunner *hooks.Runner, isSubAgent bool) []fantasy.AgentTool {
	if preRunner == nil && postRunner == nil && postFailureRunner == nil {
		return tools
	}
	out := make([]fantasy.AgentTool, len(tools))
	for i, tool := range tools {
		out[i] = &hookedTool{
			inner:             tool,
			runner:            preRunner,
			postRunner:        postRunner,
			postFailureRunner: postFailureRunner,
			detachedOnly:      isSubAgent,
		}
	}
	return out
}

func (h *hookedTool) Info() fantasy.ToolInfo {
	return h.inner.Info()
}

func (h *hookedTool) ProviderOptions() fantasy.ProviderOptions {
	return h.inner.ProviderOptions()
}

func (h *hookedTool) SetProviderOptions(opts fantasy.ProviderOptions) {
	h.inner.SetProviderOptions(opts)
}

func (h *hookedTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	sessionID := tools.GetSessionFromContext(ctx)
	var preResult hooks.AggregateResult
	if h.runner != nil {
		var err error
		preResult, err = h.runner.Run(ctx, hooks.EventPreToolUse, sessionID, call.Name, call.Input)
		if err != nil {
			slog.Warn("Hook execution error, proceeding with tool call",
				"tool", call.Name, "error", err)
		}

		if preResult.Decision == hooks.DecisionDeny || preResult.Halt {
			reason := fmt.Sprintf("Tool call blocked by hook. Reason: %s", preResult.Reason)
			if preResult.Halt {
				reason = fmt.Sprintf("Turn halted by hook. Reason: %s", preResult.Reason)
			}
			resp := fantasy.NewTextErrorResponse(reason)
			// Halt ends the whole turn; a plain deny only blocks this tool
			// call so the model can see the error and try something else.
			resp.StopTurn = preResult.Halt
			resp.Metadata = hookMetadataJSON(preResult)
			return resp, nil
		}

		if preResult.UpdatedInput != "" {
			call.Input = preResult.UpdatedInput
		}

		// An explicit allow from a hook pre-approves the permission prompt for
		// top-level and detached runs. Foreground subagents still enforce deny
		// and halt policies above without silently bypassing parent permission
		// prompts via DecisionAllow.
		if preResult.Decision == hooks.DecisionAllow && (!h.detachedOnly || permission.IsDetachedAgent(ctx)) {
			ctx = permission.WithHookApproval(ctx, call.ID)
		}
	}

	resp, err := h.inner.Run(ctx, call)

	isFailure := err != nil || resp.IsError
	var postRunner *hooks.Runner
	postEvent := hooks.EventPostToolUse
	if isFailure {
		postRunner = h.postFailureRunner
		postEvent = hooks.EventPostToolUseFailure
	} else {
		postRunner = h.postRunner
	}

	if postRunner != nil {
		respContent := resp.Content
		if err != nil && respContent == "" {
			respContent = err.Error()
		}
		encodedResp, _ := json.Marshal(struct {
			Content string `json:"content"`
			IsError bool   `json:"is_error"`
		}{
			Content: respContent,
			IsError: isFailure,
		})
		postResult, postErr := postRunner.RunWithOptions(ctx, postEvent, sessionID, hooks.RunOptions{
			ToolName:         call.Name,
			ToolInputJSON:    call.Input,
			ToolResponseJSON: string(encodedResp),
		})
		if postErr != nil {
			slog.Warn("Post-tool hook execution error",
				"event", postEvent, "tool", call.Name, "error", postErr)
		} else {
			if postResult.Halt {
				reason := fmt.Sprintf("Turn halted by hook. Reason: %s", postResult.Reason)
				halted := fantasy.NewTextErrorResponse(reason)
				halted.StopTurn = true
				halted.Metadata = hookMetadataJSON(postResult)
				return halted, nil
			}
			if err == nil {
				if postResult.Decision == hooks.DecisionDeny && postResult.Reason != "" {
					if resp.Content != "" {
						resp.Content += "\n"
					}
					resp.Content += fmt.Sprintf("<post_tool_use_hook>\n%s\n</post_tool_use_hook>", postResult.Reason)
				}
				if postResult.Context != "" {
					if resp.Content != "" {
						resp.Content += "\n"
					}
					resp.Content += postResult.Context
				}
				resp.Metadata = mergeHookMetadata(resp.Metadata, postResult)
			}
		}
	}

	if err != nil {
		return resp, err
	}

	if preResult.Context != "" {
		if resp.Content != "" {
			resp.Content += "\n"
		}
		resp.Content += preResult.Context
	}

	resp.Metadata = mergeHookMetadata(resp.Metadata, preResult)
	return resp, nil
}

// buildHookMetadata creates a HookMetadata from an AggregateResult.
func buildHookMetadata(result hooks.AggregateResult) hooks.HookMetadata {
	return hooks.HookMetadata{
		HookCount:    result.HookCount,
		Decision:     result.Decision.String(),
		Halt:         result.Halt,
		Reason:       result.Reason,
		InputRewrite: result.UpdatedInput != "",
		Hooks:        result.Hooks,
	}
}

// hookMetadataJSON builds a JSON string containing only the hook metadata.
func hookMetadataJSON(result hooks.AggregateResult) string {
	meta := buildHookMetadata(result)
	data, err := json.Marshal(meta)
	if err != nil {
		return ""
	}
	return `{"hook":` + string(data) + `}`
}

// mergeHookMetadata injects hook metadata into existing tool metadata.
func mergeHookMetadata(existing string, result hooks.AggregateResult) string {
	if result.HookCount == 0 {
		return existing
	}
	meta := buildHookMetadata(result)
	data, err := json.Marshal(meta)
	if err != nil {
		return existing
	}
	if existing == "" {
		existing = "{}"
	}
	merged, err := sjson.SetRaw(existing, "hook", string(data))
	if err != nil {
		return existing
	}
	return merged
}
