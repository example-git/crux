package webclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/daemon"
	"github.com/example-git/crux/internal/server"
)

func serverSettings(w http.ResponseWriter, r *http.Request) {
	var req struct{ Action, Name, Code, Host, NewName string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req) != nil {
		http.Error(w, "invalid server settings request", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	var err error
	switch req.Action {
	case "status":
		status, statusErr := daemon.Status(ctx)
		if statusErr != nil && !errors.Is(statusErr, daemon.ErrServiceNotInstalled) {
			http.Error(w, statusErr.Error(), http.StatusInternalServerError)
			return
		}
		logs := ""
		if statusErr == nil {
			logs, _ = daemon.ReadLogs(12)
		}
		writeJSON(w, map[string]any{"installed": statusErr == nil, "active": status.Active, "host": status.Metadata.Host, "detail": status.Detail, "local": server.DefaultHost(), "logs": logs})
		return
	case "clients":
		clients, readErr := connection.ListAuthorizationRecords(ctx)
		if readErr != nil {
			http.Error(w, readErr.Error(), http.StatusInternalServerError)
			return
		}
		interfaces, err := connection.DetectNonLoopbackAddrs()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"clients": clients, "interfaces": interfaces})
		return
	case "start":
		err = daemon.Start(ctx)
	case "stop":
		err = daemon.Stop(ctx)
	case "restart":
		err = daemon.Restart(ctx)
	case "uninstall":
		err = daemon.Uninstall(ctx)
	case "install":
		var exe string
		exe, err = os.Executable()
		if err == nil {
			_, err = daemon.Install(ctx, daemon.ManagerAuto, exe, req.Host, nil)
		}
	case "pair":
		pairCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		saved, pairErr := connection.Pair(pairCtx, req.Name, req.Code)
		if pairErr != nil {
			err = pairErr
			break
		}
		confirmCtx, stop := context.WithTimeout(pairCtx, 10*time.Second)
		defer stop()
		_, _ = connection.ConfirmAuthorization(confirmCtx, saved)
	case "rename":
		err = connection.Rename(ctx, req.Name, req.NewName)
	case "revoke":
		_, err = connection.RevokeClientWithOutcome(ctx, req.Name, "")
	default:
		err = errors.New("unknown server settings action")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Keep the enrollment listener tied to the initiating UI, not a detached job.
func enrollClient(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IP   string
		Port int
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.Port < 1 || req.Port > 65535 {
		http.Error(w, "invalid enrollment address", http.StatusBadRequest)
		return
	}
	interfaces, err := connection.DetectNonLoopbackAddrs()
	valid := false
	for _, item := range interfaces {
		if item.IP == req.IP {
			valid = true
			break
		}
	}
	if err != nil || !valid {
		http.Error(w, "select an available network interface", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	if _, err := connection.EnsureServerIdentity(ctx); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	addr := connection.FormatTCPAddress(req.IP, req.Port)
	listener, err := connection.StartEnrollmentWithFinalAddress(ctx, "tcp://0.0.0.0:0", addr, addr, 10*time.Minute, connection.SingleUseTokenApprover(nil))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer listener.Close()
	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	if encoder.Encode(map[string]string{"code": listener.SetupCode()}) != nil || http.NewResponseController(w).Flush() != nil {
		return
	}
	result, err := listener.Wait(ctx)
	if err != nil {
		_ = encoder.Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = encoder.Encode(map[string]string{"name": result.Name})
}
