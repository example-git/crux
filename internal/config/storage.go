package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/fsext"
)

// StorageCleanupConfig controls automatic pruning of disposable workspace
// storage (task outputs/metadata, traffic DBs, file snapshots, and logs) under
// the centralized user data directory.
type StorageCleanupConfig struct {
	Enabled                  *bool `json:"enabled,omitempty" jsonschema:"description=Enable automatic background cleanup of old task outputs, traffic DBs, snapshots, and logs,default=true"`
	MaxTotalSizeMB           *int  `json:"max_total_size_mb,omitempty" jsonschema:"description=Soft size cap in MiB for disposable workspace files (tasks, snapshots, traffic, logs); oldest files are evicted first when exceeded (0 disables size cap),minimum=0,default=1024"`
	TaskRetentionDays        *int  `json:"task_retention_days,omitempty" jsonschema:"description=Delete completed task outputs and metadata older than this many days (0 disables age pruning),minimum=0,default=7"`
	TrafficRetentionDays     *int  `json:"traffic_retention_days,omitempty" jsonschema:"description=Delete network traffic SQLite databases older than this many days (0 disables age pruning),minimum=0,default=7"`
	SnapshotRetentionDays    *int  `json:"snapshot_retention_days,omitempty" jsonschema:"description=Delete file rewind snapshots older than this many days (0 disables age pruning),minimum=0,default=14"`
	LogRetentionDays         *int  `json:"log_retention_days,omitempty" jsonschema:"description=Delete old log files older than this many days (0 disables age pruning),minimum=0,default=14"`
	ArchivedSessionPruneDays *int  `json:"archived_session_prune_days,omitempty" jsonschema:"description=Optional: permanently delete archived conversations older than this many days (0 keeps all conversations indefinitely),minimum=0,default=0"`
}

const (
	DefaultCleanupMaxTotalSizeMB           = 1024
	DefaultCleanupTaskRetentionDays        = 7
	DefaultCleanupTrafficRetentionDays     = 7
	DefaultCleanupSnapshotRetentionDays    = 14
	DefaultCleanupLogRetentionDays         = 14
	DefaultCleanupArchivedSessionPruneDays = 0
)

func (c *StorageCleanupConfig) IsEnabled() bool {
	if c == nil || c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

func (c *StorageCleanupConfig) EffectiveMaxTotalSizeMB() int {
	if c == nil || c.MaxTotalSizeMB == nil {
		return DefaultCleanupMaxTotalSizeMB
	}
	return max(0, *c.MaxTotalSizeMB)
}

func (c *StorageCleanupConfig) EffectiveTaskRetentionDays() int {
	if c == nil || c.TaskRetentionDays == nil {
		return DefaultCleanupTaskRetentionDays
	}
	return max(0, *c.TaskRetentionDays)
}

func (c *StorageCleanupConfig) EffectiveTrafficRetentionDays() int {
	if c == nil || c.TrafficRetentionDays == nil {
		return DefaultCleanupTrafficRetentionDays
	}
	return max(0, *c.TrafficRetentionDays)
}

func (c *StorageCleanupConfig) EffectiveSnapshotRetentionDays() int {
	if c == nil || c.SnapshotRetentionDays == nil {
		return DefaultCleanupSnapshotRetentionDays
	}
	return max(0, *c.SnapshotRetentionDays)
}

func (c *StorageCleanupConfig) EffectiveLogRetentionDays() int {
	if c == nil || c.LogRetentionDays == nil {
		return DefaultCleanupLogRetentionDays
	}
	return max(0, *c.LogRetentionDays)
}

func (c *StorageCleanupConfig) EffectiveArchivedSessionPruneDays() int {
	if c == nil || c.ArchivedSessionPruneDays == nil {
		return DefaultCleanupArchivedSessionPruneDays
	}
	return max(0, *c.ArchivedSessionPruneDays)
}

// CentralizedWorkspacesDir returns the root directory where Crux centralizes
// per-project conversation databases, task files, snapshots, and logs under
// the user-level data directory (e.g. ~/.ai-cli/data/crux/workspaces).
func CentralizedWorkspacesDir() string {
	return centralizedWorkspacesDirFromEnvironment(env.New())
}

// CentralizedWorkspacesDir returns the workspaces root directory resolved from
// this snapshot's captured environment rather than the process environment.
func (s RuntimeSnapshot) CentralizedWorkspacesDir() string {
	if s.environment != nil {
		return centralizedWorkspacesDirFromEnvironment(s.environment)
	}
	return CentralizedWorkspacesDir()
}

func centralizedWorkspacesDirFromEnvironment(environment env.Env) string {
	return filepath.Join(globalWorkspaceDirFromEnvironment(environment), "workspaces")
}

// CentralizedProjectDataDir computes the deterministic user-level data
// directory for workingDir:
//
//	<GlobalWorkspaceDir>/workspaces/<slug>-<12-hex-sha256>
func CentralizedProjectDataDir(workingDir string) string {
	return centralizedProjectDataDirFromEnvironment(workingDir, env.New())
}

func centralizedProjectDataDirFromEnvironment(workingDir string, environment env.Env) string {
	root := centralizedWorkspacesDirFromEnvironment(environment)
	clean := filepath.Clean(workingDir)
	if canonical, err := fsext.CanonicalPath(clean); err == nil && canonical != "" {
		clean = canonical
	}
	label := filepath.Base(clean)
	if label == "" || label == "." || label == "/" {
		label = "workspace"
	}
	slug := slugify(label)
	digest := sha256.Sum256([]byte(clean))
	hash := hex.EncodeToString(digest[:])[:12]
	return filepath.Join(root, slug+"-"+hash)
}

// WorkspaceStorageMetadata records which project directory owns a centralized
// workspace storage folder.
type WorkspaceStorageMetadata struct {
	WorkingDir string `json:"working_dir"`
}

// WriteWorkspaceStorageMetadata writes workspace.json inside dataDir when
// dataDir is inside the centralized workspaces directory. Best-effort.
func WriteWorkspaceStorageMetadata(dataDir, workingDir string) {
	if dataDir == "" || workingDir == "" {
		return
	}
	metaPath := filepath.Join(dataDir, "workspace.json")
	if _, err := os.Stat(metaPath); err == nil {
		return
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return
	}
	payload, err := json.MarshalIndent(WorkspaceStorageMetadata{WorkingDir: workingDir}, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(metaPath, payload, 0o600)
}
