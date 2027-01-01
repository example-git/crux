package permission

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/google/uuid"
)

// hookApprovalKey is the unexported context key used to mark a tool call as
// pre-approved by a PreToolUse hook. The value is the tool call ID so an
// approval can't be reused across calls that happen to share a context.
type (
	hookApprovalKey          struct{}
	planExecutionApprovalKey struct{}
	runApprovalKey           struct{}
	subagentKey              struct{}
	detachedAgentKey         struct{}
)

// WithHookApproval returns a context that marks the given tool call ID as
// pre-approved by a hook. When the permission service sees a matching
// request it short-circuits the normal prompt and grants immediately.
func WithHookApproval(ctx context.Context, toolCallID string) context.Context {
	return context.WithValue(ctx, hookApprovalKey{}, toolCallID)
}

// hookApproved reports whether the context carries a hook approval for the
// given tool call ID.
func hookApproved(ctx context.Context, toolCallID string) bool {
	if toolCallID == "" {
		return false
	}
	v, _ := ctx.Value(hookApprovalKey{}).(string)
	return v == toolCallID
}

func WithPlanExecutionApproval(ctx context.Context) context.Context {
	return context.WithValue(ctx, planExecutionApprovalKey{}, true)
}

func planExecutionApproved(ctx context.Context) bool {
	approved, _ := ctx.Value(planExecutionApprovalKey{}).(bool)
	return approved
}

// WithRunApproval scopes permission bypass to the lifetime of ctx. Callers must
// derive this context independently for each accepted top-level run; unlike
// AutoApproveSession, the approval is never retained by the permission service.
func WithRunApproval(ctx context.Context) context.Context {
	return context.WithValue(ctx, runApprovalKey{}, true)
}

func runApproved(ctx context.Context) bool {
	approved, _ := ctx.Value(runApprovalKey{}).(bool)
	return approved
}

var (
	ErrInteractivePermissionUnavailable = errors.New("interactive_permission_unavailable")
	ErrSubagentCodebaseSearch           = errors.New("subagents cannot use codebase_search")
	ErrSubagentLaunch                   = errors.New("subagents cannot launch subagents")
	ErrSubagentBackgroundTask           = errors.New("subagents cannot start background tasks")
)

func WithSubagent(ctx context.Context) context.Context {
	return context.WithValue(ctx, subagentKey{}, true)
}

func IsSubagent(ctx context.Context) bool {
	subagent, _ := ctx.Value(subagentKey{}).(bool)
	return subagent
}

// RunOverrides carries only submission-scoped authority across queue handoffs.
// Keep a detachable agent's live flag rather than freezing its current value.
type RunOverrides struct {
	approved bool
	detached bool
	live     *atomic.Bool
}

func CaptureRunOverrides(ctx context.Context) RunOverrides {
	detached, _ := ctx.Value(detachedAgentKey{}).(bool)
	live, _ := ctx.Value(detachedAgentKey{}).(*atomic.Bool)
	return RunOverrides{approved: runApproved(ctx), detached: detached, live: live}
}

// Apply masks both inherited overrides even when the submission has none.
func (r RunOverrides) Apply(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, runApprovalKey{}, r.approved)
	if r.live != nil {
		return context.WithValue(ctx, detachedAgentKey{}, r.live)
	}
	return context.WithValue(ctx, detachedAgentKey{}, r.detached)
}

func WithDetachedAgent(ctx context.Context) context.Context {
	return context.WithValue(ctx, detachedAgentKey{}, true)
}

func WithDetachableAgent(ctx context.Context) (context.Context, func()) {
	detached := &atomic.Bool{}
	return context.WithValue(ctx, detachedAgentKey{}, detached), func() { detached.Store(true) }
}

func IsDetachedAgent(ctx context.Context) bool {
	if detached, ok := ctx.Value(detachedAgentKey{}).(*atomic.Bool); ok {
		return detached.Load()
	}
	detached, _ := ctx.Value(detachedAgentKey{}).(bool)
	return detached
}

type CreatePermissionRequest struct {
	SessionID               string `json:"session_id"`
	ToolCallID              string `json:"tool_call_id"`
	ToolName                string `json:"tool_name"`
	Description             string `json:"description"`
	Action                  string `json:"action"`
	Params                  any    `json:"params"`
	Path                    string `json:"path"`
	RequireExplicitApproval bool   `json:"-"`
	IgnoreSkipRequests      bool   `json:"-"`
	AllowDetachedPrompt     bool   `json:"-"`
}

type PermissionNotification struct {
	ToolCallID string `json:"tool_call_id"`
	Granted    bool   `json:"granted"`
	Denied     bool   `json:"denied"`
}

type PermissionRequest struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	ToolCallID  string `json:"tool_call_id"`
	ToolName    string `json:"tool_name"`
	Description string `json:"description"`
	Action      string `json:"action"`
	Params      any    `json:"params"`
	Path        string `json:"path"`
}

type Service interface {
	pubsub.Subscriber[PermissionRequest]
	GrantPersistent(permission PermissionRequest) bool
	Grant(permission PermissionRequest) bool
	Deny(permission PermissionRequest) bool
	Request(ctx context.Context, opts CreatePermissionRequest) (bool, error)
	AutoApproveSession(sessionID string)
	SetSkipRequests(skip bool)
	SkipRequests() bool
	SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[PermissionNotification]
	Pending() *PermissionRequest
}

// PermissionKey is a composite key for session permission lookups.
// PermissionKey identifies a persistent session-level permission grant.
//
// Security design note: Crux intentionally scopes persistent session grants by
// (SessionID, ToolName, Action, Path) rather than Crush's per-command GrantKey.
// Crux is built for operators working in trusted workspaces during active
// debugging, where re-prompting on every bash subcommand/flag variant creates
// high friction without protecting a hostile-repo boundary.
type PermissionKey struct {
	SessionID string
	ToolName  string
	Action    string
	Path      string
}

type pendingRequest struct {
	req PermissionRequest
	ch  chan bool
}

type permissionService struct {
	*pubsub.Broker[PermissionRequest]

	notificationBroker    *pubsub.Broker[PermissionNotification]
	workingDir            string
	sessionPermissions    *csync.Map[PermissionKey, bool]
	pendingRequests       *csync.Map[string, pendingRequest]
	autoApproveSessions   map[string]bool
	autoApproveSessionsMu sync.RWMutex
	skip                  atomic.Bool
	allowedTools          []string
	trustedPaths          []string

	// used to make sure we only process one request at a time
	requestMu       sync.Mutex
	activeRequest   *PermissionRequest
	activeRequestMu sync.Mutex
}

func (s *permissionService) Pending() *PermissionRequest {
	s.activeRequestMu.Lock()
	defer s.activeRequestMu.Unlock()
	if s.activeRequest == nil {
		return nil
	}
	request := *s.activeRequest
	return &request
}

// resolve atomically removes the pending request entry for the given
// permission and, if it was still pending, publishes exactly one
// PermissionNotification and forwards the outcome to the waiter on
// respCh. It returns true if this call resolved the request, false if
// it had already been resolved (e.g., by another concurrent caller) or
// the request ID is unknown.
//
// If onResolve is non-nil it runs after the pending entry has been
// taken but before the notification is published or the waiter is
// unblocked. This lets GrantPersistent record the session permission
// only when it actually wins the race, so a losing GrantPersistent
// that lost to a Deny does not leak an auto-approve entry.
//
// All three public resolution methods (Grant, GrantPersistent, Deny)
// route through this helper so multi-subscriber UIs can race safely:
// the first caller wins, the rest become no-ops.
func (s *permissionService) resolve(permission PermissionRequest, granted, denied bool, onResolve func(PermissionRequest)) bool {
	pending, ok := s.pendingRequests.Take(permission.ID)
	if !ok {
		return false
	}

	// Always trust the server-issued request stored at Request() time rather
	// than caller-echoed fields, so only the unguessable ID identifies what
	// is being granted or denied.
	issued := pending.req
	if onResolve != nil {
		onResolve(issued)
	}

	s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
		ToolCallID: issued.ToolCallID,
		Granted:    granted,
		Denied:     denied,
	})

	// pending.ch is buffered (cap 1) and only ever has at most one sender
	// per request because Take removes the entry under the map lock,
	// so this send never blocks.
	pending.ch <- granted

	s.activeRequestMu.Lock()
	if s.activeRequest != nil && s.activeRequest.ID == issued.ID {
		s.activeRequest = nil
	}
	s.activeRequestMu.Unlock()
	return true
}

func (s *permissionService) GrantPersistent(permission PermissionRequest) bool {
	// Record the persistent grant only if this call wins the
	// pending-request race. Otherwise a losing GrantPersistent that
	// lost to a Deny would still leave an auto-approve entry behind,
	// silently flipping later denied calls to allowed.
	return s.resolve(permission, true, false, func(issued PermissionRequest) {
		s.sessionPermissions.Set(PermissionKey{
			SessionID: issued.SessionID,
			ToolName:  issued.ToolName,
			Action:    issued.Action,
			Path:      issued.Path,
		}, true)
	})
}

func (s *permissionService) Grant(permission PermissionRequest) bool {
	return s.resolve(permission, true, false, nil)
}

func (s *permissionService) Deny(permission PermissionRequest) bool {
	return s.resolve(permission, false, true, nil)
}

func (s *permissionService) Request(ctx context.Context, opts CreatePermissionRequest) (bool, error) {
	if (s.skip.Load() && !opts.IgnoreSkipRequests) || (!opts.RequireExplicitApproval && (planExecutionApproved(ctx) || runApproved(ctx))) {
		return true, nil
	}

	commandKey := opts.ToolName + ":" + opts.Action
	if !opts.RequireExplicitApproval && (slices.Contains(s.allowedTools, commandKey) || slices.Contains(s.allowedTools, opts.ToolName)) {
		return true, nil
	}
	if opts.Path != "" {
		resolvedPath, err := fsext.CanonicalPath(opts.Path)
		if err != nil {
			return false, fmt.Errorf("failed to resolve permission path: %w", err)
		}
		opts.Path = resolvedPath
	}
	if !opts.RequireExplicitApproval && s.isTrustedFileRequest(opts) {
		return true, nil
	}

	if !opts.RequireExplicitApproval && hookApproved(ctx, opts.ToolCallID) {
		s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
			ToolCallID: opts.ToolCallID,
			Granted:    true,
		})
		return true, nil
	}

	fileInfo, err := os.Stat(opts.Path)
	dir := opts.Path
	if err == nil {
		if fileInfo.IsDir() {
			dir = opts.Path
		} else {
			dir = filepath.Dir(opts.Path)
		}
	}
	if dir == "." {
		dir = s.workingDir
	}
	permission := PermissionRequest{
		ID:          uuid.New().String(),
		Path:        dir,
		SessionID:   opts.SessionID,
		ToolCallID:  opts.ToolCallID,
		ToolName:    opts.ToolName,
		Description: opts.Description,
		Action:      opts.Action,
		Params:      opts.Params,
	}

	s.autoApproveSessionsMu.RLock()
	autoApprove := !opts.RequireExplicitApproval && s.autoApproveSessions[opts.SessionID]
	s.autoApproveSessionsMu.RUnlock()
	_, persistentlyGranted := s.sessionPermissions.Get(PermissionKey{
		SessionID: permission.SessionID,
		ToolName:  permission.ToolName,
		Action:    permission.Action,
		Path:      permission.Path,
	})

	if IsDetachedAgent(ctx) && !opts.AllowDetachedPrompt {
		if autoApprove || persistentlyGranted {
			s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
				ToolCallID: opts.ToolCallID,
				Granted:    true,
			})
			return true, nil
		}
		s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
			ToolCallID: opts.ToolCallID,
			Denied:     true,
		})
		return false, fmt.Errorf("%w: detached agent cannot request interactive approval for %s:%s", ErrInteractivePermissionUnavailable, opts.ToolName, opts.Action)
	}

	s.requestMu.Lock()
	defer s.requestMu.Unlock()

	s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
		ToolCallID: opts.ToolCallID,
	})
	if autoApprove || persistentlyGranted {
		s.notificationBroker.Publish(pubsub.CreatedEvent, PermissionNotification{
			ToolCallID: opts.ToolCallID,
			Granted:    true,
		})
		return true, nil
	}

	s.activeRequestMu.Lock()
	s.activeRequest = &permission
	s.activeRequestMu.Unlock()
	defer func() {
		s.activeRequestMu.Lock()
		if s.activeRequest != nil && s.activeRequest.ID == permission.ID {
			s.activeRequest = nil
		}
		s.activeRequestMu.Unlock()
	}()

	respCh := make(chan bool, 1)
	s.pendingRequests.Set(permission.ID, pendingRequest{req: permission, ch: respCh})
	defer s.pendingRequests.Del(permission.ID)

	s.Publish(pubsub.CreatedEvent, permission)

	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case granted := <-respCh:
		return granted, nil
	}
}

func (s *permissionService) AutoApproveSession(sessionID string) {
	s.autoApproveSessionsMu.Lock()
	s.autoApproveSessions[sessionID] = true
	s.autoApproveSessionsMu.Unlock()
}

func (s *permissionService) SubscribeNotifications(ctx context.Context) <-chan pubsub.Event[PermissionNotification] {
	return s.notificationBroker.Subscribe(ctx)
}

func (s *permissionService) SetSkipRequests(skip bool) {
	s.skip.Store(skip)
}

func (s *permissionService) SkipRequests() bool {
	return s.skip.Load()
}

func (s *permissionService) isTrustedFileRequest(opts CreatePermissionRequest) bool {
	if !slices.Contains([]string{"view", "write", "edit", "multiedit"}, opts.ToolName) || opts.Path == "" {
		return false
	}
	for _, root := range s.trustedPaths {
		if pathWithin(root, opts.Path) {
			return true
		}
	}
	return false
}

func pathWithin(root, candidate string) bool {
	return fsext.HasPrefix(candidate, root)
}

func NewPermissionService(workingDir string, skip bool, allowedTools []string, trustedPaths ...string) Service {
	svc := &permissionService{
		Broker:              pubsub.NewBroker[PermissionRequest](),
		notificationBroker:  pubsub.NewBroker[PermissionNotification](),
		workingDir:          workingDir,
		sessionPermissions:  csync.NewMap[PermissionKey, bool](),
		autoApproveSessions: make(map[string]bool),
		allowedTools:        allowedTools,
		trustedPaths:        trustedPaths,
		pendingRequests:     csync.NewMap[string, pendingRequest](),
	}
	svc.skip.Store(skip)
	return svc
}
