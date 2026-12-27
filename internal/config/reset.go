package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/example-git/crux/internal/env"
)

// UserConfigResetResult reports the backup location and original paths removed
// when resetting global user configuration files to defaults.
type UserConfigResetResult struct {
	BackupDir  string
	FilesReset []string
}

type configResetTarget struct {
	path       string
	backupName string
}

// ResetGlobalUserConfig backs up existing global user configuration files
// (crux.json and cruxrc in both the global data and config directories) and
// removes the originals so Crux falls back to defaults.
func ResetGlobalUserConfig() (UserConfigResetResult, error) {
	return ResetGlobalUserConfigFromEnvironment(env.New(), time.Now())
}

// ResetGlobalUserConfigFromEnvironment performs [ResetGlobalUserConfig] using
// the provided environment and timestamp.
func ResetGlobalUserConfigFromEnvironment(environment env.Env, now time.Time) (UserConfigResetResult, error) {
	if environment == nil {
		environment = env.New()
	}
	dataJSON := globalConfigDataFromEnvironment(appName, environment)
	cfgJSON := globalConfigFromEnvironment(environment)
	candidates := []configResetTarget{
		{path: dataJSON, backupName: "data-" + appName + ".json"},
		{path: shellConfigSibling(dataJSON), backupName: "data-" + appName + "rc"},
		{path: cfgJSON, backupName: "global-" + appName + ".json"},
		{path: shellConfigSibling(cfgJSON), backupName: "global-" + appName + "rc"},
	}

	type existingFile struct {
		target  configResetTarget
		content []byte
	}
	seen := make(map[string]struct{}, len(candidates))
	existing := make([]existingFile, 0, len(candidates))
	for _, target := range candidates {
		cleaned := filepath.Clean(target.path)
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		content, err := os.ReadFile(cleaned)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return UserConfigResetResult{}, fmt.Errorf("read config file %s: %w", cleaned, err)
		}
		existing = append(existing, existingFile{
			target:  configResetTarget{path: cleaned, backupName: target.backupName},
			content: content,
		})
	}
	if len(existing) == 0 {
		return UserConfigResetResult{}, nil
	}

	backupsRoot := filepath.Join(configHomeFromEnvironment(environment), "backups")
	if err := os.MkdirAll(backupsRoot, 0o700); err != nil {
		return UserConfigResetResult{}, fmt.Errorf("create backup root %s: %w", backupsRoot, err)
	}
	baseName := "config-" + now.UTC().Format("20060102-150405")
	backupDir := ""
	for suffix := 0; ; suffix++ {
		name := baseName
		if suffix > 0 {
			name = fmt.Sprintf("%s-%d", baseName, suffix)
		}
		candidate := filepath.Join(backupsRoot, name)
		err := os.Mkdir(candidate, 0o700)
		if err == nil {
			backupDir = candidate
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return UserConfigResetResult{}, fmt.Errorf("create backup directory %s: %w", candidate, err)
		}
	}

	// Write all backups before removing any live config file.
	for _, item := range existing {
		backupPath := filepath.Join(backupDir, item.target.backupName)
		if err := AtomicWriteFile(backupPath, item.content, 0o600); err != nil {
			return UserConfigResetResult{}, fmt.Errorf("back up %s to %s: %w", item.target.path, backupPath, err)
		}
	}

	filesReset := make([]string, 0, len(existing))
	for _, item := range existing {
		if err := os.Remove(item.target.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return UserConfigResetResult{BackupDir: backupDir, FilesReset: filesReset}, fmt.Errorf("remove config file %s: %w", item.target.path, err)
		}
		filesReset = append(filesReset, item.target.path)
	}
	return UserConfigResetResult{
		BackupDir:  backupDir,
		FilesReset: filesReset,
	}, nil
}
