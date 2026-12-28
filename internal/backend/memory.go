package backend

import (
	"context"

	"github.com/example-git/crux/internal/automemory"
)

func (b *Backend) memoryService(workspaceID string) (*automemory.Service, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	return automemory.NewServiceForStore(ws.Cfg), nil
}

// MemoryOverview lists a memory scope's topics, conflicts, and history using
// the workspace's own (principal-scoped for remote clients) memory roots.
func (b *Backend) MemoryOverview(ctx context.Context, workspaceID string, scope automemory.Scope) (automemory.Overview, error) {
	service, err := b.memoryService(workspaceID)
	if err != nil {
		return automemory.Overview{}, err
	}
	return service.Overview(ctx, scope)
}

// MemoryTopic returns one memory topic including its body.
func (b *Backend) MemoryTopic(ctx context.Context, workspaceID string, scope automemory.Scope, file string) (automemory.Entry, error) {
	service, err := b.memoryService(workspaceID)
	if err != nil {
		return automemory.Entry{}, err
	}
	return service.Get(ctx, scope, file)
}

// MemoryOperation applies a user-initiated memory management action.
func (b *Backend) MemoryOperation(ctx context.Context, workspaceID string, op automemory.Operation) (*automemory.Entry, error) {
	service, err := b.memoryService(workspaceID)
	if err != nil {
		return nil, err
	}
	return service.Apply(ctx, op)
}
