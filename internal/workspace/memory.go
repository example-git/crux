package workspace

import (
	"context"

	"github.com/example-git/crux/internal/automemory"
)

// MemoryManager exposes user and project memory inspection, conflict
// resolution, and history undo uniformly across in-process and remote
// client/server workspaces.
type MemoryManager interface {
	MemoryOverview(ctx context.Context, scope automemory.Scope) (automemory.Overview, error)
	MemoryTopic(ctx context.Context, scope automemory.Scope, file string) (automemory.Entry, error)
	MemoryOperation(ctx context.Context, op automemory.Operation) (*automemory.Entry, error)
}

var (
	_ MemoryManager = (*AppWorkspace)(nil)
	_ MemoryManager = (*ClientWorkspace)(nil)
)

func (w *AppWorkspace) MemoryOverview(ctx context.Context, scope automemory.Scope) (automemory.Overview, error) {
	return automemory.NewServiceForStore(w.store).Overview(ctx, scope)
}

func (w *AppWorkspace) MemoryTopic(ctx context.Context, scope automemory.Scope, file string) (automemory.Entry, error) {
	return automemory.NewServiceForStore(w.store).Get(ctx, scope, file)
}

func (w *AppWorkspace) MemoryOperation(ctx context.Context, op automemory.Operation) (*automemory.Entry, error) {
	return automemory.NewServiceForStore(w.store).Apply(ctx, op)
}

func (w *ClientWorkspace) MemoryOverview(ctx context.Context, scope automemory.Scope) (automemory.Overview, error) {
	return w.client.MemoryOverview(ctx, w.workspaceID(), scope)
}

func (w *ClientWorkspace) MemoryTopic(ctx context.Context, scope automemory.Scope, file string) (automemory.Entry, error) {
	return w.client.MemoryTopic(ctx, w.workspaceID(), scope, file)
}

func (w *ClientWorkspace) MemoryOperation(ctx context.Context, op automemory.Operation) (*automemory.Entry, error) {
	return w.client.MemoryOperation(ctx, w.workspaceID(), op)
}
