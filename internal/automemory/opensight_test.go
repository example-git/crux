package automemory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/example-git/crux/internal/sqlitedriver"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	// Only tests with a private OpenSight fixture should consult a profile.
	if err := os.Setenv("OPENSIGHT_DISABLE", "1"); err != nil {
		panic(err)
	}
	m.Run()
}

func TestOpenSightLocalAndRemoteRecall(t *testing.T) {
	ctx := t.Context()
	home, workspace, remote := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CRUX_GLOBAL_DATA", t.TempDir())
	t.Setenv("CRUX_AUTO_MEMORY_DIR", "")
	t.Setenv("CRUX_DISABLE_AUTO_MEMORY", "")
	t.Setenv("OPENSIGHT_HOME", home)
	t.Setenv("OPENSIGHT_DISABLE", "")
	t.Setenv("OPENSIGHT_TAG_FILTER", "")
	require.NoError(t, os.WriteFile(filepath.Join(home, "compiled-profile.json"), []byte(`{"summary":"host profile"}`), 0o600))
	db, err := sqlitedriver.Open(filepath.Join(home, "search.db"), sqlitedriver.Options{})
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, `CREATE VIRTUAL TABLE docs_fts USING fts5(path UNINDEXED, title, master_tag UNINDEXED, kind UNINDEXED)`)
	require.NoError(t, err)
	for _, name := range []string{"zulu", "beta", "alpha"} {
		path := filepath.Join(home, name+".md")
		text := strings.Repeat("a", openSightMaxTopicBytes-1) + "界"
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		_, err = db.ExecContext(ctx, `INSERT INTO docs_fts VALUES (?, ?, 'regular', 'topic')`, path, name)
		require.NoError(t, err)
	}
	local, err := Load(ctx, workspace)
	require.NoError(t, err)
	require.Contains(t, Prompt(local), "host profile")
	query := "zulu gamma delta epsilon theta omega beta alpha lambda"
	result, err := RelevantForDirs(ctx, workspace, "", query, time.Now())
	require.NoError(t, err)
	require.Contains(t, result, `title="alpha"`)
	require.Contains(t, result, `title="beta"`)
	require.NotContains(t, result, `title="zulu"`)
	require.True(t, utf8.ValidString(result))
	require.Contains(t, result, "[... truncated]")
	require.Equal(t, result, "<relevant_memories>\n"+openSightRelevant(ctx, home, query, 3)+"</relevant_memories>")

	isolated, err := Load(context.WithValue(ctx, workspaceRootKey{}, filepath.Join(remote, "memory")), workspace)
	require.NoError(t, err)
	require.Empty(t, isolated.openSightDir)
	require.NotContains(t, Prompt(isolated), "host profile")
	result, err = RelevantForDirs(ctx, workspace, remote, query, time.Now())
	require.NoError(t, err)
	require.Empty(t, result)
}
