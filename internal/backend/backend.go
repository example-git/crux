// Package backend provides transport-agnostic operations for managing
// workspaces, sessions, agents, permissions, and events. It is consumed
// by protocol-specific layers such as HTTP (server) and ACP.
package backend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/app"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/fsext"
	cruxlog "github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/projects"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providerauth"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/skills"
	"github.com/example-git/crux/internal/ui/util"
	"github.com/example-git/crux/internal/version"
	"github.com/google/uuid"
)

// Common errors returned by backend operations.
var (
	ErrWorkspaceNotFound        = errors.New("workspace not found")
	ErrLSPClientNotFound        = errors.New("LSP client not found")
	ErrAgentNotInitialized      = errors.New("agent coordinator not initialized")
	ErrPathRequired             = errors.New("path is required")
	ErrInvalidPermissionAction  = errors.New("invalid permission action")
	ErrUnknownCommand           = errors.New("unknown command")
	ErrInvalidClientID          = errors.New("invalid client_id")
	ErrClientNotAttached        = errors.New("client not attached")
	ErrSessionSelectionInvalid  = errors.New("current-session generation must be positive")
	ErrSessionSelectionConflict = errors.New("current-session generation conflicts with an accepted selection")
	ErrWorkspaceClosing         = errors.New("workspace closing")
	ErrWorkspaceInUse           = errors.New("workspace has connected clients")
	ErrServerShuttingDown       = errors.New("server is shutting down")
	ErrServerNotIdle            = errors.New("server is hosting live workspaces")
	ErrClientRetired            = errors.New("client has been retired")
	ErrPluginStatusUnavailable  = errors.New("provider plugin status unavailable")
	ErrChannelOptInMismatch     = errors.New("requested channels differ from the existing workspace; channels are an explicit opt-in and are not shared across duplicate creates")
)

// DefaultCreateGrace is the window in which a client must open a workspace channel
// stream after creating a workspace before its creation hold is
// released. Exposed as a package variable so tests can shorten it.
var DefaultCreateGrace = 30 * time.Second

// DefaultIdleShutdownDelay is how long the server stays alive after its
// last workspace is released before it shuts itself down. The delay
// exists so a client that closes one session and opens another moments
// later (the same directory or a different one) reuses the still-running
// server instead of racing its shutdown: with an immediate shutdown the
// new client can attach to — or create a workspace on — a server that is
// already tearing down, and then observe its coder agent as "offline".
// Any workspace create within the window cancels the pending shutdown.
// Overridable via CRUX_SERVER_IDLE_TIMEOUT (seconds; 0 restores the
// old shut-down-immediately behavior).
var DefaultIdleShutdownDelay = 60 * time.Second

// DefaultDetachGrace is how long a client's claim on a workspace survives
// after its last workspace channel drops without an explicit release. The stream
// is the client's refcount claim, so tearing the workspace down the instant
// it closes turns any momentary drop (a hiccup, a suspended laptop, a proxy
// timeout) into a permanently lost workspace: the client's reconnect comes
// back milliseconds later to an ID the server no longer knows. A client
// that released its claim first (a clean exit) skips the grace. Overridable
// via CRUX_SERVER_DETACH_GRACE (seconds; 0 restores immediate teardown).
var DefaultDetachGrace = 10 * time.Second

// ShutdownFunc is called when the backend needs to trigger a server
// shutdown (e.g. when the last workspace is removed).
type ShutdownFunc func()

// Backend provides transport-agnostic business logic for the Crux
// server. It manages workspaces and delegates to [app.App] services.
//
// Locking order: when both [Backend.mu] and [Workspace.clientsMu] are
// held at once, [Backend.mu] is acquired first. Detach paths
// ([detachStream], [releaseHoldLocked], [expireHold]) only hold
// [Workspace.clientsMu] briefly, drop it, then call [teardown] which
// takes [Backend.mu] (and then re-takes [Workspace.clientsMu] to
// re-check that the workspace has not been re-claimed). This avoids
// the AB/BA hazard with [CreateWorkspace], which holds [Backend.mu]
// while calling [registerClient] so that a workspace cannot be torn
// down beneath it.
type workspaceCreationFlight struct {
	done  chan struct{}
	err   error
	retry bool
}

type Backend struct {
	workspaces *csync.Map[string, *Workspace]
	// pathIndex maps a resolved absolute workspace path to its
	// workspace ID. Reads and writes are serialised via mu so
	// concurrent CreateWorkspace calls at the same path deduplicate
	// deterministically.
	pathIndex       map[string]string
	drainingPaths   map[string]*Workspace
	creationFlights map[string]*workspaceCreationFlight
	clientCreations map[string]map[*workspaceCreation]struct{}
	// pending counts admitted CreateWorkspace calls that are initializing
	// or waiting for a shared initialization flight. It is guarded by mu.
	// teardown must observe pending == 0 in addition to an empty
	// workspace map before triggering server shutdown: otherwise a
	// teardown of the last live workspace could race ahead of a
	// concurrent create — which releases mu during its slow init — and
	// shut the whole server down out from under the workspace being
	// born.
	pending int
	// shutdownTimer, when non-nil, is an armed idle-shutdown timer
	// waiting out lingerDelay before it shuts the server down. It is
	// guarded by mu and cancelled the moment a new create arrives.
	shutdownTimer *time.Timer
	// closing latches the decision to exit. Every site that commits to
	// a shutdown sets it while still holding mu, because shutdownFn has
	// to run unlocked; CreateWorkspace refuses once it is set. That
	// makes the shutdown-vs-create decision atomic: a create can never
	// be handed a workspace on a process that is already leaving.
	closing                   bool
	persistent                bool
	clientRuntimeOnly         bool
	clientLLMRelayFactory     func(workspaceID string) agent.ClientLLMRelay
	clientUsageFetcherFactory func(workspaceID string) config.ClientUsageFetcher
	// retired holds the IDs of clients that announced their exit via
	// RetireClient. Creates from a retired client are refused, which is what
	// lets a client release a workspace whose ID it never learned.
	//
	// Entries are never pruned, and deliberately so: an entry is exactly
	// what refuses a create that was already on the wire when the client
	// said goodbye, and HTTP gives no ordering between two requests, so
	// there is no moment at which the server can prove none is still coming.
	// Dropping an entry to save memory would reintroduce the orphaned
	// workspace this mechanism exists to prevent. The cost is one UUID per
	// client process, and the server only outlives its clients for as long
	// as sessions keep arriving inside the idle-shutdown window.
	retired           map[string]struct{}
	clientPrincipals  map[string]string
	clientRetirements map[string]*clientRetirement
	principals        map[string]*principalLifetime
	// pendingResponses counts HTTP create responses being delivered for each
	// client. Their bridge claims remain unarmed until the last response is
	// complete, so server-side serialization does not consume createGrace.
	pendingResponses map[string]int
	mu               sync.Mutex
	fileSearchMu     sync.Mutex
	fileSearch       map[string]*workspaceFileSearchSession

	cfg             *config.ConfigStore
	initConfig      func(string, string, bool) (*config.ConfigStore, error)
	environmentOnce sync.Once
	baseEnvironment env.Env
	projectService  *projects.Service
	pluginOnce      sync.Once
	plugins         *providerplugin.Manager
	pluginErr       error
	ctx             context.Context
	shutdownFn      ShutdownFunc
	createGrace     time.Duration
	lingerDelay     time.Duration
	detachGrace     time.Duration
}

// clientState tracks one client's claim on a workspace.
//
//   - streams counts the number of live workspace channels the client
//     currently has open against the workspace.
//   - holdTimer is non-nil in the two timer-held states: the client
//     created the workspace but has not yet attached an workspace channel
//     (fires after createGrace), or the client's last workspace channel dropped
//     without an explicit release (fires after detachGrace, giving the
//     client's reconnect loop a window to re-attach). Either way the
//     timer releases the claim when it expires.
//   - currentSessionID records which session this client is currently
//     viewing. Empty string means the client has no session selected
//     (e.g. the landing screen). Cleared automatically when the
//     clientState entry is removed.
//   - released marks that the client gave up its claim explicitly while
//     streams were still open, which a clean exit does. The final stream
//     detach then tears down immediately instead of waiting out the
//     detach grace for a client that is not coming back.
//
// streams and holdTimer are mutually exclusive in practice (the hold
// timer is stopped the moment an workspace channel attaches), but both being
// zero/nil means the entry has been released and should be removed.
type clientState struct {
	streams                  int
	holdTimer                *time.Timer
	currentSessionID         string
	currentSessionGeneration uint64
	released                 bool
	responsePending          bool
}

// Workspace represents a running [app.App] workspace with its
// associated resources and state.
type Workspace struct {
	*app.App
	ID                string
	Path              string
	Cfg               *config.ConfigStore
	Env               []string
	Skills            *skills.Manager
	principal         string
	authorityMode     string
	requestedDataDir  string
	providerAuthOnce  sync.Once
	providerAuth      *providerauth.Service
	providerUsageWake chan struct{}
	providerUsageWG   sync.WaitGroup

	// resolvedPath is the path used as the dedup key in
	// Backend.pathIndex. It is filepath.EvalSymlinks(filepath.Abs(Path))
	// with fallback to the cleaned absolute path.
	resolvedPath string

	// ctx is the workspace-scoped run context. It is derived from
	// the backend context in CreateWorkspace and lives for the
	// lifetime of the workspace; cancel tears it down. Agent runs
	// dispatched on behalf of this workspace are bound to ctx so
	// their lifetime is owned by the workspace, not by any single
	// client's HTTP request.
	ctx    context.Context
	cancel context.CancelFunc

	// runMu guards closing and gates dispatch of new agent runs.
	// closing is set by Shutdown so no new runs are accepted once
	// teardown has begun. runWG tracks dispatched agent goroutines
	// so Shutdown can wait for them to return before app cleanup.
	runMu        sync.Mutex
	closing      bool
	runWG        sync.WaitGroup
	shutdownOnce sync.Once
	shutdownErr  error

	// clientsMu guards clients. It is held only briefly (no IO).
	clientsMu sync.Mutex
	// clients tracks each client's claim on this workspace. Refcount
	// is a derived value: len(clients).
	clients map[string]*clientState

	// shutdownFn is the function invoked by [Backend.teardown] to
	// release the workspace's underlying resources. It defaults to the
	// embedded [app.App.Shutdown]; tests may override it to avoid
	// driving a full [app.App] through shutdown.
	shutdownFn func()
}

func (w *Workspace) invokeShutdown() {
	w.Shutdown()
}

// Shutdown tears the workspace down in an order that is safe for
// agent runs whose lifetime is bound to the workspace context. It
// shadows the promoted [app.App.Shutdown] so callers reaching
// ws.Shutdown() always observe this ordering:
//
//  1. Mark the workspace closing so no new agent runs are accepted.
//  2. Cancel the workspace run context so any dispatched goroutine
//     that has not yet registered its per-session cancel still
//     observes cancellation.
//  3. Cancel active coordinator work for runs that already
//     registered their per-session cancel function.
//  4. Wait for dispatched agent goroutines to return.
//  5. Run the embedded [app.App.Shutdown] cleanup (DB, LSP, etc).
//
// CancelAll is idempotent, so the second call inside app.App.Shutdown
// is harmless; the important guarantee is that cancel -> CancelAll ->
// runWG.Wait completes before the embedded cleanup touches the DB.
func (w *Workspace) Shutdown() {
	w.shutdownOnce.Do(w.shutdown)
}

func (w *Workspace) shutdown() {
	w.runMu.Lock()
	w.closing = true
	w.runMu.Unlock()

	if w.cancel != nil {
		w.cancel()
	}
	if w.Cfg != nil {
		w.Cfg.RevokeRuntime()
	}
	if w.App != nil {
		if coordinator := w.CurrentAgentCoordinator(); coordinator != nil {
			coordinator.CancelAll()
		}
	}
	// Prevent a request admitted just before closing from initializing a new
	// authentication incarnation, then join any existing login/exchange/save.
	w.providerAuthOnce.Do(func() {})
	if w.providerAuth != nil {
		w.providerAuth.Close()
	}
	// A lost task label or elapsed grace is not evidence that execution ended.
	// HTTP/admin callers bound their own waits while this cleanup keeps joining.
	if w.App != nil {
		if err := w.DrainCredentialWork(context.Background()); err != nil {
			w.shutdownErr = err
			return
		}
	}
	w.runWG.Wait()
	w.providerUsageWG.Wait()
	if w.shutdownFn != nil {
		w.shutdownFn()
	} else if w.App != nil {
		w.App.Shutdown()
	}
}

// New creates a new [Backend].
func New(ctx context.Context, cfg *config.ConfigStore, shutdownFn ShutdownFunc) *Backend {
	backend := &Backend{
		workspaces:       csync.NewMap[string, *Workspace](),
		pathIndex:        make(map[string]string),
		creationFlights:  make(map[string]*workspaceCreationFlight),
		retired:          make(map[string]struct{}),
		pendingResponses: make(map[string]int),
		cfg:              cfg,
		baseEnvironment:  config.SnapshotEnvironment(),
		projectService:   projects.NewService(),
		ctx:              ctx,
		shutdownFn:       shutdownFn,
		createGrace:      DefaultCreateGrace,
		lingerDelay:      idleShutdownDelayFromEnv(),
		detachGrace:      durationFromEnv("CRUX_SERVER_DETACH_GRACE", DefaultDetachGrace),
	}
	backend.initConfig = backend.initWorkspaceConfig
	return backend
}

// SetClientLLMRelayFactory installs a constructor returning the peer-channel
// LLM relay for each newly created workspace.
func (b *Backend) SetClientLLMRelayFactory(factory func(workspaceID string) agent.ClientLLMRelay) {
	b.mu.Lock()
	b.clientLLMRelayFactory = factory
	b.mu.Unlock()
}

// SetClientUsageFetcherFactory installs a constructor returning the peer-channel
// provider usage fetcher for each newly created workspace.
func (b *Backend) SetClientUsageFetcherFactory(factory func(workspaceID string) config.ClientUsageFetcher) {
	b.mu.Lock()
	b.clientUsageFetcherFactory = factory
	b.mu.Unlock()
}

func (b *Backend) RequireClientRuntime() {
	b.clientRuntimeOnly = true
	b.cfg = nil
}

func (b *Backend) initWorkspaceConfig(workingDir, dataDir string, debug bool) (*config.ConfigStore, error) {
	b.environmentOnce.Do(func() {
		if b.baseEnvironment == nil {
			b.baseEnvironment = config.SnapshotEnvironment()
		}
	})
	return config.LoadIsolated(workingDir, dataDir, debug, b.baseEnvironment)
}

// idleShutdownDelayFromEnv returns the idle-shutdown delay, honoring a
// CRUX_SERVER_IDLE_TIMEOUT override (in seconds; 0 disables lingering).
func idleShutdownDelayFromEnv() time.Duration {
	return durationFromEnv("CRUX_SERVER_IDLE_TIMEOUT", DefaultIdleShutdownDelay)
}

// durationFromEnv reads a whole number of seconds from the named
// environment variable, falling back to def when it is unset or
// unparseable. Zero is a meaningful value for both lifecycle windows it
// configures, so it is accepted.
func durationFromEnv(name string, def time.Duration) time.Duration {
	if v := os.Getenv(name); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return def
}

// SetCreateGrace overrides the create-grace window. Intended for tests
// that need short timeouts.
func (b *Backend) SetCreateGrace(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.createGrace = d
}

// SetDetachGrace overrides how long a client's claim survives after its
// last workspace channel drops. A value <= 0 restores the tear-down-immediately
// behavior. Intended for tests.
func (b *Backend) SetDetachGrace(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.detachGrace = d
}

// SetIdleShutdownDelay overrides how long the server lingers after its
// last workspace is released before shutting down. A value <= 0 restores
// the shut-down-immediately behavior. Intended for tests.
func (b *Backend) SetIdleShutdownDelay(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lingerDelay = d
}

func (b *Backend) SetPersistent(persistent bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.persistent = persistent
	if persistent {
		b.cancelShutdownLocked()
	}
}

// GetWorkspace retrieves a workspace by ID.
func (b *Backend) GetWorkspace(id string) (*Workspace, error) {
	ws, ok := b.workspaces.Get(id)
	if !ok {
		return nil, ErrWorkspaceNotFound
	}
	return ws, nil
}

// ListWorkspaces returns all running workspaces.
func (b *Backend) ListWorkspaces() []proto.Workspace {
	workspaces := []proto.Workspace{}
	for _, ws := range b.workspaces.Seq2() {
		workspaces = append(workspaces, workspaceToProto(ws))
	}
	return workspaces
}

// CreateWorkspaceForResponse creates a workspace while keeping the calling
// client's bridge claim unarmed until complete is called after the HTTP
// response has been delivered. This prevents server-side response work from
// consuming the client's create-grace window. The completion function is
// idempotent and must always be called, including after response-write failure.
func (b *Backend) CreateWorkspaceForResponse(args proto.Workspace) (*Workspace, proto.Workspace, func(), error) {
	clientID, err := validateClientID(args.ClientID)
	if err != nil {
		return nil, proto.Workspace{}, nil, err
	}
	if err := b.BindClientPrincipal(clientID, args.AuthenticatedPrincipal); err != nil {
		return nil, proto.Workspace{}, nil, err
	}
	b.mu.Lock()
	if b.pendingResponses == nil {
		b.pendingResponses = make(map[string]int)
	}
	b.pendingResponses[clientID]++
	b.mu.Unlock()

	ws, result, err := b.CreateWorkspace(args)
	var once sync.Once
	complete := func() {
		once.Do(func() { b.completeWorkspaceResponse(clientID) })
	}
	if err != nil {
		complete()
		return nil, proto.Workspace{}, nil, err
	}
	return ws, result, complete, nil
}

func (b *Backend) completeWorkspaceResponse(clientID string) {
	b.mu.Lock()
	remaining := b.pendingResponses[clientID] - 1
	if remaining > 0 {
		b.pendingResponses[clientID] = remaining
		b.mu.Unlock()
		return
	}
	delete(b.pendingResponses, clientID)
	for _, ws := range b.workspaces.Seq2() {
		ws.clientsMu.Lock()
		if claim, ok := ws.clients[clientID]; ok && claim.responsePending {
			claim.responsePending = false
			if claim.streams == 0 && !claim.released {
				claim.holdTimer = time.AfterFunc(b.createGrace, func() {
					b.expireHold(ws, clientID, claim)
				})
			}
		}
		ws.clientsMu.Unlock()
	}
	b.mu.Unlock()
}

// CreateWorkspace initializes a new workspace from the given
// parameters, or returns an existing workspace if one already exists at
// the same resolved path (first-wins semantics).
//
// args.ClientID must be a valid UUID identifying the calling client;
// the resulting workspace registers a creation hold on behalf of that
// client which is released either by the first workspace channel attach (which
// converts it into a stream claim) or by the grace window expiring.
func (b *Backend) CreateWorkspace(args proto.Workspace) (workspace *Workspace, response proto.Workspace, err error) {
	if b.clientRuntimeOnly && args.AuthorityMode != "client" {
		return nil, proto.Workspace{}, errors.Join(ErrInvalidClientRuntime, errors.New("server workspaces require client authority"))
	}
	if args.AuthorityMode == "" && args.AuthenticatedPrincipal == "" && args.Runtime == nil {
		args.AuthorityMode = "server"
	}
	if err := validateWorkspaceAuthority(args); err != nil {
		return nil, proto.Workspace{}, errors.Join(ErrInvalidClientRuntime, err)
	}
	if args.Path == "" {
		return nil, proto.Workspace{}, ErrPathRequired
	}
	clientID, err := validateClientID(args.ClientID)
	if err != nil {
		return nil, proto.Workspace{}, err
	}
	if err := b.BindClientPrincipal(clientID, args.AuthenticatedPrincipal); err != nil {
		return nil, proto.Workspace{}, err
	}

	key, err := resolveWorkspaceKey(args.Path)
	if err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("failed to resolve workspace path: %w", err)
	}
	// Keep storage, task identity and the path index on the same canonical path,
	// including a missing suffix beneath an existing symlinked parent.
	args.Path = key
	if args.DataDir != "" {
		args.DataDir, err = fsext.CanonicalPath(args.DataDir)
		if err != nil {
			return nil, proto.Workspace{}, fmt.Errorf("failed to resolve data directory: %w", err)
		}
	}
	if len(args.AllowedWorkspaceRoots) > 0 {
		if !withinWorkspaceRoots(key, args.AllowedWorkspaceRoots) {
			return nil, proto.Workspace{}, fmt.Errorf("workspace path escaped configured roots: %s", args.Path)
		}
		args.Path = key
		if args.DataDir != "" {
			resolvedDataDir, resolveErr := fsext.CanonicalPath(args.DataDir)
			if resolveErr != nil || !withinWorkspaceRoots(resolvedDataDir, args.AllowedWorkspaceRoots) {
				return nil, proto.Workspace{}, fmt.Errorf("data directory escaped configured roots: %s", args.DataDir)
			}
			args.DataDir = resolvedDataDir
		}
	}

	b.mu.Lock()
	if err := b.admitLocked(clientID); err != nil {
		b.mu.Unlock()
		return nil, proto.Workspace{}, err
	}
	b.cancelShutdownLocked()
	if b.drainingPaths[key] != nil {
		b.mu.Unlock()
		return nil, proto.Workspace{}, ErrWorkspaceClosing
	}
	if existingID, ok := b.pathIndex[key]; ok {
		if ws, found := b.workspaces.Get(existingID); found {
			if err := checkWorkspaceReuse(ws, args); err != nil {
				b.mu.Unlock()
				return nil, proto.Workspace{}, err
			}
			if !stringSlicesEqual(ws.Cfg.Overrides().EnabledChannels, args.Channels) {
				b.mu.Unlock()
				return nil, proto.Workspace{}, ErrChannelOptInMismatch
			}
			logFirstWinsMismatch(ws, args)
			if err := b.registerReusedClient(ws, args, clientID); err != nil {
				b.mu.Unlock()
				return nil, proto.Workspace{}, err
			}
			b.mu.Unlock()
			return ws, workspaceToProto(ws), nil
		}
		delete(b.pathIndex, key)
	}
	if b.creationFlights == nil {
		b.creationFlights = make(map[string]*workspaceCreationFlight)
	}
	flight, flightOwner := b.creationFlights[key]
	if !flightOwner {
		flight = &workspaceCreationFlight{done: make(chan struct{})}
		b.creationFlights[key] = flight
		flightOwner = true
	} else {
		flightOwner = false
	}
	b.pending++
	principal := b.principalLocked(args.AuthenticatedPrincipal)
	if principal != nil {
		principal.creations.Add(1)
	}
	lifetimeCtx := b.ctx
	if principal != nil {
		lifetimeCtx = principal.ctx
	}
	creationCtx, cancelCreation := context.WithCancel(lifetimeCtx)
	creation := &workspaceCreation{cancel: cancelCreation, done: make(chan struct{})}
	if b.clientCreations == nil {
		b.clientCreations = make(map[string]map[*workspaceCreation]struct{})
	}
	if b.clientCreations[clientID] == nil {
		b.clientCreations[clientID] = make(map[*workspaceCreation]struct{})
	}
	b.clientCreations[clientID][creation] = struct{}{}
	b.mu.Unlock()
	defer func() {
		if principal != nil {
			defer principal.creations.Done()
		}
		b.mu.Lock()
		// Cancellation can make config/database initialization return before
		// the publication check. Preserve the terminal admission decision for
		// that failed creation before releasing its retirement/flight waiters.
		// An unrelated initialization failure or successful publication keeps
		// its original result while admission is still open.
		if err != nil && creationCtx.Err() != nil {
			if admissionErr := b.admitLocked(clientID); admissionErr != nil {
				err = admissionErr
			}
		}
		delete(b.clientCreations[clientID], creation)
		if len(b.clientCreations[clientID]) == 0 {
			delete(b.clientCreations, clientID)
		}
		cancelCreation()
		close(creation.done)
		if flightOwner {
			_, creatorRetired := b.retired[clientID]
			if errors.Is(err, ErrClientRetired) || creatorRetired {
				flight.retry = true
			} else {
				flight.err = err
			}
			if b.creationFlights[key] == flight {
				delete(b.creationFlights, key)
			}
			close(flight.done)
		}
		b.pending--
		shutdownNow := b.scheduleShutdownIfIdleLocked()
		b.mu.Unlock()
		if shutdownNow {
			slog.Info("No workspaces remain after create settled, shutting down server...")
			b.shutdownFn()
		}
	}()

	if !flightOwner {
	waitForFlight:
		select {
		case <-flight.done:
		case <-creationCtx.Done():
			b.mu.Lock()
			err := b.admitLocked(clientID)
			b.mu.Unlock()
			if err != nil {
				return nil, proto.Workspace{}, err
			}
			return nil, proto.Workspace{}, creationCtx.Err()
		}
		b.mu.Lock()
		if err := b.admitLocked(clientID); err != nil {
			b.mu.Unlock()
			return nil, proto.Workspace{}, err
		}
		if flight.retry {
			if next, exists := b.creationFlights[key]; exists {
				flight = next
				b.mu.Unlock()
				goto waitForFlight
			}
			flight = &workspaceCreationFlight{done: make(chan struct{})}
			b.creationFlights[key] = flight
			flightOwner = true
			b.mu.Unlock()
			goto initializeWorkspace
		}
		if flight.err != nil {
			b.mu.Unlock()
			return nil, proto.Workspace{}, flight.err
		}
		existingID, ok := b.pathIndex[key]
		if !ok {
			b.mu.Unlock()
			return nil, proto.Workspace{}, errors.New("workspace initialization completed without publication")
		}
		ws, found := b.workspaces.Get(existingID)
		if !found {
			b.mu.Unlock()
			return nil, proto.Workspace{}, errors.New("workspace initialization completed without an active workspace")
		}
		if err := checkWorkspaceReuse(ws, args); err != nil {
			b.mu.Unlock()
			return nil, proto.Workspace{}, err
		}
		if !stringSlicesEqual(ws.Cfg.Overrides().EnabledChannels, args.Channels) {
			b.mu.Unlock()
			return nil, proto.Workspace{}, ErrChannelOptInMismatch
		}
		logFirstWinsMismatch(ws, args)
		if err := b.registerReusedClient(ws, args, clientID); err != nil {
			b.mu.Unlock()
			return nil, proto.Workspace{}, err
		}
		b.mu.Unlock()
		return ws, workspaceToProto(ws), nil
	}

initializeWorkspace:
	if err := creationCtx.Err(); err != nil {
		return nil, proto.Workspace{}, err
	}
	id := uuid.New().String()
	initConfig := b.initConfig
	if initConfig == nil {
		initConfig = b.initWorkspaceConfig
	}
	dataDir := args.DataDir
	if args.AuthenticatedPrincipal != "" {
		dataDir = remoteWorkspaceDataDir(key, dataDir, args.AuthenticatedPrincipal)
		if len(args.AllowedWorkspaceRoots) > 0 {
			resolvedDataDir, resolveErr := fsext.CanonicalPath(dataDir)
			if resolveErr != nil || !withinWorkspaceRoots(resolvedDataDir, args.AllowedWorkspaceRoots) {
				return nil, proto.Workspace{}, fmt.Errorf("data directory escaped configured roots: %s", dataDir)
			}
			dataDir = resolvedDataDir
		}
	}
	var cfg *config.ConfigStore
	if args.AuthorityMode == "client" {
		if args.LocalClientAuthority {
			cfg, err = config.CompileLocalRuntime(args.Path, dataDir, args.Debug, *args.Runtime, env.New())
		} else {
			cfg, err = config.CompileRemoteRuntime(args.Path, dataDir, args.Debug, *args.Runtime, args.AuthenticatedPrincipal, env.New())
		}
	} else {
		cfg, err = initConfig(args.Path, dataDir, args.Debug)
	}
	if err != nil {
		if args.AuthorityMode == "client" {
			return nil, proto.Workspace{}, errors.Join(ErrInvalidClientRuntime, err)
		}
		return nil, proto.Workspace{}, fmt.Errorf("failed to initialize config: %w", err)
	}

	if err := cfg.ApplyEphemeralProviderState(args.ForwardedProviders, args.ForwardedAccounts); err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("failed to apply forwarded provider state: %w", err)
	}
	cfg.RegisterRemoteRuntimeSecrets()
	cfg.SetRuntimeOverrides(args.YOLO, args.Channels)

	if err := createDotCruxDir(cfg.Config().Options.DataDirectory); err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("failed to create data directory: %w", err)
	}

	conn, err := db.Connect(creationCtx, cfg.Config().Options.DataDirectory, db.WithDataDirLock(true))
	if err != nil {
		return nil, proto.Workspace{}, fmt.Errorf("failed to connect to database: %w", err)
	}

	// Discover skills once per workspace, before app.New. The backend
	// hosts multiple workspaces concurrently, so the manager is
	// constructed WITHOUT WithGlobalMirror to prevent last-writer-wins
	// cross-talk between workspaces.
	discoveryCfg := skillsDiscoveryConfig(cfg)
	allSkills, activeSkills, skillStates := skills.DiscoverFromConfig(discoveryCfg)
	skillsMgr := skills.NewManager(
		allSkills, activeSkills, skillStates,
		skills.WithResolvedPaths(discoveryCfg.ResolvePaths()),
		skills.WithWorkingDir(discoveryCfg.WorkingDir),
	)

	traceCtx, closeTraffic, err := cruxlog.SetupTraffic(lifetimeCtx, cfg.Config().Options.DataDirectory, cfg.Config().Options.NetworkTracing)
	if err != nil {
		_ = db.ReleaseConnection(conn)
		return nil, proto.Workspace{}, fmt.Errorf("initialize network tracing: %w", err)
	}
	wsCtx, wsCancel := context.WithCancel(traceCtx)
	b.mu.Lock()
	relayFactory := b.clientLLMRelayFactory
	usageFactory := b.clientUsageFetcherFactory
	b.mu.Unlock()
	if relayFactory != nil {
		wsCtx = agent.WithClientLLMRelay(wsCtx, relayFactory(id))
	}
	if usageFactory != nil {
		cfg.SetClientUsageFetcher(usageFactory(id))
	}
	stopProvisional := context.AfterFunc(creationCtx, wsCancel)
	if creationCtx.Err() != nil {
		wsCancel()
	}
	defer stopProvisional()
	appWorkspace, err := app.New(wsCtx, conn, cfg, skillsMgr)
	if err != nil {
		wsCancel()
		closeTraffic()
		_ = db.ReleaseConnection(conn)
		return nil, proto.Workspace{}, fmt.Errorf("failed to create app workspace: %w", err)
	}
	context.AfterFunc(wsCtx, closeTraffic)
	ws := &Workspace{
		App:              appWorkspace,
		ID:               id,
		Path:             args.Path,
		Cfg:              cfg,
		Env:              args.Env,
		Skills:           skillsMgr,
		principal:        args.AuthenticatedPrincipal,
		authorityMode:    args.AuthorityMode,
		requestedDataDir: args.DataDir,
		resolvedPath:     key,
		ctx:              wsCtx,
		cancel:           wsCancel,
		clients:          make(map[string]*clientState),
	}

	b.mu.Lock()
	// Re-check admission: the client may have retired while the slow
	// init above ran with b.mu released, and registering a claim for a
	// client that has already announced its exit would strand the
	// workspace. (b.closing cannot have flipped: every shutdown decision
	// requires pending == 0, and this create has held pending since
	// before it released b.mu.)
	if err := b.admitLocked(clientID); err != nil {
		b.mu.Unlock()
		ws.invokeShutdown()
		return nil, proto.Workspace{}, err
	}
	if err := creationCtx.Err(); err != nil {
		b.mu.Unlock()
		ws.invokeShutdown()
		return nil, proto.Workspace{}, err
	}
	// Re-check the index under the lock: a concurrent caller may have
	// won the race between the initial unlock and here.
	if existingID, ok := b.pathIndex[key]; ok {
		if existing, found := b.workspaces.Get(existingID); found {
			if err := checkWorkspaceReuse(existing, args); err != nil {
				b.mu.Unlock()
				ws.invokeShutdown()
				return nil, proto.Workspace{}, err
			}
			// Register under b.mu so teardown cannot run
			// between lookup and registerClient. Lock order
			// is b.mu -> ws.clientsMu.
			if !stringSlicesEqual(existing.Cfg.Overrides().EnabledChannels, args.Channels) {
				b.mu.Unlock()
				ws.invokeShutdown()
				return nil, proto.Workspace{}, ErrChannelOptInMismatch
			}
			logFirstWinsMismatch(existing, args)
			if err := b.registerReusedClient(existing, args, clientID); err != nil {
				b.mu.Unlock()
				ws.invokeShutdown()
				return nil, proto.Workspace{}, err
			}
			b.mu.Unlock()
			ws.invokeShutdown()
			return existing, workspaceToProto(existing), nil
		}
		delete(b.pathIndex, key)
	}
	// RetireClient shares b.mu: after this stop, this app belongs to the
	// workspace's aggregate claims rather than its originating create.
	stopProvisional()
	b.workspaces.Set(id, ws)
	if principal != nil {
		principal.workspaces[id] = ws
	}
	b.pathIndex[key] = id
	// Register the originating client's hold while still holding
	// b.mu so the workspace is observable with its claim from the
	// moment it appears in the index.
	b.registerClient(ws, clientID)
	b.mu.Unlock()

	if args.Version != "" && args.Version != version.Version {
		slog.Warn(
			"Client/server version mismatch",
			"client", args.Version,
			"server", version.Version,
		)
		appWorkspace.SendEvent(util.NewWarnMsg(fmt.Sprintf(
			"Server version %q differs from client version %q. Consider restarting the server.",
			version.Version, args.Version,
		)))
	}

	return ws, workspaceToProto(ws), nil
}

// skillsDiscoveryConfig adapts a *config.ConfigStore to the
// skills.DiscoveryConfig that DiscoverFromConfig consumes.
func skillsDiscoveryConfig(cfg *config.ConfigStore) skills.DiscoveryConfig {
	opts := cfg.Config().Options
	var paths, disabled []string
	if opts != nil {
		paths = opts.SkillsPaths
		disabled = opts.DisabledSkills
	}
	var resolver func(string) (string, error)
	if r := cfg.Resolver(); r != nil {
		resolver = r.ResolveValue
	}
	return skills.DiscoveryConfig{
		SkillsPaths:    paths,
		DisabledSkills: disabled,
		WorkingDir:     cfg.WorkingDir(),
		Resolver:       resolver,
	}
}

// skillStatesToProto converts internal skill discovery states into the
// wire format.
func skillStatesToProto(states []*skills.SkillState) []proto.SkillState {
	if len(states) == 0 {
		return nil
	}
	out := make([]proto.SkillState, len(states))
	for i, s := range states {
		entry := proto.SkillState{
			Name:  s.Name,
			Path:  s.Path,
			State: proto.SkillDiscoveryState(s.State),
		}
		if s.Err != nil {
			entry.Error = s.Err.Error()
		}
		out[i] = entry
	}
	return out
}

// AttachClient registers a new workspace channel for the given client on the
// workspace. The stream's deferred cleanup must call DetachClient with
// the same arguments to release the claim.
//
// The lookup and the clients-map mutation are performed under
// [Backend.mu] so that AttachClient cannot race with [Backend.teardown]:
// teardown also holds [Backend.mu] while removing the workspace from
// b.workspaces, so once AttachClient observes the workspace and takes
// ws.clientsMu (under b.mu), no concurrent teardown can succeed without
// re-checking the (now non-empty) clients map. Lock order is the
// canonical b.mu -> ws.clientsMu.
func (b *Backend) AttachClient(workspaceID, clientID string) error {
	return b.AttachClientWithAuthority(workspaceID, clientID, "", nil)
}

// AttachClientWithAuthority verifies every network reattachment under the
// claim-admission lock. Local server-owned callers retain the legacy helper.
func (b *Backend) AttachClientWithAuthority(workspaceID, clientID, principal string, accepted *proto.WorkspaceAttachment) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.admitLocked(clientID); err != nil {
		return err
	}
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return ErrWorkspaceNotFound
	}

	if b.clientPrincipals[clientID] != principal {
		return ErrWorkspaceAuthority
	}
	if ws.principal != principal && (ws.Cfg == nil || !ws.Cfg.HasAdmittedSecondaryOwner(principal)) {
		return ErrWorkspaceAuthority
	}
	mode := ws.authorityMode
	if mode == "" {
		mode = "server"
	}
	if accepted == nil {
		if principal != "" || mode != "server" {
			return ErrWorkspaceAuthority
		}
	} else if err := accepted.Validate(); err != nil || accepted.Mode != mode {
		return ErrWorkspaceAuthority
	}
	admit := func() error {
		ws.clientsMu.Lock()
		defer ws.clientsMu.Unlock()
		cs, ok := ws.clients[clientID]
		if !ok {
			// Defensive: workspace channel attach without a prior CreateWorkspace by
			// this client still installs a stream claim so the stream
			// stays alive for its duration.
			ws.clients[clientID] = &clientState{streams: 1}
			return nil
		}
		if cs.holdTimer != nil {
			cs.holdTimer.Stop()
			cs.holdTimer = nil
		}
		cs.responsePending = false
		cs.streams++
		return nil
	}
	if mode == "client" {
		err := ws.Cfg.WithRemoteAuthorityAdmission(config.RemoteAuthority{Mode: mode, Principal: principal, Revision: accepted.Revision, Digest: accepted.Digest}, admit)
		if errors.Is(err, config.ErrRemoteRuntimeRevision) {
			return ErrRuntimeConflict
		}
		return err
	}
	return admit()
}

// DetachClient releases one workspace channel's hold on the workspace. When the
// client has no streams left and no pending creation hold, its claim
// either enters the detach grace — giving a reconnecting client time to
// re-attach — or, if the grace is disabled or the client already released
// its claim, is removed, tearing the workspace down once the refcount
// hits zero.
func (b *Backend) DetachClient(workspaceID, clientID string) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return
	}
	b.detachStream(ws, clientID)
}

// admitLocked reports whether clientID may still take a claim on this
// server. It must be called with b.mu held, which is what makes the
// answer atomic with respect to the shutdown latch and to RetireClient.
func (b *Backend) admitLocked(clientID string) error {
	if b.closing {
		return ErrServerShuttingDown
	}
	if _, ok := b.retired[clientID]; ok {
		return ErrClientRetired
	}
	if principal := b.principals[b.clientPrincipals[clientID]]; principal != nil && principal.revoked {
		return ErrPrincipalRevoked
	}
	return nil
}

// RetireClient records that a client has exited and releases every claim it
// holds, across every workspace. It is the authoritative "this client is
// gone" signal, and the reason a client never has to guess whether a create
// whose response it lost left a workspace behind: either the create landed
// first and this call releases its claim, or it arrives later and is
// refused, registering nothing.
//
// Idempotent. Lock order is the canonical b.mu -> ws.clientsMu; teardowns
// for workspaces the client was last on run after b.mu is released and
// re-check under both locks.
func (b *Backend) RetireClient(clientID string) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}

	b.mu.Lock()
	if previous := b.clientRetirements[clientID]; previous != nil {
		b.mu.Unlock()
		<-previous.done
		return previous.err
	}
	retirement := &clientRetirement{done: make(chan struct{})}
	if b.clientRetirements == nil {
		b.clientRetirements = make(map[string]*clientRetirement)
	}
	b.clientRetirements[clientID] = retirement

	if b.retired == nil {
		b.retired = make(map[string]struct{})
	}
	b.retired[clientID] = struct{}{}
	var creations []*workspaceCreation
	for creation := range b.clientCreations[clientID] {
		creation.cancel()
		creations = append(creations, creation)
	}
	var orphaned []*Workspace
	for _, ws := range b.workspaces.Seq2() {
		ws.clientsMu.Lock()
		if cs, ok := ws.clients[clientID]; ok {
			if cs.holdTimer != nil {
				cs.holdTimer.Stop()
			}
			delete(ws.clients, clientID)
			if len(ws.clients) == 0 {
				orphaned = append(orphaned, ws)
			}
		}
		ws.clientsMu.Unlock()
	}
	b.mu.Unlock()

	for _, ws := range orphaned {
		retirement.err = errors.Join(retirement.err, b.teardown(ws))
	}
	for _, creation := range creations {
		<-creation.done
	}
	close(retirement.done)
	return retirement.err
}

// releaseHold releases the creation hold for a client, if any. Active
// stream claims are unaffected. Idempotent: returns nil if the
// workspace or the client's hold no longer exist.
func (b *Backend) releaseHold(workspaceID, clientID string) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return nil
	}
	b.releaseHoldLocked(ws, clientID)
	return nil
}

// registerClient installs (idempotently) the given client's claim on
// the workspace and starts a grace timer if the entry is fresh.
//
// A duplicate create from a client whose claim is timer-held (waiting to
// attach, or waiting out the detach grace) re-arms it for a full create
// grace and supersedes any earlier explicit release: the client is coming
// back. The re-arm installs a fresh clientState rather than resetting the
// old timer, so an already-fired timer racing this call fails expireHold's
// identity check instead of killing the new claim.
func (b *Backend) registerClient(ws *Workspace, clientID string) {
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	responsePending := b.pendingResponses[clientID] > 0
	if old, ok := ws.clients[clientID]; ok {
		old.released = false
		if old.streams > 0 {
			// Live streams already hold the claim; response completion must not
			// replace them with a timer.
			old.responsePending = false
			return
		}
		if old.holdTimer != nil {
			old.holdTimer.Stop()
		}
		if responsePending {
			ws.clients[clientID] = &clientState{currentSessionID: old.currentSessionID, currentSessionGeneration: old.currentSessionGeneration, responsePending: true}
		} else {
			ws.clients[clientID] = b.newHeldClient(ws, clientID, old.currentSessionID, b.createGrace)
			ws.clients[clientID].currentSessionGeneration = old.currentSessionGeneration
		}
		return
	}
	if responsePending {
		ws.clients[clientID] = &clientState{responsePending: true}
		return
	}
	ws.clients[clientID] = b.newHeldClient(ws, clientID, "", b.createGrace)
}

// newHeldClient builds a clientState whose claim is held only by a timer
// that releases it after grace. Callers must hold ws.clientsMu.
func (b *Backend) newHeldClient(ws *Workspace, clientID, sessionID string, grace time.Duration) *clientState {
	cs := &clientState{currentSessionID: sessionID}
	cs.holdTimer = time.AfterFunc(grace, func() {
		b.expireHold(ws, clientID, cs)
	})
	return cs
}

// expireHold is the body of the grace timer. It runs in its own
// goroutine and races against AttachClient/releaseHold; the timer
// stays valid only while the entry's holdTimer still points at it.
func (b *Backend) expireHold(ws *Workspace, clientID string, timer *clientState) {
	ws.clientsMu.Lock()
	cs, ok := ws.clients[clientID]
	if !ok || cs != timer || cs.holdTimer == nil || cs.streams > 0 {
		ws.clientsMu.Unlock()
		return
	}
	cs.holdTimer = nil
	delete(ws.clients, clientID)
	teardown := len(ws.clients) == 0
	ws.clientsMu.Unlock()
	if teardown {
		b.teardown(ws)
	}
}

func (b *Backend) releaseHoldLocked(ws *Workspace, clientID string) {
	ws.clientsMu.Lock()
	cs, ok := ws.clients[clientID]
	if !ok {
		ws.clientsMu.Unlock()
		return
	}
	if cs.holdTimer != nil {
		cs.holdTimer.Stop()
		cs.holdTimer = nil
	}
	teardown := false
	if cs.streams == 0 {
		delete(ws.clients, clientID)
		teardown = len(ws.clients) == 0
	} else {
		// The client gave up its claim while streams are still open, which
		// is what a clean exit looks like. Remember it so the final detach
		// skips the reconnect grace.
		cs.released = true
	}
	ws.clientsMu.Unlock()
	if teardown {
		b.teardown(ws)
	}
}

func (b *Backend) detachStream(ws *Workspace, clientID string) {
	b.mu.Lock()
	grace := b.detachGrace
	b.mu.Unlock()

	ws.clientsMu.Lock()
	cs, ok := ws.clients[clientID]
	if !ok {
		ws.clientsMu.Unlock()
		return
	}
	if cs.streams > 0 {
		cs.streams--
	}
	teardown := false
	if cs.streams == 0 && cs.holdTimer == nil {
		if grace > 0 && !cs.released {
			// The stream dropped without the client releasing its claim, so
			// treat it as an interruption rather than an exit: hold the
			// workspace under a timer long enough for the client's
			// reconnect to re-attach (AttachClient stops the timer).
			cs.holdTimer = time.AfterFunc(grace, func() {
				b.expireHold(ws, clientID, cs)
			})
		} else {
			delete(ws.clients, clientID)
			teardown = len(ws.clients) == 0
		}
	}
	ws.clientsMu.Unlock()
	if teardown {
		b.teardown(ws)
	}
}

// teardown removes the workspace from the index, shuts down its
// underlying [app.App], and triggers a server shutdown if it was the
// last workspace alive.
//
// Callers reach teardown after observing len(ws.clients) == 0 while
// holding ws.clientsMu and then releasing it. Between that release
// and the b.mu.Lock below, a concurrent CreateWorkspace may have
// re-registered a client (CreateWorkspace holds b.mu while doing so,
// so it is mutually exclusive with this critical section). teardown
// re-checks under both locks (in the canonical b.mu -> ws.clientsMu
// order) and aborts if the workspace has been re-claimed.
func (b *Backend) teardown(ws *Workspace) error {
	b.mu.Lock()
	if _, active := b.workspaces.Get(ws.ID); !active && b.drainingPaths[ws.resolvedPath] != ws {
		b.mu.Unlock()
		return nil
	}
	ws.clientsMu.Lock()
	if len(ws.clients) > 0 {
		// Race: a CreateWorkspace re-registered a client
		// between the detach path dropping ws.clientsMu and us
		// taking b.mu. Abort: the workspace is still alive.
		ws.clientsMu.Unlock()
		b.mu.Unlock()
		return nil
	}
	ws.clientsMu.Unlock()
	ws.beginRetirement()
	if existing, ok := b.pathIndex[ws.resolvedPath]; ok && existing == ws.ID {
		delete(b.pathIndex, ws.resolvedPath)
	}
	b.workspaces.Del(ws.ID)
	if b.drainingPaths == nil {
		b.drainingPaths = make(map[string]*Workspace)
	}
	b.drainingPaths[ws.resolvedPath] = ws
	// The draining reservation keeps the daemon non-idle until cleanup joins.
	b.mu.Unlock()

	b.closeWorkspaceFileSearchSessions(ws.ID)
	ws.invokeShutdown()
	b.releasePrincipalWorkspace(ws)
	return ws.shutdownErr
}

// scheduleShutdownIfIdleLocked decides what to do about server shutdown
// after a workspace count or pending-create change. It must be called
// with b.mu held.
//
// It returns true only when the caller should shut the server down
// synchronously (after releasing b.mu) — that is, when the server is idle
// and lingering is disabled (lingerDelay <= 0). When lingering is enabled
// it instead arms a one-shot timer that re-checks idleness after
// lingerDelay and shuts down then, and returns false. When the server is
// not idle (a workspace is live or a create is in flight) it does
// nothing and returns false.
//
// Returning true also latches [Backend.closing], since the caller has to
// release b.mu before it can run shutdownFn.
func (b *Backend) scheduleShutdownIfIdleLocked() (shutdownNow bool) {
	if b.persistent || b.shutdownFn == nil {
		return false
	}
	if b.workspaces.Len() != 0 || b.pending != 0 || len(b.drainingPaths) != 0 {
		return false
	}
	if b.lingerDelay <= 0 {
		b.closing = true
		return true
	}
	if b.shutdownTimer == nil {
		b.shutdownTimer = time.AfterFunc(b.lingerDelay, b.maybeShutdown)
	}
	return false
}

// cancelShutdownLocked stops any armed idle-shutdown timer. It must be
// called with b.mu held.
func (b *Backend) cancelShutdownLocked() {
	if b.shutdownTimer != nil {
		b.shutdownTimer.Stop()
		b.shutdownTimer = nil
	}
}

// maybeShutdown is the idle-shutdown timer callback. It shuts the server
// down only if it is still idle when the linger window elapses; any
// create that arrived in the meantime cancelled the timer (or bumped
// pending / the workspace count), so this re-check makes the linger
// race-free. Deciding to exit latches [Backend.closing] under the same
// lock, so a create arriving in the gap before shutdownFn runs is
// refused instead of being initialized on a departing process.
func (b *Backend) maybeShutdown() {
	b.mu.Lock()
	b.shutdownTimer = nil
	idle := !b.persistent && b.workspaces.Len() == 0 && b.pending == 0 && len(b.drainingPaths) == 0
	if idle {
		b.closing = true
	}
	fn := b.shutdownFn
	b.mu.Unlock()
	if idle && fn != nil {
		slog.Info("Server idle, shutting down...")
		fn()
	}
}

// DeleteWorkspace is the public entry point used by the HTTP DELETE
// handler. It releases the named client's creation hold; live streams
// from the same client remain attached and continue holding the
// workspace open until their own deferred DetachClient runs.
func (b *Backend) DeleteWorkspace(id, clientID string) error {
	return b.releaseHold(id, clientID)
}

func (b *Backend) CloseIdleWorkspace(id string) error {
	b.mu.Lock()
	ws, ok := b.workspaces.Get(id)
	if !ok {
		b.mu.Unlock()
		return ErrWorkspaceNotFound
	}
	ws.clientsMu.Lock()
	if len(ws.clients) > 0 {
		ws.clientsMu.Unlock()
		b.mu.Unlock()
		return ErrWorkspaceInUse
	}
	ws.clientsMu.Unlock()
	ws.beginRetirement()
	if existing, indexed := b.pathIndex[ws.resolvedPath]; indexed && existing == ws.ID {
		delete(b.pathIndex, ws.resolvedPath)
	}
	b.workspaces.Del(ws.ID)
	if b.drainingPaths == nil {
		b.drainingPaths = make(map[string]*Workspace)
	}
	b.drainingPaths[ws.resolvedPath] = ws
	b.mu.Unlock()
	b.closeWorkspaceFileSearchSessions(ws.ID)
	ws.invokeShutdown()
	b.releasePrincipalWorkspace(ws)
	return ws.shutdownErr
}

// SetCurrentSession records which session the given client is
// currently viewing within the workspace. Passing an empty sessionID
// clears the client's current-session entry (e.g. the client has
// returned to the landing screen).
//
// The client must be actually attached — i.e. its [clientState] entry
// must exist and have at least one live stream. A bare creation hold
// (streams == 0) is rejected with [ErrClientNotAttached]. This
// guards against zombie writes from a client that has detached and
// against ghost presence from a hold-only client that never opened an
// workspace channel.
func (b *Backend) SetCurrentSession(workspaceID, clientID, sessionID string) error {
	return b.SetCurrentSessionSelection(workspaceID, clientID, proto.CurrentSession{SessionID: sessionID})
}

// SetCurrentSessionSelection orders presence at the actual receiver write.
// Network cancellation is not an ordering guarantee: an older handler may
// finish after its caller has stopped waiting. The high-water mark prevents
// that handler (or an old reconnect replay) from replacing a newer selection.
func (b *Backend) SetCurrentSessionSelection(workspaceID, clientID string, selection proto.CurrentSession) error {
	if _, err := validateClientID(clientID); err != nil {
		return err
	}
	if selection.SelectionGeneration != nil && *selection.SelectionGeneration == 0 {
		return ErrSessionSelectionInvalid
	}
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return ErrWorkspaceNotFound
	}
	ws.clientsMu.Lock()
	defer ws.clientsMu.Unlock()
	cs, ok := ws.clients[clientID]
	if !ok || cs.streams == 0 {
		// No entry, or hold-only (no live stream): refuse the
		// write. The presence record this is meant to feed
		// should only reflect clients that can actually observe
		// session events.
		return ErrClientNotAttached
	}
	if selection.SelectionGeneration == nil {
		if cs.currentSessionGeneration != 0 {
			return ErrSessionSelectionConflict
		}
	} else {
		generation := *selection.SelectionGeneration
		if generation < cs.currentSessionGeneration {
			return nil
		}
		if generation == cs.currentSessionGeneration {
			if selection.SessionID != cs.currentSessionID {
				return ErrSessionSelectionConflict
			}
			return nil
		}
		cs.currentSessionGeneration = generation
	}
	cs.currentSessionID = selection.SessionID
	return nil
}

// AttachedClients returns the number of clients currently viewing
// sessionID in the given workspace. Only clients with at least one live
// workspace channel (streams > 0) AND a matching currentSessionID are counted;
// pure creation holds do not contribute. Returns [ErrWorkspaceNotFound]
// if the workspace is unknown.
func (b *Backend) AttachedClients(workspaceID, sessionID string) (int, error) {
	ws, ok := b.workspaces.Get(workspaceID)
	if !ok {
		return 0, ErrWorkspaceNotFound
	}
	return ws.AttachedClientsForSession(sessionID), nil
}

// AttachedClientsForSession returns the number of clients in this
// workspace whose currentSessionID equals sessionID and which have at
// least one live workspace channel. Hold-only clients (streams == 0) do not
// contribute. Acquires the workspace's [clientsMu] briefly; the
// returned count is a point-in-time snapshot.
func (w *Workspace) ConnectedClients() int {
	w.clientsMu.Lock()
	defer w.clientsMu.Unlock()
	connected := 0
	for _, client := range w.clients {
		if client.streams > 0 {
			connected++
		}
	}
	return connected
}

func (w *Workspace) AttachedClientsForSession(sessionID string) int {
	w.clientsMu.Lock()
	defer w.clientsMu.Unlock()
	n := 0
	for _, cs := range w.clients {
		if cs.streams > 0 && cs.currentSessionID == sessionID {
			n++
		}
	}
	return n
}

// GetWorkspaceProto returns the proto representation of a workspace.
func (b *Backend) GetWorkspaceProto(id string) (proto.Workspace, error) {
	ws, err := b.GetWorkspace(id)
	if err != nil {
		return proto.Workspace{}, err
	}
	return workspaceToProto(ws), nil
}

// VersionInfo returns server version information.
func (b *Backend) VersionInfo() proto.VersionInfo {
	return proto.VersionInfo{
		Version:   version.Version,
		Commit:    version.Commit,
		BuildID:   version.BuildID,
		GoVersion: runtime.Version(),
		Platform:  fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
	}
}

// Shutdown initiates a graceful server shutdown.
func (b *Backend) Shutdown() {
	b.closeAllWorkspaceFileSearchSessions()
	b.mu.Lock()
	b.closing = true
	fn := b.shutdownFn
	b.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// ShutdownIfIdle shuts the server down only when it is hosting no
// workspaces and has no creates in flight, reporting false when it declined
// because work is live.
//
// This is the only shutdown a client may request. A client asks in order to
// replace a version-mismatched server, and it cannot check idleness itself
// without a second round trip a new session can slip into. Deciding here,
// under the lock creates and teardowns take, closes that window: the answer
// is atomic, and granting it latches the decision so creates arriving
// afterwards are refused.
func (b *Backend) ShutdownIfIdle() bool {
	b.mu.Lock()
	live, pending := b.workspaces.Len(), b.pending
	idle := live == 0 && pending == 0 && len(b.drainingPaths) == 0
	if idle {
		b.closing = true
	}
	fn := b.shutdownFn
	b.mu.Unlock()
	if !idle {
		slog.Warn("Refusing shutdown request: server is not idle",
			"workspaces", live, "pending_creates", pending)
		return false
	}
	if fn != nil {
		fn()
	}
	return true
}

// resolveWorkspaceKey returns a stable canonical form of path suitable
// for use as a dedup key, resolving existing symlinked parents even when
// the final directory does not exist yet.
func withinWorkspaceRoots(path string, roots []string) bool {
	for _, root := range roots {
		if fsext.HasPrefix(path, root) {
			return true
		}
	}
	return false
}

func resolveWorkspaceKey(path string) (string, error) {
	return fsext.CanonicalPath(path)
}

// validateClientID returns the trimmed UUID string or an error if the
// input is empty or not a valid UUID.
func validateClientID(id string) (string, error) {
	if id == "" {
		return "", ErrInvalidClientID
	}
	if _, err := uuid.Parse(id); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidClientID, err)
	}
	return id, nil
}

func workspaceToProto(ws *Workspace) proto.Workspace {
	cfg := ws.Cfg.Config()
	out := proto.Workspace{
		ID:                 ws.ID,
		Path:               ws.Path,
		ConnectedClients:   ws.ConnectedClients(),
		YOLO:               ws.Cfg.Overrides().SkipPermissionRequests,
		Channels:           ws.Cfg.Overrides().EnabledChannels,
		DataDir:            cfg.Options.DataDirectory,
		RequestedDataDir:   ws.requestedDataDir,
		Debug:              cfg.Options.Debug,
		Config:             cfg.RedactedForTransport(),
		ProviderSurfaces:   config.ProviderSurfaces(cfg),
		ProviderLoadIssues: cfg.ProviderLoadIssues(),
		Authority:          ws.Cfg.RemoteAuthority(),
		Env:                ws.Env,
		Version:            version.Version,
	}
	if out.Authority == nil {
		out.Authority = &config.RemoteAuthority{Mode: "server", Principal: ws.principal}
	}
	if ws.Skills != nil {
		out.Skills = skillStatesToProto(ws.Skills.States())
	}
	return out
}

// logFirstWinsMismatch emits a debug line whenever a second
// CreateWorkspace at the same resolved path arrives with flags that
// differ from the originating workspace. The existing workspace wins;
// the incoming flags are silently ignored.
//
// The comparison is done against the incoming args as the caller sent
// them — including empty/zero values — rather than after defaulting.
// This means that, for example, a second caller who omits DataDir
// while the first set one will still log the mismatch.
func logFirstWinsMismatch(existing *Workspace, args proto.Workspace) {
	existingCfg := existing.Cfg.Config()
	existingYOLO := existing.Cfg.Overrides().SkipPermissionRequests
	existingChannels := existing.Cfg.Overrides().EnabledChannels
	if existingYOLO == args.YOLO &&
		existingCfg.Options.Debug == args.Debug &&
		existingCfg.Options.DataDirectory == args.DataDir &&
		stringSlicesEqual(existing.Env, args.Env) &&
		stringSlicesEqual(existingChannels, args.Channels) {
		return
	}
	slog.Debug(
		"Workspace flag mismatch on duplicate create; first wins",
		"workspace_id", existing.ID,
		"path", existing.Path,
		"existing_yolo", existingYOLO,
		"requested_yolo", args.YOLO,
		"existing_debug", existingCfg.Options.Debug,
		"requested_debug", args.Debug,
		"existing_data_dir", existingCfg.Options.DataDirectory,
		"requested_data_dir", args.DataDir,
		"existing_env", existing.Env,
		"requested_env", args.Env,
		"existing_channels", existingChannels,
		"requested_channels", args.Channels,
	)
}

// stringSlicesEqual reports whether a and b contain the same strings
// in the same order. nil and empty are treated as equal.
func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// DetachGrace is advertised before accepting client-owned credentials.
func (b *Backend) DetachGrace() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return max(b.detachGrace, 0)
}
