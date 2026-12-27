package config

import (
	"path"
	"slices"
	"strings"
	"time"
)

// ToolPaletteName is the canonical name of the dynamic tool-selection meta-tool.
const ToolPaletteName = "tool_palette"

// GetToolTimeout returns the per-call timeout for MCP tool/resource/prompt requests.
func (m MCPConfig) GetToolTimeout() time.Duration {
	if m.ToolTimeout > 0 {
		return time.Duration(m.ToolTimeout) * time.Second
	}
	return DefaultMCPToolTimeout
}

// toolGroups maps @group shorthands to their member tool names.
var toolGroups = map[string][]string{
	"@readonly": {
		"view", "search", "ls", "git_inspect", "crux_info", "crux_logs",
		"skill_list", "skill_load", "codebase_search",
		"lsp_diagnostics", "lsp_references", "lsp_symbols", "lsp_definition", "lsp_call_hierarchy",
		"list_mcp_resources", "read_mcp_resource", "project_status", "memory_list",
		"job_list", "job_output", "task_list", "task_output",
		"traffic_logs", "traffic_log_detail", "traffic_log_search",
	},
	"@edit":     {"write", "edit", "multiedit", "lsp_rename", "lsp_replace_symbol"},
	"@exec":     {"bash", "jq", "script", "job_list", "job_output", "job_kill"},
	"@web":      {"fetch", "agentic_fetch", "download", "sourcegraph"},
	"@lsp":      {"lsp_diagnostics", "lsp_references", "lsp_restart", "lsp_symbols", "lsp_definition", "lsp_call_hierarchy", "lsp_rename", "lsp_replace_symbol"},
	"@mcp":      {"list_mcp_resources", "read_mcp_resource"},
	"@memory":   {"memory_list", "memory_upsert", "memory_remove"},
	"@project":  {"project_create", "project_status", "project_update", "project_notes", "project_complete", "todos", "update_goal"},
	"@subagent": {"agent", "subagent_script", "task_list", "task_output", "task_stop", "task_restart", "task_continue"},
	"@traffic":  {"traffic_logs", "traffic_log_detail", "traffic_log_search", "traffic_capture"},
}

// ToolGroupNames returns the sorted @group aliases supported by tool policies and tool_palette.
func ToolGroupNames() []string {
	names := make([]string, 0, len(toolGroups))
	for k := range toolGroups {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

// ToolGroupsFor returns the @group aliases containing toolName.
func ToolGroupsFor(toolName string) []string {
	var groups []string
	for _, g := range ToolGroupNames() {
		if MatchToolPattern(g, toolName) {
			groups = append(groups, g)
		}
	}
	return groups
}

// MatchToolPattern reports whether pattern matches toolName.
// Supports exact names, path.Match * globs, and @group aliases.
func MatchToolPattern(pattern, toolName string) bool {
	p := strings.TrimSpace(pattern)
	if p == "" || toolName == "" {
		return false
	}
	if strings.HasPrefix(p, "@") {
		group := strings.ToLower(p)
		if group == "@mcp" && (strings.HasPrefix(toolName, "mcp__") || strings.HasPrefix(toolName, "mcp_")) {
			return true
		}
		members, ok := toolGroups[group]
		return ok && slices.Contains(members, toolName)
	}
	if strings.ContainsAny(p, "*?[") {
		matched, err := path.Match(p, toolName)
		return err == nil && matched
	}
	return p == toolName
}

// MatchAnyToolPattern reports whether any pattern in patterns matches toolName.
func MatchAnyToolPattern(patterns []string, toolName string) bool {
	for _, p := range patterns {
		if MatchToolPattern(p, toolName) {
			return true
		}
	}
	return false
}

// ParseToolListCSV parses a comma-separated list of tool names/globs/@groups.
func ParseToolListCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" && !slices.Contains(out, trimmed) {
			out = append(out, trimmed)
		}
	}
	return out
}

// IsToolPermitted reports whether the operator's global/workspace tool policy
// permits toolName. BlockedTools and legacy DisabledTools always win over
// EnabledTools. When EnabledTools is non-empty, only matching tools (plus
// tool_palette itself, unless explicitly blocked) are permitted.
func (c *Config) IsToolPermitted(toolName string) bool {
	if c == nil || c.Options == nil {
		return true
	}
	return c.Options.IsToolPermitted(toolName)
}

// IsToolPermitted reports whether these Options permit toolName.
func (o *Options) IsToolPermitted(toolName string) bool {
	if o == nil {
		return true
	}
	if slices.Contains(o.DisabledTools, toolName) || MatchAnyToolPattern(o.BlockedTools, toolName) {
		return false
	}
	if len(o.EnabledTools) == 0 {
		return true
	}
	if toolName == ToolPaletteName {
		return true
	}
	return MatchAnyToolPattern(o.EnabledTools, toolName)
}
