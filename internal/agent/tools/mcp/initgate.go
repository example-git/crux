package mcp

import (
	"context"
	"log/slog"
	"time"
)

// InitWaitBudget bounds how long a message turn waits for MCP initialization
// before proceeding without servers that have not finished yet.
const InitWaitBudget = 10 * time.Second

// WaitForInitBudget is WaitForInit bounded by budget measured from ArmInit.
// Running out of budget logs a warning and returns nil so one wedged server
// cannot hang interactive startup.
func (runtime *Manager) WaitForInitBudget(ctx context.Context, budget time.Duration) error {
	runtime.initMu.Lock()
	started := runtime.initStarted
	armedAt := runtime.initArmedAt
	runtime.initMu.Unlock()
	if !started {
		return nil
	}
	waitCtx := ctx
	var cancel context.CancelFunc
	if budget > 0 {
		deadline := time.Now().Add(budget)
		if !armedAt.IsZero() {
			deadline = armedAt.Add(budget)
		}
		waitCtx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	err := runtime.WaitForInit(waitCtx)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	slog.Warn("MCP initialization still pending after wait budget; continuing without unfinished servers", "budget", budget)
	return nil
}
