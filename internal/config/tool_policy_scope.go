package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/tidwall/gjson"
)

// ScopedToolPolicy captures the raw tool policy lists stored in a single
// config scope file without merging across global/workspace layers.
type ScopedToolPolicy struct {
	EnabledTools       []string `json:"enabled_tools"`
	BlockedTools       []string `json:"blocked_tools"`
	DefaultActiveTools []string `json:"default_active_tools"`
	HasFile            bool     `json:"has_file"`
	Path               string   `json:"path,omitempty"`
}

// ReadScopedToolPolicy reads options.enabled_tools, options.blocked_tools, and
// options.default_active_tools directly from the backing JSON file for scope.
func ReadScopedToolPolicy(scope Scope, dataDir string) ScopedToolPolicy {
	var path string
	switch scope {
	case ScopeGlobal:
		path = GlobalConfigData()
	case ScopeWorkspace:
		if dataDir == "" {
			return ScopedToolPolicy{}
		}
		path = filepath.Join(dataDir, fmt.Sprintf("%s.json", appName))
	default:
		return ScopedToolPolicy{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ScopedToolPolicy{Path: path}
	}
	return ScopedToolPolicy{
		EnabledTools:       readGJSONStringSlice(data, "options.enabled_tools"),
		BlockedTools:       readGJSONStringSlice(data, "options.blocked_tools"),
		DefaultActiveTools: readGJSONStringSlice(data, "options.default_active_tools"),
		HasFile:            true,
		Path:               path,
	}
}

func readGJSONStringSlice(data []byte, path string) []string {
	res := gjson.GetBytes(data, path)
	if !res.Exists() || !res.IsArray() {
		return nil
	}
	var out []string
	for _, item := range res.Array() {
		if item.Type == gjson.String && item.String() != "" {
			out = append(out, item.String())
		}
	}
	return out
}
