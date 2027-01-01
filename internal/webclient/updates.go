package webclient

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"

	"github.com/example-git/crux/internal/selfupdate"
)

// Updates belongs to the local web host, independently of workspace connections.
type Updates struct {
	manager   *selfupdate.Manager
	ready     chan struct{}
	mu        sync.Mutex
	result    selfupdate.Result
	announced bool
	busy      bool
}

func StartUpdates(ctx context.Context, manager *selfupdate.Manager) *Updates {
	u := &Updates{manager: manager, ready: make(chan struct{})}
	go func() {
		defer close(u.ready)
		result, err := manager.RunWithNotes(ctx, true, false, selfupdate.Release{})
		if err != nil {
			slog.Warn("Automatic update failed", "error", err)
			return
		}
		if result.Message != "" {
			u.mu.Lock()
			u.result = result
			u.mu.Unlock()
			fmt.Fprintln(os.Stderr, result.Message)
		}
	}()
	return u
}

type updateRequest struct {
	Action string `json:"action"`
	Tag    string `json:"tag"`
	Check  *bool  `json:"check"`
	Auto   *bool  `json:"auto"`
}

func (u *Updates) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req updateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid update request", http.StatusBadRequest)
		return
	}
	if req.Action == "startup" {
		select {
		case <-r.Context().Done():
			return
		case <-u.ready:
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	m := u.manager
	var result selfupdate.Result
	var err error
	if u.busy && req.Action != "status" {
		http.Error(w, "Update operation already in progress", http.StatusConflict)
		return
	}
	switch req.Action {
	case "status":
	case "startup":
		if !u.announced && m.Checks() && (!u.result.Staged || m.Automatic()) {
			result = u.result
		}
		u.announced = true
	case "preferences":
		if req.Check == nil || req.Auto == nil || (!*req.Check && *req.Auto) {
			http.Error(w, "invalid update preferences", http.StatusBadRequest)
			return
		}
		_, err = m.SetPreferences(*req.Check, *req.Auto)
		if err == nil && u.result.Automatic && !*req.Auto {
			u.result.Staged = false
		}
	case "check", "install", "ignore":
		// Only act on host-fetched metadata; never accept a download path from the browser.
		var selected selfupdate.Release
		if req.Action != "check" {
			if req.Tag == "" || req.Tag != u.result.Tag {
				http.Error(w, "Release changed. Check for updates again.", http.StatusConflict)
				return
			}
			selected = u.result.Release
		}
		u.busy = true
		u.mu.Unlock()
		if req.Action == "ignore" {
			err = m.Ignore(selected.Tag)
		} else {
			result, err = m.RunWithNotes(r.Context(), false, req.Action == "check", selected)
		}
		u.mu.Lock()
		u.busy = false
		if err == nil {
			u.result, u.announced = result, true
		}
	default:
		http.Error(w, "unknown update action", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"check": m.Checks(), "auto": m.Automatic(), "tag": result.Tag,
		"notes": result.Notes, "staged": result.Staged, "message": result.Message,
	})
}
