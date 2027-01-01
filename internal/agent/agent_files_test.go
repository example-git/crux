package agent

import (
	"os"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/proto"
	"github.com/stretchr/testify/require"
)

func TestAgentFileEditRetainsScopeAndChecksRevision(t *testing.T) {
	cfg := testAgentDefinitionConfig()
	dirs := map[agentDefinitionSource]string{agentDefinitionSourceUser: t.TempDir(), agentDefinitionSourceProject: t.TempDir()}
	for _, dir := range dirs {
		writeAgentDefinition(t, dir, "file.md", "reviewer", "provider/model", "Review code", []string{"view"})
	}
	files, err := agentFilesInDirs(dirs, cfg, proto.AgentFilesRequest{})
	require.NoError(t, err)
	require.Len(t, files, 2)
	require.True(t, files[1].Overridden)
	edit := files[1].AgentFileEdit
	edit.Content = strings.ReplaceAll(edit.Content, "Review code", "Read code")
	request := proto.AgentFilesRequest{Edit: &edit}
	updated, err := agentFilesInDirs(dirs, cfg, request)
	require.NoError(t, err)
	require.Equal(t, files[0], updated[0])
	require.Equal(t, edit.Content, updated[1].Content)
	_, err = agentFilesInDirs(dirs, cfg, request)
	require.ErrorIs(t, err, ErrInvalidAgentDefinition)
	edit.File = "../file.md"
	_, err = agentFilesInDirs(dirs, cfg, request)
	require.ErrorIs(t, err, ErrInvalidAgentDefinition)
	require.NoError(t, os.WriteFile(dirs[agentDefinitionSourceProject]+"/invalid.md", []byte("invalid"), 0o600))
	files, err = agentFilesInDirs(dirs, cfg, proto.AgentFilesRequest{})
	require.NoError(t, err)
	require.Len(t, files, 3)
	require.NotEmpty(t, files[1].Problem)
}
