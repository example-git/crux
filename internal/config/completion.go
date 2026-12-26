package config

import (
	"context"
	"os"
	"path/filepath"

	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/filepathext"
	"github.com/example-git/crux/internal/fsext"
)

func CompletionDataDirectory(ctx context.Context, workingDir, dataDir string) (string, error) {
	environment := snapshotEnvironment()
	if dataDir != "" {
		return resolveDataDirectoryFromEnvironment(workingDir, dataDir, "", environment), nil
	}
	cfg, _, err := loadFromConfigPathsWithOverrides(ctx, lookupConfigsFromEnvironment(workingDir, environment), nil, environment)
	if err != nil {
		return "", err
	}
	configured := ""
	if cfg.Options != nil {
		configured = cfg.Options.DataDirectory
	}
	return resolveDataDirectoryFromEnvironment(workingDir, "", configured, environment), nil
}

func resolveDataDirectory(workingDir, dataDir, configured string) string {
	return resolveDataDirectoryFromEnvironment(workingDir, dataDir, configured, env.New())
}

// resolveDataDirectoryFromEnvironment selects the workspace storage directory
// for conversation DBs, task files, snapshots, and logs.
//
// Precedence:
//  1. Explicit --data-dir flag (dataDir) or options.data_directory (configured).
//  2. Existing legacy in-repo .crux directory containing crux.db (so existing
//     conversations are never silently orphaned).
//  3. Centralized user-level workspace directory under
//     ~/.ai-cli/data/crux/workspaces/<slug>-<hash>.
func resolveDataDirectoryFromEnvironment(workingDir, dataDir, configured string, environment env.Env) string {
	if dataDir == "" {
		dataDir = configured
	}
	if dataDir != "" {
		return filepath.Clean(filepathext.SmartJoin(workingDir, dataDir))
	}
	if path, ok := fsext.LookupClosestBounded(workingDir, projectBoundary(workingDir), defaultDataDirectory); ok {
		if _, err := os.Stat(filepath.Join(path, appName+".db")); err == nil {
			return filepath.Clean(path)
		}
	}
	if workingDir == "" {
		return filepath.Clean(defaultDataDirectory)
	}
	return filepath.Clean(centralizedProjectDataDirFromEnvironment(workingDir, environment))
}
