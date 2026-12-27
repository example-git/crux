package config

import (
	"path"
	"slices"
	"strings"
	"time"
)

// ToolPaletteName is the canonical name of the dynamic tool-selection meta-tool.
const ToolPaletteName = "tool_palette"

// DefaultBaselineActiveTools is the lean set of high-frequency coding tools
// active by default when tool_palette is present and options.default_active_tools
// is unset. Remaining permitted tools stay inactive and can be enabled on demand
// via tool_palette (or activated all at once with default_active_tools: ["*"]).
var DefaultBaselineActiveTools = []string{
	"view", "ls", "search", "codebase_search",
	"edit", "multiedit", "write",
	"bash",
	"question", "todos", "skill_load", ToolPaletteName,
	"agent", "lsp_diagnostics",
}

// ToolGroupSpec describes a @group alias used by tool policies and tool_palette.
type ToolGroupSpec struct {
	Name    string
	Summary string
	Members []string
}

// ToolEntrySpec describes a built-in Crux tool for policy UIs and catalogs.
type ToolEntrySpec struct {
	Name          string
	PrimaryGroup  string
	Summary       string
	DefaultActive bool
}

// GetToolTimeout returns the per-call timeout for MCP tool/resource/prompt requests.
func (m MCPConfig) GetToolTimeout() time.Duration {
	if m.ToolTimeout > 0 {
		return time.Duration(m.ToolTimeout) * time.Second
	}
	return DefaultMCPToolTimeout
}

// toolGroups maps @group shorthands to their member tool names.
var toolGroups = map[string][]string{
	"@bg": {
		"job_list", "job_output", "job_kill",
		"task_list", "task_output", "task_stop", "task_restart", "task_continue",
		"subagent_script",
	},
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
	"@plan":     {"enter_plan", "exit_plan", "complete_plan"},
	"@project":  {"project_create", "project_status", "project_update", "project_notes", "project_complete", "todos", "update_goal"},
	"@subagent": {"agent", "subagent_script", "task_list", "task_output", "task_stop", "task_restart", "task_continue"},
	"@traffic":  {"traffic_logs", "traffic_log_detail", "traffic_log_search", "traffic_capture"},
}

var toolGroupSummaries = map[string]string{
	"@bg":       "Background shell jobs, async subagent task controls, and subagent scripts.",
	"@edit":     "File write, edit, multiedit, and structural LSP refactoring tools.",
	"@exec":     "Shell execution, JSON querying, configured scripts, and shell job controls.",
	"@lsp":      "Language Server diagnostics, navigation, call hierarchy, refactoring, and restart.",
	"@mcp":      "MCP resources plus all mcp__* / mcp_* tools from connected MCP servers.",
	"@memory":   "Cross-session persistent memory listing, upsert, and removal.",
	"@plan":     "Plan mode lifecycle tools (auto-surfaced while a session is in Plan Mode).",
	"@project":  "Project tracking, notes, completion, todos, and session goal updates.",
	"@readonly": "Inspection, search, diagnostics, status, log, and read-only MCP/traffic tools.",
	"@subagent": "Subagent delegation, scripted fan-out, and background task controls.",
	"@traffic":  "HTTP/WebSocket network capture and recorded traffic DB inspection.",
	"@web":      "URL fetching, agentic web research, downloads, and Sourcegraph search.",
}

// ToolGroupSpecs returns sorted metadata for all @group aliases.
func ToolGroupSpecs() []ToolGroupSpec {
	names := ToolGroupNames()
	specs := make([]ToolGroupSpec, 0, len(names))
	for _, name := range names {
		members := slices.Clone(toolGroups[name])
		slices.Sort(members)
		specs = append(specs, ToolGroupSpec{
			Name:    name,
			Summary: toolGroupSummaries[name],
			Members: members,
		})
	}
	return specs
}

// ToolGroupMembers returns a sorted copy of the static member names for group.
func ToolGroupMembers(group string) []string {
	members, ok := toolGroups[strings.ToLower(strings.TrimSpace(group))]
	if !ok {
		return nil
	}
	out := slices.Clone(members)
	slices.Sort(out)
	return out
}

// BuiltinToolSpecs returns sorted metadata for all built-in Crux tools.
func BuiltinToolSpecs() []ToolEntrySpec {
	raw := []ToolEntrySpec{
		{Name: "agent", PrimaryGroup: "@subagent", Summary: "Spawn a subagent for delegated research or bounded tasks."},
		{Name: "agentic_fetch", PrimaryGroup: "@web", Summary: "Fetch and summarize web content inside an isolated fetch subagent."},
		{Name: "bash", PrimaryGroup: "@exec", Summary: "Execute shell commands in the workspace environment."},
		{Name: "codebase_search", PrimaryGroup: "@readonly", Summary: "Semantic codebase index search when enabled."},
		{Name: "complete_plan", PrimaryGroup: "@plan", Summary: "Finish plan execution and return to standard mode."},
		{Name: "crux_info", PrimaryGroup: "@readonly", Summary: "Inspect Crux runtime config, LSP, and skill diagnostics."},
		{Name: "crux_logs", PrimaryGroup: "@readonly", Summary: "Read recent Crux log entries."},
		{Name: "download", PrimaryGroup: "@web", Summary: "Download a remote file to the workspace."},
		{Name: "edit", PrimaryGroup: "@edit", Summary: "Apply targeted string edits to an existing file."},
		{Name: "enter_plan", PrimaryGroup: "@plan", Summary: "Switch the session into read-only Plan Mode."},
		{Name: "exit_plan", PrimaryGroup: "@plan", Summary: "Present the plan and request approval to execute or revise."},
		{Name: "fetch", PrimaryGroup: "@web", Summary: "Fetch a URL and convert the response to readable text."},
		{Name: "git_inspect", PrimaryGroup: "@readonly", Summary: "Inspect git status, diffs, history, and repository metadata."},
		{Name: "imagegen", PrimaryGroup: "", Summary: "Generate or edit images via configured image generation providers."},
		{Name: "job_kill", PrimaryGroup: "@bg", Summary: "Stop a running background shell job."},
		{Name: "job_list", PrimaryGroup: "@bg", Summary: "List background shell jobs."},
		{Name: "job_output", PrimaryGroup: "@bg", Summary: "Read output from a background shell job."},
		{Name: "jq", PrimaryGroup: "@exec", Summary: "Query and transform JSON using jq expressions."},
		{Name: "list_mcp_resources", PrimaryGroup: "@mcp", Summary: "List resources advertised by connected MCP servers."},
		{Name: "ls", PrimaryGroup: "@readonly", Summary: "List directory contents in the workspace."},
		{Name: "lsp_call_hierarchy", PrimaryGroup: "@lsp", Summary: "Trace incoming and outgoing calls via LSP."},
		{Name: "lsp_definition", PrimaryGroup: "@lsp", Summary: "Jump to symbol definition via LSP."},
		{Name: "lsp_diagnostics", PrimaryGroup: "@lsp", Summary: "Read compiler and linter diagnostics from LSP."},
		{Name: "lsp_references", PrimaryGroup: "@lsp", Summary: "Find all references to a symbol via LSP."},
		{Name: "lsp_rename", PrimaryGroup: "@lsp", Summary: "Rename a symbol across the workspace via LSP."},
		{Name: "lsp_replace_symbol", PrimaryGroup: "@lsp", Summary: "Replace a symbol body cleanly using LSP ranges."},
		{Name: "lsp_restart", PrimaryGroup: "@lsp", Summary: "Restart language servers for the workspace."},
		{Name: "lsp_symbols", PrimaryGroup: "@lsp", Summary: "List document or workspace symbols via LSP."},
		{Name: "memory_list", PrimaryGroup: "@memory", Summary: "List stored cross-session memory entries."},
		{Name: "memory_remove", PrimaryGroup: "@memory", Summary: "Remove an entry from cross-session memory."},
		{Name: "memory_upsert", PrimaryGroup: "@memory", Summary: "Create or update a cross-session memory entry."},
		{Name: "multiedit", PrimaryGroup: "@edit", Summary: "Apply multiple edits to a file in one call."},
		{Name: "project_complete", PrimaryGroup: "@project", Summary: "Mark a tracked project complete."},
		{Name: "project_create", PrimaryGroup: "@project", Summary: "Create a tracked project record."},
		{Name: "project_notes", PrimaryGroup: "@project", Summary: "Read or append notes on a tracked project."},
		{Name: "project_status", PrimaryGroup: "@project", Summary: "Inspect tracked project status and progress."},
		{Name: "project_update", PrimaryGroup: "@project", Summary: "Update metadata or state on a tracked project."},
		{Name: "question", PrimaryGroup: "", Summary: "Prompt the user with structured clarifying questions."},
		{Name: "read_mcp_resource", PrimaryGroup: "@mcp", Summary: "Read a resource exposed by a connected MCP server."},
		{Name: "script", PrimaryGroup: "@exec", Summary: "Run an agent-configured workspace script tool."},
		{Name: "search", PrimaryGroup: "@readonly", Summary: "Search file contents and paths across the workspace."},
		{Name: "skill_list", PrimaryGroup: "@readonly", Summary: "List available agent skills."},
		{Name: "skill_load", PrimaryGroup: "@readonly", Summary: "Load instructions for a named agent skill."},
		{Name: "sourcegraph", PrimaryGroup: "@web", Summary: "Search public code repositories via Sourcegraph."},
		{Name: "subagent_script", PrimaryGroup: "@bg", Summary: "Run a scripted batch of subagent calls."},
		{Name: "task_continue", PrimaryGroup: "@bg", Summary: "Send a follow-up turn to a background subagent task."},
		{Name: "task_list", PrimaryGroup: "@bg", Summary: "List background subagent tasks."},
		{Name: "task_output", PrimaryGroup: "@bg", Summary: "Read output from a background subagent task."},
		{Name: "task_restart", PrimaryGroup: "@bg", Summary: "Restart a failed or stopped background subagent task."},
		{Name: "task_stop", PrimaryGroup: "@bg", Summary: "Cancel a running background subagent task."},
		{Name: "todos", PrimaryGroup: "@project", Summary: "Track the session todo checklist."},
		{Name: ToolPaletteName, PrimaryGroup: "", Summary: "Meta-tool to enable/disable permitted tools on demand."},
		{Name: "traffic_capture", PrimaryGroup: "@traffic", Summary: "Start or control live network traffic capture."},
		{Name: "traffic_log_detail", PrimaryGroup: "@traffic", Summary: "Inspect a single recorded HTTP/WebSocket exchange."},
		{Name: "traffic_log_search", PrimaryGroup: "@traffic", Summary: "Search recorded network traffic entries."},
		{Name: "traffic_logs", PrimaryGroup: "@traffic", Summary: "List recent recorded network traffic entries."},
		{Name: "update_goal", PrimaryGroup: "@project", Summary: "Update active session Goal status (auto-surfaced during Goals)."},
		{Name: "view", PrimaryGroup: "@readonly", Summary: "Read file contents, line ranges, or images."},
		{Name: "write", PrimaryGroup: "@edit", Summary: "Create or overwrite a file in the workspace."},
	}
	for i := range raw {
		raw[i].DefaultActive = slices.Contains(DefaultBaselineActiveTools, raw[i].Name)
	}
	return raw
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
