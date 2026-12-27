package agent

import (
	"context"
	"strings"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/jsonrepair"
)

// toolNameAliases maps common names models borrow from other agents onto
// Crux's actual tools.
var toolNameAliases = map[string]string{
	"read":         "view",
	"read_file":    "view",
	"cat":          "view",
	"grep":         "search",
	"rg":           "search",
	"glob":         "search",
	"find":         "search",
	"write_file":   "write",
	"edit_file":    "edit",
	"edits":        "edit",
	"multi_edit":   "multiedit",
	"shell":        "bash",
	"exec":         "bash",
	"todo":         "todos",
	"todo_write":   "todos",
	"todowrite":    "todos",
	"ask_user":     "question",
	"crush_info":   "crux_info",
	"crush_logs":   "crux_logs",
	"manage_tools": "tool_palette",
	"select_tools": "tool_palette",
	"enable_tools": "tool_palette",
}

func repairToolCall(_ context.Context, opts fantasy.ToolCallRepairOptions) (*fantasy.ToolCallContent, error) {
	call := opts.OriginalToolCall
	if name, ok := resolveToolName(call.ToolName, opts.AvailableTools); ok {
		call.ToolName = name
	}
	if repaired, err := jsonrepair.RepairJSON(call.Input); err == nil {
		call.Input = repaired
	}
	return &call, nil
}

func resolveToolName(name string, availableTools []fantasy.AgentTool) (string, bool) {
	if i := strings.Index(name, "<|"); i > 0 {
		name = name[:i]
	}
	byLower := make(map[string]string, len(availableTools))
	for _, t := range availableTools {
		n := t.Info().Name
		byLower[strings.ToLower(n)] = n
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if n, ok := byLower[lower]; ok {
		return n, true
	}
	n, ok := byLower[toolNameAliases[lower]]
	return n, ok
}
