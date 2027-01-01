package server

import (
	"context"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/stats"
	"github.com/example-git/crux/internal/storagecleanup"
)

type toolCatalogResponse struct {
	Groups          []config.ToolGroupSpec  `json:"groups"`
	Builtins        []config.ToolEntrySpec  `json:"builtins"`
	DefaultBaseline []string                `json:"default_baseline"`
	MCPServers      []string                `json:"mcp_servers"`
	WorkspacePolicy config.ScopedToolPolicy `json:"workspace_policy"`
	GlobalPolicy    config.ScopedToolPolicy `json:"global_policy"`
}

func (c *controllerV1) handleGetWorkspaceToolCatalog(w http.ResponseWriter, r *http.Request) {
	cfg, err := c.backend.GetWorkspaceConfig(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	dataDir := ""
	var mcpServers []string
	if cfg != nil {
		if cfg.Options != nil {
			dataDir = cfg.Options.DataDirectory
		}
		for name := range cfg.MCP {
			mcpServers = append(mcpServers, name)
		}
		slices.Sort(mcpServers)
	}
	jsonEncode(w, toolCatalogResponse{
		Groups:          config.ToolGroupSpecs(),
		Builtins:        config.BuiltinToolSpecs(),
		DefaultBaseline: slices.Clone(config.DefaultBaselineActiveTools),
		MCPServers:      mcpServers,
		WorkspacePolicy: config.ReadScopedToolPolicy(config.ScopeWorkspace, dataDir),
		GlobalPolicy:    config.ReadScopedToolPolicy(config.ScopeGlobal, dataDir),
	})
}

type storageStatusResponse struct {
	Report storagecleanup.UsageReport `json:"report"`
	Config struct {
		Enabled                  bool `json:"enabled"`
		MaxTotalSizeMB           int  `json:"max_total_size_mb"`
		TaskRetentionDays        int  `json:"task_retention_days"`
		TrafficRetentionDays     int  `json:"traffic_retention_days"`
		SnapshotRetentionDays    int  `json:"snapshot_retention_days"`
		LogRetentionDays         int  `json:"log_retention_days"`
		ArchivedSessionPruneDays int  `json:"archived_session_prune_days"`
	} `json:"config"`
}

func (c *controllerV1) workspaceStorageData(workspaceID string) (string, *config.StorageCleanupConfig, error) {
	cfg, err := c.backend.GetWorkspaceConfig(workspaceID)
	if err != nil {
		return "", nil, err
	}
	if cfg == nil || cfg.Options == nil {
		return "", nil, nil
	}
	return cfg.Options.DataDirectory, cfg.Options.StorageCleanup, nil
}

func (c *controllerV1) handleGetWorkspaceStorage(w http.ResponseWriter, r *http.Request) {
	dataDir, cleanup, err := c.workspaceStorageData(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	var resp storageStatusResponse
	if r.URL.Query().Get("config_only") != "1" {
		resp.Report, err = storagecleanup.Inspect(config.CentralizedWorkspacesDir(), dataDir)
		if err != nil {
			c.handleError(w, r, err)
			return
		}
	}
	resp.Config.Enabled = cleanup.IsEnabled()
	resp.Config.MaxTotalSizeMB = cleanup.EffectiveMaxTotalSizeMB()
	resp.Config.TaskRetentionDays = cleanup.EffectiveTaskRetentionDays()
	resp.Config.TrafficRetentionDays = cleanup.EffectiveTrafficRetentionDays()
	resp.Config.SnapshotRetentionDays = cleanup.EffectiveSnapshotRetentionDays()
	resp.Config.LogRetentionDays = cleanup.EffectiveLogRetentionDays()
	resp.Config.ArchivedSessionPruneDays = cleanup.EffectiveArchivedSessionPruneDays()
	jsonEncode(w, resp)
}

func (c *controllerV1) handlePostWorkspaceStorageCleanup(w http.ResponseWriter, r *http.Request) {
	dataDir, cleanup, err := c.workspaceStorageData(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	root := config.CentralizedWorkspacesDir()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := storagecleanup.Run(ctx, root, dataDir, cleanup, os.Getpid())
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	report, _ := storagecleanup.Inspect(root, dataDir)
	jsonEncode(w, map[string]any{
		"result": res,
		"report": report,
	})
}

func (c *controllerV1) handleGetWorkspaceStats(w http.ResponseWriter, r *http.Request) {
	dataDir, _, err := c.workspaceStorageData(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	root := config.CentralizedWorkspacesDir()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var data *stats.Stats
	if r.URL.Query().Get("scope") == "all" {
		data, err = stats.CollectAll(ctx, root, dataDir)
	} else {
		data, err = stats.CollectFromDataDir(ctx, dataDir)
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, data)
}
