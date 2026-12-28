package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrateLegacyProjectStorage(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	projectDir := filepath.Join(root, "my-project")
	legacyDir := filepath.Join(projectDir, defaultDataDirectory)
	centralDir := filepath.Join(root, "central", "my-project-1234567890ab")

	require.NoError(t, os.MkdirAll(filepath.Join(legacyDir, "tasks", "output"), 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(legacyDir, "file-snapshots"), 0o700))

	dbPayload := []byte("sqlite-fake-conversation-db-payload-0123456789")
	taskPayload := []byte("task stdout log line\n")
	snapPayload := []byte("snapshot bytes")
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "crux.db"), dbPayload, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "tasks", "output", "b123.log"), taskPayload, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "file-snapshots", "snap.json"), snapPayload, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "crux.db.lock"), []byte("lock"), 0o600))

	migrated, err := MigrateLegacyProjectStorage(projectDir, centralDir)
	require.NoError(t, err)
	require.True(t, migrated)

	// Project .crux directory must be removed after verified copy.
	_, err = os.Lstat(legacyDir)
	require.True(t, os.IsNotExist(err), "expected legacy .crux directory to be removed after migration")

	// All data files must exist intact in centralDir (and lock files skipped).
	gotDB, err := os.ReadFile(filepath.Join(centralDir, "crux.db"))
	require.NoError(t, err)
	require.Equal(t, dbPayload, gotDB)

	gotTask, err := os.ReadFile(filepath.Join(centralDir, "tasks", "output", "b123.log"))
	require.NoError(t, err)
	require.Equal(t, taskPayload, gotTask)

	gotSnap, err := os.ReadFile(filepath.Join(centralDir, "file-snapshots", "snap.json"))
	require.NoError(t, err)
	require.Equal(t, snapPayload, gotSnap)

	_, err = os.Stat(filepath.Join(centralDir, "crux.db.lock"))
	require.True(t, os.IsNotExist(err), "lock files should not be copied")

	metaBytes, err := os.ReadFile(filepath.Join(centralDir, "workspace.json"))
	require.NoError(t, err)
	var meta WorkspaceStorageMetadata
	require.NoError(t, json.Unmarshal(metaBytes, &meta))
	require.Equal(t, projectDir, meta.WorkingDir)
}

func TestMigrateLegacyProjectStoragePreservesDistinctExistingDB(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	projectDir := filepath.Join(root, "conflict-proj")
	legacyDir := filepath.Join(projectDir, defaultDataDirectory)
	centralDir := filepath.Join(root, "central", "conflict-proj-abcdef123456")

	require.NoError(t, os.MkdirAll(legacyDir, 0o700))
	require.NoError(t, os.MkdirAll(centralDir, 0o700))

	require.NoError(t, os.WriteFile(filepath.Join(centralDir, "crux.db"), []byte("central-db"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "crux.db"), []byte("legacy-db"), 0o600))

	migrated, err := MigrateLegacyProjectStorage(projectDir, centralDir)
	require.NoError(t, err)
	require.True(t, migrated)

	// Legacy directory removed; central crux.db untouched; legacy preserved alongside.
	_, err = os.Lstat(legacyDir)
	require.True(t, os.IsNotExist(err))

	gotCentral, err := os.ReadFile(filepath.Join(centralDir, "crux.db"))
	require.NoError(t, err)
	require.Equal(t, []byte("central-db"), gotCentral)

	entries, err := os.ReadDir(centralDir)
	require.NoError(t, err)
	foundLegacyCopy := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "crux.legacy-") && strings.HasSuffix(e.Name(), ".db") {
			data, readErr := os.ReadFile(filepath.Join(centralDir, e.Name()))
			require.NoError(t, readErr)
			require.Equal(t, []byte("legacy-db"), data)
			foundLegacyCopy = true
		}
	}
	require.True(t, foundLegacyCopy, "expected distinct legacy crux.db to be preserved as crux.legacy-*.db")
}

func TestLoadMigratesLegacyProjectStorageBeforeDBLoad(t *testing.T) {
	homeDir := t.TempDir()
	dataHome := filepath.Join(homeDir, "xdg-data")
	configHome := filepath.Join(homeDir, "xdg-config")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("LOCALAPPDATA", dataHome)
	t.Setenv("CRUX_GLOBAL_DATA", filepath.Join(dataHome, "crux"))
	t.Setenv("CRUX_GLOBAL_CONFIG", filepath.Join(configHome, "crux"))
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CONFIG_HOME", configHome)

	projectDir := filepath.Join(homeDir, "repo-alpha")
	legacyDir := filepath.Join(projectDir, defaultDataDirectory)
	require.NoError(t, os.MkdirAll(filepath.Join(legacyDir, "tasks"), 0o700))

	dbBytes := []byte("legacy-conversation-db-bytes")
	taskBytes := []byte("legacy-task-bytes")
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "crux.db"), dbBytes, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "tasks", "t1.log"), taskBytes, 0o600))

	store, err := Load(projectDir, "", false)
	require.NoError(t, err)

	wantCentral := CentralizedProjectDataDir(projectDir)
	require.Equal(t, wantCentral, store.Config().Options.DataDirectory)

	_, err = os.Lstat(legacyDir)
	require.True(t, os.IsNotExist(err), "legacy .crux directory should be removed during Load before DB opens")

	gotDB, err := os.ReadFile(filepath.Join(wantCentral, "crux.db"))
	require.NoError(t, err)
	require.Equal(t, dbBytes, gotDB)

	gotTask, err := os.ReadFile(filepath.Join(wantCentral, "tasks", "t1.log"))
	require.NoError(t, err)
	require.Equal(t, taskBytes, gotTask)
}
