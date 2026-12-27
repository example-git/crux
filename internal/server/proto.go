package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/backend"
	"github.com/example-git/crux/internal/config"
	cruxlog "github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/redact"
	"github.com/example-git/crux/internal/session"
	"github.com/google/uuid"
)

type controllerV1 struct {
	backend         *backend.Backend
	settings        WorkspaceSettings
	server          *Server
	peerExecutionMu sync.Mutex
	peerJournalMu   sync.Mutex
	peerJournal     map[string]peerJournalEntry
	menuPeersMu     sync.Mutex
	menuPeers       map[string]map[*serverPeerChannel]struct{}
	presencePeersMu sync.Mutex
	presencePeers   map[string]map[*serverPeerChannel]struct{}
	peerLLMHubMu    sync.Mutex
	peerLLMHub      *peerLLMHub
}

// registerMenuPeer records peer as eligible to receive connection-scoped
// menu push notifications (for example, PeerTypeWorkspaceListChanged) for
// the given principal. Call unregisterMenuPeer when the connection closes.
func (c *controllerV1) registerMenuPeer(principal string, peer *serverPeerChannel) {
	c.menuPeersMu.Lock()
	defer c.menuPeersMu.Unlock()
	if c.menuPeers == nil {
		c.menuPeers = map[string]map[*serverPeerChannel]struct{}{}
	}
	peers := c.menuPeers[principal]
	if peers == nil {
		peers = map[*serverPeerChannel]struct{}{}
		c.menuPeers[principal] = peers
	}
	peers[peer] = struct{}{}
}

func (c *controllerV1) unregisterMenuPeer(principal string, peer *serverPeerChannel) {
	c.menuPeersMu.Lock()
	defer c.menuPeersMu.Unlock()
	peers := c.menuPeers[principal]
	if peers == nil {
		return
	}
	delete(peers, peer)
	if len(peers) == 0 {
		delete(c.menuPeers, principal)
	}
}

// notifyWorkspaceListChanged pushes a best-effort PeerTypeWorkspaceListChanged
// invalidation event to every connection registered for principal. Delivery
// is not guaranteed; receivers that miss it will still see the current list
// the next time they explicitly request it.
func (c *controllerV1) notifyWorkspaceListChanged(principal string) {
	c.menuPeersMu.Lock()
	peers := make([]*serverPeerChannel, 0, len(c.menuPeers[principal]))
	for peer := range c.menuPeers[principal] {
		peers = append(peers, peer)
	}
	c.menuPeersMu.Unlock()
	for _, peer := range peers {
		_ = peer.enqueue(peerChannelOutbound{messageType: proto.PeerTypeWorkspaceListChanged, payload: proto.PeerWorkspaceListChanged{}})
	}
}

func (c *controllerV1) registerWorkspacePresencePeer(workspaceID string, peer *serverPeerChannel) {
	c.presencePeersMu.Lock()
	defer c.presencePeersMu.Unlock()
	if c.presencePeers == nil {
		c.presencePeers = map[string]map[*serverPeerChannel]struct{}{}
	}
	peers := c.presencePeers[workspaceID]
	if peers == nil {
		peers = map[*serverPeerChannel]struct{}{}
		c.presencePeers[workspaceID] = peers
	}
	peers[peer] = struct{}{}
}

func (c *controllerV1) unregisterWorkspacePresencePeer(workspaceID string, peer *serverPeerChannel) {
	c.presencePeersMu.Lock()
	defer c.presencePeersMu.Unlock()
	peers := c.presencePeers[workspaceID]
	if peers == nil {
		return
	}
	delete(peers, peer)
	if len(peers) == 0 {
		delete(c.presencePeers, workspaceID)
	}
}

func (c *controllerV1) notifyWorkspacePresence(workspaceID string) {
	ws, err := c.backend.GetWorkspace(workspaceID)
	if err != nil {
		return
	}
	count := ws.ConnectedClients()
	c.presencePeersMu.Lock()
	peers := make([]*serverPeerChannel, 0, len(c.presencePeers[workspaceID]))
	for peer := range c.presencePeers[workspaceID] {
		if peer.supportsWorkspacePresence.Load() {
			peers = append(peers, peer)
		}
	}
	c.presencePeersMu.Unlock()
	payload := proto.PeerWorkspacePresence{ConnectedClients: count}
	for _, peer := range peers {
		_ = peer.enqueue(peerChannelOutbound{workspaceID: workspaceID, messageType: proto.PeerTypeWorkspacePresence, payload: payload})
	}
}

// handleGetHealth checks server health.
//
//	@Summary		Health check
//	@Tags			system
//	@Success		200
//	@Router			/health [get]
func (c *controllerV1) handleGetHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// handleGetVersion returns server version information.
//
//	@Summary		Get server version
//	@Tags			system
//	@Produce		json
//	@Success		200	{object}	proto.VersionInfo
//	@Router			/version [get]
func (c *controllerV1) handleGetVersion(w http.ResponseWriter, _ *http.Request) {
	jsonEncode(w, c.backend.VersionInfo())
}

// handlePostControl sends a control command to the server.
//
//	@Summary		Send server control command
//	@Tags			system
//	@Accept			json
//	@Param			request	body	proto.ServerControl	true	"Control command (e.g. shutdown, shutdown_if_idle)"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		409	{object}	proto.Error
//	@Router			/control [post]
func (c *controllerV1) handlePostControl(w http.ResponseWriter, r *http.Request) {
	var req proto.ServerControl
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	switch req.Command {
	case proto.ServerControlShutdown, proto.ServerControlShutdownIfIdle:
		// Both spellings are conditional. Only the backend can rule on
		// idleness without racing a session that arrives between a
		// client's own check and its request, and guarding the plain
		// command too means clients predating the check cannot take live
		// sessions down either.
		if !c.backend.ShutdownIfIdle() {
			c.handleError(w, r, backend.ErrServerNotIdle)
			return
		}
	default:
		c.server.logError(r, "Unknown command", "command", req.Command)
		jsonError(w, http.StatusBadRequest, "unknown command")
		return
	}
}

// handleGetConfig returns global server configuration.
//
//	@Summary		Get server config
//	@Tags			system
//	@Produce		json
//	@Success		200	{object}	object
//	@Router			/config [get]
func (c *controllerV1) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	jsonEncode(w, c.backend.Config())
}

func (c *controllerV1) handleGetConfigRequirements(w http.ResponseWriter, _ *http.Request) {
	jsonEncode(w, c.backend.ConfigRequirements())
}

// handleGetWorkspaces lists all workspaces.
//
//	@Summary		List workspaces
//	@Tags			workspaces
//	@Produce		json
//	@Success		200	{array}		proto.Workspace
//	@Router			/workspaces [get]
func (c *controllerV1) handleGetWorkspaces(w http.ResponseWriter, r *http.Request) {
	if !c.server.authenticatedManagementRequest(r) {
		jsonError(w, http.StatusForbidden, "workspace management requires authenticated TLS")
		return
	}
	jsonEncode(w, c.backend.ListWorkspacesForPrincipal(requestPrincipal(r)))
}

// handleGetWorkspace returns a single workspace by ID.
//
//	@Summary		Get workspace
//	@Tags			workspaces
//	@Produce		json
//	@Param			id	path		string	true	"Workspace ID"
//	@Success		200	{object}	proto.Workspace
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id} [get]
func (c *controllerV1) handleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	if !c.server.authenticatedManagementRequest(r) {
		jsonError(w, http.StatusForbidden, "workspace management requires authenticated TLS")
		return
	}
	id := r.PathValue("id")
	ws, err := c.backend.GetWorkspaceProto(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, ws)
}

// handlePostWorkspaces creates a new workspace.
//
//	@Summary		Create workspace
//	@Tags			workspaces
//	@Accept			json
//	@Produce		json
//	@Description Client mode requires authenticated capability negotiation and a complete private runtime. Server mode is explicit for authenticated remote callers. Public workspace discovery is not reusable private authority.
//	@Param			request	body		proto.CreateWorkspaceRequest	true	"Workspace creation and private authority"
//	@Param Crux-Runtime-Protocol header string false "Required for client mode: negotiated runtime protocol"
//	@Param X-Crux-Ephemeral-State header string false "Required for client mode: nonempty private-state marker"
//	@Success		200		{object}	proto.Workspace
//	@Failure		400		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces [post]
func (c *controllerV1) handlePostWorkspaces(w http.ResponseWriter, r *http.Request) {
	if !c.server.authenticatedManagementRequest(r) {
		jsonError(w, http.StatusForbidden, "workspace management requires authenticated TLS")
		return
	}
	var request proto.CreateWorkspaceRequest
	if err := decodeRuntimeRequest(w, r, &request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	args := request.Workspace
	args.Runtime, args.AuthorityMode = request.Runtime, request.AuthorityMode
	args.AuthenticatedPrincipal = requestPrincipal(r)
	args.LocalClientAuthority = c.server.localClientAuthority()
	if c.server.clientRuntimeOnly() && args.AuthorityMode != "client" {
		jsonError(w, http.StatusBadRequest, "remote workspaces require client authority")
		return
	}
	if args.Runtime != nil || args.AuthorityMode == "client" {
		if !c.requireRuntimeProtocol(w, r) {
			return
		}
	}
	if c.server.remoteManagement() {
		path, dataDir, err := c.server.validateRemoteWorkspace(args.Path, args.DataDir)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		args.Path = path
		args.DataDir = dataDir
		args.AllowedWorkspaceRoots = append([]string(nil), c.server.workspaceRoots...)
	}
	if len(args.ForwardedProviders) > 0 || len(args.ForwardedAccounts) > 0 {
		if r.Header.Get(cruxlog.EphemeralStateHeader) == "" {
			jsonError(w, http.StatusBadRequest, "forwarded provider state must be marked ephemeral")
			return
		}
		if requestPrincipal(r) == "" {
			jsonError(w, http.StatusForbidden, "forwarded provider state requires verified client TLS")
			return
		}
		jsonError(w, http.StatusBadRequest, "legacy provider forwarding is unsupported; negotiate the client runtime protocol")
		return
	}
	_, result, complete, err := c.backend.CreateWorkspaceForResponse(args)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	defer complete()
	c.notifyWorkspaceListChanged(args.AuthenticatedPrincipal)
	jsonEncode(w, result)
	// Start the create-grace window only after buffered response bytes have
	// been offered to the transport, giving the client a practical chance to
	// learn the workspace ID before its bridge claim can expire.
	_ = http.NewResponseController(w).Flush()
}

// requireClientID reads the client_id query parameter and validates it
// as a UUID. On failure it writes a 400 and returns false.
func (c *controllerV1) requireClientID(w http.ResponseWriter, r *http.Request) (string, bool) {
	cid := r.URL.Query().Get("client_id")
	if cid == "" {
		c.server.logError(r, "Missing client_id query parameter")
		jsonError(w, http.StatusBadRequest, "client_id is required")
		return "", false
	}
	if _, err := uuid.Parse(cid); err != nil {
		c.server.logError(r, "Invalid client_id", "error", err)
		jsonError(w, http.StatusBadRequest, "client_id is not a valid UUID")
		return "", false
	}
	return cid, true
}

// handlePostWorkspaceCurrentSession records the calling client's
// current session selection for the workspace. An empty session_id
// clears the entry (e.g. the client is on the landing screen).
//
//	@Summary		Set current session for a client
//	@Tags			workspaces
//	@Accept			json
//	@Produce		json
//	@Param			id			path	string					true	"Workspace ID"
//	@Param			client_id	query	string					true	"Client ID (UUID)"
//	@Param			request		body	proto.CurrentSession	true	"Current session selection"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Router			/workspaces/{id}/current-session [post]
func (c *controllerV1) handlePostWorkspaceCurrentSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}
	var req proto.CurrentSession
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	if err := c.backend.SetCurrentSessionSelection(id, clientID, req); err != nil {
		c.handleError(w, r, err)
		return
	}
}

// handleDeleteClient retires a client, releasing every claim it holds.
//
//	@Summary		Retire a client
//	@Tags			system
//	@Param			client_id	path	string	true	"Client ID (UUID)"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Router			/clients/{client_id} [delete]
func (c *controllerV1) handleDeleteClient(w http.ResponseWriter, r *http.Request) {
	if err := c.backend.RetireClient(r.PathValue("client_id")); err != nil {
		c.handleError(w, r, err)
		return
	}
}

// handleDeleteWorkspaces deletes a workspace.
//
//	@Summary		Delete workspace
//	@Tags			workspaces
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Router			/workspaces/{id} [delete]
func (c *controllerV1) handleDeleteIdleWorkspace(w http.ResponseWriter, r *http.Request) {
	if !c.server.authenticatedManagementRequest(r) {
		jsonError(w, http.StatusForbidden, "workspace management requires authenticated TLS")
		return
	}
	if err := c.backend.CloseIdleWorkspace(r.PathValue("id")); err != nil {
		c.handleError(w, r, err)
		return
	}
	c.notifyWorkspaceListChanged(requestPrincipal(r))
}

func (c *controllerV1) handleDeleteWorkspaces(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	clientID, ok := c.requireClientID(w, r)
	if !ok {
		return
	}
	if err := c.backend.DeleteWorkspace(id, clientID); err != nil {
		c.handleError(w, r, err)
		return
	}
	c.notifyWorkspaceListChanged(requestPrincipal(r))
}

// handleGetWorkspaceConfig returns workspace configuration.
//
//	@Summary		Get workspace config
//	@Tags			workspaces
//	@Produce		json
//	@Param			id	path		string	true	"Workspace ID"
//	@Success		200	{object}	object
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/config [get]
func (c *controllerV1) handleGetWorkspaceConfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg, err := c.backend.GetWorkspaceConfig(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, cfg)
}

func (c *controllerV1) handlePostWorkspaceFileSearch(w http.ResponseWriter, r *http.Request) {
	var request proto.WorkspaceFileSearchRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	response, err := c.backend.SearchWorkspaceFiles(r.Context(), r.PathValue("id"), request)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, response)
}

func (c *controllerV1) handlePostWorkspaceFileSearchSessionStart(w http.ResponseWriter, r *http.Request) {
	var request proto.WorkspaceFileSearchSessionStartRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	if err := c.backend.StartWorkspaceFileSearchSession(r.Context(), r.PathValue("id"), request); err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, struct{}{})
}

func (c *controllerV1) handlePostWorkspaceFileSearchSessionBegin(w http.ResponseWriter, r *http.Request) {
	var request proto.WorkspaceFileSearchSessionBeginRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	response, err := c.backend.BeginWorkspaceFileSearchSessionUpdate(r.PathValue("id"), request)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, response)
}

func (c *controllerV1) handlePostWorkspaceFileSearchSessionComplete(w http.ResponseWriter, r *http.Request) {
	var request proto.WorkspaceFileSearchSessionCompleteRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	response, err := c.backend.CompleteWorkspaceFileSearchSessionUpdate(r.PathValue("id"), request)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, response)
}

func (c *controllerV1) handlePostWorkspaceFileSearchSessionStop(w http.ResponseWriter, r *http.Request) {
	var request proto.WorkspaceFileSearchSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	if err := c.backend.StopWorkspaceFileSearchSession(r.PathValue("id"), request); err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, struct{}{})
}

func (c *controllerV1) handlePostWorkspaceFileSearchOwnerClose(w http.ResponseWriter, r *http.Request) {
	var request proto.WorkspaceFileSearchOwnerRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	if err := c.backend.CloseWorkspaceFileSearchOwner(request.Owner); err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, struct{}{})
}

// handleGetWorkspaceProviders lists available providers for a workspace.
//
//	@Summary		Get workspace providers
//	@Tags			workspaces
//	@Produce		json
//	@Param			id	path		string	true	"Workspace ID"
//	@Success		200	{array}		proto.ProviderSurface
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/providers [get]
func (c *controllerV1) handleGetWorkspaceProviders(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	providers, err := c.backend.GetWorkspaceProviders(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, providers)
}

// handleGetWorkspaceLSPs lists LSP clients for a workspace.
//
//	@Summary		List LSP clients
//	@Tags			lsp
//	@Produce		json
//	@Param			id	path		string							true	"Workspace ID"
//	@Success		200	{object}	map[string]proto.LSPClientInfo
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/lsps [get]
func (c *controllerV1) handleGetWorkspaceLSPs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	states, err := c.backend.GetLSPStates(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	result := make(map[string]proto.LSPClientInfo, len(states))
	for k, v := range states {
		result[k] = proto.LSPClientInfo{
			Name:            v.Name,
			State:           v.State,
			Error:           v.Error,
			DiagnosticCount: v.DiagnosticCount,
			ConnectedAt:     v.ConnectedAt,
		}
	}
	jsonEncode(w, result)
}

// handleGetWorkspaceLSPDiagnostics returns diagnostics for an LSP client.
//
//	@Summary		Get LSP diagnostics
//	@Tags			lsp
//	@Produce		json
//	@Param			id	path		string	true	"Workspace ID"
//	@Param			lsp	path		string	true	"LSP client name"
//	@Success		200	{object}	object
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/lsps/{lsp}/diagnostics [get]
func (c *controllerV1) handleGetWorkspaceLSPDiagnostics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	lspName := r.PathValue("lsp")
	diagnostics, err := c.backend.GetLSPDiagnostics(id, lspName)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, diagnostics)
}

// handleGetWorkspaceSessions lists sessions for a workspace.
//
//	@Summary		List sessions
//	@Tags			sessions
//	@Produce		json
//	@Param			id	path		string			true	"Workspace ID"
//	@Success		200	{array}		proto.Session
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/sessions [get]
func (c *controllerV1) handleGetWorkspaceSessions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	archived := false
	if value, supplied := r.URL.Query()["archived"]; supplied {
		if len(value) != 1 || (value[0] != "true" && value[0] != "false") {
			jsonError(w, http.StatusBadRequest, "archived must be true or false")
			return
		}
		archived, _ = strconv.ParseBool(value[0])
	}
	var sessions []session.Session
	var err error
	if archived {
		sessions, err = c.backend.ListArchivedSessions(r.Context(), id)
	} else {
		sessions, err = c.backend.ListSessions(r.Context(), id)
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	result := make([]proto.Session, len(sessions))
	for i, s := range sessions {
		result[i] = sessionToProto(s)
		result[i].IsBusy = isSessionBusy(ws, s.ID)
		result[i].AttachedClients = attachedClients(ws, s.ID)
	}
	jsonEncode(w, result)
}

// handlePostWorkspaceSessions creates a new session in a workspace.
//
//	@Summary		Create session
//	@Tags			sessions
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"Workspace ID"
//	@Param			request	body		proto.Session	true	"Session creation params (title)"
//	@Success		200		{object}	proto.Session
//	@Failure		400		{object}	proto.Error
//	@Failure		404		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces/{id}/sessions [post]
func (c *controllerV1) handlePostWorkspaceSessions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var args session.Session
	if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	sess, err := c.backend.CreateSession(r.Context(), id, args.Title)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(sess)
	out.IsBusy = isSessionBusy(ws, sess.ID)
	out.AttachedClients = attachedClients(ws, sess.ID)
	jsonEncode(w, out)
}

// handleGetWorkspaceSession returns a single session.
//
//	@Summary		Get session
//	@Tags			sessions
//	@Produce		json
//	@Param			id	path		string	true	"Workspace ID"
//	@Param			sid	path		string	true	"Session ID"
//	@Success		200	{object}	proto.Session
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid} [get]
func (c *controllerV1) handleGetWorkspaceSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	sess, err := c.backend.GetSession(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(sess)
	out.IsBusy = isSessionBusy(ws, sess.ID)
	out.AttachedClients = attachedClients(ws, sess.ID)
	jsonEncode(w, out)
}

// handleGetWorkspaceSessionHistory returns the history for a session.
//
//	@Summary		Get session history
//	@Tags			sessions
//	@Produce		json
//	@Param			id	path		string		true	"Workspace ID"
//	@Param			sid	path		string		true	"Session ID"
//	@Success		200	{array}		proto.File
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid}/history [get]
func (c *controllerV1) handleGetWorkspaceSessionHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	history, err := c.backend.ListSessionHistory(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, history)
}

// handleGetWorkspaceSessionMessages returns messages for a session. Without
// paging parameters it returns the whole conversation.
//
//	@Summary		Get session messages
//	@Tags			sessions
//	@Produce		json
//	@Param			id		path		string			true	"Workspace ID"
//	@Param			sid		path		string			true	"Session ID"
//	@Param			limit	query		int				false	"Return at most this many of the newest messages"
//	@Param			before	query		string			false	"Return only messages older than this message ID"
//	@Success		200		{array}		proto.Message
//	@Header			200		{boolean}	Crux-Messages-More	"Present for paged requests; true when older messages exist"
//	@Failure		400		{object}	proto.Error
//	@Failure		404		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid}/messages [get]
func (c *controllerV1) handleGetWorkspaceSessionMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	page, err := parseMessagePage(r.URL.Query())
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	messages, err := c.backend.ListSessionMessages(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	messages, more, err := page.apply(messages)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if page.paged() {
		w.Header().Set("Crux-Messages-More", strconv.FormatBool(more))
	}
	jsonEncode(w, messagesToProto(messages))
}

// handlePutWorkspaceSession updates a session.
//
//	@Summary		Update session
//	@Tags			sessions
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"Workspace ID"
//	@Param			sid		path		string			true	"Session ID"
//	@Param			request	body		proto.Session	true	"Updated session"
//	@Success		200		{object}	proto.Session
//	@Failure		400		{object}	proto.Error
//	@Failure		404		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid} [put]
func (c *controllerV1) handlePutWorkspaceSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var payload json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil || fields == nil {
		jsonError(w, http.StatusBadRequest, "session update must be an object")
		return
	}
	var saved session.Session
	var err error
	if update, present := fields["instruction_update"]; present {
		var instructions session.Instructions
		decoder := json.NewDecoder(bytes.NewReader(update))
		decoder.DisallowUnknownFields()
		if len(fields) != 1 || bytes.Equal(bytes.TrimSpace(update), []byte("null")) {
			jsonError(w, http.StatusBadRequest, "instruction_update must be the only session update")
			return
		}
		if err := decoder.Decode(&instructions); err != nil {
			jsonError(w, http.StatusBadRequest, "invalid session instructions")
			return
		}
		if err := instructions.Validate(); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		saved, err = c.backend.SetSessionInstructions(r.Context(), id, r.PathValue("sid"), instructions)
		if errors.Is(err, session.ErrInstructionsChanged) {
			jsonError(w, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			c.handleError(w, r, err)
			return
		}
	} else if selection, present := fields["model_selection"]; present {
		var request proto.SessionModelsRequest
		decoder := json.NewDecoder(bytes.NewReader(selection))
		decoder.UseNumber()
		decoder.DisallowUnknownFields()
		if len(fields) != 1 || bytes.Equal(bytes.TrimSpace(selection), []byte("null")) {
			jsonError(w, http.StatusBadRequest, "model_selection must be the only session update")
			return
		}
		if err := decoder.Decode(&request); err != nil || request.Revision < 0 {
			jsonError(w, http.StatusBadRequest, "invalid session model selection")
			return
		}
		saved, err = c.backend.SetSessionModels(r.Context(), id, r.PathValue("sid"), request.Revision, request.Models)
		if errors.Is(err, session.ErrModelsChanged) {
			jsonError(w, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		var current session.Session
		if err := json.Unmarshal(payload, &current); err != nil {
			jsonError(w, http.StatusBadRequest, "failed to decode request")
			return
		}
		saved, err = c.backend.SaveSession(r.Context(), id, current)
		if err != nil {
			c.handleError(w, r, err)
			return
		}
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(saved)
	out.IsBusy = isSessionBusy(ws, saved.ID)
	out.AttachedClients = attachedClients(ws, saved.ID)
	jsonEncode(w, out)
}

// handlePutWorkspaceSessionMode updates a session's operating mode.
//
//	@Summary		Update session mode
//	@Tags			sessions
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string			true	"Workspace ID"
//	@Param			sid		path		string			true	"Session ID"
//	@Param			request	body		proto.Session	true	"Session mode"
//	@Success		200		{object}	proto.Session
//	@Failure		400		{object}	proto.Error
//	@Failure		404		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid}/mode [put]
func (c *controllerV1) handlePutWorkspaceSessionMode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := r.PathValue("sid")

	var request proto.Session
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	mode := session.Mode(request.Mode)
	switch mode {
	case session.ModeDefault, session.ModePlan:
	default:
		jsonError(w, http.StatusBadRequest, fmt.Sprintf("invalid session mode %q", request.Mode))
		return
	}

	saved, err := c.backend.SetSessionMode(r.Context(), id, sessionID, mode)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(saved)
	out.IsBusy = isSessionBusy(ws, saved.ID)
	out.AttachedClients = attachedClients(ws, saved.ID)
	jsonEncode(w, out)
}

// handleDeleteWorkspaceSession deletes a session.
//
//	@Summary		Delete session
//	@Tags			sessions
//	@Param			id	path	string	true	"Workspace ID"
//	@Param			sid	path	string	true	"Session ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid} [delete]
func (c *controllerV1) handlePostWorkspaceSessionArchive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	archived, err := c.backend.ArchiveSession(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	result := make([]proto.Session, len(archived))
	for index, current := range archived {
		result[index] = sessionToProto(current)
	}
	jsonEncode(w, result)
}

func (c *controllerV1) handlePostWorkspaceSessionUnarchive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	unarchived, err := c.backend.UnarchiveSession(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, sessionToProto(unarchived))
}

func (c *controllerV1) handlePostWorkspaceSessionDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	deleted, err := c.backend.DeleteSessionSubtree(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	result := make([]proto.Session, len(deleted))
	for index, current := range deleted {
		result[index] = sessionToProto(current)
	}
	jsonEncode(w, result)
}

func (c *controllerV1) handlePutWorkspaceSessionAnalysisEffort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := r.PathValue("sid")

	var request proto.Session
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	saved, err := c.backend.SetSessionAnalysisEffort(r.Context(), id, sessionID, request.AnalysisEffort)
	if err != nil {
		if strings.HasPrefix(err.Error(), "invalid analysis effort ") {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(saved)
	out.IsBusy = isSessionBusy(ws, saved.ID)
	out.AttachedClients = attachedClients(ws, saved.ID)
	jsonEncode(w, out)
}

func (c *controllerV1) handlePutWorkspaceSessionGoal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := r.PathValue("sid")

	var request proto.SessionGoalRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	var (
		saved session.Session
		err   error
	)
	switch request.Action {
	case "set":
		if strings.TrimSpace(request.Objective) == "" {
			jsonError(w, http.StatusBadRequest, "goal objective is required")
			return
		}
		saved, err = c.backend.SetSessionGoal(r.Context(), id, sessionID, request.Objective)
	case "status":
		if request.Generation <= 0 {
			jsonError(w, http.StatusBadRequest, "goal generation must be positive")
			return
		}
		status := session.GoalStatus(request.Status)
		switch status {
		case session.GoalStatusActive, session.GoalStatusPaused, session.GoalStatusBlocked, session.GoalStatusComplete:
		default:
			jsonError(w, http.StatusBadRequest, fmt.Sprintf("invalid goal status %q", request.Status))
			return
		}
		saved, err = c.backend.SetSessionGoalStatus(r.Context(), id, sessionID, request.Generation, status, request.Error)
	case "stop":
		if request.Generation <= 0 {
			jsonError(w, http.StatusBadRequest, "goal generation must be positive")
			return
		}
		saved, err = c.backend.StopSessionGoal(r.Context(), id, sessionID, request.Generation)
	case "clear":
		saved, err = c.backend.ClearSessionGoal(r.Context(), id, sessionID)
	default:
		jsonError(w, http.StatusBadRequest, fmt.Sprintf("invalid goal action %q", request.Action))
		return
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(saved)
	out.IsBusy = isSessionBusy(ws, saved.ID)
	out.AttachedClients = attachedClients(ws, saved.ID)
	jsonEncode(w, out)
}

func (c *controllerV1) handlePutWorkspaceSessionTitle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := r.PathValue("sid")

	var request proto.Session
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	saved, err := c.backend.RenameSession(r.Context(), id, sessionID, request.Title)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(saved)
	out.IsBusy = isSessionBusy(ws, saved.ID)
	out.AttachedClients = attachedClients(ws, saved.ID)
	jsonEncode(w, out)
}

func (c *controllerV1) handleDeleteWorkspaceSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := c.backend.DeleteSession(r.Context(), id, sid); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceSessionUserMessages returns user messages for a session.
//
//	@Summary		Get user messages for session
//	@Tags			sessions
//	@Produce		json
//	@Param			id	path		string			true	"Workspace ID"
//	@Param			sid	path		string			true	"Session ID"
//	@Success		200	{array}		proto.Message
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid}/messages/user [get]
func (c *controllerV1) handleGetWorkspaceSessionUserMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	messages, err := c.backend.ListUserMessages(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, messagesToProto(messages))
}

// handleGetWorkspaceAllUserMessages returns all user messages across sessions.
//
//	@Summary		Get all user messages for workspace
//	@Tags			workspaces
//	@Produce		json
//	@Param			id	path		string			true	"Workspace ID"
//	@Success		200	{array}		proto.Message
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/messages/user [get]
func (c *controllerV1) handleGetWorkspaceAllUserMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	messages, err := c.backend.ListAllUserMessages(r.Context(), id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, messagesToProto(messages))
}

// handleGetWorkspaceSessionFileTrackerFiles lists files read in a session.
//
//	@Summary		List tracked files for session
//	@Tags			filetracker
//	@Produce		json
//	@Param			id	path		string		true	"Workspace ID"
//	@Param			sid	path		string		true	"Session ID"
//	@Success		200	{array}		string
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid}/filetracker/files [get]
func (c *controllerV1) handleGetWorkspaceSessionFileTrackerFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	files, err := c.backend.FileTrackerListReadFiles(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, files)
}

// handlePostWorkspaceFileTrackerRead records a file read event.
//
//	@Summary		Record file read
//	@Tags			filetracker
//	@Accept			json
//	@Param			id		path	string							true	"Workspace ID"
//	@Param			request	body	proto.FileTrackerReadRequest	true	"File tracker read request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/filetracker/read [post]
func (c *controllerV1) handlePostWorkspaceFileTrackerRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req proto.FileTrackerReadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	if err := c.backend.FileTrackerRecordRead(r.Context(), id, req.SessionID, req.Path); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceFileTrackerLastRead returns the last read time for a file.
//
//	@Summary		Get last read time for file
//	@Tags			filetracker
//	@Produce		json
//	@Param			id			path		string	true	"Workspace ID"
//	@Param			session_id	query		string	false	"Session ID"
//	@Param			path		query		string	true	"File path"
//	@Success		200			{object}	object
//	@Failure		404			{object}	proto.Error
//	@Failure		500			{object}	proto.Error
//	@Router			/workspaces/{id}/filetracker/lastread [get]
func (c *controllerV1) handleGetWorkspaceFileTrackerLastRead(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.URL.Query().Get("session_id")
	path := r.URL.Query().Get("path")

	t, err := c.backend.FileTrackerLastReadTime(r.Context(), id, sid, path)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, t)
}

// handlePostWorkspaceLSPStart starts an LSP server for a path.
//
//	@Summary		Start LSP server
//	@Tags			lsp
//	@Accept			json
//	@Param			id		path	string					true	"Workspace ID"
//	@Param			request	body	proto.LSPStartRequest	true	"LSP start request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/lsps/start [post]
func (c *controllerV1) handlePostWorkspaceLSPStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req proto.LSPStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	if err := c.backend.LSPStart(r.Context(), id, req.Path); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceLSPStopAll stops all LSP servers.
//
//	@Summary		Stop all LSP servers
//	@Tags			lsp
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/lsps/stop [post]
func (c *controllerV1) handlePostWorkspaceLSPStopAll(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := c.backend.LSPStopAll(r.Context(), id); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceAgent returns agent info for a workspace.
//
//	@Summary		Get agent info
//	@Tags			agent
//	@Produce		json
//	@Param			id	path		string			true	"Workspace ID"
//	@Success		200	{object}	proto.AgentInfo
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent [get]
func (c *controllerV1) handleGetWorkspaceAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	info, err := c.backend.GetAgentInfo(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, info)
}

func (c *controllerV1) handleGetWorkspaceAgentInstructions(w http.ResponseWriter, r *http.Request) {
	snapshot, err := c.backend.GetAgentInstructions(r.Context(), r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, snapshot)
}

// handlePostWorkspaceAgent sends a message to the agent.
//
//	@Summary		Send message to agent
//	@Tags			agent
//	@Accept			json
//	@Param			id		path	string				true	"Workspace ID"
//	@Param			request	body	proto.AgentMessage	true	"Agent message"
//	@Success		202
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		409	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent [post]
func (c *controllerV1) handlePostWorkspaceAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var msg proto.AgentMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	// The run's lifetime is detached from the prompting client's HTTP
	// request: SendMessage validates and accepts the prompt, dispatches
	// the run on a goroutine bound to the workspace context, and returns
	// immediately. A dropping its TCP connection (network blip, TUI
	// restart) or B canceling the session via the explicit cancel
	// endpoint can no longer tear down a turn that other subscribed
	// clients are still watching. Only the explicit cancel endpoint
	// should be able to end a run.
	if err := c.backend.SendMessage(id, msg); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// handlePostWorkspaceAgentInit initializes the agent for a workspace.
//
//	@Summary		Initialize agent
//	@Tags			agent
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/init [post]
func (c *controllerV1) handlePostWorkspaceAgentInit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req proto.AgentInitRequest
	if r.Body != nil && r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			c.server.logError(r, "Failed to decode agent init request", "error", err)
			jsonError(w, http.StatusBadRequest, "failed to decode request")
			return
		}
	}

	if err := c.backend.InitAgent(r.Context(), id, req.Interactive); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentUpdate updates the agent for a workspace.
//
//	@Summary		Update agent
//	@Tags			agent
//	@Accept			json
//	@Param			id		path	string					true	"Workspace ID"
//	@Param			request	body	proto.AgentUpdateRequest	true	"Agent update request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/update [post]
func (c *controllerV1) handlePostWorkspaceAgentUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req proto.AgentUpdateRequest
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode agent update request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	if err := req.State.Validate(); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := c.backend.UpdateAgent(r.Context(), id, req.State); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (c *controllerV1) handlePostWorkspaceAgentDefinition(w http.ResponseWriter, r *http.Request) {
	var request proto.CreateAgentDefinitionRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	path, err := c.backend.CreateAgentDefinition(r.PathValue("id"), request)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	jsonEncode(w, proto.CreateAgentDefinitionResponse{Path: path})
}

// handleGetWorkspaceAgentSession returns a specific agent session.
//
//	@Summary		Get agent session
//	@Tags			agent
//	@Produce		json
//	@Param			id	path		string				true	"Workspace ID"
//	@Param			sid	path		string				true	"Session ID"
//	@Success		200	{object}	proto.AgentSession
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid} [get]
func (c *controllerV1) handleGetWorkspaceAgentSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	agentSession, err := c.backend.GetAgentSession(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, agentSession)
}

// handlePostWorkspaceAgentSessionCancel cancels a running agent session.
//
//	@Summary		Cancel agent session
//	@Tags			agent
//	@Param			id	path	string	true	"Workspace ID"
//	@Param			sid	path	string	true	"Session ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/cancel [post]
func (c *controllerV1) handlePostWorkspaceAgentSessionCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := c.backend.CancelSession(id, sid); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleGetWorkspaceAgentSessionPromptQueued returns whether a queued prompt exists.
//
//	@Summary		Get queued prompt status
//	@Tags			agent
//	@Produce		json
//	@Param			id	path		string	true	"Workspace ID"
//	@Param			sid	path		string	true	"Session ID"
//	@Success		200	{object}	object
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/prompts/queued [get]
func (c *controllerV1) handleGetWorkspaceAgentSessionPromptQueued(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	queued, err := c.backend.QueuedPrompts(id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, queued)
}

// handlePostWorkspaceAgentSessionPromptClear clears the prompt queue for a session.
//
//	@Summary		Clear prompt queue
//	@Tags			agent
//	@Param			id	path	string	true	"Workspace ID"
//	@Param			sid	path	string	true	"Session ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/prompts/clear [post]
func (c *controllerV1) handlePostWorkspaceAgentSessionPromptClear(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := c.backend.ClearQueue(id, sid); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceAgentSessionSummarize summarizes a session.
//
//	@Summary		Summarize session
//	@Tags			agent
//	@Param			id	path	string	true	"Workspace ID"
//	@Param			sid	path	string	true	"Session ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/summarize [post]
func (c *controllerV1) handlePostWorkspaceAgentSessionSummarize(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	if err := c.backend.SummarizeSession(r.Context(), id, sid); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handlePostWorkspaceSessionRewind rewinds a session to a given message.
//
//	@Summary		Rewind session
//	@Tags			sessions
//	@Param			id	path	string	true	"Workspace ID"
//	@Param			sid	path	string	true	"Session ID"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/sessions/{sid}/rewind [post]
func (c *controllerV1) handlePostWorkspaceSessionRewind(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	var req struct {
		MessageID    string `json:"message_id"`
		Summarize    bool   `json:"summarize"`
		RestoreFiles bool   `json:"restore_files"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.handleError(w, r, err)
		return
	}
	if err := c.backend.RewindSession(r.Context(), id, sid, req.MessageID, req.Summarize, req.RestoreFiles); err != nil {
		c.handleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (c *controllerV1) handlePostWorkspaceSessionRollback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MessageID string `json:"message_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.handleError(w, r, err)
		return
	}
	result, err := c.backend.RollbackSession(r.Context(), r.PathValue("id"), r.PathValue("sid"), req.MessageID)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.SessionRollbackResponse{Session: sessionToProto(result.Session), Messages: messagesToProto(result.Messages)})
}

// handlePostWorkspaceSessionFork creates a persisted, independent copy of a session.
func (c *controllerV1) handlePostWorkspaceSessionFork(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	upToMessageID := r.URL.Query().Get("up_to_message_id")
	var recordOrigin bool
	switch r.URL.Query().Get("record_origin") {
	case "", "false":
		recordOrigin = false
	case "true":
		recordOrigin = true
	default:
		http.Error(w, "record_origin must be true or false", http.StatusBadRequest)
		return
	}
	var forked session.Session
	var err error
	if upToMessageID != "" {
		forked, err = c.backend.ForkSessionAt(r.Context(), id, sid, upToMessageID, recordOrigin)
	} else if recordOrigin {
		forked, err = c.backend.ForkSessionWithOrigin(r.Context(), id, sid)
	} else {
		forked, err = c.backend.ForkSession(r.Context(), id, sid)
	}
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	ws, _ := c.backend.GetWorkspace(id)
	out := sessionToProto(forked)
	out.IsBusy = isSessionBusy(ws, forked.ID)
	out.AttachedClients = attachedClients(ws, forked.ID)
	jsonEncode(w, out)
}

// handlePostWorkspaceAgentSessionSuggest predicts the next user message.
//
//	@Summary		Suggest next prompt
//	@Tags			agent
//	@Param			id	path	string	true	"Workspace ID"
//	@Param			sid	path	string	true	"Session ID"
//	@Success		200
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/suggest [post]
func (c *controllerV1) handlePostWorkspaceAgentSessionSuggest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	suggestion, err := c.backend.SuggestPrompt(r.Context(), id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	jsonEncode(w, map[string]string{"suggestion": suggestion})
}

// @Summary		Control foreground waits
// @Description	GET requires session_id and returns the available count. POST with session_id detaches Bash, agent, and task-output waits and returns count. Legacy POST without session_id detaches foreground shells and returns detached.
// @Tags			agent
// @Param			id	path	string	true	"Workspace ID"
// @Param			session_id	query	string	false	"Session ID; required for GET"
// @Success		200	{object}	map[string]int
// @Failure		404	{object}	proto.Error
// @Failure		500	{object}	proto.Error
// @Router			/workspaces/{id}/agent/jobs/detach [post]
// @Router			/workspaces/{id}/agent/jobs/detach [get]
func (c *controllerV1) handlePostWorkspaceAgentJobsDetach(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.Method == http.MethodGet || r.URL.Query().Has("session_id") {
		sessionID := r.URL.Query().Get("session_id")
		if sessionID == "" {
			http.Error(w, "session_id is required", http.StatusBadRequest)
			return
		}
		count, err := c.backend.ForegroundTaskControl(id, sessionID, r.Method == http.MethodPost)
		if err != nil {
			c.handleError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		jsonEncode(w, map[string]int{"count": count})
		return
	}
	n, err := c.backend.DetachForegroundJobs(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	jsonEncode(w, map[string]int{"detached": n})
}

// handlePostWorkspaceAgentSessionShell runs a shell command in the workspace.
//
//	@Summary		Run shell command
//	@Tags			agent
//	@Accept			json
//	@Produce		json
//	@Param			id		path		string						true	"Workspace ID"
//	@Param			sid		path		string						true	"Session ID"
//	@Param			request	body		proto.ShellCommandRequest	true	"Shell command"
//	@Success		200		{object}	proto.ShellCommandResponse
//	@Failure		400		{object}	proto.Error
//	@Failure		404		{object}	proto.Error
//	@Failure		500		{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/shell [post]
func (c *controllerV1) handlePostWorkspaceAgentSessionShell(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")

	var req proto.ShellCommandRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}
	req.SessionID = sid

	resp, err := c.backend.RunShellCommand(r.Context(), id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, resp)
}

// handleGetWorkspaceAgentSessionPromptList returns the list of queued prompts.
//
//	@Summary		List queued prompts
//	@Tags			agent
//	@Produce		json
//	@Param			id	path		string		true	"Workspace ID"
//	@Param			sid	path		string		true	"Session ID"
//	@Success		200	{array}		proto.QueuedPrompt
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/agent/sessions/{sid}/prompts/list [get]
func (c *controllerV1) handleGetWorkspaceAgentSessionPromptList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sid := r.PathValue("sid")
	prompts, err := c.backend.QueuedPromptsList(id, sid)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, prompts)
}

// handleGetWorkspaceAgentDefaultSmallModel returns the default small model for a provider.
//
//	@Summary		Get default small model
//	@Tags			agent
//	@Produce		json
//	@Param			id			path		string	true	"Workspace ID"
//	@Param			provider_id	query		string	false	"Provider ID"
//	@Success		200			{object}	object
//	@Failure		404			{object}	proto.Error
//	@Failure		500			{object}	proto.Error
//	@Router			/workspaces/{id}/agent/default-small-model [get]
func (c *controllerV1) handleGetWorkspaceAgentDefaultSmallModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	providerID := r.URL.Query().Get("provider_id")
	model, err := c.backend.GetDefaultSmallModel(id, providerID)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, model)
}

// handlePostWorkspacePermissionsGrant grants a permission request.
//
//	@Summary		Grant permission
//	@Tags			permissions
//	@Accept			json
//	@Param			id		path	string				true	"Workspace ID"
//	@Param			request	body	proto.PermissionGrant	true	"Permission grant"
//	@Success		200	{object}	proto.PermissionGrantResponse
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/permissions/grant [post]
func (c *controllerV1) handlePostWorkspacePermissionsGrant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req proto.PermissionGrant
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	resolved, err := c.backend.GrantPermission(id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.PermissionGrantResponse{Resolved: resolved})
}

func (c *controllerV1) handleGetWorkspacePending(w http.ResponseWriter, r *http.Request) {
	ws, err := c.backend.GetWorkspace(r.PathValue("id"))
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, map[string]any{"permission": ws.Permissions.Pending(), "question": ws.Questions.Pending()})
}

// handlePostWorkspaceQuestionsAnswer submits answers for a batch question.
//
//	@Summary		Answer question batch
//	@Tags			questions
//	@Accept			json
//	@Param			id		path	string						true	"Workspace ID"
//	@Param			request	body	proto.QuestionAnswer	true	"Question batch answer"
//	@Success		200	{object}	proto.QuestionAnswerResponse
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/questions/answer [post]
func (c *controllerV1) handlePostWorkspaceQuestionsAnswer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req proto.QuestionAnswer
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	resolved, err := c.backend.AnswerQuestion(id, req)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.QuestionAnswerResponse{Resolved: resolved})
}

// handlePostWorkspaceQuestionsCancel cancels the pending question
// batch for a workspace.
//
//	@Summary		Cancel question batch
//	@Tags			questions
//	@Param			id	path	string	true	"Workspace ID"
//	@Success		200	{object}	proto.QuestionAnswerResponse
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/questions/cancel [post]
func (c *controllerV1) handlePostWorkspaceQuestionsCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	cancelled, err := c.backend.CancelQuestion(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.QuestionAnswerResponse{Resolved: cancelled})
}

// handlePostWorkspacePermissionsSkip sets whether to skip permission prompts.
//
//	@Summary		Set skip permissions
//	@Tags			permissions
//	@Accept			json
//	@Param			id		path	string						true	"Workspace ID"
//	@Param			request	body	proto.PermissionSkipRequest	true	"Permission skip request"
//	@Success		200
//	@Failure		400	{object}	proto.Error
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/permissions/skip [post]
func (c *controllerV1) handlePostWorkspacePermissionsSkip(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req proto.PermissionSkipRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		c.server.logError(r, "Failed to decode request", "error", err)
		jsonError(w, http.StatusBadRequest, "failed to decode request")
		return
	}

	if err := c.backend.SetPermissionsSkip(id, req.Skip); err != nil {
		c.handleError(w, r, err)
		return
	}
}

// handleGetWorkspacePermissionsSkip returns whether permission prompts are skipped.
//
//	@Summary		Get skip permissions status
//	@Tags			permissions
//	@Produce		json
//	@Param			id	path		string						true	"Workspace ID"
//	@Success		200	{object}	proto.PermissionSkipRequest
//	@Failure		404	{object}	proto.Error
//	@Failure		500	{object}	proto.Error
//	@Router			/workspaces/{id}/permissions/skip [get]
func (c *controllerV1) handleGetWorkspacePermissionsSkip(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	skip, err := c.backend.GetPermissionsSkip(id)
	if err != nil {
		c.handleError(w, r, err)
		return
	}
	jsonEncode(w, proto.PermissionSkipRequest{Skip: skip})
}

// handleError maps backend errors to HTTP status codes and writes the
// JSON error response.
//
// Runtime cancellation of an agent run no longer reaches here for the
// agent-prompt path: SendMessage is fire-and-forget (the handler returns
// 202 before the run starts) and Backend.runAgent swallows
// context.Canceled, surfacing the FinishReasonCanceled marker to the workspace channel
// subscribers instead. The remaining callers pass synchronous backend
// errors, so context.Canceled gets no special case and would fall through
// to the default 500 like any other unexpected error.
func (c *controllerV1) handleError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, backend.ErrInvalidClientRuntime), errors.Is(err, config.ErrClientRuntimeManaged):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrWorkspaceAuthority):
		status = http.StatusForbidden
	case errors.Is(err, backend.ErrRuntimeConflict),
		errors.Is(err, config.ErrRemoteRuntimeRevision),
		errors.Is(err, agent.ErrSessionBusy),
		errors.Is(err, agent.ErrSessionMutationInProgress),
		errors.Is(err, backend.ErrSessionActiveWriter),
		errors.Is(err, session.ErrGoalChanged),
		errors.Is(err, session.ErrAlreadyArchived),
		errors.Is(err, session.ErrNotArchived):
		status = http.StatusConflict
	case errors.Is(err, backend.ErrWorkspaceNotFound):
		status = http.StatusNotFound
	case errors.Is(err, backend.ErrLSPClientNotFound):
		status = http.StatusNotFound
	case errors.Is(err, backend.ErrAgentNotInitialized):
		status = http.StatusBadRequest
	case errors.Is(err, agent.ErrInvalidAgentDefinition):
		status = http.StatusBadRequest
	case errors.Is(err, agent.ErrAgentDefinitionExists):
		status = http.StatusConflict
	case errors.Is(err, backend.ErrPathRequired), errors.Is(err, backend.ErrInvalidFileSearch):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrInvalidPermissionAction):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrUnknownCommand):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrInvalidClientID):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrSessionSelectionInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, backend.ErrSessionSelectionConflict):
		status = http.StatusConflict
	case errors.Is(err, backend.ErrClientNotAttached):
		// 409, not 404: the workspace exists, the caller just has no live
		// stream yet. A 404 here is indistinguishable from "workspace
		// gone" and would trip clients that treat 404 as the trigger for
		// workspace recovery.
		status = http.StatusConflict
	case errors.Is(err, backend.ErrWorkspaceClosing),
		errors.Is(err, backend.ErrWorkspaceInUse),
		errors.Is(err, backend.ErrServerNotIdle),
		errors.Is(err, backend.ErrClientRetired):
		status = http.StatusConflict
	case errors.Is(err, backend.ErrServerShuttingDown):
		// 503, not 409: the request is not wrong, this process is just
		// leaving. Clients retry against its replacement.
		status = http.StatusServiceUnavailable
	}
	c.server.logError(r, err.Error())
	jsonError(w, status, err.Error())
}

func jsonEncode(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	data, err = redact.JSON(data)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_, _ = w.Write(data)
}

func jsonError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	jsonEncode(w, proto.Error{Message: message})
}
