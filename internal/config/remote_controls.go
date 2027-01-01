package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
)

// RemoteRuntimeControls carries execution choices, without copying client
// filesystem paths, daemon settings or UI preferences onto the execution host.
type RemoteRuntimeControls struct {
	MaxConcurrentSubagents      int          `json:"max_concurrent_subagents,omitempty" jsonschema:"minimum=0"`
	DisableAutoSummarize        bool         `json:"disable_auto_summarize,omitempty"`
	SummarizationContextCap     int64        `json:"summarization_context_cap,omitempty"`
	SummarizationMaxTokens      int64        `json:"summarization_max_tokens,omitempty"`
	SummarizationFastMode       bool         `json:"summarization_fast_mode,omitempty"`
	CodexCompactionV2           bool         `json:"codex_compaction_v2,omitempty"`
	InstructionMode             string       `json:"instruction_mode,omitempty"`
	DisabledInstructionSections []string     `json:"disabled_instruction_sections,omitempty"`
	ResponseVerbosity           string       `json:"response_verbosity,omitempty"`
	AnalysisEffort              string       `json:"analysis_effort,omitempty"`
	NetworkTracing              bool         `json:"network_tracing,omitempty"`
	EnabledTools                []string     `json:"enabled_tools,omitempty"`
	BlockedTools                []string     `json:"blocked_tools,omitempty"`
	DefaultActiveTools          []string     `json:"default_active_tools,omitempty"`
	Permissions                 *Permissions `json:"permissions,omitempty"`
}

func cloneNonEmptyStringSlice(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return slices.Clone(values)
}

func clonePermissionsForControls(p *Permissions) *Permissions {
	if p == nil {
		return nil
	}
	out := &Permissions{
		AllowedTools:            cloneNonEmptyStringSlice(p.AllowedTools),
		DisableCommandBlocklist: clonePointer(p.DisableCommandBlocklist),
		AllowedCommands:         cloneNonEmptyStringSlice(p.AllowedCommands),
		BlockedCommands:         cloneNonEmptyStringSlice(p.BlockedCommands),
		SafeCommands:            cloneNonEmptyStringSlice(p.SafeCommands),
		AllowMetadataFetch:      clonePointer(p.AllowMetadataFetch),
	}
	if len(out.AllowedTools) == 0 &&
		out.DisableCommandBlocklist == nil &&
		len(out.AllowedCommands) == 0 &&
		len(out.BlockedCommands) == 0 &&
		len(out.SafeCommands) == 0 &&
		out.AllowMetadataFetch == nil {
		return nil
	}
	return out
}

func cloneStorageCleanup(s *StorageCleanupConfig) *StorageCleanupConfig {
	if s == nil {
		return nil
	}
	return &StorageCleanupConfig{
		Enabled:                  clonePointer(s.Enabled),
		MaxTotalSizeMB:           clonePointer(s.MaxTotalSizeMB),
		TaskRetentionDays:        clonePointer(s.TaskRetentionDays),
		TrafficRetentionDays:     clonePointer(s.TrafficRetentionDays),
		SnapshotRetentionDays:    clonePointer(s.SnapshotRetentionDays),
		LogRetentionDays:         clonePointer(s.LogRetentionDays),
		ArchivedSessionPruneDays: clonePointer(s.ArchivedSessionPruneDays),
	}
}

func remoteControlsFromOptions(options *Options) RemoteRuntimeControls {
	if options == nil {
		return RemoteRuntimeControls{}
	}
	return RemoteRuntimeControls{
		MaxConcurrentSubagents:      options.MaxConcurrentSubagents,
		DisableAutoSummarize:        options.DisableAutoSummarize,
		SummarizationContextCap:     options.SummarizationContextCap,
		SummarizationMaxTokens:      options.SummarizationMaxTokens,
		SummarizationFastMode:       options.SummarizationFastMode,
		CodexCompactionV2:           options.CodexCompactionV2,
		InstructionMode:             options.InstructionMode,
		DisabledInstructionSections: cloneNonEmptyStringSlice(options.DisabledInstructionSections),
		ResponseVerbosity:           options.ResponseVerbosity,
		AnalysisEffort:              options.AnalysisEffort,
		NetworkTracing:              options.NetworkTracing,
		EnabledTools:                cloneNonEmptyStringSlice(options.EnabledTools),
		BlockedTools:                cloneNonEmptyStringSlice(options.BlockedTools),
		DefaultActiveTools:          cloneNonEmptyStringSlice(options.DefaultActiveTools),
	}
}

func remoteControlsFromConfig(cfg *Config) RemoteRuntimeControls {
	if cfg == nil {
		return RemoteRuntimeControls{}
	}
	controls := remoteControlsFromOptions(cfg.Options)
	controls.Permissions = clonePermissionsForControls(cfg.Permissions)
	return controls
}

func (controls RemoteRuntimeControls) options() (*Options, error) {
	options := &Options{
		MaxConcurrentSubagents:      controls.MaxConcurrentSubagents,
		DisableAutoSummarize:        controls.DisableAutoSummarize,
		SummarizationContextCap:     controls.SummarizationContextCap,
		SummarizationMaxTokens:      controls.SummarizationMaxTokens,
		SummarizationFastMode:       controls.SummarizationFastMode,
		CodexCompactionV2:           controls.CodexCompactionV2,
		InstructionMode:             controls.InstructionMode,
		DisabledInstructionSections: cloneNonEmptyStringSlice(controls.DisabledInstructionSections),
		ResponseVerbosity:           controls.ResponseVerbosity,
		AnalysisEffort:              controls.AnalysisEffort,
		NetworkTracing:              controls.NetworkTracing,
		EnabledTools:                cloneNonEmptyStringSlice(controls.EnabledTools),
		BlockedTools:                cloneNonEmptyStringSlice(controls.BlockedTools),
		DefaultActiveTools:          cloneNonEmptyStringSlice(controls.DefaultActiveTools),
	}
	if err := options.validatePromptOptions(); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"", "all", "project", "native"}, controls.InstructionMode) {
		return nil, errors.New("client instruction_mode must be all, project, or native")
	}
	return options, nil
}

func (controls RemoteRuntimeControls) permissions() *Permissions {
	return clonePermissionsForControls(controls.Permissions)
}

func (controls RemoteRuntimeControls) apply(options *Options) {
	options.MaxConcurrentSubagents = controls.MaxConcurrentSubagents
	options.DisableAutoSummarize = controls.DisableAutoSummarize
	options.SummarizationContextCap = controls.SummarizationContextCap
	options.SummarizationMaxTokens = controls.SummarizationMaxTokens
	options.SummarizationFastMode = controls.SummarizationFastMode
	options.CodexCompactionV2 = controls.CodexCompactionV2
	options.InstructionMode = controls.InstructionMode
	options.DisabledInstructionSections = cloneNonEmptyStringSlice(controls.DisabledInstructionSections)
	options.ResponseVerbosity = controls.ResponseVerbosity
	options.AnalysisEffort = controls.AnalysisEffort
	options.NetworkTracing = controls.NetworkTracing
	options.EnabledTools = cloneNonEmptyStringSlice(controls.EnabledTools)
	options.BlockedTools = cloneNonEmptyStringSlice(controls.BlockedTools)
	options.DefaultActiveTools = cloneNonEmptyStringSlice(controls.DefaultActiveTools)
}

func (controls RemoteRuntimeControls) applyToConfig(cfg *Config) {
	if cfg == nil {
		return
	}
	if cfg.Options == nil {
		cfg.Options = &Options{}
	}
	controls.apply(cfg.Options)
	cfg.Permissions = controls.permissions()
}

// ClientRuntimeSetting identifies fields whose effects are transported to
// the receiver, or are presentation preferences read from the client view.
func ClientRuntimeSetting(key string) bool {
	if ClientPresentationSetting(key) {
		return true
	}
	switch key {
	case "options.max_concurrent_subagents", "options.disable_auto_summarize", "options.summarization_context_cap", "options.summarization_max_tokens", "options.summarization_fast_mode", "options.codex_compaction_v2", "memories.consolidation_model",
		"options.instruction_mode", "options.disabled_instruction_sections", "options.response_verbosity", "options.analysis_effort",
		"options.network_tracing", "options.enabled_tools", "options.blocked_tools", "options.default_active_tools",
		"permissions.allowed_tools", "permissions.disable_command_blocklist", "permissions.allow_metadata_fetch",
		"permissions.allowed_commands", "permissions.safe_commands", "permissions.blocked_commands":
		return true
	default:
		return false
	}
}

func ClientPresentationSetting(key string) bool {
	switch key {
	case "options.tui.compact_mode", "options.tui.transparent", "options.tui.delivery_mode", "options.tui.adaptive_theme", "options.tui.exclude_tools_from_search",
		"options.notifications", "options.progress",
		"options.execution_mode", "options.default_connection",
		"options.storage_cleanup.enabled", "options.storage_cleanup.max_total_size_mb",
		"options.storage_cleanup.task_retention_days", "options.storage_cleanup.traffic_retention_days",
		"options.storage_cleanup.snapshot_retention_days", "options.storage_cleanup.log_retention_days",
		"options.storage_cleanup.archived_session_prune_days":
		return true
	default:
		return false
	}
}

// WithClientPresentation copies local display choices without exposing local
// provider/model changes that have not been accepted by the receiver.
func (c *Config) WithClientPresentation(local *Config) *Config {
	next := c.cloneForWrite()
	if local == nil || local.Options == nil {
		return next
	}
	if next.Options == nil {
		next.Options = &Options{}
	}
	next.Options.TUI = clonePointer(local.Options.TUI)
	next.Options.Progress = clonePointer(local.Options.Progress)
	next.Options.Notifications = local.Options.Notifications
	next.Options.ExecutionMode = local.Options.ExecutionMode
	next.Options.DefaultConnection = local.Options.DefaultConnection
	next.Options.StorageCleanup = cloneStorageCleanup(local.Options.StorageCleanup)
	return next
}

// ValidateClientRuntimeSetting checks transported field types and values before
// the generic disk setter runs. UI preferences keep their existing validation.
func ValidateClientRuntimeSetting(key string, value any) error {
	if !ClientRuntimeSetting(key) {
		return errors.New("unsupported client runtime setting")
	}
	if ClientPresentationSetting(key) {
		switch key {
		case "options.execution_mode":
			mode, ok := value.(string)
			if !ok || !slices.Contains([]string{"", ExecutionModeInProcess, ExecutionModeLocalDaemon, ExecutionModeRemote}, mode) {
				return errors.New("invalid execution_mode setting")
			}
		case "options.default_connection":
			if _, ok := value.(string); !ok {
				return errors.New("invalid default_connection setting type")
			}
		case "options.tui.adaptive_theme", "options.tui.exclude_tools_from_search", "options.storage_cleanup.enabled":
			if _, ok := value.(bool); !ok {
				return errors.New("invalid boolean setting type")
			}
		case "options.storage_cleanup.max_total_size_mb",
			"options.storage_cleanup.task_retention_days",
			"options.storage_cleanup.traffic_retention_days",
			"options.storage_cleanup.snapshot_retention_days",
			"options.storage_cleanup.log_retention_days",
			"options.storage_cleanup.archived_session_prune_days":
			data, err := json.Marshal(value)
			if err != nil {
				return errors.New("invalid storage cleanup setting value")
			}
			var n int
			if err := json.Unmarshal(data, &n); err != nil || n < 0 {
				return errors.New("storage cleanup setting must be a non-negative integer")
			}
		}
		return nil
	}
	if key == "memories.consolidation_model" {
		if _, ok := value.(string); !ok {
			return errors.New("invalid client runtime setting type")
		}
		return nil
	}
	if strings.HasPrefix(key, "permissions.") {
		data, err := json.Marshal(map[string]any{strings.TrimPrefix(key, "permissions."): value})
		if err != nil {
			return errors.New("invalid client permissions setting value")
		}
		var perms Permissions
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&perms); err != nil || dec.Decode(new(any)) != io.EOF {
			return errors.New("invalid client permissions setting type")
		}
		return nil
	}
	data, err := json.Marshal(map[string]any{strings.TrimPrefix(key, "options."): value})
	if err != nil {
		return errors.New("invalid client runtime setting value")
	}
	var controls RemoteRuntimeControls
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&controls); err != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid client runtime setting type")
	}
	_, err = controls.options()
	return err
}
