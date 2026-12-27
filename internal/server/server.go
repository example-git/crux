package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/example-git/crux/internal/attachmenthttp"
	"github.com/example-git/crux/internal/backend"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/fsext"
	cruxlog "github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/terminalhttp"
)

// maxUnixSocketPathLen is the maximum length of a Unix domain socket
// path. The macOS sun_path field is 104 bytes; Linux allows 108. We
// use 104 so the resulting path is portable across both platforms.
const maxUnixSocketPathLen = 104

// socketDir returns the directory used for the Crux Unix socket.
// It prefers $XDG_RUNTIME_DIR when set (systemd's per-user runtime
// directory on Linux), and otherwise falls back to [os.TempDir],
// which resolves to the per-user private $TMPDIR on macOS and to
// /tmp on Linux.
func socketDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return os.TempDir()
}

// ErrServerClosed is returned when the server is closed.
var ErrServerClosed = http.ErrServerClosed

// ParseHostURL parses a host URL into a [url.URL].
func ParseHostURL(host string) (*url.URL, error) {
	proto, addr, ok := strings.Cut(host, "://")
	if !ok {
		return nil, fmt.Errorf("invalid host format: %s", host)
	}

	var basePath string
	if proto == "tcp" {
		parsed, err := url.Parse("tcp://" + addr)
		if err != nil {
			return nil, fmt.Errorf("invalid tcp address: %v", err)
		}
		addr = parsed.Host
		basePath = parsed.Path
	}
	return &url.URL{
		Scheme: proto,
		Host:   addr,
		Path:   basePath,
	}, nil
}

// DefaultHost returns the default server host.
//
// On Windows the address is a named pipe under \\.\pipe\. On Unix
// platforms the socket lives in the per-user runtime directory
// returned by [socketDir] and is named crux-<uid>.sock, falling
// back to crux.sock when the current uid cannot be determined. If
// the composed path would exceed [maxUnixSocketPathLen] bytes (the
// macOS sun_path limit), we fall back to /tmp/crux-<uid>.sock so
// the socket remains bindable.
func DefaultHost() string {
	sock := "crux.sock"
	usr, err := user.Current()
	if err == nil && usr.Uid != "" {
		sock = fmt.Sprintf("crux-%s.sock", usr.Uid)
	}
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("npipe:////./pipe/%s", sock)
	}
	path := filepath.Join(socketDir(), sock)
	if len(path) > maxUnixSocketPathLen {
		path = filepath.Join("/tmp", sock)
	}
	return "unix://" + path
}

// Server represents a Crux server bound to a specific address.
type Server struct {
	// Addr can be a TCP address, a Unix socket path, or a Windows named pipe.
	Addr    string
	network string

	h                   *http.Server
	ln                  net.Listener
	tlsConfig           *tls.Config
	clientAuthorization *connection.ClientAuthorization

	backend        *backend.Backend
	logger         *slog.Logger
	workspaceRoots []string
}

// SetLogger sets the logger for the server.
func (s *Server) SetLogger(logger *slog.Logger) {
	s.logger = logger
}

// Backend returns the server's backend. Intended for integration tests
// that drive lifecycle transitions (detach, grace tuning) against a live
// HTTP surface.
func (s *Server) Backend() *backend.Backend {
	return s.backend
}

func (s *Server) EnableNetworkAuth(ctx context.Context) error {
	if s.network != "tcp" {
		return errors.New("network authentication is only available for TCP servers")
	}
	tlsConfig, authorization, err := connection.ServerTLSConfigWithAuthorization(ctx)
	if err != nil {
		return err
	}
	if err := authorization.StartLive(ctx, s.backend.AdmitPrincipal, s.backend.RevokePrincipal); err != nil {
		return err
	}
	s.tlsConfig = tlsConfig
	s.clientAuthorization = authorization
	if s.remoteManagement() {
		s.backend.SetPersistent(true)
	}
	return nil
}

func (s *Server) SetWorkspaceRoots(paths []string) error {
	home, err := os.UserHomeDir()
	if err != nil && len(paths) == 0 {
		return fmt.Errorf("resolve home directory: %w", err)
	}
	candidates := make([]string, 0, len(paths)+1)
	if home != "" {
		candidates = append(candidates, home)
	}
	candidates = append(candidates, paths...)
	roots := make([]string, 0, len(candidates))
	seen := make(map[string]struct{}, len(candidates))
	for _, path := range candidates {
		canonical, canonicalErr := fsext.CanonicalPath(path)
		if canonicalErr != nil {
			return fmt.Errorf("resolve workspace root %q: %w", path, canonicalErr)
		}
		info, statErr := os.Stat(canonical)
		if statErr != nil {
			return fmt.Errorf("access workspace root %q: %w", path, statErr)
		}
		if !info.IsDir() {
			return fmt.Errorf("workspace root %q is not a directory", path)
		}
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		roots = append(roots, canonical)
	}
	s.workspaceRoots = roots
	return nil
}

func (s *Server) remoteManagement() bool {
	if s.network != "tcp" {
		return false
	}
	host := s.Addr
	if parsedHost, _, err := net.SplitHostPort(s.Addr); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback())
}

func (s *Server) authenticatedManagementRequest(r *http.Request) bool {
	return !s.remoteManagement() || (r.TLS != nil && len(r.TLS.PeerCertificates) > 0)
}

func (s *Server) localClientAuthority() bool {
	return s.tlsConfig == nil && !s.remoteManagement()
}

func (s *Server) clientRuntimeOnly() bool {
	return s.remoteManagement()
}

func IsLoopbackHost(hostURL *url.URL) bool {
	if hostURL.Scheme != "tcp" {
		return true
	}
	hostname := hostURL.Hostname()
	ip := net.ParseIP(hostname)
	return strings.EqualFold(hostname, "localhost") || (ip != nil && ip.IsLoopback())
}

// DefaultServer returns a new [Server] with the default address.
func DefaultServer(cfg *config.ConfigStore) *Server {
	hostURL, err := ParseHostURL(DefaultHost())
	if err != nil {
		panic("invalid default host")
	}
	return NewServer(cfg, hostURL.Scheme, hostURL.Host)
}

// NewServer creates a new [Server] with the given network and address.
func NewServer(cfg *config.ConfigStore, network, address string) *Server {
	s := new(Server)
	s.Addr = address
	s.network = network

	// The backend is created with a shutdown callback that triggers
	// a graceful server shutdown (e.g. when the last workspace is
	// removed).
	s.backend = backend.New(context.Background(), cfg, func() {
		go func() {
			slog.Info("Shutting down server...")
			if err := s.Shutdown(context.Background()); err != nil {
				slog.Error("Failed to shutdown server", "error", err)
			}
		}()
	})
	if s.clientRuntimeOnly() {
		s.backend.RequireClientRuntime()
	}
	if err := s.SetWorkspaceRoots(nil); err != nil {
		slog.Warn("Failed to configure default workspace root", "error", err)
	}
	s.installHandler()
	if network == "tcp" {
		s.h.Addr = address
	}
	return s
}

// installHandler builds the protocol/router around s.backend and
// assigns the resulting http.Server to s.h. Extracted from
// [NewServer] so test harnesses can wire a Server around a
// pre-constructed backend.
func (s *Server) installHandler() {
	var p http.Protocols
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	c := &controllerV1{backend: s.backend, server: s}
	s.backend.SetClientLLMRelayFactory(c.clientLLMRelayForWorkspace)
	mux := http.NewServeMux()
	route := func(pattern string, handler http.HandlerFunc) { mux.HandleFunc(pattern, s.authorizeRoute(handler)) }
	route("GET /v1/health", c.handleGetHealth)
	route("GET /v1/authorization", c.handleGetAuthorization)
	route("GET /v1/version", c.handleGetVersion)
	route("GET /v1/runtime-capabilities", c.handleGetRemoteRuntimeCapabilities)
	route("GET /v1/peer-channel", c.handleGetPeerChannel)
	route("GET /v1/workspaces/{id}/channel", c.handleGetWorkspaceChannel)
	route("GET /v1/plugins", c.handleGetPlugins)
	route("GET /v1/config", c.handleGetConfig)
	route("GET /v1/config-view", c.handleGetConfigReadView)
	route("POST /v1/client-settings", c.handlePostClientSettings)
	route("GET /v1/config-requirements", c.handleGetConfigRequirements)
	route("POST /v1/control", c.handlePostControl)
	route("DELETE /v1/clients/{client_id}", c.handleDeleteClient)
	route("GET /v1/browser", c.handleGetBrowser)
	route("GET /v1/project-sessions", c.handleGetProjectSessions)
	route("POST /v1/browser/create", c.handlePostWorkspaceDirectory)
	route("GET /v1/workspaces", c.handleGetWorkspaces)
	route("POST /v1/workspaces", c.handlePostWorkspaces)
	route("DELETE /v1/workspaces/{id}", c.handleDeleteWorkspaces)
	route("DELETE /v1/workspaces/{id}/idle", c.handleDeleteIdleWorkspace)
	route("POST /v1/workspaces/{id}/current-session", c.handlePostWorkspaceCurrentSession)
	route("GET /v1/workspaces/{id}", c.handleGetWorkspace)
	route("GET /v1/workspaces/{id}/config", c.handleGetWorkspaceConfig)
	route("GET /v1/workspaces/{id}/config-view", c.handleGetConfigReadView)
	route("GET /v1/workspaces/{id}/tool-catalog", c.handleGetWorkspaceToolCatalog)
	route("GET /v1/workspaces/{id}/storage", c.handleGetWorkspaceStorage)
	route("POST /v1/workspaces/{id}/storage/cleanup", c.handlePostWorkspaceStorageCleanup)
	route("GET /v1/workspaces/{id}/stats", c.handleGetWorkspaceStats)
	route("POST /v1/workspaces/{id}/files/search", c.handlePostWorkspaceFileSearch)
	route("POST /v1/workspaces/{id}/files/search/sessions/start", c.handlePostWorkspaceFileSearchSessionStart)
	route("POST /v1/workspaces/{id}/files/search/sessions/begin", c.handlePostWorkspaceFileSearchSessionBegin)
	route("POST /v1/workspaces/{id}/files/search/sessions/complete", c.handlePostWorkspaceFileSearchSessionComplete)
	route("POST /v1/workspaces/{id}/files/search/sessions/stop", c.handlePostWorkspaceFileSearchSessionStop)
	route("POST /v1/files/search/owners/close", c.handlePostWorkspaceFileSearchOwnerClose)
	route("GET /v1/workspaces/{id}/auth", c.handleGetWorkspaceProviderAuthentication)
	route("POST /v1/workspaces/{id}/auth/external", c.handlePostWorkspaceExternalAuthentication)
	route("POST /v1/workspaces/{id}/auth/accounts", c.handlePostWorkspaceProviderAccounts)
	route("POST /v1/workspaces/{id}/auth/switch", c.handlePostWorkspaceProviderSwitch)
	route("POST /v1/workspaces/{id}/auth/logout", c.handlePostWorkspaceProviderLogout)
	route("POST /v1/workspaces/{id}/auth/remove", c.handlePostWorkspaceProviderRemove)
	route("POST /v1/workspaces/{id}/auth/local-repair", c.handlePostWorkspaceLocalRepair)
	route("POST /v1/workspaces/{id}/auth/api-key/check", c.handlePostWorkspaceAPIKeyCheck)
	route("POST /v1/workspaces/{id}/auth/api-key/save", c.handlePostWorkspaceAPIKeySave)
	route("POST /v1/workspaces/{id}/auth/oauth/begin", c.handlePostWorkspaceOAuthLoginBegin)
	route("POST /v1/workspaces/{id}/auth/oauth/results", c.handlePostWorkspaceOAuthLoginResults)
	route("POST /v1/workspaces/{id}/auth/oauth/recover", c.handlePostWorkspaceOAuthLoginRecover)
	route("POST /v1/workspaces/{id}/auth/oauth/abandon", c.handlePostWorkspaceOAuthLoginAbandon)
	route("POST /v1/workspaces/{id}/auth/oauth/bind", c.handlePostWorkspaceOAuthLoginBind)
	route("POST /v1/workspaces/{id}/auth/oauth/code", c.handlePostWorkspaceOAuthLoginCode)
	route("POST /v1/workspaces/{id}/auth/oauth/wait", c.handlePostWorkspaceOAuthLoginWait)
	route("POST /v1/workspaces/{id}/auth/oauth/cancel", c.handlePostWorkspaceOAuthLoginCancel)
	route("POST /v1/workspaces/{id}/auth/oauth/complete", c.handlePostWorkspaceOAuthLoginComplete)
	route("GET /v1/workspaces/{id}/codebase-index", c.handleGetWorkspaceCodebaseIndex)
	route("POST /v1/workspaces/{id}/codebase-index", c.handlePostWorkspaceCodebaseIndex)
	route("GET /v1/workspaces/{id}/path-translation", c.handleGetWorkspacePathTranslation)
	route("POST /v1/workspaces/{id}/path-translation", c.handlePostWorkspacePathTranslation)
	route("GET /v1/workspaces/{id}/providers", c.handleGetWorkspaceProviders)
	route("GET /v1/workspaces/{id}/sessions", c.handleGetWorkspaceSessions)
	route("POST /v1/workspaces/{id}/sessions", c.handlePostWorkspaceSessions)
	route("GET /v1/workspaces/{id}/sessions/{sid}", c.handleGetWorkspaceSession)
	route("PUT /v1/workspaces/{id}/sessions/{sid}", c.handlePutWorkspaceSession)
	route("PUT /v1/workspaces/{id}/sessions/{sid}/mode", c.handlePutWorkspaceSessionMode)
	route("PUT /v1/workspaces/{id}/sessions/{sid}/analysis-effort", c.handlePutWorkspaceSessionAnalysisEffort)
	route("PUT /v1/workspaces/{id}/sessions/{sid}/goal", c.handlePutWorkspaceSessionGoal)
	route("PUT /v1/workspaces/{id}/sessions/{sid}/title", c.handlePutWorkspaceSessionTitle)
	route("POST /v1/workspaces/{id}/sessions/{sid}/archive", c.handlePostWorkspaceSessionArchive)
	route("POST /v1/workspaces/{id}/sessions/{sid}/unarchive", c.handlePostWorkspaceSessionUnarchive)
	route("POST /v1/workspaces/{id}/sessions/{sid}/delete", c.handlePostWorkspaceSessionDelete)
	route("DELETE /v1/workspaces/{id}/sessions/{sid}", c.handleDeleteWorkspaceSession)
	route("GET /v1/workspaces/{id}/sessions/{sid}/history", c.handleGetWorkspaceSessionHistory)
	route("POST /v1/workspaces/{id}/sessions/{sid}/rewind", c.handlePostWorkspaceSessionRewind)
	route("POST /v1/workspaces/{id}/sessions/{sid}/rollback", c.handlePostWorkspaceSessionRollback)
	route("POST /v1/workspaces/{id}/sessions/{sid}/fork", c.handlePostWorkspaceSessionFork)
	route("GET /v1/workspaces/{id}/sessions/{sid}/messages", c.handleGetWorkspaceSessionMessages)
	route("GET /v1/workspaces/{id}/sessions/{sid}/messages/user", c.handleGetWorkspaceSessionUserMessages)
	route("GET /v1/workspaces/{id}/messages/user", c.handleGetWorkspaceAllUserMessages)
	route("GET /v1/workspaces/{id}/sessions/{sid}/filetracker/files", c.handleGetWorkspaceSessionFileTrackerFiles)
	route("POST /v1/workspaces/{id}/filetracker/read", c.handlePostWorkspaceFileTrackerRead)
	route("GET /v1/workspaces/{id}/filetracker/lastread", c.handleGetWorkspaceFileTrackerLastRead)
	route("GET /v1/workspaces/{id}/lsps", c.handleGetWorkspaceLSPs)
	route("GET /v1/workspaces/{id}/lsps/{lsp}/diagnostics", c.handleGetWorkspaceLSPDiagnostics)
	route("POST /v1/workspaces/{id}/lsps/start", c.handlePostWorkspaceLSPStart)
	route("POST /v1/workspaces/{id}/lsps/stop", c.handlePostWorkspaceLSPStopAll)
	route("GET /v1/workspaces/{id}/pending", c.handleGetWorkspacePending)
	instructions := s.instructionFiles()
	route("GET /v1/workspaces/{id}/instructions", instructions)
	route("PUT /v1/workspaces/{id}/instructions", instructions)
	route("POST /v1/workspaces/{id}/files/attachment", attachmenthttp.Handler(s.backend))
	route("GET /v1/workspaces/{id}/terminal", terminalhttp.Handler(s.backend))
	route("GET /v1/workspaces/{id}/tmux-sessions", terminalhttp.Sessions())
	route("GET /v1/workspaces/{id}/permissions/skip", c.handleGetWorkspacePermissionsSkip)
	route("POST /v1/workspaces/{id}/permissions/skip", c.handlePostWorkspacePermissionsSkip)
	route("POST /v1/workspaces/{id}/permissions/grant", c.handlePostWorkspacePermissionsGrant)
	route("POST /v1/workspaces/{id}/questions/answer", c.handlePostWorkspaceQuestionsAnswer)
	route("POST /v1/workspaces/{id}/questions/cancel", c.handlePostWorkspaceQuestionsCancel)
	route("GET /v1/workspaces/{id}/agent", c.handleGetWorkspaceAgent)
	route("GET /v1/workspaces/{id}/agent/instructions", c.handleGetWorkspaceAgentInstructions)
	route("POST /v1/workspaces/{id}/agent", c.handlePostWorkspaceAgent)
	route("POST /v1/workspaces/{id}/agent/init", c.handlePostWorkspaceAgentInit)
	route("POST /v1/workspaces/{id}/agent/update", c.handlePostWorkspaceAgentUpdate)
	route("POST /v1/workspaces/{id}/agent/definitions", c.handlePostWorkspaceAgentDefinition)
	route("GET /v1/workspaces/{id}/agent/sessions/{sid}", c.handleGetWorkspaceAgentSession)
	route("POST /v1/workspaces/{id}/agent/sessions/{sid}/cancel", c.handlePostWorkspaceAgentSessionCancel)
	route("GET /v1/workspaces/{id}/agent/sessions/{sid}/prompts/queued", c.handleGetWorkspaceAgentSessionPromptQueued)
	route("GET /v1/workspaces/{id}/agent/sessions/{sid}/prompts/list", c.handleGetWorkspaceAgentSessionPromptList)
	route("POST /v1/workspaces/{id}/agent/sessions/{sid}/prompts/clear", c.handlePostWorkspaceAgentSessionPromptClear)
	route("POST /v1/workspaces/{id}/agent/sessions/{sid}/summarize", c.handlePostWorkspaceAgentSessionSummarize)
	route("POST /v1/workspaces/{id}/agent/sessions/{sid}/suggest", c.handlePostWorkspaceAgentSessionSuggest)
	route("GET /v1/workspaces/{id}/agent/jobs/detach", c.handlePostWorkspaceAgentJobsDetach)
	route("POST /v1/workspaces/{id}/agent/jobs/detach", c.handlePostWorkspaceAgentJobsDetach)
	route("POST /v1/workspaces/{id}/agent/sessions/{sid}/shell", c.handlePostWorkspaceAgentSessionShell)
	route("GET /v1/workspaces/{id}/agent/default-small-model", c.handleGetWorkspaceAgentDefaultSmallModel)
	route("POST /v1/workspaces/{id}/providers/usage", c.handlePostWorkspaceProviderUsage)
	route("GET /v1/workspaces/{id}/tasks", c.handleGetWorkspaceTasks)
	route("POST /v1/workspaces/{id}/tasks/{tid}/output", c.handlePostWorkspaceTaskOutput)
	route("POST /v1/workspaces/{id}/tasks/{tid}/log", c.handlePostWorkspaceTaskLog)
	route("POST /v1/workspaces/{id}/tasks/{tid}/message", c.handlePostWorkspaceTaskMessage)
	route("POST /v1/workspaces/{id}/tasks/{tid}/stop", c.handlePostWorkspaceTaskStop)
	route("POST /v1/workspaces/{id}/tasks/{tid}/restart", c.handlePostWorkspaceTaskRestart)
	route("POST /v1/workspaces/{id}/tasks/{tid}/continue", c.handlePostWorkspaceTaskContinue)
	route("GET /v1/workspaces/{id}/task-notifications", c.handleGetWorkspaceTaskNotifications)
	route("POST /v1/workspaces/{id}/task-notifications/{nid}/read", c.handlePostWorkspaceTaskNotificationRead)
	route("POST /v1/workspaces/{id}/config/set", c.handlePostWorkspaceConfigSet)
	route("POST /v1/workspaces/{id}/config/remove", c.handlePostWorkspaceConfigRemove)
	route("POST /v1/workspaces/{id}/config/reload", c.handlePostWorkspaceConfigReload)
	route("POST /v1/workspaces/{id}/config/model", c.handlePostWorkspaceConfigModel)
	route("POST /v1/workspaces/{id}/config/model-overrides", c.handlePostWorkspaceModelOverrides)
	route("PUT /v1/workspaces/{id}/config/provider-tooling", c.handlePutWorkspaceProviderTooling)
	route("DELETE /v1/workspaces/{id}/config/provider-tooling", c.handleDeleteWorkspaceProviderTooling)
	route("POST /v1/workspaces/{id}/config/runtime-control/resolve", c.handleResolveWorkspaceRuntimeControl)
	route("PUT /v1/workspaces/{id}/config/runtime-control", c.handlePutWorkspaceRuntimeControl)
	route("DELETE /v1/workspaces/{id}/config/runtime-control", c.handleDeleteWorkspaceRuntimeControl)
	route("POST /v1/workspaces/{id}/config/compact", c.handlePostWorkspaceConfigCompact)
	route("POST /v1/workspaces/{id}/config/provider-key", c.handlePostWorkspaceConfigProviderKey)
	route("POST /v1/workspaces/{id}/config/import-copilot", c.handlePostWorkspaceConfigImportCopilot)
	route("POST /v1/workspaces/{id}/config/refresh-oauth", c.handlePostWorkspaceConfigRefreshOAuth)
	route("GET /v1/workspaces/{id}/project/needs-init", c.handleGetWorkspaceProjectNeedsInit)
	route("POST /v1/workspaces/{id}/project/init", c.handlePostWorkspaceProjectInit)
	route("GET /v1/workspaces/{id}/project/init-prompt", c.handleGetWorkspaceProjectInitPrompt)
	route("GET /v1/workspaces/{id}/projects", c.handleGetWorkspaceProjects)
	route("POST /v1/workspaces/{id}/projects/selection", c.handlePostWorkspaceProjectSelection)
	route("GET /v1/workspaces/{id}/skills", c.handleGetWorkspaceSkills)
	route("POST /v1/workspaces/{id}/skills/catalog", c.handlePostWorkspaceSkillCatalog)
	route("POST /v1/workspaces/{id}/skills/read", c.handlePostWorkspaceSkillRead)
	route("POST /v1/workspaces/{id}/mcp/refresh-tools", c.handlePostWorkspaceMCPRefreshTools)
	route("POST /v1/workspaces/{id}/mcp/read-resource", c.handlePostWorkspaceMCPReadResource)
	route("GET /v1/workspaces/{id}/mcp/prompts", c.handleGetWorkspaceMCPPrompts)
	route("POST /v1/workspaces/{id}/mcp/get-prompt", c.handlePostWorkspaceMCPGetPrompt)
	route("GET /v1/workspaces/{id}/mcp/resources", c.handleGetWorkspaceMCPResources)
	route("GET /v1/workspaces/{id}/mcp/states", c.handleGetWorkspaceMCPStates)
	route("GET /v1/workspaces/{id}/mcp/pending-auth", c.handleGetWorkspaceMCPPendingAuth)
	route("GET /v1/workspaces/{id}/mcp/auth-url", c.handleGetWorkspaceMCPAuthURL)
	route("POST /v1/workspaces/{id}/mcp/auth", c.handlePostWorkspaceMCPAuth)
	route("POST /v1/workspaces/{id}/mcp/refresh-prompts", c.handlePostWorkspaceMCPRefreshPrompts)
	route("POST /v1/workspaces/{id}/mcp/refresh-resources", c.handlePostWorkspaceMCPRefreshResources)
	route("POST /v1/workspaces/{id}/mcp/docker/enable", c.handlePostWorkspaceMCPEnableDocker)
	route("POST /v1/workspaces/{id}/mcp/docker/disable", c.handlePostWorkspaceMCPDisableDocker)
	mux.Handle("/v1/docs/", swaggerDocsHandler())
	s.h = &http.Server{
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, authenticatedConnectionKey{}, conn)
		},
		Protocols:         &p,
		Handler:           cruxlog.TraceHTTPHandler(s.recoverHandler(s.loggingHandler(s.authorizeRequest(mux)))),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// Handler returns the server's HTTP handler. Exposed so test harnesses
// can wrap it in an httptest.Server without going through the
// production listener setup.
func (s *Server) Handler() http.Handler {
	return s.h.Handler
}

// Serve accepts incoming connections on the listener.
func (s *Server) Serve(ln net.Listener) error {
	return s.h.Serve(ln)
}

// ListenAndServe starts the server and begins accepting connections.
func (s *Server) ListenAndServe() error {
	if s.ln != nil {
		return fmt.Errorf("server already started")
	}
	ln, removedStale, err := listen(s.network, s.Addr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", s.Addr, err)
	}
	if removedStale && s.logger != nil {
		s.logger.Warn("Removed stale socket before binding", "address", s.Addr)
	}
	if s.tlsConfig != nil {
		ln = tls.NewListener(ln, s.tlsConfig)
	}
	return s.Serve(ln)
}

func (s *Server) closeListener() {
	if s.ln != nil {
		s.ln.Close()
		s.ln = nil
	}
}

// Close force closes all listeners and connections.
func (s *Server) Close() error {
	defer func() { s.closeListener() }()
	err := s.h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(err, s.clientAuthorization.CloseLive(ctx))
}

// Shutdown gracefully shuts down the server without interrupting active
// connections.
func (s *Server) Shutdown(ctx context.Context) error {
	defer func() { s.closeListener() }()
	return errors.Join(s.clientAuthorization.CloseLive(ctx), s.h.Shutdown(ctx))
}

func (s *Server) logDebug(r *http.Request, msg string, args ...any) {
	if s.logger != nil {
		s.logger.With(
			slog.String("method", r.Method),
			slog.String("url", r.URL.String()),
			slog.String("remote_addr", r.RemoteAddr),
		).Debug(msg, args...)
	}
}

func (s *Server) logError(r *http.Request, msg string, args ...any) {
	if s.logger != nil {
		s.logger.With(
			slog.String("method", r.Method),
			slog.String("url", r.URL.String()),
			slog.String("remote_addr", r.RemoteAddr),
		).Error(msg, args...)
	}
}
