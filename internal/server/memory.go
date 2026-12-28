package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/example-git/crux/internal/automemory"
	"github.com/example-git/crux/internal/backend"
)

const maxMemoryOperationBytes = 64 << 10

func memoryScopeParam(r *http.Request) (automemory.Scope, bool) {
	scope := automemory.Scope(r.URL.Query().Get("scope"))
	return scope, scope == automemory.ScopeProject || scope == automemory.ScopeUser
}

func (c *controllerV1) memoryError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, backend.ErrWorkspaceNotFound) || errors.Is(err, backend.ErrWorkspaceClosing) {
		c.handleError(w, r, err)
		return
	}
	jsonError(w, http.StatusBadRequest, err.Error())
}

// handleGetWorkspaceMemory lists memory topics, conflicts, and recent history.
//
// @Summary List workspace memory
// @Tags memory
// @Produce json
// @Param id path string true "Workspace ID"
// @Param scope query string true "Memory scope (project or user)"
// @Success 200 {object} automemory.Overview
// @Failure 400 {object} proto.Error
// @Failure 404 {object} proto.Error
// @Router /workspaces/{id}/memory [get]
func (c *controllerV1) handleGetWorkspaceMemory(w http.ResponseWriter, r *http.Request) {
	scope, ok := memoryScopeParam(r)
	if !ok {
		jsonError(w, http.StatusBadRequest, "scope must be project or user")
		return
	}
	overview, err := c.backend.MemoryOverview(r.Context(), r.PathValue("id"), scope)
	if err != nil {
		c.memoryError(w, r, err)
		return
	}
	jsonEncode(w, overview)
}

// handleGetWorkspaceMemoryTopic returns one memory topic with its body.
//
// @Summary Get a memory topic
// @Tags memory
// @Produce json
// @Param id path string true "Workspace ID"
// @Param scope query string true "Memory scope (project or user)"
// @Param file query string true "Topic file"
// @Success 200 {object} automemory.Entry
// @Failure 400 {object} proto.Error
// @Failure 404 {object} proto.Error
// @Router /workspaces/{id}/memory/topic [get]
func (c *controllerV1) handleGetWorkspaceMemoryTopic(w http.ResponseWriter, r *http.Request) {
	scope, ok := memoryScopeParam(r)
	if !ok {
		jsonError(w, http.StatusBadRequest, "scope must be project or user")
		return
	}
	entry, err := c.backend.MemoryTopic(r.Context(), r.PathValue("id"), scope, r.URL.Query().Get("file"))
	if err != nil {
		c.memoryError(w, r, err)
		return
	}
	jsonEncode(w, entry)
}

// handlePostWorkspaceMemory applies a user-initiated memory management action.
//
// @Summary Manage workspace memory
// @Tags memory
// @Accept json
// @Produce json
// @Param id path string true "Workspace ID"
// @Param request body automemory.Operation true "Memory operation"
// @Success 200 {object} automemory.Entry
// @Success 204
// @Failure 400 {object} proto.Error
// @Failure 404 {object} proto.Error
// @Router /workspaces/{id}/memory [post]
func (c *controllerV1) handlePostWorkspaceMemory(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMemoryOperationBytes))
	if err != nil {
		jsonError(w, http.StatusBadRequest, "invalid memory operation")
		return
	}
	var op automemory.Operation
	if err := json.Unmarshal(body, &op); err != nil || !automemory.ValidOperation(op.Action) {
		jsonError(w, http.StatusBadRequest, "invalid memory operation")
		return
	}
	entry, err := c.backend.MemoryOperation(r.Context(), r.PathValue("id"), op)
	if err != nil {
		c.memoryError(w, r, err)
		return
	}
	if entry == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	jsonEncode(w, entry)
}
