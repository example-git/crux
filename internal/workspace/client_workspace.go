package workspace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/example-git/crux/foundation/liaison/protocol"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/agent/notify"
	"github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/commands"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/herdr"
	"github.com/example-git/crux/internal/history"
	"github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/lsp"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providerauth"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/question"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/skills"
	managedtask "github.com/example-git/crux/internal/task"
	"github.com/example-git/crux/internal/version"
	"github.com/pkg/browser"
)

// ClientWorkspace implements the Workspace interface by delegating all
// operations to a remote server via the client SDK. It caches the
// proto.Workspace returned at creation time and refreshes it after
// config-mutating operations.
type ClientWorkspace struct {
	client    *client.Client
	authority *clientAuthority

	mu                       sync.RWMutex
	endpoint                 EndpointInfo
	connectedClients         atomic.Int32
	refreshSequence          atomic.Uint64
	appliedRefresh           uint64
	providerAuthReadSequence atomic.Uint64
	providerAuthAppliedRead  uint64
	providerAuthGeneration   providerauth.Generation
	providerAuthWorkspaceID  string
	ws                       proto.Workspace
	skills                   *skills.Manager

	// subCtx bounds the lifetime of the event subscription (and its
	// reconnect loop). Shutdown cancels it so Subscribe stops
	// reconnecting instead of racing the teardown.
	subCtx    context.Context
	subCancel context.CancelFunc
	// subStarted reports whether the subscription loop ever ran, and
	// subDone is closed when it returns. Shutdown uses them to let an
	// in-flight workspace recovery finish before it says goodbye to the
	// server, so the workspace it releases is the one recovery just
	// minted.
	subStarted atomic.Bool
	subDone    chan struct{}

	// herdrClient reports agent state to herdr when running inside
	// a herdr-managed pane. Nil when not in a herdr environment.
	herdrClient *herdr.Client
}

// Reconnect backoff bounds for the workspace channel. Declared
// as vars (not consts) so tests can shrink the delays.
var (
	channelReconnectInitialBackoff = 250 * time.Millisecond
	channelReconnectMaxBackoff     = 10 * time.Second
)

// NewClientWorkspace creates a new ClientWorkspace that proxies all
// operations through the given client SDK. The ws parameter is the
// proto.Workspace snapshot returned by the server at creation time. The
// snapshot's Skills field seeds a process-local skills.Manager so the
// TUI sees discovery state before the first channel event arrives. The
// manager is constructed with WithGlobalMirror because the client
// process represents exactly one workspace and the TUI reads
// skills.GetLatestStates directly at construction time.
func NewClientWorkspace(c *client.Client, ws proto.Workspace) *ClientWorkspace {
	return newClientWorkspace(c, ws, true)
}

func NewProtocolClientWorkspace(c *client.Client, ws proto.Workspace) *ClientWorkspace {
	return newClientWorkspace(c, ws, false)
}

func (cw *ClientWorkspace) EndpointInfo() EndpointInfo {
	cw.mu.RLock()
	info := cw.endpoint
	if info.Mode == "" {
		info.Mode = EndpointLocalDaemon
	}
	if info.WorkspaceID == "" {
		info.WorkspaceID = cw.ws.ID
	}
	cw.mu.RUnlock()
	if cw.client != nil {
		if live, ok := cw.client.WorkspaceConnectedClients(info.WorkspaceID); ok && live > 0 {
			info.ConnectedClients = live
			return info
		}
	}
	if clients := int(cw.connectedClients.Load()); clients > 0 {
		info.ConnectedClients = clients
	}
	return info
}

func (cw *ClientWorkspace) SetEndpointInfo(info EndpointInfo) {
	cw.mu.Lock()
	cw.endpoint = info
	cw.mu.Unlock()
}

func newClientWorkspace(c *client.Client, ws proto.Workspace, terminal bool) *ClientWorkspace {
	if ws.Config != nil {
		ws.Config.SetupAgents()
	}
	states := protoToSkillStates(ws.Skills)
	var options []skills.ManagerOption
	var reporter *herdr.Client
	if terminal {
		options = append(options, skills.WithGlobalMirror())
		reporter = herdr.Init()
	}
	mgr := skills.NewManager(nil, nil, states, options...)
	subCtx, subCancel := context.WithCancel(context.Background())
	cw := &ClientWorkspace{
		authority:   newClientAuthority(c, ws),
		client:      c,
		ws:          ws,
		skills:      mgr,
		subCtx:      subCtx,
		subCancel:   subCancel,
		subDone:     make(chan struct{}),
		herdrClient: reporter,
	}
	cw.connectedClients.Store(int32(max(0, ws.ConnectedClients)))
	return cw
}

// refreshWorkspace re-fetches the workspace from the server, updating
// the cached snapshot. Called after config-mutating operations.
func (w *ClientWorkspace) refreshWorkspace() {
	if err := w.refreshWorkspaceContext(context.Background()); err != nil {
		slog.Error("Failed to refresh workspace", "error", err)
	}
}

func (w *ClientWorkspace) refreshWorkspaceContext(ctx context.Context) error {
	workspaceID := w.workspaceID()
	sequence := w.refreshSequence.Add(1)
	updated, err := w.client.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return err
	}
	if updated.Config != nil {
		updated.Config.SetupAgents()
	}
	w.mu.Lock()
	if w.ws.ID == workspaceID && sequence >= w.appliedRefresh && !olderClientAuthority(updated.Authority, w.ws.Authority) {
		w.appliedRefresh = sequence
		w.ws = *updated
		if updated.ConnectedClients > 0 {
			w.connectedClients.Store(int32(updated.ConnectedClients))
		}
	}
	w.mu.Unlock()
	return nil
}

// cached returns a snapshot of the cached workspace.
func (w *ClientWorkspace) cached() proto.Workspace {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.ws
}

// workspaceID returns the cached workspace ID.
func (w *ClientWorkspace) workspaceID() string {
	return w.cached().ID
}

// -- Sessions --

func (w *ClientWorkspace) CreateSession(ctx context.Context, title string) (session.Session, error) {
	sess, err := w.client.CreateSession(ctx, w.workspaceID(), title)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*sess), nil
}

func (w *ClientWorkspace) GetSession(ctx context.Context, sessionID string) (session.Session, error) {
	ctx, id, done, err := w.sessionReadContext(ctx)
	defer done()
	if err != nil {
		return session.Session{}, err
	}
	sess, err := w.client.GetSession(ctx, id, sessionID)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*sess), nil
}

func (w *ClientWorkspace) ListSessions(ctx context.Context) ([]session.Session, error) {
	ctx, id, done, err := w.sessionReadContext(ctx)
	defer done()
	if err != nil {
		return nil, err
	}
	protoSessions, err := w.client.ListSessions(ctx, id)
	if err != nil {
		return nil, err
	}
	sessions := make([]session.Session, len(protoSessions))
	for i, s := range protoSessions {
		sessions[i] = protoToSession(s)
	}
	return sessions, nil
}

func (w *ClientWorkspace) SaveSession(ctx context.Context, sess session.Session) (session.Session, error) {
	saved, err := w.client.SaveSession(ctx, w.workspaceID(), sessionToProto(sess))
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) SetSessionMode(ctx context.Context, sessionID string, mode session.Mode) (session.Session, error) {
	saved, err := w.client.SetSessionMode(ctx, w.workspaceID(), sessionID, string(mode))
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) SetSessionModels(ctx context.Context, sessionID string, revision int64, models config.AgentModelState) (session.Session, error) {
	saved, err := w.client.SetSessionModels(ctx, w.workspaceID(), sessionID, revision, models)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) SetSessionAnalysisEffort(ctx context.Context, sessionID, effort string) (session.Session, error) {
	saved, err := w.client.SetSessionAnalysisEffort(ctx, w.workspaceID(), sessionID, effort)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) SetSessionGoal(ctx context.Context, sessionID, objective string) (session.Session, error) {
	saved, err := w.client.UpdateSessionGoal(ctx, w.workspaceID(), sessionID, proto.SessionGoalRequest{
		Action:    "set",
		Objective: objective,
	})
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) SetSessionGoalStatus(ctx context.Context, sessionID string, generation int64, status session.GoalStatus, goalError string) (session.Session, error) {
	saved, err := w.client.UpdateSessionGoal(ctx, w.workspaceID(), sessionID, proto.SessionGoalRequest{
		Action:     "status",
		Status:     string(status),
		Generation: generation,
		Error:      goalError,
	})
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) StopSessionGoal(ctx context.Context, sessionID string, generation int64) (session.Session, error) {
	saved, err := w.client.UpdateSessionGoal(ctx, w.workspaceID(), sessionID, proto.SessionGoalRequest{Action: "stop", Generation: generation})
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) ClearSessionGoal(ctx context.Context, sessionID string) (session.Session, error) {
	saved, err := w.client.UpdateSessionGoal(ctx, w.workspaceID(), sessionID, proto.SessionGoalRequest{Action: "clear"})
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*saved), nil
}

func (w *ClientWorkspace) DeleteSession(ctx context.Context, sessionID string) error {
	return w.client.DeleteSession(ctx, w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) CreateAgentToolSessionID(messageID, toolCallID string) string {
	return fmt.Sprintf("%s$$%s", messageID, toolCallID)
}

func (w *ClientWorkspace) ParseAgentToolSessionID(sessionID string) (string, string, bool) {
	parts := strings.Split(sessionID, "$$")
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// SetCurrentSession reports the session this client is currently
// viewing to the server. Empty sessionID clears the entry. Errors
// are propagated to the caller; the TUI logs and ignores them since
// the presence record is a hint, not correctness-critical state.
func (w *ClientWorkspace) SetCurrentSession(ctx context.Context, sessionID string) error {
	ctx, done := providerAuthContext(ctx, w.subCtx)
	defer done()
	id := w.workspaceID()
	// Reject a stale incarnation even if no SDK request can be constructed.
	if err := checkSessionWorkspace(ctx, id); err != nil {
		return err
	}
	selection, err := w.client.PrepareCurrentSession(id, sessionID, func() error {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.ws.ID != id {
			return errors.New("workspace changed while reporting the session")
		}
		if err := checkSessionWorkspace(ctx, id); err != nil {
			return err
		}
		w.herdrClient.SetSessionID(sessionID)
		return nil
	})
	if err != nil {
		return err
	}
	return w.client.SendCurrentSessionSelection(ctx, id, selection)
}

// -- Messages --

func (w *ClientWorkspace) ListMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	ctx, id, done, err := w.sessionReadContext(ctx)
	defer done()
	if err != nil {
		return nil, err
	}
	msgs, err := w.client.ListMessages(ctx, id, sessionID)
	if err != nil {
		return nil, err
	}
	return protoToMessages(msgs), nil
}

func (w *ClientWorkspace) ListUserMessages(ctx context.Context, sessionID string) ([]message.Message, error) {
	ctx, id, done, err := w.sessionReadContext(ctx)
	defer done()
	if err != nil {
		return nil, err
	}
	msgs, err := w.client.ListUserMessages(ctx, id, sessionID)
	if err != nil {
		return nil, err
	}
	return protoToMessages(msgs), nil
}

func (w *ClientWorkspace) ListAllUserMessages(ctx context.Context) ([]message.Message, error) {
	ctx, id, done, err := w.sessionReadContext(ctx)
	defer done()
	if err != nil {
		return nil, err
	}
	msgs, err := w.client.ListAllUserMessages(ctx, id)
	if err != nil {
		return nil, err
	}
	return protoToMessages(msgs), nil
}

// -- Agent --

func (w *ClientWorkspace) AgentRun(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) error {
	// The interactive TUI does not consume notify.RunComplete for
	// completion detection (it observes message events directly),
	// so passing an empty RunID is correct here: it skips the
	// correlator stamping path without functional consequences.
	return w.client.SendMessage(ctx, w.workspaceID(), sessionID, "", prompt, attachments...)
}

func (w *ClientWorkspace) AgentRunShellCommand(ctx context.Context, sessionID, command string, termWidth int, _ func(string), _ bool) (proto.ShellCommandResponse, error) {
	return w.client.RunShellCommand(ctx, w.workspaceID(), sessionID, command, termWidth)
}

func (w *ClientWorkspace) AgentCancel(sessionID string) {
	_ = w.client.CancelAgentSession(context.Background(), w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) AgentIsBusy() bool {
	info, err := w.client.GetAgentInfo(context.Background(), w.workspaceID())
	if err != nil {
		return false
	}
	return info.IsBusy
}

func (w *ClientWorkspace) AgentIsSessionBusy(sessionID string) bool {
	info, err := w.client.GetAgentSessionInfo(context.Background(), w.workspaceID(), sessionID)
	if err != nil {
		return false
	}
	return info.IsBusy
}

func (w *ClientWorkspace) AgentModel() AgentModel {
	info, err := w.client.GetAgentInfo(context.Background(), w.workspaceID())
	if err != nil {
		return AgentModel{}
	}
	return AgentModel{
		CatalogModel: info.Model,
		ModelCfg:     info.ModelCfg,
	}
}

func (w *ClientWorkspace) AgentInstructionSnapshot(ctx context.Context) (agent.InstructionSnapshot, error) {
	return w.client.GetAgentInstructions(ctx, w.workspaceID())
}

func (w *ClientWorkspace) AgentIsReady() bool {
	return w.AgentReadyErr() == nil
}

func (w *ClientWorkspace) AgentReadyErr() error {
	info, err := w.client.GetAgentInfo(context.Background(), w.workspaceID())
	if err != nil {
		if errors.Is(err, client.ErrNotFound) {
			// The server answered, it just does not know this workspace
			// any more. The subscription loop is already re-registering;
			// saying "lost connection" here would be plainly wrong.
			return ErrWorkspaceGone
		}
		// The workspace/server could not be reached. This is distinct
		// from an initialized-but-not-ready agent: the server may have
		// torn the workspace down or restarted underneath us.
		return fmt.Errorf("%w: %v", ErrServerUnreachable, err)
	}
	if !info.IsReady {
		return ErrAgentNotInitialized
	}
	return nil
}

func (w *ClientWorkspace) AgentQueuedPromptsList(sessionID string) []agent.QueuedPrompt {
	queued, err := w.client.GetAgentSessionQueuedPromptsList(context.Background(), w.workspaceID(), sessionID)
	if err != nil {
		return nil
	}
	prompts := make([]agent.QueuedPrompt, len(queued))
	for i, prompt := range queued {
		prompts[i] = agent.QueuedPrompt{
			DeliveryMode: agent.DeliveryMode(prompt.DeliveryMode),
			SubmissionID: prompt.SubmissionID,
			Prompt:       prompt.Prompt,
		}
	}
	return prompts
}

func (w *ClientWorkspace) AgentClearQueue(sessionID string) {
	_ = w.client.ClearAgentSessionQueuedPrompts(context.Background(), w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) ForegroundTaskControl(ctx context.Context, sessionID string, detach bool) (int, error) {
	return w.client.ForegroundTaskControl(ctx, w.workspaceID(), sessionID, detach)
}

func (w *ClientWorkspace) AgentDetachForegroundJobs() int {
	n, _ := w.client.AgentDetachForegroundJobs(context.Background(), w.workspaceID())
	return n
}

func (w *ClientWorkspace) AgentSummarize(ctx context.Context, sessionID string) error {
	return w.client.AgentSummarizeSession(ctx, w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) SessionRewind(ctx context.Context, sessionID, messageID string, summarize, restoreFiles bool) error {
	return w.client.SessionRewind(ctx, w.workspaceID(), sessionID, messageID, summarize, restoreFiles)
}

func (w *ClientWorkspace) SessionRollback(ctx context.Context, sessionID, messageID string) (message.RollbackResult, error) {
	result, err := w.client.SessionRollback(ctx, w.workspaceID(), sessionID, messageID)
	if err != nil {
		return message.RollbackResult{}, err
	}
	return message.RollbackResult{Session: protoToSession(result.Session), Messages: protoToMessages(result.Messages)}, nil
}

func (w *ClientWorkspace) BranchSession(ctx context.Context, sessionID, upToMessageID string) (session.Session, error) {
	forked, err := w.client.ForkSessionAt(ctx, w.workspaceID(), sessionID, upToMessageID, true)
	if err != nil {
		return session.Session{}, err
	}
	return protoToSession(*forked), nil
}

func (w *ClientWorkspace) AgentSuggestPrompt(ctx context.Context, sessionID string) (string, error) {
	return w.client.AgentSuggestPrompt(ctx, w.workspaceID(), sessionID)
}

func (w *ClientWorkspace) UpdateAgentModel(ctx context.Context, expected config.AgentModelState) error {
	return w.client.UpdateAgent(ctx, w.workspaceID(), expected)
}

func (w *ClientWorkspace) CreateAgentDefinition(ctx context.Context, request proto.CreateAgentDefinitionRequest) (string, error) {
	return w.client.CreateAgentDefinition(ctx, w.workspaceID(), request)
}

func (w *ClientWorkspace) InitCoderAgent(ctx context.Context) error {
	return w.client.InitiateAgentProcessing(ctx, w.workspaceID(), true)
}

func (w *ClientWorkspace) InitCoderAgentNonInteractive(ctx context.Context) error {
	return w.client.InitiateAgentProcessing(ctx, w.workspaceID(), false)
}

func (w *ClientWorkspace) GetDefaultSmallModel(providerID string) (config.SelectedModel, error) {
	return w.GetDefaultSmallModelContext(context.Background(), providerID)
}

func (w *ClientWorkspace) GetDefaultSmallModelContext(ctx context.Context, providerID string) (config.SelectedModel, error) {
	if err := ctx.Err(); err != nil {
		return config.SelectedModel{}, err
	}
	if w.clientOwned() {
		if w.authority == nil {
			return config.SelectedModel{}, errors.New("owning client catalog is unavailable")
		}
		cfg := w.authority.configView()
		known, _ := config.Providers(cfg)
		return config.DefaultSmallModel(cfg, providerID, known)
	}
	model, err := w.client.GetDefaultSmallModel(ctx, w.workspaceID(), providerID)
	if err != nil {
		return config.SelectedModel{}, err
	}
	if model == nil || model.Provider == "" || model.Model == "" {
		return config.SelectedModel{}, errors.New("server returned no default small model")
	}
	return *model, nil
}

// -- Tasks --

func (w *ClientWorkspace) ListTasks(ctx context.Context) ([]managedtask.View, error) {
	return w.client.ListTasks(ctx, w.workspaceID())
}

func (w *ClientWorkspace) TaskOutput(ctx context.Context, id string, wait bool, timeout time.Duration) (managedtask.OutputResult, error) {
	return w.client.TaskOutput(ctx, w.workspaceID(), id, wait, timeout)
}

func (w *ClientWorkspace) RestartTask(ctx context.Context, id string) (managedtask.View, error) {
	return w.client.RestartTask(ctx, w.workspaceID(), id)
}

func (w *ClientWorkspace) StopTask(ctx context.Context, id string) (managedtask.View, error) {
	return w.client.StopTask(ctx, w.workspaceID(), id)
}

func (w *ClientWorkspace) ContinueTask(ctx context.Context, id, parentSessionID, prompt string) (managedtask.View, error) {
	return w.client.ContinueTask(ctx, w.workspaceID(), id, parentSessionID, prompt)
}

func (w *ClientWorkspace) ListTaskNotifications(ctx context.Context, parentSessionID string, unreadOnly bool) ([]managedtask.Notification, error) {
	return w.client.ListTaskNotifications(ctx, w.workspaceID(), parentSessionID, unreadOnly)
}

func (w *ClientWorkspace) MarkTaskNotificationRead(ctx context.Context, notificationID string) (managedtask.Notification, error) {
	return w.client.MarkTaskNotificationRead(ctx, w.workspaceID(), notificationID)
}

// -- Permissions --

func (w *ClientWorkspace) PermissionGrant(perm permission.PermissionRequest) bool {
	resolved, _ := w.client.GrantPermission(context.Background(), w.workspaceID(), proto.PermissionGrant{
		Permission: proto.PermissionRequest{
			ID:          perm.ID,
			SessionID:   perm.SessionID,
			ToolCallID:  perm.ToolCallID,
			ToolName:    perm.ToolName,
			Description: perm.Description,
			Action:      perm.Action,
			Path:        perm.Path,
			Params:      perm.Params,
		},
		Action: proto.PermissionAllow,
	})
	return resolved
}

func (w *ClientWorkspace) PermissionGrantPersistent(perm permission.PermissionRequest) bool {
	resolved, _ := w.client.GrantPermission(context.Background(), w.workspaceID(), proto.PermissionGrant{
		Permission: proto.PermissionRequest{
			ID:          perm.ID,
			SessionID:   perm.SessionID,
			ToolCallID:  perm.ToolCallID,
			ToolName:    perm.ToolName,
			Description: perm.Description,
			Action:      perm.Action,
			Path:        perm.Path,
			Params:      perm.Params,
		},
		Action: proto.PermissionAllowForSession,
	})
	return resolved
}

func (w *ClientWorkspace) PermissionDeny(perm permission.PermissionRequest) bool {
	resolved, _ := w.client.GrantPermission(context.Background(), w.workspaceID(), proto.PermissionGrant{
		Permission: proto.PermissionRequest{
			ID:          perm.ID,
			SessionID:   perm.SessionID,
			ToolCallID:  perm.ToolCallID,
			ToolName:    perm.ToolName,
			Description: perm.Description,
			Action:      perm.Action,
			Path:        perm.Path,
			Params:      perm.Params,
		},
		Action: proto.PermissionDeny,
	})
	return resolved
}

func (w *ClientWorkspace) PermissionSkipRequests() bool {
	skip, err := w.client.GetPermissionsSkipRequests(context.Background(), w.workspaceID())
	if err != nil {
		return false
	}
	return skip
}

func (w *ClientWorkspace) PermissionSetSkipRequests(skip bool) {
	_ = w.client.SetPermissionsSkipRequests(context.Background(), w.workspaceID(), skip)
}

// -- Questions --

// QuestionAnswer submits answers for a question via the client SDK.
func (w *ClientWorkspace) QuestionAnswer(responses []question.Answer) bool {
	protoResp := proto.QuestionAnswer{
		Responses: make([]proto.QuestionResponse, len(responses)),
	}
	for i, r := range responses {
		protoResp.Responses[i] = proto.QuestionResponse{
			QuestionID:  r.QuestionID,
			SelectedIDs: r.SelectedIDs,
			FillInText:  r.FillInText,
			Yes:         r.Yes,
			Notes:       r.Notes,
		}
	}
	resolved, err := w.client.AnswerQuestionBatch(context.Background(), w.workspaceID(), protoResp)
	if err != nil {
		slog.Error("Failed to answer question", "error", err)
		return false
	}
	return resolved
}

// QuestionCancel cancels the pending question via the client SDK.
func (w *ClientWorkspace) QuestionCancel() bool {
	cancelled, err := w.client.CancelQuestionBatch(context.Background(), w.workspaceID())
	if err != nil {
		slog.Error("Failed to cancel question", "error", err)
		return false
	}
	return cancelled
}

// -- FileTracker --

func (w *ClientWorkspace) FileTrackerRecordRead(ctx context.Context, sessionID, path string) {
	_ = w.client.FileTrackerRecordRead(ctx, w.workspaceID(), sessionID, path)
}

func (w *ClientWorkspace) FileTrackerLastReadTime(ctx context.Context, sessionID, path string) time.Time {
	t, err := w.client.FileTrackerLastReadTime(ctx, w.workspaceID(), sessionID, path)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (w *ClientWorkspace) FileTrackerListReadFiles(ctx context.Context, sessionID string) ([]string, error) {
	ctx, id, done, err := w.sessionReadContext(ctx)
	defer done()
	if err != nil {
		return nil, err
	}
	return w.client.FileTrackerListReadFiles(ctx, id, sessionID)
}

// -- History --

func (w *ClientWorkspace) ListSessionHistory(ctx context.Context, sessionID string) ([]history.File, error) {
	ctx, id, done, err := w.sessionReadContext(ctx)
	defer done()
	if err != nil {
		return nil, err
	}
	files, err := w.client.ListSessionHistoryFiles(ctx, id, sessionID)
	if err != nil {
		return nil, err
	}
	return protoToFiles(files), nil
}

// -- LSP --

func (w *ClientWorkspace) LSPStart(ctx context.Context, path string) {
	_ = w.client.LSPStart(ctx, w.workspaceID(), path)
}

func (w *ClientWorkspace) LSPStopAll(ctx context.Context) {
	_ = w.client.LSPStopAll(ctx, w.workspaceID())
}

func (w *ClientWorkspace) LSPGetStates() map[string]LSPClientInfo {
	states, err := w.client.GetLSPs(context.Background(), w.workspaceID())
	if err != nil {
		return nil
	}
	result := make(map[string]LSPClientInfo, len(states))
	for k, v := range states {
		result[k] = LSPClientInfo{
			Name:            v.Name,
			State:           v.State,
			Error:           v.Error,
			DiagnosticCount: v.DiagnosticCount,
			ConnectedAt:     v.ConnectedAt,
		}
	}
	return result
}

func (w *ClientWorkspace) LSPGetDiagnosticCounts(name string) lsp.DiagnosticCounts {
	diags, err := w.client.GetLSPDiagnostics(context.Background(), w.workspaceID(), name)
	if err != nil {
		return lsp.DiagnosticCounts{}
	}
	var counts lsp.DiagnosticCounts
	for _, fileDiags := range diags {
		for _, d := range fileDiags {
			switch d.Severity {
			case protocol.SeverityError:
				counts.Error++
			case protocol.SeverityWarning:
				counts.Warning++
			case protocol.SeverityInformation:
				counts.Information++
			case protocol.SeverityHint:
				counts.Hint++
			}
		}
	}
	return counts
}

// -- Config (read-only) --

func (w *ClientWorkspace) GlobalSettings(ctx context.Context) (config.SettingsDocument, error) {
	if !w.clientOwned() {
		return w.SettingsMenu(ctx)
	}
	w.authority.mu.Lock()
	defer w.authority.mu.Unlock()
	return w.authority.store.SettingsMenu()
}

func (w *ClientWorkspace) SettingsMenu(ctx context.Context) (config.SettingsDocument, error) {
	doc, err := w.client.SettingsMenu(ctx, w.workspaceID())
	if err != nil || !w.clientOwned() {
		return doc, err
	}
	w.authority.mu.Lock()
	defer w.authority.mu.Unlock()
	local, err := w.authority.store.SettingsMenu()
	if err != nil {
		return config.SettingsDocument{}, err
	}
	err = doc.BindClientSettings(local)
	return doc, err
}

func (w *ClientWorkspace) Config() *config.Config {
	if w.authority != nil {
		return w.authority.configView()
	}
	return w.cached().Config
}

func (w *ClientWorkspace) ProviderLoadIssues() []config.ProviderLoadIssue {
	if w.authority != nil {
		return w.authority.configView().ProviderLoadIssues()
	}
	return slices.Clone(w.cached().ProviderLoadIssues)
}

func (w *ClientWorkspace) ProviderSurfaces() []providerregistry.Surface {
	if w.authority != nil {
		return config.ProviderSurfaces(w.authority.configView())
	}
	retained := w.cached().ProviderSurfaces
	surfaces := make([]providerregistry.Surface, len(retained))
	for i := range retained {
		surfaces[i] = retained[i].Clone()
	}
	return surfaces
}

func (w *ClientWorkspace) Snapshot() proto.Workspace {
	if w.authority != nil {
		w.authority.mu.Lock()
		defer w.authority.mu.Unlock()
	}
	snapshot := w.cached()
	if snapshot.Authority != nil {
		authority := *snapshot.Authority
		authority.Accounts = append([]config.RemoteAccountIdentity(nil), authority.Accounts...)
		authority.ProviderOwners = maps.Clone(authority.ProviderOwners)
		snapshot.Authority = &authority
	}
	snapshot.Config = w.Config().RedactedForTransport()
	snapshot.ProviderSurfaces = w.ProviderSurfaces()
	snapshot.ProviderLoadIssues = w.ProviderLoadIssues()
	snapshot.Env = nil
	snapshot.ForwardedProviders = nil
	snapshot.ForwardedAccounts = nil
	snapshot.Runtime = nil
	snapshot.Creation = nil
	return snapshot
}

func (w *ClientWorkspace) WorkingDir() string {
	return w.cached().Path
}

func (w *ClientWorkspace) Resolver() config.VariableResolver {
	return config.IdentityResolver()
}

// -- Config mutations --

func (w *ClientWorkspace) UpdatePreferredModel(scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel, owner providerregistry.RegistrationOwner) (config.AgentModelState, error) {
	if w.clientOwned() {
		var state config.AgentModelState
		err := w.mutateClientAuthority(context.Background(), func(s *config.ConfigStore) error {
			var err error
			state, err = s.UpdatePreferredModelForOwner(scope, modelType, model, owner)
			return err
		})
		return state, err
	}
	state, err := w.client.UpdatePreferredModel(context.Background(), w.workspaceID(), scope, modelType, model, owner)
	if err == nil {
		w.refreshWorkspace()
	}
	return state, err
}

func (w *ClientWorkspace) SetProviderDisabled(scope config.Scope, owner providerregistry.RegistrationOwner, disabled bool) error {
	if w.clientOwned() {
		return w.mutateClientAuthority(context.Background(), func(s *config.ConfigStore) error { return s.SetProviderDisabled(scope, owner, disabled) })
	}
	err := w.client.SetProviderDisabled(context.Background(), w.workspaceID(), scope, owner, disabled)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) ReloadProviders(ctx context.Context) error {
	if w.clientOwned() {
		return w.mutateClientAuthority(ctx, func(s *config.ConfigStore) error { return s.ReloadFromDisk(ctx) })
	}
	if w.client == nil {
		return nil
	}
	err := w.client.ReloadWorkspaceConfig(ctx, w.workspaceID())
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetCompactMode(scope config.Scope, enabled bool) error {
	if w.clientOwned() {
		return w.mutateClientPresentation(func(store *config.ConfigStore) error { return store.SetCompactMode(scope, enabled) })
	}
	err := w.client.SetCompactMode(context.Background(), w.workspaceID(), scope, enabled)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetProviderAPIKey(scope config.Scope, providerID string, apiKey any) error {
	if w.clientOwned() {
		return w.transactClientCredentials(context.Background(), func(editor CredentialEditor) error { return editor.SetProviderAPIKey(scope, providerID, apiKey) })
	}
	err := w.client.SetProviderAPIKey(context.Background(), w.workspaceID(), scope, providerID, apiKey)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) RemoveProviderCredentials(scope config.Scope, owner providerregistry.RegistrationOwner) error {
	if w.clientOwned() {
		return w.transactClientCredentials(context.Background(), func(editor CredentialEditor) error { return editor.RemoveProviderCredentials(scope, owner) })
	}
	err := w.client.RemoveProviderCredentials(context.Background(), w.workspaceID(), scope, owner)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) SetConfigField(scope config.Scope, key string, value any) error {
	if w.clientOwned() && config.ClientRuntimeSetting(key) {
		if err := config.ValidateClientRuntimeSetting(key, value); err != nil {
			return err
		}
		if config.ClientPresentationSetting(key) {
			return w.mutateClientPresentation(func(store *config.ConfigStore) error { return store.SetConfigField(scope, key, value) })
		}
		return w.mutateClientAuthority(context.Background(), func(store *config.ConfigStore) error { return store.SetConfigField(scope, key, value) })
	}
	err := w.client.SetConfigField(context.Background(), w.workspaceID(), scope, key, value)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) RemoveConfigField(scope config.Scope, key string) error {
	if w.clientOwned() && config.ClientRuntimeSetting(key) {
		if config.ClientPresentationSetting(key) {
			return w.mutateClientPresentation(func(store *config.ConfigStore) error { return store.RemoveConfigField(scope, key) })
		}
		return w.mutateClientAuthority(context.Background(), func(store *config.ConfigStore) error { return store.RemoveConfigField(scope, key) })
	}
	err := w.client.RemoveConfigField(context.Background(), w.workspaceID(), scope, key)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) RefreshOAuthToken(ctx context.Context, scope config.Scope, owner providerregistry.RegistrationOwner) error {
	if w.clientOwned() {
		return w.mutateClientAuthority(ctx, func(store *config.ConfigStore) error {
			for _, binding := range w.authority.accepted.Credentials {
				if binding.Owner != owner || binding.Unavailable {
					continue
				}
				if binding.ClientRelay {
					localRuntime, err := w.authority.runtimeForRefresh(owner)
					if err != nil {
						return err
					}
					switch binding.AuthKind {
					case config.AuthKindOAuthAccount:
						expected, _ := w.authority.accepted.CapturedRelayedOAuthCredential(owner, binding.AccountID, binding.CredentialID)
						if expected == nil {
							var lookupErr error
							expected, lookupErr = store.FindLocalOAuthAccountForRefresh(ctx, localRuntime, owner, binding.AccountID, binding.CredentialID)
							if lookupErr != nil {
								return lookupErr
							}
						}
						if expected == nil {
							return errors.New("accepted client runtime has no matching local OAuth account for this provider")
						}
						_, err = store.RefreshSelectedOAuthAccountForRuntime(ctx, scope, owner, *expected, true, localRuntime)
						return err
					case config.AuthKindOAuthToken:
						_, expectedToken := w.authority.accepted.CapturedRelayedOAuthCredential(owner, "", binding.CredentialID)
						if expectedToken == nil {
							localProvider, ok := localRuntime.Config().Providers.Get(owner.ProviderID)
							if ok && localProvider.OAuthToken != nil && config.OAuthTokenCredentialID(localProvider.OAuthToken) == binding.CredentialID {
								expectedToken = localProvider.OAuthToken
							}
						}
						if expectedToken == nil {
							return errors.New("accepted client runtime has no matching local OAuth token for this provider")
						}
						_, err = store.RefreshProviderOAuthTokenForRuntime(ctx, scope, owner, expectedToken, localRuntime)
						return err
					default:
						return errors.New("accepted client runtime has no OAuth credential for this provider")
					}
				}
				if binding.Account != nil || binding.OAuthToken != nil {
					runtime, err := w.authority.runtimeForRefresh(owner)
					if err != nil {
						return err
					}
					if binding.Account != nil {
						_, err = store.RefreshSelectedOAuthAccountForRuntime(ctx, scope, owner, *binding.Account, true, runtime)
					} else {
						_, err = store.RefreshProviderOAuthTokenForRuntime(ctx, scope, owner, binding.OAuthToken, runtime)
					}
					return err
				}
			}
			return errors.New("accepted client runtime has no OAuth credential for this provider")
		})
	}
	err := w.client.RefreshOAuthToken(ctx, w.workspaceID(), scope, owner)
	if err == nil {
		w.refreshWorkspace()
	}
	return err
}

func (w *ClientWorkspace) CodebaseIndexStatus(ctx context.Context) (proto.CodebaseIndexStatus, error) {
	return w.client.CodebaseIndexStatus(ctx, w.workspaceID())
}

func (w *ClientWorkspace) UpdateCodebaseIndex(ctx context.Context, update proto.CodebaseIndexUpdate) (proto.CodebaseIndexStatus, error) {
	if w.clientOwned() {
		settings := config.ToolCodebaseSearch{Enabled: &update.Enabled, DatabasePath: strings.TrimSpace(update.DatabasePath), StoreDirectory: strings.TrimSpace(update.StoreDirectory), IncludePaths: update.IncludePaths, ExcludePaths: update.ExcludePaths}
		key := config.RemoteCodebaseIndexScope(w.client.AuthenticationJournalIdentity(), w.cached().Path)
		if err := w.mutateClientAuthority(ctx, func(store *config.ConfigStore) error {
			return store.SetConfigFields(config.ScopeGlobal, map[string]any{"remote_codebase_indexes." + key: settings})
		}); err != nil {
			return proto.CodebaseIndexStatus{}, err
		}
	}

	status, err := w.client.UpdateCodebaseIndex(ctx, w.workspaceID(), update)
	if err == nil {
		w.refreshWorkspace()
	}
	return status, err
}

// -- Project lifecycle --

func (w *ClientWorkspace) ProjectNeedsInitialization() (bool, error) {
	return w.client.ProjectNeedsInitialization(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) MarkProjectInitialized() error {
	return w.client.MarkProjectInitialized(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) InitializePrompt() (string, error) {
	return w.client.GetInitializePrompt(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) ListProjects(ctx context.Context) ([]proto.ProjectInfo, error) {
	return w.client.ListProjects(ctx, w.workspaceID())
}

func (w *ClientWorkspace) SelectProject(ctx context.Context, slug string) error {
	return w.client.SelectProject(ctx, w.workspaceID(), slug)
}

func (w *ClientWorkspace) ListSkills(ctx context.Context) ([]skills.CatalogEntry, error) {
	entries, err := w.client.ListSkills(ctx, w.workspaceID())
	if err != nil {
		return nil, err
	}
	result := make([]skills.CatalogEntry, len(entries))
	for i, entry := range entries {
		result[i] = skills.CatalogEntry{
			ID:            entry.ID,
			Name:          entry.Name,
			Description:   entry.Description,
			Label:         entry.Label,
			Source:        skills.SourceType(entry.Source),
			UserInvocable: entry.UserInvocable,
		}
	}
	return result, nil
}

func (w *ClientWorkspace) ReadSkill(ctx context.Context, skillID string) ([]byte, skills.SkillReadResult, error) {
	resp, err := w.client.ReadSkill(ctx, w.workspaceID(), skillID)
	if err != nil {
		return nil, skills.SkillReadResult{}, err
	}
	return resp.Content, skills.SkillReadResult{
		Name:        resp.Result.Name,
		Description: resp.Result.Description,
		Source:      skills.SourceType(resp.Result.Source),
		Builtin:     resp.Result.Builtin,
	}, nil
}

// -- MCP operations --

func (w *ClientWorkspace) MCPGetStates() map[string]mcp.ClientInfo {
	states, err := w.client.MCPGetStates(context.Background(), w.workspaceID())
	if err != nil {
		return nil
	}
	result := make(map[string]mcp.ClientInfo, len(states))
	for k, v := range states {
		result[k] = mcp.ClientInfo{
			Name:  v.Name,
			State: mcp.State(v.State),
			Error: v.Error,
			Counts: mcp.Counts{
				Tools:     v.ToolCount,
				Prompts:   v.PromptCount,
				Resources: v.ResourceCount,
			},
			ConnectedAt: v.ConnectedAt,
		}
	}
	return result
}

func (w *ClientWorkspace) MCPRefreshPrompts(ctx context.Context, name string) {
	_ = w.client.MCPRefreshPrompts(ctx, w.workspaceID(), name)
}

func (w *ClientWorkspace) MCPRefreshResources(ctx context.Context, name string) {
	_ = w.client.MCPRefreshResources(ctx, w.workspaceID(), name)
}

func (w *ClientWorkspace) RefreshMCPTools(ctx context.Context, name string) {
	_ = w.client.RefreshMCPTools(ctx, w.workspaceID(), name)
}

func (w *ClientWorkspace) ReadMCPResource(ctx context.Context, name, uri string) ([]MCPResourceContents, error) {
	contents, err := w.client.ReadMCPResource(ctx, w.workspaceID(), name, uri)
	if err != nil {
		return nil, err
	}
	result := make([]MCPResourceContents, len(contents))
	for i, c := range contents {
		result[i] = MCPResourceContents{
			SourcePaths: c.SourcePaths,
			URI:         c.URI,
			MIMEType:    c.MIMEType,
			Text:        c.Text,
			Blob:        c.Blob,
		}
	}
	return result, nil
}

func (w *ClientWorkspace) ListMCPPrompts(ctx context.Context) ([]commands.MCPPrompt, error) {
	prompts, err := w.client.ListMCPPrompts(ctx, w.workspaceID())
	if err != nil {
		return nil, err
	}
	result := make([]commands.MCPPrompt, len(prompts))
	for i, prompt := range prompts {
		arguments := make([]commands.Argument, len(prompt.Arguments))
		for j, argument := range prompt.Arguments {
			arguments[j] = commands.Argument{
				ID:          argument.ID,
				Title:       argument.Title,
				Description: argument.Description,
				Required:    argument.Required,
			}
		}
		result[i] = commands.MCPPrompt{
			ID:          prompt.ID,
			Title:       prompt.Title,
			Description: prompt.Description,
			PromptID:    prompt.PromptID,
			ClientID:    prompt.ClientID,
			Arguments:   arguments,
		}
	}
	return result, nil
}

func (w *ClientWorkspace) GetMCPPrompt(clientID, promptID string, args map[string]string) (string, error) {
	return w.client.GetMCPPrompt(context.Background(), w.workspaceID(), clientID, promptID, args)
}

func (w *ClientWorkspace) EnableDockerMCP(ctx context.Context) error {
	return w.client.EnableDockerMCP(ctx, w.workspaceID())
}

func (w *ClientWorkspace) DisableDockerMCP() error {
	return w.client.DisableDockerMCP(context.Background(), w.workspaceID())
}

func (w *ClientWorkspace) MCPAuthenticate(ctx context.Context, name string) error {
	// The server suppresses its own browser open for this flow; the client
	// polls the auth URL and opens it locally so the user authorizes on
	// their own machine. The OAuth callback listener runs on the server
	// (localhost ports shared when server and client are co-located).
	authErr := make(chan error, 1)
	go func() {
		authErr <- w.client.MCPAuthenticate(ctx, w.workspaceID(), name)
	}()

	// Poll for the authorization URL so we can open it in the local
	// browser as soon as the flow generates one.
	var opened bool
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-authErr:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if opened {
				continue
			}
			if u := w.MCPAuthURL(name); u != "" {
				if err := browser.OpenURL(u); err != nil {
					slog.Warn("Failed to open MCP OAuth URL in browser", "error", err)
				}
				opened = true
			}
		}
	}
}

func (w *ClientWorkspace) MCPPendingAuth() []mcp.PendingAuthServer {
	pending, err := w.client.MCPPendingAuth(context.Background(), w.workspaceID())
	if err != nil {
		slog.Warn("Failed to fetch MCP pending auth", "error", err)
		return nil
	}
	result := make([]mcp.PendingAuthServer, len(pending))
	for i, p := range pending {
		result[i] = mcp.PendingAuthServer{Name: p.Name, URL: p.URL}
	}
	return result
}

func (w *ClientWorkspace) MCPAuthURL(name string) string {
	// The server's in-progress authorization URL is exposed through the
	// pending-auth list while the flow runs; a server in StateNeedsAuth
	// paired with an active flow reports its URL here. Poll the server
	// for the in-flight URL.
	u, err := w.client.MCPAuthURL(context.Background(), w.workspaceID(), name)
	if err != nil {
		return ""
	}
	return u
}

// -- Lifecycle --

func (w *ClientWorkspace) Subscribe(program *tuiloop.Program) {
	defer log.RecoverPanic("ClientWorkspace.Subscribe", func() {
		slog.Info("TUI subscription panic: attempting graceful shutdown")
		program.Quit()
	})

	w.SubscribeEvents(program.Send)
}

func (w *ClientWorkspace) SubscribeEvents(send func(tuiloop.Msg)) {
	w.runSubscription(send)
}

func (w *ClientWorkspace) SubscribeProtocolEvents(send func(any), connection func(ConnectionEvent)) {
	w.runProtocolSubscription(func(event tuiloop.Msg) {
		if state, ok := event.(ConnectionEvent); ok && connection != nil {
			connection(state)
		}
	}, send)
}

// maxRecoveryEscalate is the number of consecutive failed workspace
// recovery attempts after which the loop tells the UI the connection
// looks unrecoverable. It keeps retrying regardless: a hard stop would
// strand a user whose server comes back a minute later, and Shutdown can
// always cancel it.
const maxRecoveryEscalate = 20

// recoveryCreateTimeout bounds a single re-registration attempt. It is
// generous because workspace startup is slow (config, database, LSP, MCP);
// it exists only so an unresponsive server cannot pin the subscription
// goroutine indefinitely, and the loop simply retries when it trips.
// A var, not a const, so tests can shrink it.
var recoveryCreateTimeout = 30 * time.Second

// runSubscription subscribes to the workspace channel and forwards
// translated events to send, reconnecting with capped exponential
// backoff whenever the channel drops. It returns only when the
// subscription context is cancelled (via Shutdown). Split out from
// Subscribe so it can be tested without a real *tea.Program.
//
// Two failures need more than a retry. A 404 means the server no longer
// knows this workspace, so resubscribing with the same ID can never
// succeed and the loop re-registers instead. And any channel that closes
// loses whatever was published while the client was away, so every
// re-established channel — even one that reconnects on the first try —
// re-asserts the client's session and asks the UI to resync.
func (w *ClientWorkspace) runSubscription(send func(tuiloop.Msg)) {
	w.runProtocolSubscription(send, nil)
}

func (w *ClientWorkspace) runProtocolSubscription(send func(tuiloop.Msg), protocolEvents func(any)) {
	w.subStarted.Store(true)
	defer close(w.subDone)
	if w.client != nil {
		unsubPresence := w.client.OnWorkspacePresence(func(wsID string, count int) {
			if wsID != w.workspaceID() || count < 0 {
				return
			}
			w.connectedClients.Store(int32(count))
			if send != nil {
				send(PresenceEvent{Source: w, WorkspaceID: wsID, ConnectedClients: count})
			}
		})
		defer unsubPresence()
	}

	backoff := channelReconnectInitialBackoff
	degraded := false
	recoveryFailures := 0
	recreatedFrom := ""
	recoverLostWorkspace := func() bool {
		previous := w.workspaceID()
		if w.recoverWorkspace() != nil {
			return false
		}
		if previous != w.workspaceID() && recreatedFrom == "" {
			recreatedFrom = previous
		}
		return true
	}
	markDegraded := func(err error, stuck bool) {
		if degraded && !stuck {
			return
		}
		degraded = true
		send(ConnectionEvent{Source: w, WorkspaceID: w.workspaceID(), State: ConnectionDegraded, Err: err, Stuck: stuck})
	}

	for {
		if w.subCtx.Err() != nil {
			return
		}

		attemptCtx, cancelAttempt := context.WithCancel(w.subCtx)
		evc, err := w.subscribeAcceptedEvents(attemptCtx)
		if err == nil && w.client != nil {
			wsID := w.workspaceID()
			if live, ok := w.client.WorkspaceConnectedClients(wsID); ok && live > 0 {
				prev := w.connectedClients.Swap(int32(live))
				if int32(live) != prev && send != nil {
					send(PresenceEvent{Source: w, WorkspaceID: wsID, ConnectedClients: live})
				}
			}
		}
		if err == nil && degraded {
			err = w.afterReconnect(send, recreatedFrom)
		}
		if err != nil {
			cancelAttempt()
			if w.subCtx.Err() != nil {
				return
			}
			markDegraded(err, false)
			if !errors.Is(err, client.ErrNotFound) {
				slog.Error("Failed to restore workspace events; retrying",
					"error", err, "retry_in", backoff)
			} else if recoverLostWorkspace() {
				// Re-registered: resubscribe immediately under the fresh
				// workspace ID.
				backoff = channelReconnectInitialBackoff
				continue
			} else if w.subCtx.Err() == nil {
				recoveryFailures++
				if recoveryFailures == maxRecoveryEscalate {
					markDegraded(ErrWorkspaceGone, true)
				}
			}
			if !w.sleepOrDone(backoff) {
				return
			}
			backoff = min(backoff*2, channelReconnectMaxBackoff)
			continue
		}

		if degraded {
			degraded = false
			recoveryFailures = 0
			recreatedFrom = ""
		}
		backoff = channelReconnectInitialBackoff
		w.consumeProtocolEvents(evc, send, protocolEvents)
		cancelAttempt()

		// The workspace channel closed: the server restarted, the connection
		// was interrupted, or the workspace briefly went away. Reconnect
		// after a short delay instead of leaving the TUI permanently
		// orphaned, which is what surfaced as a stuck "coder agent is
		// offline".
		if w.subCtx.Err() != nil {
			return
		}
		markDegraded(ErrChannelClosed, false)
		slog.Warn("Workspace channel closed; reconnecting", "retry_in", backoff)
		if !w.sleepOrDone(backoff) {
			return
		}
		backoff = min(backoff*2, channelReconnectMaxBackoff)
	}
}

// recoverWorkspace re-registers the workspace after the server reported it
// gone: it re-creates it from the cached snapshot (the server's own view of
// path, data dir, flags and env), adopts the new ID, and re-initializes the
// coder agent when the config is ready, mirroring the startup handshake. The
// server's path dedupe means this either rejoins a live sibling workspace or
// mints a fresh one. It must only be called from the subscription goroutine,
// the only writer of the cached ID.
//
// The create deliberately runs detached from the subscription context: the
// server does not abandon a create when the requesting connection goes away,
// so cancelling would hide the outcome while the workspace got registered
// anyway. Riding it out means the ID is known by the time Shutdown looks,
// and retirement covers a lost response regardless. Its own timeout keeps a
// wedged server from pinning the subscription goroutine forever; the client
// SDK sets no request timeout of its own.
func (w *ClientWorkspace) recoverWorkspace() error {
	ctx, cancel := context.WithTimeout(
		context.WithoutCancel(w.subCtx), recoveryCreateTimeout,
	)
	defer cancel()
	oldID := w.workspaceID()
	var created *proto.Workspace
	var err error
	if w.clientOwned() {
		created, err = w.recreateClientWorkspace(ctx)
	} else {
		created, err = w.client.CreateWorkspace(ctx, w.recreateArgs())
		if err == nil {
			w.installRecoveredWorkspace(*created)
		}
	}
	if err != nil {
		slog.Error("Failed to re-register workspace; retrying", "error", err)
		return err
	}
	slog.Info("Re-registered workspace after server-side loss",
		"old_id", oldID, "new_id", created.ID)

	if created.Config != nil && created.Config.IsConfigured() {
		if err := w.InitCoderAgent(w.subCtx); err != nil {
			// Matches the startup handshake: agent init failure is
			// logged, not fatal, since the user can still pick a model.
			slog.Error("Failed to initialize coder agent after workspace recovery", "error", err)
		}
	}
	return nil
}

func (w *ClientWorkspace) installRecoveredWorkspace(created proto.Workspace) {
	if created.Config != nil {
		created.Config.SetupAgents()
	}
	sequence := w.refreshSequence.Add(1)
	w.mu.Lock()
	w.appliedRefresh = sequence
	w.ws = created
	if w.endpoint.WorkspaceID != "" {
		w.endpoint.WorkspaceID = created.ID
	}
	if created.ConnectedClients > 0 {
		w.connectedClients.Store(int32(created.ConnectedClients))
	}
	w.mu.Unlock()
}

// recreateArgs derives the CreateWorkspace request used for recovery from
// the cached snapshot. The ID is dropped so the server can dedupe by
// path or mint a fresh workspace, and Version carries this client's
// version, matching the startup handshake.
func (w *ClientWorkspace) recreateArgs() proto.Workspace {
	ws := w.cached()
	dataDir := ws.DataDir
	if ws.Authority != nil && ws.Authority.Principal != "" {
		dataDir = ws.RequestedDataDir
	}
	return proto.Workspace{
		Path:          ws.Path,
		DataDir:       dataDir,
		Debug:         ws.Debug,
		YOLO:          ws.YOLO,
		Channels:      ws.Channels,
		Env:           ws.Env,
		Version:       version.Version,
		AuthorityMode: ws.AuthorityMode,
	}
}

// afterReconnect runs once a degraded subscription is re-established. It
// re-asserts the client's current-session selection, since the server's
// presence entry (or the whole workspace) may have been re-created while we
// were away, and tells the UI to resync state published while detached. The
// Channel handler attaches the client before completing its upgrade, so the presence
// call cannot be rejected as not-attached here.
func (w *ClientWorkspace) afterReconnect(send func(tuiloop.Msg), recreatedFrom ...string) error {
	ctx, cancel := context.WithTimeout(w.subCtx, recoveryCreateTimeout)
	defer cancel()
	if a := w.authority; a != nil {
		a.mu.Lock()
		remote, err := w.client.PeerWorkspaceAuthority(ctx, w.workspaceID(), a.principal)
		if err == nil && !matchesAuthority(remote, a.principal, a.accepted) {
			err = errors.New("peer channel reconnected with a different client runtime authority")
		}
		if err == nil {
			w.mu.Lock()
			copy := *remote
			w.ws.Authority = &copy
			w.appliedRefresh = w.refreshSequence.Add(1)
			w.mu.Unlock()
		}
		a.mu.Unlock()
		if err != nil {
			return err
		}
	} else if err := w.refreshWorkspaceContext(ctx); err != nil {
		return err
	}
	id := w.workspaceID()
	previousID := ""
	if len(recreatedFrom) == 1 {
		previousID = recreatedFrom[0]
	}
	if selection, ok := w.client.CurrentSessionSelection(id, previousID); ok {
		if err := w.client.SendCurrentSessionSelection(w.subCtx, id, selection); err != nil {
			slog.Warn("Failed to re-assert current session after reconnect", "error", err)
		}
	}
	event := ConnectionEvent{Source: w, State: ConnectionRecovered, WorkspaceID: w.workspaceID()}
	if len(recreatedFrom) == 1 && recreatedFrom[0] != "" && recreatedFrom[0] != event.WorkspaceID {
		event.Recreated, event.PreviousWorkspaceID = true, recreatedFrom[0]
	}
	send(event)
	return nil
}

// sleepOrDone waits for d or until the subscription context is
// cancelled. It reports false when the context was cancelled, signalling
// the caller to stop reconnecting.
func (w *ClientWorkspace) sleepOrDone(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-w.subCtx.Done():
		return false
	}
}

// consumeEvents drives the workspace event loop. It is split out from
// Subscribe so tests can drive it without a real *tea.Program.
// ConfigChanged events trigger a workspace refresh; all other events
// are translated into domain types and forwarded to send.
func (w *ClientWorkspace) consumeEvents(evc <-chan any, send func(tuiloop.Msg)) {
	w.consumeProtocolEvents(evc, send, nil)
}

func (w *ClientWorkspace) consumeProtocolEvents(evc <-chan any, send func(tuiloop.Msg), protocolEvents func(any)) {
	for ev := range evc {
		if w.HandleClientRefreshEvent(w.subCtx, ev) {
			continue
		}
		// Forward events to herdr if running inside a herdr pane.
		if hev := herdr.Translate(ev); hev != nil {
			w.herdrClient.HandleEvent(hev)
		}

		if _, ok := ev.(pubsub.Event[proto.ConfigChanged]); ok {
			if !w.clientOwned() {
				w.refreshWorkspace()
			}
			if protocolEvents != nil {
				protocolEvents(ev)
			}
			continue
		}
		switch ev.(type) {
		case proto.PeerProviderAuthentication, proto.PeerModelSelectionChanged, proto.PeerRuntimePatchApplied:
			continue
		}
		translated := w.translateEvent(ev)
		if translated != nil && protocolEvents != nil {
			protocolEvents(ev)
		}
		if translated != nil && send != nil {
			send(translated)
		}
	}
}

// shutdownDrainTimeout bounds how long Shutdown waits for the subscription
// loop to stop. Exceeding it is not a correctness problem — retiring the
// client releases whatever a late recovery registers — it only makes the
// goodbye less tidy.
const shutdownDrainTimeout = 5 * time.Second

func (w *ClientWorkspace) Shutdown() {
	// Stop the reconnect/recovery loop first, then wait for it: cancelling
	// alone does not unwind a workspace recovery that is already in
	// flight, and we want to release the workspace that recovery ended up
	// with rather than one it is about to replace.
	if w.subCancel != nil {
		w.subCancel()
	}
	if a := w.authority; a != nil {
		a.mu.Lock()
		authentication := a.providerAuth
		a.mu.Unlock()
		if authentication != nil {
			authentication.Close()
		}
	}
	w.awaitSubscription()
	w.herdrClient.Close()

	// Retiring the client releases every claim it holds, on every workspace,
	// and blocks any further create from this client ID. That is what makes
	// teardown exact even when a recovery create's response was lost: the
	// create either landed before this call, and its claim is released here,
	// or it arrives afterwards and registers nothing.
	err := w.client.RetireClient(context.Background())
	if err == nil {
		return
	}
	if !errors.Is(err, client.ErrUnsupported) {
		slog.Warn("Failed to retire client on the server", "error", err)
		return
	}
	// The server predates client retirement, so fall back to releasing
	// the workspace we know about. Nothing better is possible against an
	// older server.
	_ = w.client.DeleteWorkspace(context.Background(), w.workspaceID())
}

// awaitSubscription waits for the subscription loop to return. It returns
// immediately when the loop never started, which is the case for
// workspaces shut down before Subscribe runs.
func (w *ClientWorkspace) awaitSubscription() {
	if !w.subStarted.Load() || w.subDone == nil {
		return
	}
	t := time.NewTimer(shutdownDrainTimeout)
	defer t.Stop()
	select {
	case <-w.subDone:
	case <-t.C:
		slog.Warn("Timed out waiting for the workspace subscription to stop")
	}
}

// translateEvent converts proto-typed channel events into the domain types
// that the TUI's Update() method expects. Skills events also update the
// process-local skills.Manager so callers reading
// skills.GetLatestStates see fresh data.
func (w *ClientWorkspace) translateEvent(ev any) tuiloop.Msg {
	switch e := ev.(type) {
	case pubsub.Event[proto.LSPEvent]:
		return pubsub.Event[LSPEvent]{
			Type: e.Type,
			Payload: LSPEvent{
				Type:            LSPEventType(e.Payload.Type),
				Name:            e.Payload.Name,
				State:           e.Payload.State,
				Error:           e.Payload.Error,
				DiagnosticCount: e.Payload.DiagnosticCount,
			},
		}
	case pubsub.Event[proto.MCPEvent]:
		return pubsub.Event[mcp.Event]{
			Type: e.Type,
			Payload: mcp.Event{
				Type:  protoToMCPEventType(e.Payload.Type),
				Name:  e.Payload.Name,
				State: mcp.State(e.Payload.State),
				Error: e.Payload.Error,
				Counts: mcp.Counts{
					Tools:     e.Payload.ToolCount,
					Prompts:   e.Payload.PromptCount,
					Resources: e.Payload.ResourceCount,
				},
			},
		}
	case pubsub.Event[proto.PermissionRequest]:
		return pubsub.Event[permission.PermissionRequest]{
			Type: e.Type,
			Payload: permission.PermissionRequest{
				ID:          e.Payload.ID,
				SessionID:   e.Payload.SessionID,
				ToolCallID:  e.Payload.ToolCallID,
				ToolName:    e.Payload.ToolName,
				Description: e.Payload.Description,
				Action:      e.Payload.Action,
				Path:        e.Payload.Path,
				Params:      e.Payload.Params,
			},
		}
	case pubsub.Event[proto.PermissionNotification]:
		return pubsub.Event[permission.PermissionNotification]{
			Type: e.Type,
			Payload: permission.PermissionNotification{
				ToolCallID: e.Payload.ToolCallID,
				Granted:    e.Payload.Granted,
				Denied:     e.Payload.Denied,
			},
		}
	case pubsub.Event[proto.QuestionRequest]:
		return pubsub.Event[question.Request]{
			Type: e.Type,
			Payload: question.Request{
				ID:                 e.Payload.ID,
				SessionID:          e.Payload.SessionID,
				ToolCallID:         e.Payload.ToolCallID,
				Questions:          protoQuestionsToDomain(e.Payload.Questions),
				ConfirmTitle:       e.Payload.ConfirmTitle,
				ConfirmDescription: e.Payload.ConfirmDescription,
			},
		}
	case pubsub.Event[proto.QuestionNotification]:
		return pubsub.Event[question.Notification]{
			Type: e.Type,
			Payload: question.Notification{
				BatchID: e.Payload.BatchID,
			},
		}
	case pubsub.Event[proto.Message]:
		return pubsub.Event[message.Message]{
			Type:    e.Type,
			Payload: protoToMessage(e.Payload),
		}
	case pubsub.Event[proto.Session]:
		return pubsub.Event[session.Session]{
			Type:    e.Type,
			Payload: protoToSession(e.Payload),
		}
	case pubsub.Event[proto.File]:
		return pubsub.Event[history.File]{
			Type:    e.Type,
			Payload: protoToFile(e.Payload),
		}
	case pubsub.Event[proto.AgentEvent]:
		n := notify.Notification{
			SessionID:    e.Payload.SessionID,
			SessionTitle: e.Payload.SessionTitle,
			RunID:        e.Payload.RunID,
			Type:         notify.Type(e.Payload.Type),
			ProviderID:   e.Payload.ProviderID,
		}
		if e.Payload.Owner != nil {
			n.Owner = *e.Payload.Owner
		}
		if n.Type == notify.TypeQueuePaused || n.Type == notify.TypeContextBlocked || n.Type == notify.TypeContextReady {
			n.Message = e.Payload.Progress
		} else if e.Payload.Error != nil {
			n.Message = e.Payload.Error.Error()
		}
		return pubsub.Event[notify.Notification]{
			Type:    e.Type,
			Payload: n,
		}
	case pubsub.Event[proto.TaskNotification]:
		return pubsub.Event[managedtask.Notification](e)
	case pubsub.Event[proto.RunComplete]:
		// Translate the wire-level proto.RunComplete back into the
		// agent's domain notify.RunComplete. Without this case the
		// default branch below warns on every run completion in the
		// server-mode TUI, even though the TUI itself doesn't act
		// on RunComplete — converting silently keeps the workspace
		// event bridge symmetric with the server-side wrapEvent.
		return pubsub.Event[notify.RunComplete]{
			Type: e.Type,
			Payload: notify.RunComplete{
				SessionID: e.Payload.SessionID,
				RunID:     e.Payload.RunID,
				MessageID: e.Payload.MessageID,
				Text:      e.Payload.Text,
				Error:     e.Payload.Error,
				Cancelled: e.Payload.Cancelled,
			},
		}
	case pubsub.Event[proto.SkillsEvent]:
		states := protoToSkillStates(e.Payload.States)
		if w.skills != nil {
			w.skills.SetLatestStates(states)
		}
		return pubsub.Event[skills.Event]{
			Type:    e.Type,
			Payload: skills.Event{States: states},
		}
	case proto.PeerProviderAuthentication, proto.PeerModelSelectionChanged, proto.PeerRuntimePatchApplied:
		return nil
	default:
		slog.Warn("Unknown event type in translateEvent", "type", fmt.Sprintf("%T", ev))
		return nil
	}
}

func protoToMCPEventType(t proto.MCPEventType) mcp.EventType {
	switch t {
	case proto.MCPEventStateChanged:
		return mcp.EventStateChanged
	case proto.MCPEventToolsListChanged:
		return mcp.EventToolsListChanged
	case proto.MCPEventPromptsListChanged:
		return mcp.EventPromptsListChanged
	case proto.MCPEventResourcesListChanged:
		return mcp.EventResourcesListChanged
	default:
		return mcp.EventStateChanged
	}
}

// protoToSession converts a wire-level proto.Session into the domain
// session.Session. Fields that exist only on the wire (computed-on-read
// signals like IsBusy, and any future presence counters) are
// intentionally dropped here: session.Session models persisted state,
// not transient runtime signals. UI features that need those signals
// should either extend session.Session or read them from the proto
// payload directly before this conversion runs.
func protoToSession(s proto.Session) session.Session {
	return session.Session{
		ID:                  s.ID,
		ParentSessionID:     s.ParentSessionID,
		ForkedFromSessionID: s.ForkedFromSessionID,
		Archived:            s.Archived,
		Title:               s.Title,
		SummaryMessageID:    s.SummaryMessageID,
		MessageCount:        s.MessageCount,
		PromptTokens:        s.PromptTokens,
		CompletionTokens:    s.CompletionTokens,
		EstimatedUsage:      s.EstimatedUsage,
		UnseenLocalTokens:   s.UnseenLocalTokens,
		Cost:                s.Cost,
		Todos:               protoToTodos(s.Todos),
		Mode:                session.Mode(s.Mode),
		Plan:                s.Plan,
		Goal: session.Goal{
			Objective:  s.Goal.Objective,
			Status:     session.GoalStatus(s.Goal.Status),
			Generation: s.Goal.Generation,
			Error:      s.Goal.Error,
			UpdatedAt:  s.Goal.UpdatedAt,
		},
		AnalysisEffort: s.AnalysisEffort,
		Model:          s.Model,
		Models:         s.Models,
		ModelRevision:  s.ModelRevision,
		Instructions:   s.Instructions,
		Provider:       s.Provider,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      s.UpdatedAt,
	}
}

func protoToTodos(todos []proto.Todo) []session.Todo {
	if len(todos) == 0 {
		return nil
	}
	out := make([]session.Todo, len(todos))
	for i, t := range todos {
		out[i] = session.Todo{
			Content:    t.Content,
			Status:     session.TodoStatus(t.Status),
			ActiveForm: t.ActiveForm,
		}
	}
	return out
}

func protoToFile(f proto.File) history.File {
	return history.File{
		ID:        f.ID,
		SessionID: f.SessionID,
		Path:      f.Path,
		Content:   f.Content,
		Exists:    f.Exists,
		Version:   f.Version,
		CreatedAt: f.CreatedAt,
		UpdatedAt: f.UpdatedAt,
	}
}

func protoToMessage(m proto.Message) message.Message {
	msg := message.Message{
		ID:               m.ID,
		SessionID:        m.SessionID,
		SubmissionID:     m.SubmissionID,
		RunID:            m.RunID,
		ItemID:           m.ItemID,
		Role:             message.MessageRole(m.Role),
		Model:            m.Model,
		Provider:         m.Provider,
		CreatedAt:        m.CreatedAt,
		UpdatedAt:        m.UpdatedAt,
		IsSummaryMessage: m.IsSummaryMessage,
	}

	for _, p := range m.Parts {
		switch v := p.(type) {
		case proto.TextContent:
			msg.Parts = append(msg.Parts, message.TextContent{
				Context:          v.Context,
				Text:             v.Text,
				TextElements:     v.TextElements,
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case proto.SkillContent:
			msg.Parts = append(msg.Parts, message.SkillContent{Name: v.Name, Path: v.Path, Content: v.Content})
		case proto.ReasoningContent:
			msg.Parts = append(msg.Parts, message.ReasoningContent{
				Thinking:         v.Thinking,
				ProviderMetadata: v.ProviderMetadata.Clone(),
				StartedAt:        v.StartedAt,
				FinishedAt:       v.FinishedAt,
			})
		case proto.ToolCall:
			msg.Parts = append(msg.Parts, message.ToolCall{
				ID:               v.ID,
				Name:             v.Name,
				Input:            v.Input,
				ProviderExecuted: v.ProviderExecuted,
				Finished:         v.Finished,
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case proto.ToolResult:
			msg.Parts = append(msg.Parts, message.ToolResult{
				ToolCallID:       v.ToolCallID,
				Name:             v.Name,
				Content:          v.Content,
				Data:             v.Data,
				MIMEType:         v.MIMEType,
				Metadata:         v.Metadata,
				IsError:          v.IsError,
				ProviderExecuted: v.ProviderExecuted,
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case proto.Finish:
			msg.Parts = append(msg.Parts, message.Finish{
				Reason:  message.FinishReason(v.Reason),
				Time:    v.Time,
				Message: v.Message,
				Details: v.Details,
			})
		case proto.ImageURLContent:
			msg.Parts = append(msg.Parts, message.ImageURLContent{URL: v.URL, Detail: v.Detail})
		case proto.BinaryContent:
			msg.Parts = append(msg.Parts, message.BinaryContent{Path: v.Path, SourcePaths: v.SourcePaths, MIMEType: v.MIMEType, Data: v.Data})
		case proto.ShellCommand:
			msg.Parts = append(msg.Parts, message.ShellCommand{
				Command:  v.Command,
				Output:   v.Output,
				ExitCode: v.ExitCode,
			})
		case proto.ProviderMetadataContent:
			msg.Parts = append(msg.Parts, message.ProviderMetadataContent{
				ProviderMetadata: v.ProviderMetadata.Clone(),
			})
		case proto.RetryingContent:
			msg.Parts = append(msg.Parts, message.RetryingContent{})
		}
	}

	return msg
}

func protoToMessages(msgs []proto.Message) []message.Message {
	out := make([]message.Message, len(msgs))
	for i, m := range msgs {
		out[i] = protoToMessage(m)
	}
	return out
}

func protoToFiles(files []proto.File) []history.File {
	out := make([]history.File, len(files))
	for i, f := range files {
		out[i] = protoToFile(f)
	}
	return out
}

func sessionToProto(s session.Session) proto.Session {
	return proto.Session{
		ID:                  s.ID,
		ParentSessionID:     s.ParentSessionID,
		ForkedFromSessionID: s.ForkedFromSessionID,
		Archived:            s.Archived,
		Title:               s.Title,
		SummaryMessageID:    s.SummaryMessageID,
		MessageCount:        s.MessageCount,
		PromptTokens:        s.PromptTokens,
		CompletionTokens:    s.CompletionTokens,
		EstimatedUsage:      s.EstimatedUsage,
		UnseenLocalTokens:   s.UnseenLocalTokens,
		Cost:                s.Cost,
		Todos:               todosToProto(s.Todos),
		Mode:                string(s.Mode),
		Plan:                s.Plan,
		Goal: proto.Goal{
			Objective:  s.Goal.Objective,
			Status:     string(s.Goal.Status),
			Generation: s.Goal.Generation,
			Error:      s.Goal.Error,
			UpdatedAt:  s.Goal.UpdatedAt,
		},
		AnalysisEffort: s.AnalysisEffort,
		Model:          s.Model,
		Models:         s.Models,
		ModelRevision:  s.ModelRevision,
		Instructions:   s.Instructions,
		Provider:       s.Provider,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      s.UpdatedAt,
	}
}

// protoToSkillStates reconstructs internal skill state slices from
// their wire representation. Non-empty Error strings are turned into
// synthetic error values; the TUI never type-asserts on Err.
func protoToSkillStates(in []proto.SkillState) []*skills.SkillState {
	if len(in) == 0 {
		return nil
	}
	out := make([]*skills.SkillState, len(in))
	for i, s := range in {
		state := &skills.SkillState{
			Name:  s.Name,
			Path:  s.Path,
			State: skills.DiscoveryState(s.State),
		}
		if s.Error != "" {
			state.Err = errors.New(s.Error)
		}
		out[i] = state
	}
	return out
}

func todosToProto(todos []session.Todo) []proto.Todo {
	if len(todos) == 0 {
		return nil
	}
	out := make([]proto.Todo, len(todos))
	for i, t := range todos {
		out[i] = proto.Todo{
			Content:    t.Content,
			Status:     string(t.Status),
			ActiveForm: t.ActiveForm,
		}
	}
	return out
}

func protoQuestionsToDomain(qs []proto.QuestionItem) []question.Question {
	if len(qs) == 0 {
		return nil
	}
	out := make([]question.Question, len(qs))
	for i, q := range qs {
		choices := make([]question.Choice, len(q.Choices))
		for j, c := range q.Choices {
			choices[j] = question.Choice{
				ID:          c.ID,
				Label:       c.Label,
				Description: c.Description,
			}
		}
		out[i] = question.Question{
			ID:          q.ID,
			Type:        question.Type(q.Type),
			Label:       q.Label,
			Text:        q.Question,
			Description: q.Description,
			Choices:     choices,
		}
	}
	return out
}
