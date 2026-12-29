package app

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/session"
)

func (app *App) SetSessionModels(ctx context.Context, sessionID string, revision int64, models config.AgentModelState) (session.Session, error) {
	var current session.Session
	err := app.config.WithRuntimeSnapshot(func(snapshot config.RuntimeSnapshot) error {
		if scoped, err := snapshot.WithSessionModels(models); err == nil {
			models = scoped.AgentModelState()
		} else {
			if revision == 0 {
				return err
			}
			saved, readErr := app.Sessions.Get(ctx, sessionID)
			if readErr != nil {
				return readErr
			}
			if saved.ModelRevision != revision {
				return session.ErrModelsChanged
			}
			var previous config.AgentModelState
			decoder := json.NewDecoder(bytes.NewReader(saved.Models))
			decoder.UseNumber()
			if err := decoder.Decode(&previous); err != nil {
				return err
			}
			if err := snapshot.ValidateSessionModelRepair(previous, models); err != nil {
				return err
			}
		}
		data, err := json.Marshal(models)
		if err != nil {
			return err
		}
		current, err = app.Sessions.SetModels(ctx, sessionID, revision, data)
		return err
	})
	return current, err
}
