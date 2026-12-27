// Package storagecleanup inspects disk usage and runs configurable automatic
// cleanup across Crux's centralized workspace storage (task outputs/metadata,
// network traffic DBs, file rewind snapshots, logs, and optional archived
// session pruning).
package storagecleanup

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/fsext"
)

// UsageReport summarizes disk space consumed across centralized workspaces and
// the active workspace data directory.
type UsageReport struct {
	WorkspacesRoot     string
	CurrentDataDir     string
	UserConfigPath     string
	WorkspaceCount     int
	ConversationsBytes int64
	TasksBytes         int64
	SnapshotsBytes     int64
	TrafficBytes       int64
	LogsBytes          int64
	OtherBytes         int64
	TotalBytes         int64
}

// DisposableBytes returns the byte total of non-conversation artifacts subject
// to automatic cleanup and size-cap eviction.
func (r UsageReport) DisposableBytes() int64 {
	return r.TasksBytes + r.SnapshotsBytes + r.TrafficBytes + r.LogsBytes
}

// Result reports what a cleanup pass removed.
type Result struct {
	FilesRemoved    int
	BytesFreed      int64
	SessionsPruned  int
	WorkspacesCheck int
}

type artifactCategory int

const (
	catOther artifactCategory = iota
	catConversations
	catTasks
	catSnapshots
	catTraffic
	catLogs
)

type disposableFile struct {
	path     string
	size     int64
	modTime  time.Time
	category artifactCategory
}

// Inspect computes disk usage across workspacesRoot and currentDataDir.
func Inspect(workspacesRoot, currentDataDir string) (UsageReport, error) {
	report := UsageReport{
		WorkspacesRoot: workspacesRoot,
		CurrentDataDir: currentDataDir,
		UserConfigPath: config.GlobalConfigData(),
	}
	dirs := collectWorkspaceDirs(workspacesRoot, currentDataDir)
	report.WorkspaceCount = len(dirs)

	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return nil
			}
			sz := info.Size()
			report.TotalBytes += sz
			switch classifyFile(dir, path) {
			case catConversations:
				report.ConversationsBytes += sz
			case catTasks:
				report.TasksBytes += sz
			case catSnapshots:
				report.SnapshotsBytes += sz
			case catTraffic:
				report.TrafficBytes += sz
			case catLogs:
				report.LogsBytes += sz
			default:
				report.OtherBytes += sz
			}
			return nil
		})
	}
	return report, nil
}

// Run executes age-based pruning, size-cap LRU eviction, and optional archived
// session pruning across workspacesRoot and currentDataDir.
//
// Active conversation databases (crux.db*) are never deleted by file eviction.
// Traffic DBs owned by activePID (crux-<pid>-*) are skipped.
func Run(ctx context.Context, workspacesRoot, currentDataDir string, cfg *config.StorageCleanupConfig, activePID int) (Result, error) {
	var res Result
	dirs := collectWorkspaceDirs(workspacesRoot, currentDataDir)
	res.WorkspacesCheck = len(dirs)
	now := time.Now()

	taskDays := cfg.EffectiveTaskRetentionDays()
	trafficDays := cfg.EffectiveTrafficRetentionDays()
	snapshotDays := cfg.EffectiveSnapshotRetentionDays()
	logDays := cfg.EffectiveLogRetentionDays()
	maxSizeBytes := int64(cfg.EffectiveMaxTotalSizeMB()) * 1024 * 1024
	archivedDays := cfg.EffectiveArchivedSessionPruneDays()

	activeTrafficPrefix := ""
	if activePID > 0 {
		activeTrafficPrefix = fmt.Sprintf("crux-%d-", activePID)
	}

	var remaining []disposableFile
	var remainingBytes int64

	for _, dir := range dirs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			cat := classifyFile(dir, path)
			if cat != catTasks && cat != catTraffic && cat != catSnapshots && cat != catLogs {
				return nil
			}
			base := filepath.Base(path)
			if cat == catTraffic && activeTrafficPrefix != "" && strings.HasPrefix(base, activeTrafficPrefix) {
				return nil
			}
			if cat == catLogs && base == "crux.log" {
				// Don't delete the active log file while a server may have it open.
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return nil
			}
			ageDays := retentionDaysFor(cat, taskDays, trafficDays, snapshotDays, logDays)
			if ageDays > 0 && now.Sub(info.ModTime()) > time.Duration(ageDays)*24*time.Hour {
				if os.Remove(path) == nil {
					res.FilesRemoved++
					res.BytesFreed += info.Size()
				}
				return nil
			}
			remaining = append(remaining, disposableFile{
				path:     path,
				size:     info.Size(),
				modTime:  info.ModTime(),
				category: cat,
			})
			remainingBytes += info.Size()
			return nil
		})
	}

	// Phase 2: soft size-cap LRU eviction (oldest disposable files first).
	if maxSizeBytes > 0 && remainingBytes > maxSizeBytes {
		sort.Slice(remaining, func(i, j int) bool {
			return remaining[i].modTime.Before(remaining[j].modTime)
		})
		for _, f := range remaining {
			if remainingBytes <= maxSizeBytes {
				break
			}
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if os.Remove(f.path) == nil {
				res.FilesRemoved++
				res.BytesFreed += f.size
				remainingBytes -= f.size
			}
		}
	}

	// Remove empty artifact subdirectories best-effort.
	for _, dir := range dirs {
		for _, sub := range []string{"tasks/output", "tasks/metadata", "file-snapshots", "traffic"} {
			pruneEmptySubdirs(filepath.Join(dir, sub))
		}
	}

	// Phase 3: optional archived session pruning (explicit opt-in only).
	if archivedDays > 0 {
		cutoff := now.Add(-time.Duration(archivedDays) * 24 * time.Hour).Unix()
		for _, dir := range dirs {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			dbPath := filepath.Join(dir, "crux.db")
			if _, err := os.Stat(dbPath); err != nil {
				continue
			}
			n, err := pruneArchivedSessions(ctx, dir, cutoff)
			if err == nil {
				res.SessionsPruned += n
			}
		}
	}

	return res, nil
}

func retentionDaysFor(cat artifactCategory, taskDays, trafficDays, snapshotDays, logDays int) int {
	switch cat {
	case catTasks:
		return taskDays
	case catTraffic:
		return trafficDays
	case catSnapshots:
		return snapshotDays
	case catLogs:
		return logDays
	default:
		return 0
	}
}

func pruneArchivedSessions(ctx context.Context, dataDir string, cutoffUnix int64) (int, error) {
	conn, err := db.Connect(ctx, dataDir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.ReleaseConnection(conn) }()

	res, err := conn.ExecContext(ctx,
		`DELETE FROM sessions WHERE archived = 1 AND updated_at < ?`, cutoffUnix)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		_ = db.Reclaim(ctx, conn)
	}
	return int(n), nil
}

func collectWorkspaceDirs(workspacesRoot, currentDataDir string) []string {
	seen := make(map[string]struct{})
	var dirs []string
	add := func(dir string) {
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		if canonical, err := fsext.CanonicalPath(clean); err == nil && canonical != "" {
			clean = canonical
		}
		if _, ok := seen[clean]; ok {
			return
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return
		}
		seen[clean] = struct{}{}
		dirs = append(dirs, clean)
	}

	add(currentDataDir)
	if workspacesRoot != "" {
		entries, err := os.ReadDir(workspacesRoot)
		if err == nil {
			for _, e := range entries {
				if e.IsDir() {
					add(filepath.Join(workspacesRoot, e.Name()))
				}
			}
		}
	}
	slices.Sort(dirs)
	return dirs
}

func classifyFile(root, path string) artifactCategory {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return catOther
	}
	rel = filepath.ToSlash(rel)
	base := filepath.Base(rel)
	switch {
	case base == "crux.db" || strings.HasPrefix(base, "crux.db-"):
		return catConversations
	case strings.HasPrefix(rel, "tasks/"):
		return catTasks
	case strings.HasPrefix(rel, "file-snapshots/"):
		return catSnapshots
	case strings.HasPrefix(rel, "traffic/"):
		return catTraffic
	case strings.HasPrefix(rel, "logs/") || strings.HasSuffix(base, ".log"):
		return catLogs
	default:
		return catOther
	}
}

func pruneEmptySubdirs(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() && path != root {
			dirs = append(dirs, path)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		entries, err := os.ReadDir(dirs[i])
		if err == nil && len(entries) == 0 {
			_ = os.Remove(dirs[i])
		}
	}
}
