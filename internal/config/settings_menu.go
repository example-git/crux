package config

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
)

const SettingsVersion = 1

type SettingsDocument struct {
	Version  int               `json:"version"`
	Sections []SettingsSection `json:"sections"`
	Global   GlobalPreferences `json:"global"`
	Tools    SettingsTools     `json:"tools"`
}

// Only user preferences belong on this wire surface, never an entire Config.
type GlobalPreferences struct {
	RemoteRuntimeControls
	Storage                *StorageCleanupConfig `json:"storage_cleanup,omitempty"`
	ExecutionMode          string                `json:"execution_mode,omitempty"`
	DeliveryMode           string                `json:"delivery_mode,omitempty"`
	Notifications          string                `json:"notifications,omitempty"`
	Compact                bool                  `json:"compact_mode"`
	Adaptive               bool                  `json:"adaptive_theme"`
	ExcludeToolsFromSearch bool                  `json:"exclude_tools_from_search"`
}

func (p GlobalPreferences) Config() *Config {
	cfg := &Config{Options: &Options{Notifications: p.Notifications, ExecutionMode: p.ExecutionMode, StorageCleanup: p.Storage, TUI: &TUIOptions{DeliveryMode: p.DeliveryMode, CompactMode: p.Compact, AdaptiveTheme: p.Adaptive, ExcludeToolsFromSearch: p.ExcludeToolsFromSearch}}}
	p.applyToConfig(cfg)
	return cfg
}

type SettingsTools struct {
	Groups          []ToolGroupSpec `json:"groups"`
	Builtins        []ToolEntrySpec `json:"builtins"`
	DefaultBaseline []string        `json:"default_baseline"`
	MCPServers      []string        `json:"mcp_servers"`
}

type SettingsSection struct {
	Category string          `json:"category,omitempty"`
	Editor   string          `json:"editor,omitempty"`
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Options  []SettingOption `json:"options"`
}

type SettingOption struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Description string          `json:"description"`
	Type        string          `json:"type"`
	Owner       string          `json:"owner"`
	Value       json.RawMessage `json:"value"`
	Inherited   json.RawMessage `json:"inherited_value"`
	Overridden  bool            `json:"overridden"`
	Editable    bool            `json:"editable"`
}

func settingsSections() []SettingsSection {
	option := func(key, label, description, kind string) SettingOption {
		return SettingOption{Key: key, Label: label, Description: description, Type: kind, Owner: "client", Editable: true}
	}
	field := func(key, label, kind string) SettingOption {
		return SettingOption{Key: key, Label: label, Type: kind, Owner: "server", Editable: true}
	}
	return []SettingsSection{
		{ID: "index", Title: "Codebase Index", Editor: "codebase-index", Options: []SettingOption{
			field("enabled", "Enabled", "boolean"), field("database_path", "Database", "path"),
			field("store_directory", "Store", "path"), field("include_paths", "Include", "paths"), field("exclude_paths", "Exclude", "paths"),
			field("save", "Save settings", "action"), field("reindex", "Index now / retry", "action"), field("refresh", "Check index status", "action"),
		}},
		{ID: "tools", Category: "Tools & Permissions", Title: "Tools", Editor: "tool-policy", Options: []SettingOption{
			option("options.enabled_tools", "Enabled tools", "Restrict available tools to these names or patterns.", "list"),
			option("options.blocked_tools", "Blocked tools", "Exclude matching tools even when enabled.", "list"),
			option("options.default_active_tools", "Initially active tools", "Tool names and groups available at startup.", "list"),
		}},
		{ID: "permissions", Category: "Tools & Permissions", Title: "Permissions", Options: []SettingOption{
			option("permissions.allowed_tools", "Preapproved tools", "Allow matching tools without prompting.", "list"),
			option("permissions.allowed_commands", "Unblocked commands", "Commands removed from the built-in blocklist.", "list"),
			option("permissions.safe_commands", "Safe commands", "Additional safe command prefixes.", "list"),
			option("permissions.blocked_commands", "Blocked commands", "Command names blocked by policy.", "list"),
			option("permissions.disable_command_blocklist", "Disable command blocklist", "Bypass the command blocklist in this workspace.", "boolean"),
			option("permissions.allow_metadata_fetch", "Allow metadata fetch", "Allow access to cloud instance metadata addresses.", "boolean"),
		}},
	}
}

func settingsCatalog(cfg *Config, remote bool) SettingsDocument {
	doc := SettingsDocument{Version: SettingsVersion, Sections: settingsSections(), Tools: SettingsTools{
		Groups: ToolGroupSpecs(), Builtins: BuiltinToolSpecs(), DefaultBaseline: slices.Clone(DefaultBaselineActiveTools),
	}}
	if cfg != nil {
		doc.Tools.MCPServers = slices.Sorted(maps.Keys(cfg.MCP))
	}
	doc.Sections = append(doc.Sections, SettingsSection{ID: "privacy", Title: "Path Privacy", Editor: "session-privacy", Options: []SettingOption{
		{Key: "session_privacy", Owner: "server", Type: "action", Label: "Path translation and image censoring", Editable: true},
	}})
	if remote {
		return doc
	}
	doc.Sections = append(doc.Sections, SettingsSection{ID: "integrations", Title: "MCP Servers", Editor: "mcp", Options: []SettingOption{
		{Key: "manage", Owner: "server", Type: "action", Label: "Manage servers", Editable: true},
	}})
	return doc
}

// PreviewSettingsMenu builds the normal catalog without reading host preferences.
func PreviewSettingsMenu(cfg *Config) SettingsDocument {
	doc := settingsCatalog(cfg, false)
	for _, section := range doc.Sections {
		for i := range section.Options {
			o := &section.Options[i]
			if o.Owner == "client" {
				o.Value = o.read(nil)
				o.Inherited = o.Value
			}
		}
	}
	return doc
}

// SettingsMenu projects accepted layers without executing shell configuration again.
func (s *ConfigStore) SettingsMenu() (SettingsDocument, error) {
	cfg := s.Config()
	remote := s.RemoteAuthority() != nil
	doc := settingsCatalog(cfg, remote)
	if remote {
		return doc, nil
	}
	if cfg == nil || cfg.authenticationBasis == nil || !cfg.authenticationBasis.valid {
		return SettingsDocument{}, errors.New("settings provenance unavailable")
	}
	basis := cfg.authenticationBasis
	var globals, inherited [][]byte
	var workspace []byte
	for _, path := range basis.order {
		layer := basis.sources[path].evaluated
		if len(layer) == 0 {
			continue
		}
		switch basis.roles[path] {
		case "user", "system":
			globals = append(globals, layer)
		case "workspace":
			workspace = layer
			continue
		case "project":
		default:
			return SettingsDocument{}, errors.New("unknown settings source")
		}
		inherited = append(inherited, layer)
	}
	global, err := loadFromBytes(globals)
	if err != nil {
		return SettingsDocument{}, err
	}
	base, err := loadFromBytes(inherited)
	if err != nil {
		return SettingsDocument{}, err
	}
	doc.Global.RemoteRuntimeControls = remoteControlsFromConfig(global)
	doc.Global.MaxConcurrentSubagents, err = s.SubagentLimit()
	if err != nil {
		return SettingsDocument{}, err
	}
	if o := global.Options; o != nil {
		doc.Global.Storage = o.StorageCleanup
		doc.Global.ExecutionMode = o.ExecutionMode
		doc.Global.Notifications = o.Notifications
		if o.TUI != nil {
			doc.Global.DeliveryMode, doc.Global.Compact, doc.Global.Adaptive = o.TUI.DeliveryMode, o.TUI.CompactMode, o.TUI.AdaptiveTheme
			doc.Global.ExcludeToolsFromSearch = o.TUI.ExcludeToolsFromSearch
		}
	}
	current, err := json.Marshal(remoteControlsFromConfig(cfg))
	if err != nil {
		return SettingsDocument{}, err
	}
	defaults, err := json.Marshal(remoteControlsFromConfig(base))
	if err != nil {
		return SettingsDocument{}, err
	}
	for _, section := range doc.Sections {
		for i := range section.Options {
			o := &section.Options[i]
			if o.Owner == "server" {
				continue
			}
			o.Overridden = gjson.GetBytes(workspace, o.Key).Exists()
			o.Value = o.read(current)
			o.Inherited = o.read(defaults)
			if !o.Overridden {
				o.Inherited = o.Value
			}
		}
	}
	return doc, nil
}

func (o SettingOption) read(data []byte) json.RawMessage {
	v := gjson.GetBytes(data, strings.TrimPrefix(o.Key, "options."))
	if v.Exists() {
		return json.RawMessage(v.Raw)
	}
	switch o.Type {
	case "boolean":
		return json.RawMessage(`false`)
	case "list":
		return json.RawMessage(`[]`)
	default:
		return json.RawMessage(`""`)
	}
}

// BindClientSettings keeps server ordering and availability but never accepts
// a server-defined label, type or value for a local permission change.
func (d *SettingsDocument) BindClientSettings(local SettingsDocument) error {
	d.Global = local.Global
	trusted := map[string]SettingOption{}
	for _, section := range local.Sections {
		for _, o := range section.Options {
			trusted[o.Key] = o
		}
	}
	for _, section := range d.Sections {
		for i := range section.Options {
			o := &section.Options[i]
			if o.Owner == "client" || ClientRuntimeSetting(o.Key) {
				known, ok := trusted[o.Key]
				if !ok || !ClientRuntimeSetting(o.Key) {
					o.Editable = false
					continue
				}
				if o.Owner != known.Owner || o.Type != known.Type {
					known.Editable = false
				}
				known.Editable = known.Editable && o.Editable
				*o = known
			} else if known, ok := trusted[o.Key]; ok && (section.Editor == "codebase-index" && o.Key != "session_privacy" || section.Editor == "session-privacy" && o.Key == "session_privacy") && o.Owner == "server" && known.Type == o.Type && o.Key != "manage" {
				known.Editable = known.Editable && o.Editable
				*o = known
			} else {
				o.Editable = false
			}
		}
	}
	return nil
}
