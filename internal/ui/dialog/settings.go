package dialog

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/home"
	"github.com/example-git/crux/internal/stats"
	"github.com/example-git/crux/internal/storagecleanup"
	"github.com/example-git/crux/internal/ui/common"
)

// SettingsID is the dialog identifier for the full-screen Settings screen.
const SettingsID = "settings"

// SettingsTab selects the active tab inside [Settings].
type SettingsTab int

const (
	SettingsTabGeneral SettingsTab = iota
	SettingsTabTools
	SettingsTabSummarization
	SettingsTabStorage
	SettingsTabStats
	SettingsTabPanels
	SettingsTabMemory
)

var settingsTabLabels = []string{
	"1 General",
	"2 Tools",
	"3 Summarization",
	"4 Storage",
	"5 Stats",
	"6 Panels",
	"7 Memory",
}

// ActionOpenSettings opens the full-screen Settings dialog on a specific tab.
type ActionOpenSettings struct {
	Tab SettingsTab
}

// ActionSettingsOpenPanel opens another panel/dialog from the Settings hub.
type ActionSettingsOpenPanel struct {
	DialogID string
}

// ActionSettingsSyncUI notifies the main UI that a visual/delivery setting changed.
type ActionSettingsSyncUI struct {
	CompactMode   *bool
	AdaptiveTheme *bool
	DeliveryMode  string
}

type (
	settingsStorageLoadedMsg struct {
		report storagecleanup.UsageReport
		err    error
	}
	settingsCleanupDoneMsg struct {
		result storagecleanup.Result
		report storagecleanup.UsageReport
		err    error
	}
	settingsStatsLoadedMsg struct {
		scopeAll bool
		data     *stats.Stats
		err      error
	}
)

type settingsPanelEntry struct {
	id       string
	title    string
	shortcut string
	summary  string
}

// Settings is the unified full-screen TUI settings, storage, cleanup, and
// usage-statistics dashboard. All persistent mutations write to user-level
// config (config.ScopeGlobal) rather than scattering per-project config files.
type Settings struct {
	com    *common.Common
	tab    SettingsTab
	status string
	errMsg string

	// Shared text editor for numeric/list rows.
	editing            bool
	confirmResetConfig bool
	input              textinput.Model

	// Tab 1: General & Permissions (stored at user level).
	genCursor                int
	genScroll                int
	storScroll               int
	panelScroll              int
	lastBodyHeight           int
	deliveryMode             string
	executionMode            string
	compactMode              bool
	adaptiveTheme            bool
	networkTracing           bool
	blocklistDisabled        bool
	allowMetadataFetch       bool
	allowedCommands          []string
	safeCommands             []string
	blockedCommands          []string
	projectAllowedTools      []string
	projectBlockedTools      []string
	projectDefaultActive     []string
	wsAllowedTools           []string
	wsBlockedTools           []string
	wsDefaultActiveTools     []string
	globalAllowedTools       []string
	globalBlockedTools       []string
	globalDefaultActiveTools []string
	bodyRowSpans             []toolRowSpan
	hoveredBodyRow           int

	// Tab 2: Tools whitelist / blacklist toggle UI.
	toolsMode         toolPolicyMode
	toolsScope        config.Scope
	toolsFilter       string
	toolsFiltering    bool
	toolsRows         []toolToggleRow
	toolsCursor       int
	toolsScroll       int
	toolsHoveredRow   int
	toolsRowSpans     []toolRowSpan
	toolsModeSpans    []termbuf.Rectangle
	toolsScopeSpans   []termbuf.Rectangle
	toolsGroupSpecs   []config.ToolGroupSpec
	toolsBuiltinSpecs []config.ToolEntrySpec
	toolsMCPServers   []string

	// Tab 3: Summarization (consolidates Summarization popover).
	sumCursor    int
	sumDisabled  bool
	sumCap       int64
	sumMaxTokens int64
	sumFastMode  bool
	sumCompactV2 bool

	// Tab 3: Storage & Auto-Cleanup.
	storCursor     int
	cleanupEnabled bool
	maxSizeMB      int
	taskDays       int
	trafficDays    int
	snapshotDays   int
	logDays        int
	archivedDays   int
	storageLoading bool
	cleanupRunning bool
	storageReport  storagecleanup.UsageReport
	lastCleanup    *storagecleanup.Result

	// Tab 4: Usage Statistics.
	statsAllProjects bool
	statsLoading     bool
	statsData        *stats.Stats
	statsScroll      int

	// Tab 6: Consolidated Workspace / Tool Panels Hub.
	panelCursor int
	panels      []settingsPanelEntry

	// Tab 7: User & Project Memory Management.
	mem memoryTabState

	tabSpans   []termbuf.Rectangle
	hoveredTab int

	help help.Model
	km   struct {
		Tab        key.Binding
		Nav        key.Binding
		Select     key.Binding
		Mode       key.Binding
		ToolsScope key.Binding
		Filter     key.Binding
		Refresh    key.Binding
		Scope      key.Binding
		Close      key.Binding
	}
}

var (
	_ Dialog              = (*Settings)(nil)
	_ FullScreenDialog    = (*Settings)(nil)
	_ PointerTargetDialog = (*Settings)(nil)
)

// FullScreen implements [FullScreenDialog].
func (*Settings) FullScreen() bool { return true }

// PointerAt implements [PointerTargetDialog].
func (s *Settings) PointerAt(x, y int) bool {
	if hitFullScreenTab(s.tabSpans, x, y) >= 0 {
		return true
	}
	if s.tab == SettingsTabTools {
		return s.toolsPointerAt(x, y)
	}
	if s.tab == SettingsTabMemory {
		return s.memoryPointerAt(x, y)
	}
	pt := image.Pt(x, y)
	for _, span := range s.bodyRowSpans {
		if !span.rect.Empty() && pt.In(span.rect) {
			return true
		}
	}
	return false
}

// NewSettings builds the full-screen Settings screen opened on initialTab.
func NewSettings(com *common.Common, initialTab SettingsTab) *Settings {
	cfg := com.Config()
	opts := cfg.Options
	if opts == nil {
		opts = &config.Options{}
	}
	tuiOpts := opts.TUI
	if tuiOpts == nil {
		tuiOpts = &config.TUIOptions{}
	}
	perms := cfg.Permissions
	if perms == nil {
		perms = &config.Permissions{}
	}
	cleanup := opts.StorageCleanup

	delivery := tuiOpts.DeliveryMode
	if delivery == "" {
		delivery = "queue"
	}

	s := &Settings{
		com:                 com,
		tab:                 initialTab,
		deliveryMode:        delivery,
		executionMode:       opts.EffectiveExecutionMode(),
		compactMode:         tuiOpts.CompactMode,
		adaptiveTheme:       tuiOpts.AdaptiveTheme,
		networkTracing:      opts.NetworkTracing,
		blocklistDisabled:   perms.CommandBlocklistDisabled(),
		allowMetadataFetch:  perms.MetadataFetchAllowed(),
		allowedCommands:     append([]string(nil), perms.AllowedCommands...),
		safeCommands:        append([]string(nil), perms.SafeCommands...),
		blockedCommands:     append([]string(nil), perms.BlockedCommands...),
		projectAllowedTools: append([]string(nil), opts.EnabledTools...),
		projectBlockedTools: append([]string(nil), opts.BlockedTools...),

		sumDisabled:  opts.DisableAutoSummarize,
		sumCap:       opts.SummarizationContextCap,
		sumMaxTokens: opts.SummarizationMaxTokens,
		sumFastMode:  opts.SummarizationFastMode,
		sumCompactV2: opts.CodexCompactionV2,

		cleanupEnabled: cleanup.IsEnabled(),
		maxSizeMB:      cleanup.EffectiveMaxTotalSizeMB(),
		taskDays:       cleanup.EffectiveTaskRetentionDays(),
		trafficDays:    cleanup.EffectiveTrafficRetentionDays(),
		snapshotDays:   cleanup.EffectiveSnapshotRetentionDays(),
		logDays:        cleanup.EffectiveLogRetentionDays(),
		archivedDays:   cleanup.EffectiveArchivedSessionPruneDays(),
		hoveredTab:     -1,
		hoveredBodyRow: -1,
	}

	s.input = textinput.New()
	s.input.SetVirtualCursor(true)
	s.input.SetStyles(com.Styles.TextInput)
	s.input.CharLimit = 256

	s.initToolsState(cfg)
	s.initMemoryState()
	s.panels = s.buildPanelEntries(cfg)

	s.help = help.New()
	s.help.Styles = com.Styles.Help
	s.km.Tab = key.NewBinding(key.WithKeys("tab", "shift+tab", "1", "2", "3", "4", "5", "6", "7"), key.WithHelp("tab/1-7", "tabs"))
	s.km.Nav = key.NewBinding(key.WithKeys("up", "down", "k", "j"), key.WithHelp("↑/↓", "navigate"))
	s.km.Select = key.NewBinding(key.WithKeys("enter", "space"), key.WithHelp("enter", "toggle/edit"))
	s.km.Mode = key.NewBinding(key.WithKeys("m", "b", "w", "d"), key.WithHelp("b/w/d", "mode"))
	s.km.ToolsScope = key.NewBinding(key.WithKeys("g"), key.WithHelp("g", "scope"))
	s.km.Filter = key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter"))
	s.km.Refresh = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh"))
	s.km.Scope = key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "all/current"))
	s.km.Close = CloseKey

	return s
}

func (s *Settings) buildPanelEntries(cfg *config.Config) []settingsPanelEntry {
	instrMode := "all"
	disabledSections := 0
	if cfg != nil && cfg.Options != nil {
		if cfg.Options.InstructionMode != "" {
			instrMode = cfg.Options.InstructionMode
		}
		disabledSections = len(cfg.Options.DisabledInstructionSections)
	}
	mcpCount := 0
	if cfg != nil {
		mcpCount = len(cfg.MCP)
	}
	indexSummary := "Configure semantic codebase search & indexing"
	if cfg != nil && cfg.Tools.CodebaseSearch.Enabled != nil && *cfg.Tools.CodebaseSearch.Enabled {
		indexSummary = "Enabled · configure index store, database, and include/exclude filters"
	}
	providerSummary := "Manage API keys, OAuth providers, presets, and custom bundles"
	if cfg != nil {
		if large, ok := cfg.Models[config.SelectedModelTypeLarge]; ok && large.Provider != "" {
			providerSummary = fmt.Sprintf("Active: %s / %s", large.Provider, large.Model)
		}
	}
	return []settingsPanelEntry{
		{id: ServerConnectionsID, title: "Server & Connections", shortcut: "alt+c", summary: "Remote mTLS servers, live pairing, remote workspaces, and local daemon"},
		{id: ProviderStudioID, title: "Provider Studio", shortcut: "alt+p", summary: providerSummary},
		{id: InstructionsID, title: "Instructions & Sections", shortcut: "alt+i", summary: fmt.Sprintf("Mode: %s · %d sections disabled · preview & runtime controls", instrMode, disabledSections)},
		{id: MCPServersID, title: "MCP Servers", shortcut: "", summary: fmt.Sprintf("%d configured server(s) · add, edit, or remove MCP servers", mcpCount)},
		{id: CodebaseIndexID, title: "Codebase Index", shortcut: "ctrl+i", summary: indexSummary},
		{id: PathTranslationID, title: "Path Privacy & Censoring", shortcut: "", summary: "Session path aliases & image censoring before provider calls"},
		{id: AgentDefinitionsID, title: "Custom Agent Definitions", shortcut: "", summary: "Create or inspect custom subagent definitions"},
		{id: AccountSwitcherID, title: "Accounts & Credentials", shortcut: "", summary: "Switch, inspect, or remove stored provider OAuth accounts"},
		{id: ErrorsID, title: "Recent Errors & Warnings", shortcut: "", summary: "Inspect recent runtime diagnostics and warnings"},
	}
}

// ID implements [Dialog].
func (*Settings) ID() string { return SettingsID }

// InitialCmd starts asynchronous storage inspection, stats, and memory loading.
func (s *Settings) InitialCmd() tuiloop.Cmd {
	s.storageLoading = true
	s.statsLoading = true
	s.mem.loading = true
	return tuiloop.Batch(s.loadStorageCmd(), s.loadStatsCmd(s.statsAllProjects), s.loadMemoryCmd())
}

func (s *Settings) currentDataDir() string {
	if s.com != nil && s.com.Config() != nil && s.com.Config().Options != nil {
		return s.com.Config().Options.DataDirectory
	}
	return ""
}

func (s *Settings) loadStorageCmd() tuiloop.Cmd {
	root := config.CentralizedWorkspacesDir()
	dataDir := s.currentDataDir()
	return func() tuiloop.Msg {
		report, err := storagecleanup.Inspect(root, dataDir)
		return settingsStorageLoadedMsg{report: report, err: err}
	}
}

func (s *Settings) runCleanupCmd() tuiloop.Cmd {
	root := config.CentralizedWorkspacesDir()
	dataDir := s.currentDataDir()
	enabled := s.cleanupEnabled
	maxMB := s.maxSizeMB
	taskD := s.taskDays
	trafficD := s.trafficDays
	snapD := s.snapshotDays
	logD := s.logDays
	archD := s.archivedDays
	cfg := &config.StorageCleanupConfig{
		Enabled:                  &enabled,
		MaxTotalSizeMB:           &maxMB,
		TaskRetentionDays:        &taskD,
		TrafficRetentionDays:     &trafficD,
		SnapshotRetentionDays:    &snapD,
		LogRetentionDays:         &logD,
		ArchivedSessionPruneDays: &archD,
	}
	return func() tuiloop.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		res, err := storagecleanup.Run(ctx, root, dataDir, cfg, os.Getpid())
		report, _ := storagecleanup.Inspect(root, dataDir)
		return settingsCleanupDoneMsg{result: res, report: report, err: err}
	}
}

func (s *Settings) loadStatsCmd(allProjects bool) tuiloop.Cmd {
	root := config.CentralizedWorkspacesDir()
	dataDir := s.currentDataDir()
	return func() tuiloop.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var (
			data *stats.Stats
			err  error
		)
		if allProjects {
			data, err = stats.CollectAll(ctx, root, dataDir)
		} else {
			data, err = stats.CollectFromDataDir(ctx, dataDir)
		}
		return settingsStatsLoadedMsg{scopeAll: allProjects, data: data, err: err}
	}
}

// ShortHelp implements [help.KeyMap].
func (s *Settings) ShortHelp() []key.Binding {
	if s.tab == SettingsTabMemory {
		return []key.Binding{s.km.Tab, s.km.Nav, s.km.ToolsScope, s.km.Filter, s.km.Refresh, s.km.Close}
	}
	if s.tab == SettingsTabTools {
		return []key.Binding{s.km.Tab, s.km.Nav, s.km.Select, s.km.Mode, s.km.ToolsScope, s.km.Filter, s.km.Close}
	}
	if s.tab == SettingsTabStats {
		return []key.Binding{s.km.Tab, s.km.Nav, s.km.Scope, s.km.Refresh, s.km.Close}
	}
	if s.tab == SettingsTabStorage {
		return []key.Binding{s.km.Tab, s.km.Nav, s.km.Select, s.km.Refresh, s.km.Close}
	}
	return []key.Binding{s.km.Tab, s.km.Nav, s.km.Select, s.km.Close}
}

// FullHelp implements [help.KeyMap].
func (s *Settings) FullHelp() [][]key.Binding {
	return [][]key.Binding{s.ShortHelp()}
}

// HandleMsg implements [Dialog].
func (s *Settings) HandleMsg(msg tuiloop.Msg) Action {
	if delta, ok := wheelDeltaLines(msg); ok {
		dir := 1
		if delta < 0 {
			dir = -1
		}
		capRows := max(1, s.lastBodyHeight)
		switch s.tab {
		case SettingsTabGeneral:
			s.genScroll, s.genCursor = applyWheelScroll(s.genScroll, s.genCursor, dir, capRows, 13)
		case SettingsTabTools:
			s.handleToolsWheel(dir)
		case SettingsTabSummarization:
			s.sumCursor = max(0, min(4, s.sumCursor+dir))
		case SettingsTabStorage:
			s.storScroll, s.storCursor = applyWheelScroll(s.storScroll, s.storCursor, dir, capRows, 8)
		case SettingsTabStats:
			s.statsScroll = max(0, s.statsScroll+delta)
		case SettingsTabPanels:
			s.panelScroll, s.panelCursor = applyWheelScroll(s.panelScroll, s.panelCursor, dir, capRows, len(s.panels))
		case SettingsTabMemory:
			s.handleMemoryWheel(dir)
		}
		return nil
	}
	if act, handled := s.handleMemoryMsg(msg); handled {
		return act
	}
	switch m := msg.(type) {
	case tuiloop.MouseMotionMsg:
		s.hoveredTab = hitFullScreenTab(s.tabSpans, m.X, m.Y)
		s.hoveredBodyRow = -1
		switch s.tab {
		case SettingsTabTools:
			s.handleToolsHover(m.X, m.Y)
		case SettingsTabMemory:
			s.toolsHoveredRow = -1
			s.handleMemoryHover(m.X, m.Y)
		default:
			s.toolsHoveredRow = -1
			s.mem.hoveredRow = -1
			pt := image.Pt(m.X, m.Y)
			for _, span := range s.bodyRowSpans {
				if !span.rect.Empty() && pt.In(span.rect) {
					s.hoveredBodyRow = span.rowIdx
					break
				}
			}
		}
		return nil
	case tuiloop.MouseClickMsg:
		if m.Button == termbuf.MouseLeft {
			if idx := hitFullScreenTab(s.tabSpans, m.X, m.Y); idx >= 0 && idx < len(settingsTabLabels) {
				if s.editing {
					s.editing = false
					s.input.Blur()
				}
				s.toolsFiltering = false
				s.mem.inputMode = memoryInputNone
				s.mem.confirmKind = memoryConfirmNone
				s.tab = SettingsTab(idx)
				s.errMsg = ""
				return s.onTabActivated()
			}
			if s.tab == SettingsTabTools && !s.toolsFiltering {
				s.handleToolsClick(m.X, m.Y)
			} else if s.tab == SettingsTabMemory && !s.memoryCapturingKeys() {
				return s.handleMemoryClick(m.X, m.Y)
			} else if !s.editing {
				pt := image.Pt(m.X, m.Y)
				for _, span := range s.bodyRowSpans {
					if !span.rect.Empty() && pt.In(span.rect) {
						return s.activateBodyRow(span.rowIdx)
					}
				}
			}
		}
		return nil
	case settingsStorageLoadedMsg:
		s.storageLoading = false
		if m.err != nil {
			s.errMsg = m.err.Error()
		} else {
			s.storageReport = m.report
		}
		return nil
	case settingsCleanupDoneMsg:
		s.cleanupRunning = false
		if m.err != nil {
			s.errMsg = m.err.Error()
		} else {
			res := m.result
			s.lastCleanup = &res
			s.storageReport = m.report
			s.errMsg = ""
			s.status = fmt.Sprintf("Cleanup finished: removed %d file(s), freed %s (%d archived session(s) pruned).",
				res.FilesRemoved, stats.FormatBytes(res.BytesFreed), res.SessionsPruned)
		}
		return nil
	case settingsStatsLoadedMsg:
		if m.scopeAll == s.statsAllProjects {
			s.statsLoading = false
			if m.err != nil {
				s.errMsg = m.err.Error()
			} else {
				s.statsData = m.data
			}
		}
		return nil
	}

	press, ok := msg.(tuiloop.KeyPressMsg)
	if !ok {
		if s.editing {
			var cmd tuiloop.Cmd
			s.input, cmd = s.input.Update(msg)
			return ActionCmd{Cmd: cmd}
		}
		return nil
	}

	if s.editing {
		return s.handleEditingKey(press)
	}
	if s.confirmResetConfig {
		switch strings.ToLower(press.String()) {
		case "y", "enter":
			s.confirmResetConfig = false
			res, err := config.ResetGlobalUserConfig()
			if err != nil {
				s.errMsg = err.Error()
				return nil
			}
			s.errMsg = ""
			if res.BackupDir != "" {
				s.status = fmt.Sprintf("Reset user config (backup: %s). Restart Crux to reload defaults.", home.Short(res.BackupDir))
			} else {
				s.status = "No user config files existed; defaults are active."
			}
		case "n", "esc":
			s.confirmResetConfig = false
		}
		return nil
	}
	if s.tab == SettingsTabTools && s.toolsFiltering {
		return s.handleToolsKey(press)
	}
	if s.tab == SettingsTabMemory && s.memoryCapturingKeys() {
		return s.handleMemoryKey(press)
	}

	if key.Matches(press, CloseKey) {
		return ActionClose{}
	}

	switch press.String() {
	case "tab":
		s.tab = (s.tab + 1) % SettingsTab(len(settingsTabLabels))
		s.errMsg = ""
		return s.onTabActivated()
	case "shift+tab":
		s.tab = (s.tab + SettingsTab(len(settingsTabLabels)) - 1) % SettingsTab(len(settingsTabLabels))
		s.errMsg = ""
		return s.onTabActivated()
	case "1":
		s.tab = SettingsTabGeneral
		return s.onTabActivated()
	case "2":
		s.tab = SettingsTabTools
		return s.onTabActivated()
	case "3":
		s.tab = SettingsTabSummarization
		return s.onTabActivated()
	case "4":
		s.tab = SettingsTabStorage
		return s.onTabActivated()
	case "5":
		s.tab = SettingsTabStats
		return s.onTabActivated()
	case "6":
		s.tab = SettingsTabPanels
		return s.onTabActivated()
	case "7":
		s.tab = SettingsTabMemory
		return s.onTabActivated()
	}

	switch s.tab {
	case SettingsTabGeneral:
		return s.handleGeneralKey(press)
	case SettingsTabTools:
		return s.handleToolsKey(press)
	case SettingsTabSummarization:
		return s.handleSummarizationKey(press)
	case SettingsTabStorage:
		return s.handleStorageKey(press)
	case SettingsTabStats:
		return s.handleStatsKey(press)
	case SettingsTabPanels:
		return s.handlePanelsKey(press)
	case SettingsTabMemory:
		return s.handleMemoryKey(press)
	}
	return nil
}

func (s *Settings) onTabActivated() Action {
	if s.tab == SettingsTabStorage && !s.storageLoading && s.storageReport.TotalBytes == 0 {
		s.storageLoading = true
		return ActionCmd{Cmd: s.loadStorageCmd()}
	}
	if s.tab == SettingsTabStats && !s.statsLoading && s.statsData == nil {
		s.statsLoading = true
		return ActionCmd{Cmd: s.loadStatsCmd(s.statsAllProjects)}
	}
	if s.tab == SettingsTabMemory {
		if !s.mem.loaded && !s.mem.loading {
			s.mem.loading = true
			return ActionCmd{Cmd: s.loadMemoryCmd()}
		}
		if cmd := s.prefetchSelectedMemoryCmd(); cmd != nil {
			return ActionCmd{Cmd: cmd}
		}
	}
	return nil
}

func (s *Settings) saveGlobalField(field string, value any) error {
	if err := s.com.Workspace.SetConfigField(config.ScopeGlobal, field, value); err != nil {
		s.errMsg = err.Error()
		return err
	}
	s.errMsg = ""
	s.status = "Saved to user config (" + home.Short(config.GlobalConfigData()) + ")."
	return nil
}

func (s *Settings) saveWorkspaceField(path string, value any) error {
	if s.com == nil || s.com.Workspace == nil {
		return errors.New("workspace unavailable")
	}
	if err := s.com.Workspace.SetConfigField(config.ScopeWorkspace, path, value); err != nil {
		s.errMsg = err.Error()
		return err
	}
	s.errMsg = ""
	s.status = "Saved to workspace config."
	return nil
}

func (s *Settings) handleEditingKey(press tuiloop.KeyPressMsg) Action {
	if key.Matches(press, CloseKey) {
		s.editing = false
		s.input.Blur()
		return nil
	}
	if press.String() == "enter" {
		raw := strings.TrimSpace(s.input.Value())
		s.editing = false
		s.input.Blur()
		switch s.tab {
		case SettingsTabGeneral:
			list := parseCSVList(raw)
			switch s.genCursor {
			case 7:
				if s.saveGlobalField("permissions.allowed_commands", list) == nil {
					s.allowedCommands = list
				}
			case 8:
				if s.saveGlobalField("permissions.safe_commands", list) == nil {
					s.safeCommands = list
				}
			case 9:
				if s.saveGlobalField("permissions.blocked_commands", list) == nil {
					s.blockedCommands = list
				}
			case 10:
				list = config.ParseToolListCSV(raw)
				if s.saveWorkspaceField("options.enabled_tools", list) == nil {
					s.projectAllowedTools = list
				}
			case 11:
				list = config.ParseToolListCSV(raw)
				if s.saveWorkspaceField("options.blocked_tools", list) == nil {
					s.projectBlockedTools = list
				}
			}
		case SettingsTabSummarization:
			val, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || val < 0 {
				s.errMsg = "Enter a non-negative integer (0 uses model default)."
				return nil
			}
			switch s.sumCursor {
			case 1:
				if s.saveGlobalField("options.summarization_context_cap", val) == nil {
					s.sumCap = val
				}
			case 2:
				if s.saveGlobalField("options.summarization_max_tokens", val) == nil {
					s.sumMaxTokens = val
				}
			}
		case SettingsTabStorage:
			val, err := strconv.Atoi(raw)
			if err != nil || val < 0 {
				s.errMsg = "Enter a non-negative integer (0 disables this limit)."
				return nil
			}
			switch s.storCursor {
			case 1:
				if s.saveGlobalField("options.storage_cleanup.max_total_size_mb", val) == nil {
					s.maxSizeMB = val
				}
			case 2:
				if s.saveGlobalField("options.storage_cleanup.task_retention_days", val) == nil {
					s.taskDays = val
				}
			case 3:
				if s.saveGlobalField("options.storage_cleanup.traffic_retention_days", val) == nil {
					s.trafficDays = val
				}
			case 4:
				if s.saveGlobalField("options.storage_cleanup.snapshot_retention_days", val) == nil {
					s.snapshotDays = val
				}
			case 5:
				if s.saveGlobalField("options.storage_cleanup.log_retention_days", val) == nil {
					s.logDays = val
				}
			case 6:
				if s.saveGlobalField("options.storage_cleanup.archived_session_prune_days", val) == nil {
					s.archivedDays = val
				}
			}
		}
		return nil
	}
	var cmd tuiloop.Cmd
	s.input, cmd = s.input.Update(press)
	return ActionCmd{Cmd: cmd}
}

func parseCSVList(raw string) []string {
	if raw == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (s *Settings) startEdit(initial string) Action {
	s.input.SetValue(initial)
	s.input.CursorEnd()
	s.editing = true
	return ActionCmd{Cmd: s.input.Focus()}
}

func (s *Settings) handleGeneralKey(press tuiloop.KeyPressMsg) Action {
	const count = 13
	switch press.String() {
	case "up", "k":
		s.genCursor = (s.genCursor + count - 1) % count
	case "down", "j":
		s.genCursor = (s.genCursor + 1) % count
	case "enter", "space":
		switch s.genCursor {
		case 0:
			next := "steer"
			if s.deliveryMode == "steer" {
				next = "queue"
			}
			if s.saveGlobalField("options.tui.delivery_mode", next) == nil {
				s.deliveryMode = next
				return ActionSettingsSyncUI{DeliveryMode: next}
			}
		case 1:
			next := config.ExecutionModeLocalDaemon
			switch s.executionMode {
			case config.ExecutionModeLocalDaemon:
				next = config.ExecutionModeRemote
			case config.ExecutionModeRemote:
				next = config.ExecutionModeInProcess
			}
			if s.saveGlobalField("options.execution_mode", next) == nil {
				s.executionMode = next
				s.status = "Default execution mode set to " + next + " (takes effect on next launch)."
			}
		case 2:
			next := !s.compactMode
			if err := s.com.Workspace.SetCompactMode(config.ScopeGlobal, next); err != nil {
				s.errMsg = err.Error()
				return nil
			}
			s.compactMode = next
			s.errMsg = ""
			s.status = "Compact mode updated in user config."
			return ActionSettingsSyncUI{CompactMode: &next}
		case 3:
			next := !s.adaptiveTheme
			if s.saveGlobalField("options.tui.adaptive_theme", next) == nil {
				s.adaptiveTheme = next
				s.status = "Adaptive terminal theme updated in user config."
				return ActionSettingsSyncUI{AdaptiveTheme: &next}
			}
		case 4:
			next := !s.networkTracing
			if s.saveGlobalField("options.network_tracing", next) == nil {
				s.networkTracing = next
				s.status = "Saved to user config (reopen workspace to apply network tracing)."
			}
		case 5:
			next := !s.blocklistDisabled
			if s.saveGlobalField("permissions.disable_command_blocklist", next) == nil {
				s.blocklistDisabled = next
			}
		case 6:
			next := !s.allowMetadataFetch
			if s.saveGlobalField("permissions.allow_metadata_fetch", next) == nil {
				s.allowMetadataFetch = next
			}
		case 7:
			return s.startEdit(strings.Join(s.allowedCommands, ", "))
		case 8:
			return s.startEdit(strings.Join(s.safeCommands, ", "))
		case 9:
			return s.startEdit(strings.Join(s.blockedCommands, ", "))
		case 10:
			s.toolsMode = toolPolicyWhitelist
			s.tab = SettingsTabTools
			s.rebuildToolRows()
		case 11:
			s.toolsMode = toolPolicyBlacklist
			s.tab = SettingsTabTools
			s.rebuildToolRows()
		case 12:
			s.confirmResetConfig = true
		}
	}
	return nil
}

func (s *Settings) handleSummarizationKey(press tuiloop.KeyPressMsg) Action {
	const count = 5
	switch press.String() {
	case "up", "k":
		s.sumCursor = (s.sumCursor + count - 1) % count
	case "down", "j":
		s.sumCursor = (s.sumCursor + 1) % count
	case "enter", "space":
		switch s.sumCursor {
		case 0:
			next := !s.sumDisabled
			if s.saveGlobalField("options.disable_auto_summarize", next) == nil {
				s.sumDisabled = next
			}
		case 1:
			return s.startEdit(strconv.FormatInt(s.sumCap, 10))
		case 2:
			return s.startEdit(strconv.FormatInt(s.sumMaxTokens, 10))
		case 3:
			next := !s.sumFastMode
			if s.saveGlobalField("options.summarization_fast_mode", next) == nil {
				s.sumFastMode = next
			}
		case 4:
			next := !s.sumCompactV2
			if s.saveGlobalField("options.codex_compaction_v2", next) == nil {
				s.sumCompactV2 = next
			}
		}
	}
	return nil
}

func (s *Settings) handleStorageKey(press tuiloop.KeyPressMsg) Action {
	const count = 8
	switch press.String() {
	case "up", "k":
		s.storCursor = (s.storCursor + count - 1) % count
	case "down", "j":
		s.storCursor = (s.storCursor + 1) % count
	case "r":
		if !s.storageLoading {
			s.storageLoading = true
			return ActionCmd{Cmd: s.loadStorageCmd()}
		}
	case "enter", "space":
		switch s.storCursor {
		case 0:
			next := !s.cleanupEnabled
			if s.saveGlobalField("options.storage_cleanup.enabled", next) == nil {
				s.cleanupEnabled = next
			}
		case 1:
			return s.startEdit(strconv.Itoa(s.maxSizeMB))
		case 2:
			return s.startEdit(strconv.Itoa(s.taskDays))
		case 3:
			return s.startEdit(strconv.Itoa(s.trafficDays))
		case 4:
			return s.startEdit(strconv.Itoa(s.snapshotDays))
		case 5:
			return s.startEdit(strconv.Itoa(s.logDays))
		case 6:
			return s.startEdit(strconv.Itoa(s.archivedDays))
		case 7:
			if !s.cleanupRunning {
				s.cleanupRunning = true
				s.status = "Running storage cleanup…"
				return ActionCmd{Cmd: s.runCleanupCmd()}
			}
		}
	}
	return nil
}

func (s *Settings) handleStatsKey(press tuiloop.KeyPressMsg) Action {
	switch press.String() {
	case "up", "k":
		if s.statsScroll > 0 {
			s.statsScroll--
		}
	case "down", "j":
		s.statsScroll++
	case "pgup", "ctrl+u":
		s.statsScroll = max(0, s.statsScroll-8)
	case "pgdown", "ctrl+d":
		s.statsScroll += 8
	case "a":
		s.statsAllProjects = !s.statsAllProjects
		s.statsLoading = true
		s.statsScroll = 0
		return ActionCmd{Cmd: s.loadStatsCmd(s.statsAllProjects)}
	case "r":
		s.statsLoading = true
		return ActionCmd{Cmd: s.loadStatsCmd(s.statsAllProjects)}
	}
	return nil
}

func (s *Settings) handlePanelsKey(press tuiloop.KeyPressMsg) Action {
	if len(s.panels) == 0 {
		return nil
	}
	switch press.String() {
	case "up", "k":
		s.panelCursor = (s.panelCursor + len(s.panels) - 1) % len(s.panels)
	case "down", "j":
		s.panelCursor = (s.panelCursor + 1) % len(s.panels)
	case "enter", "space":
		return ActionSettingsOpenPanel{DialogID: s.panels[s.panelCursor].id}
	}
	return nil
}

// Draw implements [Dialog].
func (s *Settings) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	t := s.com.Styles
	g := fullScreenGeometry(area)

	title := common.DialogTitle(t, "Crux Settings & Statistics", g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)

	tabY := g.originY + termstyle.Height(title)
	tabBar, spans := renderFullScreenTabs(t, settingsTabLabels, int(s.tab), s.hoveredTab, g.innerWidth, g.originX, tabY)
	s.tabSpans = spans
	divider := fullScreenDivider(t, g.innerWidth)

	var banner string
	switch {
	case s.tab == SettingsTabMemory && s.memoryBannerText() != "":
		banner = t.Dialog.SelectedItem.Render(ansi.Truncate(s.memoryBannerText(), max(10, g.innerWidth), "…"))
	case s.confirmResetConfig:
		banner = t.Dialog.SelectedItem.Render(ansi.Truncate("Reset global user config to defaults (existing files backed up to ~/.ai-cli/backups/)? [y/enter] Yes  [n/esc] Cancel", max(10, g.innerWidth), "…"))
	case s.errMsg != "":
		banner = t.Tool.HookDenied.Render("Error: ") + t.Dialog.NormalItem.Render(ansi.Truncate(s.errMsg, max(10, g.innerWidth-8), "…"))
	case s.status != "":
		banner = t.Tool.HookOK.Render("● ") + t.Dialog.NormalItem.Render(ansi.Truncate(s.status, max(10, g.innerWidth-3), "…"))
	default:
		banner = t.Dialog.SecondaryText.Render(ansi.Truncate("User-level config: "+home.Short(config.GlobalConfigData()), g.innerWidth, "…"))
	}

	helpLine := renderDialogHelp(t, &s.help, s, g.innerWidth)
	chromeLines := termstyle.Height(title) + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(banner) + termstyle.Height(helpLine) + 1
	bodyHeight := max(6, g.innerH-chromeLines)
	s.lastBodyHeight = bodyHeight
	bodyY := tabY + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(banner)

	var body string
	s.bodyRowSpans = s.bodyRowSpans[:0]
	switch s.tab {
	case SettingsTabGeneral:
		body = s.drawGeneralTab(g.innerWidth, bodyHeight, g.originX, bodyY)
	case SettingsTabTools:
		body = s.drawToolsTab(g.innerWidth, bodyHeight, g.originX, bodyY)
	case SettingsTabSummarization:
		body = s.drawSummarizationTab(g.innerWidth, bodyHeight, g.originX, bodyY)
	case SettingsTabStorage:
		body = s.drawStorageTab(g.innerWidth, bodyHeight, g.originX, bodyY)
	case SettingsTabStats:
		body = s.drawStatsTab(g.innerWidth, bodyHeight)
	case SettingsTabPanels:
		body = s.drawPanelsTab(g.innerWidth, bodyHeight, g.originX, bodyY)
	case SettingsTabMemory:
		body = s.drawMemoryTab(g.innerWidth, bodyHeight, g.originX, bodyY)
	}
	bodyBox := termstyle.NewStyle().Width(g.innerWidth).Height(bodyHeight).MaxHeight(bodyHeight).Render(body)

	content := termstyle.JoinVertical(termstyle.Left, title, tabBar, divider, banner, bodyBox, helpLine)
	drawFullScreenView(scr, area, t.Background, g.padX, g.padY, content)
	return nil
}

func wrapPaneStyle(width int, st termstyle.Style, text string) string {
	inner := max(8, width-st.GetHorizontalFrameSize())
	return st.Width(width).MaxWidth(width).Render(ansi.Hardwrap(ansi.Wrap(text, inner, ""), inner, true))
}

func (s *Settings) drawTwoPane(innerWidth, bodyHeight int, left, right string) string {
	if innerWidth < 68 {
		return termstyle.NewStyle().Width(innerWidth).MaxHeight(bodyHeight).Render(left)
	}
	leftW := (innerWidth - 3) / 2
	rightW := innerWidth - leftW - 3
	leftBox := termstyle.NewStyle().Width(leftW).Height(bodyHeight).MaxHeight(bodyHeight).Render(left)
	sep := s.com.Styles.Dialog.SecondaryText.Padding(0, 0).Render(strings.Repeat("│\n", max(0, bodyHeight-1)) + "│")
	rightBox := termstyle.NewStyle().Width(rightW).Height(bodyHeight).MaxHeight(bodyHeight).Render(right)
	return termstyle.JoinHorizontal(termstyle.Top, leftBox, " ", sep, " ", rightBox)
}

func onOff(v bool) string {
	if v {
		return "On"
	}
	return "Off"
}

func formatCSVPreview(items []string) string {
	if len(items) == 0 {
		return "(none)"
	}
	return strings.Join(items, ", ")
}

func (s *Settings) activateBodyRow(idx int) Action {
	enter := tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter}
	switch s.tab {
	case SettingsTabGeneral:
		s.genCursor = idx
		return s.handleGeneralKey(enter)
	case SettingsTabSummarization:
		s.sumCursor = idx
		return s.handleSummarizationKey(enter)
	case SettingsTabStorage:
		s.storCursor = idx
		return s.handleStorageKey(enter)
	case SettingsTabPanels:
		s.panelCursor = idx
		return s.handlePanelsKey(enter)
	}
	return nil
}

func (s *Settings) drawGeneralTab(innerWidth, bodyHeight, originX, bodyY int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}

	rows := []struct {
		label string
		value string
		desc  string
	}{
		{"Delivery Mode", strings.ToUpper(s.deliveryMode), "Queue waits for the active turn; Steer interrupts and redirects mid-turn (alt+s)."},
		{"Default Execution Mode", s.executionMode, "Backend used on launch: in-process, local-daemon (Unix socket/pipe), or remote (saved mTLS connection)."},
		{"Compact TUI Mode", onOff(s.compactMode), "Hide the sidebar and use compact spacing across terminals."},
		{"Adaptive Terminal Theme", onOff(s.adaptiveTheme), "Sync dark/light TUI palette live with terminal color-scheme notifications (DEC mode 2031)."},
		{"Network Traffic Tracing", onOff(s.networkTracing), "Record per-workspace HTTP/WebSocket traffic into a private SQLite DB (reopen workspace to apply)."},
		{"Bash Command Blocklist", onOff(!s.blocklistDisabled), "When Off, disables the built-in bash/package-manager blocklist for trusted debugging workspaces."},
		{"Allow Cloud Metadata Fetch", onOff(s.allowMetadataFetch), "Allow fetch/web_fetch/download tools to reach IMDS/cloud metadata IPs (off by default to block SSRF)."},
		{"Unblocked Commands", formatCSVPreview(s.allowedCommands), "Comma-separated commands removed from the built-in blocklist (e.g. curl, systemctl, brew)."},
		{"Extra Safe Commands", formatCSVPreview(s.safeCommands), "Comma-separated bash command prefixes that skip permission prompts (e.g. docker ps, kubectl get)."},
		{"Extra Blocked Commands", formatCSVPreview(s.blockedCommands), "Comma-separated additional commands always blocked in bash (honored even if built-in blocklist is Off)."},
		{"Project Allowed Tools", formatCSVPreview(s.projectAllowedTools), "Per-project allowlist of tool names, * globs, or @group aliases (empty allows all non-blocked tools; tool_palette stays available). Press Enter to edit in the 2 Tools toggle UI."},
		{"Project Blocked Tools", formatCSVPreview(s.projectBlockedTools), "Per-project denylist of tool names, * globs, or @group aliases (always overrides allowed tools and tool_palette). Press Enter to edit in the 2 Tools toggle UI."},
		{"Reset User Config", "[Enter to reset]", "Back up user-level crux.json and cruxrc to ~/.ai-cli/backups/ and restore default settings. Conversations, project workspaces, and mTLS keys are preserved (use alt+c → 3 Server Service → [X] to reset server keys)."},
	}

	s.genScroll = clampScrollForCursor(s.genScroll, s.genCursor, bodyHeight, len(rows))
	var leftLines []string
	rowY := bodyY
	end := min(len(rows), s.genScroll+bodyHeight)
	for i := s.genScroll; i < end; i++ {
		r := rows[i]
		line := fmt.Sprintf(" %-26s %s", r.label+":", r.value)
		line = ansi.Truncate(line, max(6, leftW), "…")
		s.bodyRowSpans = append(s.bodyRowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowY, originX+leftW, rowY+1)})
		switch i {
		case s.genCursor:
			leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
			rowY++
			if s.editing {
				s.input.SetWidth(max(10, leftW-4))
				rendered := t.Dialog.InputPrompt.Render(s.input.View())
				leftLines = append(leftLines, rendered)
				rowY += termstyle.Height(rendered)
			}
		case s.hoveredBodyRow:
			leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
			rowY++
		default:
			leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
			rowY++
		}
	}

	cur := rows[s.genCursor]
	rightW := max(24, innerWidth-leftW-3)
	scopeLabel := "Global user config"
	actionHint := "Press Enter to toggle or edit."
	switch s.genCursor {
	case 10, 11:
		scopeLabel = "Workspace (per-project override)"
		actionHint = "Press Enter to open interactive checkbox toggles in the 2 Tools tab."
	case 12:
		actionHint = "Press Enter to back up and reset global user config."
	}
	rightLines := []string{
		wrapPaneStyle(rightW, t.Dialog.TitleText, cur.label),
		"",
		wrapPaneStyle(rightW, t.Dialog.NormalItem, cur.desc),
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Scope: "+scopeLabel),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Path:  "+home.Short(config.GlobalConfigData())),
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, actionHint),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Per-project cruxrc/crux.json still overrides when present."),
	}
	return s.drawTwoPane(innerWidth, bodyHeight, strings.Join(leftLines, "\n"), strings.Join(rightLines, "\n"))
}

func (s *Settings) drawSummarizationTab(innerWidth, bodyHeight, originX, bodyY int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}
	numStr := func(v int64) string {
		if v == 0 {
			return "Model default"
		}
		return strconv.FormatInt(v, 10)
	}
	rows := []struct {
		label string
		value string
		desc  string
	}{
		{"Auto Summarization", onOff(!s.sumDisabled), "Automatically summarize and compact conversations when approaching the context window limit."},
		{"Context Window Cap", numStr(s.sumCap), "Optional token cap lowering when auto-summarization triggers (0 uses the model's full window)."},
		{"Summary Output Tokens", numStr(s.sumMaxTokens), "Optional max output token budget for readable local summaries (0 uses model default)."},
		{"Codex Fast Mode", onOff(s.sumFastMode), "Use priority service tier for Codex compaction and summaries only."},
		{"Codex Compaction v2", onOff(s.sumCompactV2), "Experimental: provider-side encrypted compaction without a readable summary."},
	}

	var leftLines []string
	rowY := bodyY
	for i, r := range rows {
		line := fmt.Sprintf(" %-24s %s", r.label+":", r.value)
		line = ansi.Truncate(line, max(6, leftW), "…")
		s.bodyRowSpans = append(s.bodyRowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowY, originX+leftW, rowY+1)})
		switch i {
		case s.sumCursor:
			leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
			rowY++
			if s.editing {
				s.input.SetWidth(max(10, leftW-4))
				rendered := t.Dialog.InputPrompt.Render(s.input.View())
				leftLines = append(leftLines, rendered)
				rowY += termstyle.Height(rendered)
			}
		case s.hoveredBodyRow:
			leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
			rowY++
		default:
			leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
			rowY++
		}
	}

	cur := rows[s.sumCursor]
	rightW := max(24, innerWidth-leftW-3)
	rightLines := []string{
		wrapPaneStyle(rightW, t.Dialog.TitleText, cur.label),
		"",
		wrapPaneStyle(rightW, t.Dialog.NormalItem, cur.desc),
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Saved globally to user config."),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Applies to newly admitted turns."),
	}
	return s.drawTwoPane(innerWidth, bodyHeight, strings.Join(leftLines, "\n"), strings.Join(rightLines, "\n"))
}

func (s *Settings) drawStorageTab(innerWidth, bodyHeight, originX, bodyY int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}
	daysStr := func(d int) string {
		if d == 0 {
			return "Disabled"
		}
		return fmt.Sprintf("%d days", d)
	}
	sizeStr := func(mb int) string {
		if mb == 0 {
			return "Unlimited"
		}
		return fmt.Sprintf("%d MiB", mb)
	}
	runLabel := "[ Run Cleanup Now ]"
	if s.cleanupRunning {
		runLabel = "[ Cleaning up… ]"
	}
	rows := []struct {
		label string
		value string
	}{
		{"Auto-Cleanup on Startup", onOff(s.cleanupEnabled)},
		{"Disposable Size Cap", sizeStr(s.maxSizeMB)},
		{"Task Files Retention", daysStr(s.taskDays)},
		{"Traffic DB Retention", daysStr(s.trafficDays)},
		{"File Snapshot Retention", daysStr(s.snapshotDays)},
		{"Log File Retention", daysStr(s.logDays)},
		{"Prune Archived Sessions", daysStr(s.archivedDays)},
		{runLabel, ""},
	}

	s.storScroll = clampScrollForCursor(s.storScroll, s.storCursor, bodyHeight, len(rows))
	var leftLines []string
	rowY := bodyY
	end := min(len(rows), s.storScroll+bodyHeight)
	for i := s.storScroll; i < end; i++ {
		r := rows[i]
		line := " " + r.label
		if r.value != "" {
			line = fmt.Sprintf(" %-25s %s", r.label+":", r.value)
		}
		line = ansi.Truncate(line, max(6, leftW), "…")
		s.bodyRowSpans = append(s.bodyRowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowY, originX+leftW, rowY+1)})
		switch i {
		case s.storCursor:
			leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
			rowY++
			if s.editing {
				s.input.SetWidth(max(10, leftW-4))
				rendered := t.Dialog.InputPrompt.Render(s.input.View())
				leftLines = append(leftLines, rendered)
				rowY += termstyle.Height(rendered)
			}
		case s.hoveredBodyRow:
			leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
			rowY++
		default:
			leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
			rowY++
		}
	}

	rightW := max(24, innerWidth-leftW-3)
	rep := s.storageReport
	var rightLines []string
	rightLines = append(rightLines,
		wrapPaneStyle(rightW, t.Dialog.TitleText, "Centralized User Storage"),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Root:   "+home.Short(rep.WorkspacesRoot)),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Active: "+home.Short(rep.CurrentDataDir)),
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, fmt.Sprintf("Workspaces tracked: %d", rep.WorkspaceCount)),
		"",
	)
	if s.storageLoading {
		rightLines = append(rightLines, t.Dialog.SecondaryText.Render("Calculating disk usage…"))
	} else {
		maxCat := max(int64(1), rep.TotalBytes)
		barW := max(8, min(18, rightW-26))
		cats := []struct {
			name  string
			bytes int64
		}{
			{"Conversations", rep.ConversationsBytes},
			{"Tasks", rep.TasksBytes},
			{"Snapshots", rep.SnapshotsBytes},
			{"Traffic DBs", rep.TrafficBytes},
			{"Logs", rep.LogsBytes},
			{"Other", rep.OtherBytes},
		}
		for _, c := range cats {
			rightLines = append(rightLines, fmt.Sprintf("%-13s %9s %s",
				c.name, stats.FormatBytes(c.bytes), renderBar(c.bytes, maxCat, barW)))
		}
		rightLines = append(rightLines, "",
			t.Dialog.TitleText.Render(fmt.Sprintf("Total: %s (Disposable: %s)",
				stats.FormatBytes(rep.TotalBytes), stats.FormatBytes(rep.DisposableBytes()))),
		)
	}
	if s.lastCleanup != nil {
		rightLines = append(rightLines, "",
			t.Tool.HookOK.Render(fmt.Sprintf("Last run: -%d files, freed %s",
				s.lastCleanup.FilesRemoved, stats.FormatBytes(s.lastCleanup.BytesFreed))),
		)
	}
	return s.drawTwoPane(innerWidth, bodyHeight, strings.Join(leftLines, "\n"), strings.Join(rightLines, "\n"))
}

func (s *Settings) drawStatsTab(innerWidth, bodyHeight int) string {
	t := s.com.Styles
	scopeLabel := "Current Workspace"
	if s.statsAllProjects {
		scopeLabel = "All Workspaces"
	}
	if s.statsLoading {
		return t.Dialog.SecondaryText.Render("Loading usage statistics (" + scopeLabel + ")…")
	}
	if s.statsData == nil || s.statsData.Total.TotalSessions == 0 {
		return strings.Join([]string{
			t.Dialog.TitleText.Render("Usage Statistics · " + scopeLabel),
			"",
			t.Dialog.SecondaryText.Render("No sessions recorded yet in " + strings.ToLower(scopeLabel) + "."),
			t.Dialog.SecondaryText.Render("Press 'a' to switch between Current Workspace and All Workspaces, or 'r' to refresh."),
		}, "\n")
	}

	d := s.statsData
	var lines []string
	lines = append(lines,
		t.Dialog.TitleText.Render(fmt.Sprintf("Usage Statistics · %s (%d workspace(s))", scopeLabel, d.ProjectCount))+
			"  "+t.Dialog.SecondaryText.Render("[a: toggle scope · r: refresh]"),
		"",
		fmt.Sprintf("Sessions: %-7d   Messages: %-8d   Est. Cost: $%.4f   Avg Resp: %.1fs",
			d.Total.TotalSessions, d.Total.TotalMessages, d.Total.TotalCost, d.AvgResponseTimeMs/1000.0),
		fmt.Sprintf("Tokens:   %-7s   Prompt:   %-8s   Completion: %-8s   Avg/Sess: %s",
			stats.FormatTokens(d.Total.TotalTokens),
			stats.FormatTokens(d.Total.TotalPromptTokens),
			stats.FormatTokens(d.Total.TotalCompletionTokens),
			stats.FormatTokens(int64(d.Total.AvgTokensPerSession))),
		"",
	)

	barW := max(10, min(28, innerWidth-42))

	// Recent daily activity (up to last 10 active days).
	if len(d.RecentActivity) > 0 {
		lines = append(lines, t.Dialog.TitleText.Render("Recent Daily Activity (Tokens)"))
		recent := d.RecentActivity
		if len(recent) > 10 {
			recent = recent[len(recent)-10:]
		}
		var maxTok int64 = 1
		for _, r := range recent {
			if r.TotalTokens > maxTok {
				maxTok = r.TotalTokens
			}
		}
		for _, r := range recent {
			lines = append(lines, fmt.Sprintf("  %s  %s  %8s tok  (%d sess, $%.3f)",
				r.Day, renderBar(r.TotalTokens, maxTok, barW), stats.FormatTokens(r.TotalTokens), r.SessionCount, r.Cost))
		}
		lines = append(lines, "")
	}

	// Top models.
	if len(d.UsageByModel) > 0 {
		lines = append(lines, t.Dialog.TitleText.Render("Top Models (Assistant Messages)"))
		limit := min(8, len(d.UsageByModel))
		maxMsg := max(int64(1), d.UsageByModel[0].MessageCount)
		for i := 0; i < limit; i++ {
			m := d.UsageByModel[i]
			label := ansi.Truncate(m.Provider+"/"+m.Model, 30, "…")
			lines = append(lines, fmt.Sprintf("  %-30s  %s  %d", label, renderBar(m.MessageCount, maxMsg, barW), m.MessageCount))
		}
		lines = append(lines, "")
	}

	// Top tools.
	if len(d.ToolUsage) > 0 {
		lines = append(lines, t.Dialog.TitleText.Render("Top Tools (Calls)"))
		limit := min(8, len(d.ToolUsage))
		maxCalls := max(int64(1), d.ToolUsage[0].CallCount)
		for i := 0; i < limit; i++ {
			tu := d.ToolUsage[i]
			label := ansi.Truncate(tu.ToolName, 24, "…")
			lines = append(lines, fmt.Sprintf("  %-24s  %s  %d", label, renderBar(tu.CallCount, maxCalls, barW), tu.CallCount))
		}
		lines = append(lines, "")
	}

	// Day-of-week distribution.
	if len(d.UsageByDayOfWeek) > 0 {
		lines = append(lines, t.Dialog.TitleText.Render("Sessions by Day of Week"))
		var maxSess int64 = 1
		for _, dow := range d.UsageByDayOfWeek {
			if dow.SessionCount > maxSess {
				maxSess = dow.SessionCount
			}
		}
		for _, dow := range d.UsageByDayOfWeek {
			lines = append(lines, fmt.Sprintf("  %-9s  %s  %d sess (%s tok)",
				dow.DayName, renderBar(dow.SessionCount, maxSess, barW), dow.SessionCount, stats.FormatTokens(dow.PromptTokens+dow.CompletionTokens)))
		}
	}

	maxScroll := max(0, len(lines)-bodyHeight)
	if s.statsScroll > maxScroll {
		s.statsScroll = maxScroll
	}
	end := min(len(lines), s.statsScroll+bodyHeight)
	visible := lines[s.statsScroll:end]
	for i := range visible {
		visible[i] = ansi.Truncate(visible[i], innerWidth, "…")
	}
	return strings.Join(visible, "\n")
}

func (s *Settings) drawPanelsTab(innerWidth, bodyHeight, originX, bodyY int) string {
	t := s.com.Styles
	leftW := innerWidth
	if innerWidth >= 68 {
		leftW = (innerWidth - 3) / 2
	}
	s.panelScroll = clampScrollForCursor(s.panelScroll, s.panelCursor, bodyHeight, len(s.panels))
	var leftLines []string
	end := min(len(s.panels), s.panelScroll+bodyHeight)
	for i := s.panelScroll; i < end; i++ {
		p := s.panels[i]
		shortcut := ""
		if p.shortcut != "" {
			shortcut = " [" + p.shortcut + "]"
		}
		line := ansi.Truncate(" "+p.title+shortcut, max(6, leftW), "…")
		s.bodyRowSpans = append(s.bodyRowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, bodyY+(i-s.panelScroll), originX+leftW, bodyY+(i-s.panelScroll)+1)})
		switch i {
		case s.panelCursor:
			leftLines = append(leftLines, t.Dialog.SelectedItem.Width(leftW).Render(line))
		case s.hoveredBodyRow:
			leftLines = append(leftLines, t.Dialog.NormalItem.Underline(true).Width(leftW).Render(line))
		default:
			leftLines = append(leftLines, t.Dialog.NormalItem.Width(leftW).Render(line))
		}
	}
	cur := s.panels[s.panelCursor]
	rightW := max(24, innerWidth-leftW-3)
	rightLines := []string{
		wrapPaneStyle(rightW, t.Dialog.TitleText, cur.title),
		"",
		wrapPaneStyle(rightW, t.Dialog.NormalItem, cur.summary),
		"",
		wrapPaneStyle(rightW, t.Dialog.SecondaryText, "Press Enter to open."),
	}
	return s.drawTwoPane(innerWidth, bodyHeight, strings.Join(leftLines, "\n"), strings.Join(rightLines, "\n"))
}

func renderBar(val, maxVal int64, width int) string {
	if width <= 0 {
		return ""
	}
	if maxVal <= 0 || val <= 0 {
		return strings.Repeat("░", width)
	}
	filled := int((val * int64(width)) / maxVal)
	if filled == 0 && val > 0 {
		filled = 1
	}
	if filled > width {
		filled = width
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}
