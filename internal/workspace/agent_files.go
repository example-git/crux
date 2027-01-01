package workspace

import (
	"context"

	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/proto"
)

type AgentFileManager interface {
	AgentFiles(context.Context, proto.AgentFilesRequest) ([]proto.AgentFile, error)
}

func (w *ClientWorkspace) AgentFiles(ctx context.Context, req proto.AgentFilesRequest) ([]proto.AgentFile, error) {
	return w.client.AgentFiles(ctx, w.workspaceID(), req)
}

func (w *AppWorkspace) AgentFiles(_ context.Context, req proto.AgentFilesRequest) ([]proto.AgentFile, error) {
	return agent.AgentFiles(w.WorkingDir(), w.Config(), req)
}
