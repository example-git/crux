package webclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/example-git/crux/internal/backend"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/providertemplates"
	"github.com/example-git/crux/internal/redact"
)

type studioWorkspace struct {
	backend *backend.Backend
	ws      *backend.Workspace
}

func (s studioWorkspace) Config() *config.Config { return s.ws.Cfg.Config() }

func (s studioWorkspace) RemoveProviderCredentials(scope config.Scope, owner providerregistry.RegistrationOwner) error {
	return s.backend.RemoveProviderCredentials(s.ws.ID, scope, owner)
}

func (s studioWorkspace) RemoveConfigField(scope config.Scope, key string) error {
	return s.backend.RemoveConfigField(s.ws.ID, scope, key)
}

func (s studioWorkspace) ReloadProviders(ctx context.Context) error {
	return s.backend.ReloadWorkspaceConfig(ctx, s.ws.ID)
}

func studioHandler(b *backend.Backend) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Action, Workspace, ID, Provider, Digest, Source, Ref string
			Spec                                                 providertemplates.CustomProviderSpec
			Files                                                map[string]string
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&req) != nil {
			http.Error(w, "invalid studio request", http.StatusBadRequest)
			return
		}
		ctx := r.Context()
		svc := providertemplates.DefaultService()
		var target providertemplates.WorkspaceMutator
		if req.Workspace != "" {
			ws, err := b.GetWorkspace(req.Workspace)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			target = studioWorkspace{b, ws}
		}
		var err error
		switch req.Action {
		case "catalog":
			snapshot, readErr := svc.Snapshot(ctx)
			if readErr != nil {
				err = readErr
				break
			}
			writeJSON(w, map[string]any{"installed": snapshot.Plugins, "templates": providertemplates.All(), "protocols": providertemplates.CustomProtocols()})
			return
		case "template":
			entry, ok := providertemplates.Lookup(req.ID)
			if !ok {
				err = errors.New("unknown provider template")
				break
			}
			_, err = svc.InstallTemplate(ctx, entry, target)
		case "diagnose":
			report, readErr := svc.DiagnoseSource(ctx, req.Source)
			if readErr != nil {
				err = readErr
				break
			}
			writeJSON(w, report)
			return
		case "import":
			_, err = svc.InstallSource(ctx, req.Source, req.Ref, req.Digest, target)
		case "draft", "publish", "remove", "purge":
			var draft *providertemplates.StudioDraft
			if req.ID != "" {
				draft, err = svc.EditDraft(ctx, req.ID, req.Provider, req.Digest)
			} else if req.Action == "draft" || req.Action == "publish" {
				draft, err = providertemplates.NewStudioDraft(req.Spec)
			} else {
				err = errors.New("missing plugin identity")
			}
			if err != nil {
				break
			}
			if req.Action == "remove" || req.Action == "purge" {
				if target == nil {
					err = errors.New("open a local workspace before removing a provider")
					break
				}
				owner, ok := target.Config().ProviderOwner(req.Provider)
				if !ok || (owner.ManifestID != req.ID && owner.PresetID != req.ID) {
					err = errors.New("provider registration does not match the selected plugin")
					break
				}
				mode := providertemplates.RemoveBundleOnly
				if req.Action == "purge" {
					mode = providertemplates.RemovePurgeAll
				}
				err = svc.RemoveProvider(ctx, req.ID, req.Provider, owner, true, mode, target)
				break
			}
			if req.Action == "draft" {
				files := map[string]string{}
				for path, data := range draft.Files {
					if utf8.Valid(data) {
						files[path] = string(data)
					}
				}
				// A redacted draft cannot safely round-trip through the editor.
				data, marshalErr := json.Marshal(files)
				safe, redactErr := redact.JSON(data)
				if marshalErr != nil || redactErr != nil || !bytes.Equal(data, safe) {
					err = errors.New("this bundle contains protected values and cannot be edited in the web client")
					break
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(safe)
				return
			}
			for path, contents := range req.Files {
				if _, ok := draft.Files[path]; !ok {
					http.Error(w, "unknown draft file", http.StatusBadRequest)
					return
				}
				draft.Files[path] = []byte(contents)
			}
			_, err = svc.PublishDraft(ctx, draft, target)
		default:
			err = errors.New("unknown provider studio action")
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
