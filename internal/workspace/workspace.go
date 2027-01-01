// Package workspace defines the Workspace interface used by all
// frontends (TUI, CLI) to interact with a running workspace. Two
// implementations exist: one wrapping a local app.App instance and one
// wrapping the HTTP client SDK.
package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/agent"
	mcptools "github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/example-git/crux/internal/commands"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/history"
	"github.com/example-git/crux/internal/lsp"
	"github.com/example-git/crux/internal/message"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
	"github.com/example-git/crux/internal/pathtranslate"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providerauth"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/question"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/skills"
	managedtask "github.com/example-git/crux/internal/task"
)

// Reasons the coder agent may be unavailable, returned by
// Workspace.AgentReadyErr so callers can tell a genuinely
// uninitialized agent apart from a lost server connection.
var (
	// ErrAgentNotInitialized means the workspace exists but its coder
	// agent has not been configured/initialized (e.g. no model set).
	ErrAgentNotInitialized = errors.New("coder agent is not initialized")
	// ErrServerUnreachable means the client could not reach the server
	// to determine the agent's status (server down, or the workspace was
	// torn down out from under the client).
	ErrServerUnreachable = errors.New("lost connection to the crux server")
	// ErrWorkspaceGone means the server is reachable but no longer knows
	// this client's workspace: it was torn down, or the server was
	// replaced underneath the client. The subscription loop re-registers
	// the workspace in the background when it sees this.
	ErrWorkspaceGone = errors.New("the server reset this workspace; reconnecting")
	// ErrChannelClosed means an established workspace channel ended.
	// Reconnecting usually succeeds immediately, but events published in
	// the meantime are lost for good, so the client treats it as a
	// degraded link that requires a resync.
	ErrChannelClosed = errors.New("the workspace channel closed; reconnecting")
)

// ConnectionState describes the health of the client-server link as
// reported by the [ClientWorkspace] subscription loop.
type ConnectionState int

const (
	// ConnectionDegraded means the workspace channel is down (or the workspace
	// was lost server-side) and the client is retrying or re-registering
	// in the background.
	ConnectionDegraded ConnectionState = iota
	// ConnectionRecovered means the workspace channel was re-established,
	// possibly against a re-created workspace.
	ConnectionRecovered
)

// ConnectionEvent is delivered to the TUI as a tea.Msg on degraded and
// recovered transitions of the client-server link. Local (in-process)
// workspaces never emit it.
type ConnectionEvent struct {
	// Source identifies the local Workspace object that emitted this event.
	// It is never sent over the wire.
	Source Workspace `json:"-"`
	// Recreated identifies a newly acknowledged workspace ID after loss. It
	// does not claim that any session/history query has completed.
	Recreated           bool
	PreviousWorkspaceID string
	WorkspaceID         string

	State ConnectionState
	// Err is the most recent failure, set when State is
	// ConnectionDegraded.
	Err error
	// Stuck marks a degraded connection that has resisted repeated
	// recovery attempts. The loop keeps retrying regardless; the UI
	// should escalate from a transient notice to a persistent error.
	Stuck bool
}

// PresenceEvent is delivered to the TUI as a tuiloop.Msg when the live
// count of clients attached to the workspace changes.
type PresenceEvent struct {
	Source           Workspace `json:"-"`
	WorkspaceID      string
	ConnectedClients int
}

// LSPClientInfo holds information about an LSP client's state. This is
// the frontend-facing type; implementations translate from the
// underlying app or proto representation.
type LSPClientInfo struct {
	Name            string
	State           lsp.ServerState
	Error           error
	DiagnosticCount int
	ConnectedAt     time.Time
}

// LSPEventType represents the type of LSP event.
type LSPEventType string

const (
	LSPEventStateChanged       LSPEventType = "state_changed"
	LSPEventDiagnosticsChanged LSPEventType = "diagnostics_changed"
)

// LSPEvent represents an LSP event forwarded to the TUI.
type LSPEvent struct {
	Type            LSPEventType
	Name            string
	State           lsp.ServerState
	Error           error
	DiagnosticCount int
}

// AgentModel holds the model information exposed to the UI.
type AgentModel struct {
	CatalogModel catalog.Model
	ModelCfg     config.SelectedModel
}

// Workspace is the main abstraction consumed by the TUI and CLI. It
// groups every operation a frontend needs to perform against a running
// workspace, regardless of whether the workspace is in-process or
// remote.
type Workspace interface {
	// Sessions
	CreateSession(ctx context.Context, title string) (session.Session, error)
	GetSession(ctx context.Context, sessionID string) (session.Session, error)
	ListSessions(ctx context.Context) ([]session.Session, error)
	SaveSession(ctx context.Context, sess session.Session) (session.Session, error)
	SetSessionModels(ctx context.Context, sessionID string, revision int64, models config.AgentModelState) (session.Session, error)
	SetSessionMode(ctx context.Context, sessionID string, mode session.Mode) (session.Session, error)
	SetSessionAnalysisEffort(ctx context.Context, sessionID, effort string) (session.Session, error)
	SetSessionGoal(ctx context.Context, sessionID, objective string) (session.Session, error)
	SetSessionGoalStatus(ctx context.Context, sessionID string, generation int64, status session.GoalStatus, goalError string) (session.Session, error)
	StopSessionGoal(ctx context.Context, sessionID string, generation int64) (session.Session, error)
	ClearSessionGoal(ctx context.Context, sessionID string) (session.Session, error)
	DeleteSession(ctx context.Context, sessionID string) error
	CreateAgentToolSessionID(messageID, toolCallID string) string
	ParseAgentToolSessionID(sessionID string) (messageID string, toolCallID string, ok bool)
	// SetCurrentSession reports the session this client is currently
	// viewing. Empty sessionID clears the entry (e.g. landing screen).
	// In single-client local mode this is a no-op. In client/server
	// mode it informs the server's per-client presence map so other
	// observers can compute attached-client counts per session.
	SetCurrentSession(ctx context.Context, sessionID string) error

	// Messages
	ListMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	ListUserMessages(ctx context.Context, sessionID string) ([]message.Message, error)
	ListAllUserMessages(ctx context.Context) ([]message.Message, error)

	// Agent
	AgentRun(ctx context.Context, sessionID, prompt string, attachments ...message.Attachment) error
	AgentRunShellCommand(ctx context.Context, sessionID, command string, termWidth int, onProgress func(string), isFirstMessage bool) (proto.ShellCommandResponse, error)
	AgentCancel(sessionID string)
	AgentIsBusy() bool
	AgentIsSessionBusy(sessionID string) bool
	AgentModel() AgentModel
	AgentInstructionSnapshot(ctx context.Context) (agent.InstructionSnapshot, error)
	AgentIsReady() bool
	// AgentReadyErr reports nil when the coder agent is ready to accept
	// work, or a descriptive error otherwise: ErrAgentNotInitialized
	// when the agent simply isn't set up, or ErrServerUnreachable
	// (wrapped) when the client could not reach the server to find out.
	// It lets the UI show an actionable message instead of collapsing
	// both cases into "agent offline".
	AgentReadyErr() error
	AgentQueuedPromptsList(sessionID string) []agent.QueuedPrompt
	AgentClearQueue(sessionID string)
	// AgentDetachForegroundJobs sends any command a bash tool call is
	// synchronously waiting on to the background. Returns the number
	// of commands detached.
	AgentDetachForegroundJobs() int
	AgentSummarize(ctx context.Context, sessionID string) error
	// AgentSuggestPrompt predicts the user's likely next message using
	// the small model with a minimal call.
	AgentSuggestPrompt(ctx context.Context, sessionID string) (string, error)
	// SessionRewind deletes the given user message and everything after
	// it. When summarize is true the conversation is summarized first
	// and the summary message is kept.
	SessionRewind(ctx context.Context, sessionID, messageID string, summarize, restoreFiles bool) error
	SessionRollback(ctx context.Context, sessionID, messageID string) (message.RollbackResult, error)
	BranchSession(ctx context.Context, sessionID, upToMessageID string) (session.Session, error)
	UpdateAgentModel(ctx context.Context, expected config.AgentModelState) error
	CreateAgentDefinition(ctx context.Context, request proto.CreateAgentDefinitionRequest) (string, error)
	InitCoderAgent(ctx context.Context) error
	InitCoderAgentNonInteractive(ctx context.Context) error
	GetDefaultSmallModel(providerID string) (config.SelectedModel, error)

	// Tasks
	ListTasks(ctx context.Context) ([]managedtask.View, error)
	TaskOutput(ctx context.Context, id string, wait bool, timeout time.Duration) (managedtask.OutputResult, error)
	StopTask(ctx context.Context, id string) (managedtask.View, error)
	RestartTask(ctx context.Context, id string) (managedtask.View, error)
	ContinueTask(ctx context.Context, id, parentSessionID, prompt string) (managedtask.View, error)
	ListTaskNotifications(ctx context.Context, parentSessionID string, unreadOnly bool) ([]managedtask.Notification, error)
	MarkTaskNotificationRead(ctx context.Context, notificationID string) (managedtask.Notification, error)

	// Permissions
	//
	// PermissionGrant, PermissionGrantPersistent, and PermissionDeny
	// return true if the call resolved the pending request and false if
	// it had already been resolved by another subscriber (or is no
	// longer pending). A false return is not an error; the modal can
	// still close locally because the resolution will arrive via the
	// PermissionNotification event stream regardless of which client
	// won the race.
	PermissionGrant(perm permission.PermissionRequest) bool
	PermissionGrantPersistent(perm permission.PermissionRequest) bool
	PermissionDeny(perm permission.PermissionRequest) bool
	PermissionSkipRequests() bool
	PermissionSetSkipRequests(skip bool)

	// Questions
	//
	// QuestionAnswer resolves the pending question with responses.
	QuestionAnswer(responses []question.Answer) bool

	// QuestionCancel cancels the pending question.
	QuestionCancel() bool

	// FileTracker
	FileTrackerRecordRead(ctx context.Context, sessionID, path string)
	FileTrackerLastReadTime(ctx context.Context, sessionID, path string) time.Time
	FileTrackerListReadFiles(ctx context.Context, sessionID string) ([]string, error)

	// History
	ListSessionHistory(ctx context.Context, sessionID string) ([]history.File, error)

	// LSP
	LSPStart(ctx context.Context, path string)
	LSPStopAll(ctx context.Context)
	LSPGetStates() map[string]LSPClientInfo
	LSPGetDiagnosticCounts(name string) lsp.DiagnosticCounts

	// Config (read-only data)
	Config() *config.Config
	SettingsMenu(context.Context) (config.SettingsDocument, error)
	ProviderSurfaces() []providerregistry.Surface
	ProviderAuthentication(context.Context) (providerauth.Snapshot, error)
	AuthenticationWorkspaceID() string
	RepairLocalAuthentication(context.Context, providerauth.LocalRepairRequest) (config.LocalAuthenticationRepairResult, error)
	ProviderAccounts(context.Context, providerauth.Target) (providerauth.AccountsState, error)
	SwitchProviderAccount(context.Context, providerauth.SwitchRequest) (providerauth.MutationOutcome, error)
	RemoveProviderAccount(context.Context, providerauth.RemoveRequest) (providerauth.MutationOutcome, error)
	LogoutProvider(context.Context, providerauth.LogoutRequest) (providerauth.MutationOutcome, error)
	CheckProviderAPIKey(context.Context, providerauth.APIKeyCheckRequest) (providerauth.APIKeyCheckOutcome, error)
	SaveCheckedProviderAPIKey(context.Context, providerauth.APIKeySaveRequest) (providerauth.MutationOutcome, error)
	BeginProviderOAuthLogin(context.Context, providerauth.OAuthLoginRequest) (providerauth.OAuthLoginState, error)
	BindProviderOAuthLogin(context.Context, providerauth.OAuthLoginBindRequest) (providerauth.OAuthLoginState, error)
	SubmitProviderOAuthLoginCode(context.Context, providerauth.OAuthLoginCodeRequest) (providerauth.OAuthLoginState, error)
	WaitProviderOAuthLogin(context.Context, providerauth.OAuthLoginRef, uint64) (providerauth.OAuthLoginState, error)
	CancelProviderOAuthLogin(context.Context, providerauth.OAuthLoginRef) (providerauth.OAuthLoginState, error)
	CompleteProviderOAuthLogin(context.Context, providerauth.OAuthLoginRef) (providerauth.MutationOutcome, error)
	WorkingDir() string
	Resolver() config.VariableResolver

	// Config mutations (proxied to server in client mode)
	UpdatePreferredModel(scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel, owner providerregistry.RegistrationOwner) (config.AgentModelState, error)
	SetProviderDisabled(scope config.Scope, owner providerregistry.RegistrationOwner, disabled bool) error
	SetProviderToolingInstructions(scope config.Scope, owner providerregistry.RegistrationOwner, profile string) error
	RemoveProviderToolingInstructions(scope config.Scope, owner providerregistry.RegistrationOwner) error
	ReloadProviderContextInstructions(ctx context.Context, owner providerregistry.RegistrationOwner) error
	RuntimeControlState(ctx context.Context, scope config.Scope, target config.RuntimeControlTarget) (config.RuntimeControlState, error)
	SetRuntimeControl(ctx context.Context, scope config.Scope, target config.RuntimeControlTarget, value json.RawMessage) (config.RuntimeControlState, error)
	RemoveRuntimeControl(ctx context.Context, scope config.Scope, target config.RuntimeControlTarget) (config.RuntimeControlState, error)
	SetCompactMode(scope config.Scope, enabled bool) error
	SetProviderAPIKey(scope config.Scope, providerID string, apiKey any) error
	RemoveProviderCredentials(scope config.Scope, owner providerregistry.RegistrationOwner) error
	SetConfigField(scope config.Scope, key string, value any) error
	RemoveConfigField(scope config.Scope, key string) error
	ReloadProviders(ctx context.Context) error
	// PrepareProviderUsage captures authority without I/O; execute the returned request asynchronously.
	PrepareProviderUsage(owner providerregistry.RegistrationOwner) oauthusage.Request
	ImportCopilot(ctx context.Context, owner providerregistry.RegistrationOwner) (bool, error)
	RefreshOAuthToken(ctx context.Context, scope config.Scope, owner providerregistry.RegistrationOwner) error
	CodebaseIndexStatus(ctx context.Context) (proto.CodebaseIndexStatus, error)
	UpdateCodebaseIndex(ctx context.Context, update proto.CodebaseIndexUpdate) (proto.CodebaseIndexStatus, error)
	LoadPathTranslation(ctx context.Context, scope pathtranslate.Scope) (pathtranslate.Policy, error)
	SavePathTranslation(ctx context.Context, policy pathtranslate.Policy) (pathtranslate.Policy, error)

	// Project lifecycle
	ProjectNeedsInitialization() (bool, error)
	MarkProjectInitialized() error
	InitializePrompt() (string, error)
	ListProjects(ctx context.Context) ([]proto.ProjectInfo, error)
	SelectProject(ctx context.Context, slug string) error
	ListSkills(ctx context.Context) ([]skills.CatalogEntry, error)
	ReadSkill(ctx context.Context, skillID string) ([]byte, skills.SkillReadResult, error)

	// MCP operations (server-side in client mode)
	MCPGetStates() map[string]mcptools.ClientInfo
	MCPResources(context.Context) ([]proto.MCPResource, error)
	MCPRefreshPrompts(ctx context.Context, name string)
	MCPRefreshResources(ctx context.Context, name string)
	RefreshMCPTools(ctx context.Context, name string)
	ReadMCPResource(ctx context.Context, name, uri string) ([]MCPResourceContents, error)
	ListMCPPrompts(ctx context.Context) ([]commands.MCPPrompt, error)
	GetMCPPrompt(clientID, promptID string, args map[string]string) (string, error)
	EnableDockerMCP(ctx context.Context) error
	DisableDockerMCP() error
	MCPAuthenticate(ctx context.Context, name string) error
	MCPPendingAuth() []mcptools.PendingAuthServer
	MCPAuthURL(name string) string

	// Events
	Subscribe(program *tuiloop.Program)
	Shutdown()
}

// MCPResourceContents holds the contents of an MCP resource.
type MCPResourceContents struct {
	SourcePaths []string `json:"source_paths,omitempty"`
	URI         string   `json:"uri"`
	MIMEType    string   `json:"mime_type,omitempty"`
	Text        string   `json:"text,omitempty"`
	Blob        []byte   `json:"blob,omitempty"`
}
