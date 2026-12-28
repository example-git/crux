package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/example-git/crux/internal/env"
	"github.com/stretchr/testify/require"
)

func TestResetGlobalUserConfigNoOpWhenMissing(t *testing.T) {
	homeDir := t.TempDir()
	environment := env.NewFromMap(map[string]string{
		"HOME": homeDir,
	})

	res, err := ResetGlobalUserConfigFromEnvironment(environment, time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Empty(t, res.BackupDir)
	require.Empty(t, res.FilesReset)

	_, statErr := os.Stat(filepath.Join(homeDir, ".ai-cli", "backups"))
	require.True(t, os.IsNotExist(statErr))
}

func TestResetGlobalUserConfigBacksUpAllDistinctFilesAndRemovesOriginals(t *testing.T) {
	homeDir := t.TempDir()
	dataDir := filepath.Join(homeDir, "data", "crux")
	cfgDir := filepath.Join(homeDir, "cfg", "crux")
	require.NoError(t, os.MkdirAll(dataDir, 0o700))
	require.NoError(t, os.MkdirAll(cfgDir, 0o700))

	dataJSON := filepath.Join(dataDir, "crux.json")
	dataRC := filepath.Join(dataDir, "cruxrc")
	cfgJSON := filepath.Join(cfgDir, "crux.json")
	cfgRC := filepath.Join(cfgDir, "cruxrc")

	require.NoError(t, os.WriteFile(dataJSON, []byte(`{"from":"data-json"}`), 0o600))
	require.NoError(t, os.WriteFile(dataRC, []byte(`# data-rc`), 0o600))
	require.NoError(t, os.WriteFile(cfgJSON, []byte(`{"from":"global-json"}`), 0o600))
	require.NoError(t, os.WriteFile(cfgRC, []byte(`# global-rc`), 0o600))

	environment := env.NewFromMap(map[string]string{
		"HOME":               homeDir,
		"CRUX_GLOBAL_DATA":   dataDir,
		"CRUX_GLOBAL_CONFIG": cfgDir,
	})
	ts := time.Date(2026, 12, 27, 12, 34, 56, 0, time.UTC)

	res, err := ResetGlobalUserConfigFromEnvironment(environment, ts)
	require.NoError(t, err)
	require.Equal(t, []string{dataJSON, dataRC, cfgJSON, cfgRC}, res.FilesReset)
	require.Equal(t, filepath.Join(homeDir, ".ai-cli", "backups", "config-20261227-123456"), res.BackupDir)

	// Originals removed.
	for _, path := range []string{dataJSON, dataRC, cfgJSON, cfgRC} {
		_, err := os.Stat(path)
		require.True(t, os.IsNotExist(err), "expected removed: %s", path)
	}

	// Distinct backups exist with 0600 mode and exact contents.
	expected := map[string]string{
		"data-crux.json":   `{"from":"data-json"}`,
		"data-cruxrc":      `# data-rc`,
		"global-crux.json": `{"from":"global-json"}`,
		"global-cruxrc":    `# global-rc`,
	}
	for name, want := range expected {
		p := filepath.Join(res.BackupDir, name)
		info, err := os.Stat(p)
		require.NoError(t, err)
		if runtime.GOOS == "windows" {
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm()&0o600)
		} else {
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
		got, err := os.ReadFile(p)
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
}
