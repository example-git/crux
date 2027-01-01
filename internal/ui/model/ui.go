package model

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/foundation/dispatch"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termbuf/layout"
	"github.com/example-git/crux/foundation/termbuf/screen"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/spinner"
	"github.com/example-git/crux/foundation/tuiwidgets/textarea"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/agent/notify"
	agenttools "github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/example-git/crux/internal/app"
	"github.com/example-git/crux/internal/clipboard"
	"github.com/example-git/crux/internal/commands"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/history"
	"github.com/example-git/crux/internal/home"
	"github.com/example-git/crux/internal/imageattachment"
	"github.com/example-git/crux/internal/lsp"
	"github.com/example-git/crux/internal/message"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/question"
	"github.com/example-git/crux/internal/selfupdate"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/skills"
	managedtask "github.com/example-git/crux/internal/task"
	"github.com/example-git/crux/internal/tmuxsession"
	"github.com/example-git/crux/internal/ui/anim"
	"github.com/example-git/crux/internal/ui/attachments"
	"github.com/example-git/crux/internal/ui/chat"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/completions"
	"github.com/example-git/crux/internal/ui/dialog"
	fimage "github.com/example-git/crux/internal/ui/image"
	"github.com/example-git/crux/internal/ui/logo"
	"github.com/example-git/crux/internal/ui/notification"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/ui/util"
	"github.com/example-git/crux/internal/version"
	"github.com/example-git/crux/internal/workspace"
	"github.com/google/uuid"
	"github.com/pkg/browser"
)

// Compact mode breakpoints.
const (
	compactModeWidthBreakpoint  = 120
	compactModeHeightBreakpoint = 30
)

// If pasted text has more than 10 newlines, treat it as a file attachment.
const pasteLinesThreshold = 10

// If pasted text has more than 1000 columns, treat it as a file attachment.
const pasteColsThreshold = 1000

// Session details panel max height.
const sessionDetailsMaxHeight = 20

// TextareaMaxHeight is the maximum height of the prompt textarea.
const TextareaMaxHeight = 15

// editorHeightMargin is the vertical margin added to the textarea height to
// account for the attachments row (top) and bottom margin.
const editorHeightMargin = 2

// TextareaMinHeight is the minimum height of the prompt textarea.
const TextareaMinHeight = 3

// uiFocusState represents the current focus state of the UI.
type uiFocusState uint8

// Possible uiFocusState values.
const (
	uiFocusNone uiFocusState = iota
	uiFocusEditor
	uiFocusMain
	uiFocusSidebar
)

type uiState uint8

// Possible uiState values.
const (
	uiOnboarding uiState = iota
	uiInitialize
	uiLanding
	uiChat
)

type openEditorMsg struct {
	Text string
}

type pathTranslationSessionMsg struct {
	source     workspace.Workspace
	generation uint64
	session    session.Session
	err        error
}

type initialSessionUnavailableMsg struct {
	source      workspace.Workspace
	workspaceID string
	generation  uint64
}

type tmuxAttachPreparedMsg struct {
	lease *tmuxsession.Lease
	err   error
}

type shellResultMsg struct {
	PendingID string // ID of the pending ShellItem to update.
	Command   string
	Output    string
	ExitCode  int
}

// shellStreamMsg carries incremental output from a streaming shell command.
type shellStreamMsg struct {
	PendingID string
	Chunk     string
	streamCh  <-chan string // unexported; used to continue draining
}

const (
	queuedPromptMaxAttachments = 16
	queuedPromptMaxBytes       = 32 * 1024 * 1024
	queuedPromptPendingGrace   = 10 * time.Second
	queuedPromptRetention      = 15 * time.Minute
)

type (
	queuedPromptDraft struct {
		attachments  []message.Attachment
		pendingUntil time.Time
		expiresAt    time.Time
		confirmed    bool
		expired      bool
	}
	// rewindEscTimerExpiredMsg is sent when the double-escape rewind
	// window expires.
	rewindEscTimerExpiredMsg struct{}
	// promptSuggestionTickMsg fires after the suggestion debounce
	// window; gen guards against stale timers.
	promptSuggestionTickMsg struct{ gen int }
	// promptSuggestionMsg carries a fetched prompt suggestion.
	promptSuggestionMsg struct {
		gen  int
		text string
	}
	tasksAvailabilityMsg struct {
		request   uint64
		available bool
		err       error
	}
	planModeToggledMsg struct {
		session session.Session
	}
	// userCommandsLoadedMsg is sent when user commands are loaded.
	userCommandsLoadedMsg struct {
		Commands []commands.CustomCommand
	}
	// mcpPromptsLoadedMsg is sent when mcp prompts are loaded.
	mcpPromptsLoadedMsg struct {
		Prompts []commands.MCPPrompt
	}
	// mcpStateChangedMsg is sent when there is a change in MCP client states.
	mcpStateChangedMsg struct {
		states map[string]mcp.ClientInfo
	}
	// sendMessageMsg is sent to send a message.
	// currently only used for mcp prompts.
	sendMessageMsg struct {
		Content     string
		Attachments []message.Attachment
	}

	// closeDialogMsg is sent to close the current dialog.
	closeDialogMsg struct{}

	// copyChatHighlightMsg is sent to copy the current chat highlight to clipboard.
	copyChatHighlightMsg   struct{}
	chatHighlightCopiedMsg struct{}

	// sessionFilesUpdatesMsg is sent when the files for this session have been updated
	sessionFilesUpdatesMsg struct {
		err          error
		source       workspace.Workspace
		workspaceID  string
		sessionID    string
		generation   uint64
		sessionFiles []SessionFile
	} // usageUpdatedMsg is sent when provider quota usage (rate-limit
	// windows) has been fetched for the current provider.
	usageUpdatedMsg struct {
		gen   uint64
		usage *oauthusage.Usage
	}
)

// WorkspaceSwitchTarget describes a backend switch requested from inside the
// TUI (e.g., Server & Connections dialog) so the CLI supervisor can tear down
// the current workspace and attach to the new one on the same terminal.
type WorkspaceSwitchTarget struct {
	Mode           workspace.EndpointMode
	ConnectionName string
	WorkspaceID    string
	Path           string
}

// UI represents the main user interface model.
type UI struct {
	animationClock            anim.Clock
	com                       *common.Common
	session                   *session.Session
	sessionFiles              []SessionFile
	sessionFilesFetchGen      uint64
	sessionLoadGeneration     uint64
	nestedLoads               map[nestedCard]*nestedLoad
	memReleaseSeq             uint64
	freeOSMemory              func()
	connectionDegraded        bool
	requestedSwitch           *WorkspaceSwitchTarget
	pathTranslationOpening    bool
	sessionPresenceGeneration *atomic.Uint64

	// keeps track of read files while we don't have a session id
	sessionFileReads []string

	// initialSessionID is set when loading a specific session on startup.
	initialSessionID       string
	providerStartupPending bool
	pendingUpdate          *selfupdate.Result
	// continueLastSession is set to continue the most recent session on startup.
	continueLastSession bool
	initialPrompt       string

	lastUserMessageTime int64

	// The width and height of the terminal in cells.
	width  int
	height int
	layout uiLayout

	isTransparent bool

	// themeKey identifies the currently applied theme so applyTheme can
	// skip the expensive style rebuild when switching to a provider that
	// resolves to the same theme.
	themeKey          string
	terminalLightMode bool

	// Reusable full-screen canvas and scroll-only frame cache to avoid
	// allocating Width*Height cells per frame.
	canvas           termbuf.ScreenBuffer
	scrollFrameCache frameCache
	mutationGen      uint64
	inScrollBurst    bool

	focus uiFocusState
	state uiState

	keyMap KeyMap
	keyenh tuiloop.KeyboardEnhancementsMsg

	dialog *dialog.Overlay
	status *Status

	// escForRewind tracks whether the user pressed escape once while the
	// agent is idle; a second press opens the rewind dialog.
	escForRewind bool

	// promptSuggestion is the AI-predicted next user message, shown as
	// placeholder ghost text when the editor is empty and the agent is
	// idle. Accepted with tab.
	promptSuggestion        string
	promptSuggestionCancel  context.CancelFunc
	promptSuggestionGen     int
	promptSuggestionPending bool
	// promptSuggestionDone is true once a fetch completed for the
	// current state, preventing refetch loops when the model returns
	// no suggestion. Cleared by invalidatePromptSuggestion.
	promptSuggestionDone bool

	// bangMode tracks whether the editor is in bang (!) shell mode.
	bangMode     bool
	bangWasEmpty bool // true when bang prompt became empty on last keystroke

	// pendingBangCommand holds a shell command that was issued before
	// the session finished loading. The loadSessionMsg handler creates
	// the pending UI item and starts execution once the chat list is
	// stable, eliminating races between session load and shell output.
	pendingBangCommand string

	// bangCancel cancels a running bang-mode shell command. Nil when no
	// bang command is in progress. Set by runShellCommand, cleared by
	// shellResultMsg. Checked by isAgentBusy and cancelAgent so that
	// Escape works for bang commands the same way it does for agent runs.
	bangCancel context.CancelFunc

	header *header

	// sendProgressBar instructs the TUI to send progress bar updates to the
	// terminal.
	sendProgressBar    bool
	progressBarEnabled bool
	unfocusedError     bool

	// caps hold different terminal capabilities that we query for.
	caps common.Capabilities

	// Editor components
	textarea textarea.Model

	// Active inline editor replaces the textarea when non-nil.
	activeInline dialog.InlineEditor
	taskPanel    *dialog.Tasks
	// Ctrl+Down hides the view while retaining its selection, scroll and draft.
	// Keep delivering task replies while hidden so pending actions can finish.
	taskPanelHidden      bool
	taskPanelOpenPending bool
	taskPanelOpenRequest uint64
	// inlineCursor stores the cursor from the last inline editor
	// Draw call, used by the cursor positioning logic below.
	inlineCursor *tuiloop.Cursor

	// Attachment list
	attachments *attachments.Attachments

	readyPlaceholder   string
	workingPlaceholder string

	// Completions state
	completions              *completions.Completions
	completionsOpen          bool
	completionsStartIndex    int
	completionsQuery         string
	completionsPositionStart image.Point // x,y where user typed '@'
	runningTaskCount         int
	foregroundWaitCount      int
	foregroundWaitSessionID  string
	taskRefreshInFlight      bool
	taskRefreshLoopActive    bool
	// commandCompletionActions maps command completion IDs to their
	// dialog actions for the inline slash-command completions.
	commandCompletionActions map[string]dialog.Action

	// Chat components
	chat *Chat

	// onboarding state
	onboarding struct {
		yesInitializeSelected   bool
		hoveredInitializeButton int
		buttonCompositor        *termstyle.Compositor
	}

	// lspStates / lspDiagnostics memoize the workspace LSP state and
	// per-server severity counts (each probe behind them is a synchronous
	// HTTP round-trip in client/server mode, and the sidebar, landing view,
	// and compact header render them every frame). LSP events refresh them
	// off-thread with a TTL backstop; see lsp.go.
	lspStates        map[string]workspace.LSPClientInfo
	lspDiagnostics   map[string]lsp.DiagnosticCounts
	lspFetchInFlight bool
	// lspRefreshQueued records that an LSP event arrived while a fetch was
	// already in flight; applyLSPStates re-dispatches so the freshest state
	// still lands.
	lspRefreshQueued bool
	lspCheckedAt     time.Time

	activityStatus        proto.CodebaseIndexStatus
	activityFetchInFlight bool

	// mcp
	mcpStates map[string]mcp.ClientInfo

	// skills
	skillStates []*skills.SkillState

	// sidebarLogo keeps a cached version of the sidebar sidebarLogo.
	sidebarLogo         string
	sidebarShowCruxLogo bool

	// Sidebar scroll state for virtual scrolling.
	sidebarOffset           int  // current scroll offset in lines
	sidebarScrollable       bool // true when sidebar content exceeds available height
	sidebarScrollbarVisible bool
	sidebarScrollbarSeq     int    // sequence number for auto-hide timer
	sidebarMaxOffsetVal     int    // max scroll offset, computed in updateSidebarScrollState
	sidebarContent          string // cached rendered sidebar content
	sidebarTotalLines       int    // total lines in sidebarContent
	sidebarContentHeight    int    // available height for sidebar content
	sidebarContentWidth     int    // available width for sidebar content
	sidebarDrawLogo         string // logo to render (may differ from sidebarLogo for short heights)
	sidebarBrandLogoHeight  int
	sidebarFilesHeaderLine  int
	sidebarFilesCollapsed   bool
	sidebarFileLineToIndex  map[int]int
	sidebarSelectedFileIdx  int
	sidebarCollapsed        map[string]bool
	sidebarSectionHeaders   map[string]int
	sidebarSession          sidebarSessionState

	// In-transcript search state (uiFocusMain).
	chatSearchActive     bool
	chatSearchInput      textinput.Model
	chatSearchQuery      string
	pendingSearch        *transcriptSearch
	chatSearchMatches    []chatSearchMatch
	chatSearchIdx        int
	chatSearchAnchorItem int
	chatSearchAnchorLine int

	// Subagent transcript drill-in breadcrumb stack.
	parentSessionStack []sessionBreadcrumb

	previews     chatPreviews
	previewReads int

	// Notification state
	notifyBackend       notification.Backend
	notifyWindowFocused bool
	terminalBlurred     bool
	// custom commands & mcp commands
	customCommands []commands.CustomCommand
	mcpPrompts     []commands.MCPPrompt

	// forceCompactMode tracks whether compact mode is forced by user toggle
	forceCompactMode bool
	deliveryMode     agent.DeliveryMode
	deliverySaveDone <-chan struct{}
	forceSidebar     bool

	// isCompact tracks whether we're currently in compact layout mode (either
	// by user toggle or auto-switch based on window size)
	isCompact bool

	// detailsOpen tracks whether the details panel is open (in compact mode)
	detailsOpen bool

	// pills state
	pillsExpanded      bool
	pillsAutoExpanded  bool
	focusedPillSection pillSection
	// promptQueue / promptQueueItems mirror the session's queued prompts.
	// They are event-driven with a TTL backstop, fetched off-thread by
	// dispatchPromptQueueRefresh (see workspace_cache.go); promptQueue is
	// always len(promptQueueItems).
	promptQueue          int
	promptQueueItems     []agent.QueuedPrompt
	promptQueueDrafts    map[string]queuedPromptDraft
	promptQueueCheckedAt time.Time
	promptQueueInFlight  bool
	// promptQueueGen is bumped by every queue state transition; an
	// in-flight fetch captures it at dispatch and its result is discarded
	// if the generation has moved on (see workspace_cache.go).
	promptQueueGen uint64
	// agentBusyCache / yoloCache memoize the workspace busy and permission
	// probes (synchronous HTTP round-trips in client/server mode). Reads
	// never probe; refreshes happen off-thread (see workspace_cache.go).
	agentBusyCache    ttlCache
	yoloCache         ttlCache
	busyFetchInFlight bool
	// agentReady / agentModel memoize the coordinator readiness and
	// selected model (AgentIsReady/AgentModel are synchronous HTTP GETs in
	// client/server mode, and modelInfo renders them every frame). Seeded
	// once at construction and refreshed by the same off-thread probe as
	// agentBusyCache.
	agentReady            bool
	agentModel            workspace.AgentModel
	sessionModelWorkspace workspace.Workspace
	sessionModelData      string
	sessionLargeModel     *workspace.AgentModel
	// busyFetchGen is bumped by every busy/permission state transition;
	// like promptQueueGen it lets a stale in-flight probe result be
	// discarded and re-fetched instead of clobbering newer state.
	busyFetchGen uint64
	pillsView    string

	// Todo spinner
	todoSpinner    spinner.Model
	todoIsSpinning bool

	// mouse highlighting related state
	lastClickTime    time.Time
	hoverX           int
	hoverY           int
	lastScreenClickX int
	lastScreenClickY int

	// providerUsage is the latest quota usage snapshot for the current
	// provider (Claude, Codex, or Gemini/Antigravity OAuth). It is nil
	// when unknown or unsupported.
	providerUsage                 *oauthusage.Usage
	recentErrors                  []dialog.ErrorRecord
	usageFetchGen                 uint64
	modelSelectionLanes           map[workspace.Workspace]*modelSelectionLane
	modelSelectionGen             uint64
	cancelCopilotImport           context.CancelFunc
	savedAuthentication           *savedAuthenticationUI
	savedAuthentications          map[workspace.Workspace]*savedAuthenticationUI
	authenticationHistories       map[workspace.Workspace]*authenticationHistoryUI
	authenticationReads           map[*dialog.AccountAuthentication]*authenticationRead
	authenticationOperations      map[workspace.Workspace]*authenticationOperation
	authenticationReconciliations map[*authenticationOperation]*authenticationReconciliation
	apiKeySessions                map[*dialog.APIKeyInput]*apiKeySession
	apiKeyOperations              map[workspace.Workspace]*apiKeyOperation
	oauthLoginReads               map[*dialog.OAuthLogin]*oauthLoginRead
	oauthLogins                   map[workspace.Workspace]*oauthLoginOperation
	oauthOpenURL                  func(string) error
	imageOpenPath                 func(string) error
	fileEditorExec                func(*exec.Cmd, tuiloop.ExecCallback) tuiloop.Cmd
	memRelease                    memReleaseTracker

	// brand is the provider wordmark branding for the current large
	// model provider; nil renders the default Crux branding.
	brand *providerBrand

	// Prompt history for up/down navigation through previous messages.
	promptHistoryGeneration uint64
	promptHistory           struct {
		messages []string
		index    int
		draft    string
	}
}

func initialUIState(ws workspace.Workspace) uiState {
	if !ws.AgentIsReady() {
		return uiOnboarding
	}
	if needsInitialization, _ := ws.ProjectNeedsInitialization(); needsInitialization {
		return uiInitialize
	}
	return uiLanding
}

// New creates a new instance of the [UI] model.
func New(com *common.Common, initialSessionID string, continueLast bool, initialPrompt string) *UI {
	// Editor components
	ta := textarea.New()
	ta.SetStyles(com.Styles.Editor.Textarea)
	ta.ShowLineNumbers = false
	ta.CharLimit = -1
	ta.SetVirtualCursor(false)
	ta.DynamicHeight = true
	ta.MinHeight = TextareaMinHeight
	ta.MaxHeight = TextareaMaxHeight
	ta.Focus()

	scrollbarMode := config.ScrollbarDefault
	if cfg := com.Config(); cfg.Options.TUI != nil && cfg.Options.TUI.Scrollbar != "" {
		scrollbarMode = cfg.Options.TUI.Scrollbar
	}
	ch := NewChat(com, scrollbarMode)

	keyMap := DefaultKeyMap()

	// Completions component
	comp := completions.New(
		com.Styles.Completions.Normal,
		com.Styles.Completions.Focused,
		com.Styles.Completions.Match,
	)

	todoSpinner := spinner.New(
		spinner.WithSpinner(spinner.MiniDot),
		spinner.WithStyle(com.Styles.Pills.TodoSpinner),
	)

	// Attachments component
	attachments := attachments.New(
		attachments.NewRenderer(
			com.Styles.Attachments.Normal,
			com.Styles.Attachments.Deleting,
			com.Styles.Attachments.Image,
			com.Styles.Attachments.Text,
			com.Styles.Attachments.Skill,
			com.Styles.Attachments.Remove,
		),
		attachments.Keymap{
			DeleteMode: keyMap.Editor.AttachmentDeleteMode,
			DeleteAll:  keyMap.Editor.DeleteAllAttachments,
			Escape:     keyMap.Editor.Escape,
		},
	)

	header := newHeader(com)

	ui := &UI{
		com:                 com,
		dialog:              dialog.NewOverlay(),
		keyMap:              keyMap,
		textarea:            ta,
		chat:                ch,
		header:              header,
		completions:         comp,
		attachments:         attachments,
		todoSpinner:         todoSpinner,
		lspStates:           make(map[string]workspace.LSPClientInfo),
		mcpStates:           make(map[string]mcp.ClientInfo),
		notifyBackend:       notification.NoopBackend{},
		notifyWindowFocused: true,
		initialSessionID:    initialSessionID,
		continueLastSession: continueLast,
		initialPrompt:       initialPrompt,
		skillStates:         skills.GetLatestStates(),
	}

	ui.deliveryMode = agent.DeliveryQueue
	if cfg := com.Config(); cfg.Options.TUI != nil && cfg.Options.TUI.DeliveryMode != "" {
		ui.deliveryMode = agent.DeliveryMode(cfg.Options.TUI.DeliveryMode)
	}

	status := NewStatus(com, ui)
	status.SetProblemHandler(ui.recordStatusProblem)

	// Seed the active theme key from the large model provider so the
	// first model selection can correctly skip a redundant theme swap.
	if cfg := com.Config(); cfg != nil {
		providerID := cfg.Models[config.SelectedModelTypeLarge].Provider
		ui.themeKey = styles.ThemeKeyForProvider(providerID)
		// Seed provider wordmark branding the same way so the first
		// frame renders the branded logo.
		ui.brand = ui.brandForProvider(providerID)
		ui.header.setBrand(ui.brand)
	}

	// Seed the yolo cache once at construction; afterwards it is kept
	// fresh by write-through toggles and off-thread refreshes so Update
	// and View never probe the workspace synchronously.
	yolo := com.Workspace.PermissionSkipRequests()
	ui.yoloCache.set(yolo)

	// Seed the memoized agent ready/model state the same way so the first
	// frame renders the model info; the busy probe keeps it fresh
	// afterwards.
	if com.Workspace.AgentIsReady() {
		ui.agentReady = true
		ui.agentModel = com.Workspace.AgentModel()
	}
	ui.setEditorPrompt(yolo)
	ui.randomizePlaceholders()
	ui.textarea.Placeholder = ui.readyPlaceholder
	ui.status = status

	// Initialize compact mode from config
	ui.forceCompactMode = com.Config().Options.TUI.CompactMode
	ui.forceSidebar = !ui.forceCompactMode
	if initialSessionID != "" || continueLast {
		// Resumed sessions start with the sidebar available, using the normal
		// size breakpoints rather than a saved or forced compact preference.
		ui.forceCompactMode, ui.forceSidebar = false, false
	}

	// set onboarding state defaults
	ui.onboarding.yesInitializeSelected = true

	desiredState := initialUIState(com.Workspace)
	desiredFocus := uiFocusEditor

	// set initial state
	ui.setState(desiredState, desiredFocus)

	opts := com.Config().Options

	// disable indeterminate progress bar
	ui.progressBarEnabled = opts.Progress == nil || *opts.Progress
	// enable transparent mode
	ui.isTransparent = opts.TUI.Transparent != nil && *opts.TUI.Transparent
	ui.chat.excludeToolsFromSearch = opts.TUI.ExcludeToolsFromSearch

	return ui
}

// Init initializes the UI model.
func (m *UI) Init() tuiloop.Cmd {
	var cmds []tuiloop.Cmd
	if updates := selfupdate.Native; updates != nil {
		cmds = append(cmds, func() tuiloop.Msg {
			result, err := updates.RunWithNotes(context.Background(), true, false, selfupdate.Release{})
			if err != nil {
				slog.Warn("Automatic update failed", "error", err)
			} else if result.Message != "" {
				return result
			}
			return nil
		})
	}
	issues := m.com.ProviderLoadIssues()
	if len(issues) > 0 {
		m.providerStartupPending = true
		m.dialog.OpenDialog(dialog.NewProviderLoadIssues(m.com, issues))
	} else if m.state == uiOnboarding {
		if cmd := m.openProvidersDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	// load the user commands async
	cmds = append(cmds, m.loadCustomCommands())
	// load prompt history async
	cmds = append(cmds, m.loadPromptHistory())
	// Prime the memoized LSP state off-thread.
	if cmd := m.requestLSPRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// load initial session if specified
	if cmd := m.loadInitialSession(); cmd != nil {
		cmds = append(cmds, cmd)
	} else if cmd := m.sendInitialPrompt(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	// Prime the memoized busy/permission state off-thread.
	if cmd := m.dispatchBusyRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.requestActivityRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.requestTaskStatusRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, m.checkPendingMCPAuth())
	return tuiloop.Batch(cmds...)
}

// loadInitialSession loads the initial session if one was specified on startup.
func (m *UI) loadInitialSession() tuiloop.Cmd {
	switch {
	case m.providerStartupPending:
		return nil
	case m.state != uiLanding:
		// Only load if we're in landing state (i.e., fully configured)
		return nil
	case m.initialSessionID != "":
		sessionID := m.initialSessionID
		m.initialSessionID = ""
		return m.loadSession(sessionID)
	case m.continueLastSession:
		m.continueLastSession = false
		ws := m.com.Workspace
		id := ws.AuthenticationWorkspaceID()
		m.sessionLoadGeneration++
		generation := m.sessionLoadGeneration
		return func() tuiloop.Msg {
			ctx := workspace.ContextWithSessionWorkspace(context.Background(), id)
			sessions, err := ws.ListSessions(ctx)
			if err != nil {
				return loadSessionMsg{source: ws, workspaceID: id, generation: generation, err: err}
			}
			if len(sessions) == 0 {
				return initialSessionUnavailableMsg{source: ws, workspaceID: id, generation: generation}
			}
			return loadSessionCommand(ws, id, generation, sessions[0].ID)()
		}
	default:
		return nil
	}
}

func (m *UI) continueStartup() tuiloop.Cmd {
	if cmd := m.loadInitialSession(); cmd != nil {
		return cmd
	}
	return m.sendInitialPrompt()
}

// sendNotification returns a command that sends a notification if allowed by policy.
func (m *UI) sendNotification(n notification.Notification) tuiloop.Cmd {
	if !m.shouldSendNotification() {
		return nil
	}

	return m.notifyBackend.Send(n)
}

// selectNotificationBackend chooses the appropriate notification backend based
// on terminal capabilities, environment, and user configuration. This is a pure
// function that should be called once during initialization or when capabilities
// change.
func selectNotificationBackend(caps common.Capabilities, cfg *config.Config) notification.Backend {
	// Check for explicit user preference first.
	if cfg != nil && cfg.Options != nil && cfg.Options.Notifications != "" {
		switch cfg.Options.Notifications {
		case "native":
			if !notification.NativeSupported {
				slog.Debug("Native notifications unavailable on this platform; using OSC backend", "osc99_supported", caps.OSC99Notifications)
				return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
			}
			slog.Debug("Using native backend (user preference)")
			return notification.NewNativeBackend(notification.Icon)
		case "osc":
			slog.Debug("Using OSC backend (user preference)", "osc99_supported", caps.OSC99Notifications)
			return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
		case "bell":
			slog.Debug("Using bell backend (user preference)")
			return notification.NewBellBackend()
		case "disabled":
			slog.Debug("Notifications disabled (user preference)")
			return notification.NoopBackend{}
		case "auto":
			// Fall through to auto-detection below.
		default:
			slog.Warn("Unknown notification style, using auto", "style", cfg.Options.Notifications)
		}
	}

	// Auto-detect based on environment and capabilities.
	_, isSSH := caps.Env.LookupEnv("SSH_TTY")

	// SSH sessions use terminal-based notifications (OSC 99 or 777).
	if isSSH {
		slog.Debug("Selected OSCBackend for SSH session", "osc99_supported", caps.OSC99Notifications)
		return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
	}

	// Local sessions: prefer OSC on macOS because the native backend (beeep)
	// uses terminal-notifier or AppleScript, which is slow and doesn't display
	// icons properly. Also prefer OSC where native notifications are unavailable
	// (illumos/solaris). OSC 99 provides a polished experience with icon support.
	if runtime.GOOS == "darwin" || !notification.NativeSupported {
		slog.Debug("Selected OSCBackend for local session", "osc99_supported", caps.OSC99Notifications, "native_supported", notification.NativeSupported)
		return notification.NewOSCBackend(notification.Icon, caps.OSC99Notifications)
	}

	// Non-macOS local sessions use native OS notifications if focus events are supported.
	// Without focus events, we can't suppress notifications when focused, so
	// we disable them entirely to avoid spamming the user.
	if caps.ReportFocusEvents {
		slog.Debug("Selected NativeBackend for local session")
		return notification.NewNativeBackend(notification.Icon)
	}

	slog.Debug("Selected NoopBackend (focus events not supported)")
	return notification.NoopBackend{}
}

func (m *UI) updateNotificationBackend() {
	cfg := m.com.Config()
	m.notifyBackend = selectNotificationBackend(m.caps, cfg)
}

// shouldSendNotification returns true if notifications should be sent based on
// current state. Focus reporting must be supported, window must not be
// focused, and notifications must not be disabled in config.
func (m *UI) shouldSendNotification() bool {
	cfg := m.com.Config()
	if cfg != nil && cfg.Options != nil && cfg.Options.Notifications == "disabled" {
		return false
	}
	return m.caps.ReportFocusEvents && !m.notifyWindowFocused
}

// setState changes the UI state and focus.
func (m *UI) setState(state uiState, focus uiFocusState) {
	if state == uiLanding {
		// Always turn off compact mode when going to landing
		m.isCompact = false
	}
	m.state = state
	m.focus = focus
	// Changing the state may change layout, so update it.
	m.updateLayoutAndSize()
}

// loadCustomCommands loads the custom commands asynchronously.
func (m *UI) loadCustomCommands() tuiloop.Cmd {
	return func() tuiloop.Msg {
		customCommands, err := commands.LoadCustomCommands(m.com.Config())
		if err != nil {
			slog.Error("Failed to load custom commands", "error", err)
		}
		// Append user-invocable skills as commands.
		skillEntries, err := m.com.Workspace.ListSkills(context.Background())
		if err != nil {
			slog.Error("Failed to load skill commands", "error", err)
		}
		customCommands = append(customCommands, commands.FromSkillCatalog(skillEntries)...)
		return userCommandsLoadedMsg{Commands: customCommands}
	}
}

// loadMCPrompts loads the MCP prompts asynchronously.
func (m *UI) loadMCPrompts() tuiloop.Msg {
	prompts, err := m.com.Workspace.ListMCPPrompts(context.Background())
	if err != nil {
		slog.Error("Failed to load MCP prompts", "error", err)
	}
	if prompts == nil {
		// flag them as loaded even if there is none or an error
		prompts = []commands.MCPPrompt{}
	}
	return mcpPromptsLoadedMsg{Prompts: prompts}
}

// Update handles updates to the UI model.
func (m *UI) Update(msg tuiloop.Msg) (updatedModel tuiloop.Model, updateCommand tuiloop.Cmd) {
	var cmds []tuiloop.Cmd
	cleanupOAuth := m.pruneOAuthLogins()
	defer func() {
		if pending := m.pendingUpdate; pending != nil && pending.Automatic && (!selfupdate.Native.Checks() || pending.Staged && !selfupdate.Native.Automatic()) {
			m.pendingUpdate = nil
		}
		if m.pendingUpdate != nil && !m.dialog.HasDialogs() && m.width > 0 {
			popup := dialog.NewUpdateDialog(m.com, *m.pendingUpdate)
			m.pendingUpdate = nil
			m.dialog.OpenDialogWithGrace(popup)
			updateCommand = tuiloop.Batch(updateCommand, popup.RenderNotes(m.width))
		}
		updateCommand = tuiloop.Batch(cleanupOAuth, updateCommand, m.syncSidebarDirectoryTicker(), m.syncVisiblePreviews())
	}()
	m.pruneAuthenticationReads()
	m.pruneAPIKeySessions()
	// Update terminal capabilities
	m.caps.Update(msg)
	if m.isPureScrollMsg(msg) {
		m.inScrollBurst = true
	} else {
		m.inScrollBurst = false
		m.mutationGen++
	}
	m.trackSidebarDirectoryHover(msg)
	// A sidebar selection owns its drag and release even outside the sidebar.
	if handled, cmd := m.routeSidebarSessionInput(msg); handled {
		return m, cmd
	}
	if reply, ok := msg.(taskPanelReplyMsg); ok {
		if m.taskPanel == reply.panel {
			return m, m.handleTaskPanelMsg(reply.msg)
		}
		return m, nil
	}
	if m.taskPanel != nil {
		if _, ok := msg.(pubsub.Event[managedtask.Notification]); ok {
			cmds = append(cmds, m.handleTaskPanelMsg(msg))
		}
		if !m.dialog.HasDialogs() {
			if handled, cmd := m.routeTaskPanelInput(msg); handled {
				return m, cmd
			}
		}
	}
	switch msg := msg.(type) {
	case selfupdate.Result:
		if selfupdate.Native == nil {
			return m, nil
		}
		if msg.Tag == "" {
			return m, util.ReportInfo(msg.Message)
		}
		m.pendingUpdate = &msg
		return m, nil
	case dialog.UpdateRendered:
		if popup := m.dialog.Dialog(dialog.UpdateID); popup != nil {
			popup.HandleMsg(msg)
		}
		return m, nil
	case dialog.UpdatePreferencesSaved:
		if msg.Err != nil {
			return m, util.ReportError(msg.Err)
		}
		return m, util.ReportInfo(msg.Message)
	case sidebarDirectoryTickMsg:
		return m, m.advanceSidebarDirectoryTicker(msg)
	case copySidebarSessionIDMsg:
		return m, m.copySidebarSessionID(msg)
	case sidebarSessionIDCopiedMsg:
		if msg.generation == m.sidebarSession.selectionGeneration {
			m.sidebarSession.clearSelection()
		}
	case oauthLoginAbandonMsg:
		cmds = append(cmds, m.completeOAuthLoginAbandon(msg))
	case oauthLoginRecordedMsg:
		cmds = append(cmds, m.completeOAuthLoginRecorded(msg))
	case oauthLoginStatusMsg:
		cmds = append(cmds, m.completeOAuthLoginStatus(msg))
	case oauthLoginIDsMsg:
		cmds = append(cmds, m.completeOAuthLoginIDs(msg))
	case oauthLoginResultMsg:
		cmds = append(cmds, m.completeOAuthLoginResult(msg))
	case oauthLoginRelayMsg:
		cmds = append(cmds, m.completeOAuthRelay(msg))
	case oauthLoginOpenMsg:
		cmds = append(cmds, m.completeOAuthBrowser(msg))
	case apiKeyStatusMsg:
		cmds = append(cmds, m.completeAPIKeyStatus(msg))
	case apiKeyIDsMsg:
		cmds = append(cmds, m.completeAPIKeyIDs(msg))
	case apiKeyCheckMsg:
		cmds = append(cmds, m.completeAPIKeyCheck(msg))
	case apiKeySaveMsg:
		cmds = append(cmds, m.completeAPIKeySave(msg))
	case authenticationLoadedMsg:
		m.completeAuthenticationRead(msg)
	case authenticationPreparedMsg:
		cmds = append(cmds, m.completeAuthenticationPreparation(msg))
	case authenticationCompletedMsg:
		cmds = append(cmds, m.completeAuthenticationOperation(msg))
	case authenticationRecoveryPreparedMsg:
		cmds = append(cmds, m.completeAuthenticationRecoveryPreparation(msg))
	case authenticationHistoryReviewAbandonPreparedMsg:
		cmds = append(cmds, m.completeHistoricalReviewAbandonPreparation(msg))
	case authenticationHistoryReviewAbandonedMsg:
		cmds = append(cmds, m.completeHistoricalReviewAbandon(msg))
	case authenticationHistoryAbandonPreparedMsg:
		cmds = append(cmds, m.completeHistoricalPublicationAbandonPreparation(msg))
	case authenticationHistoryAbandonedMsg:
		cmds = append(cmds, m.completeHistoricalPublicationAbandon(msg))
	case authenticationHistoryLoadedMsg:
		cmds = append(cmds, m.completeAuthenticationHistory(msg))
	case authenticationHistoryPreparedMsg:
		cmds = append(cmds, m.completeHistoricalAuthenticationPreparation(msg))
	case authenticationHistoryRecoveredMsg:
		cmds = append(cmds, m.completeHistoricalAuthenticationRecovery(msg))
	case authenticationHistoryRepairedMsg:
		cmds = append(cmds, m.completeHistoricalAuthenticationRepair(msg))
	case savedAuthenticationReadMsg:
		cmds = append(cmds, m.completeSavedAuthenticationRead(msg))
	case savedAuthenticationReloadMsg:
		cmds = append(cmds, m.completeSavedAuthenticationReload(msg))
	case authenticationReconciliationPreparedMsg:
		cmds = append(cmds, m.completeAuthenticationReconciliationPreparation(msg))
	case authenticationReviewCompletedMsg:
		cmds = append(cmds, m.completeAuthenticationReview(msg))
	case authenticationApplyCompletedMsg:
		cmds = append(cmds, m.completeAuthenticationReviewedApply(msg))
	case authenticationUsageMsg:
		if msg.workspace == m.com.Workspace && msg.generation == m.usageFetchGen {
			m.providerUsage = msg.usage
			m.updateSidebarScrollState()
		}
	case dialog.LoginDoneMsg, dialog.AccountSwitchedMsg, dialog.LogoutDoneMsg:
		cmds = append(cmds, m.handleDialogAction(msg))
	case copilotImportDoneMsg:
		if msg.workspace != m.com.Workspace || msg.generation != m.modelSelectionGen {
			break
		}
		m.cancelCopilotImport = nil
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		if cmd := m.handleSelectModelAfterImport(msg.selection, false); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case tuiloop.EnvMsg:
		if !m.sendProgressBar {
			m.sendProgressBar = common.SupportsProgressBar(termbuf.Environ(msg), m.caps.TerminalVersion)
		}
		cmds = append(cmds, common.QueryCmd(termbuf.Environ(msg)))
	case tuiloop.ModeReportMsg:
		m.updateNotificationBackend()
	case termbuf.UnknownOscEvent:
		m.updateNotificationBackend()
	case tuiloop.DarkColorSchemeMsg:
		m.terminalLightMode = false
		if m.adaptiveThemeEnabled() {
			m.applyThemeForProvider(m.currentLargeProviderID())
		}
	case tuiloop.LightColorSchemeMsg:
		m.terminalLightMode = true
		if m.adaptiveThemeEnabled() {
			m.applyThemeForProvider(m.currentLargeProviderID())
		}
	case tuiloop.FocusMsg:
		m.notifyWindowFocused = true
		m.terminalBlurred = false
		m.unfocusedError = false
		cmds = append(cmds, m.staleWorkspaceRefreshCmds()...)
	case tuiloop.BlurMsg:
		m.notifyWindowFocused = false
		m.terminalBlurred = true
		m.hoverX, m.hoverY = -1, -1
	case pubsub.Event[notify.Notification]:
		if msg.Payload.SessionID != "" && (m.session == nil || msg.Payload.SessionID != m.session.ID) {
			break
		}
		if cmd := m.handleAgentNotification(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.ensureTaskStatusRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case memReleaseTickMsg:
		if cmd := m.handleMemReleaseTick(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case busyStateMsg:
		wasBusy := m.isAgentBusy()
		cmds = append(cmds, m.applyBusyState(msg)...)
		if m.isAgentBusy() {
			m.cancelIdleMemRelease()
			if cmd := m.ensureTaskStatusRefresh(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		} else if wasBusy {
			if cmd := m.scheduleIdleMemRelease(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	case promptQueueMsg:
		cmds = append(cmds, m.applyPromptQueue(msg)...)
	case planModeToggledMsg:
		m.session = &msg.session
		m.setEditorPrompt(m.yoloModeCached())
		status := "cancelled; normal mode restored"
		if msg.session.Mode.IsPlan() {
			status = "enabled"
		}
		cmds = append(cmds, util.ReportInfo("Plan mode "+status))
	case pathTranslationSessionMsg:
		m.pathTranslationOpening = false
		if msg.source != m.com.Workspace || msg.generation != m.sessionLoadGeneration || m.hasSession() {
			break
		}
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		m.session = &msg.session
		m.forceCompactMode, m.forceSidebar = false, false
		m.setState(uiChat, m.focus)
		cmds = append(cmds, m.loadSession(msg.session.ID), m.openPathTranslationDialog())
	case goalCommandResultMsg:
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		if msg.session != nil {
			m.session = msg.session
			m.setEditorPrompt(m.yoloModeCached())
			if msg.created {
				m.forceCompactMode, m.forceSidebar = false, false
				m.setState(uiChat, m.focus)
				cmds = append(cmds, m.loadSession(msg.session.ID))
			}
		}
		if msg.notice != "" {
			cmds = append(cmds, util.ReportInfo(msg.notice))
		}
	case lspStatesMsg:
		if cmd := m.applyLSPStates(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case activityStatusMsg:
		if cmd := m.applyActivityStatus(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case activityStatusTickMsg:
		if cmd := m.requestActivityRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case taskStatusMsg:
		if cmd := m.applyTaskStatus(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case taskStatusTickMsg:
		if cmd := m.requestTaskStatusRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case agentModelChangedMsg:
		// The coordinator model changed (selection, thinking, reasoning):
		// re-fetch the memoized ready/model state off-thread.
		m.invalidateBusyCaches()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case modelSelectionCompletedMsg:
		cmds = append(cmds, m.completeModelSelection(msg))
	case initialSessionUnavailableMsg:
		if msg.source == nil || msg.source != m.com.Workspace || msg.workspaceID != m.com.Workspace.AuthenticationWorkspaceID() || msg.generation != m.sessionLoadGeneration {
			break
		}
		if cmd := m.sendInitialPrompt(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case agentRunSubmittedMsg:
		// A prompt was just accepted (run started or enqueued): fetch the
		// authoritative busy/queue state to confirm the optimistic values
		// sendMessage wrote.
		if msg.queuedDraft != nil {
			if m.promptQueueDrafts == nil {
				m.promptQueueDrafts = make(map[string]queuedPromptDraft)
			}
			m.promptQueueDrafts[msg.submissionID] = *msg.queuedDraft
		}
		m.invalidateBusyCaches()
		m.invalidatePromptQueue()
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.ensureTaskStatusRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case memReleaseMsg:
		if cmd := m.releaseMemory(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case nestedHistoryMsg:
		if cmd := m.acceptNestedHistory(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case loadSessionMsg:
		if msg.source == nil || msg.source != m.com.Workspace || msg.workspaceID != m.com.Workspace.AuthenticationWorkspaceID() || msg.generation != m.sessionLoadGeneration {
			break
		}
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		if msg.session == nil {
			break
		}
		if m.forceCompactMode {
			m.isCompact = true
		}
		m.setState(uiChat, m.focus)
		m.session = msg.session
		m.setEditorPrompt(m.yoloModeCached())
		m.sidebarOffset = 0
		m.sessionFilesFetchGen++
		m.sessionFiles = msg.files
		// Session switch: the memoized busy state and queued prompts
		// belong to the previous session. Drop them and re-fetch
		// off-thread so the queue pill and esc behavior track the new
		// session instead of a stale one.
		m.invalidateBusyCaches()
		m.invalidatePromptQueue()
		m.unfocusedError = false
		m.promptQueue = 0
		m.promptQueueItems = nil
		m.promptQueueDrafts = nil
		m.promptQueueCheckedAt = time.Time{}
		if cmd := m.dispatchBusyRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.ensureTaskStatusRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		cmds = append(cmds, m.startLSPs(msg.lspFilePaths()))
		cmds = append(cmds, m.reportCurrentSession(m.session.ID))
		cmds = append(cmds, m.scheduleMemRelease())
		msgs := msg.messages
		if cmd := m.installSessionMessages(msgs, msg.previews); cmd != nil {
			cmds = append(cmds, cmd)
		}
		restoreModel := m.restoreModelFromSession(msgs)
		initialPrompt := m.sendInitialPrompt()
		switch {
		case restoreModel != nil && initialPrompt != nil:
			cmds = append(cmds, tuiloop.Sequence(restoreModel, initialPrompt))
		case restoreModel != nil:
			cmds = append(cmds, restoreModel)
		case initialPrompt != nil:
			cmds = append(cmds, initialPrompt)
		}
		if cmd := m.autoExpandPillsIfReasonable(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		// If a bang command was issued before the session finished
		// loading, start it now that the chat list is stable.
		if m.pendingBangCommand != "" {
			cmds = append(cmds, m.runShellCommandInternal(m.pendingBangCommand, true))
			m.pendingBangCommand = ""
		}
		if hasInProgressTodo(m.session.Todos) {
			// only start spinner if there is an in-progress todo
			if m.isAgentBusy() {
				m.todoIsSpinning = true
				cmds = append(cmds, m.todoSpinner.Tick)
			}
			m.updateLayoutAndSize()
		}
		// Reload prompt history for the new session.
		m.historyReset()
		cmds = append(cmds, m.loadPromptHistory())
		m.updateLayoutAndSize()

	case sessionFilesUpdatesMsg:
		if msg.source == nil || msg.source != m.com.Workspace || msg.workspaceID != m.com.Workspace.AuthenticationWorkspaceID() || m.session == nil || msg.sessionID != m.session.ID || msg.generation != m.sessionFilesFetchGen {
			break
		}
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		m.sessionFiles = msg.sessionFiles
		if m.sidebarContent != "" {
			m.updateSidebarScrollState()
		}
		var paths []string
		for _, f := range msg.sessionFiles {
			paths = append(paths, f.LatestVersion.Path)
		}
		cmds = append(cmds, m.startLSPs(paths))

	case sendMessageMsg:
		cmds = append(cmds, m.sendMessage(msg.Content, msg.Attachments...))

	case userCommandsLoadedMsg:
		m.customCommands = msg.Commands
		dia := m.dialog.Dialog(dialog.CommandsID)
		if dia == nil {
			break
		}

		commands, ok := dia.(*dialog.Commands)
		if ok {
			commands.SetCustomCommands(m.customCommands)
		}

	case mcpStateChangedMsg:
		m.mcpStates = msg.states
		// Auto-open the MCP auth dialog if any servers need authentication.
		if cmd := m.openMCPAuthDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case mcpPromptsLoadedMsg:
		m.mcpPrompts = msg.Prompts
		dia := m.dialog.Dialog(dialog.CommandsID)
		if dia == nil {
			break
		}

		commands, ok := dia.(*dialog.Commands)
		if ok {
			commands.SetMCPPrompts(m.mcpPrompts)
		}

	case promptHistoryLoadedMsg:
		sessionID := ""
		if m.session != nil {
			sessionID = m.session.ID
		}
		if msg.source == nil || msg.source != m.com.Workspace || msg.workspaceID != m.com.Workspace.AuthenticationWorkspaceID() || msg.sessionID != sessionID || msg.generation != m.promptHistoryGeneration {
			break
		}
		m.promptHistory.messages = msg.messages
		m.promptHistory.index = -1
		m.promptHistory.draft = ""

	case tasksAvailabilityMsg:
		if msg.request != m.taskPanelOpenRequest || !m.taskPanelOpenPending {
			break
		}
		m.taskPanelOpenPending = false
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
		} else if msg.available && !m.dialog.HasDialogs() {
			if m.completionsOpen {
				m.closeCompletions()
			}
			cmds = append(cmds, m.openTasksDialog())
		}

	case closeDialogMsg:
		m.dialog.CloseFrontDialog()

	case pubsub.Event[managedtask.Notification]:
		if m.session == nil || msg.Payload.ParentSessionID != m.session.ID {
			break
		}
		message := msg.Payload.Summary
		if msg.Payload.OutputRef != "" {
			message += "\nOutput: " + msg.Payload.OutputRef
		}
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Background task finished",
			Message: message,
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case pubsub.Event[session.Session]:
		if msg.Type == pubsub.DeletedEvent {
			if m.session != nil && m.session.ID == msg.Payload.ID {
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			break
		}
		if m.session != nil && msg.Payload.ID == m.session.ID {
			prevHasInProgress := hasInProgressTodo(m.session.Todos)
			prevPillsHeight := m.pillsAreaHeight()
			prevMode := m.session.Mode
			m.session = &msg.Payload
			if prevMode != m.session.Mode {
				m.setEditorPrompt(m.yoloModeCached())
			}
			if !prevHasInProgress && hasInProgressTodo(m.session.Todos) {
				m.todoIsSpinning = true
				cmds = append(cmds, m.todoSpinner.Tick)
			}
			// The pills panel reserves vertical space that the chat area
			// must yield. Recompute the layout whenever that footprint
			// changes (todos appearing, the list growing, etc.) so the
			// box renders on first paint rather than waiting for a toggle.
			// When the footprint is unchanged we still re-render the pill
			// content so status changes (e.g. the in-progress spinner)
			// show up.
			if m.pillsAreaHeight() != prevPillsHeight {
				m.updateLayoutAndSize()
			} else {
				m.renderPills()
			}
			m.autoExpandPillsIfReasonable()
		}
	case pubsub.Event[message.Message]:
		// Check if this is a child session message for an agent tool.
		if m.session == nil {
			break
		}
		m.recordMessageError(&msg.Payload)
		if msg.Payload.SessionID != m.session.ID {
			// This might be a child session message from an agent tool.
			if cmd := m.handleChildSessionMessage(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			break
		}
		switch msg.Type {
		case pubsub.CreatedEvent:
			if msg.Payload.Role == message.User {
				m.sessionFilesFetchGen++
				m.sessionFiles = nil
				if m.sidebarContent != "" {
					m.updateSidebarScrollState()
				}
			}
			cmds = append(cmds, m.appendSessionMessage(msg.Payload))
			// A new message is a run boundary — a user prompt starting
			// a turn or the agent replying/dequeueing. Drop the
			// memoized busy state and re-fetch it and the queue
			// off-thread. Per-chunk UpdatedEvents deliberately do NOT
			// trigger this: during streaming that would put workspace
			// probes on every token.
			m.invalidateBusyCaches()
			m.invalidatePromptQueue()
			if cmd := m.dispatchBusyRefresh(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		case pubsub.UpdatedEvent:
			cmds = append(cmds, m.updateSessionMessage(msg.Payload))
			if msg.Payload.IsFinished() {
				cmds = append(cmds, scheduleActivityRefresh(activityRefreshDelay))
			}
		case pubsub.DeletedEvent:
			m.chat.RemoveMessage(msg.Payload.ID)
		}
		// start the spinner if there is a new message
		if hasInProgressTodo(m.session.Todos) && m.isAgentBusy() && !m.todoIsSpinning {
			m.todoIsSpinning = true
			cmds = append(cmds, m.todoSpinner.Tick)
		}
		// stop the spinner if the agent is not busy anymore
		if m.todoIsSpinning && !m.isAgentBusy() {
			m.todoIsSpinning = false
		}
		// there is a number of things that could change the pills here so we want to re-render
		m.renderPills()
	case pubsub.Event[history.File]:
		cmds = append(cmds, m.handleFileEvent(msg.Payload))
	case pubsub.Event[app.LSPEvent]:
		// Refresh the memoized LSP state off-thread: LSPGetStates is a
		// synchronous HTTP round-trip in client/server mode and diagnostics
		// events can arrive per edited file.
		if cmd := m.requestLSPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[workspace.LSPEvent]:
		if cmd := m.requestLSPRefresh(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[skills.Event]:
		m.skillStates = msg.Payload.States
	case pubsub.Event[mcp.Event]:
		switch msg.Payload.Type {
		case mcp.EventStateChanged:
			return m, tuiloop.Batch(
				m.handleStateChanged(),
				m.loadMCPrompts,
			)
		case mcp.EventPromptsListChanged:
			return m, handleMCPPromptsEvent(m.com.Workspace, msg.Payload.Name)
		case mcp.EventToolsListChanged:
			return m, handleMCPToolsEvent(m.com.Workspace, msg.Payload.Name)
		case mcp.EventResourcesListChanged:
			return m, handleMCPResourcesEvent(m.com.Workspace, msg.Payload.Name)
		}
	case pubsub.Event[permission.PermissionRequest]:
		if cmd := m.openPermissionsDialog(msg.Payload); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Crux is waiting...",
			Message: fmt.Sprintf("Permission required to execute \"%s\"", msg.Payload.ToolName),
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[permission.PermissionNotification]:
		m.handlePermissionNotification(msg.Payload)
	case pubsub.Event[question.Request]:
		m.openBatchFormDialog(msg.Payload)
		if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.sendNotification(notification.Notification{
			Title:   "Crux is waiting...",
			Message: fmt.Sprintf("%d questions need your input", len(msg.Payload.Questions)),
		}); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case pubsub.Event[question.Notification]:
		m.handleQuestionNotification(msg.Payload)
	case rewindEscTimerExpiredMsg:
		m.escForRewind = false
	case promptSuggestionTickMsg:
		if msg.gen != m.promptSuggestionGen {
			m.promptSuggestionPending = false
			break
		}
		if !m.canShowPromptSuggestion() {
			m.promptSuggestionPending = false
			break
		}
		gen := msg.gen
		sessionID := m.session.ID
		if m.promptSuggestionCancel != nil {
			m.promptSuggestionCancel()
		}
		suggestionCtx, cancel := context.WithCancel(context.Background())
		m.promptSuggestionCancel = cancel
		cmds = append(cmds, func() tuiloop.Msg {
			defer cancel()
			text, err := m.com.Workspace.AgentSuggestPrompt(suggestionCtx, sessionID)
			if err != nil {
				slog.Info("Prompt suggestion failed", "error", err)
				text = ""
			}
			slog.Info("Prompt suggestion fetched", "text", text)
			return promptSuggestionMsg{gen: gen, text: text}
		})
	case promptSuggestionMsg:
		m.promptSuggestionPending = false
		if msg.gen != m.promptSuggestionGen {
			break
		}
		m.promptSuggestionDone = true
		slog.Info("Prompt suggestion received",
			"text", msg.text,
			"canShow", m.canShowPromptSuggestion(),
			"state", m.state,
			"focus", m.focus,
			"textareaEmpty", m.textarea.Value() == "",
			"bangMode", m.bangMode,
			"completionsOpen", m.completionsOpen,
			"hasDialogs", m.dialog.HasDialogs(),
			"agentReady", m.agentReady,
			"agentBusy", m.isAgentBusy(),
			"yolo", m.yoloModeCached(),
		)
		if m.canShowPromptSuggestion() {
			m.promptSuggestion = msg.text
		}
	case tuiloop.TerminalVersionMsg:
		if !m.sendProgressBar {
			m.sendProgressBar = common.SupportsProgressBar(m.caps.Env, msg.Name)
		}
		return m, nil
	case tuiloop.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if popup, ok := m.dialog.Dialog(dialog.UpdateID).(*dialog.UpdateDialog); ok {
			cmds = append(cmds, popup.RenderNotes(msg.Width))
		}
		// Suppress the chat's full-height scan during the resize so a drag
		// only reflows visible items; it settles (and recomputes) shortly
		// after the last resize event.
		if m.state == uiChat {
			cmds = append(cmds, m.chat.BeginResize())
		}
		m.updateLayoutAndSize()
		if front := m.dialog.DialogLast(); front != nil && front.ID() == dialog.InstructionsPreviewID {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if m.state == uiChat && m.chat.Follow() {
			if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	case tuiloop.KeyboardEnhancementsMsg:
		m.keyenh = msg
		if msg.SupportsKeyDisambiguation() {
			m.keyMap.Models.SetHelp("ctrl+m", "models")
			m.keyMap.Editor.Newline.SetHelp("shift+enter", "newline")
		}
	case copyChatHighlightMsg:
		cmds = append(cmds, m.copyChatHighlight())
	case chatHighlightCopiedMsg:
		m.chat.ClearMouse()
	case DelayedClickMsg:
		// Handle delayed single-click action (e.g., expansion), falling back to
		// clicking an OSC 8 http(s) hyperlink cell under the click coordinate.
		if m.chat.HandleDelayedClick(msg) {
			if cmd := m.syncNestedHistory(m.chat.list.SelectedItem()); cmd != nil {
				cmds = append(cmds, cmd)
			}
		} else if !m.chat.HasHighlight() {
			if urlStr := m.hyperlinkAt(m.lastScreenClickX, m.lastScreenClickY); urlStr != "" {
				if cmd := m.openLinkURL(urlStr); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
	case tuiloop.MouseClickMsg:
		m.lastScreenClickX = msg.X
		m.lastScreenClickY = msg.Y
		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tuiloop.Batch(cmds...)
		}
		if cmd, handled := m.handleInitializeClick(msg); handled {
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tuiloop.Batch(cmds...)
		}

		// Route clicks to inline editors that support mouse interaction.
		if m.activeInline != nil {
			if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
				if done, handled := clickable.HandleMouseClick(msg.X, msg.Y); handled {
					if done {
						m.activeInline = nil
						m.textarea.Focus()
						m.updateLayoutAndSize()
					}
					return m, tuiloop.Batch(cmds...)
				}
			}
		}

		if m.handleSidebarLogoClick(msg) {
			return m, tuiloop.Batch(cmds...)
		}
		if m.handleSidebarFilesClick(msg) || m.handleSidebarSectionClick(msg) {
			m.updateSidebarScrollState()
			return m, tuiloop.Batch(cmds...)
		}
		if handled, cmd := m.handleSidebarFileRowClick(msg); handled {
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			return m, tuiloop.Batch(cmds...)
		}

		if cmd := m.handleClickFocus(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}

		// Check if the click landed on an attachment's remove button.
		// The attachment chips are rendered on the first row of the
		// editor layout area, above the textarea.
		if m.activeInline == nil && msg.Button == termbuf.MouseLeft && len(m.attachments.List()) > 0 && msg.Y == m.layout.editor.Min.Y {
			relX := msg.X - m.layout.editor.Min.X - 1
			if m.attachments.HandleClick(relX) {
				return m, tuiloop.Batch(cmds...)
			}
		}

		switch m.state {
		case uiChat:
			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			if !image.Pt(msg.X, msg.Y).In(m.layout.sidebar) {
				if handled, cmd := m.chat.HandleMouseDown(x, y); handled {
					m.lastClickTime = time.Now()
					if cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			}
		}

	case tuiloop.MouseMotionMsg:
		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			m.hoverX, m.hoverY = msg.X, msg.Y
			m.dialog.Update(msg)
			return m, tuiloop.Batch(cmds...)
		}
		if m.handleInitializeHover(msg) {
			m.hoverX, m.hoverY = msg.X, msg.Y
			return m, tuiloop.Batch(cmds...)
		}

		// Track hover position for inline editors and OSC 22 pointer shapes.
		if m.hoverX != msg.X || m.hoverY != msg.Y {
			m.hoverX = msg.X
			m.hoverY = msg.Y
			if m.activeInline != nil {
				if clickable, ok := m.activeInline.(dialog.MouseClickableEditor); ok {
					clickable.SetHover(msg.X, msg.Y)
				}
			}
		}
		if msg.Button == termbuf.MouseNone {
			// Hover needs no editor update or chat drag/edge scrolling.
			return m, tuiloop.Batch(cmds...)
		}

		switch m.state {
		case uiChat:
			// Skip chat edge-scrolling when an inline editor is
			// active to prevent accidental scrolling while hovering
			// over question forms or other inline components.
			if m.activeInline != nil && m.focus == uiFocusEditor {
				break
			}
			if msg.Y <= 0 {
				if cmd := m.chat.ScrollByAndAnimate(-1); cmd != nil {
					cmds = append(cmds, cmd)
				}
				if !m.chat.SelectedItemInView() {
					m.chat.SelectPrev()
					if cmd := m.chat.ScrollToSelectedAndAnimate(); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			} else if msg.Y >= m.chat.Height()-1 {
				if cmd := m.chat.ScrollByAndAnimate(1); cmd != nil {
					cmds = append(cmds, cmd)
				}
				if !m.chat.SelectedItemInView() {
					m.chat.SelectNext()
					if cmd := m.chat.ScrollToSelectedAndAnimate(); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			}

			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			m.chat.HandleMouseDrag(x, y)
		}

	case tuiloop.MouseReleaseMsg:
		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			m.dialog.Update(msg)
			return m, tuiloop.Batch(cmds...)
		}

		switch m.state {
		case uiChat:
			x, y := msg.X, msg.Y
			// Adjust for chat area position
			x -= m.layout.main.Min.X
			y -= m.layout.main.Min.Y
			if m.chat.HandleMouseUp(x, y) && m.chat.HasHighlight() {
				cmds = append(cmds, tuiloop.Tick(doubleClickThreshold, func(t time.Time) tuiloop.Msg {
					if time.Since(m.lastClickTime) >= doubleClickThreshold {
						return copyChatHighlightMsg{}
					}
					return nil
				}))
			}
		}
	case common.CoalescedWheelMsg:
		// Pass mouse events to dialogs first if any are open.
		if m.dialog.HasDialogs() {
			m.dialog.Update(msg)
			return m, tuiloop.Batch(cmds...)
		}

		// Route wheel events to active inline editor only when the
		// mouse is over the editor area, so scrolling over the chat
		// still scrolls the chat.
		if m.activeInline != nil && image.Pt(msg.Mouse.X, msg.Mouse.Y).In(m.layout.editor) {
			if we, ok := m.activeInline.(common.WheelScrollable); ok {
				we.HandleWheel(msg.DeltaX, msg.DeltaY)
				return m, tuiloop.Batch(cmds...)
			}
		}

		// Otherwise handle mouse wheel for chat. Use the coalesced delta
		// directly as the line count. Terminals like Ghostty send DeltaY=3
		// per physical wheel tick (matching their native scrollback), while
		// others send DeltaY=1.
		switch m.state {
		case uiChat:
			// When sidebar is focused, route wheel events to sidebar scrolling.
			if m.focus == uiFocusSidebar {
				lines := int(msg.DeltaY)
				if lines != 0 {
					m.sidebarOffset = max(0, min(m.sidebarOffset+lines, m.sidebarMaxOffsetVal))
					m.sidebarScrollbarSeq++
					m.sidebarScrollbarVisible = true
					cmds = append(cmds, sidebarScrollbarHideCmd(m.sidebarScrollbarSeq))
				}
				break
			}
			if msg.DeltaX != 0 {
				m.chat.ScrollSelectedShellHorizontal(int(msg.DeltaX))
			}
			lines := int(msg.DeltaY)
			if lines == 0 {
				break
			}
			if cmd := m.chat.ScrollByAndAnimate(lines); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if !m.chat.SelectedItemInView() {
				if lines < 0 {
					m.chat.SelectPrev()
				} else if m.chat.AtBottom() {
					m.chat.SelectLast()
				} else {
					m.chat.SelectNext()
				}
				if cmd := m.chat.ScrollToSelectedAndAnimate(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
	case previewReadMsg:
		cmds = append(cmds, m.acceptPreviewRead(msg))
	case previewFinishedMsg:
		m.previewReads--
	case resetPreviewCacheMsg:
		fimage.ResetCache()
		clear(m.previews.visible)
	case fimage.TransmittedMsg:
		if m.state == uiChat {
			if id, ok := strings.CutPrefix(msg.ID, "tool:"); ok {
				if item := m.chat.MessageItem(id); item != nil {
					chat.ClearItemCaches([]chat.MessageItem{item})
				}
			} else {
				m.chat.InvalidateRenderCaches()
			}
		}
	case branchSessionMsg:
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
		} else {
			m.parentSessionStack = nil
			m.clearChatSearch()
			cmds = append(cmds, m.loadSession(msg.session.ID), util.ReportInfo("Branched session from selected turn"))
		}
	case anim.StepMsg:
		if cmd := m.animationClock.Add(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case anim.FrameMsg:
		if m.state == uiChat {
			if cmd := m.animationClock.Advance(msg, m.chat.Animate); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if m.chat.Follow() {
				if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		} else {
			if cmd := m.animationClock.Next(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	case scrollbarHideMsg:
		if m.state == uiChat {
			m.chat.HideScrollbar(msg.seq)
		}
	case transcriptBatch:
		if cmd := m.acceptTranscriptBatch(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case chatWarmMsg:
		// A resize has settled; warm the message cache one batch at a time
		// so the scrollbar recompute never blocks the UI thread.
		if m.state == uiChat {
			cmd, done := m.chat.WarmStep(msg.seq)
			if cmd != nil {
				cmds = append(cmds, cmd)
			} else if done {
				// Heights are cached now, so the final layout pass (scrollbar
				// reservation) is cheap.
				m.updateLayoutAndSize()
			}
		}
	case sidebarScrollbarHideMsg:
		if msg.seq == m.sidebarScrollbarSeq && m.focus != uiFocusSidebar {
			m.sidebarScrollbarVisible = false
		}
	case spinner.TickMsg:
		if m.dialog.HasDialogs() {
			// route to dialog
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if m.state == uiChat && m.hasSession() && hasInProgressTodo(m.session.Todos) && m.todoIsSpinning {
			var cmd tuiloop.Cmd
			m.todoSpinner, cmd = m.todoSpinner.Update(msg)
			if cmd != nil {
				m.renderPills()
				cmds = append(cmds, cmd)
			}
		}

	case tuiloop.KeyPressMsg:
		if cmd := m.handleKeyPressMsg(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case tuiloop.PasteMsg:
		// OAuth submissions retain the exact source bytes for owner validation.
		// Deliver them before inline editors or prompt line-ending normalization.
		if _, ok := m.dialog.DialogLast().(*dialog.OAuthLogin); ok {
			cmds = append(cmds, m.handleDialogMsg(msg))
			return m, tuiloop.Batch(cmds...)
		}
		if m.activeInline != nil && m.focus == uiFocusEditor {
			if p, ok := m.activeInline.(dialog.PasteableEditor); ok {
				if cmd := p.HandlePaste(msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return m, tuiloop.Batch(cmds...)
			}
		}
		if cmd := m.handlePasteMsg(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case openEditorMsg:
		prevHeight := m.textarea.Height()
		m.textarea.SetValue(msg.Text)
		m.textarea.MoveToEnd()
		m.syncBangModeFromTextarea()
		cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))
	case shellStreamMsg:
		if item := m.chat.MessageItem(msg.PendingID); item != nil {
			if shellItem, ok := item.(*chat.ShellItem); ok {
				shellItem.AppendOutput(msg.Chunk)
				if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
		// Continue draining the stream channel.
		if msg.streamCh != nil {
			ch := msg.streamCh
			pid := msg.PendingID
			cmds = append(cmds, func() tuiloop.Msg {
				chunk, ok := <-ch
				if !ok {
					return nil
				}
				return shellStreamMsg{PendingID: pid, Chunk: chunk, streamCh: ch}
			})
		}
	case shellResultMsg:
		// Clear the bang cancel func — command is done.
		if m.bangCancel != nil {
			m.bangCancel()
			m.bangCancel = nil
		}
		// Complete the pending shell item if it exists, otherwise create a new one.
		completed := false
		if msg.PendingID != "" {
			if item := m.chat.MessageItem(msg.PendingID); item != nil {
				if shellItem, ok := item.(*chat.ShellItem); ok {
					shellItem.Complete(msg.Output, msg.ExitCode)
					if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
						cmds = append(cmds, cmd)
					}
					completed = true
				}
			}
		}
		if !completed {
			item := chat.NewShellItem(m.com.Styles, msg.Command, msg.Output, msg.ExitCode)
			m.chat.AppendMessages(item)
			if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		cmds = append(cmds, m.loadPromptHistory())
	case usageUpdatedMsg:
		if msg.gen == m.usageFetchGen {
			m.providerUsage = msg.usage
			m.updateSidebarScrollState()
		}
	case tmuxAttachPreparedMsg:
		if msg.err != nil {
			cmds = append(cmds, util.ReportError(msg.err))
			break
		}
		command, err := msg.lease.AttachCommand()
		if err != nil {
			restoreErr := msg.lease.Restore(context.Background())
			cmds = append(cmds, util.ReportError(errors.Join(err, restoreErr)))
			break
		}
		cmds = append(cmds, tuiloop.ExecProcess(command, func(attachErr error) tuiloop.Msg {
			restoreErr := msg.lease.Restore(context.Background())
			if err := errors.Join(attachErr, restoreErr); err != nil {
				return util.ReportError(err)()
			}
			return util.NewInfoMsg("Returned to Crux")
		}))
	case util.InfoMsg:
		if msg.Type == util.InfoTypeError {
			slog.Error("Error reported", "error", msg.Msg)
		}
		m.status.SetInfoMsg(msg)
		ttl := msg.TTL
		if ttl <= 0 {
			ttl = DefaultStatusTTL
		}
		cmds = append(cmds, clearInfoMsgCmd(ttl))
	case workspace.ConnectionEvent:
		cmds = append(cmds, m.handleConnectionEvent(msg)...)
	case workspace.PresenceEvent:
		if msg.Source != nil && msg.Source == m.com.Workspace && msg.WorkspaceID != "" && msg.WorkspaceID == m.com.Workspace.AuthenticationWorkspaceID() {
			if !m.isCompact && m.layout.sidebar.Dx() >= 3 && m.layout.sidebar.Dy() >= 3 {
				m.updateSidebarScrollState()
			}
		}
	case util.ClearStatusMsg:
		m.status.ClearInfoMsg()
	case completions.CompletionItemsLoadedMsg:
		if msg.Scope != m.com.Workspace {
			break
		}
		if msg.Error != nil {
			cmds = append(cmds, util.ReportError(msg.Error))
		}
		if m.completionsOpen {
			m.completions.SetItems(msg.Files, msg.Resources)
		}
	case termbuf.KittyGraphicsEvent:
		if !bytes.HasPrefix(msg.Payload, []byte("OK")) {
			slog.Warn("Unexpected Kitty graphics response",
				"response", string(msg.Payload),
				"options", msg.Options)
		}
	case dialog.ActionProviderStudioReloaded:
		if cmd := m.handleDialogAction(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionMCPAuthStarted:
		cmds = append(cmds, m.authenticateMCP(msg.Ctx, msg.Name))
	case dialog.ActionMCPAuthComplete, dialog.ActionMCPAuthErrored:
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	case dialog.ActionPreviewInstructions, dialog.ActionInstructionsChanged,
		dialog.ActionInstructionMutationCompleted, dialog.ActionInstructionEditorPrepared, dialog.ActionInstructionEditorExited,
		dialog.ActionInstructionControlsLoaded:
		cmds = append(cmds, m.handleDialogAction(msg))
	default:
		if m.dialog.HasDialogs() {
			if cmd := m.handleDialogMsg(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	// This logic gets triggered on any message type, but should it?
	switch m.focus {
	case uiFocusMain:
	case uiFocusEditor:
		// Textarea placeholder logic
		showSuggestion := m.promptSuggestion != "" && m.canShowPromptSuggestion()
		switch {
		case m.bangMode:
			m.textarea.Placeholder = "Run a shell command"
		case m.isAgentBusy():
			m.textarea.Placeholder = m.workingPlaceholder
		case showSuggestion:
			// The predicted next message wins over the idle/yolo
			// placeholders: it is actionable (tab accepts it).
			//
			// Kept to a single line: the textarea only applies the
			// dim placeholder style to the first wrapped line, so a
			// multi-line suggestion would render the remainder as
			// normal text and look like real input.
			m.textarea.Placeholder = m.suggestionPlaceholder()
		case m.yoloModeCached():
			m.textarea.Placeholder = "Yolo mode!"
		default:
			m.textarea.Placeholder = m.readyPlaceholder
		}
		// Schedule a prompt suggestion fetch when the editor sits empty
		// with an idle agent and no suggestion yet.
		if m.promptSuggestion == "" && !m.promptSuggestionPending && !m.promptSuggestionDone && m.canShowPromptSuggestion() && m.chat != nil && m.chat.Len() > 0 {
			m.promptSuggestionPending = true
			m.promptSuggestionGen++
			cmds = append(cmds, promptSuggestionTickCmd(m.promptSuggestionGen))
		}
		// Invalidate a shown suggestion once it no longer applies, and
		// reset fetch state whenever the agent runs so the next idle
		// state gets a fresh prediction.
		if (m.promptSuggestion != "" || m.promptSuggestionDone) && (m.isAgentBusy() || m.promptSuggestion != "" && !m.canShowPromptSuggestion()) {
			m.invalidatePromptSuggestion()
		}
	}

	// TTL backstop: schedule an off-thread re-probe for any memoized
	// workspace state that has gone stale. Never does IO on this
	// goroutine.
	cmds = append(cmds, m.staleWorkspaceRefreshCmds()...)

	// at this point this can only handle [message.Attachment] message, and we
	// should return all cmds anyway.
	_ = m.attachments.Update(msg)
	return m, tuiloop.Batch(cmds...)
}

// setSessionMessages sets the messages for the current session in the chat
func (m *UI) setSessionMessages(msgs []message.Message) tuiloop.Cmd {
	return m.installSessionMessages(msgs, nil)
}

func (m *UI) installSessionMessages(msgs []message.Message, stored map[string]storedPreview) tuiloop.Cmd {
	m.cancelNestedLoads()
	m.previews = chatPreviews{stored: stored}
	var cmds []tuiloop.Cmd
	// Build tool result map to link tool calls with their results
	msgPtrs := make([]*message.Message, len(msgs))
	for i := range msgs {
		msgPtrs[i] = &msgs[i]
	}
	toolResultMap := chat.BuildToolResultMap(msgPtrs)
	if len(msgPtrs) > 0 {
		m.lastUserMessageTime = msgPtrs[0].CreatedAt
	}

	// Add messages to chat with linked tool results
	items := make([]chat.MessageItem, 0, len(msgs)*2)
	for _, source := range msgPtrs {
		if source.Role != message.User && source.Role != message.Assistant {
			continue // Tool results are attached to their calls above.
		}
		// A pointer into msgs would keep every row alive after individual
		// items are replaced. Give each item its own shallow message header.
		msg := *source
		if msg.Role == message.User {
			m.lastUserMessageTime = msg.CreatedAt
		} else {
			m.recordMessageError(&msg)
		}
		items = append(items, chat.ExtractMessageItems(m.com.Styles, &msg, toolResultMap, m.com.Workspace.WorkingDir())...)
		if msg.Role == message.Assistant && msg.FinishPart() != nil && msg.FinishPart().Reason == message.FinishReasonEndTurn {
			items = append(items, chat.NewAssistantInfoItem(m.com.Styles, &msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0)))
		}
	}

	items = chat.CompactActivityHistory(m.com.Styles, items, chat.ActivityHistoryLimit)

	// If the user switches between sessions while the agent is working we
	// want to make sure the animations are shown. Gate on the agent actually
	// being busy: a session that was killed mid-generation can persist an
	// assistant message with no Finish part, which still reports isSpinning()
	// even though nothing is running. Starting animations for it here would
	// leave a ghost "working" spinner (and a second one alongside any tool
	// spinner) after the session is reloaded.
	if m.isAgentBusy() {
		for _, item := range items {
			if animatable, ok := item.(chat.Animatable); ok {
				if cmd := animatable.StartAnimation(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
	}

	for _, item := range items {
		if tool, ok := item.(chat.ToolMessageItem); ok {
			m.registerPreview(tool)
		}
	}
	m.clearChatSearch()
	if cmd := m.chat.SetMessages(items...); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.chat.RestartPausedVisibleAnimations(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	m.chat.SelectLast()
	return tuiloop.Sequence(cmds...)
}

// handleConnectionEvent reports the health of the client-server link and,
// once it recovers, reloads the open session. A reload is always needed
// after a degraded episode: events published while the channel was down are
// gone, and if the workspace itself was re-created any run died with it.
func (m *UI) handleConnectionEvent(msg workspace.ConnectionEvent) []tuiloop.Cmd {
	if msg.Source == nil || msg.Source != m.com.Workspace || msg.WorkspaceID == "" || msg.WorkspaceID != m.com.Workspace.AuthenticationWorkspaceID() {
		return nil
	}
	info := util.InfoMsg{
		Type: util.InfoTypeWarn,
		Msg:  "Lost connection to the Crux server — reconnecting…",
		TTL:  30 * time.Second,
	}
	switch msg.State {
	case workspace.ConnectionDegraded:
		m.connectionDegraded = true
		if !m.isCompact && m.layout.sidebar.Dx() >= 3 && m.layout.sidebar.Dy() >= 3 {
			m.updateSidebarScrollState()
		}
		slog.Warn("Server connection degraded", "error", msg.Err, "stuck", msg.Stuck)
		if msg.Stuck {
			info.Type = util.InfoTypeError
			info.Msg = "Connection recovery has not completed. Check the saved connection and workspace authorization."
			info.TTL = time.Minute
		}
	case workspace.ConnectionRecovered:
		m.connectionDegraded = false
		if !m.isCompact && m.layout.sidebar.Dx() >= 3 && m.layout.sidebar.Dy() >= 3 {
			m.updateSidebarScrollState()
		}
		info = util.InfoMsg{
			Type: util.InfoTypeSuccess,
			Msg:  "Reattached to the existing workspace.",
			TTL:  DefaultStatusTTL,
		}
		if msg.Recreated {
			info.Msg = "New workspace runtime acknowledged after server-side loss."
			if m.session != nil {
				info.Msg += " Reloading the saved session…"
			}
		}
	}
	m.status.SetInfoMsg(info)
	cmds := []tuiloop.Cmd{clearInfoMsgCmd(info.TTL)}
	if msg.State == workspace.ConnectionRecovered && m.session != nil {
		cmds = append(cmds, m.loadSession(m.session.ID))
	}
	return cmds
}

// appendSessionMessage appends a new message to the current session in the chat
// if the message is a tool result it will update the corresponding tool call message
func (m *UI) appendSessionMessage(msg message.Message) tuiloop.Cmd {
	var cmds []tuiloop.Cmd

	existing := m.chat.MessageItem(msg.ID)
	if existing == nil && msg.Role == message.User && chat.IsTaskNotificationMessage(&msg) {
		existing = m.chat.MessageItem(msg.ID + ":task-notification")
	}
	if existing != nil {
		// message already exists, skip
		return nil
	}

	switch msg.Role {
	case message.User:
		// Shell commands are rendered live via shellResultMsg; skip
		// the persisted duplicate.
		hasShellCmd := false
		for _, part := range msg.Parts {
			if _, ok := part.(message.ShellCommand); ok {
				hasShellCmd = true
				break
			}
		}
		if hasShellCmd {
			return nil
		}
		m.lastUserMessageTime = msg.CreatedAt
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		for _, item := range items {
			if animatable, ok := item.(chat.Animatable); ok {
				if cmd := animatable.StartAnimation(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
		m.chat.AppendMessages(items...)
		if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case message.Assistant:
		items := chat.ExtractMessageItems(m.com.Styles, &msg, nil, m.com.Workspace.WorkingDir())
		for _, item := range items {
			if animatable, ok := item.(chat.Animatable); ok {
				if cmd := animatable.StartAnimation(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
		m.chat.AppendMessages(items...)
		if m.chat.Follow() {
			if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if msg.FinishPart() != nil && msg.FinishPart().Reason == message.FinishReasonEndTurn {
			infoItem := chat.NewAssistantInfoItem(m.com.Styles, &msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
			m.chat.AppendMessages(infoItem)
			if m.chat.Follow() {
				if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
	case message.Tool:
		for _, tr := range msg.ToolResults() {
			toolItem := m.chat.MessageItem(tr.ToolCallID)
			if toolItem == nil {
				// we should have an item!
				continue
			}
			if toolMsgItem, ok := toolItem.(chat.ToolMessageItem); ok {
				m.installToolResult(toolMsgItem, msg, tr)
				if m.chat.Follow() {
					if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			}
		}
	}
	return tuiloop.Sequence(cmds...)
}

func (m *UI) inlineImageEncoding() (fimage.Encoding, fimage.CellSize, bool) {
	enc := fimage.EncodingBlocks
	if m.caps.SupportsKittyUnicodePlaceholders() {
		enc = fimage.EncodingKitty
	}
	cw, ch := m.caps.CellSize()
	_, isTmux := m.caps.Env.LookupEnv("TMUX")
	return enc, fimage.CellSize{Width: cw, Height: ch}, isTmux
}

func (m *UI) inlineImageSizes() [2][2]int {
	chatWidth := m.layout.main.Dx()
	if chatWidth <= 0 {
		chatWidth = m.width
	}
	chatWidth = max(24, chatWidth)
	return chat.InlineImagePreviewSizes(m.com.Styles, chatWidth)
}

func (m *UI) preloadToolItemImages(toolMsgItem chat.ToolMessageItem, data string) tuiloop.Cmd {
	if toolMsgItem == nil {
		return nil
	}
	tr := toolMsgItem.Result()
	if tr == nil {
		return nil
	}
	tc := toolMsgItem.ToolCall()
	enc, cs, isTmux := m.inlineImageEncoding()
	sizes := m.inlineImageSizes()

	switch tc.Name {
	case agenttools.ViewToolName:
		if data != "" && strings.HasPrefix(tr.MIMEType, "image/") && tc.ID != "" {
			return fimage.TransmitPreviewBase64Cmd(enc, "tool:"+tc.ID, data, cs, isTmux, sizes[0], sizes[1])
		}
	case agenttools.ImagegenToolName:
		paths := chat.ImagegenPreviewPaths(tr.Content, tr.Metadata)
		if len(paths) == 0 {
			return nil
		}
		var cmds []tuiloop.Cmd
		for _, p := range paths {
			if cmd := fimage.TransmitPreviewFileCmd(enc, p, cs, isTmux, sizes[0], sizes[1]); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return tuiloop.Batch(cmds...)
	}
	return nil
}

func (m *UI) handleClickFocus(msg tuiloop.MouseClickMsg) (cmd tuiloop.Cmd) {
	switch {
	case m.state != uiChat:
		return nil
	case m.focus != uiFocusSidebar && image.Pt(msg.X, msg.Y).In(m.layout.sidebar) && m.sidebarScrollable:
		m.focus = uiFocusSidebar
		m.textarea.Blur()
		m.chat.Blur()
		return nil
	case m.focus != uiFocusEditor && image.Pt(msg.X, msg.Y).In(m.layout.editor):
		m.focus = uiFocusEditor
		if m.activeInline != nil {
			m.activeInline.SetFocused(true)
		} else {
			cmd = m.textarea.Focus()
		}
		m.sidebarScrollbarVisible = false
		m.chat.Blur()
	case m.focus != uiFocusMain && image.Pt(msg.X, msg.Y).In(m.layout.main):
		m.focus = uiFocusMain
		m.sidebarScrollbarVisible = false
		m.textarea.Blur()
		m.chat.Focus()
	}
	return cmd
}

// updateSessionMessage updates an existing message in the current session in
// the chat when an assistant message is updated it may include updated tool
// calls as well that is why we need to handle creating/updating each tool call
// message too.
func (m *UI) updateSessionMessage(msg message.Message) tuiloop.Cmd {
	var cmds []tuiloop.Cmd
	existingItem := m.chat.MessageItem(msg.ID)

	if existingItem != nil {
		if assistantItem, ok := existingItem.(*chat.AssistantMessageItem); ok {
			// SetMessage returns a StartAnimation Cmd when the message
			// transitions back to spinning (e.g. its streamed content was
			// reset for a retry). Propagate it so the spinner re-arms
			// instead of freezing.
			if cmd := assistantItem.SetMessage(&msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	shouldRenderAssistant := chat.ShouldRenderAssistantMessage(&msg)
	isEndTurn := msg.FinishPart() != nil && msg.FinishPart().Reason == message.FinishReasonEndTurn
	// If the message of the assistant does not have any response just tool
	// calls we need to remove it, but keep the info item for end-of-turn
	// renders so the footer (model/provider/duration) remains visible when,
	// for example, a hook halts the turn.
	if !shouldRenderAssistant && len(msg.ToolCalls()) > 0 && existingItem != nil {
		m.chat.RemoveMessage(msg.ID)
		if !isEndTurn {
			if infoItem := m.chat.MessageItem(chat.AssistantInfoID(msg.ID)); infoItem != nil {
				m.chat.RemoveMessage(chat.AssistantInfoID(msg.ID))
			}
		}
	}

	if isEndTurn {
		if infoItem := m.chat.MessageItem(chat.AssistantInfoID(msg.ID)); infoItem == nil {
			newInfoItem := chat.NewAssistantInfoItem(m.com.Styles, &msg, m.com.Config(), time.Unix(m.lastUserMessageTime, 0))
			m.chat.AppendMessages(newInfoItem)
		}
	}

	var items []chat.MessageItem
	for _, tc := range msg.ToolCalls() {
		existingToolItem := m.chat.MessageItem(tc.ID)
		if toolItem, ok := existingToolItem.(chat.ToolMessageItem); ok {
			existingToolCall := toolItem.ToolCall()
			// only update if finished state changed or input changed
			// to avoid clearing the cache
			if (tc.Finished && !existingToolCall.Finished) || tc.Input != existingToolCall.Input {
				toolItem.SetToolCall(tc)
			}
		}
		if existingToolItem == nil {
			items = append(items, chat.NewToolMessageItem(m.com.Styles, msg.ID, tc, nil, false, m.com.Workspace.WorkingDir()))
		}
	}

	for _, item := range items {
		if animatable, ok := item.(chat.Animatable); ok {
			if cmd := animatable.StartAnimation(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	m.chat.AppendMessages(items...)
	if m.chat.Follow() {
		if cmd := m.chat.ScrollToBottomAndSelectLast(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}

	return tuiloop.Sequence(cmds...)
}

// handleChildSessionMessage handles messages from child sessions (agent tools).
func (m *UI) handleChildSessionMessage(event pubsub.Event[message.Message]) tuiloop.Cmd {
	// Check if this is an agent tool session and parse it.
	childSessionID := event.Payload.SessionID
	_, toolCallID, ok := m.com.Workspace.ParseAgentToolSessionID(childSessionID)
	if !ok {
		return nil
	}

	parent, ok := m.chat.MessageItem(toolCallID).(nestedCard)
	if !ok || parent.ID() != toolCallID || !parent.IsExpanded() {
		return nil
	}
	if len(event.Payload.ToolCalls()) == 0 && len(event.Payload.ToolResults()) == 0 {
		return nil
	}
	if pending := m.nestedLoads[parent]; pending != nil {
		pending.updates = append(pending.updates, event.Payload)
		return nil
	}
	return m.updateNestedTools(parent, event.Payload)
}

func (m *UI) updateNestedTools(agentItem nestedCard, payload message.Message) tuiloop.Cmd {
	var cmds []tuiloop.Cmd
	toolCallID := agentItem.ID()
	// Get existing nested tools.
	nestedTools := agentItem.NestedTools()

	// Update or create nested tool calls.
	for _, tc := range payload.ToolCalls() {
		found := false
		for _, existingTool := range nestedTools {
			if existingTool.ToolCall().ID == tc.ID {
				existingTool.SetToolCall(tc)
				found = true
				break
			}
		}
		if !found {
			// Create a new nested tool item.
			nestedItem := chat.NewToolMessageItem(m.com.Styles, payload.ID, tc, nil, false, m.com.Workspace.WorkingDir())
			if simplifiable, ok := nestedItem.(chat.Compactable); ok {
				simplifiable.SetCompact(true)
			}
			if animatable, ok := nestedItem.(chat.Animatable); ok {
				if cmd := animatable.StartAnimation(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			nestedTools = append(nestedTools, nestedItem)
		}
	}

	// Update nested tool results.
	for _, tr := range payload.ToolResults() {
		tr.Data = ""
		for _, nestedTool := range nestedTools {
			if nestedTool.ToolCall().ID == tr.ToolCallID {
				nestedTool.SetResult(&tr)
				break
			}
		}
	}

	// Update the agent item with the new nested tools.
	agentItem.SetNestedTools(nestedTools)

	// Update the chat so it updates the index map for animations to work as expected
	m.chat.UpdateNestedToolIDs(toolCallID)

	if m.chat.Follow() {
		if cmd := m.chat.ScrollToBottomAndSelectLast(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}

	return tuiloop.Sequence(cmds...)
}

func (m *UI) handleDialogMsg(msg tuiloop.Msg) tuiloop.Cmd {
	action := m.dialog.Update(msg)
	if action == nil {
		return nil
	}
	return m.handleDialogAction(action)
}

// handleDialogAction processes a dialog action. It is called for
// actions returned by open dialogs and for actions dispatched directly
// (e.g. by the inline command completions).
func (m *UI) handleDialogAction(action dialog.Action) tuiloop.Cmd {
	var cmds []tuiloop.Cmd

	isOnboarding := m.state == uiOnboarding

	switch msg := action.(type) {
	// Generic dialog messages
	case dialog.ActionContinueProviderStartup:
		if !m.providerStartupPending {
			break
		}
		m.dialog.CloseFrontDialog()
		m.providerStartupPending = false
		if isOnboarding {
			cmds = append(cmds, m.openProvidersDialog())
		} else {
			cmds = append(cmds, m.continueStartup())
		}
	case dialog.ActionClose:
		if isOnboarding && m.dialog.ContainsDialog(dialog.ProviderStudioID) && m.dialog.DialogLast().ID() == dialog.ProviderStudioID && !msg.Dismiss {
			break
		}
		if isOnboarding && m.dialog.ContainsDialog(dialog.ModelsID) && !m.dialog.ContainsDialog(dialog.ProviderStudioID) && !msg.Dismiss {
			break
		}

		if m.dialog.ContainsDialog(dialog.FilePickerID) {
			defer fimage.ResetCache()
			clear(m.previews.visible)
		}

		m.dialog.CloseFrontDialog()
		m.pruneAuthenticationReads()
		m.pruneAPIKeySessions()
		cmds = append(cmds, m.pruneOAuthLogins())

		if isOnboarding && !msg.Dismiss && !m.dialog.HasDialogs() {
			if cmd := m.openProvidersDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}

		if m.focus == uiFocusEditor {
			cmds = append(cmds, m.textarea.Focus())
		}
	case dialog.ActionOAuthLoginResult:
		cmds = append(cmds, m.chooseOAuthLoginRecorded(msg))
	case dialog.ActionOAuthLoginSelect:
		cmds = append(cmds, m.beginOAuthLogin(msg.Dialog, msg.Owner))
	case dialog.ActionOAuthLoginSubmit:
		cmds = append(cmds, m.submitOAuthLogin(msg.Dialog))
	case dialog.ActionOAuthLoginRetry:
		cmds = append(cmds, m.retryOAuthLogin(msg.Dialog))
	case dialog.ActionOAuthLoginReload:
		cmds = append(cmds, m.reloadOAuthLogin(msg.Dialog))
	case dialog.ActionOAuthLoginRecover:
		cmds = append(cmds, m.recoverOAuthLogin(msg))
	case dialog.ActionOAuthLoginReview:
		cmds = append(cmds, m.openOAuthLoginReconciliation(msg))
	case dialog.ActionOAuthLoginOpen:
		if op := m.oauthLogins[m.com.Workspace]; op != nil && op.dialog == msg.Dialog && m.oauthDialogOpen(msg.Dialog) {
			cmds = append(cmds, m.openOAuthBrowser(op))
		}
	case dialog.ActionAPIKeyCheck:
		cmds = append(cmds, m.beginAPIKeyCheck(msg.Dialog))
	case dialog.ActionAPIKeySelectCredential:
		cmds = append(cmds, m.selectAPIKeyCredential(msg))
	case dialog.ActionAPIKeySave:
		cmds = append(cmds, m.beginAPIKeySave(msg.Dialog))
	case dialog.ActionAPIKeyRetry:
		cmds = append(cmds, m.retryAPIKeyOperation(msg.Dialog))
	case dialog.ActionAPIKeyReload:
		cmds = append(cmds, m.reloadAPIKeyInput(msg.Dialog))
	case dialog.ActionAPIKeyRecover:
		cmds = append(cmds, m.recoverAPIKeyOperation(msg))
	case dialog.ActionCmd:
		if msg.Cmd != nil {
			cmds = append(cmds, msg.Cmd)
		}
	case dialog.ActionAgentDefinitionCreated:
		m.dialog.CloseDialog(dialog.AgentDefinitionsID)
		info := util.InfoMsg{
			Type: util.InfoTypeSuccess,
			Msg:  "Created agent definition: " + msg.Path,
			TTL:  DefaultStatusTTL,
		}
		if msg.RefreshErr != nil {
			info.Type = util.InfoTypeWarn
			info.Msg += " (agent refresh failed: " + msg.RefreshErr.Error() + ")"
		}
		cmds = append(cmds, util.CmdHandler(info))

	case dialog.ActionOpenTranscriptSearch:
		m.dialog.CloseDialog(dialog.CommandsID)
		if cmd := m.openChatSearchFromEditor(msg.Query); cmd != nil {
			cmds = append(cmds, cmd)
		}

	case dialog.ActionOpenProviderStudio:
		m.dialog.CloseDialog(dialog.CommandsID)
		if cmd := m.openProvidersDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionUpdate:
		m.dialog.CloseDialog(dialog.CommandsID)
		m.dialog.CloseDialog(dialog.UpdateID)
		if updates := selfupdate.Native; updates != nil {
			cmds = append(cmds, func() tuiloop.Msg {
				if msg.Ignore {
					if err := updates.Ignore(msg.Selected.Tag); err != nil {
						return util.ReportError(err)()
					}
					return util.ReportInfo("Skipping Crux " + msg.Selected.Tag + " until the next release")()
				}
				result, err := updates.RunWithNotes(context.Background(), false, msg.Check, msg.Selected)
				if err != nil {
					return util.ReportError(err)()
				}
				if msg.Selected.Tag != "" {
					return util.ReportInfo(result.Message)()
				}
				return result
			})
		}
	case dialog.ActionOpenSettings:
		m.dialog.CloseDialog(dialog.CommandsID)
		if cmd := m.openSettingsDialog(msg.Tab); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionOpenServerConnections:
		m.dialog.CloseDialog(dialog.CommandsID)
		if cmd := m.openServerConnectionsDialog(msg.Tab); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionSwitchWorkspaceTarget:
		if sc, ok := m.dialog.Dialog(dialog.ServerConnectionsID).(*dialog.ServerConnections); ok && sc != nil {
			sc.CloseResources()
		}
		m.requestedSwitch = &WorkspaceSwitchTarget{
			Mode:           msg.Mode,
			ConnectionName: msg.ConnectionName,
			WorkspaceID:    msg.WorkspaceID,
			Path:           msg.Path,
		}
		cmds = append(cmds, tuiloop.Quit)
	case dialog.ActionSettingsSection:
		if connections, ok := m.dialog.DialogLast().(*dialog.ServerConnections); ok {
			connections.CloseResources()
		}
		m.dialog.CloseFrontDialog()
		m.pruneAuthenticationReads()
		switch msg.Page.DialogID {
		case dialog.SettingsID:
			cmds = append(cmds, m.openSettingsDialog(msg.Page.Tab))
		case dialog.ServerConnectionsID:
			cmds = append(cmds, m.openServerConnectionsDialog(msg.Page.ServerTab))
		default:
			cmds = append(cmds, m.openDialog(msg.Page.DialogID))
		}
		m.dialog.FocusSettingsSidebar(msg.Sidebar)
	case dialog.ActionSettingsEditMemory:
		cmd, err := chat.BuildFileEditorCommand(context.Background(), chat.FileLinkTarget{Path: msg.TempPath})
		if err != nil {
			_ = os.Remove(msg.TempPath)
			cmds = append(cmds, util.ReportError(err))
		} else {
			req := msg
			execFn := tuiloop.ExecProcess
			if m.fileEditorExec != nil {
				execFn = m.fileEditorExec
			}
			cmds = append(cmds, execFn(cmd, func(err error) tuiloop.Msg {
				return dialog.MemoryEditorFinishedMsg{Req: req, Err: err}
			}))
		}
	case dialog.ActionSettingsSyncUI:
		if msg.ExcludeToolsFromSearch != nil {
			m.chat.excludeToolsFromSearch = *msg.ExcludeToolsFromSearch
			if m.chatSearchQuery != "" {
				if cmd := m.updateChatSearch(m.chatSearchQuery); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
		if msg.CompactMode != nil {
			m.forceCompactMode = *msg.CompactMode
			m.forceSidebar = !m.forceCompactMode
			m.updateLayoutAndSize()
		}
		if msg.AdaptiveTheme != nil {
			m.applyThemeForProvider(m.currentLargeProviderID())
		}
		if msg.DeliveryMode != "" {
			if msg.DeliveryMode == string(agent.DeliverySteer) {
				m.deliveryMode = agent.DeliverySteer
			} else {
				m.deliveryMode = agent.DeliveryQueue
			}
		}
	case dialog.ActionProviderStudioOpenModels:
		if cmd := m.openModelsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionProviderStudioAuth:
		if cmd := m.authenticateStudioProvider(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionProviderStudioReloaded:
		if studio, ok := m.dialog.Dialog(dialog.ProviderStudioID).(*dialog.ProviderStudio); ok && studio != nil {
			if cmd := studio.RefreshFromReload(msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if msg.Err != nil {
			cmds = append(cmds, util.ReportError(msg.Err))
		} else if msg.Message != "" {
			cmds = append(cmds, util.ReportInfo(msg.Message))
		}

	// Provider toggle messages — the dialog stays open for more toggles.
	case dialog.ActionProviderToggled:

	// Instructions config changed — dialog stays open for more changes.
	case dialog.ActionInstructionsChanged:
		ws := m.com.Workspace
		cmds = append(cmds, func() tuiloop.Msg {
			cfg := ws.Config()
			if cfg == nil {
				return util.ReportError(errors.New("configuration not found"))()
			}
			if err := ws.UpdateAgentModel(context.TODO(), cfg.AgentModelState()); err != nil {
				return util.ReportError(err)()
			}
			return nil
		})
	case dialog.ActionInstructionControlsLoaded:
		if msg.Dialog != nil {
			if err := msg.Dialog.CompleteRuntimeControls(msg, m.dialog.Dialog(dialog.InstructionsID) == msg.Dialog); err != nil {
				cmds = append(cmds, util.ReportError(err))
			}
		}
	case dialog.ActionInstructionMutationCompleted:
		if msg.Operation.Dialog == nil {
			if msg.Err != nil {
				cmds = append(cmds, util.ReportError(msg.Err))
			}
			break
		}
		var err error
		if m.dialog.Dialog(dialog.InstructionsID) == msg.Operation.Dialog {
			err = msg.Operation.Dialog.CompleteOperation(msg)
		} else {
			err = msg.Operation.Dialog.FinishOperation(msg)
		}
		if err != nil {
			cmds = append(cmds, util.ReportError(err))
			break
		}
		// Persistence/publication already succeeded. Closing the dialog only
		// suppresses its display update; the accepted change still reaches the agent.
		cmds = append(cmds, msg.Operation.RebuildAgent(m.com.Workspace))
		if m.dialog.Dialog(dialog.InstructionsID) == msg.Operation.Dialog {
			cmds = append(cmds, msg.Operation.Dialog.RefreshRuntimeControlsAfter(msg))
		}

	case dialog.ActionInstructionEditorPrepared:
		if msg.Operation.Dialog == nil || m.dialog.Dialog(dialog.InstructionsID) != msg.Operation.Dialog {
			if msg.Operation.Dialog != nil {
				msg.Operation.Dialog.CancelPreparedEditor(msg.Operation)
			}
			if msg.Err != nil {
				cmds = append(cmds, util.ReportError(msg.Err))
			}
			break
		}
		err := msg.Err
		if currentErr := msg.Operation.Dialog.CheckOperation(msg.Operation); currentErr != nil {
			err = currentErr
		}
		if err != nil {
			cmds = append(cmds, m.handleDialogAction(dialog.ActionInstructionMutationCompleted{Operation: msg.Operation, Err: err}))
		} else {
			cmds = append(cmds, msg.Cmd)
		}
	case dialog.ActionInstructionEditorExited:
		if msg.Operation.Dialog == nil {
			if msg.Err != nil {
				cmds = append(cmds, util.ReportError(msg.Err))
			}
			break
		}
		err := msg.Err
		if currentErr := msg.Operation.Dialog.CheckOperation(msg.Operation); currentErr != nil {
			err = currentErr
		}
		if err != nil {
			cmds = append(cmds, m.handleDialogAction(dialog.ActionInstructionMutationCompleted{Operation: msg.Operation, Err: err}))
		} else {
			cmds = append(cmds, msg.Operation.ReloadEditedInstructions(m.com.Workspace))
		}
	case dialog.ActionPreviewInstructions:
		preview := dialog.NewInstructionsPreview(m.com, msg.Sections, m.width)
		m.dialog.OpenDialog(preview)
		cmds = append(cmds, preview.StartLoading())
	case dialog.ActionPreviewInstructionSectionToggled:
		if instructions, ok := m.dialog.Dialog(dialog.InstructionsID).(*dialog.Instructions); ok {
			cmds = append(cmds, m.handleDialogAction(instructions.SetSectionDisabled(msg.ID, msg.Disabled)))
		}
		if msg.Cmd != nil {
			cmds = append(cmds, msg.Cmd)
		}

	// Session dialog messages.
	case dialog.ActionSelectSession:
		m.dialog.CloseDialog(dialog.SessionsID)
		cmds = append(cmds, m.loadSession(msg.Session.ID))
	case dialog.ActionAttachTmuxSession:
		m.dialog.CloseDialog(dialog.TmuxSessionsID)
		cmds = append(cmds, func() tuiloop.Msg {
			lease, err := tmuxsession.Prepare(context.Background(), msg.Session)
			return tmuxAttachPreparedMsg{lease: lease, err: err}
		})

	// Open dialog message.
	case dialog.ActionOpenDialog:
		m.dialog.CloseDialog(dialog.CommandsID)
		if cmd := m.openDialog(msg.DialogID); cmd != nil {
			cmds = append(cmds, cmd)
		}

	// Command dialog messages.
	case dialog.ActionToggleDeliveryMode:
		cmds = append(cmds, m.toggleDeliveryMode())
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleYoloMode:
		m.toggleYoloMode()
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionTogglePlanMode:
		cmds = append(cmds, m.togglePlanMode())
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionCancelPlanMode:
		cmds = append(cmds, m.cancelPlanMode())
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionInsertCommand:
		m.dialog.CloseDialog(dialog.CommandsID)
		prevHeight := m.textarea.Height()
		m.textarea.SetValue(msg.Value)
		m.textarea.MoveToEnd()
		m.setState(m.state, uiFocusEditor)
		m.textarea.Focus()
		if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionAuthenticationSelect:
		cmds = append(cmds, m.beginAuthenticationOperation(msg))
	case dialog.ActionAuthenticationReload:
		cmds = append(cmds, m.loadAuthenticationAccounts(msg.Dialog))
	case dialog.ActionAuthenticationRetry:
		cmds = append(cmds, m.retryAuthenticationOperation(msg))
	case dialog.ActionAuthenticationRecover:
		cmds = append(cmds, m.beginAuthenticationRecovery(msg))
	case dialog.ActionAuthenticationReviewOpen:
		cmds = append(cmds, m.openAuthenticationReconciliation(msg))
	case dialog.ActionAuthenticationHistory:
		cmds = append(cmds, m.handleAuthenticationHistory(msg))
	case dialog.ActionSavedAuthentication:
		cmds = append(cmds, m.handleSavedAuthentication(msg))
	case dialog.ActionAuthenticationReconciliation:
		cmds = append(cmds, m.handleAuthenticationReconciliation(msg))
	case dialog.AccountSwitchedMsg:
		if msg.Err != nil {
			cmds = append(cmds, util.ReportError(msg.Err))
			break
		}
		if msg.Continuation != nil {
			cmds = append(cmds, util.CmdHandler(*msg.Continuation))
		} else {
			cmds = append(cmds, util.CmdHandler(util.NewInfoMsg("Switched "+msg.CruxProviderID+" account to "+msg.DisplayName)))
		}
	case dialog.LogoutDoneMsg:
		if msg.Err != nil {
			cmds = append(cmds, util.ReportError(msg.Err))
			break
		}
		cmds = append(cmds, util.CmdHandler(util.NewInfoMsg("Logged out of "+msg.Label)))
	case dialog.LoginDoneMsg:
		cmds = append(cmds, util.ReportError(errors.New("Legacy OAuth results cannot be saved here; reopen workspace sign-in")))
	case dialog.ActionSelectProject:
		cmds = append(cmds, func() tuiloop.Msg {
			return dialog.ProjectSelectionDoneMsg{
				Slug: msg.Slug,
				Err:  m.com.Workspace.SelectProject(context.Background(), msg.Slug),
			}
		})
	case dialog.ProjectSelectionDoneMsg:
		if msg.Err != nil {
			cmds = append(cmds, util.ReportError(msg.Err))
			break
		}
		m.dialog.CloseDialog(dialog.ProjectsID)
		if msg.Slug == "" {
			cmds = append(cmds, util.CmdHandler(util.NewInfoMsg("Project tracking disabled")))
		} else {
			cmds = append(cmds, util.CmdHandler(util.NewInfoMsg("Selected project: "+msg.Slug)))
		}
	case dialog.ActionSelectNotificationStyle:
		m.updateNotificationBackend()
	case dialog.ActionNewSession:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
			break
		}
		if cmd := m.newSession(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionSummarize:
		cmds = append(cmds, func() tuiloop.Msg {
			err := m.com.Workspace.AgentSummarize(context.Background(), msg.SessionID)
			if err != nil {
				return util.ReportError(err)()
			}
			return nil
		})
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionRewind:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before rewinding session..."))
			break
		}
		m.dialog.CloseDialog(dialog.RewindID)
		prevHeight := m.textarea.Height()
		m.textarea.SetValue(msg.Text)
		m.textarea.MoveToEnd()
		m.syncBangModeFromTextarea()
		cmds = append(cmds, m.updateTextareaWithPrevHeight(nil, prevHeight))
		cmds = append(cmds, func() tuiloop.Msg {
			if err := m.com.Workspace.SessionRewind(context.Background(), msg.SessionID, msg.MessageID, msg.Summarize, msg.RestoreFiles); err != nil {
				return util.ReportError(err)()
			}
			return nil
		})
	case dialog.ActionToggleHelp:
		m.status.ToggleHelp()
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionExternalEditor:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is working, please wait..."))
			break
		}
		editorValue := m.textarea.Value()
		if m.bangMode {
			editorValue = "!" + editorValue
		}
		cmds = append(cmds, m.openEditor(editorValue))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleCompactMode:
		cmds = append(cmds, m.toggleCompactMode())
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionTogglePills:
		if cmd := m.togglePillsExpanded(); cmd != nil {
			cmds = append(cmds, cmd)
		}
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleThinking:
		cmds = append(cmds, m.queueModelControl("thinking", ""))
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionToggleTransparentBackground:
		cmds = append(cmds, func() tuiloop.Msg {
			cfg := m.com.Config()
			if cfg == nil {
				return util.ReportError(errors.New("configuration not found"))()
			}

			isTransparent := cfg.Options != nil && cfg.Options.TUI.Transparent != nil && *cfg.Options.TUI.Transparent
			newValue := !isTransparent
			if err := m.com.Workspace.SetConfigField(config.ScopeGlobal, "options.tui.transparent", newValue); err != nil {
				return util.ReportError(err)()
			}
			m.isTransparent = newValue

			status := "disabled"
			if newValue {
				status = "enabled"
			}
			return util.NewInfoMsg("Transparent background " + status)
		})
		m.dialog.CloseDialog(dialog.CommandsID)
	case dialog.ActionQuit:
		m.cancelAPIKeyReads()
		m.modelSelectionGen++
		m.dialog.CloseDialog(dialog.LoginID)
		closeLogins := m.pruneOAuthLogins()
		if m.cancelCopilotImport != nil {
			m.cancelCopilotImport()
			m.cancelCopilotImport = nil
		}
		done := m.deliverySaveDone
		cmds = append(cmds, tuiloop.Sequence(closeLogins, func() tuiloop.Msg {
			if done != nil {
				<-done
			}
			return tuiloop.Quit()
		}))
	case dialog.ActionEnableDockerMCP:
		m.dialog.CloseDialog(dialog.CommandsID)
		cmds = append(cmds, m.enableDockerMCP)
	case dialog.ActionDisableDockerMCP:
		m.dialog.CloseDialog(dialog.CommandsID)
		cmds = append(cmds, m.disableDockerMCP)
	case dialog.ActionInitializeProject:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before summarizing session..."))
			break
		}
		cmds = append(cmds, m.initializeProject())
		m.dialog.CloseDialog(dialog.CommandsID)

	case dialog.ActionSelectModel:
		if cmd := m.handleSelectModel(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ActionSelectReasoningEffort:
		if m.isAgentBusy() {
			cmds = append(cmds, util.ReportWarn("Agent is busy, please wait..."))
			break
		}
		cmds = append(cmds, m.queueModelControl("reasoning", msg.Effort))
		m.dialog.CloseDialog(dialog.ReasoningID)
	case dialog.ActionPermissionResponse:
		m.dialog.CloseDialog(dialog.PermissionsID)
		switch msg.Action {
		case dialog.PermissionAllow:
			m.com.Workspace.PermissionGrant(msg.Permission)
		case dialog.PermissionAllowForSession:
			m.com.Workspace.PermissionGrantPersistent(msg.Permission)
		case dialog.PermissionDeny:
			m.com.Workspace.PermissionDeny(msg.Permission)
		}

	case dialog.ActionFilePickerSelected:
		cmds = append(cmds, tuiloop.Sequence(
			msg.Cmd(),
			func() tuiloop.Msg {
				m.dialog.CloseDialog(dialog.FilePickerID)
				return nil
			},
			func() tuiloop.Msg { return resetPreviewCacheMsg{} },
		))

	case dialog.ActionRunCustomCommand:
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			argsDialog := dialog.NewArguments(
				m.com,
				"Custom Command Arguments",
				"",
				msg.Arguments,
				msg, // Pass the action as the result
			)
			m.dialog.OpenDialog(argsDialog)
			break
		}
		content := msg.Content
		if msg.Args != nil {
			content = substituteArgs(content, msg.Args)
		}
		// If this is a skill command, format it using the skill's FormatInvocation method
		if msg.Skill != nil {
			content = msg.Skill.FormatInvocation()
		}
		cmds = append(cmds, m.sendMessage(content))
		m.dialog.CloseFrontDialog()
	case dialog.ActionAttachSkill:
		m.dialog.CloseFrontDialog()
		cmds = append(cmds, m.attachSkill(msg.ID, msg.Name))
	case dialog.ActionRunMCPPrompt:
		if len(msg.Arguments) > 0 && msg.Args == nil {
			m.dialog.CloseFrontDialog()
			title := cmp.Or(msg.Title, "MCP Prompt Arguments")
			argsDialog := dialog.NewArguments(
				m.com,
				title,
				msg.Description,
				msg.Arguments,
				msg, // Pass the action as the result
			)
			m.dialog.OpenDialog(argsDialog)
			break
		}
		cmds = append(cmds, m.runMCPPrompt(msg.ClientID, msg.PromptID, msg.Args))
	default:
		cmds = append(cmds, util.CmdHandler(msg))
	}

	return tuiloop.Batch(cmds...)
}

// substituteArgs replaces $ARG_NAME placeholders in content with actual values.
func substituteArgs(content string, args map[string]string) string {
	for name, value := range args {
		placeholder := "$" + name
		content = strings.ReplaceAll(content, placeholder, value)
	}
	return content
}

// fetchProviderUsage returns a command that asynchronously fetches quota
// usage (rate-limit windows) for the current large-model provider. Sends a
// usageUpdatedMsg with a nil snapshot when the provider is unsupported so
// stale usage from a previous provider is cleared.
func (m *UI) fetchProviderUsage() tuiloop.Cmd {
	providerID := ""
	if model := m.selectedLargeModel(); model != nil {
		providerID = model.ModelCfg.Provider
	}
	if providerID == "" {
		if cfg := m.com.Config(); cfg != nil {
			providerID = cfg.Models[config.SelectedModelTypeLarge].Provider
		}
	}
	return m.fetchProviderUsageFor(providerID)
}

func (m *UI) fetchProviderUsageFor(providerID string) tuiloop.Cmd {
	m.usageFetchGen++
	gen := m.usageFetchGen
	surface, ok := providerregistry.LookupSurface(m.com.Workspace.ProviderSurfaces(), providerID)
	if !ok || !surface.Available || !surface.UsageAvailable || surface.Owner == nil {
		return func() tuiloop.Msg { return usageUpdatedMsg{gen: gen} }
	}
	fetch := m.com.Workspace.PrepareProviderUsage(*surface.Owner)
	return func() tuiloop.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		u, err := fetch(ctx)
		if err != nil {
			slog.Warn("Failed to fetch provider usage", "provider", providerID, "error", err)
			return usageUpdatedMsg{gen: gen}
		}
		return usageUpdatedMsg{usage: u, gen: gen}
	}
}

func selectedModelOwner(cfg *config.Config, model config.SelectedModel) (providerregistry.RegistrationOwner, error) {
	if cfg == nil {
		return providerregistry.RegistrationOwner{}, errors.New("configuration not found")
	}
	owner, ok := cfg.ProviderOwner(model.Provider)
	if !ok {
		return providerregistry.RegistrationOwner{}, fmt.Errorf("provider owner is unavailable for %s", model.Provider)
	}
	return owner, nil
}

// restoreModelFromSession checks the last assistant message in the
// loaded session and, if it used a different provider/model than the
// current config, restores that model/provider provided it is still
// available. Returns a tea.Cmd that rebuilds the agent models if a
// switch was made, or nil if no switch was needed.
func (m *UI) restoreModelFromSession(msgs []message.Message) tuiloop.Cmd {
	if m.session != nil && len(m.session.Models) > 0 {
		return nil
	}
	if authority := cachedWorkspaceAuthority(m.com); authority != nil && authority.Mode == "client" {
		return nil
	}
	var lastAssistant *message.Message
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == message.Assistant && !msgs[i].IsSummaryMessage {
			lastAssistant = &msgs[i]
			break
		}
	}
	if lastAssistant == nil || lastAssistant.Provider == "" || lastAssistant.Model == "" {
		return nil
	}

	cfg := m.com.Config()
	if cfg == nil {
		return nil
	}

	currentLarge := cfg.Models[config.SelectedModelTypeLarge]
	if currentLarge.Provider == lastAssistant.Provider && currentLarge.Model == lastAssistant.Model && m.session == nil {
		return nil
	}

	if !cfg.IsModelAvailable(lastAssistant.Provider, lastAssistant.Model) {
		slog.Debug("Skipping model restoration: provider/model not available",
			"provider", lastAssistant.Provider,
			"model", lastAssistant.Model)
		return nil
	}

	selectedModel := config.SelectedModel{
		Provider: lastAssistant.Provider,
		Model:    lastAssistant.Model,
	}
	owner, err := selectedModelOwner(cfg, selectedModel)
	if err != nil {
		slog.Error("Failed to restore model from session", "error", err)
		return nil
	}
	m.modelSelectionGen++
	if m.cancelCopilotImport != nil {
		m.cancelCopilotImport()
		m.cancelCopilotImport = nil
	}
	return m.enqueueModelSelection(dialog.ActionSelectModel{Provider: (&config.ProviderConfig{ID: selectedModel.Provider}).ToProvider(), Model: selectedModel, ModelType: config.SelectedModelTypeLarge, ProviderOwner: owner, ProviderOwnerSet: true}, "", "Restored model from session")
}

// handleSelectModel performs model selection for the requested provider.
func (m *UI) handleSelectModel(msg dialog.ActionSelectModel) tuiloop.Cmd {
	m.modelSelectionGen++
	if m.cancelCopilotImport != nil {
		m.cancelCopilotImport()
		m.cancelCopilotImport = nil
	}
	return m.handleSelectModelAfterImport(msg, true)
}

func (m *UI) handleSelectModelAfterImport(msg dialog.ActionSelectModel, allowImport bool) tuiloop.Cmd {
	var cmds []tuiloop.Cmd

	cfg := m.com.Config()
	if cfg == nil {
		return util.ReportError(errors.New("configuration not found"))
	}

	providerID := msg.Model.Provider
	if err := msg.ValidateProviderOwner(cfg); err != nil {
		return util.ReportError(err)
	}
	var (
		isCopilot    = msg.ProviderOwner.Construction == providerregistry.ConstructionCopilot
		isConfigured = func() bool { _, ok := cfg.Providers.Get(providerID); return ok }
	)

	// Attempt to import GitHub Copilot tokens from VSCode if available.
	if allowImport && isCopilot && !isConfigured() && !msg.ReAuthenticate {
		return m.importCopilotCmd(msg)
	}

	if !isConfigured() || msg.ReAuthenticate {
		m.dialog.CloseDialog(dialog.ModelsID)
		if cmd := m.openAuthenticationDialog(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return tuiloop.Batch(cmds...)
	}

	cmd := m.enqueueModelSelection(msg, "", "")
	m.dialog.CloseDialog(dialog.APIKeyInputID)
	m.dialog.CloseDialog(dialog.LoginID)
	m.dialog.CloseDialog(dialog.ModelsID)
	return cmd
}

func (m *UI) openAuthenticationDialog(selection dialog.ActionSelectModel) tuiloop.Cmd {
	return m.openAPIKeyAuthentication(selection)
}

func (m *UI) handleKeyPressMsg(msg tuiloop.KeyPressMsg) tuiloop.Cmd {
	var cmds []tuiloop.Cmd

	handleGlobalKeys := func(msg tuiloop.KeyPressMsg) bool {
		switch {
		case key.Matches(msg, m.keyMap.Help):
			m.status.ToggleHelp()
			m.updateLayoutAndSize()
			return true
		case key.Matches(msg, m.keyMap.Commands):
			if cmd := m.openCommandsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Models):
			if cmd := m.openModelsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Providers):
			if cmd := m.openProvidersDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Settings):
			if cmd := m.openSettingsDialog(dialog.SettingsTabGeneral); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Connections):
			if cmd := m.openServerConnectionsDialog(dialog.ServerTabConnections); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.CodebaseIndex):
			if cmd := m.openCodebaseIndexDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Instructions):
			if cmd := m.openInstructionsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Sessions):
			if cmd := m.openSessionsDialog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return true
		case key.Matches(msg, m.keyMap.Chat.Details) && m.isCompact:
			m.detailsOpen = !m.detailsOpen
			m.updateLayoutAndSize()
			return true
		case key.Matches(msg, m.keyMap.Chat.EndFollow):
			if m.state == uiChat && m.hasSession() {
				if cmd := m.chat.ScrollToBottomAndSelectLast(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return true
			}
		case key.Matches(msg, m.keyMap.Chat.TogglePills):
			if m.state == uiChat && m.hasSession() {
				if cmd := m.togglePillsExpanded(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return true
			}
		case key.Matches(msg, m.keyMap.Chat.PillLeft):
			if m.state == uiChat && m.hasSession() && m.pillsExpanded && m.focus != uiFocusEditor {
				if cmd := m.switchPillSection(-1); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return true
			}
		case key.Matches(msg, m.keyMap.Chat.PillRight):
			if m.state == uiChat && m.hasSession() && m.pillsExpanded && m.focus != uiFocusEditor {
				if cmd := m.switchPillSection(1); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return true
			}
		case key.Matches(msg, m.keyMap.Suspend):
			if m.isAgentBusy() {
				cmds = append(cmds, util.ReportWarn("Agent is busy, please wait..."))
				return true
			}
			cmds = append(cmds, tuiloop.Suspend)
			return true
		case key.Matches(msg, m.keyMap.ToggleDelivery):
			cmds = append(cmds, m.toggleDeliveryMode())
			return true
		case key.Matches(msg, m.keyMap.ToggleYolo):
			yolo := m.toggleYoloMode()
			status := "disabled"
			if yolo {
				status = "enabled"
			}
			cmds = append(cmds, util.ReportInfo("Yolo mode "+status))
			return true
		case key.Matches(msg, m.keyMap.TogglePlan):
			cmds = append(cmds, m.togglePlanMode())
			return true
		}
		return false
	}

	if m.session != nil && m.session.Mode.IsPlan() && key.Matches(msg, m.keyMap.TogglePlan) {
		return m.cancelPlanMode()
	}

	if m.dialog.HasDialogs() {
		if key.Matches(msg, m.keyMap.Providers, m.keyMap.Settings, m.keyMap.Connections, m.keyMap.Instructions, m.keyMap.CodebaseIndex) && m.dialog.CanNavigateSettings() {
			if connections, ok := m.dialog.DialogLast().(*dialog.ServerConnections); ok {
				connections.CloseResources()
			}
			m.dialog.CloseFrontDialog()
			m.pruneAuthenticationReads()
			handleGlobalKeys(msg)
			return tuiloop.Batch(cmds...)
		}
		return m.handleDialogMsg(msg)
	}

	if m.state == uiChat && (msg.String() == "ctrl+right" || msg.String() == "ctrl+left") {
		m.forceCompactMode = msg.String() == "ctrl+right"
		m.forceSidebar = !m.forceCompactMode
		m.detailsOpen = false
		if m.forceCompactMode && m.focus == uiFocusSidebar {
			m.focus = uiFocusEditor
		}
		m.updateLayoutAndSize()
		return nil
	}

	if msg.Code == tuiloop.KeyDown && msg.Mod == tuiloop.ModCtrl && (m.state == uiChat || m.state == uiLanding) {
		if m.taskPanelVisible() {
			return m.hideTaskPanel()
		}
		if m.taskPanelOpenPending {
			m.cancelTaskPanelOpen()
			return nil
		}
		cmds = append(cmds, m.openTasksIfPresent())
		return tuiloop.Batch(cmds...)
	}

	if key.Matches(msg, m.keyMap.Chat.Cancel) && m.session != nil && m.session.Goal.Active() {
		return runGoalCommand(m.com.Workspace, m.session, goalCommand{kind: goalCommandStop})
	}

	if m.taskPanelVisible() {
		return m.handleTaskPanelMsg(msg)
	}

	if m.completionsOpen && key.Matches(msg, m.keyMap.Quit) {
		m.closeCompletions()
		return tuiloop.Batch(cmds...)
	}

	if key.Matches(msg, m.keyMap.Quit) && !m.dialog.ContainsDialog(dialog.QuitID) {
		// A partially typed prompt takes priority: ctrl+c clears it instead
		// of prompting to quit. Press again on an empty input to quit.
		if m.activeInline == nil && strings.TrimSpace(m.textarea.Value()) != "" {
			m.textarea.Reset()
			return tuiloop.Batch(cmds...)
		}
		// Always handle quit keys first
		if cmd := m.openQuitDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}

		return tuiloop.Batch(cmds...)
	}

	// Tab always toggles focus between editor and chat, even when
	// an inline editor is active. This lets users collapse the
	// question form to view chat.
	if m.activeInline != nil && key.Matches(msg, m.keyMap.Tab) {
		if m.focus == uiFocusEditor {
			m.focus = uiFocusMain
			m.activeInline.SetFocused(false)
			m.chat.Focus()
			m.chat.SetSelected(m.chat.Len() - 1)
		} else {
			m.focus = uiFocusEditor
			m.activeInline.SetFocused(true)
			m.chat.Blur()
		}
		m.updateLayoutAndSize()
		return tuiloop.Batch(cmds...)
	}

	// Route keys to active inline editor if one is showing.
	if m.activeInline != nil && m.focus == uiFocusEditor {
		if done, cmd := m.activeInline.HandleKey(msg); done {
			m.activeInline = nil
			m.textarea.Focus()
			m.updateLayoutAndSize()
		} else {
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			if m.activeInline.HeightChanged() {
				m.updateLayoutAndSize()
			}
		}
		return tuiloop.Batch(cmds...)
	}

	// Handle cancel key when agent is busy.
	if key.Matches(msg, m.keyMap.Chat.Cancel) {
		if m.isAgentBusy() {
			if cmd := m.cancelAgent(); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return tuiloop.Batch(cmds...)
		}
		// Agent idle: double-escape opens the rewind dialog.
		if m.state == uiChat && m.hasSession() &&
			m.focus == uiFocusEditor && m.textarea.Value() == "" &&
			!m.completionsOpen && m.promptHistory.index < 0 {
			if m.escForRewind {
				m.escForRewind = false
				if cmd := m.openRewindDialog(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				return tuiloop.Batch(cmds...)
			}
			m.escForRewind = true
			cmds = append(cmds, rewindEscTimerCmd())
		}
	}

	if key.Matches(msg, m.keyMap.DetachJob) && m.state == uiChat && m.hasSession() {
		return m.detachForeground()
	}

	switch m.state {
	case uiOnboarding:
		return tuiloop.Batch(cmds...)
	case uiInitialize:
		cmds = append(cmds, m.updateInitializeView(msg)...)
		return tuiloop.Batch(cmds...)
	case uiChat, uiLanding:
		switch m.focus {
		case uiFocusEditor:
			// Handle completions if open.
			if m.completionsOpen {
				if msg, ok := m.completions.Update(msg); ok {
					switch msg := msg.(type) {
					case completions.SelectionMsg[completions.FileCompletionValue]:
						cmds = append(cmds, m.insertFileCompletion(msg.Value.Path))
						if !msg.KeepOpen {
							m.closeCompletions()
						}
					case completions.SelectionMsg[completions.ResourceCompletionValue]:
						cmds = append(cmds, m.insertMCPResourceCompletion(msg.Value))
						if !msg.KeepOpen {
							m.closeCompletions()
						}
					case completions.SelectionMsg[completions.CommandCompletionValue]:
						if cmd := m.runCommandCompletion(msg.Value.ID); cmd != nil {
							cmds = append(cmds, cmd)
						}
						m.closeCompletions()
					case completions.ClosedMsg:
						m.completionsOpen = false
					}
					return tuiloop.Batch(cmds...)
				}
			}

			if ok := m.attachments.Update(msg); ok {
				return tuiloop.Batch(cmds...)
			}

			switch {
			case key.Matches(msg, m.keyMap.Editor.AddImage):
				if !m.currentModelSupportsImages() {
					break
				}
				if cmd := m.openFilesDialog(); cmd != nil {
					cmds = append(cmds, cmd)
				}

			case key.Matches(msg, m.keyMap.Editor.PasteImage):
				if !m.currentModelSupportsImages() {
					break
				}
				cmds = append(cmds, m.pasteImageFromClipboard)

			case key.Matches(msg, m.keyMap.Editor.SendMessage):
				prevHeight := m.textarea.Height()
				value := m.textarea.Value()
				if before, ok := strings.CutSuffix(value, "\\"); ok {
					// If the last character is a backslash, remove it and add a newline.
					m.textarea.SetValue(before)
					if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
						cmds = append(cmds, cmd)
					}
					break
				}

				value = strings.TrimSpace(value)
				if !m.bangMode {
					if q, ok := parseTranscriptSearchCommand(value); ok {
						m.textarea.Reset()
						if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
							cmds = append(cmds, cmd)
						}
						m.historyReset()
						if cmd := m.openChatSearchFromEditor(q); cmd != nil {
							cmds = append(cmds, cmd)
						}
						return tuiloop.Batch(cmds...)
					}
					command, recognized, err := parseGoalCommand(value)
					if recognized {
						m.textarea.Reset()
						if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
							cmds = append(cmds, cmd)
						}
						m.randomizePlaceholders()
						m.historyReset()
						if err != nil {
							cmds = append(cmds, util.ReportError(err))
							return tuiloop.Batch(cmds...)
						}
						cmds = append(cmds, runGoalCommand(m.com.Workspace, m.session, command))
						return tuiloop.Batch(cmds...)
					}
				}

				// Otherwise, send the message
				if err := validateQueuedPromptAttachments(m.attachments.List(), m.currentImageSourceLimit()); err != nil {
					return util.ReportError(err)
				}
				m.textarea.Reset()
				if cmd := m.handleTextareaHeightChange(prevHeight); cmd != nil {
					cmds = append(cmds, cmd)
				}

				if value == "exit" || value == "quit" {
					return m.openQuitDialog()
				}

				if m.bangMode && value != "" {
					m.bangMode = false
					m.setEditorPrompt(m.yoloModeCached())
					m.randomizePlaceholders()
					m.historyReset()
					return tuiloop.Batch(m.runShellCommand(value))
				}

				attachments := m.attachments.List()
				m.attachments.Reset()
				if len(value) == 0 && !message.ContainsTextAttachment(attachments) {
					return nil
				}

				m.randomizePlaceholders()
				m.historyReset()

				return tuiloop.Batch(m.sendMessage(value, attachments...), m.loadPromptHistory())
			case key.Matches(msg, m.keyMap.Chat.NewSession):
				if !m.hasSession() {
					break
				}
				if m.isAgentBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
					break
				}
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Tab):
				if m.promptSuggestion != "" && m.textarea.Value() == "" && m.canShowPromptSuggestion() {
					prevHeight := m.textarea.Height()
					m.textarea.SetValue(m.promptSuggestion)
					m.textarea.MoveToEnd()
					m.invalidatePromptSuggestion()
					cmds = append(cmds, m.updateTextareaWithPrevHeight(nil, prevHeight))
					break
				}
				if m.state != uiLanding {
					m.setState(m.state, uiFocusMain)
					m.textarea.Blur()
					m.chat.Focus()
					m.chat.SetSelected(m.chat.Len() - 1)
				}
			case key.Matches(msg, m.keyMap.Editor.OpenEditor):
				if m.isAgentBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is working, please wait..."))
					break
				}
				editorValue := m.textarea.Value()
				if m.bangMode {
					editorValue = "!" + editorValue
				}
				cmds = append(cmds, m.openEditor(editorValue))
			case key.Matches(msg, m.keyMap.Editor.Newline):
				prevHeight := m.textarea.Height()
				m.textarea.InsertRune('\n')
				m.closeCompletions()
				cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))
			case key.Matches(msg, m.keyMap.Editor.HistoryPrev):
				cmd := m.handleHistoryUp(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.HistoryNext):
				cmd := m.handleHistoryDown(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.Escape):
				cmd := m.handleHistoryEscape(msg)
				if cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Editor.Commands) && m.textarea.Value() == "":
				if cmd := m.openCommandCompletions(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			default:
				if handleGlobalKeys(msg) {
					// Handle global keys first before passing to textarea.
					break
				}

				// Bang mode: backspace on already-empty prompt exits.
				if m.bangMode && m.bangWasEmpty && msg.Code == tuiloop.KeyBackspace {
					m.bangMode = false
					m.bangWasEmpty = false
					m.setEditorPrompt(m.yoloModeCached())
					break
				}

				// Check for @ trigger before passing to textarea.
				curValue := m.textarea.Value()
				curIdx := len(curValue)

				// Trigger completions on @.
				if msg.String() == "@" && !m.completionsOpen {
					// Only show if beginning of prompt or after whitespace.
					if curIdx == 0 || (curIdx > 0 && isWhitespace(curValue[curIdx-1])) {
						m.completionsOpen = true
						m.completionsQuery = ""
						m.completionsStartIndex = curIdx
						m.completionsPositionStart = m.completionsPosition()
						depth, limit := m.com.Config().Options.TUI.Completions.Limits()
						workspace := m.com.Workspace
						cmds = append(cmds, m.completions.Open(depth, limit, workspace, func() ([]proto.MCPResource, error) {
							ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
							defer cancel()
							return workspace.MCPResources(ctx)
						}))
					}
				}

				// remove the details if they are open when user starts typing
				if m.detailsOpen {
					m.detailsOpen = false
					m.updateLayoutAndSize()
				}

				prevHeight := m.textarea.Height()
				cmds = append(cmds, m.updateTextareaWithPrevHeight(msg, prevHeight))

				// Bang mode: enter when "!" is typed at the start of the
				// prompt, optionally preceded by whitespace (either on an
				// empty/whitespace-only prompt or prepended to existing text).
				// Exit on backspace clearing the last character.
				newVal := m.textarea.Value()
				trimmedNew := strings.TrimLeftFunc(newVal, unicode.IsSpace)
				trimmedCur := strings.TrimLeftFunc(curValue, unicode.IsSpace)
				if !m.bangMode && strings.HasPrefix(trimmedNew, "!") && !strings.HasPrefix(trimmedCur, "!") {
					m.bangMode = true
					m.bangWasEmpty = len(strings.TrimSpace(curValue)) == 0
					// Strip leading whitespace and the "!" from the textarea
					// while preserving the cursor position relative to the
					// command text.
					col := m.textarea.Column()
					line := m.textarea.Line()
					stripped := trimmedNew[1:]
					m.textarea.SetValue(stripped)
					m.textarea.SetCursorColumn(max(0, col-(len(newVal)-len(stripped))))
					_ = line // cursor line doesn't change; prefix removed
					m.setEditorPrompt(m.yoloModeCached())
				} else if m.bangMode && newVal == "" && curValue != "" {
					// Just cleared last character; mark empty, stay in bang mode.
					m.bangWasEmpty = true
				} else if m.bangMode && newVal != "" {
					m.bangWasEmpty = false
				}

				// Any text modification becomes the current draft.
				m.updateHistoryDraft(curValue)

				// After updating textarea, check if we need to filter completions.
				// Skip filtering on the initial @ keystroke since items are loading async.
				if m.completionsOpen && msg.String() != "@" {
					newValue := m.textarea.Value()
					newIdx := len(newValue)

					// Close completions if cursor moved before start.
					if newIdx <= m.completionsStartIndex {
						m.closeCompletions()
					} else if msg.String() == "space" {
						// Close on space.
						m.closeCompletions()
					} else {
						// Extract current word and filter.
						word := m.textareaWord()
						if strings.HasPrefix(word, "@") {
							m.completionsQuery = word[1:]
							m.completions.Filter(m.completionsQuery)
						} else if strings.HasPrefix(word, "/") && m.completionsStartIndex == 0 {
							m.completionsQuery = word[1:]
							m.completions.Filter(m.completionsQuery)
						} else if m.completionsOpen {
							m.closeCompletions()
						}
					}
				}
			}
		case uiFocusMain:
			if m.chatSearchActive {
				switch {
				case msg.String() == "esc":
					m.clearChatSearch()
				case msg.String() == "enter":
					if query := m.chatSearchInput.Value(); query != m.chatSearchQuery {
						if cmd := m.updateChatSearch(query); cmd != nil {
							cmds = append(cmds, cmd)
						}
					}
					m.chatSearchActive = false
					m.chatSearchInput.Blur()
				case isChatSearchNextKey(msg, true):
					if cmd := m.stepChatSearch(1); cmd != nil {
						cmds = append(cmds, cmd)
					}
				case isChatSearchPrevKey(msg, true):
					if cmd := m.stepChatSearch(-1); cmd != nil {
						cmds = append(cmds, cmd)
					}
				default:
					var cmd tuiloop.Cmd
					m.chatSearchInput, cmd = m.chatSearchInput.Update(msg)
					if cmd != nil {
						cmds = append(cmds, cmd)
					}
					if m.chatSearchQuery != "" && m.chatSearchInput.Value() != m.chatSearchQuery {
						m.clearChatSearchResults()
					}
				}
				break
			}
			switch {
			case msg.String() == "/":
				m.openChatSearch()
			case isChatSearchNextKey(msg, false) && len(m.chatSearchMatches) > 0:
				if cmd := m.stepChatSearch(1); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case isChatSearchPrevKey(msg, false) && len(m.chatSearchMatches) > 0:
				if cmd := m.stepChatSearch(-1); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case msg.String() == "esc" && m.chatSearchQuery != "":
				m.clearChatSearch()
			case key.Matches(msg, m.keyMap.Chat.Copy) && m.chat.HasHighlight():
				cmds = append(cmds, m.copyChatHighlight())
			case key.Matches(msg, m.keyMap.Chat.ClearHighlight) && m.chat.HasHighlight():
				m.chat.ClearMouse()
			case (msg.String() == "esc" || msg.String() == "backspace") && len(m.parentSessionStack) > 0 && !m.chat.HasHighlight():
				if cmd := m.popSubagentDrillIn(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case msg.String() == "b":
				if cmd := m.branchFromSelectedTurn(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case msg.String() == "enter":
				if agentItem := m.chat.SelectedAgentToolItem(); agentItem != nil {
					if cmd := m.drillIntoSubagent(agentItem); cmd != nil {
						cmds = append(cmds, cmd)
					}
				} else if ok, cmd := m.chat.HandleKeyMsg(msg); ok {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Tab):
				m.focus = uiFocusEditor
				m.sidebarScrollbarVisible = false
				cmds = append(cmds, m.textarea.Focus())
				m.chat.Blur()
			case key.Matches(msg, m.keyMap.Chat.FocusSidebar):
				if m.state == uiChat && !m.isCompact && m.hasSession() && (m.sidebarScrollable || (fileChangeCount(m.sessionFiles) > 0 && !m.sidebarFilesCollapsed)) {
					m.focus = uiFocusSidebar
					m.chat.Blur()
					m.updateSidebarScrollState()
				}
			case key.Matches(msg, m.keyMap.Chat.NewSession):
				if !m.hasSession() {
					break
				}
				if m.isAgentBusy() {
					cmds = append(cmds, util.ReportWarn("Agent is busy, please wait before starting a new session..."))
					break
				}
				m.focus = uiFocusEditor
				if cmd := m.newSession(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Chat.Expand):
				m.chat.ToggleExpandedSelectedItem()
				if cmd := m.syncNestedHistory(m.chat.list.SelectedItem()); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Chat.Up):
				if cmd := m.chat.ScrollByAndAnimate(-1); cmd != nil {
					cmds = append(cmds, cmd)
				}
				if !m.chat.SelectedItemInView() {
					m.chat.SelectPrev()
					if cmd := m.chat.ScrollToSelectedAndAnimate(); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			case key.Matches(msg, m.keyMap.Chat.Down):
				if cmd := m.chat.ScrollByAndAnimate(1); cmd != nil {
					cmds = append(cmds, cmd)
				}
				if !m.chat.SelectedItemInView() {
					m.chat.SelectNext()
					if cmd := m.chat.ScrollToSelectedAndAnimate(); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			case key.Matches(msg, m.keyMap.Chat.UpOneItem):
				m.chat.SelectPrev()
				if cmd := m.chat.ScrollToSelectedAndAnimate(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Chat.DownOneItem):
				m.chat.SelectNext()
				if cmd := m.chat.ScrollToSelectedAndAnimate(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case key.Matches(msg, m.keyMap.Chat.HalfPageUp):
				if cmd := m.chat.ScrollByAndAnimate(-m.chat.Height() / 2); cmd != nil {
					cmds = append(cmds, cmd)
				}
				m.chat.SelectFirstInView()
			case key.Matches(msg, m.keyMap.Chat.HalfPageDown):
				if cmd := m.chat.ScrollByAndAnimate(m.chat.Height() / 2); cmd != nil {
					cmds = append(cmds, cmd)
				}
				m.chat.SelectLastInView()
			case key.Matches(msg, m.keyMap.Chat.PageUp):
				if cmd := m.chat.ScrollByAndAnimate(-m.chat.Height()); cmd != nil {
					cmds = append(cmds, cmd)
				}
				m.chat.SelectFirstInView()
			case key.Matches(msg, m.keyMap.Chat.PageDown):
				if cmd := m.chat.ScrollByAndAnimate(m.chat.Height()); cmd != nil {
					cmds = append(cmds, cmd)
				}
				m.chat.SelectLastInView()
			case key.Matches(msg, m.keyMap.Chat.Home):
				if cmd := m.chat.ScrollToTopAndAnimate(); cmd != nil {
					cmds = append(cmds, cmd)
				}
				m.chat.SelectFirst()
			case key.Matches(msg, m.keyMap.Chat.End):
				if cmd := m.chat.ScrollToBottomAndSelectLast(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			default:
				if ok, cmd := m.chat.HandleKeyMsg(msg); ok {
					cmds = append(cmds, cmd)
				} else {
					handleGlobalKeys(msg)
				}
			}
		case uiFocusSidebar:
			if m.state != uiChat || m.isCompact || !m.hasSession() {
				break
			}
			fileCount := fileChangeCount(m.sessionFiles)
			switch {
			case msg.String() == "enter" || msg.String() == " ":
				if fileCount > 0 && !m.sidebarFilesCollapsed {
					if cmd := m.openDiffDialog(m.sidebarSelectedFileIdx); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			case key.Matches(msg, m.keyMap.Chat.Up):
				if fileCount > 0 && !m.sidebarFilesCollapsed {
					m.sidebarSelectedFileIdx = max(0, m.sidebarSelectedFileIdx-1)
					m.updateSidebarScrollState()
				} else {
					m.sidebarOffset = max(0, m.sidebarOffset-4)
					m.sidebarScrollbarSeq++
				}
			case key.Matches(msg, m.keyMap.Chat.Down):
				if fileCount > 0 && !m.sidebarFilesCollapsed {
					m.sidebarSelectedFileIdx = min(fileCount-1, m.sidebarSelectedFileIdx+1)
					m.updateSidebarScrollState()
				} else {
					maxOffset := m.sidebarMaxOffsetVal
					if m.sidebarOffset < maxOffset {
						m.sidebarOffset = min(m.sidebarOffset+4, maxOffset)
						m.sidebarScrollbarSeq++
					}
				}
			case key.Matches(msg, m.keyMap.Chat.Home):
				m.sidebarSelectedFileIdx = 0
				m.sidebarOffset = 0
				m.sidebarScrollbarSeq++
				m.updateSidebarScrollState()
			case key.Matches(msg, m.keyMap.Chat.End):
				if fileCount > 0 {
					m.sidebarSelectedFileIdx = fileCount - 1
				}
				m.sidebarOffset = m.sidebarMaxOffsetVal
				m.sidebarScrollbarSeq++
				m.updateSidebarScrollState()
			case key.Matches(msg, m.keyMap.Chat.FocusChat):
				m.focus = uiFocusMain
				m.sidebarScrollbarVisible = false
				m.chat.Focus()
				m.updateSidebarScrollState()
			case key.Matches(msg, m.keyMap.Tab):
				m.focus = uiFocusEditor
				m.sidebarScrollbarVisible = false
				cmds = append(cmds, m.textarea.Focus())
				m.chat.Blur()
				m.updateSidebarScrollState()
			default:
				handleGlobalKeys(msg)
			}
		default:
			handleGlobalKeys(msg)
		}
	default:
		handleGlobalKeys(msg)
	}

	return tuiloop.Sequence(cmds...)
}

// drawHeader draws the header section of the UI.
func (m *UI) drawHeader(scr termbuf.Screen, area termbuf.Rectangle) {
	parentTitle := ""
	if len(m.parentSessionStack) > 0 {
		parentTitle = m.parentSessionStack[len(m.parentSessionStack)-1].title
	}
	m.header.setParentBreadcrumb(parentTitle)
	m.header.drawHeader(
		scr,
		area,
		m.session,
		m.isCompact,
		m.detailsOpen,
		area.Dx(),
		m.lspErrorCount(),
		m.providerUsage,
		m.connectionDegraded,
	)
}

// Draw implements [termbuf.Drawable] and draws the UI model.
func (m *UI) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	layout := m.generateLayout(area.Dx(), area.Dy())

	if m.layout != layout {
		m.layout = layout
		m.updateSize()
		layout = m.generateLayout(area.Dx(), area.Dy())
		if m.layout != layout {
			m.layout = layout
			m.updateSize()
		}
	} else if m.state == uiChat && m.hasSession() {
		// Re-render pills on every draw so the box appears even when
		// the layout footprint hasn't changed (e.g. todos arrived
		// while the panel was collapsed). updateSize already calls
		// renderPills, but only when the layout actually differs;
		// this catches the steady-state case.
		m.renderPills()
	}

	if m.state == uiChat && m.hasSession() && !m.isCompact {
		m.updateSidebarScrollState()
	}

	// Clear the screen first
	screen.Clear(scr)

	if m.dialog.HasDialogs() && m.dialog.HasFullScreenDialog() {
		return m.dialog.Draw(scr, scr.Bounds())
	}

	switch m.state {
	case uiOnboarding:
		m.drawHeader(scr, layout.header)

		// NOTE: Onboarding flow will be rendered as dialogs below, but
		// positioned at the bottom left of the screen.

	case uiInitialize:
		m.drawHeader(scr, layout.header)

		main := termbuf.NewStyledString(m.initializeView())
		main.Draw(scr, layout.main)

	case uiLanding:
		m.drawHeader(scr, layout.header)
		main := termbuf.NewStyledString(m.landingView())
		main.Draw(scr, layout.main)

		if m.taskPanelVisible() {
			m.inlineCursor = m.taskPanel.DrawPanel(scr, layout.editor, m.editorAccent())
		} else if m.activeInline != nil {
			m.activeInline.SetFocused(m.focus == uiFocusEditor)
			if m.focus == uiFocusEditor {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			} else if qf, ok := m.activeInline.(*dialog.QuestionForm); ok && m.shouldCollapseQuestion(qf) {
				qf.DrawCollapsed(scr, layout.editor)
				m.inlineCursor = nil
			} else {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			}
		} else {
			editor := termbuf.NewStyledString(m.renderEditorView(layout.editor.Dx()))
			editor.Draw(scr, layout.editor)
			fillSurfaceBackground(scr, layout.editor, m.com.Styles.Editor.Background)
			m.inlineCursor = nil
		}

	case uiChat:
		if m.isCompact {
			m.drawHeader(scr, layout.header)
		} else {
			m.drawSidebar(scr, layout.sidebar)
		}

		chatArea := layout.main
		if !m.isCompact && len(m.parentSessionStack) > 0 && chatArea.Dy() > 2 {
			crumbArea := image.Rect(chatArea.Min.X, chatArea.Min.Y, chatArea.Max.X, chatArea.Min.Y+1)
			m.drawSubagentBreadcrumbBar(scr, crumbArea)
			chatArea.Min.Y++
		}
		if (m.chatSearchActive || m.chatSearchQuery != "") && chatArea.Dy() > 2 {
			searchArea := image.Rect(chatArea.Min.X, chatArea.Max.Y-1, chatArea.Max.X, chatArea.Max.Y)
			chatArea.Max.Y--
			m.chat.Draw(scr, chatArea)
			m.drawChatSearchBar(scr, searchArea)
		} else {
			m.chat.Draw(scr, chatArea)
		}
		if layout.pills.Dy() > 0 && m.pillsView != "" {
			termbuf.NewStyledString(m.pillsView).Draw(scr, layout.pills)
			if !m.taskPanelVisible() && m.pillsExpanded && m.hasSession() && hasIncompleteTodos(m.session.Todos) && m.effectiveFocusedSection() == pillSectionTodos && layout.pills.Dx() >= 4 {
				surface := layout.pills
				if m.promptQueue > 0 {
					surface.Min.Y += pillHeightWithBorder
				}
				rows := strings.Split(m.pillsView, "\n")
				surface.Max.X = surface.Min.X + ansi.StringWidth(rows[len(rows)-1])
				surface.Max.Y--
				fillSurfaceBackground(scr, surface, m.com.Styles.Background)
			}
		}

		if m.taskPanelVisible() {
			m.inlineCursor = m.taskPanel.DrawPanel(scr, layout.editor, m.editorAccent())
		} else if m.activeInline != nil {
			m.activeInline.SetFocused(m.focus == uiFocusEditor)
			if m.focus == uiFocusEditor {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			} else if qf, ok := m.activeInline.(*dialog.QuestionForm); ok && m.shouldCollapseQuestion(qf) {
				qf.DrawCollapsed(scr, layout.editor)
				m.inlineCursor = nil
			} else {
				m.inlineCursor = m.activeInline.Draw(scr, layout.editor)
			}
		} else {
			editor := termbuf.NewStyledString(m.renderEditorView(layout.editor.Dx()))
			editor.Draw(scr, layout.editor)
			fillSurfaceBackground(scr, layout.editor, m.com.Styles.Editor.Background)
			m.inlineCursor = nil
		}

		// Draw details overlay in compact mode when open
		if m.isCompact && m.detailsOpen {
			m.drawSessionDetails(scr, layout.sessionDetails)
		}
	}

	isOnboarding := m.state == uiOnboarding

	// Add status and help layer
	m.status.SetHideHelp(isOnboarding)
	if !m.taskPanelVisible() {
		m.status.Draw(scr, layout.status)
	}

	// Draw completions popup if open
	if !isOnboarding && !m.taskPanelVisible() && m.completionsOpen && m.completions.HasItems() {
		w, h := m.completions.Size()
		x := m.completionsPositionStart.X
		y := m.completionsPositionStart.Y - h

		screenW := area.Dx()
		if x+w > screenW {
			x = screenW - w
		}
		x = max(0, x)
		y = max(0, y+1) // Offset for attachments row

		completionsView := termbuf.NewStyledString(m.completions.Render())
		completionsView.Draw(scr, image.Rectangle{
			Min: image.Pt(x, y),
			Max: image.Pt(x+w, y+h),
		})
	}

	// Debugging rendering (visually see when the tui rerenders)
	if os.Getenv("CRUX_UI_DEBUG") == "true" {
		debugView := termstyle.NewStyle().Background(termstyle.ANSIColor(rand.Intn(256))).Width(4).Height(2)
		debug := termbuf.NewStyledString(debugView.String())
		debug.Draw(scr, image.Rectangle{
			Min: image.Pt(4, 1),
			Max: image.Pt(8, 3),
		})
	}

	// This needs to come last to overlay on top of everything. We always pass
	// the full screen bounds because the dialogs will position themselves
	// accordingly.
	if m.dialog.HasDialogs() {
		return m.dialog.Draw(scr, scr.Bounds())
	}

	if m.taskPanelVisible() {
		return m.inlineCursor
	}
	switch m.focus {
	case uiFocusEditor:
		if m.layout.editor.Dy() <= 0 {
			// Don't show cursor if editor is not visible
			return nil
		}
		if m.detailsOpen && m.isCompact {
			// Don't show cursor if details overlay is open
			return nil
		}

		if m.activeInline != nil {
			if cur := m.inlineCursor; cur != nil {
				cur.X += m.layout.editor.Min.X
				cur.Y += m.layout.editor.Min.Y // Inline editor draws from area top
				return cur
			}
			return nil
		}

		if m.textarea.Focused() {
			cur := m.textarea.Cursor()
			cur.X += m.layout.editor.Min.X + 1
			cur.Y += m.layout.editor.Min.Y + 1
			return cur
		}
	}
	return nil
}

// ViewBuffer renders the UI model directly into a reusable Ultraviolet
// ScreenBuffer so Bubble Tea's cursed renderer can consume cells without string
// flattening, re-parsing, or per-frame heap allocation.
func (m *UI) ViewBuffer() tuiloop.View {
	var v tuiloop.View
	v.AltScreen = true
	if !m.isTransparent {
		v.BackgroundColor = m.com.Styles.Background
	}
	v.ReportFocus = m.caps.ReportFocusEvents
	v.ReportColorScheme = m.adaptiveThemeEnabled()
	v.KeyboardEnhancements.ReportAlternateKeys = true
	v.WindowTitle = "crux " + home.Short(m.com.Workspace.WorkingDir())

	if m.canvas.RenderBuffer == nil || m.canvas.Width() != m.width || m.canvas.Height() != m.height {
		m.canvas = termbuf.NewScreenBuffer(m.width, m.height)
	}

	canUseCache := m.state == uiChat &&
		!m.isAgentBusy() &&
		!m.dialog.HasDialogs() &&
		m.activeInline == nil &&
		!m.taskPanelVisible() &&
		os.Getenv("CRUX_UI_DEBUG") != "true" &&
		m.width > 0 && m.height > 0

	var cacheKey frameCacheKey
	if canUseCache {
		cacheKey = m.currentFrameCacheKey()
		if m.inScrollBurst {
			if cur, hit := m.scrollFrameCache.get(cacheKey, &m.canvas); hit {
				v.Cursor = cur
				goto frameReady
			}
		}
		m.canvas.Clear()
		v.Cursor = m.Draw(&m.canvas, m.canvas.Bounds())
		m.scrollFrameCache.put(cacheKey, &m.canvas, v.Cursor)
	} else {
		m.canvas.Clear()
		v.Cursor = m.Draw(&m.canvas, m.canvas.Bounds())
	}
frameReady:

	// Draw establishes directory bounds on the very first frame. Hover needs
	// unpressed motion; short paths retain drag-only mode unless the terminal
	// supports OSC 22 pointer shape changes.
	v.MouseMode = tuiloop.MouseModeCellMotion
	if m.activeInline != nil || m.caps.SupportsPointerShapes() || m.sidebarDirectoryCanHover() && m.sidebarSession.directoryOverflow {
		v.MouseMode = tuiloop.MouseModeAllMotion
	}
	if m.caps.SupportsPointerShapes() && !m.terminalBlurred {
		v.MouseCursor = m.mouseCursorAt(m.hoverX, m.hoverY)
	}

	v.Screen = &m.canvas
	v.ProgressBar = m.activeProgressBar()

	return v
}

func (m *UI) isPureScrollMsg(msg tuiloop.Msg) bool {
	if m.dialog != nil && m.dialog.HasDialogs() || m.activeInline != nil || m.taskPanelVisible() {
		return false
	}
	switch msg.(type) {
	case common.CoalescedWheelMsg, tuiloop.MouseWheelMsg:
		return true
	}
	return false
}

func (m *UI) currentFrameCacheKey() frameCacheKey {
	anchorIdx, anchorLine := m.chat.ViewportBottomAnchor()
	return frameCacheKey{
		mutationGen:         m.mutationGen,
		width:               m.width,
		height:              m.height,
		chatAnchorIdx:       anchorIdx,
		chatAnchorLine:      anchorLine,
		chatSelected:        m.chat.list.Selected(),
		chatScrollbarVis:    m.chat.scrollbarVisible,
		sidebarOffset:       m.sidebarOffset,
		sidebarScrollbarVis: m.sidebarScrollbarVisible,
	}
}

func (m *UI) activeProgressBar() *tuiloop.ProgressBar {
	if !m.progressBarEnabled || !m.sendProgressBar {
		return nil
	}
	if m.dialog != nil && m.dialog.ContainsDialog(dialog.PermissionsID) {
		return tuiloop.NewProgressBar(tuiloop.ProgressBarWarning, 100)
	}
	if _, ok := m.activeInline.(*dialog.QuestionForm); ok {
		return tuiloop.NewProgressBar(tuiloop.ProgressBarWarning, 100)
	}
	if m.unfocusedError && !m.isAgentBusy() {
		return tuiloop.NewProgressBar(tuiloop.ProgressBarError, 100)
	}
	if !m.isAgentBusy() {
		return nil
	}
	if m.session != nil && len(m.session.Todos) > 0 {
		total := len(m.session.Todos)
		completed := 0
		inProgress := 0
		for _, todo := range m.session.Todos {
			switch todo.Status {
			case session.TodoStatusCompleted:
				completed++
			case session.TodoStatusInProgress:
				inProgress++
			}
		}
		pct := (completed*100 + inProgress*50) / total
		pct = max(5, min(99, pct))
		return tuiloop.NewProgressBar(tuiloop.ProgressBarDefault, pct)
	}
	// Step the keepalive value once every 2 seconds instead of every frame
	// so terminals keep the indeterminate progress bar alive while allowing
	// viewEquals to skip unchanged intermediate frames.
	return tuiloop.NewProgressBar(tuiloop.ProgressBarIndeterminate, int((time.Now().UnixNano()/int64(2*time.Second))%100))
}

func (m *UI) hyperlinkAt(x, y int) string {
	if m.canvas.RenderBuffer == nil || x < 0 || y < 0 || x >= m.canvas.Width() || y >= m.canvas.Height() {
		return ""
	}
	cell := m.canvas.CellAt(x, y)
	if cell == nil || cell.Link.URL == "" {
		return ""
	}
	u := cell.Link.URL
	if hasSchemePrefix(u, "https://") || hasSchemePrefix(u, "http://") || hasSchemePrefix(u, "file://") {
		return u
	}
	return ""
}

func hasSchemePrefix(raw, prefix string) bool {
	return len(raw) >= len(prefix) && strings.EqualFold(raw[:len(prefix)], prefix)
}

func (m *UI) openLinkURL(rawURL string) tuiloop.Cmd {
	if hasSchemePrefix(rawURL, "file://") {
		return m.openFileLink(rawURL)
	}
	opener := browser.OpenURL
	if m.oauthOpenURL != nil {
		opener = m.oauthOpenURL
	}
	return func() tuiloop.Msg {
		if err := opener(rawURL); err != nil {
			return util.NewErrorMsg(err)
		}
		return nil
	}
}

func isImageLink(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".apng", ".jpg", ".jpeg", ".jpe", ".jfif", ".gif", ".webp", ".avif", ".heic", ".heif", ".bmp", ".tif", ".tiff", ".ico", ".svg", ".jxl":
		return true
	}
	return false
}

func openImagePath(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.CommandContext(context.Background(), "open", path).Run()
	case "windows":
		// ShellExecute accepts a native path, including spaces and literal # characters.
		return browser.OpenURL(path)
	default:
		return exec.CommandContext(context.Background(), "xdg-open", path).Run()
	}
}

func (m *UI) openFileLink(rawURL string) tuiloop.Cmd {
	var workingDir string
	if m.com != nil && m.com.Workspace != nil {
		workingDir = m.com.Workspace.WorkingDir()
	}
	target, err := chat.ParseFileLinkTarget(rawURL, workingDir)
	if err != nil {
		return util.ReportWarn(err.Error())
	}
	info, err := os.Stat(target.Path)
	if err != nil {
		return util.ReportWarn(fmt.Sprintf("Cannot open %s: %v", target.Path, err))
	}
	if info.Mode().IsRegular() && isImageLink(target.Path) {
		opener := m.imageOpenPath
		if opener == nil {
			opener = openImagePath
		}
		return func() tuiloop.Msg {
			path, err := filepath.Abs(target.Path)
			if err != nil {
				return util.NewErrorMsg(err)
			}
			if err := opener(path); err != nil {
				return util.NewErrorMsg(fmt.Errorf("cannot open image %s: %w", path, err))
			}
			return nil
		}
	}
	if info.IsDir() {
		target.Line, target.Column = 0, 0
	}
	cmd, err := chat.BuildFileEditorCommand(context.Background(), target)
	if err != nil {
		return util.ReportError(err)
	}
	execFn := tuiloop.ExecProcess
	if m.fileEditorExec != nil {
		execFn = m.fileEditorExec
	}
	return execFn(cmd, func(err error) tuiloop.Msg {
		if err != nil {
			return util.NewErrorMsg(err)
		}
		return nil
	})
}

func (m *UI) mouseCursorAt(x, y int) tuiloop.MouseCursorShape {
	if x < 0 || y < 0 || m.terminalBlurred {
		return tuiloop.MouseCursorDefault
	}
	if m.canvas.RenderBuffer != nil && m.canvas.Width() > 0 && m.canvas.Height() > 0 && x < m.canvas.Width() && y < m.canvas.Height() {
		if cell := m.canvas.CellAt(x, y); cell != nil && cell.Link.URL != "" {
			return tuiloop.MouseCursorPointer
		}
	}
	hasDialogs := m.dialog != nil && m.dialog.HasDialogs()
	if hasDialogs {
		if m.dialog.SettingsTarget(x, y) >= 0 {
			return tuiloop.MouseCursorPointer
		}
		if target, ok := m.dialog.DialogLast().(dialog.PointerTargetDialog); ok && target.PointerAt(x, y) {
			return tuiloop.MouseCursorPointer
		}
	}
	pt := image.Pt(x, y)
	if m.state == uiChat && !m.isCompact && !hasDialogs {
		if pt.In(m.sidebarSession.idRect) && m.sidebarSession.id != "" {
			return tuiloop.MouseCursorPointer
		}
		if pt.In(m.layout.sidebar.Inset(1)) {
			if m.brand != nil && m.sidebarBrandLogoHeight > 0 && y < m.layout.sidebar.Min.Y+1+m.sidebarBrandLogoHeight {
				return tuiloop.MouseCursorPointer
			}
			logoHeight := 0
			if m.sidebarDrawLogo != "" {
				logoHeight = termstyle.Height(m.sidebarDrawLogo)
			}
			contentLine := y - (m.layout.sidebar.Min.Y + 1 + logoHeight) + m.sidebarOffset
			if contentLine == m.sidebarFilesHeaderLine {
				return tuiloop.MouseCursorPointer
			}
			if _, ok := m.sidebarFileLineToIndex[contentLine]; ok {
				return tuiloop.MouseCursorPointer
			}
			for _, line := range m.sidebarSectionHeaders {
				if line == contentLine {
					return tuiloop.MouseCursorPointer
				}
			}
		}
	}
	if m.activeInline == nil && !hasDialogs && m.attachments != nil && len(m.attachments.List()) > 0 && y == m.layout.editor.Min.Y {
		relX := x - m.layout.editor.Min.X - 1
		if m.attachments.Renderer().HitTestRemove(m.attachments.List(), relX) >= 0 {
			return tuiloop.MouseCursorPointer
		}
	}
	if m.activeInline != nil && !hasDialogs && pt.In(m.layout.editor) {
		return tuiloop.MouseCursorPointer
	}
	if !hasDialogs && m.activeInline == nil && pt.In(m.layout.editor) {
		return tuiloop.MouseCursorText
	}
	return tuiloop.MouseCursorDefault
}

func (m *UI) adaptiveThemeEnabled() bool {
	if m.com == nil || m.com.Workspace == nil {
		return false
	}
	cfg := m.com.Config()
	return cfg != nil && cfg.Options != nil && cfg.Options.TUI != nil && cfg.Options.TUI.AdaptiveTheme
}

func (m *UI) effectiveLightMode() bool {
	return m.adaptiveThemeEnabled() && m.terminalLightMode
}

func (m *UI) currentLargeProviderID() string {
	if m.com == nil || m.com.Workspace == nil {
		return ""
	}
	cfg := m.com.Config()
	if cfg == nil {
		return ""
	}
	return cfg.Models[config.SelectedModelTypeLarge].Provider
}

// View renders the UI model's view as a normalized string for callers and tests
// that inspect View().Content directly.
func (m *UI) View() tuiloop.View {
	v := m.ViewBuffer()
	if v.Screen != nil {
		content := strings.ReplaceAll(v.Screen.Render(), "\r\n", "\n") // normalize newlines
		contentLines := strings.Split(content, "\n")
		for i, line := range contentLines {
			// Trim trailing spaces for concise rendering
			contentLines[i] = strings.TrimRight(line, " ")
		}
		v.Content = strings.Join(contentLines, "\n")
		v.Screen = nil
	}
	return v
}

// ShortHelp implements [help.KeyMap].
func (m *UI) ShortHelp() []key.Binding {
	if m.taskPanelVisible() {
		return nil
	}
	var binds []key.Binding
	k := &m.keyMap

	// When an inline editor is active, show its help.
	if m.activeInline != nil {
		return m.activeInline.ShortHelp()
	}

	tab := k.Tab
	commands := k.Commands
	if m.focus == uiFocusEditor && m.textarea.Value() == "" {
		commands.SetHelp("/ or ctrl+p", "commands")
	}

	switch m.state {
	case uiInitialize:
		binds = append(binds, k.Quit)
	case uiChat:
		// Show cancel binding if agent is busy.
		if m.isAgentBusy() {
			cancelBinding := k.Chat.Cancel
			if m.promptQueue > 0 {
				cancelBinding.SetHelp("esc", "clear queue")
			}
			binds = append(binds, cancelBinding)
		}
		if m.canDetachForeground() {
			binds = append(binds, k.DetachJob)
		}

		switch m.focus {
		case uiFocusEditor:
			tab.SetHelp("tab", "focus chat")
		default:
			tab.SetHelp("tab", "focus editor")
		}

		binds = append(
			binds,
			tab,
			k.TogglePlan,
			commands,
			k.Models,
			k.Providers,
			k.Instructions,
		)

		switch m.focus {
		case uiFocusEditor:
			binds = append(
				binds,
				k.Editor.Newline,
			)
		case uiFocusSidebar:
			binds = append(
				binds,
				k.Chat.UpDown,
				k.Chat.FocusChat,
			)
		case uiFocusMain:
			binds = append(
				binds,
				k.Chat.UpDown,
				k.Chat.UpDownOneItem,
				k.Chat.PageUp,
				k.Chat.PageDown,
				k.Chat.Copy,
			)
			if m.pillsExpanded && hasIncompleteTodos(m.session.Todos) && m.promptQueue > 0 {
				binds = append(binds, k.Chat.PillLeft)
			}
		}
	default:
		// TODO: other states
		// if m.session == nil {
		// no session selected
		binds = append(
			binds,
			commands,
			k.Models,
			k.Editor.Newline,
		)
	}

	binds = append(
		binds,
		k.Quit,
		k.Help,
	)

	return binds
}

// FullHelp implements [help.KeyMap].
func (m *UI) FullHelp() [][]key.Binding {
	if m.taskPanelVisible() {
		return nil
	}
	// When an inline editor is active, show its help.
	if m.activeInline != nil {
		return [][]key.Binding{m.activeInline.ShortHelp()}
	}

	var binds [][]key.Binding
	k := &m.keyMap
	help := k.Help
	help.SetHelp("ctrl+g", "less")
	hasAttachments := len(m.attachments.List()) > 0
	hasSession := m.hasSession()
	commands := k.Commands
	if m.focus == uiFocusEditor && m.textarea.Value() == "" {
		commands.SetHelp("/ or ctrl+p", "commands")
	}

	switch m.state {
	case uiInitialize:
		binds = append(binds,
			[]key.Binding{
				k.Quit,
			})
	case uiChat:
		// Show cancel binding if agent is busy.
		if m.isAgentBusy() {
			cancelBinding := k.Chat.Cancel
			if m.promptQueue > 0 {
				cancelBinding.SetHelp("esc", "clear queue")
			}
			binds = append(binds, []key.Binding{cancelBinding})
		}
		if m.canDetachForeground() {
			binds = append(binds, []key.Binding{k.DetachJob})
		}

		mainBinds := []key.Binding{}
		tab := k.Tab
		switch m.focus {
		case uiFocusEditor:
			tab.SetHelp("tab", "focus chat")
		default:
			tab.SetHelp("tab", "focus editor")
		}

		mainBinds = append(
			mainBinds,
			tab,
			k.TogglePlan,
			commands,
			k.Models,
			k.Sessions,
			k.Providers,
			k.Instructions,
			k.ToggleYolo,
			k.ToggleDelivery,
		)
		if hasSession {
			mainBinds = append(mainBinds, k.Chat.NewSession, k.Chat.EndFollow)
		}

		binds = append(binds, mainBinds)

		switch m.focus {
		case uiFocusEditor:
			editorBinds := []key.Binding{
				k.Editor.Newline,
				k.Editor.MentionFile,
				k.Editor.OpenEditor,
			}
			if m.currentModelSupportsImages() {
				editorBinds = append(editorBinds, k.Editor.AddImage, k.Editor.PasteImage)
			}
			binds = append(binds, editorBinds)
			if hasAttachments {
				binds = append(
					binds,
					[]key.Binding{
						k.Editor.AttachmentDeleteMode,
						k.Editor.DeleteAllAttachments,
						k.Editor.Escape,
					},
				)
			}
		case uiFocusSidebar:
			binds = append(
				binds,
				[]key.Binding{
					k.Chat.UpDown,
				},
				[]key.Binding{
					k.Chat.FocusChat,
				},
				[]key.Binding{
					k.Chat.Home,
					k.Chat.End,
				},
			)
		case uiFocusMain:
			binds = append(
				binds,
				[]key.Binding{
					k.Chat.UpDown,
					k.Chat.UpDownOneItem,
					k.Chat.PageUp,
					k.Chat.PageDown,
				},
				[]key.Binding{
					k.Chat.HalfPageUp,
					k.Chat.HalfPageDown,
					k.Chat.Home,
					k.Chat.End,
					k.Chat.EndFollow,
					k.Chat.FocusSidebar,
				},
				[]key.Binding{
					k.Chat.Copy,
					k.Chat.ClearHighlight,
				},
			)
			if m.pillsExpanded && hasIncompleteTodos(m.session.Todos) && m.promptQueue > 0 {
				binds = append(binds, []key.Binding{k.Chat.PillLeft})
			}
		}
	default:
		if m.session == nil {
			// no session selected
			binds = append(
				binds,
				[]key.Binding{
					commands,
					k.Models,
					k.Sessions,
					k.ToggleYolo,
					k.ToggleDelivery,
				},
			)
			editorBinds := []key.Binding{
				k.Editor.Newline,
				k.Editor.MentionFile,
				k.Editor.OpenEditor,
			}
			if m.currentModelSupportsImages() {
				editorBinds = append(editorBinds, k.Editor.AddImage, k.Editor.PasteImage)
			}
			binds = append(binds, editorBinds)
			if hasAttachments {
				binds = append(
					binds,
					[]key.Binding{
						k.Editor.AttachmentDeleteMode,
						k.Editor.DeleteAllAttachments,
						k.Editor.Escape,
					},
				)
			}
		}
	}

	binds = append(
		binds,
		[]key.Binding{
			help,
			k.Quit,
		},
	)

	return binds
}

func (m *UI) currentModelSupportsImages() bool {
	cfg := m.com.Config()
	if cfg == nil {
		return false
	}
	agentCfg, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return false
	}
	model := cfg.GetModelByType(agentCfg.Model)
	return model != nil && model.SupportsImages
}

func (m *UI) currentImagePolicy() *imageattachment.Policy {
	cfg := m.com.Config()
	if cfg == nil {
		return nil
	}
	agentCfg, ok := cfg.Agents[config.AgentCoder]
	if !ok {
		return nil
	}
	modelCfg, ok := cfg.Models[agentCfg.Model]
	if !ok || modelCfg.Provider == "" {
		return nil
	}
	if cfg.Providers == nil {
		return nil
	}
	if _, ok := cfg.Providers.Get(modelCfg.Provider); !ok {
		return nil
	}
	registration, ok := cfg.ProviderBehaviorRegistration(modelCfg.Provider)
	if !ok {
		return nil
	}
	policy, ok := imageattachment.PolicyFromDeclaration(registration.Images)
	if !ok {
		return nil
	}
	return &policy
}

func (m *UI) currentImageExtensions() []string {
	return imageattachment.ExtensionsForPolicy(m.currentImagePolicy())
}

func (m *UI) currentImageSourceLimit() int64 {
	return imageattachment.SourceLimitForPolicy(m.currentImagePolicy())
}

// togglePlanMode toggles plan mode for the active session.
func (m *UI) togglePlanMode() tuiloop.Cmd {
	if m.session == nil {
		return util.ReportWarn("Start a session before toggling plan mode")
	}
	if m.session.Mode.IsPlan() {
		return m.cancelPlanMode()
	}

	sessionID := m.session.ID
	mode := session.ModePlan

	return func() tuiloop.Msg {
		updated, err := m.com.Workspace.SetSessionMode(context.TODO(), sessionID, mode)
		if err != nil {
			return util.ReportError(err)()
		}
		return planModeToggledMsg{session: updated}
	}
}

func (m *UI) cancelPlanMode() tuiloop.Cmd {
	if m.session == nil {
		return util.ReportWarn("Start a session before cancelling plan mode")
	}
	sessionID := m.session.ID
	return func() tuiloop.Msg {
		updated, err := m.com.Workspace.SetSessionMode(context.TODO(), sessionID, session.ModeDefault)
		if err != nil {
			return util.ReportError(err)()
		}
		return planModeToggledMsg{session: updated}
	}
}

func (m *UI) toggleCompactMode() tuiloop.Cmd {
	m.forceCompactMode = !m.forceCompactMode
	m.forceSidebar = !m.forceCompactMode

	err := m.com.Workspace.SetCompactMode(config.ScopeGlobal, m.forceCompactMode)
	if err != nil {
		return util.ReportError(err)
	}

	m.updateLayoutAndSize()

	return nil
}

// updateLayoutAndSize updates the layout and sizes of UI components.
func (m *UI) updateLayoutAndSize() {
	// Determine if we should be in compact mode
	if m.state == uiChat {
		if m.forceCompactMode {
			m.isCompact = true
		} else if !m.forceSidebar && (m.width < compactModeWidthBreakpoint || m.height < compactModeHeightBreakpoint) {
			m.isCompact = true
		} else {
			m.isCompact = false
		}
	}

	// First pass sizes components from the current textarea height.
	m.layout = m.generateLayout(m.width, m.height)
	prevHeight := m.textarea.Height()
	m.updateSize()

	// SetWidth can change textarea height due to soft-wrap recalculation.
	// If that happens, run one reconciliation pass with the new height.
	if m.textarea.Height() != prevHeight {
		m.layout = m.generateLayout(m.width, m.height)
		m.updateSize()
	}
}

// handleTextareaHeightChange checks whether the textarea height changed and,
// if so, recalculates the layout. When the chat is in follow mode it keeps
// the view scrolled to the bottom. The returned command, if non-nil, must be
// batched by the caller.
func (m *UI) handleTextareaHeightChange(prevHeight int) tuiloop.Cmd {
	if m.textarea.Height() == prevHeight {
		return nil
	}
	m.updateLayoutAndSize()
	if m.state == uiChat && m.chat.Follow() {
		return m.chat.ScrollToBottomAndAnimate()
	}
	return nil
}

// updateTextarea updates the textarea for msg and then reconciles layout if
// the textarea height changed as a result.
func (m *UI) updateTextarea(msg tuiloop.Msg) tuiloop.Cmd {
	return m.updateTextareaWithPrevHeight(msg, m.textarea.Height())
}

// updateTextareaWithPrevHeight is for cases when the height of the layout may
// have changed.
//
// Particularly, it's for cases where the textarea changes before
// textarea.Update is called (for example, SetValue, Reset, and InsertRune). We
// pass the height from before those changes took place so we can compare
// "before" vs "after" sizing and recalculate the layout if the textarea grew
// or shrank.
func (m *UI) updateTextareaWithPrevHeight(msg tuiloop.Msg, prevHeight int) tuiloop.Cmd {
	ta, cmd := m.textarea.Update(msg)
	m.textarea = ta
	return tuiloop.Batch(cmd, m.handleTextareaHeightChange(prevHeight))
}

// updateSize updates the sizes of UI components based on the current layout.
func (m *UI) updateSize() {
	// Set status width
	m.status.SetWidth(m.layout.status.Dx())

	m.chat.SetSize(m.layout.main.Dx(), m.layout.main.Dy())
	m.textarea.MaxHeight = TextareaMaxHeight
	m.textarea.SetWidth(max(1, m.layout.editor.Dx()-2))
	if !m.taskPanelVisible() && m.activeInline == nil {
		availableHeight := max(1, m.layout.editor.Max.Y-m.layout.main.Min.Y-editorHeightMargin-1)
		m.textarea.SetHeight(min(m.textarea.Height(), availableHeight))
	}
	m.renderPills()

	// Handle different app states
	switch m.state {
	case uiChat:
		if !m.isCompact {
			m.cacheSidebarLogo(m.layout.sidebar.Dx())
		}
	}
}

// generateLayout calculates the layout rectangles for all UI components based
// on the current UI state and terminal dimensions.
func (m *UI) generateLayout(w, h int) uiLayout {
	// The screen area we're working with
	area := image.Rect(0, 0, w, h)

	// The help height
	helpHeight := 1
	// The editor height: textarea height + margin for attachments and bottom spacing.
	// When an inline editor is active, use its height instead.
	editorHeight := m.textarea.Height() + editorHeightMargin
	if m.activeInline != nil {
		// The editor content width depends only on terminal width
		// and layout (not on editor height), so passing the current
		// frame's width to Height() keeps layout in sync with the
		// width Draw will use, preventing flicker during fast resize.
		editorWidth := m.editorContentWidth()
		if m.focus == uiFocusEditor {
			editorHeight = m.activeInline.Height(editorWidth)
		} else if qf, ok := m.activeInline.(*dialog.QuestionForm); ok && m.shouldCollapseQuestion(qf) {
			editorHeight = qf.CollapsedHeight() + 1
		} else {
			editorHeight = m.activeInline.Height(editorWidth)
		}
	}
	if m.taskPanelVisible() {
		editorHeight = min(max(9, (h*3+5)/10), max(0, h-5))
	}
	// The sidebar width
	sidebarWidth := 34
	// The header height
	const landingHeaderHeight = 4

	var helpKeyMap help.KeyMap = m
	if m.status != nil && m.status.ShowingAll() {
		for _, row := range helpKeyMap.FullHelp() {
			helpHeight = max(helpHeight, len(row))
		}
	}

	// Add app margins
	var appRect, helpRect image.Rectangle
	layout.Vertical(
		layout.Len(area.Dy()-helpHeight),
		layout.Fill(1),
	).Split(area).Assign(&appRect, &helpRect)
	appRect.Min.Y += 1
	appRect.Max.Y -= 1
	helpRect.Min.Y -= 1
	appRect.Min.X += 1
	appRect.Max.X -= 1
	if m.taskPanelVisible() {
		appRect.Max.Y = area.Max.Y
	}

	if slices.Contains([]uiState{uiOnboarding, uiInitialize, uiLanding}, m.state) {
		// extra padding on left and right for these states
		appRect.Min.X += 1
		appRect.Max.X -= 1
	}

	uiLayout := uiLayout{
		area:   area,
		status: helpRect,
	}

	// Handle different app states
	switch m.state {
	case uiOnboarding, uiInitialize:
		// Layout
		//
		// header
		// ------
		// main
		// ------
		// help

		var headerRect, mainRect image.Rectangle
		layout.Vertical(
			layout.Len(landingHeaderHeight),
			layout.Fill(1),
		).Split(appRect).Assign(&headerRect, &mainRect)
		uiLayout.header = headerRect
		uiLayout.main = mainRect

	case uiLanding:
		// Layout
		//
		// header
		// ------
		// main
		// ------
		// editor
		// ------
		// help
		var headerRect, mainRect image.Rectangle
		layout.Vertical(
			layout.Len(landingHeaderHeight),
			layout.Fill(1),
		).Split(appRect).Assign(&headerRect, &mainRect)
		var editorRect image.Rectangle
		layout.Vertical(
			layout.Len(max(0, mainRect.Dy()-editorHeight)),
			layout.Fill(1),
		).Split(mainRect).Assign(&mainRect, &editorRect)
		// Remove extra padding from editor (but keep it for header and main)
		editorRect.Min.X -= 1
		editorRect.Max.X += 1
		uiLayout.header = headerRect
		uiLayout.main = mainRect
		uiLayout.editor = editorRect

	case uiChat:
		if m.isCompact {
			// Layout
			//
			// compact-header
			// ------
			// main
			// ------
			// editor
			// ------
			// help
			const compactHeaderHeight = 1
			var headerRect, mainRect image.Rectangle
			layout.Vertical(
				layout.Len(compactHeaderHeight),
				layout.Fill(1),
			).Split(appRect).Assign(&headerRect, &mainRect)
			detailsHeight := min(sessionDetailsMaxHeight, area.Dy()-1) // One row for the header
			var sessionDetailsArea image.Rectangle
			layout.Vertical(
				layout.Len(detailsHeight),
				layout.Fill(1),
			).Split(appRect).Assign(&sessionDetailsArea, new(image.Rectangle))
			uiLayout.sessionDetails = sessionDetailsArea
			uiLayout.sessionDetails.Min.Y += compactHeaderHeight // adjust for header
			// Add one line gap between header and main content
			mainRect.Min.Y += 1
			var editorRect image.Rectangle
			layout.Vertical(
				layout.Len(max(0, mainRect.Dy()-editorHeight)),
				layout.Fill(1),
			).Split(mainRect).Assign(&mainRect, &editorRect)
			mainRect.Max.X -= 1 // Add padding right
			uiLayout.header = headerRect
			pillsHeight := m.pillsAreaHeight()
			if pillsHeight > 0 {
				pillsHeight = min(pillsHeight, mainRect.Dy())
				var chatRect, pillsRect image.Rectangle
				layout.Vertical(
					layout.Len(mainRect.Dy()-pillsHeight),
					layout.Fill(1),
				).Split(mainRect).Assign(&chatRect, &pillsRect)
				uiLayout.main = chatRect
				uiLayout.pills = pillsRect
			} else {
				uiLayout.main = mainRect
			}
			// Add bottom margin to main
			uiLayout.main.Max.Y -= 1
			uiLayout.editor = editorRect
		} else {
			// Layout
			//
			// ------|---
			// main  |
			// ------| side
			// editor|
			// ----------
			// help

			var mainRect, sideRect image.Rectangle
			layout.Horizontal(
				layout.Len(appRect.Dx()-sidebarWidth),
				layout.Fill(1),
			).Split(appRect).Assign(&mainRect, &sideRect)
			sideRect.Max.X -= 1
			var editorRect image.Rectangle
			layout.Vertical(
				layout.Len(max(0, mainRect.Dy()-editorHeight)),
				layout.Fill(1),
			).Split(mainRect).Assign(&mainRect, &editorRect)
			mainRect.Max.X -= 1 // Add padding right
			uiLayout.sidebar = sideRect
			pillsHeight := m.pillsAreaHeight()
			if pillsHeight > 0 {
				pillsHeight = min(pillsHeight, mainRect.Dy())
				var chatRect, pillsRect image.Rectangle
				layout.Vertical(
					layout.Len(mainRect.Dy()-pillsHeight),
					layout.Fill(1),
				).Split(mainRect).Assign(&chatRect, &pillsRect)
				uiLayout.main = chatRect
				uiLayout.pills = pillsRect
			} else {
				uiLayout.main = mainRect
			}
			// Add bottom margin to main
			uiLayout.main.Max.Y -= 1
			uiLayout.editor = editorRect
		}
	}

	if m.state == uiLanding || m.state == uiChat {
		uiLayout.editor.Min.X = area.Min.X
		uiLayout.editor.Max.X = area.Max.X - 1
	}
	if m.state == uiChat && !m.isCompact {
		uiLayout.sidebar.Min.Y = area.Min.Y + 1
		uiLayout.sidebar.Max = image.Pt(area.Max.X-1, max(uiLayout.sidebar.Min.Y, uiLayout.editor.Min.Y-1))
	}

	if m.taskPanelVisible() {
		uiLayout.editor.Max = area.Max
		uiLayout.status = image.Rectangle{}
		if len(m.taskPanel.PanelInfoLines()) > 0 {
			uiLayout.pills.Min.X = uiLayout.editor.Min.X
			uiLayout.pills.Max.X = uiLayout.editor.Max.X
			if !m.isCompact {
				uiLayout.sidebar.Max.Y = max(uiLayout.sidebar.Min.Y, uiLayout.pills.Min.Y-1)
			}
		}
	}

	return uiLayout
}

// uiLayout defines the positioning of UI elements.
type uiLayout struct {
	// area is the overall available area.
	area termbuf.Rectangle

	// header is the header shown in special cases
	// e.x when the sidebar is collapsed
	// or when in the landing page
	// or in init/config
	header termbuf.Rectangle

	// main is the area for the main pane. (e.x chat, configure, landing)
	main termbuf.Rectangle

	// pills is the area for the pills panel.
	pills termbuf.Rectangle

	// editor is the area for the editor pane.
	editor termbuf.Rectangle

	// sidebar is the area for the sidebar.
	sidebar termbuf.Rectangle

	// status is the area for the status view.
	status termbuf.Rectangle

	// session details is the area for the session details overlay in compact mode.
	sessionDetails termbuf.Rectangle
}

func (m *UI) openEditor(value string) tuiloop.Cmd {
	tmpfile, err := os.CreateTemp("", "msg_*.md")
	if err != nil {
		return util.ReportError(err)
	}
	tmpPath := tmpfile.Name()
	defer tmpfile.Close() //nolint:errcheck
	if _, err := tmpfile.WriteString(value); err != nil {
		return util.ReportError(err)
	}
	cmd, err := dispatch.Command(
		"crux",
		tmpPath,
		dispatch.AtPosition(
			m.textarea.Line()+1,
			m.textarea.Column()+1,
		),
	)
	if err != nil {
		return util.ReportError(err)
	}
	return tuiloop.ExecProcess(cmd, func(err error) tuiloop.Msg {
		defer func() {
			_ = os.Remove(tmpPath)
		}()

		if err != nil {
			return util.ReportError(err)
		}
		content, err := os.ReadFile(tmpPath)
		if err != nil {
			return util.ReportError(err)
		}
		if len(content) == 0 {
			return util.ReportWarn("Message is empty")
		}
		return openEditorMsg{
			Text: strings.TrimSpace(string(content)),
		}
	})
}

// setEditorPrompt configures the textarea prompt function for the active mode.
func (m *UI) setEditorPrompt(yolo bool) {
	if m.bangMode {
		m.textarea.SetPromptFunc(4, m.bangPromptFunc)
		return
	}
	if m.session != nil && m.session.Mode.IsPlan() {
		m.textarea.SetPromptFunc(4, m.planPromptFunc)
		return
	}
	if yolo {
		m.textarea.SetPromptFunc(4, m.yoloPromptFunc)
		return
	}
	m.textarea.SetPromptFunc(4, m.normalPromptFunc)
}

func (m *UI) toggleDeliveryMode() tuiloop.Cmd {
	if m.deliveryMode == agent.DeliverySteer {
		m.deliveryMode = agent.DeliveryQueue
	} else {
		m.deliveryMode = agent.DeliverySteer
	}
	mode := m.deliveryMode
	previous := m.deliverySaveDone
	done := make(chan struct{})
	m.deliverySaveDone = done
	ws := m.com.Workspace
	return func() tuiloop.Msg {
		defer close(done)
		if previous != nil {
			<-previous
		}
		if err := ws.SetConfigField(config.ScopeGlobal, "options.tui.delivery_mode", string(mode)); err != nil {
			return util.ReportError(fmt.Errorf("failed to save %s delivery preference: %w", mode, err))()
		}
		return nil
	}
}

func (m *UI) deliveryPrompt(queue, steer string) string {
	label := queue
	if m.deliveryMode == agent.DeliverySteer {
		label = steer
	}
	return m.com.Styles.Editor.DeliveryBadges[label].Render()
}

func (m *UI) normalPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		return m.deliveryPrompt("Q", "S")
	}
	if info.Focused {
		return t.Editor.PromptNormalFocused.Render()
	}
	return t.Editor.PromptNormalBlurred.Render()
}

func (m *UI) yoloPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		return m.deliveryPrompt("Yq", "Ys")
	}
	if info.Focused {
		return t.Editor.PromptYoloDotsFocused.Render()
	}
	return t.Editor.PromptYoloDotsBlurred.Render()
}

func (m *UI) planPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		return m.deliveryPrompt("Pq", "Ps")
	}
	if info.Focused {
		return t.Editor.PromptPlanDotsFocused.Render()
	}
	return t.Editor.PromptPlanDotsBlurred.Render()
}

// bangPromptFunc returns the bang mode editor prompt style with Turtle-colored
// icon and dots.
func (m *UI) bangPromptFunc(info textarea.PromptInfo) string {
	t := m.com.Styles
	if info.LineNumber == 0 {
		if info.Focused {
			return t.Editor.PromptBangIconFocused.Render()
		}
		return t.Editor.PromptBangIconBlurred.Render()
	}
	if info.Focused {
		return t.Editor.PromptBangDotsFocused.Render()
	}
	return t.Editor.PromptBangDotsBlurred.Render()
}

// closeCompletions closes the completions popup and resets state.
func (m *UI) closeCompletions() {
	m.completionsOpen = false
	m.completionsQuery = ""
	m.completionsStartIndex = 0
	m.completions.Close()
}

// insertCompletionText replaces the @query in the textarea with the given text.
// Returns false if the replacement cannot be performed.
func (m *UI) insertCompletionText(text string) bool {
	value := m.textarea.Value()
	if m.completionsStartIndex > len(value) {
		return false
	}

	word := m.textareaWord()
	endIdx := min(m.completionsStartIndex+len(word), len(value))
	newValue := value[:m.completionsStartIndex] + text + value[endIdx:]
	m.textarea.SetValue(newValue)
	m.textarea.MoveToEnd()
	m.textarea.InsertRune(' ')
	return true
}

// openCommandCompletions inserts the typed "/" into the textarea and
// opens the inline slash-command completions popup, listing every
// available command (system, user, and MCP prompts). Items are built
// synchronously so the popup appears on the same frame as the
// keystroke.
func (m *UI) openCommandCompletions() tuiloop.Cmd {
	var sessionID string
	hasSession := m.hasSession()
	if hasSession {
		sessionID = m.session.ID
	}
	hasTodos := hasSession && hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue > 0

	cmdsDialog, err := dialog.NewCommands(m.com, sessionID, hasSession, hasTodos, hasQueue, m.customCommands, m.mcpPrompts)
	if err != nil {
		return util.ReportError(err)
	}
	cmdsDialog.SetWindowWidth(m.width)

	items := cmdsDialog.AllItems()
	values := make([]completions.CommandCompletionValue, 0, len(items))
	m.commandCompletionActions = make(map[string]dialog.Action, len(items))
	for _, item := range items {
		values = append(values, completions.CommandCompletionValue{
			ID:    item.ID(),
			Title: item.Title(),
		})
		m.commandCompletionActions[item.ID()] = item.Action()
	}

	prevHeight := m.textarea.Height()
	m.textarea.InsertString("/")

	m.completionsOpen = true
	m.completionsQuery = ""
	m.completionsStartIndex = 0
	m.completionsPositionStart = m.completionsPosition()
	m.completions.SetCommandItems(values)

	return m.handleTextareaHeightChange(prevHeight)
}

// runCommandCompletion dispatches the action for the selected command
// completion and clears the slash query from the textarea.
func (m *UI) runCommandCompletion(id string) tuiloop.Cmd {
	action, ok := m.commandCompletionActions[id]
	if !ok {
		return nil
	}
	m.textarea.Reset()
	m.promptHistory.draft = ""
	return m.handleDialogAction(action)
}

// insertFileCompletion inserts the selected file path into the textarea,
// replacing the @query, and adds the file as an attachment.
func (m *UI) insertFileCompletion(path string) tuiloop.Cmd {
	prevHeight := m.textarea.Height()
	if !m.insertCompletionText(path) {
		return nil
	}
	heightCmd := m.handleTextareaHeightChange(prevHeight)

	fileCmd := func() tuiloop.Msg {
		absPath, err := fsext.CanonicalPath(path)
		if err != nil {
			return util.ReportError(err)
		}

		if m.hasSession() {
			// Skip attachment if file was already read and hasn't been modified.
			lastRead := m.com.Workspace.FileTrackerLastReadTime(context.Background(), m.session.ID, absPath)
			if !lastRead.IsZero() {
				if info, err := os.Stat(path); err == nil && !info.ModTime().After(lastRead) {
					return nil
				}
			}
		} else if slices.Contains(m.sessionFileReads, absPath) {
			return nil
		}

		m.sessionFileReads = append(m.sessionFileReads, absPath)

		// Add file as attachment.
		content, err := os.ReadFile(absPath)
		if err != nil {
			// If it fails, let the LLM handle it later.
			return nil
		}

		return message.Attachment{
			FilePath: absPath,
			FileName: filepath.Base(path),
			MimeType: mimeOf(content),
			Content:  content,
		}
	}
	return tuiloop.Batch(heightCmd, fileCmd)
}

// insertMCPResourceCompletion inserts the selected resource into the textarea,
// replacing the @query, and adds the resource as an attachment.
func (m *UI) insertMCPResourceCompletion(item completions.ResourceCompletionValue) tuiloop.Cmd {
	displayText := cmp.Or(item.Title, item.URI)

	prevHeight := m.textarea.Height()
	if !m.insertCompletionText(displayText) {
		return nil
	}
	heightCmd := m.handleTextareaHeightChange(prevHeight)

	resourceCmd := func() tuiloop.Msg {
		contents, err := m.com.Workspace.ReadMCPResource(
			context.Background(),
			item.MCPName,
			item.URI,
		)
		if err != nil {
			slog.Warn("Failed to read MCP resource", "uri", item.URI, "error", err)
			return nil
		}
		if len(contents) == 0 {
			return nil
		}

		content := contents[0]
		var data []byte
		if content.Text != "" {
			data = []byte(content.Text)
		} else if len(content.Blob) > 0 {
			data = content.Blob
		}
		if len(data) == 0 {
			return nil
		}

		mimeType := cmp.Or(content.MIMEType, item.MIMEType)
		if detected := http.DetectContentType(data); strings.HasPrefix(detected, "image/") {
			mimeType = detected
		}
		if mimeType == "" {
			mimeType = "text/plain"
		}

		return message.Attachment{
			FilePath:    cmp.Or(content.URI, item.URI),
			SourcePaths: content.SourcePaths,
			FileName:    displayText,
			MimeType:    mimeType,
			Content:     data,
		}
	}
	return tuiloop.Batch(heightCmd, resourceCmd)
}

// completionsPosition returns the X and Y position for the completions popup.
func (m *UI) completionsPosition() image.Point {
	cur := m.textarea.Cursor()
	if cur == nil {
		return image.Point{
			X: m.layout.editor.Min.X,
			Y: m.layout.editor.Min.Y,
		}
	}
	return image.Point{
		X: cur.X + m.layout.editor.Min.X + 1,
		Y: m.layout.editor.Min.Y + cur.Y,
	}
}

// textareaWord returns the current word at the cursor position.
func (m *UI) textareaWord() string {
	return m.textarea.Word()
}

// isWhitespace returns true if the byte is a whitespace character.
func isWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// isAgentBusy returns true if the agent coordinator exists and is currently
// busy processing a request. It only reads the memoized state (it runs in
// per-message paths like the textarea placeholder, where a workspace probe
// would be an HTTP round-trip per keystroke in client/server mode); the
// value is refreshed off-thread, see workspace_cache.go.
func (m *UI) isAgentBusy() bool {
	if m.bangCancel != nil {
		return true
	}
	return m.agentBusyCache.val
}

// hasSession returns true if there is an active session with a valid ID.
func (m *UI) hasSession() bool {
	return m.session != nil && m.session.ID != ""
}

// CurrentSession returns the active session, or nil when there is none.
// It is safe to call after the TUI has exited.
func (m *UI) CurrentSession() *session.Session {
	return m.session
}

// mimeOf detects the MIME type of the given content.
func mimeOf(content []byte) string {
	mimeBufferSize := min(512, len(content))
	return http.DetectContentType(content[:mimeBufferSize])
}

var readyPlaceholders = [...]string{
	"Ready!",
	"Ready...",
	"Ready?",
	"Ready for instructions",
}

var workingPlaceholders = [...]string{
	"Working!",
	"Working...",
	"Brrrrr...",
	"Prrrrrrrr...",
	"Processing...",
	"Thinking...",
}

// randomizePlaceholders selects random placeholder text for the textarea's
// ready and working states.
func (m *UI) randomizePlaceholders() {
	m.workingPlaceholder = workingPlaceholders[rand.Intn(len(workingPlaceholders))]
	m.readyPlaceholder = readyPlaceholders[rand.Intn(len(readyPlaceholders))]
}

// renderEditorView renders the editor view with attachments if any.
func (m *UI) renderEditorView(width int) string {
	label := activityStatusLabel(m.activityStatus)
	statusWidth := 0
	if label != "" {
		statusWidth = min(ansi.StringWidth(label)+1, max(0, width-2))
	}
	var attachmentsView string
	if m.attachments != nil && len(m.attachments.List()) > 0 {
		attachmentsView = m.attachments.Render(max(width-2-statusWidth, 0))
	}
	accent := m.editorAccent()
	background := m.com.Styles.Editor.Background
	frame := termstyle.NewStyle().Foreground(accent).Background(background)
	innerWidth := max(0, width-2)
	top := frame.Render("╭") + renderEditorFrameLine(innerWidth, attachmentsView, label, "─", accent, background) + frame.Render("╮")
	bottom := frame.Render("╰") + renderEditorFrameLine(innerWidth, m.taskStatusTab(), "", "─", accent, background) + frame.Render("╯")
	body := strings.Split(paintEditorBody(m.textarea.View(), innerWidth, background), "\n")
	for i, line := range body {
		body[i] = ansi.Truncate(frame.Render("│")+line+frame.Render("│"), max(0, width), "")
	}
	return strings.Join([]string{
		ansi.Truncate(top, max(0, width), ""),
		strings.Join(body, "\n"),
		ansi.Truncate(bottom, max(0, width), ""),
	}, "\n")
}

// cacheSidebarLogo renders and caches the sidebar logo at the specified width.
func (m *UI) cacheSidebarLogo(width int) {
	m.sidebarLogo = renderLogo(m.com.Styles, true, true, max(width-4, 1), m.sidebarBrand())
}

// applyThemeForProvider swaps the active theme to the one associated with
// the given provider, but only when that theme differs from the one
// already applied. Most providers share a single theme, so re-selecting a
// model from the same theme family would otherwise pay the full cost of
// invalidating the markdown renderer cache and re-rendering the entire
// transcript for no visible change.
func (m *UI) applyThemeForProvider(providerID string) {
	// Update provider branding for the wordmark (header + sidebar logos)
	// even when the theme itself does not change.
	brand := m.brandForProvider(providerID)
	brandChanged := !brandEqual(m.brand, brand)
	if brandChanged {
		m.brand = brand
		m.header.setBrand(brand)
		if m.layout.sidebar.Dx() > 0 {
			m.cacheSidebarLogo(m.layout.sidebar.Dx())
		}
	}
	light := m.effectiveLightMode()
	key := styles.ThemeKeyForProviderWithMode(providerID, light)
	if key == m.themeKey && !brandChanged {
		return
	}
	m.themeKey = key
	theme := styles.ThemeForProviderWithMode(providerID, light)
	if brand != nil {
		styles.ApplyBrandAccents(&theme, brand.GradA, brand.GradB, brand.Accent)
	}
	m.applyTheme(theme)
}

// applyTheme replaces the active styles with the given theme, drops the
// shared markdown renderer cache, and refreshes every component that
// caches style data.
func (m *UI) applyTheme(s styles.Styles) {
	*m.com.Styles = s
	common.InvalidateMarkdownRendererCache()
	m.refreshStyles()
}

// refreshStyles pushes the current *m.com.Styles into every subcomponent
// that copies or pre-renders style-dependent values at construction time.
func (m *UI) refreshStyles() {
	t := m.com.Styles
	m.header.refresh()
	if m.layout.sidebar.Dx() > 0 {
		m.cacheSidebarLogo(m.layout.sidebar.Dx())
	}
	m.textarea.SetStyles(t.Editor.Textarea)
	m.completions.SetStyles(t.Completions.Normal, t.Completions.Focused, t.Completions.Match)
	m.attachments.Renderer().SetStyles(
		t.Attachments.Normal,
		t.Attachments.Deleting,
		t.Attachments.Image,
		t.Attachments.Text,
		t.Attachments.Skill,
		t.Attachments.Remove,
	)
	m.todoSpinner.Style = t.Pills.TodoSpinner
	m.status.help.Styles = t.Help
	m.chat.InvalidateRenderCaches()
}

// attachSkill reads a skill's content by ID and returns it as a markdown
// attachment to be added to the attachment toolbar. The user can then
// compose a message and send it with the skill attached.
// The name parameter is used as a fallback when the server does not
// return one.
func (m *UI) attachSkill(skillID, name string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		content, result, err := m.com.Workspace.ReadSkill(context.Background(), skillID)
		if err != nil {
			return util.NewErrorMsg(err)
		}
		fileName := result.Name
		if fileName == "" {
			fileName = name
		}
		return message.Attachment{
			FilePath: fileName,
			FileName: fileName,
			MimeType: "text/markdown",
			Content:  content,
		}
	}
}

// sendMessage sends a message with the given content and attachments.
func (m *UI) sendInitialPrompt() tuiloop.Cmd {
	if m.initialPrompt == "" || m.providerStartupPending || m.state == uiOnboarding || m.state == uiInitialize {
		return nil
	}
	prompt := m.initialPrompt
	m.initialPrompt = ""
	// Route through Update instead of calling sendMessage while commands are
	// being assembled. This keeps session creation ordered with initialization
	// and session-load commands in tea.Sequence.
	return func() tuiloop.Msg { return sendMessageMsg{Content: prompt} }
}

func (m *UI) sendMessage(content string, attachments ...message.Attachment) tuiloop.Cmd {
	if err := m.com.Workspace.AgentReadyErr(); err != nil {
		return util.ReportError(err)
	}
	if err := validateQueuedPromptAttachments(attachments, m.currentImageSourceLimit()); err != nil {
		return util.ReportError(err)
	}

	// Start the turn timer and clear any prior unfocused error progress state.
	m.unfocusedError = false
	common.StartTurn()

	submissionID := uuid.NewString()
	var queuedDraft *queuedPromptDraft
	if len(attachments) > 0 {
		now := time.Now()
		queuedDraft = &queuedPromptDraft{
			attachments:  append([]message.Attachment(nil), attachments...),
			pendingUntil: now.Add(queuedPromptPendingGrace),
			expiresAt:    now.Add(queuedPromptRetention),
		}
	}

	var cmds []tuiloop.Cmd
	if !m.hasSession() {
		newSession, err := m.com.Workspace.CreateSession(context.Background(), "New Session")
		if err != nil {
			return util.ReportError(err)
		}
		// The first message opens the sidebar when the terminal has room,
		// regardless of a saved preference or the previous session's toggle.
		m.forceCompactMode, m.forceSidebar = false, false
		if newSession.ID != "" {
			m.session = &newSession
			cmds = append(cmds, m.loadSession(newSession.ID))
		}
		m.setState(uiChat, m.focus)
	}

	ctx := context.Background()
	cmds = append(cmds, func() tuiloop.Msg {
		for _, path := range m.sessionFileReads {
			m.com.Workspace.FileTrackerRecordRead(ctx, m.session.ID, path)
			m.com.Workspace.LSPStart(ctx, path)
		}
		return nil
	})

	// Capture session ID to avoid race with main goroutine updating m.session.
	sessionID := m.session.ID
	deliveryMode := m.deliveryMode
	// Optimistically mark the agent busy: the prompt we are about to submit
	// either starts a run or is enqueued behind one. This keeps esc pressed
	// right after enter routing to cancelAgent instead of reading a stale
	// idle value; the authoritative state arrives via agentRunSubmittedMsg.
	// Bump the busy/queue generations so any probe started before this
	// optimistic write is discarded rather than reverting us to idle.
	m.agentBusyCache.set(true)
	m.busyFetchGen++
	m.invalidatePromptQueue()
	cmds = append(cmds, func() tuiloop.Msg {
		// AgentRun is fire-and-forget: it returns once the prompt has
		// been accepted (HTTP 202) or synchronously with a validation
		// or transport error. Run failures and cancellation surface
		// through workspace-channel events, not this return value.
		runCtx := agent.WithSubmissionID(context.Background(), submissionID)
		runCtx = agent.WithDeliveryMode(runCtx, deliveryMode)
		err := m.com.Workspace.AgentRun(runCtx, sessionID, content, attachments...)
		if err != nil && !errors.Is(err, context.Canceled) {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("%v", err),
			}
		}
		return agentRunSubmittedMsg{submissionID: submissionID, queuedDraft: queuedDraft}
	})
	return tuiloop.Batch(cmds...)
}

// runShellCommand executes a shell command server-side without triggering
// the LLM. The result is displayed as a tool-style item in the chat.
func (m *UI) runShellCommand(command string) tuiloop.Cmd {
	return m.runShellCommandInternal(command, false)
}

// runShellCommandInternal is the shared implementation for bang-mode shell
// execution. isFirstMessage indicates the command is the first user message
// in a newly created session, which triggers title generation.
func (m *UI) runShellCommandInternal(command string, isFirstMessage bool) tuiloop.Cmd {
	var cmds []tuiloop.Cmd
	if !m.hasSession() {
		newSession, err := m.com.Workspace.CreateSession(context.Background(), "New Session")
		if err != nil {
			return util.ReportError(err)
		}
		// A shell command can also be the first message of a new session.
		m.forceCompactMode, m.forceSidebar = false, false
		if newSession.ID != "" {
			m.session = &newSession
			cmds = append(cmds, m.loadSession(newSession.ID))
		}
		m.setState(uiChat, m.focus)
		// Defer shell execution until loadSessionMsg fires so the chat
		// list is stable before we add items or start streaming.
		m.pendingBangCommand = command
		return tuiloop.Batch(cmds...)
	}

	sessionID := m.session.ID
	contentWidth := min(m.layout.main.Dx()-2, 120)

	// Append a pending shell item immediately so the user sees feedback.
	pendingItem := chat.NewPendingShellItem(m.com.Styles, command)
	m.chat.AppendMessages(pendingItem)
	if cmd := m.chat.ScrollToBottomAndAnimate(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := pendingItem.StartAnimation(); cmd != nil {
		cmds = append(cmds, cmd)
	}

	// Stream output via channel. The progress callback writes chunks
	// to streamCh; a reader cmd converts them to shellStreamMsg values.
	streamCh := make(chan string, 64)
	pendingID := pendingItem.ID()

	onProgress := func(chunk string) {
		select {
		case streamCh <- chunk:
		default:
			// Drop if UI can't keep up.
		}
	}

	// Reader cmd: drains streamCh into shellStreamMsg until closed.
	cmds = append(cmds, func() tuiloop.Msg {
		chunk, ok := <-streamCh
		if !ok {
			return nil
		}
		return shellStreamMsg{PendingID: pendingID, Chunk: chunk, streamCh: streamCh}
	})

	ctx, cancel := context.WithCancel(context.Background())
	m.bangCancel = cancel

	cmds = append(cmds, func() tuiloop.Msg {
		resp, err := m.com.Workspace.AgentRunShellCommand(ctx, sessionID, command, contentWidth, onProgress, isFirstMessage)
		close(streamCh)
		if err != nil && !errors.Is(err, context.Canceled) {
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  fmt.Sprintf("shell: %v", err),
			}
		}
		exitCode := resp.ExitCode
		if errors.Is(err, context.Canceled) {
			exitCode = 130 // conventional SIGINT exit code
		}
		return shellResultMsg{
			PendingID: pendingID,
			Command:   command,
			Output:    resp.Output,
			ExitCode:  exitCode,
		}
	})
	return tuiloop.Batch(cmds...)
}

const rewindEscTimerDuration = 2 * time.Second

// promptSuggestionDebounce is how long the editor must sit empty and
// idle before a prompt suggestion is fetched.
const promptSuggestionDebounce = 1 * time.Second

// promptSuggestionTickCmd fires the suggestion debounce timer.
func promptSuggestionTickCmd(gen int) tuiloop.Cmd {
	return tuiloop.Tick(promptSuggestionDebounce, func(time.Time) tuiloop.Msg {
		return promptSuggestionTickMsg{gen: gen}
	})
}

// canShowPromptSuggestion reports whether the AI prompt suggestion may
// be shown or fetched right now: chat state, editor focused and empty,
// agent ready and idle, no bang mode, no open completions or dialogs.
func (m *UI) canShowPromptSuggestion() bool {
	return m.state == uiChat &&
		m.hasSession() &&
		m.focus == uiFocusEditor &&
		m.textarea.Value() == "" &&
		!m.bangMode &&
		!m.completionsOpen &&
		!m.dialog.HasDialogs() &&
		m.agentReady &&
		!m.isAgentBusy()
}

// suggestionPlaceholder renders the predicted next message as
// placeholder text with an accept hint.
//
// The textarea only applies the dim placeholder style to the first
// wrapped line (continuation lines inherit the cursor-line style), so
// wrapped lines would otherwise look like real input. To avoid that,
// wrap here and bake the placeholder color into every line after the
// first; the textarea's wrapping is ANSI-aware, so the styling
// survives.
func (m *UI) suggestionPlaceholder() string {
	text := m.promptSuggestion + "  (tab to accept)"

	width := m.textarea.Width()
	// Account for the cursor cell the textarea renders over the first
	// grapheme of the placeholder.
	if width <= 1 || ansi.StringWidth(text) <= width-1 {
		return text
	}

	wrapped := ansi.Hardwrap(ansi.Wordwrap(text, width-1, ""), width-1, true)
	lines := strings.Split(wrapped, "\n")
	if len(lines) < 2 {
		return text
	}

	style := m.com.Styles.Editor.Textarea.Focused.Placeholder
	for i := 1; i < len(lines); i++ {
		lines[i] = style.Render(lines[i])
	}
	return strings.Join(lines, "\n")
}

// invalidatePromptSuggestion drops the current suggestion and cancels
// any in-flight fetch.
func (m *UI) invalidatePromptSuggestion() {
	if m.promptSuggestionCancel != nil {
		m.promptSuggestionCancel()
		m.promptSuggestionCancel = nil
	}
	m.promptSuggestion = ""
	m.promptSuggestionPending = false
	m.promptSuggestionDone = false
	m.promptSuggestionGen++
}

// rewindEscTimerCmd creates a command that expires the double-escape
// rewind window.
func rewindEscTimerCmd() tuiloop.Cmd {
	return tuiloop.Tick(rewindEscTimerDuration, func(time.Time) tuiloop.Msg {
		return rewindEscTimerExpiredMsg{}
	})
}

// openRewindDialog opens the rewind dialog for the current session.
func (m *UI) openRewindDialog() tuiloop.Cmd {
	if !m.hasSession() {
		return nil
	}
	if m.dialog.ContainsDialog(dialog.RewindID) {
		m.dialog.BringToFront(dialog.RewindID)
		return nil
	}
	d, err := dialog.NewRewind(m.com, m.session.ID)
	if err != nil {
		return util.ReportError(err)
	}
	m.dialog.OpenDialog(d)
	return nil
}

func (m *UI) changedSessionDiffFiles() []dialog.DiffFile {
	var files []dialog.DiffFile
	for _, f := range m.sessionFiles {
		if !f.Created && f.Additions == 0 && f.Deletions == 0 {
			continue
		}
		path := f.LatestVersion.Path
		if path == "" {
			path = f.FirstVersion.Path
		}
		files = append(files, dialog.DiffFile{
			Path:      path,
			Before:    f.FirstVersion.Content,
			After:     f.LatestVersion.Content,
			Created:   f.Created,
			Additions: f.Additions,
			Deletions: f.Deletions,
		})
	}
	return files
}

func (m *UI) openDiffDialog(index int) tuiloop.Cmd {
	if !m.hasSession() {
		return nil
	}
	files := m.changedSessionDiffFiles()
	if len(files) == 0 {
		return util.ReportInfo("No modified files in this session")
	}
	if m.dialog.ContainsDialog(dialog.DiffID) {
		m.dialog.CloseDialog(dialog.DiffID)
	}
	m.dialog.OpenDialog(dialog.NewDiff(m.com, files, index))
	return nil
}

func validateQueuedPromptAttachments(items []message.Attachment, maxImageSourceBytes int64) error {
	if len(items) > queuedPromptMaxAttachments {
		return fmt.Errorf("queued prompts support at most %d attachments", queuedPromptMaxAttachments)
	}
	total := 0
	for _, item := range items {
		limit := imageattachment.MaxSourceBytes
		if strings.HasPrefix(strings.ToLower(item.MimeType), "image/") {
			limit = maxImageSourceBytes
		}
		if int64(len(item.Content)) > limit {
			return fmt.Errorf("attachment %q exceeds the %d-byte queued-prompt limit", item.FileName, limit)
		}
		total += len(item.Content)
		if total > queuedPromptMaxBytes {
			return fmt.Errorf("queued prompt attachments exceed the %d MiB aggregate limit", queuedPromptMaxBytes/(1024*1024))
		}
	}
	return nil
}

func queuedPromptText(items []agent.QueuedPrompt) string {
	prompts := make([]string, len(items))
	for i, item := range items {
		prompts[i] = item.Prompt
	}
	return strings.Join(prompts, "\n\n")
}

func (m *UI) reconcileQueuedDrafts(prompts []agent.QueuedPrompt, now time.Time) {
	queued := make(map[string]struct{}, len(prompts))
	for _, prompt := range prompts {
		if prompt.SubmissionID != "" {
			queued[prompt.SubmissionID] = struct{}{}
		}
	}
	for submissionID, draft := range m.promptQueueDrafts {
		_, present := queued[submissionID]
		if present {
			draft.confirmed = true
		} else if draft.confirmed || draft.pendingUntil.IsZero() || !now.Before(draft.pendingUntil) {
			delete(m.promptQueueDrafts, submissionID)
			continue
		}
		if !draft.expired && !draft.expiresAt.IsZero() && !now.Before(draft.expiresAt) {
			draft.attachments = nil
			draft.expired = true
			m.promptQueueDrafts[submissionID] = draft
		}
	}
	if len(m.promptQueueDrafts) == 0 {
		m.promptQueueDrafts = nil
	}
}

// cancelAgent handles the cancel key press: a single escape cancels
// the running agent (or clears the prompt queue when one is pending).
func (m *UI) cancelAgent() tuiloop.Cmd {
	if !m.hasSession() {
		return nil
	}

	// Gate on the memoized ready state: esc is a hot key and AgentIsReady
	// is a synchronous HTTP round-trip in client/server mode.
	if !m.agentReady {
		return nil
	}

	// Queued prompts pending: esc clears the queue. Decide from the cached
	// count (event-driven) instead of a synchronous workspace probe.
	if m.promptQueue > 0 {
		prevHeight := m.textarea.Height()
		queued := queuedPromptText(m.promptQueueItems)
		m.reconcileQueuedDrafts(m.promptQueueItems, time.Now())
		var restoredAttachments []message.Attachment
		expiredAttachments := false
		for _, prompt := range m.promptQueueItems {
			draft, ok := m.promptQueueDrafts[prompt.SubmissionID]
			if !ok {
				continue
			}
			restoredAttachments = append(restoredAttachments, draft.attachments...)
			expiredAttachments = expiredAttachments || draft.expired
		}
		m.attachments.Prepend(restoredAttachments...)
		if draft := m.textarea.Value(); draft != "" {
			if queued != "" {
				queued += "\n\n"
			}
			queued += draft
		}
		m.textarea.SetValue(queued)
		m.textarea.MoveToEnd()
		m.syncBangModeFromTextarea()
		m.com.Workspace.AgentClearQueue(m.session.ID)
		m.promptQueue = 0
		m.promptQueueItems = nil
		m.promptQueueDrafts = nil
		m.promptQueueCheckedAt = time.Now()
		// Bump the queue generation so a fetch started before this clear
		// cannot land and repopulate the pill we just emptied.
		m.invalidatePromptQueue()
		m.updateLayoutAndSize()
		resize := m.handleTextareaHeightChange(prevHeight)
		if expiredAttachments {
			return tuiloop.Batch(resize, util.ReportWarn("Queued attachment retention expired; prompt text was restored without those attachments"))
		}
		return resize
	}

	// Cancel a running bang command if one is in progress.
	if m.bangCancel != nil {
		m.bangCancel()
		m.bangCancel = nil
	}

	m.com.Workspace.AgentCancel(m.session.ID)
	// Stop the spinning todo indicator and drop the memoized busy
	// state the cancel just changed; the pill re-renders now from
	// last-known state and again when the off-thread refresh (and
	// the agent's own events) land.
	m.todoIsSpinning = false
	m.invalidateBusyCaches()
	m.renderPills()
	return m.dispatchBusyRefresh()
}

// openDialog opens a dialog by its ID.
func (m *UI) openDialog(id string) tuiloop.Cmd {
	var cmds []tuiloop.Cmd
	switch id {
	case dialog.SessionsID:
		if cmd := m.openSessionsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ProvidersID, dialog.ProviderStudioID:
		if cmd := m.openProvidersDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.SettingsID:
		if cmd := m.openSettingsDialog(dialog.SettingsTabGeneral); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ServerConnectionsID:
		if cmd := m.openServerConnectionsDialog(dialog.ServerTabConnections); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.InstructionsID:
		if cmd := m.openInstructionsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ModelsID:
		if cmd := m.openModelsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.CommandsID:
		if cmd := m.openCommandsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ReasoningID:
		if cmd := m.openReasoningDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.RewindID:
		if cmd := m.openRewindDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.DiffID:
		if cmd := m.openDiffDialog(0); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.NotificationsID:
		if cmd := m.openNotificationsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.ErrorsID:
		m.openErrorsDialog()
	case dialog.ProjectsID:
		if cmd := m.openProjectsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.TmuxSessionsID:
		if cmd := m.openTmuxSessionsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.TasksID:
		if cmd := m.openTasksDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.CodebaseIndexID:
		if cmd := m.openCodebaseIndexDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.PathTranslationID:
		if cmd := m.openWorkspaceEditor("session-privacy"); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.WorkspaceSettingsID:
		m.dialog.CloseDialog(dialog.SettingsID)
		m.dialog.CloseDialog(dialog.WorkspaceSettingsID)
		settings := dialog.NewWorkspaceSettings(m.com)
		if m.hasSession() {
			settings.SetWorkspaceSession(m.session.ID)
		}
		m.dialog.OpenDialog(settings)
		cmds = append(cmds, settings.InitialCmd())
	case dialog.SummarizationID:
		if cmd := m.openSettingsDialog(dialog.SettingsTabSummarization); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.MCPServersID:
		if cmd := m.openWorkspaceEditor("mcp"); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.AgentDefinitionsID:
		if cmd := m.openAgentDefinitionsDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.FilePickerID:
		if cmd := m.openFilesDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.QuitID:
		if cmd := m.openQuitDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.LoginID:
		if cmd := m.openLoginDialog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	case dialog.AuthenticationHistoryID:
		cmds = append(cmds, m.openAuthenticationHistory())
	case dialog.SavedAuthenticationID:
		cmds = append(cmds, m.openSavedAuthentication())
	case dialog.LogoutID:
		cmds = append(cmds, m.openAuthenticationAccounts(true))
	case dialog.AccountSwitcherID:
		cmds = append(cmds, m.openAuthenticationAccounts(false))
	default:
		break
	}
	return tuiloop.Batch(cmds...)
}

// openQuitDialog opens the quit confirmation dialog.
func (m *UI) openQuitDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.QuitID) {
		// Bring to front
		m.dialog.BringToFront(dialog.QuitID)
		return nil
	}

	quitDialog := dialog.NewQuit(m.com)
	m.dialog.OpenDialog(quitDialog)
	return nil
}

// openLoginDialog opens the OAuth login dialog.
func (m *UI) openLoginDialog() tuiloop.Cmd {
	return m.openOAuthAuthentication(nil, nil)
}

// openModelsDialog opens the models dialog.
func (m *UI) openModelsDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.ModelsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.ModelsID)
		return nil
	}

	isOnboarding := m.state == uiOnboarding
	modelsDialog, err := dialog.NewModels(m.com, isOnboarding)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(modelsDialog)

	return nil
}

// openProvidersDialog opens the unified full-screen Provider Studio dialog.
// Always recreates the dialog so it reflects the latest config state.
func (m *UI) openProvidersDialog() tuiloop.Cmd {
	m.dialog.CloseDialog(dialog.ProvidersID)
	m.dialog.CloseDialog(dialog.ProviderStudioID)
	studio := dialog.NewProviderStudio(m.com, m.state == uiOnboarding)
	m.dialog.OpenDialog(studio)
	return studio.InitialCmd()
}

// openSettingsDialog opens the unified full-screen Settings & Stats dialog on
// the requested tab, recreating it so it always reflects current config state.
func (m *UI) openSettingsDialog(tab dialog.SettingsTab) tuiloop.Cmd {
	m.dialog.CloseDialog(dialog.SettingsID)
	m.dialog.CloseDialog(dialog.SummarizationID)
	m.dialog.CloseDialog(dialog.WorkspaceSettingsID)
	settings := dialog.NewSettings(m.com, tab)
	m.dialog.OpenDialog(settings)
	return settings.InitialCmd()
}

// openServerConnectionsDialog opens the full-screen Server & Connections hub
// on the requested tab.
func (m *UI) openServerConnectionsDialog(tab dialog.ServerConnectionsTab) tuiloop.Cmd {
	if prev, ok := m.dialog.Dialog(dialog.ServerConnectionsID).(*dialog.ServerConnections); ok && prev != nil {
		prev.CloseResources()
	}
	m.dialog.CloseDialog(dialog.ServerConnectionsID)
	dlg := dialog.NewServerConnections(m.com, tab)
	m.dialog.OpenDialog(dlg)
	return dlg.InitialCmd()
}

// RequestedSwitch returns the backend/workspace switch target requested by the
// user inside the TUI, or nil if the user simply exited.
func (m *UI) RequestedSwitch() *WorkspaceSwitchTarget {
	return m.requestedSwitch
}

func (m *UI) authenticateStudioProvider(action dialog.ActionProviderStudioAuth) tuiloop.Cmd {
	cfg := m.com.Config()
	if cfg == nil {
		return util.ReportError(errors.New("configuration not found"))
	}
	providers, _ := config.Providers(cfg)
	var target catalog.Provider
	found := false
	for _, p := range providers {
		if string(p.ID) == action.ProviderID {
			target = p
			found = true
			break
		}
	}
	if !found {
		if pc, ok := cfg.Providers.Get(action.ProviderID); ok {
			target = pc.ToProvider()
			found = true
		}
	}
	if !found || len(target.Models) == 0 {
		return m.openModelsDialog()
	}
	modelID := target.DefaultLargeModelID
	if modelID == "" {
		modelID = target.Models[0].ID
	}
	owner, ownerSet := cfg.ProviderOwner(action.ProviderID)
	if !ownerSet && action.OwnerSet {
		owner, ownerSet = action.Owner, true
	}
	selection := dialog.ActionSelectModel{
		Provider:         target,
		Model:            config.SelectedModel{Provider: action.ProviderID, Model: modelID},
		ModelType:        config.SelectedModelTypeLarge,
		ProviderOwner:    owner,
		ProviderOwnerSet: ownerSet,
		ReAuthenticate:   true,
	}
	return m.handleSelectModel(selection)
}

// openInstructionsDialog opens the instructions toggle dialog.
func (m *UI) openInstructionsDialog() tuiloop.Cmd {
	m.dialog.CloseDialog(dialog.InstructionsID)
	instructions := dialog.NewInstructions(m.com)
	m.dialog.OpenDialog(instructions)
	return instructions.LoadRuntimeControls()
}

// openCommandsDialog opens the commands dialog.
func (m *UI) openCommandsDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.CommandsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.CommandsID)
		return nil
	}

	var sessionID string
	hasSession := m.hasSession()
	if hasSession {
		sessionID = m.session.ID
	}
	hasTodos := hasSession && hasIncompleteTodos(m.session.Todos)
	hasQueue := m.promptQueue > 0

	commands, err := dialog.NewCommands(m.com, sessionID, hasSession, hasTodos, hasQueue, m.customCommands, m.mcpPrompts)
	if err != nil {
		return util.ReportError(err)
	}
	commands.SetWindowWidth(m.width)

	m.dialog.OpenDialog(commands)

	return commands.InitialCmd()
}

// openReasoningDialog opens the reasoning effort dialog.
func (m *UI) openReasoningDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.ReasoningID) {
		m.dialog.BringToFront(dialog.ReasoningID)
		return nil
	}

	reasoningDialog, err := dialog.NewReasoning(m.com)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(reasoningDialog)
	return nil
}

func (m *UI) openNotificationsDialog() tuiloop.Cmd {
	cmd := m.openSettingsDialog(dialog.SettingsTabGeneral)
	if settings, ok := m.dialog.DialogLast().(*dialog.Settings); ok {
		settings.FocusNotifications()
	}
	return cmd
}

// recordError keeps the full text of a reported error so the status line's
// truncated rendering can be expanded and copied later.
func (m *UI) recordError(message string) {
	m.recordErrorRecord(dialog.ErrorRecord{Time: time.Now(), Message: message})
}

// recordStatusProblem is the single capture point for everything the
// status line shows as an error or warning, whichever code path set it.
func (m *UI) recordStatusProblem(msg util.InfoMsg) {
	text := msg.Msg
	if msg.Type == util.InfoTypeWarn {
		text = "warning: " + text
	}
	m.recordError(text)
}

// recordMessageError captures the error banner of an assistant message
// (provider failures, HTTP errors from the server, refusals) so the full
// text is available in the Recent Errors dialog. Updates to the same
// message replace the earlier record.
func (m *UI) recordMessageError(msg *message.Message) {
	if msg == nil || msg.Role != message.Assistant {
		return
	}
	finish := msg.FinishPart()
	if finish == nil {
		return
	}
	switch finish.Reason {
	case message.FinishReasonError, message.FinishReasonContentFilter:
	default:
		return
	}
	text := strings.TrimSpace(finish.Message)
	if details := strings.TrimSpace(finish.Details); details != "" {
		if text == "" {
			text = details
		} else {
			text += "\n" + details
		}
	}
	if text == "" {
		text = string(finish.Reason)
	}
	at := time.Now()
	if finish.Time > 0 {
		at = time.Unix(finish.Time, 0)
	}
	if m.terminalBlurred {
		m.unfocusedError = true
	}
	m.recordErrorRecord(dialog.ErrorRecord{Time: at, Message: text, Key: "message:" + msg.ID})
}

func (m *UI) recordErrorRecord(record dialog.ErrorRecord) {
	if record.Key != "" {
		for i := range m.recentErrors {
			if m.recentErrors[i].Key == record.Key {
				if m.recentErrors[i].Message == record.Message {
					return
				}
				m.recentErrors = append(m.recentErrors[:i], m.recentErrors[i+1:]...)
				break
			}
		}
	}
	m.recentErrors = append(m.recentErrors, record)
	if len(m.recentErrors) > dialog.MaxRecentErrors {
		m.recentErrors = m.recentErrors[len(m.recentErrors)-dialog.MaxRecentErrors:]
	}
	if existing, ok := m.dialog.Dialog(dialog.ErrorsID).(*dialog.Errors); ok {
		existing.SetRecords(m.recentErrors)
	}
}

func (m *UI) openErrorsDialog() {
	if m.dialog.ContainsDialog(dialog.ErrorsID) {
		m.dialog.BringToFront(dialog.ErrorsID)
		return
	}
	m.dialog.OpenDialog(dialog.NewErrors(m.com, m.recentErrors))
}

func (m *UI) openProjectsDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.ProjectsID) {
		m.dialog.BringToFront(dialog.ProjectsID)
		return nil
	}
	projectsDialog := dialog.NewProjects(m.com)
	m.dialog.OpenDialog(projectsDialog)
	return projectsDialog.InitialCmd()
}

func (m *UI) openTmuxSessionsDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.TmuxSessionsID) {
		m.dialog.BringToFront(dialog.TmuxSessionsID)
		return nil
	}
	sessionsDialog := dialog.NewTmuxSessions(m.com)
	m.dialog.OpenDialog(sessionsDialog)
	return sessionsDialog.InitialCmd()
}

func (m *UI) openTasksIfPresent() tuiloop.Cmd {
	if m.taskPanel != nil {
		return m.openTasksDialog()
	}
	m.taskPanelOpenRequest++
	request := m.taskPanelOpenRequest
	m.taskPanelOpenPending = true
	return func() tuiloop.Msg {
		tasks, err := m.com.Workspace.ListTasks(context.Background())
		return tasksAvailabilityMsg{request: request, available: len(tasks) > 0, err: err}
	}
}

func (m *UI) openTasksDialog() tuiloop.Cmd {
	m.cancelTaskPanelOpen()
	if m.taskPanelVisible() {
		return nil
	}
	var cmd tuiloop.Cmd
	if m.taskPanel == nil {
		m.taskPanel = dialog.NewTasksPanel(m.com)
		cmd = wrapTaskPanelCmd(m.taskPanel, m.taskPanel.InitialCmd())
	}
	m.taskPanelHidden = false
	m.textarea.Blur()
	m.chat.Blur()
	m.closeCompletions()
	m.updateLayoutAndSize()
	return cmd
}

func (m *UI) openCodebaseIndexDialog() tuiloop.Cmd {
	return m.openWorkspaceEditor("codebase-index")
}

func (m *UI) openWorkspaceEditor(editor string) tuiloop.Cmd {
	if settings, ok := m.dialog.Dialog(dialog.WorkspaceSettingsID).(*dialog.Settings); ok {
		m.dialog.BringToFront(dialog.WorkspaceSettingsID)
		if action, ok := settings.FocusEditor(editor).(dialog.ActionCmd); ok {
			return action.Cmd
		}
		return nil
	}
	m.dialog.CloseDialog(dialog.SettingsID)
	settings := dialog.NewWorkspaceSettings(m.com)
	if m.hasSession() {
		settings.SetWorkspaceSession(m.session.ID)
	}
	settings.FocusEditor(editor)
	m.dialog.OpenDialog(settings)
	return settings.InitialCmd()
}

func (m *UI) openPathTranslationDialog() tuiloop.Cmd {
	if current, ok := m.dialog.Dialog(dialog.PathTranslationID).(*dialog.PathTranslation); ok {
		if m.hasSession() && current.SessionID() == m.session.ID {
			m.dialog.BringToFront(dialog.PathTranslationID)
			return nil
		}
		m.dialog.CloseDialog(dialog.PathTranslationID)
	}
	if !m.hasSession() {
		if m.pathTranslationOpening {
			return nil
		}
		m.pathTranslationOpening = true
		ws, generation := m.com.Workspace, m.sessionLoadGeneration
		return func() tuiloop.Msg {
			created, err := ws.CreateSession(context.Background(), "New Session")
			return pathTranslationSessionMsg{source: ws, generation: generation, session: created, err: err}
		}
	}
	settings, cmd := dialog.NewPathTranslation(m.com, m.session.ID)
	m.dialog.OpenDialog(settings)
	return cmd
}

func (m *UI) openMCPServersDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.MCPServersID) {
		m.dialog.BringToFront(dialog.MCPServersID)
		return nil
	}

	serversDialog, cmd := dialog.NewMCPServers(m.com)
	m.dialog.OpenDialog(serversDialog)
	return cmd
}

func (m *UI) openAgentDefinitionsDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.AgentDefinitionsID) {
		m.dialog.BringToFront(dialog.AgentDefinitionsID)
		return nil
	}
	d := dialog.NewAgentDefinitions(m.com)
	m.dialog.OpenDialog(d)
	return d.InitialCmd()
}

// openSessionsDialog opens the sessions dialog. If the dialog is already open,
// it brings it to the front. Otherwise, it will list all the sessions and open
// the dialog.
func (m *UI) openSessionsDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.SessionsID) {
		// Bring to front
		m.dialog.BringToFront(dialog.SessionsID)
		return nil
	}

	selectedSessionID := ""
	if m.session != nil {
		selectedSessionID = m.session.ID
	}

	dialog, err := dialog.NewSessions(m.com, selectedSessionID)
	if err != nil {
		return util.ReportError(err)
	}

	m.dialog.OpenDialog(dialog)
	return nil
}

// openFilesDialog opens the file picker dialog.
func (m *UI) openFilesDialog() tuiloop.Cmd {
	if m.dialog.ContainsDialog(dialog.FilePickerID) {
		// Bring to front
		m.dialog.BringToFront(dialog.FilePickerID)
		return nil
	}

	filePicker, cmd := dialog.NewFilePicker(m.com, m.currentImageExtensions(), m.currentImageSourceLimit())
	filePicker.SetImageCapabilities(&m.caps)
	m.dialog.OpenDialog(filePicker)
	return cmd
}

// openPermissionsDialog opens the permissions dialog for a permission request.
func (m *UI) openPermissionsDialog(perm permission.PermissionRequest) tuiloop.Cmd {
	// Close any existing permissions dialog first.
	m.dialog.CloseDialog(dialog.PermissionsID)

	// Get diff mode from config.
	var opts []dialog.PermissionsOption
	if diffMode := m.com.Config().Options.TUI.DiffMode; diffMode != "" {
		opts = append(opts, dialog.WithDiffMode(diffMode == "split"))
	}

	permDialog := dialog.NewPermissions(m.com, perm, opts...)
	m.dialog.OpenDialogWithGrace(permDialog)
	return nil
}

// openBatchFormDialog activates a tabbed multi-question form in
// the editor area. Single questions render without tabs or confirm.
func (m *UI) openBatchFormDialog(batch question.Request) {
	// Close any existing question form first to prevent stacking.
	if qf, ok := m.activeInline.(*dialog.QuestionForm); ok && qf != nil {
		m.activeInline = nil
	}

	form := dialog.NewQuestionForm(m.com.Styles, batch)
	form.OnAnswer = func(responses []question.Answer) {
		m.com.Workspace.QuestionAnswer(responses)
	}
	form.OnCancel = func() {
		m.com.Workspace.QuestionCancel()
	}
	m.activeInline = form
	m.textarea.Blur()
	m.focus = uiFocusEditor
	m.activeInline.SetFocused(true)
	m.updateLayoutAndSize()
}

func (m *UI) handleQuestionNotification(notification question.Notification) {
	if form, ok := m.activeInline.(*dialog.QuestionForm); ok && notification.BatchID != "" && form.BatchID == notification.BatchID {
		m.activeInline = nil
		m.textarea.Focus()
		m.updateLayoutAndSize()
	}
}

// editorContentWidth returns the content width available to the
// editor area for the current state. It depends only on terminal
// width and layout (not on editor height), so it can be computed
// before the editor's height is known. This is the single source
// of truth for the inline editor width used by both layout sizing
// and Height() queries.
func (m *UI) editorContentWidth() int {
	width := m.width - 1
	return width
}

// shouldCollapseQuestion reports whether a question form should render
// in its collapsed one-line view. This is true only when the form is
// unfocused and would consume more than half the terminal height.
func (m *UI) shouldCollapseQuestion(qf *dialog.QuestionForm) bool {
	return m.focus != uiFocusEditor && m.height > 0 && qf.Height(m.editorContentWidth()) > m.height*2/5
}

// handlePermissionNotification updates tool items when permission state changes.
func (m *UI) handlePermissionNotification(notification permission.PermissionNotification) {
	if toolItem := m.chat.MessageItem(notification.ToolCallID); toolItem != nil {
		if permItem, ok := toolItem.(chat.ToolMessageItem); ok {
			if notification.Granted {
				permItem.SetStatus(chat.ToolStatusRunning)
			} else {
				permItem.SetStatus(chat.ToolStatusAwaitingPermission)
			}
		}
	}

	// If this notification reflects a final resolution (granted or denied),
	// dismiss any open permissions dialog whose tool call ID matches. This
	// covers the case where another client resolved the request remotely.
	if !notification.Granted && !notification.Denied {
		return
	}
	if d := m.dialog.Dialog(dialog.PermissionsID); d != nil {
		if perm, ok := d.(*dialog.Permissions); ok && perm.ToolCallID() == notification.ToolCallID {
			m.dialog.CloseDialog(dialog.PermissionsID)
		}
	}
}

// handleAgentNotification translates domain agent events into desktop
// notifications using the UI notification backend.
func (m *UI) handleAgentNotification(n notify.Notification) tuiloop.Cmd {
	var cmds []tuiloop.Cmd
	switch n.Type {
	case notify.TypeAgentFinished:
		common.StopTurn()
		cmds = append(cmds, m.sendNotification(notification.Notification{
			Title:   "Crux is waiting...",
			Message: fmt.Sprintf("Agent's turn completed in \"%s\"", n.SessionTitle),
		}))
		cmds = append(cmds, m.fetchProviderUsage())
	case notify.TypeContextBlocked, notify.TypeQueuePaused:
		cmds = append(cmds, util.ReportWarn(n.Message))
	case notify.TypeContextReady:
		cmds = append(cmds, util.ReportInfo(n.Message))
	case notify.TypeAgentError:
		// Terminal edge like TypeAgentFinished. This is the only
		// observable signal for a run that failed before an assistant
		// message existed (e.g. runtime/provider preparation failures
		// during UpdateModels), so a session-scoped message-error
		// banner can't carry it — surface it the same way any other
		// reported error reaches the user (status toast + /errors
		// history) instead of discarding n.Message here and leaving
		// the turn silently swallowed. Fall through to the busy/queue
		// refresh below.
		if n.Message != "" {
			cmds = append(cmds, util.ReportError(errors.New(n.Message)))
		}
	case notify.TypeReAuthenticate:
		return m.handleReAuthenticate(n.ProviderID, n.Owner)
	default:
		return nil
	}
	// TypeAgentFinished / TypeAgentError are the busy→idle edge: the agent
	// clears its active request before publishing precisely so observers
	// can re-probe. Drop the memoized busy state and re-fetch it and the
	// prompt queue off-thread.
	m.invalidateBusyCaches()
	m.invalidatePromptQueue()
	if cmd := m.dispatchBusyRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.dispatchPromptQueueRefresh(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tuiloop.Batch(cmds...)
}

func (m *UI) handleReAuthenticate(providerID string, expected providerregistry.RegistrationOwner) tuiloop.Cmd {
	cfg := m.com.Config()
	if cfg == nil || expected.ProviderID == "" || expected.ProviderID != providerID {
		return nil
	}
	owner, ok := cfg.ProviderOwner(providerID)
	if !ok || owner != expected {
		return nil
	}
	if _, ok := cfg.Providers.Get(providerID); !ok {
		return nil
	}
	providerCfg, _ := cfg.Providers.Get(providerID)
	// A credential notification names a provider, not a new model selection.
	// The authentication owner reports its available slots and OAuth action.
	return m.openAuthenticationDialog(dialog.ActionSelectModel{
		Provider:         providerCfg.ToProvider(),
		Model:            config.SelectedModel{Provider: providerID},
		ProviderOwner:    expected,
		ProviderOwnerSet: true,
	})
}

// newSession clears the current session state and prepares for a new session.
// The actual session creation happens when the user sends their first message.
// Returns a command to reload prompt history.
func (m *UI) newSession() tuiloop.Cmd {
	if !m.hasSession() {
		return nil
	}

	m.session = nil
	m.sessionLoadGeneration++
	m.setEditorPrompt(m.yoloModeCached())
	m.sidebarOffset = 0
	m.sessionFilesFetchGen++
	m.sessionFiles = nil
	m.sessionFileReads = nil
	m.setState(uiLanding, uiFocusEditor)
	m.textarea.Focus()
	m.chat.Blur()
	m.clearChatSearch()
	m.cancelNestedLoads()
	m.chat.ClearMessages()
	m.pillsExpanded = false
	m.pillsAutoExpanded = false
	m.promptQueue = 0
	m.promptQueueItems = nil
	m.promptQueueDrafts = nil
	m.promptQueueCheckedAt = time.Now()
	m.invalidateBusyCaches()
	m.invalidatePromptQueue()
	m.pillsView = ""
	m.historyReset()
	agenttools.ResetCache()
	return tuiloop.Batch(
		func() tuiloop.Msg {
			m.com.Workspace.LSPStopAll(context.Background())
			return nil
		},
		m.loadPromptHistory(),
		m.reportCurrentSession(""),
		m.fetchProviderUsage(),
	)
}

// checkBangModeAfterPaste engages bang mode when pasted text starts with
// optional whitespace followed by "!". It strips the prefix and adjusts
// the cursor, mirroring the keypress bang-mode entry logic.
func (m *UI) checkBangModeAfterPaste() {
	if m.bangMode {
		return
	}
	val := m.textarea.Value()
	trimmed := strings.TrimLeftFunc(val, unicode.IsSpace)
	if !strings.HasPrefix(trimmed, "!") {
		return
	}
	m.bangMode = true
	m.bangWasEmpty = true
	stripped := trimmed[1:]
	m.textarea.SetValue(stripped)
	col := m.textarea.Column()
	m.textarea.SetCursorColumn(max(0, col-(len(val)-len(stripped))))
	m.setEditorPrompt(m.yoloModeCached())
}

// handlePasteMsg handles a paste message.
func (m *UI) handlePasteMsg(msg tuiloop.PasteMsg) tuiloop.Cmd {
	// Normalize \r\n before the textarea sanitizer sees it.
	msg.Content = strings.ReplaceAll(msg.Content, "\r\n", "\n")

	if m.dialog.HasDialogs() {
		return m.handleDialogMsg(msg)
	}

	if m.focus != uiFocusEditor {
		return nil
	}

	if hasPasteExceededThreshold(msg) {
		return func() tuiloop.Msg {
			content := []byte(msg.Content)
			if int64(len(content)) > common.MaxAttachmentSize {
				return util.ReportWarn("Paste is too big (>5mb)")
			}
			name := fmt.Sprintf("paste_%d.txt", m.pasteIdx())
			mimeBufferSize := min(512, len(content))
			mimeType := http.DetectContentType(content[:mimeBufferSize])
			return message.Attachment{
				FileName: name,
				FilePath: name,
				MimeType: mimeType,
				Content:  content,
			}
		}
	}

	// Attempt to parse pasted content as file paths. If possible to parse,
	// all files exist and are valid, add as attachments.
	// Otherwise, paste as text.
	paths := fsext.ParsePastedFiles(msg.Content)
	allExistsAndValid := func() bool {
		if len(paths) == 0 {
			return false
		}
		for _, path := range paths {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				return false
			}

			if !hasAllowedImageExtension(path, m.currentImageExtensions()) {
				return false
			}
		}
		return true
	}
	if !allExistsAndValid() {
		prevHeight := m.textarea.Height()
		cmd := m.updateTextareaWithPrevHeight(msg, prevHeight)
		m.checkBangModeAfterPaste()
		return cmd
	}

	var cmds []tuiloop.Cmd
	for _, path := range paths {
		cmds = append(cmds, m.handleFilePathPaste(path))
	}
	return tuiloop.Batch(cmds...)
}

func hasAllowedImageExtension(path string, allowed []string) bool {
	extension := strings.ToLower(filepath.Ext(path))
	return slices.Contains(allowed, extension)
}

func hasPasteExceededThreshold(msg tuiloop.PasteMsg) bool {
	var (
		lineCount = 0
		colCount  = 0
	)
	for line := range strings.SplitSeq(msg.Content, "\n") {
		lineCount++
		colCount = max(colCount, len(line))

		if lineCount > pasteLinesThreshold || colCount > pasteColsThreshold {
			return true
		}
	}
	return false
}

// handleFilePathPaste handles a pasted file path.
func (m *UI) handleFilePathPaste(path string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		fileName := filepath.Base(path)
		path, err := fsext.CanonicalPath(path)
		if err != nil {
			return util.ReportError(err)
		}
		fileInfo, err := os.Stat(path)
		if err != nil {
			return util.ReportError(err)
		}
		if fileInfo.IsDir() {
			return util.ReportWarn("Cannot attach a directory")
		}
		limit := common.MaxAttachmentSize
		if hasAllowedImageExtension(path, m.currentImageExtensions()) {
			limit = m.currentImageSourceLimit()
		}
		if fileInfo.Size() > limit {
			return util.ReportWarn(fmt.Sprintf("File is too big (>%dmb)", limit/(1024*1024)))
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return util.ReportError(err)
		}

		mimeBufferSize := min(512, len(content))
		mimeType := http.DetectContentType(content[:mimeBufferSize])
		return message.Attachment{
			FilePath: path,
			FileName: fileName,
			MimeType: mimeType,
			Content:  content,
		}
	}
}

// pasteImageFromClipboard reads image data from the system clipboard and
// creates an attachment. If no image data is found, it falls back to
// interpreting clipboard text as a file path.
func (m *UI) pasteImageFromClipboard() tuiloop.Msg {
	imageData, err := clipboard.Read(clipboard.FormatImage)
	if int64(len(imageData)) > m.currentImageSourceLimit() {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  fmt.Sprintf("File too large, max %dMB before resizing", m.currentImageSourceLimit()/(1024*1024)),
		}
	}
	name := fmt.Sprintf("paste_%d.png", m.pasteIdx())
	if err == nil {
		return message.Attachment{
			FilePath: name,
			FileName: name,
			MimeType: mimeOf(imageData),
			Content:  imageData,
		}
	}

	textData, textErr := clipboard.Read(clipboard.FormatText)
	if textErr != nil || len(textData) == 0 {
		return nil // Clipboard is empty or does not contain an image
	}

	path := strings.TrimSpace(string(textData))
	path = strings.ReplaceAll(path, "\\ ", " ")
	fileName := filepath.Base(path)
	path, err = fsext.CanonicalPath(path)
	if err != nil {
		return util.ReportError(err)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		return nil // Clipboard does not contain an image or valid file path
	}

	if !hasAllowedImageExtension(path, m.currentImageExtensions()) {
		return util.NewInfoMsg("File type is not a supported image format")
	}

	fileInfo, statErr := os.Stat(path)
	if statErr != nil {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  fmt.Sprintf("Unable to read file: %v", statErr),
		}
	}
	if fileInfo.Size() > m.currentImageSourceLimit() {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  fmt.Sprintf("File too large, max %dMB before resizing", m.currentImageSourceLimit()/(1024*1024)),
		}
	}

	content, readErr := os.ReadFile(path)
	if readErr != nil {
		return util.InfoMsg{
			Type: util.InfoTypeError,
			Msg:  fmt.Sprintf("Unable to read file: %v", readErr),
		}
	}

	return message.Attachment{
		FilePath: path,
		FileName: fileName,
		MimeType: mimeOf(content),
		Content:  content,
	}
}

var pasteRE = regexp.MustCompile(`paste_(\d+).txt`)

func (m *UI) pasteIdx() int {
	result := 0
	for _, at := range m.attachments.List() {
		found := pasteRE.FindStringSubmatch(at.FileName)
		if len(found) == 0 {
			continue
		}
		idx, err := strconv.Atoi(found[1])
		if err == nil {
			result = max(result, idx)
		}
	}
	return result + 1
}

// drawSessionDetails draws the session details in compact mode.
func (m *UI) drawSessionDetails(scr termbuf.Screen, area termbuf.Rectangle) {
	if m.session == nil {
		return
	}

	s := m.com.Styles

	width := area.Dx() - s.CompactDetails.View.GetHorizontalFrameSize()
	height := area.Dy() - s.CompactDetails.View.GetVerticalFrameSize()

	title := s.CompactDetails.Title.Width(width).MaxHeight(2).Render(m.session.Title)
	blocks := []string{
		title,
		"",
		m.modelInfo(width),
		"",
	}
	if usageBars := m.usageBars(width, true); usageBars != "" {
		blocks = append(blocks, usageBars, "")
	}

	detailsHeader := termstyle.JoinVertical(
		termstyle.Left,
		blocks...,
	)

	version := s.CompactDetails.Version.Width(width).AlignHorizontal(termstyle.Right).Render(version.Version)

	remainingHeight := height - termstyle.Height(detailsHeader) - termstyle.Height(version)

	const maxSectionWidth = 50
	sectionWidth := max(1, min(maxSectionWidth, width/4-2)) // account for spacing between sections
	maxItemsPerSection := remainingHeight - 3               // Account for section title and spacing

	lspSection := m.lspInfo(sectionWidth, maxItemsPerSection, false)
	mcpSection := m.mcpInfo(sectionWidth, maxItemsPerSection, false)
	skillsSection := m.skillsInfo(sectionWidth, maxItemsPerSection, false)
	filesSection := m.filesInfo(m.com.Workspace.WorkingDir(), sectionWidth, maxItemsPerSection, false)
	sections := termstyle.JoinHorizontal(termstyle.Top, filesSection, " ", lspSection, " ", mcpSection, " ", skillsSection)
	termbuf.NewStyledString(
		s.CompactDetails.View.
			Width(area.Dx()).
			Render(
				termstyle.JoinVertical(
					termstyle.Left,
					detailsHeader,
					sections,
					version,
				),
			),
	).Draw(scr, area)
}

func (m *UI) runMCPPrompt(clientID, promptID string, arguments map[string]string) tuiloop.Cmd {
	load := func() tuiloop.Msg {
		prompt, err := m.com.Workspace.GetMCPPrompt(clientID, promptID, arguments)
		if err != nil {
			// TODO: make this better
			return util.ReportError(err)()
		}

		if prompt == "" {
			return nil
		}
		return sendMessageMsg{
			Content: prompt,
		}
	}

	var cmds []tuiloop.Cmd
	if cmd := m.dialog.StartLoading(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, load, func() tuiloop.Msg {
		return closeDialogMsg{}
	})

	return tuiloop.Sequence(cmds...)
}

func (m *UI) handleStateChanged() tuiloop.Cmd {
	return m.updateAgentModelCmd(func() tuiloop.Msg {
		cfg := m.com.Config()
		if cfg == nil {
			return util.ReportError(errors.New("configuration not found"))()
		}
		if cfg.CanInitializeAgent() {
			if err := m.com.Workspace.UpdateAgentModel(context.Background(), cfg.AgentModelState()); err != nil {
				return util.ReportError(err)()
			}
		}
		return mcpStateChangedMsg{
			states: m.com.Workspace.MCPGetStates(),
		}
	})
}

func handleMCPPromptsEvent(ws workspace.Workspace, name string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		ws.MCPRefreshPrompts(context.Background(), name)
		return nil
	}
}

func handleMCPToolsEvent(ws workspace.Workspace, name string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		ws.RefreshMCPTools(context.Background(), name)
		return nil
	}
}

func handleMCPResourcesEvent(ws workspace.Workspace, name string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		ws.MCPRefreshResources(context.Background(), name)
		return nil
	}
}

func (m *UI) copyChatHighlight() tuiloop.Cmd {
	text := m.chat.HighlightContent()
	if text == "" {
		m.chat.ClearMouse()
		return nil
	}
	return common.CopyToClipboardWithCallback(
		text,
		"Selected text copied to clipboard",
		func() tuiloop.Msg {
			return chatHighlightCopiedMsg{}
		},
	)
}

func (m *UI) enableDockerMCP() tuiloop.Msg {
	ctx := context.Background()
	if err := m.com.Workspace.EnableDockerMCP(ctx); err != nil {
		return util.ReportError(err)()
	}

	return util.NewInfoMsg("Docker MCP enabled and started successfully")
}

func (m *UI) disableDockerMCP() tuiloop.Msg {
	if err := m.com.Workspace.DisableDockerMCP(); err != nil {
		return util.ReportError(err)()
	}

	return util.NewInfoMsg("Docker MCP disabled successfully")
}

// renderLogo renders the Crux logo with the given styles and dimensions.
// A non-nil brand replaces the wordmark and gradient with provider branding.
func renderLogo(t *styles.Styles, compact, sidebar bool, width int, brand *providerBrand) string {
	opts := logo.Opts{
		FieldColor:   t.Logo.FieldColor,
		TitleColorA:  t.Logo.TitleColorA,
		TitleColorB:  t.Logo.TitleColorB,
		VersionColor: t.Logo.VersionColor,
		Width:        width,
		Sidebar:      sidebar,
	}
	if brand != nil {
		opts.Title = brand.Title
		opts.TitleColorA = brand.GradA
		opts.TitleColorB = brand.GradB
		opts.VersionColor = brand.Accent
		// Match the diagonal fields above/below the wordmark to the
		// brand color.
		opts.FieldColor = brand.Accent
	}
	opts.TitleColorA = styles.ReadableText(opts.TitleColorA, t.Background)
	opts.TitleColorB = styles.ReadableText(opts.TitleColorB, t.Background)
	opts.VersionColor = styles.ReadableText(opts.VersionColor, t.Background)
	return logo.Render(t.Logo.GradCanvas, version.Version, compact, opts)
}
