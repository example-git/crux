package dialog

import (
	"os"
	"strings"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/spinner"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/commands"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/selfupdate"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/list"
	"github.com/example-git/crux/internal/ui/styles"
)

// CommandsID is the identifier for the commands dialog.
const CommandsID = "commands"

// CommandType represents the type of commands being displayed.
type CommandType uint

// String returns the string representation of the CommandType.
func (c CommandType) String() string { return []string{"System", "User", "MCP"}[c] }

const (
	sidebarCompactModeBreakpoint = 120
)

const (
	SystemCommands CommandType = iota
	UserCommands
	MCPPrompts
)

// Commands represents a dialog that shows available commands.
type dockerMCPAvailabilityCheckedMsg struct {
	available bool
}

type Commands struct {
	com    *common.Common
	keyMap struct {
		Select,
		UpDown,
		Next,
		Previous,
		Tab,
		ShiftTab,
		Close key.Binding
	}

	sessionID  string
	hasSession bool
	hasTodos   bool
	hasQueue   bool
	selected   CommandType

	spinner spinner.Model
	loading bool

	help  help.Model
	input textinput.Model
	list  *list.FilterableList

	windowWidth int

	customCommands []commands.CustomCommand
	mcpPrompts     []commands.MCPPrompt

	dockerMCPAvailable     *bool
	dockerMCPCheckInFlight bool
}

var _ Dialog = (*Commands)(nil)

// NewCommands creates a new commands dialog.
func NewCommands(com *common.Common, sessionID string, hasSession, hasTodos, hasQueue bool, customCommands []commands.CustomCommand, mcpPrompts []commands.MCPPrompt) (*Commands, error) {
	c := &Commands{
		com:            com,
		selected:       SystemCommands,
		sessionID:      sessionID,
		hasSession:     hasSession,
		hasTodos:       hasTodos,
		hasQueue:       hasQueue,
		customCommands: customCommands,
		mcpPrompts:     mcpPrompts,
	}

	help := help.New()
	help.Styles = com.Styles.DialogHelpStyles()

	c.help = help

	c.list = list.NewFilterableList()
	c.list.Focus()
	c.list.SetSelected(0)

	c.input = textinput.New()
	c.input.SetVirtualCursor(false)
	c.input.Placeholder = "Type to filter"
	c.input.SetStyles(com.Styles.TextInput)
	c.input.Focus()

	c.keyMap.Select = key.NewBinding(
		key.WithKeys("enter", "ctrl+y"),
		key.WithHelp("enter", "confirm"),
	)
	c.keyMap.UpDown = key.NewBinding(
		key.WithKeys("up", "down"),
		key.WithHelp("↑/↓", "choose"),
	)
	c.keyMap.Next = key.NewBinding(
		key.WithKeys("down", "ctrl+n"),
		key.WithHelp("↓", "next item"),
	)
	c.keyMap.Previous = key.NewBinding(
		key.WithKeys("up", "ctrl+shift+n", "ctrl+shift+N", "ctrl+N", "ctrl+p", "alt+n"),
		key.WithHelp("↑", "previous item"),
	)
	c.keyMap.Tab = key.NewBinding(
		key.WithKeys("tab"),
		key.WithHelp("tab", "switch selection"),
	)
	c.keyMap.ShiftTab = key.NewBinding(
		key.WithKeys("shift+tab"),
		key.WithHelp("shift+tab", "switch selection prev"),
	)
	closeKey := CloseKey
	closeKey.SetHelp("esc", "cancel")
	c.keyMap.Close = closeKey

	if available, known := config.DockerMCPAvailabilityCached(); known {
		c.dockerMCPAvailable = &available
	}

	// Set initial commands
	c.setCommandItems(c.selected)

	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = com.Styles.Dialog.Spinner
	c.spinner = s

	return c, nil
}

// ID implements Dialog.
func (c *Commands) ID() string {
	return CommandsID
}

// HandleMsg implements [Dialog].
func (c *Commands) HandleMsg(msg tuiloop.Msg) Action {
	switch msg := msg.(type) {
	case dockerMCPAvailabilityCheckedMsg:
		c.dockerMCPAvailable = &msg.available
		c.dockerMCPCheckInFlight = false
		if c.selected == SystemCommands {
			// Preserve the current selection across the rebuild to avoid reset
			var prevID string
			if item, ok := c.list.SelectedItem().(*CommandItem); ok && item != nil {
				prevID = item.id
			}
			c.setCommandItems(c.selected)
			if prevID != "" {
				for i, it := range c.list.FilteredItems() {
					if ci, ok := it.(*CommandItem); ok && ci != nil && ci.id == prevID {
						c.list.SetSelected(i)
						c.list.ScrollToSelected()
						break
					}
				}
			}
		}
		return nil
	case spinner.TickMsg:
		if c.loading {
			var cmd tuiloop.Cmd
			c.spinner, cmd = c.spinner.Update(msg)
			return ActionCmd{Cmd: cmd}
		}
	case tuiloop.KeyPressMsg:
		switch {
		case key.Matches(msg, c.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, c.keyMap.Previous) || IsPrevItemKey(msg):
			c.list.Focus()
			if c.list.IsSelectedFirst() {
				c.list.SelectLast()
			} else {
				c.list.SelectPrev()
			}
			c.list.ScrollToSelected()
		case key.Matches(msg, c.keyMap.Next) || IsNextItemKey(msg):
			c.list.Focus()
			if c.list.IsSelectedLast() {
				c.list.SelectFirst()
			} else {
				c.list.SelectNext()
			}
			c.list.ScrollToSelected()
		case key.Matches(msg, c.keyMap.Select):
			if selectedItem := c.list.SelectedItem(); selectedItem != nil {
				if item, ok := selectedItem.(*CommandItem); ok && item != nil {
					return item.Action()
				}
			}
		case key.Matches(msg, c.keyMap.Tab):
			if len(c.customCommands) > 0 || len(c.mcpPrompts) > 0 {
				c.selected = c.nextCommandType()
				c.setCommandItems(c.selected)
			}
		case key.Matches(msg, c.keyMap.ShiftTab):
			if len(c.customCommands) > 0 || len(c.mcpPrompts) > 0 {
				c.selected = c.previousCommandType()
				c.setCommandItems(c.selected)
			}
		default:
			var cmd tuiloop.Cmd
			if c.selected == SystemCommands && c.input.Value() == "" && msg.Mod != 0 {
				for _, item := range c.defaultCommands() {
					if msg.String() == item.Shortcut() {
						return item.Action()
					}
				}
			}
			for _, item := range c.list.FilteredItems() {
				if item, ok := item.(*CommandItem); ok && item != nil {
					if msg.String() == item.Shortcut() {
						return item.Action()
					}
				}
			}
			wasEmpty := c.input.Value() == ""
			c.input, cmd = c.input.Update(msg)
			value := c.input.Value()
			if c.selected == SystemCommands && wasEmpty != (value == "") {
				c.list.SetItems(c.systemItems(value != "")...)
			}
			c.list.SetFilter(value)
			c.list.ScrollToTop()
			c.list.SetSelected(0)
			return ActionCmd{cmd}
		}
	}
	return nil
}

func checkDockerMCPAvailabilityCmd() tuiloop.Cmd {
	return func() tuiloop.Msg {
		return dockerMCPAvailabilityCheckedMsg{available: config.RefreshDockerMCPAvailability()}
	}
}

func (c *Commands) InitialCmd() tuiloop.Cmd {
	if c.dockerMCPAvailable != nil || c.dockerMCPCheckInFlight {
		return nil
	}
	c.dockerMCPCheckInFlight = true
	return checkDockerMCPAvailabilityCmd()
}

// Cursor returns the cursor position relative to the dialog.
func (c *Commands) Cursor() *tuiloop.Cursor {
	return InputCursor(c.com.Styles, c.input.Cursor())
}

// commandsRadioView generates the command type selector radio buttons.
func commandsRadioView(sty *styles.Styles, selected CommandType, hasUserCmds bool, hasMCPPrompts bool) string {
	if !hasUserCmds && !hasMCPPrompts {
		return ""
	}

	selectedFn := func(t CommandType) string {
		if t == selected {
			return sty.Radio.On.Padding(0, 1).Render() + sty.Radio.Label.Render(t.String())
		}
		return sty.Radio.Off.Padding(0, 1).Render() + sty.Radio.Label.Render(t.String())
	}

	parts := []string{
		selectedFn(SystemCommands),
	}

	if hasUserCmds {
		parts = append(parts, selectedFn(UserCommands))
	}
	if hasMCPPrompts {
		parts = append(parts, selectedFn(MCPPrompts))
	}

	return strings.Join(parts, " ")
}

// Draw implements [Dialog].
func (c *Commands) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	t := c.com.Styles
	width := max(0, min(defaultDialogMaxWidth, area.Dx()-t.Dialog.View.GetHorizontalBorderSize()))
	height := max(0, min(defaultDialogHeight, area.Dy()-t.Dialog.View.GetVerticalBorderSize()))
	c.SetWindowWidth(area.Dx())

	innerWidth := width - c.com.Styles.Dialog.View.GetHorizontalFrameSize()
	heightOffset := t.Dialog.Title.GetVerticalFrameSize() + titleContentHeight +
		t.Dialog.InputPrompt.GetVerticalFrameSize() + inputContentHeight +
		t.Dialog.HelpView.GetVerticalFrameSize() +
		t.Dialog.View.GetVerticalFrameSize()

	c.input.SetWidth(dialogInputTextWidth(t, c.input, innerWidth))

	c.list.SetSize(innerWidth, max(0, height-heightOffset))

	// Hide the shortcut hints uniformly when the widest would crowd names.
	applyInfoColumnVisibility(c.list.FilteredItems(), innerWidth, commandInfoMaxPercent)

	rc := NewRenderContext(t, width)
	rc.Title = "Commands"
	rc.TitleInfo = commandsRadioView(t, c.selected, len(c.customCommands) > 0, len(c.mcpPrompts) > 0)
	inputView := t.Dialog.InputPrompt.Render(c.input.View())
	rc.AddPart(inputView)
	listView := t.Dialog.List.Height(c.list.Height()).Render(c.list.Render())
	rc.AddPart(listView)
	rc.Help = renderDialogHelp(t, &c.help, c, innerWidth)

	if c.loading {
		rc.Help = t.Dialog.HelpView.Width(innerWidth).Render(c.spinner.View() + " Generating Prompt...")
	}

	view := rc.Render()

	cur := c.Cursor()
	DrawCenterCursor(scr, area, view, cur)
	return cur
}

// ShortHelp implements [help.KeyMap].
func (c *Commands) ShortHelp() []key.Binding {
	return []key.Binding{
		c.keyMap.Tab,
		c.keyMap.UpDown,
		c.keyMap.Select,
		c.keyMap.Close,
	}
}

// FullHelp implements [help.KeyMap].
func (c *Commands) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{c.keyMap.Select, c.keyMap.Next, c.keyMap.Previous, c.keyMap.Tab},
		{c.keyMap.Close},
	}
}

// nextCommandType returns the next command type in the cycle.
func (c *Commands) nextCommandType() CommandType {
	switch c.selected {
	case SystemCommands:
		if len(c.customCommands) > 0 {
			return UserCommands
		}
		if len(c.mcpPrompts) > 0 {
			return MCPPrompts
		}
		fallthrough
	case UserCommands:
		if len(c.mcpPrompts) > 0 {
			return MCPPrompts
		}
		fallthrough
	case MCPPrompts:
		return SystemCommands
	default:
		return SystemCommands
	}
}

// previousCommandType returns the previous command type in the cycle.
func (c *Commands) previousCommandType() CommandType {
	switch c.selected {
	case SystemCommands:
		if len(c.mcpPrompts) > 0 {
			return MCPPrompts
		}
		if len(c.customCommands) > 0 {
			return UserCommands
		}
		return SystemCommands
	case UserCommands:
		return SystemCommands
	case MCPPrompts:
		if len(c.customCommands) > 0 {
			return UserCommands
		}
		return SystemCommands
	default:
		return SystemCommands
	}
}

// Keep direct section commands searchable without listing them beside their parent menus.
func (c *Commands) systemItems(searching bool) []list.FilterableItem {
	var items []list.FilterableItem
	for _, cmd := range c.defaultCommands() {
		if !searching {
			switch a := cmd.Action().(type) {
			case ActionOpenSettings:
				if a.Tab != SettingsTabGeneral {
					continue
				}
			case ActionOpenServerConnections, ActionOpenProviderStudio:
				continue
			case ActionOpenDialog:
				switch a.DialogID {
				case CodebaseIndexID, MCPServersID, PathTranslationID, NotificationsID, InstructionsID, SummarizationID, AgentDefinitionsID, ErrorsID, AccountSwitcherID, AuthenticationHistoryID, SavedAuthenticationID:
					continue
				}
			}
		}
		items = append(items, cmd)
	}
	return items
}

// setCommandItems sets the command items based on the specified command type.
func (c *Commands) setCommandItems(commandType CommandType) {
	c.selected = commandType

	commandItems := []list.FilterableItem{}
	switch c.selected {
	case SystemCommands:
		commandItems = c.systemItems(false)
	case UserCommands:
		for _, cmd := range c.customCommandItems() {
			commandItems = append(commandItems, cmd)
		}
	case MCPPrompts:
		for _, cmd := range c.mcpPromptItems() {
			commandItems = append(commandItems, cmd)
		}
	}

	c.list.SetItems(commandItems...)
	c.list.SetFilter("")
	c.list.ScrollToTop()
	c.list.SetSelected(0)
	c.input.SetValue("")
}

// customCommandItems returns the user custom command items.
func (c *Commands) customCommandItems() []*CommandItem {
	items := make([]*CommandItem, 0, len(c.customCommands))
	for _, cmd := range c.customCommands {
		var action Action
		if cmd.Skill != nil {
			action = ActionAttachSkill{ID: cmd.Skill.SkillFilePath, Name: cmd.Skill.Name}
		} else {
			action = ActionRunCustomCommand{
				Content:   cmd.Content,
				Arguments: cmd.Arguments,
				Skill:     cmd.Skill,
			}
		}
		item := NewCommandItem(c.com.Styles, "custom_"+cmd.ID, cmd.Name, "", action)
		if cmd.Skill != nil {
			item = item.WithDescription(cmd.Skill.Description)
		}
		items = append(items, item)
	}
	return items
}

// mcpPromptItems returns the MCP prompt command items.
func (c *Commands) mcpPromptItems() []*CommandItem {
	items := make([]*CommandItem, 0, len(c.mcpPrompts))
	for _, cmd := range c.mcpPrompts {
		action := ActionRunMCPPrompt{
			Title:       cmd.Title,
			Description: cmd.Description,
			PromptID:    cmd.PromptID,
			ClientID:    cmd.ClientID,
			Arguments:   cmd.Arguments,
		}
		items = append(items, NewCommandItem(c.com.Styles, "mcp_"+cmd.ID, cmd.PromptID, "", action))
	}
	return items
}

// AllItems returns every available command item across all command types
// (system, user, and MCP prompts). Used for inline command completions.
func (c *Commands) AllItems() []*CommandItem {
	items := c.defaultCommands()
	items = append(items, c.customCommandItems()...)
	items = append(items, c.mcpPromptItems()...)
	return items
}

// SetWindowWidth updates terminal-width-dependent command availability.
func (c *Commands) SetWindowWidth(width int) {
	if width == c.windowWidth {
		return
	}
	c.windowWidth = width
	if c.selected == SystemCommands {
		c.setCommandItems(c.selected)
	}
}

// defaultCommands returns the list of default system commands.
func (c *Commands) defaultCommands() []*CommandItem {
	commands := []*CommandItem{
		NewCommandItem(c.com.Styles, "new_session", "New Session", "ctrl+n", ActionNewSession{}).WithAliases("clear"),
		NewCommandItem(c.com.Styles, "goal", "Set or Manage Goal", "", ActionInsertCommand{Value: "/goal "}).WithDescription("/goal <objective> or /goal set <objective> starts a goal for this session."),
		NewCommandItem(c.com.Styles, "goal-status", "Goal Status", "", ActionInsertCommand{Value: "/goal status"}).WithDescription("/goal or /goal status shows the objective and state."),
		NewCommandItem(c.com.Styles, "goal-stop", "Stop Goal", "esc", ActionInsertCommand{Value: "/goal stop"}).WithDescription("/goal stop cancels now; /goal resume continues later."),
		NewCommandItem(c.com.Styles, "goal-pause", "Pause Goal", "", ActionInsertCommand{Value: "/goal pause"}).WithDescription("/goal pause lets this turn finish, then pauses."),
		NewCommandItem(c.com.Styles, "goal-resume", "Resume Goal", "", ActionInsertCommand{Value: "/goal resume"}).WithDescription("/goal resume continues the goal in this session."),
		NewCommandItem(c.com.Styles, "goal-complete", "Complete Goal", "", ActionInsertCommand{Value: "/goal complete"}).WithDescription("/goal complete marks the goal as finished."),
		NewCommandItem(c.com.Styles, "goal-clear", "Clear Goal", "", ActionInsertCommand{Value: "/goal clear"}).WithDescription("/goal clear removes the saved goal."),
		NewCommandItem(c.com.Styles, "switch_session", "Sessions", "ctrl+s", ActionOpenDialog{SessionsID}),
		NewCommandItem(c.com.Styles, "switch_model", "Switch Model", "ctrl+l", ActionOpenDialog{ModelsID}),
	}

	// Only show compact command if there's an active session
	if c.hasSession {
		commands = append(commands, NewCommandItem(c.com.Styles, "find", "Find in Transcript", "/", ActionOpenTranscriptSearch{}).WithAliases("search", "grep"))
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_plan", "Toggle Plan Mode", "shift+tab", ActionTogglePlanMode{}).WithAliases("plan"))
		commands = append(commands, NewCommandItem(c.com.Styles, "cancel_plan", "Cancel Plan Mode", "", ActionCancelPlanMode{}).WithAliases("exit plan", "stop plan"))
		commands = append(commands, NewCommandItem(c.com.Styles, "summarize", "Summarize Session", "", ActionSummarize{SessionID: c.sessionID}))
		commands = append(commands, NewCommandItem(c.com.Styles, "diff", "View Session Diffs", "", ActionOpenDialog{DiffID}).WithAliases("changes", "files"))
		commands = append(commands, NewCommandItem(c.com.Styles, "rewind", "Rewind Session", "esc esc", ActionOpenDialog{RewindID}))
	}

	// Add reasoning toggle for models that support it
	cfg := c.com.Config()
	if agentCfg, ok := cfg.Agents[config.AgentCoder]; ok {
		providerCfg := cfg.GetProviderForModel(agentCfg.Model)
		model := cfg.GetModelByType(agentCfg.Model)
		if providerCfg != nil && model != nil && model.CanReason {
			selectedModel := cfg.Models[agentCfg.Model]

			// Anthropic models: thinking toggle
			if model.CanReason && len(model.ReasoningLevels) == 0 {
				status := "Enable"
				if selectedModel.Think {
					status = "Disable"
				}
				commands = append(commands, NewCommandItem(c.com.Styles, "toggle_thinking", status+" Thinking Mode", "", ActionToggleThinking{}))
			}

			// OpenAI models: reasoning effort dialog
			if len(model.ReasoningLevels) > 0 {
				commands = append(commands, NewCommandItem(c.com.Styles, "select_reasoning_effort", "Select Reasoning Effort", "", ActionOpenDialog{
					DialogID: ReasoningID,
				}))
			}
		}
	}
	// Only show toggle compact mode command if window width is larger than compact breakpoint (120)
	if c.windowWidth >= sidebarCompactModeBreakpoint && c.hasSession {
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_sidebar", "Toggle Sidebar", "", ActionToggleCompactMode{}))
	}
	if c.hasSession {
		cfgPrime := c.com.Config()
		agentCfg := cfgPrime.Agents[config.AgentCoder]
		model := cfgPrime.GetModelByType(agentCfg.Model)
		if model != nil && model.SupportsImages {
			commands = append(commands, NewCommandItem(c.com.Styles, "file_picker", "Open File Picker", "ctrl+f", ActionOpenDialog{
				DialogID: FilePickerID,
			}))
		}
	}

	// Add external editor command if $EDITOR is available.
	//
	// TODO: Use [tuiloop.EnvMsg] to get environment variable instead of os.Getenv;
	// because os.Getenv does IO is breaks the TEA paradigm and is generally an
	// antipattern.
	if os.Getenv("EDITOR") != "" {
		commands = append(commands, NewCommandItem(c.com.Styles, "open_external_editor", "Open External Editor", "ctrl+o", ActionExternalEditor{}))
	}

	// Add Docker MCP command if available and not already enabled.
	if !cfg.IsDockerMCPEnabled() && c.dockerMCPAvailable != nil && *c.dockerMCPAvailable {
		commands = append(commands, NewCommandItem(c.com.Styles, "enable_docker_mcp", "Enable Docker MCP Catalog", "", ActionEnableDockerMCP{}))
	}

	// Add disable Docker MCP command if it's currently enabled
	if cfg.IsDockerMCPEnabled() {
		commands = append(commands, NewCommandItem(c.com.Styles, "disable_docker_mcp", "Disable Docker MCP Catalog", "", ActionDisableDockerMCP{}))
	}

	if c.hasTodos || c.hasQueue {
		var label string
		switch {
		case c.hasTodos && c.hasQueue:
			label = "Toggle To-Dos/Queue"
		case c.hasQueue:
			label = "Toggle Queue"
		default:
			label = "Toggle To-Dos"
		}
		commands = append(commands, NewCommandItem(c.com.Styles, "toggle_pills", label, "ctrl+t", ActionTogglePills{}))
	}

	// Account management: login, logout, and the account switcher live in
	// this menu (no key combos; the bottom bar is out of space).
	commands = append(commands,
		NewCommandItem(c.com.Styles, "settings", "Global Settings", "alt+,", ActionOpenSettings{Tab: SettingsTabGeneral}).WithAliases("prefs", "preferences", "config"),
		NewCommandItem(c.com.Styles, WorkspaceSettingsID, "Workspace Settings", "", ActionOpenDialog{DialogID: WorkspaceSettingsID}).WithAliases("workspace_config", "overrides"),
		NewCommandItem(c.com.Styles, "memory", "Memory Management & Conflicts", "", ActionOpenSettings{Tab: SettingsTabMemory}).WithAliases("memories", "conflicts"),
		NewCommandItem(c.com.Styles, "tool_policy", "Tool Whitelist & Blacklist", "", ActionOpenSettings{Tab: SettingsTabTools}).WithAliases("tools", "whitelist", "blacklist"),
		NewCommandItem(c.com.Styles, "connections", "Server & Connections", "alt+c", ActionOpenServerConnections{Tab: ServerTabConnections}).WithAliases("remote", "connect", "connections"),
		NewCommandItem(c.com.Styles, "switch_workspace", "Switch Workspace (Local / Remote)", "", ActionOpenServerConnections{Tab: ServerTabWorkspaces}).WithAliases("switch", "workspace"),
		NewCommandItem(c.com.Styles, "server_service", "Server Service & Daemon", "", ActionOpenServerConnections{Tab: ServerTabLocalDaemon}).WithAliases("daemon", "service"),
		NewCommandItem(c.com.Styles, "pair_incoming", "Authorize Incoming Client (Host Pairing)", "", ActionOpenServerConnections{Tab: ServerTabHostPairing}).WithAliases("pair", "enroll"),
		NewCommandItem(c.com.Styles, "stats", "Usage Statistics", "", ActionOpenSettings{Tab: SettingsTabStats}).WithAliases("usage", "analytics", "tokens"),
		NewCommandItem(c.com.Styles, "storage", "Storage & Auto-Cleanup", "", ActionOpenSettings{Tab: SettingsTabStorage}).WithAliases("cleanup", "disk", "prune"),
		NewCommandItem(c.com.Styles, "providers", "Provider Studio (Add / Manage Providers)", "alt+p", ActionOpenProviderStudio{}).WithAliases("provider", "add provider", "setup"),
		NewCommandItem(c.com.Styles, "login", "Log In to a Provider", "", ActionOpenDialog{DialogID: LoginID}).WithAliases("login"),
		NewCommandItem(c.com.Styles, "logout", "Log Out of a Provider", "", ActionOpenDialog{DialogID: LogoutID}).WithAliases("logout", "signout"),
		NewCommandItem(c.com.Styles, "switch_account", "Switch Account", "", ActionOpenDialog{DialogID: AccountSwitcherID}).WithAliases("accounts"),
	)

	if supportsAuthHistory(c.com.Workspace) {
		commands = append(commands, NewCommandItem(c.com.Styles, "authentication_history", "Authentication History", "", ActionOpenDialog{DialogID: AuthenticationHistoryID}).WithAliases("auth_history"))
	}
	if supportsSavedAuth(c.com.Workspace) {
		commands = append(commands, NewCommandItem(c.com.Styles, "review_saved_authentication", "Review Saved Authentication", "", ActionOpenDialog{DialogID: SavedAuthenticationID}).WithAliases("saved_auth", "reload_auth"))
	}
	notificationLabel := "Notification Style"
	commands = append(commands, NewCommandItem(c.com.Styles, "select_notifications", notificationLabel, "", ActionOpenDialog{DialogID: NotificationsID}))
	commands = append(commands, NewCommandItem(c.com.Styles, "summarization", "Global Summarization Settings", "", ActionOpenDialog{DialogID: SummarizationID}).WithAliases("compaction", "context_cap"))
	commands = append(commands, NewCommandItem(c.com.Styles, "projects", "Projects", "", ActionOpenDialog{DialogID: ProjectsID}).WithAliases("project"))
	commands = append(commands, NewCommandItem(c.com.Styles, "tmux_sessions", "Crux tmux Sessions", "", ActionOpenDialog{DialogID: TmuxSessionsID}).WithAliases("tmux", "captures"))
	commands = append(commands, NewCommandItem(c.com.Styles, "codebase_index", "Codebase Index", "ctrl+i", ActionOpenDialog{DialogID: CodebaseIndexID}).WithAliases("index", "semantic_index"))
	commands = append(commands, NewCommandItem(c.com.Styles, "path_translation", "Path Translation", "", ActionOpenDialog{DialogID: PathTranslationID}).WithAliases("path_privacy"))
	commands = append(commands, NewCommandItem(c.com.Styles, "mcp_servers", "MCP Servers", "", ActionOpenDialog{DialogID: MCPServersID}).WithAliases("mcp", "mcp_config", "mcp_servers"))
	commands = append(commands, NewCommandItem(c.com.Styles, "create_agent", "Create Agent Definition", "", ActionOpenDialog{DialogID: AgentDefinitionsID}).WithAliases("agent_definition", "new_agent"))
	commands = append(commands, NewCommandItem(c.com.Styles, "errors", "Recent Errors", "", ActionOpenDialog{DialogID: ErrorsID}).WithAliases("error", "last_error", "recent_errors"))

	commands = append(
		commands,
		NewCommandItem(c.com.Styles, "toggle_delivery", "Toggle Queue / Steer Mode", "alt+s", ActionToggleDeliveryMode{}).WithAliases("queue", "steer"),
		NewCommandItem(c.com.Styles, "toggle_yolo", "Toggle Yolo Mode", "ctrl+y", ActionToggleYoloMode{}),
		NewCommandItem(c.com.Styles, "toggle_help", "Toggle Help", "ctrl+g", ActionToggleHelp{}),
		NewCommandItem(c.com.Styles, "init", "Initialize Project", "", ActionInitializeProject{}),
	)

	// Add transparent background toggle.
	transparentLabel := "Disable Background Color"
	if cfg != nil && cfg.Options != nil && cfg.Options.TUI.Transparent != nil && *cfg.Options.TUI.Transparent {
		transparentLabel = "Enable Background Color"
	}
	commands = append(commands, NewCommandItem(c.com.Styles, "toggle_transparent", transparentLabel, "", ActionToggleTransparentBackground{}))

	if selfupdate.Native != nil {
		commands = append(commands,
			NewCommandItem(c.com.Styles, "check_update", "Check for Crux Updates", "", ActionUpdate{Check: true}),
			NewCommandItem(c.com.Styles, "update", "Update Crux on Exit", "", ActionUpdate{}),
		)
	}
	commands = append(
		commands,
		NewCommandItem(c.com.Styles, "quit", "Quit", "ctrl+c", ActionQuit{}).WithAliases("exit"),
	)

	return commands
}

type ActionUpdate struct {
	Check    bool
	Selected selfupdate.Release
	Ignore   bool
}

// SetCustomCommands sets the custom commands and refreshes the view if user commands are currently displayed.
func (c *Commands) SetCustomCommands(customCommands []commands.CustomCommand) {
	c.customCommands = customCommands
	if c.selected == UserCommands {
		c.setCommandItems(c.selected)
	}
}

// SetMCPPrompts sets the MCP prompts and refreshes the view if MCP prompts are currently displayed.
func (c *Commands) SetMCPPrompts(mcpPrompts []commands.MCPPrompt) {
	c.mcpPrompts = mcpPrompts
	if c.selected == MCPPrompts {
		c.setCommandItems(c.selected)
	}
}

// StartLoading implements [LoadingDialog].
func (c *Commands) StartLoading() tuiloop.Cmd {
	if c.loading {
		return nil
	}
	c.loading = true
	return c.spinner.Tick
}

// StopLoading implements [LoadingDialog].
func (c *Commands) StopLoading() {
	c.loading = false
}
