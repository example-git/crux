package dialog

import (
	"context"
	"fmt"
	"image"
	"strings"
	"unicode/utf8"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
)

// ServerMenuID is the identifier for the server workspace menu dialog.
const ServerMenuID = "server-menu"

// ServerMenuClient is the transport the [ServerMenu] dialog needs from an
// authenticated remote connection: listing/browsing/closing workspaces and
// creating new project directories under the server's configured roots.
// Implementations should prefer the connection-scoped peer channel (for
// push-based refresh and progress streaming) and fall back to plain HTTP
// only when the peer channel is unavailable; that choice is the caller's,
// not this dialog's.
type ServerMenuClient interface {
	RefreshWorkspaces(ctx context.Context) ([]proto.Workspace, error)
	Browse(ctx context.Context, path string) (proto.BrowserListing, error)
	CloseIdleWorkspace(ctx context.Context, id string) error
	CreateProject(ctx context.Context, request proto.PeerWorkspaceCreateRequest, progress func(string)) (string, error)
}

// ServerMenuSelection is the terminal result of the server menu: either an
// existing workspace ID to reattach to, or a server-side path to open (and
// implicitly create, if it was just created via the New Project form) as a
// workspace.
type ServerMenuSelection struct {
	WorkspaceID string
	Path        string
}

// ActionServerMenuSelected is returned when the user picks an existing
// workspace, a browsed directory, or a freshly created project to open.
type ActionServerMenuSelected struct {
	Selection ServerMenuSelection
}

type serverMenuMode int

const (
	serverMenuWorkspaces serverMenuMode = iota
	serverMenuBrowser
	serverMenuNewProject
)

type projectCreateMode int

const (
	projectModePlain projectCreateMode = iota
	projectModeGitInit
	projectModeClone
)

func (m projectCreateMode) label() string {
	switch m {
	case projectModeGitInit:
		return "mkdir + git init"
	case projectModeClone:
		return "mkdir + git clone <url>"
	default:
		return "mkdir only"
	}
}

func (m projectCreateMode) wire() proto.PeerWorkspaceCreateMode {
	switch m {
	case projectModeGitInit:
		return proto.PeerWorkspaceCreateGitInit
	case projectModeClone:
		return proto.PeerWorkspaceCreateClone
	default:
		return proto.PeerWorkspaceCreatePlain
	}
}

// New Project form field indices.
const (
	projectFieldName int = iota
	projectFieldMode
	projectFieldURL
	projectFieldSubmit
)

// ServerMenu lets the user reattach to an existing server-hosted workspace,
// browse the server's configured workspace roots to open a new one, or
// create a new project directory (optionally via `git init`/`git clone`)
// rooted under one of those roots.
type ServerMenu struct {
	ctx    context.Context
	client ServerMenuClient
	styles *styles.Styles
	help   help.Model

	connectionName string
	connectionAddr string

	mode serverMenuMode

	workspaces       []proto.Workspace
	browser          proto.BrowserListing
	workspaceCursor  int
	workspaceScroll  int
	browserCursor    int
	browserScroll    int
	lastListHeight   int
	workspaceLoading bool
	browserLoading   bool
	workspaceError   string
	browserError     string
	statusText       string

	tabSpans   []termbuf.Rectangle
	hoveredTab int
	rowSpans   []toolRowSpan
	hoveredRow int

	confirmID   string
	confirmPath string

	filtering bool
	filter    string

	browserSelections map[string]string

	projectField   int
	projectName    textinput.Model
	projectURL     textinput.Model
	projectMode    projectCreateMode
	projectBusy    bool
	projectError   string
	projectLines   []string
	returnFromForm serverMenuMode

	keyMap serverMenuKeyMap
}

type serverMenuKeyMap struct {
	Up      key.Binding
	Down    key.Binding
	LeftMod key.Binding
	Enter   key.Binding
	Tab     key.Binding
	Open    key.Binding
	New     key.Binding
	Filter  key.Binding
	Refresh key.Binding
	Delete  key.Binding
	Close   key.Binding
}

var (
	_ Dialog              = (*ServerMenu)(nil)
	_ FullScreenDialog    = (*ServerMenu)(nil)
	_ PointerTargetDialog = (*ServerMenu)(nil)
)

var serverMenuTabLabels = []string{
	"1 Active & Idle Workspaces",
	"2 Browse & Create Project",
}

// FullScreen implements [FullScreenDialog].
func (*ServerMenu) FullScreen() bool { return true }

// PointerAt implements [PointerTargetDialog].
func (d *ServerMenu) PointerAt(x, y int) bool {
	if hitFullScreenTab(d.tabSpans, x, y) >= 0 {
		return true
	}
	pt := image.Pt(x, y)
	for _, s := range d.rowSpans {
		if !s.rect.Empty() && pt.In(s.rect) {
			return true
		}
	}
	return false
}

// NewServerMenu builds the full-screen server workspace menu and returns the
// command that kicks off the initial workspace/browser loads.
func NewServerMenu(ctx context.Context, client ServerMenuClient, connectionName, connectionAddr string) (*ServerMenu, tuiloop.Cmd) {
	if ctx == nil {
		ctx = context.Background()
	}
	t := styles.ThemeForProvider("")
	d := &ServerMenu{
		ctx:               ctx,
		client:            client,
		styles:            &t,
		connectionName:    connectionName,
		connectionAddr:    connectionAddr,
		browserSelections: make(map[string]string),
		hoveredTab:        -1,
		hoveredRow:        -1,
		lastListHeight:    12,
	}
	d.help = help.New()
	d.help.Styles = d.styles.DialogHelpStyles()
	d.keyMap = serverMenuKeyMap{
		Up:      key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "navigate")),
		Down:    key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("pgup/dn", "page")),
		LeftMod: key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "roots")),
		Enter:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		Tab:     key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab/1-2", "tabs")),
		Open:    key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "open dir")),
		New:     key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new project")),
		Filter:  key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		Refresh: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh")),
		Delete:  key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "close idle")),
		Close:   CloseKey,
	}
	d.projectName = d.newProjectInput("my-project")
	d.projectURL = d.newProjectInput("https://example.com/user/repo.git")
	d.workspaceLoading = true
	d.browserLoading = true
	return d, tuiloop.Batch(d.loadWorkspaces(""), d.loadBrowser("", ""))
}

// NewPreviewServerMenu builds a populated [ServerMenu] with no live network
// client for the embedded TUI visual audit tool (`crux demo`).
func NewPreviewServerMenu(sty *styles.Styles, browseTab bool) *ServerMenu {
	t := styles.ThemeForProvider("")
	if sty != nil {
		t = *sty
	}
	workspaces := make([]proto.Workspace, 0, 20)
	for i := range 20 {
		clients := 0
		if i%3 == 0 {
			clients = 1
		}
		workspaces = append(workspaces, proto.Workspace{
			ID:               fmt.Sprintf("ws-preview-%02d", i+1),
			Path:             fmt.Sprintf("/srv/projects/service-%02d", i+1),
			ConnectedClients: clients,
		})
	}
	entries := make([]proto.BrowserEntry, 0, 30)
	for i := range 30 {
		name := fmt.Sprintf("repo-%02d", i+1)
		entries = append(entries, proto.BrowserEntry{
			Name:      name,
			Path:      "/srv/projects/" + name,
			Directory: true,
		})
	}
	mode := serverMenuWorkspaces
	if browseTab {
		mode = serverMenuBrowser
	}
	d := &ServerMenu{
		ctx:               context.Background(),
		styles:            &t,
		connectionName:    "prod-gpu",
		connectionAddr:    "tcp://10.0.0.12:9090",
		mode:              mode,
		workspaces:        workspaces,
		browser:           proto.BrowserListing{Roots: []string{"/srv/projects", "/opt/services"}, Path: "/srv/projects", Parent: "/srv", Entries: entries},
		browserSelections: make(map[string]string),
		hoveredTab:        -1,
		hoveredRow:        -1,
		lastListHeight:    12,
	}
	d.help = help.New()
	d.help.Styles = d.styles.DialogHelpStyles()
	d.keyMap = serverMenuKeyMap{
		Up:      key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/↓", "navigate")),
		Down:    key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("pgup/dn", "page")),
		LeftMod: key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "roots")),
		Enter:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		Tab:     key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab/1-2", "tabs")),
		Open:    key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "open dir")),
		New:     key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new project")),
		Filter:  key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		Refresh: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh")),
		Delete:  key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "close idle")),
		Close:   CloseKey,
	}
	d.projectName = d.newProjectInput("my-project")
	d.projectURL = d.newProjectInput("https://example.com/user/repo.git")
	return d
}

// SetStatusError displays a status-line error, for example one carried over
// from a previous failed attempt to open a selection returned by this
// dialog. It does not affect the workspace/browser loading state.
func (d *ServerMenu) SetStatusError(err error) {
	if err != nil {
		d.statusText = err.Error()
	}
}

func (d *ServerMenu) newProjectInput(placeholder string) textinput.Model {
	input := textinput.New()
	input.SetVirtualCursor(true)
	input.Placeholder = placeholder
	input.SetStyles(d.styles.TextInput)
	return input
}

// ID implements [Dialog].
func (*ServerMenu) ID() string { return ServerMenuID }

// Internal async-load result messages.
type serverMenuWorkspacesMsg struct {
	workspaces []proto.Workspace
	selectedID string
	err        error
}

type serverMenuBrowserMsg struct {
	listing      proto.BrowserListing
	selectedPath string
	err          error
}

type serverMenuClosedMsg struct {
	err error
}

type serverMenuProjectCreatedMsg struct {
	path string
	err  error
}

func (d *ServerMenu) loadWorkspaces(selectedID string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		workspaces, err := d.client.RefreshWorkspaces(d.ctx)
		return serverMenuWorkspacesMsg{workspaces: workspaces, selectedID: selectedID, err: err}
	}
}

func (d *ServerMenu) loadBrowser(path, selectedPath string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		listing, err := d.client.Browse(d.ctx, path)
		return serverMenuBrowserMsg{listing: listing, selectedPath: selectedPath, err: err}
	}
}

func (d *ServerMenu) closeWorkspace(id string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		return serverMenuClosedMsg{err: d.client.CloseIdleWorkspace(d.ctx, id)}
	}
}

func (d *ServerMenu) createProject() tuiloop.Cmd {
	root := d.activeRoot()
	if root == "" {
		root = d.browser.Path
	}
	request := proto.PeerWorkspaceCreateRequest{
		Root:         root,
		RelativePath: strings.TrimSpace(d.projectName.Value()),
		Mode:         d.projectMode.wire(),
		CloneURL:     strings.TrimSpace(d.projectURL.Value()),
	}
	return func() tuiloop.Msg {
		path, err := d.client.CreateProject(d.ctx, request, func(line string) {
			// Best-effort progress; dropped if the dialog has moved on.
			d.projectLines = append(d.projectLines, line)
		})
		return serverMenuProjectCreatedMsg{path: path, err: err}
	}
}

// HandleMsg implements [Dialog].
func (d *ServerMenu) HandleMsg(msg tuiloop.Msg) Action {
	if delta, ok := wheelDeltaLines(msg); ok {
		if d.confirmID != "" || d.mode == serverMenuNewProject {
			return nil
		}
		if d.mode == serverMenuWorkspaces {
			d.workspaceScroll, d.workspaceCursor = applyWheelScroll(d.workspaceScroll, d.workspaceCursor, delta, max(1, d.lastListHeight), len(d.workspaces))
		} else {
			entries := d.filteredEntries()
			d.browserScroll, d.browserCursor = applyWheelScroll(d.browserScroll, d.browserCursor, delta, max(1, d.lastListHeight), len(entries))
		}
		return nil
	}
	switch msg := msg.(type) {
	case tuiloop.MouseMotionMsg:
		d.hoveredTab = hitFullScreenTab(d.tabSpans, msg.X, msg.Y)
		d.hoveredRow = -1
		pt := image.Pt(msg.X, msg.Y)
		for _, s := range d.rowSpans {
			if !s.rect.Empty() && pt.In(s.rect) {
				d.hoveredRow = s.rowIdx
				break
			}
		}
		return nil
	case tuiloop.MouseClickMsg:
		if msg.Button == termbuf.MouseLeft && d.confirmID == "" && !d.filtering {
			if idx := hitFullScreenTab(d.tabSpans, msg.X, msg.Y); idx >= 0 && idx < len(serverMenuTabLabels) {
				d.projectError = ""
				if idx == 0 {
					d.mode = serverMenuWorkspaces
				} else {
					d.mode = serverMenuBrowser
				}
				return nil
			}
			if d.mode != serverMenuNewProject {
				pt := image.Pt(msg.X, msg.Y)
				for _, s := range d.rowSpans {
					if !s.rect.Empty() && pt.In(s.rect) {
						if d.mode == serverMenuWorkspaces {
							d.workspaceCursor = s.rowIdx
						} else {
							d.browserCursor = s.rowIdx
						}
						return d.handleEnter()
					}
				}
			}
		}
		return nil
	case serverMenuWorkspacesMsg:
		d.workspaceLoading = false
		if msg.err != nil {
			d.workspaceError = msg.err.Error()
		} else {
			d.workspaceError = ""
			d.workspaces = msg.workspaces
			d.selectWorkspace(msg.selectedID)
			d.workspaceScroll = clampScrollForCursor(d.workspaceScroll, d.workspaceCursor, max(1, d.lastListHeight), len(d.workspaces))
		}
		return nil
	case serverMenuBrowserMsg:
		d.browserLoading = false
		if msg.err != nil {
			d.browserError = msg.err.Error()
		} else {
			d.browserError = ""
			d.browser = msg.listing
			d.filter = ""
			d.filtering = false
			d.browserScroll = 0
			selectedPath := msg.selectedPath
			if selectedPath == "" {
				selectedPath = d.browserSelections[d.browser.Path]
			}
			d.selectBrowserPath(selectedPath)
			d.browserScroll = clampScrollForCursor(d.browserScroll, d.browserCursor, max(1, d.lastListHeight), len(d.filteredEntries()))
		}
		return nil
	case serverMenuClosedMsg:
		d.confirmID = ""
		d.confirmPath = ""
		if msg.err != nil {
			d.workspaceLoading = false
			d.workspaceError = msg.err.Error()
			return nil
		}
		d.workspaceLoading = true
		d.statusText = "Workspace closed."
		return ActionCmd{Cmd: d.loadWorkspaces("")}
	case serverMenuProjectCreatedMsg:
		d.projectBusy = false
		if msg.err != nil {
			d.projectError = msg.err.Error()
			return nil
		}
		return ActionServerMenuSelected{Selection: ServerMenuSelection{Path: msg.path}}
	case tuiloop.KeyPressMsg:
		return d.handleKey(msg)
	}
	return nil
}

func (d *ServerMenu) handleKey(msg tuiloop.KeyPressMsg) Action {
	if d.confirmID != "" {
		return d.handleConfirmation(msg.String())
	}
	if d.mode == serverMenuNewProject {
		return d.handleProjectKey(msg)
	}
	if d.filtering {
		return d.handleFilterKey(msg)
	}
	switch {
	case key.Matches(msg, d.keyMap.Close):
		return ActionClose{}
	case msg.String() == "1":
		d.mode = serverMenuWorkspaces
		return nil
	case msg.String() == "2":
		d.mode = serverMenuBrowser
		return nil
	case key.Matches(msg, d.keyMap.Tab):
		if d.mode == serverMenuWorkspaces {
			d.mode = serverMenuBrowser
		} else {
			d.mode = serverMenuWorkspaces
		}
		return nil
	case key.Matches(msg, d.keyMap.Up):
		d.move(-1)
		return nil
	case key.Matches(msg, d.keyMap.Down):
		d.move(1)
		return nil
	case msg.String() == "pgup" || msg.String() == "ctrl+u":
		d.pageMove(-1)
		return nil
	case msg.String() == "pgdown" || msg.String() == "ctrl+d":
		d.pageMove(1)
		return nil
	case msg.String() == "home":
		d.jumpEdge(false)
		return nil
	case msg.String() == "end":
		d.jumpEdge(true)
		return nil
	case key.Matches(msg, d.keyMap.Enter):
		return d.handleEnter()
	case key.Matches(msg, d.keyMap.Open):
		if d.mode != serverMenuBrowser || d.browser.Path == "" || d.browserLoading {
			d.statusText = "Opening a workspace is unavailable until a server directory is loaded."
			return nil
		}
		return ActionServerMenuSelected{Selection: ServerMenuSelection{Path: d.browser.Path}}
	case key.Matches(msg, d.keyMap.New):
		if d.mode != serverMenuBrowser {
			return nil
		}
		d.openProjectForm()
		return nil
	case msg.String() == "left" || msg.String() == "right":
		return d.switchRoot(msg.String() == "right")
	case key.Matches(msg, d.keyMap.Filter):
		if d.mode == serverMenuBrowser && len(d.browser.Entries) > 0 {
			d.filtering = true
			d.filter = ""
			d.browserCursor = 0
		}
		return nil
	case key.Matches(msg, d.keyMap.Refresh):
		d.statusText = ""
		if d.mode == serverMenuWorkspaces {
			selectedID := d.selectedWorkspaceID()
			d.workspaceLoading = true
			return ActionCmd{Cmd: d.loadWorkspaces(selectedID)}
		}
		selectedPath := d.selectedBrowserPath()
		d.browserLoading = true
		return ActionCmd{Cmd: d.loadBrowser(d.browser.Path, selectedPath)}
	case key.Matches(msg, d.keyMap.Delete):
		if d.mode == serverMenuWorkspaces && len(d.workspaces) > 0 {
			workspace := d.workspaces[d.workspaceCursor]
			if workspace.ConnectedClients > 0 {
				d.statusText = "Connected workspaces cannot be closed."
				return nil
			}
			d.confirmID = workspace.ID
			d.confirmPath = workspace.Path
		}
		return nil
	case msg.String() == "backspace":
		if d.mode == serverMenuBrowser && d.browser.Parent != "" && !d.browserLoading {
			currentPath := d.browser.Path
			d.rememberBrowserSelection()
			d.browserLoading = true
			return ActionCmd{Cmd: d.loadBrowser(d.browser.Parent, currentPath)}
		}
		return nil
	}
	return nil
}

func (d *ServerMenu) handleEnter() Action {
	if d.mode == serverMenuWorkspaces {
		if len(d.workspaces) == 0 {
			return nil
		}
		return ActionServerMenuSelected{Selection: ServerMenuSelection{WorkspaceID: d.workspaces[d.workspaceCursor].ID}}
	}
	entry, ok := d.selectedBrowserEntry()
	if !ok || !entry.Directory {
		d.statusText = "Select a directory to browse it. Press o to open the current directory as a workspace."
		return nil
	}
	d.rememberBrowserSelection()
	d.browserLoading = true
	return ActionCmd{Cmd: d.loadBrowser(entry.Path, "")}
}

func (d *ServerMenu) handleConfirmation(key string) Action {
	switch key {
	case "y", "enter":
		id := d.confirmID
		d.workspaceLoading = true
		return ActionCmd{Cmd: d.closeWorkspace(id)}
	case "n", "esc", "q":
		d.confirmID = ""
		d.confirmPath = ""
	}
	return nil
}

func (d *ServerMenu) handleFilterKey(msg tuiloop.KeyPressMsg) Action {
	switch msg.String() {
	case "esc":
		d.filtering = false
		d.filter = ""
		d.browserCursor = 0
	case "enter":
		d.filtering = false
	case "backspace":
		if d.filter != "" {
			_, size := utf8.DecodeLastRuneInString(d.filter)
			d.filter = d.filter[:len(d.filter)-size]
			d.browserCursor = 0
		}
	default:
		if msg.Text != "" && !strings.ContainsAny(msg.Text, "\r\n") {
			d.filter += msg.Text
			d.browserCursor = 0
		}
	}
	return nil
}

func (d *ServerMenu) openProjectForm() {
	d.mode = serverMenuNewProject
	d.returnFromForm = serverMenuBrowser
	d.projectField = projectFieldName
	d.projectError = ""
	d.projectLines = nil
	d.projectName.SetValue("")
	d.projectURL.SetValue("")
	d.projectMode = projectModePlain
	d.projectName.Focus()
	d.projectURL.Blur()
}

func (d *ServerMenu) projectFormFields() []int {
	fields := []int{projectFieldName, projectFieldMode}
	if d.projectMode == projectModeClone {
		fields = append(fields, projectFieldURL)
	}
	return append(fields, projectFieldSubmit)
}

func (d *ServerMenu) setProjectFocus(field int) {
	d.projectField = field
	d.projectName.Blur()
	d.projectURL.Blur()
	switch field {
	case projectFieldName:
		d.projectName.Focus()
	case projectFieldURL:
		d.projectURL.Focus()
	}
}

func (d *ServerMenu) handleProjectKey(msg tuiloop.KeyPressMsg) Action {
	fields := d.projectFormFields()
	index := indexOf(fields, d.projectField)
	switch {
	case key.Matches(msg, d.keyMap.Close):
		d.mode = d.returnFromForm
		d.projectError = ""
		return nil
	case d.projectBusy:
		return nil
	case key.Matches(msg, d.keyMap.Up):
		d.setProjectFocus(fields[(index-1+len(fields))%len(fields)])
		return nil
	case key.Matches(msg, d.keyMap.Down), msg.String() == "tab":
		d.setProjectFocus(fields[(index+1)%len(fields)])
		return nil
	case (msg.String() == "left" || msg.String() == "right") && d.projectField == projectFieldMode:
		d.cycleProjectMode(msg.String() == "right")
		return nil
	case msg.String() == "enter":
		switch d.projectField {
		case projectFieldMode:
			d.cycleProjectMode(true)
			return nil
		case projectFieldSubmit:
			return d.submitProject()
		default:
			d.setProjectFocus(fields[(index+1)%len(fields)])
			return nil
		}
	}
	var cmd tuiloop.Cmd
	switch d.projectField {
	case projectFieldName:
		d.projectName, cmd = d.projectName.Update(msg)
	case projectFieldURL:
		d.projectURL, cmd = d.projectURL.Update(msg)
	}
	return ActionCmd{Cmd: cmd}
}

func (d *ServerMenu) cycleProjectMode(forward bool) {
	modes := []projectCreateMode{projectModePlain, projectModeGitInit, projectModeClone}
	i := indexOf(modes, d.projectMode)
	if forward {
		i = (i + 1) % len(modes)
	} else {
		i = (i - 1 + len(modes)) % len(modes)
	}
	d.projectMode = modes[i]
	if d.projectMode != projectModeClone && d.projectField == projectFieldURL {
		d.setProjectFocus(projectFieldMode)
	}
}

func (d *ServerMenu) submitProject() Action {
	name := strings.TrimSpace(d.projectName.Value())
	if name == "" {
		d.projectError = "Project name is required."
		return nil
	}
	if d.projectMode == projectModeClone && strings.TrimSpace(d.projectURL.Value()) == "" {
		d.projectError = "Clone URL is required."
		return nil
	}
	d.projectError = ""
	d.projectBusy = true
	return ActionCmd{Cmd: d.createProject()}
}

func indexOf[T comparable](values []T, target T) int {
	for i, v := range values {
		if v == target {
			return i
		}
	}
	return 0
}

func (d *ServerMenu) switchRoot(forward bool) Action {
	if d.mode != serverMenuBrowser || len(d.browser.Roots) == 0 || d.browserLoading {
		return nil
	}
	current := 0
	bestLength := -1
	for index, root := range d.browser.Roots {
		if pathWithinRoot(d.browser.Path, root) && len(root) > bestLength {
			current = index
			bestLength = len(root)
		}
	}
	delta := -1
	if forward {
		delta = 1
	}
	next := wrapIndex(current+delta, len(d.browser.Roots))
	d.rememberBrowserSelection()
	d.browserLoading = true
	return ActionCmd{Cmd: d.loadBrowser(d.browser.Roots[next], "")}
}

func (d *ServerMenu) move(delta int) {
	if d.mode == serverMenuWorkspaces {
		d.workspaceCursor = wrapIndex(d.workspaceCursor+delta, len(d.workspaces))
		d.workspaceScroll = clampScrollForCursor(d.workspaceScroll, d.workspaceCursor, max(1, d.lastListHeight), len(d.workspaces))
		return
	}
	entries := d.filteredEntries()
	d.browserCursor = wrapIndex(d.browserCursor+delta, len(entries))
	d.browserScroll = clampScrollForCursor(d.browserScroll, d.browserCursor, max(1, d.lastListHeight), len(entries))
}

func (d *ServerMenu) pageMove(dir int) {
	step := max(1, d.lastListHeight-2)
	if d.mode == serverMenuWorkspaces {
		if len(d.workspaces) == 0 {
			return
		}
		d.workspaceCursor = max(0, min(len(d.workspaces)-1, d.workspaceCursor+dir*step))
		d.workspaceScroll = clampScrollForCursor(d.workspaceScroll, d.workspaceCursor, max(1, d.lastListHeight), len(d.workspaces))
		return
	}
	entries := d.filteredEntries()
	if len(entries) == 0 {
		return
	}
	d.browserCursor = max(0, min(len(entries)-1, d.browserCursor+dir*step))
	d.browserScroll = clampScrollForCursor(d.browserScroll, d.browserCursor, max(1, d.lastListHeight), len(entries))
}

func (d *ServerMenu) jumpEdge(end bool) {
	if d.mode == serverMenuWorkspaces {
		if len(d.workspaces) == 0 {
			return
		}
		if end {
			d.workspaceCursor = len(d.workspaces) - 1
		} else {
			d.workspaceCursor = 0
		}
		d.workspaceScroll = clampScrollForCursor(d.workspaceScroll, d.workspaceCursor, max(1, d.lastListHeight), len(d.workspaces))
		return
	}
	entries := d.filteredEntries()
	if len(entries) == 0 {
		return
	}
	if end {
		d.browserCursor = len(entries) - 1
	} else {
		d.browserCursor = 0
	}
	d.browserScroll = clampScrollForCursor(d.browserScroll, d.browserCursor, max(1, d.lastListHeight), len(entries))
}

func (d *ServerMenu) selectWorkspace(id string) {
	if id != "" {
		for index := range d.workspaces {
			if d.workspaces[index].ID == id {
				d.workspaceCursor = index
				return
			}
		}
	}
	d.workspaceCursor = clampIndex(d.workspaceCursor, len(d.workspaces))
}

func (d *ServerMenu) selectedWorkspaceID() string {
	if len(d.workspaces) == 0 {
		return ""
	}
	return d.workspaces[d.workspaceCursor].ID
}

func (d *ServerMenu) filteredEntries() []proto.BrowserEntry {
	if d.filter == "" {
		return d.browser.Entries
	}
	needle := strings.ToLower(d.filter)
	entries := make([]proto.BrowserEntry, 0, len(d.browser.Entries))
	for _, entry := range d.browser.Entries {
		if strings.Contains(strings.ToLower(entry.Name), needle) {
			entries = append(entries, entry)
		}
	}
	return entries
}

func (d *ServerMenu) selectedBrowserEntry() (proto.BrowserEntry, bool) {
	entries := d.filteredEntries()
	if len(entries) == 0 {
		return proto.BrowserEntry{}, false
	}
	d.browserCursor = clampIndex(d.browserCursor, len(entries))
	return entries[d.browserCursor], true
}

func (d *ServerMenu) selectedBrowserPath() string {
	entry, ok := d.selectedBrowserEntry()
	if !ok {
		return ""
	}
	return entry.Path
}

func (d *ServerMenu) rememberBrowserSelection() {
	if d.browser.Path == "" {
		return
	}
	if selected := d.selectedBrowserPath(); selected != "" {
		d.browserSelections[d.browser.Path] = selected
	}
}

func (d *ServerMenu) selectBrowserPath(path string) {
	entries := d.filteredEntries()
	if path != "" {
		for index := range entries {
			if entries[index].Path == path {
				d.browserCursor = index
				return
			}
		}
	}
	d.browserCursor = clampIndex(d.browserCursor, len(entries))
}

func (d *ServerMenu) activeRoot() string {
	best := ""
	for _, root := range d.browser.Roots {
		if pathWithinRoot(d.browser.Path, root) && len(root) > len(best) {
			best = root
		}
	}
	return best
}

func pathWithinRoot(path, root string) bool {
	if path == root {
		return true
	}
	if root == "" || !strings.HasPrefix(path, root) || len(path) <= len(root) {
		return false
	}
	separator := path[len(root)]
	return separator == '/' || separator == '\\'
}

func clampIndex(value, length int) int {
	if length == 0 {
		return 0
	}
	if value >= length {
		return length - 1
	}
	return max(0, value)
}

func wrapIndex(value, length int) int {
	if length == 0 {
		return 0
	}
	if value < 0 {
		return length - 1
	}
	return value % length
}

// Draw implements [Dialog].
func (d *ServerMenu) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	if d.mode == serverMenuNewProject {
		return d.drawProjectForm(scr, area)
	}
	return d.drawMenu(scr, area)
}

func (d *ServerMenu) rowStyle(active bool) termstyle.Style {
	if active {
		return d.styles.Dialog.SelectedItem
	}
	return d.styles.Dialog.NormalItem
}

func (d *ServerMenu) drawMenu(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	t := d.styles
	g := fullScreenGeometry(area)
	titleText := "Remote Server Workspaces"
	if d.connectionName != "" {
		titleText += " · " + d.connectionName
	}
	title := common.DialogTitle(t, ansiTruncate(titleText, max(12, g.innerWidth-4)), g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)

	tabY := g.originY + termstyle.Height(title)
	tabBar, spans := renderFullScreenTabs(t, serverMenuTabLabels, int(d.mode), d.hoveredTab, g.innerWidth, g.originX, tabY)
	d.tabSpans = spans
	divider := fullScreenDivider(t, g.innerWidth)

	bannerMax := max(10, g.innerWidth-t.Dialog.SecondaryText.GetHorizontalFrameSize())
	connLine := "Connected remote host"
	if identity := strings.TrimSpace(strings.Join([]string{d.connectionName, d.connectionAddr}, " · ")); identity != "" {
		connLine = "Server: " + identity
	}
	var banner string
	switch {
	case d.statusText != "":
		banner = t.Tool.HookOK.Render("● ") + t.Dialog.NormalItem.Render(ansiTruncate(d.statusText, max(10, g.innerWidth-4)))
	case d.confirmID != "":
		banner = t.Dialog.TitleError.Render(ansiTruncate("Close idle workspace "+d.confirmPath+"? [y/enter] confirm  [n/esc] cancel", bannerMax))
	default:
		banner = t.Dialog.SecondaryText.Render(ansiTruncate(connLine, bannerMax))
	}

	actionBar := t.Dialog.SecondaryText.Render(ansiTruncate(d.actionBarText(), bannerMax))
	helpLine := renderDialogHelp(t, &d.help, d, g.innerWidth)
	chromeH := termstyle.Height(title) + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(banner) + termstyle.Height(actionBar) + termstyle.Height(helpLine) + 1
	bodyHeight := max(5, g.innerH-chromeH)
	bodyY := tabY + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(banner)

	d.rowSpans = d.rowSpans[:0]
	var rows []string
	if d.mode == serverMenuWorkspaces {
		rows = d.renderWorkspaceRows(g.innerWidth, bodyHeight, g.originX, bodyY)
	} else {
		rows = d.renderBrowserRows(g.innerWidth, bodyHeight, g.originX, bodyY)
	}
	bodyBox := termstyle.NewStyle().Width(g.innerWidth).Height(bodyHeight).MaxHeight(bodyHeight).Render(strings.Join(rows, "\n"))

	content := termstyle.JoinVertical(termstyle.Left, title, tabBar, divider, banner, bodyBox, actionBar, helpLine)
	drawFullScreenView(scr, area, t.Background, g.padX, g.padY, content)
	return nil
}

func (d *ServerMenu) actionBarText() string {
	if d.mode == serverMenuWorkspaces {
		return "[enter] reattach  [d] close idle  [r] refresh  [pgup/dn or scroll] move  [tab/1-2] switch tab  [esc] quit"
	}
	return "[enter] open dir  [o] open current dir  [n] new project  [backspace] parent  [←/→] roots  [/] filter  [r] refresh"
}

func (d *ServerMenu) renderWorkspaceRows(innerWidth, bodyHeight, originX, bodyY int) []string {
	t := d.styles
	headerH := 1
	listHeight := max(3, bodyHeight-headerH)
	d.lastListHeight = listHeight

	if d.workspaceLoading {
		return []string{t.Dialog.SecondaryText.Render("Loading active and idle workspaces…")}
	}
	if d.workspaceError != "" {
		return []string{t.Dialog.TitleError.Render(ansiTruncate("workspaces: "+d.workspaceError, innerWidth))}
	}
	if len(d.workspaces) == 0 {
		return []string{
			t.Dialog.SecondaryText.Render("No server workspaces running yet."),
			t.Dialog.SecondaryText.Render("Press [2] or Tab to switch to Browse & Create Project."),
		}
	}

	d.workspaceScroll = clampScrollForCursor(d.workspaceScroll, d.workspaceCursor, listHeight, len(d.workspaces))
	header := t.Dialog.SecondaryText.Render(ansiTruncate("Active & idle workspaces"+formatScrollRange(d.workspaceScroll, listHeight, len(d.workspaces)), innerWidth))
	rows := make([]string, 0, listHeight+1)
	rows = append(rows, header)

	end := min(len(d.workspaces), d.workspaceScroll+listHeight)
	for i := d.workspaceScroll; i < end; i++ {
		ws := d.workspaces[i]
		state := "idle, closable"
		if ws.ConnectedClients > 0 {
			state = fmt.Sprintf("connected: %d", ws.ConnectedClients)
		}
		prefix := "  "
		if i == d.workspaceCursor {
			prefix = "▸ "
		}
		line := fmt.Sprintf("%s%-*s [%s]", prefix, max(8, innerWidth-22), ansiTruncate(ws.Path, max(8, innerWidth-22)), state)
		rowScreenY := bodyY + len(rows)
		d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowScreenY, originX+innerWidth, rowScreenY+1)})
		st := d.rowStyle(i == d.workspaceCursor)
		if i != d.workspaceCursor && i == d.hoveredRow {
			st = st.Underline(true)
		}
		rows = append(rows, st.Width(innerWidth).Render(ansiTruncate(line, innerWidth)))
	}
	return rows
}

func (d *ServerMenu) renderBrowserRows(innerWidth, bodyHeight, originX, bodyY int) []string {
	t := d.styles
	headerLines := make([]string, 0, 3)
	if root := d.activeRoot(); root != "" {
		headerLines = append(headerLines, t.Dialog.SecondaryText.Render(ansiTruncate("Root: "+root, innerWidth)))
	}
	entries := d.filteredEntries()
	extraFooter := 0
	if d.browser.Truncated {
		extraFooter++
	}
	if d.filtering {
		extraFooter++
	}
	listHeight := max(3, bodyHeight-len(headerLines)-1-extraFooter)
	d.lastListHeight = listHeight
	d.browserScroll = clampScrollForCursor(d.browserScroll, d.browserCursor, listHeight, len(entries))
	headerLines = append(headerLines, t.Dialog.SecondaryText.Render(ansiTruncate("Path: "+d.browser.Path+formatScrollRange(d.browserScroll, listHeight, len(entries)), innerWidth)))

	rows := append([]string(nil), headerLines...)
	if d.browserLoading {
		rows = append(rows, t.Dialog.SecondaryText.Render("Loading…"))
		return rows
	}
	if d.browserError != "" {
		rows = append(rows, t.Dialog.TitleError.Render(ansiTruncate("browser: "+d.browserError, innerWidth)))
		return rows
	}
	if len(entries) == 0 {
		if d.filter != "" {
			rows = append(rows, t.Dialog.SecondaryText.Render("No entries match \u201c"+d.filter+"\u201d."))
		} else {
			rows = append(rows, t.Dialog.SecondaryText.Render("This directory is empty. Press [o] to open it, or [n] for a new project."))
		}
		return rows
	}
	end := min(len(entries), d.browserScroll+listHeight)
	for i := d.browserScroll; i < end; i++ {
		entry := entries[i]
		kind := "  [f] "
		name := entry.Name
		if entry.Directory {
			kind = "  [d] "
			name += "/"
		}
		if i == d.browserCursor {
			kind = strings.Replace(kind, "  ", "▸ ", 1)
		}
		rowScreenY := bodyY + len(rows)
		d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowScreenY, originX+innerWidth, rowScreenY+1)})
		st := d.rowStyle(i == d.browserCursor)
		if i != d.browserCursor && i == d.hoveredRow {
			st = st.Underline(true)
		}
		rows = append(rows, st.Width(innerWidth).Render(ansiTruncate(kind+name, innerWidth)))
	}
	if d.browser.Truncated {
		rows = append(rows, t.Dialog.SecondaryText.Render("Listing truncated by the server."))
	}
	if d.filtering {
		rows = append(rows, t.Dialog.SecondaryText.Render("Filter: "+d.filter+"_  Enter apply  Esc clear"))
	}
	return rows
}

func (d *ServerMenu) drawProjectForm(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	t := d.styles
	g := fullScreenGeometry(area)
	title := common.DialogTitle(t, "New Project", g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)

	tabY := g.originY + termstyle.Height(title)
	tabBar, spans := renderFullScreenTabs(t, serverMenuTabLabels, 1, d.hoveredTab, g.innerWidth, g.originX, tabY)
	d.tabSpans = spans
	divider := fullScreenDivider(t, g.innerWidth)

	banner := t.Dialog.SecondaryText.Render(ansiTruncate("Create under root: "+d.activeRoot(), g.innerWidth))
	labelWidth := 14
	inputWidth := max(12, min(72, g.innerWidth-labelWidth-2))

	fields := d.projectFormFields()
	rows := make([]string, 0, len(fields)+4)
	for _, field := range fields {
		switch field {
		case projectFieldName:
			d.projectName.SetWidth(inputWidth)
			rows = append(rows, d.projectInputLine("Name", d.projectName.View(), field))
		case projectFieldURL:
			d.projectURL.SetWidth(inputWidth)
			rows = append(rows, d.projectInputLine("Clone URL", d.projectURL.View(), field))
		case projectFieldMode:
			rows = append(rows, d.rowStyle(field == d.projectField).Render(" Mode: "+d.projectMode.label()+"  (←/→)"))
		case projectFieldSubmit:
			label := "Create project"
			if d.projectBusy {
				label = "Creating…"
			}
			rows = append(rows, d.rowStyle(field == d.projectField).Render(" "+label))
		}
	}
	if len(d.projectLines) > 0 {
		last := d.projectLines[len(d.projectLines)-1]
		rows = append(rows, "", t.Dialog.SecondaryText.Render(ansiTruncate(last, g.innerWidth)))
	}
	if d.projectError != "" {
		rows = append(rows, "", t.Dialog.TitleError.Render(ansiTruncate(d.projectError, g.innerWidth)))
	}

	actionBar := t.Dialog.SecondaryText.Render(ansiTruncate("[↑/↓ or tab] move field  [←/→] mode  [enter] submit  [esc] back to browser", g.innerWidth))
	helpLine := renderDialogHelp(t, &d.help, d, g.innerWidth)
	chromeH := termstyle.Height(title) + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(banner) + termstyle.Height(actionBar) + termstyle.Height(helpLine) + 1
	bodyHeight := max(5, g.innerH-chromeH)
	bodyBox := termstyle.NewStyle().Width(g.innerWidth).Height(bodyHeight).MaxHeight(bodyHeight).Render(strings.Join(rows, "\n"))

	content := termstyle.JoinVertical(termstyle.Left, title, tabBar, divider, banner, bodyBox, actionBar, helpLine)
	drawFullScreenView(scr, area, t.Background, g.padX, g.padY, content)
	return nil
}

func (d *ServerMenu) projectInputLine(label, value string, field int) string {
	style := d.styles.Dialog.Arguments.InputLabelBlurred
	if field == d.projectField {
		style = d.styles.Dialog.Arguments.InputLabelFocused
	}
	return style.Width(14).Render(label+":") + value
}

// ShortHelp implements [help.KeyMap].
func (d *ServerMenu) ShortHelp() []key.Binding {
	if d.mode == serverMenuNewProject {
		return []key.Binding{d.keyMap.Up, d.keyMap.Down, d.keyMap.Enter, d.keyMap.Close}
	}
	return []key.Binding{d.keyMap.Up, d.keyMap.Down, d.keyMap.Enter, d.keyMap.Tab, d.keyMap.New, d.keyMap.Refresh, d.keyMap.Close}
}

// FullHelp implements [help.KeyMap].
func (d *ServerMenu) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}

func ansiTruncate(value string, width int) string {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\n", " "), "\r", " ")
	return ansi.Truncate(value, max(0, width), "…")
}

func visibleWindowStart(selected, length, limit int) int {
	if length <= limit || selected < limit {
		return 0
	}
	start := selected - limit + 1
	if start+limit > length {
		start = length - limit
	}
	return start
}
