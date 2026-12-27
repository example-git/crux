package dialog

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/example-git/crux/foundation/bubbles/help"
	"github.com/example-git/crux/foundation/bubbles/key"
	"github.com/example-git/crux/foundation/bubbles/textinput"
	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/clipboard"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/daemon"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/server"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/workspace"
)

// ServerConnectionsID is the dialog ID for the full-screen Server & Connections screen.
const ServerConnectionsID = "server-connections"

// ServerConnectionsTab selects the active tab in [ServerConnections].
type ServerConnectionsTab int

const (
	ServerTabConnections ServerConnectionsTab = iota
	ServerTabWorkspaces
	ServerTabLocalDaemon
	ServerTabHostPairing
)

var serverConnTabLabels = []string{
	"1 Connections",
	"2 Workspaces",
	"3 Local Daemon",
	"4 Host Pairing",
}

// ActionOpenServerConnections opens the full-screen Server & Connections dialog.
type ActionOpenServerConnections struct {
	Tab ServerConnectionsTab
}

// ActionSwitchWorkspaceTarget asks the top-level supervisor to switch the active
// workspace backend (in-process, local-daemon, or remote connection/workspace).
type ActionSwitchWorkspaceTarget struct {
	Mode           workspace.EndpointMode
	ConnectionName string
	WorkspaceID    string
	Path           string
}

type (
	scConnectionsLoadedMsg struct {
		items       []connection.Summary
		probes      map[string]connection.ProbeResult
		defaultConn string
		execMode    string
		err         error
	}
	scPairDoneMsg struct {
		saved connection.Connection
		err   error
	}
	scActionDoneMsg struct {
		status string
		err    error
	}
	scWorkspacesLoadedMsg struct {
		connName   string
		workspaces []proto.Workspace
		listing    proto.BrowserListing
		err        error
	}
	scDaemonLoadedMsg struct {
		service     daemon.ServiceStatus
		serviceErr  error
		localActive bool
		localAddr   string
		logs        string
		ifaces      []connection.NetworkInterfaceAddr
	}
	scClientsLoadedMsg struct {
		records []connection.AuthorizationRecord
		ifaces  []connection.NetworkInterfaceAddr
		srvHost string
		err     error
	}
	scEnrollmentStartedMsg struct {
		listener *connection.EnrollmentListener
		err      error
	}
	scEnrollmentFinishedMsg struct {
		result connection.EnrollmentResult
		err    error
	}
)

type scFormMode int

const (
	scFormNone scFormMode = iota
	scFormPair
	scFormRename
	scFormInstallDaemon
)

// ServerConnections is the full-screen hub for remote mTLS connections,
// client/server workspace switching, local socket daemon & OS service control,
// and live zero-downtime client pairing.
type ServerConnections struct {
	com    *common.Common
	styles *styles.Styles
	tab    ServerConnectionsTab
	status string
	errMsg string

	formMode scFormMode
	formStep int
	inputA   textinput.Model
	inputB   textinput.Model

	confirmAction string // "delete-conn", "revoke-client", "uninstall-daemon"
	confirmTarget string

	// Tab 1: Connections
	conns       []connection.Summary
	probes      map[string]connection.ProbeResult
	defaultConn string
	execMode    string
	connCursor  int
	connLoading bool

	// Tab 2: Workspaces
	wsConnName string
	wsItems    []proto.Workspace
	wsBrowser  proto.BrowserListing
	wsCursor   int
	wsLoading  bool
	wsError    string

	// Tab 3: Local Daemon & OS Service
	serviceStatus daemon.ServiceStatus
	serviceErr    error
	localActive   bool
	localAddr     string
	daemonLogs    string
	daemonLoading bool

	// Tab 4: Host Pairing & Clients
	clients        []connection.AuthorizationRecord
	clientsLoading bool
	clientCursor   int
	ifaces         []connection.NetworkInterfaceAddr
	ifaceIdx       int
	pairPort       string
	activeEnroll   *connection.EnrollmentListener
	enrollStatus   string

	tabSpans   []uv.Rectangle
	hoveredTab int
	rowSpans   []toolRowSpan
	hoveredRow int

	help help.Model
	km   struct {
		Tab, Nav, Select, Close key.Binding
	}
}

var (
	_ Dialog              = (*ServerConnections)(nil)
	_ FullScreenDialog    = (*ServerConnections)(nil)
	_ PointerTargetDialog = (*ServerConnections)(nil)
)

// FullScreen implements [FullScreenDialog].
func (*ServerConnections) FullScreen() bool { return true }

// PointerAt implements [PointerTargetDialog].
func (d *ServerConnections) PointerAt(x, y int) bool {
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

// NewServerConnections creates the full-screen Server & Connections dialog.
func NewServerConnections(com *common.Common, initialTab ServerConnectionsTab) *ServerConnections {
	t := styles.ThemeForProvider("")
	if com != nil && com.Styles != nil {
		t = *com.Styles
	}
	d := &ServerConnections{
		com:        com,
		styles:     &t,
		tab:        initialTab,
		hoveredTab: -1,
		hoveredRow: -1,
		probes:     map[string]connection.ProbeResult{},
		localAddr:  server.DefaultHost(),
		pairPort:   "9090",
	}
	if com != nil && com.Workspace != nil && com.Config() != nil && com.Config().Options != nil {
		d.defaultConn = com.Config().Options.DefaultConnection
		d.execMode = com.Config().Options.EffectiveExecutionMode()
	} else {
		d.execMode = config.ExecutionModeInProcess
	}

	d.inputA = newSCInput(d.styles)
	d.inputB = newSCInput(d.styles)

	d.help = help.New()
	d.help.Styles = d.styles.DialogHelpStyles()
	d.km.Tab = key.NewBinding(key.WithKeys("tab", "shift+tab", "1", "2", "3", "4"), key.WithHelp("tab/1-4", "tabs"))
	d.km.Nav = key.NewBinding(key.WithKeys("up", "down", "k", "j"), key.WithHelp("↑/↓", "navigate"))
	d.km.Select = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open/select"))
	d.km.Close = CloseKey
	return d
}

func newSCInput(st *styles.Styles) textinput.Model {
	in := textinput.New()
	in.SetVirtualCursor(true)
	in.SetStyles(st.TextInput)
	in.CharLimit = 4096
	return in
}

// ID implements [Dialog].
func (*ServerConnections) ID() string { return ServerConnectionsID }

// CloseResources closes any active enrollment listener so ephemeral TCP ports
// never leak when the dialog is dismissed or the workspace switches.
func (d *ServerConnections) CloseResources() {
	if d.activeEnroll != nil {
		_ = d.activeEnroll.Close()
		d.activeEnroll = nil
	}
}

// InitialCmd starts loading connections, daemon state, and authorized clients.
func (d *ServerConnections) InitialCmd() tea.Cmd {
	d.connLoading = true
	d.daemonLoading = true
	d.clientsLoading = true
	cmds := []tea.Cmd{
		d.loadConnectionsCmd(),
		d.loadDaemonCmd(),
		d.loadClientsCmd(),
	}
	if d.tab == ServerTabWorkspaces {
		if target := d.preferredWorkspaceConnection(); target != "" {
			d.wsConnName = target
			d.wsLoading = true
			cmds = append(cmds, d.loadWorkspacesCmd(target, ""))
		}
	}
	return tea.Batch(cmds...)
}

func (d *ServerConnections) preferredWorkspaceConnection() string {
	if d.wsConnName != "" {
		return d.wsConnName
	}
	if d.com != nil && d.com.Workspace != nil {
		if ep := workspace.EndpointOf(d.com.Workspace); ep.ConnectionName != "" {
			return ep.ConnectionName
		}
	}
	if d.connCursor >= 0 && d.connCursor < len(d.conns) {
		return d.conns[d.connCursor].Name
	}
	if d.defaultConn != "" {
		return d.defaultConn
	}
	if len(d.conns) > 0 {
		return d.conns[0].Name
	}
	return ""
}

func (d *ServerConnections) loadConnectionsCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		items, err := connection.List(ctx)
		if err != nil {
			return scConnectionsLoadedMsg{err: err}
		}
		probeList, _ := connection.ProbeAll(ctx)
		probes := make(map[string]connection.ProbeResult, len(probeList))
		for _, p := range probeList {
			probes[p.Name] = p
		}
		return scConnectionsLoadedMsg{
			items:  items,
			probes: probes,
		}
	}
}

func (d *ServerConnections) loadWorkspacesCmd(connName, path string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		saved, exists, err := connection.Get(ctx, connName)
		if err != nil {
			return scWorkspacesLoadedMsg{connName: connName, err: err}
		}
		if !exists {
			return scWorkspacesLoadedMsg{connName: connName, err: fmt.Errorf("connection not found: %s", connName)}
		}
		c, err := client.NewAuthenticatedClient(config.GlobalWorkspaceDir(), saved)
		if err != nil {
			return scWorkspacesLoadedMsg{connName: connName, err: err}
		}
		defer c.CloseIdleConnections()
		wsList, wsErr := c.RefreshWorkspaces(ctx)
		listing, browseErr := c.Browse(ctx, path)
		if wsErr != nil && browseErr != nil {
			return scWorkspacesLoadedMsg{connName: connName, err: wsErr}
		}
		return scWorkspacesLoadedMsg{
			connName:   connName,
			workspaces: wsList,
			listing:    listing,
		}
	}
}

func (d *ServerConnections) loadDaemonCmd() tea.Cmd {
	localAddr := d.localAddr
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, stErr := daemon.Status(ctx)
		logs := ""
		if stErr == nil {
			if l, lErr := daemon.ReadLogs(12); lErr == nil {
				logs = l
			}
		}
		localActive := probeLocalSocket(ctx, localAddr)
		ifaces, _ := connection.DetectNonLoopbackAddrs()
		return scDaemonLoadedMsg{
			service:     st,
			serviceErr:  stErr,
			localActive: localActive,
			localAddr:   localAddr,
			logs:        logs,
			ifaces:      ifaces,
		}
	}
}

func probeLocalSocket(ctx context.Context, addr string) bool {
	u, err := server.ParseHostURL(addr)
	if err != nil {
		return false
	}
	c, err := client.NewClient(config.GlobalWorkspaceDir(), u.Scheme, u.Host)
	if err != nil {
		return false
	}
	defer c.CloseIdleConnections()
	return c.Health(ctx) == nil
}

func (d *ServerConnections) loadClientsCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		records, err := connection.ListAuthorizationRecords(ctx)
		ifaces, _ := connection.DetectNonLoopbackAddrs()
		srvHost := ""
		if st, stErr := daemon.Status(ctx); stErr == nil && st.Metadata.Host != "" {
			srvHost = st.Metadata.Host
		}
		return scClientsLoadedMsg{records: records, ifaces: ifaces, srvHost: srvHost, err: err}
	}
}

func (d *ServerConnections) startPairCmd(name, code string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		saved, err := connection.Pair(ctx, name, code)
		if err != nil {
			return scPairDoneMsg{err: err}
		}
		confirmCtx, cCancel := context.WithTimeout(ctx, 10*time.Second)
		defer cCancel()
		_, _ = connection.ConfirmAuthorization(confirmCtx, saved)
		return scPairDoneMsg{saved: saved}
	}
}

func (d *ServerConnections) startEnrollmentCmd(targetIP, portText string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		if _, err := connection.EnsureServerIdentity(ctx); err != nil {
			return scEnrollmentStartedMsg{err: err}
		}
		port := strings.TrimSpace(portText)
		if port == "" {
			port = "9090"
		}
		finalAddr := fmt.Sprintf("tcp://%s:%s", targetIP, port)
		if strings.Contains(targetIP, ":") {
			finalAddr = fmt.Sprintf("tcp://[%s]:%s", targetIP, port)
		}
		enrollListen := "tcp://0.0.0.0:0"
		enrollTemplate := finalAddr
		listener, err := connection.StartEnrollmentWithFinalAddress(
			ctx,
			enrollListen,
			enrollTemplate,
			finalAddr,
			10*time.Minute,
			connection.SingleUseTokenApprover(nil),
		)
		return scEnrollmentStartedMsg{listener: listener, err: err}
	}
}

func waitEnrollmentCmd(l *connection.EnrollmentListener) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		res, err := l.Wait(ctx)
		return scEnrollmentFinishedMsg{result: res, err: err}
	}
}

func (d *ServerConnections) saveGlobalField(field string, value any) error {
	if d.com == nil || d.com.Workspace == nil {
		return nil
	}
	return d.com.Workspace.SetConfigField(config.ScopeGlobal, field, value)
}

// HandleMsg implements [Dialog].
func (d *ServerConnections) HandleMsg(msg tea.Msg) Action {
	switch m := msg.(type) {
	case scConnectionsLoadedMsg:
		d.connLoading = false
		if m.err != nil {
			d.errMsg = m.err.Error()
			return nil
		}
		d.conns = m.items
		if m.probes != nil {
			d.probes = m.probes
		}
		if d.connCursor >= len(d.conns) {
			d.connCursor = max(0, len(d.conns)-1)
		}
		return nil
	case scPairDoneMsg:
		if m.err != nil {
			d.errMsg = m.err.Error()
			return nil
		}
		d.errMsg = ""
		d.status = fmt.Sprintf("Paired connection %q (%s).", m.saved.Name, m.saved.Address)
		d.wsConnName = m.saved.Name
		d.connLoading = true
		return ActionCmd{Cmd: d.loadConnectionsCmd()}
	case scActionDoneMsg:
		if m.err != nil {
			d.errMsg = m.err.Error()
		} else {
			d.errMsg = ""
			d.status = m.status
		}
		return ActionCmd{Cmd: tea.Batch(d.loadConnectionsCmd(), d.loadDaemonCmd(), d.loadClientsCmd())}
	case scWorkspacesLoadedMsg:
		d.wsLoading = false
		if m.connName != d.wsConnName {
			return nil
		}
		if m.err != nil {
			d.wsError = m.err.Error()
			return nil
		}
		d.wsError = ""
		d.wsItems = m.workspaces
		d.wsBrowser = m.listing
		d.wsCursor = 0
		return nil
	case scDaemonLoadedMsg:
		d.daemonLoading = false
		d.serviceStatus = m.service
		d.serviceErr = m.serviceErr
		d.localActive = m.localActive
		d.daemonLogs = m.logs
		if len(m.ifaces) > 0 {
			d.ifaces = m.ifaces
		}
		return nil
	case scClientsLoadedMsg:
		d.clientsLoading = false
		if m.err != nil {
			d.errMsg = m.err.Error()
			return nil
		}
		d.clients = m.records
		if len(m.ifaces) > 0 {
			d.ifaces = m.ifaces
		}
		if m.srvHost != "" {
			if _, p, err := serverPortFromURL(m.srvHost); err == nil && p != "" {
				d.pairPort = p
			}
		}
		if d.clientCursor >= len(d.clients) {
			d.clientCursor = max(0, len(d.clients)-1)
		}
		return nil
	case scEnrollmentStartedMsg:
		if m.err != nil {
			d.errMsg = m.err.Error()
			d.enrollStatus = ""
			return nil
		}
		if d.activeEnroll != nil {
			_ = d.activeEnroll.Close()
		}
		d.activeEnroll = m.listener
		d.errMsg = ""
		d.enrollStatus = "Waiting for client pairing (valid 10m, single-use token)…"
		return ActionCmd{Cmd: waitEnrollmentCmd(m.listener)}
	case scEnrollmentFinishedMsg:
		if d.activeEnroll != nil {
			_ = d.activeEnroll.Close()
			d.activeEnroll = nil
		}
		if m.err != nil {
			d.enrollStatus = "Enrollment ended: " + m.err.Error()
			return nil
		}
		d.enrollStatus = fmt.Sprintf("Authorized client %q (%s). Running server accepts it immediately.", m.result.Name, shortHex(m.result.Fingerprint))
		d.clientsLoading = true
		return ActionCmd{Cmd: d.loadClientsCmd()}
	case tea.MouseMotionMsg:
		d.hoveredTab = hitFullScreenTab(d.tabSpans, m.X, m.Y)
		d.hoveredRow = -1
		pt := image.Pt(m.X, m.Y)
		for _, s := range d.rowSpans {
			if !s.rect.Empty() && pt.In(s.rect) {
				d.hoveredRow = s.rowIdx
				break
			}
		}
		return nil
	case tea.MouseClickMsg:
		if m.Button == uv.MouseLeft {
			if idx := hitFullScreenTab(d.tabSpans, m.X, m.Y); idx >= 0 && idx < len(serverConnTabLabels) {
				if d.formMode == scFormNone && d.confirmAction == "" {
					return d.setTab(ServerConnectionsTab(idx))
				}
			}
			if d.formMode == scFormNone && d.confirmAction == "" {
				pt := image.Pt(m.X, m.Y)
				for _, s := range d.rowSpans {
					if !s.rect.Empty() && pt.In(s.rect) {
						return d.activateRow(s.rowIdx)
					}
				}
			}
		}
		return nil
	case tea.KeyPressMsg:
		return d.handleKey(m)
	}
	return nil
}

func serverPortFromURL(raw string) (string, string, error) {
	u, err := server.ParseHostURL(raw)
	if err != nil {
		return "", "", err
	}
	return u.Hostname(), u.Port(), nil
}

func shortHex(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func (d *ServerConnections) handleKey(press tea.KeyPressMsg) Action {
	if d.formMode != scFormNone {
		return d.handleFormKey(press)
	}
	if d.confirmAction != "" {
		return d.handleConfirmKey(press)
	}
	if key.Matches(press, CloseKey) || press.String() == "esc" {
		d.CloseResources()
		return ActionClose{}
	}
	switch press.String() {
	case "1":
		return d.setTab(ServerTabConnections)
	case "2":
		return d.setTab(ServerTabWorkspaces)
	case "3":
		return d.setTab(ServerTabLocalDaemon)
	case "4":
		return d.setTab(ServerTabHostPairing)
	case "tab":
		return d.setTab((d.tab + 1) % 4)
	case "shift+tab":
		return d.setTab((d.tab + 3) % 4)
	}

	switch d.tab {
	case ServerTabConnections:
		return d.handleConnectionsKey(press)
	case ServerTabWorkspaces:
		return d.handleWorkspacesKey(press)
	case ServerTabLocalDaemon:
		return d.handleDaemonKey(press)
	case ServerTabHostPairing:
		return d.handleHostPairingKey(press)
	}
	return nil
}

func (d *ServerConnections) setTab(t ServerConnectionsTab) Action {
	d.tab = t
	d.errMsg = ""
	if t == ServerTabWorkspaces && d.wsConnName == "" {
		if name := d.preferredWorkspaceConnection(); name != "" {
			d.wsConnName = name
			d.wsLoading = true
			return ActionCmd{Cmd: d.loadWorkspacesCmd(name, "")}
		}
	}
	return nil
}

func (d *ServerConnections) handleConfirmKey(press tea.KeyPressMsg) Action {
	switch strings.ToLower(press.String()) {
	case "y":
		action, target := d.confirmAction, d.confirmTarget
		d.confirmAction = ""
		d.confirmTarget = ""
		switch action {
		case "delete-conn":
			return ActionCmd{Cmd: func() tea.Msg {
				err := connection.Remove(context.Background(), target)
				if err == nil && d.defaultConn == target {
					_ = d.saveGlobalField("options.default_connection", "")
					d.defaultConn = ""
				}
				return scActionDoneMsg{status: "Removed connection " + target + ".", err: err}
			}}
		case "revoke-client":
			return ActionCmd{Cmd: func() tea.Msg {
				_, err := connection.RevokeClientWithOutcome(context.Background(), target, "")
				return scActionDoneMsg{status: "Revoked client " + target + ".", err: err}
			}}
		case "uninstall-daemon":
			return ActionCmd{Cmd: func() tea.Msg {
				err := daemon.Uninstall(context.Background())
				return scActionDoneMsg{status: "Uninstalled Crux server service.", err: err}
			}}
		}
	case "n", "esc":
		d.confirmAction = ""
		d.confirmTarget = ""
	}
	return nil
}

func (d *ServerConnections) handleFormKey(press tea.KeyPressMsg) Action {
	if press.String() == "esc" {
		d.formMode = scFormNone
		d.formStep = 0
		d.inputA.Blur()
		d.inputB.Blur()
		return nil
	}
	if press.String() == "tab" && d.formMode == scFormPair {
		if d.formStep == 0 {
			d.formStep = 1
			d.inputA.Blur()
			return ActionCmd{Cmd: d.inputB.Focus()}
		}
		d.formStep = 0
		d.inputB.Blur()
		return ActionCmd{Cmd: d.inputA.Focus()}
	}
	if press.String() == "enter" {
		switch d.formMode {
		case scFormPair:
			if d.formStep == 0 && strings.TrimSpace(d.inputB.Value()) == "" {
				d.formStep = 1
				d.inputA.Blur()
				return ActionCmd{Cmd: d.inputB.Focus()}
			}
			name := strings.TrimSpace(d.inputA.Value())
			code := strings.TrimSpace(d.inputB.Value())
			if name == "" || code == "" {
				d.errMsg = "Both connection name and setup code are required."
				return nil
			}
			d.formMode = scFormNone
			d.inputA.Blur()
			d.inputB.Blur()
			d.status = "Pairing with server…"
			return ActionCmd{Cmd: d.startPairCmd(name, code)}
		case scFormRename:
			newName := strings.TrimSpace(d.inputA.Value())
			if d.connCursor < 0 || d.connCursor >= len(d.conns) {
				d.formMode = scFormNone
				return nil
			}
			oldName := d.conns[d.connCursor].Name
			d.formMode = scFormNone
			d.inputA.Blur()
			return ActionCmd{Cmd: func() tea.Msg {
				err := connection.Rename(context.Background(), oldName, newName)
				if err == nil && d.defaultConn == oldName {
					_ = d.saveGlobalField("options.default_connection", newName)
					d.defaultConn = newName
				}
				return scActionDoneMsg{status: fmt.Sprintf("Renamed %s -> %s.", oldName, newName), err: err}
			}}
		case scFormInstallDaemon:
			host := strings.TrimSpace(d.inputA.Value())
			d.formMode = scFormNone
			d.inputA.Blur()
			return ActionCmd{Cmd: func() tea.Msg {
				exe, err := resolveExecutablePath()
				if err != nil {
					return scActionDoneMsg{err: err}
				}
				res, err := daemon.Install(context.Background(), daemon.ManagerAuto, exe, host, nil)
				return scActionDoneMsg{status: fmt.Sprintf("Installed %s service (%s).", res.Manager, host), err: err}
			}}
		}
	}
	var cmd tea.Cmd
	if d.formStep == 1 {
		d.inputB, cmd = d.inputB.Update(press)
	} else {
		d.inputA, cmd = d.inputA.Update(press)
	}
	return ActionCmd{Cmd: cmd}
}

func (d *ServerConnections) handleConnectionsKey(press tea.KeyPressMsg) Action {
	switch press.String() {
	case "up", "k":
		if len(d.conns) > 0 {
			d.connCursor = (d.connCursor + len(d.conns) - 1) % len(d.conns)
		}
	case "down", "j":
		if len(d.conns) > 0 {
			d.connCursor = (d.connCursor + 1) % len(d.conns)
		}
	case "p", "n":
		d.formMode = scFormPair
		d.formStep = 0
		d.inputA.SetValue("")
		d.inputA.Placeholder = "connection-name"
		d.inputB.SetValue("")
		d.inputB.Placeholder = "paste setup code from crux server setup/pair"
		d.inputB.Blur()
		return ActionCmd{Cmd: d.inputA.Focus()}
	case "r":
		d.connLoading = true
		d.status = "Probing saved connections…"
		return ActionCmd{Cmd: d.loadConnectionsCmd()}
	case "enter":
		if len(d.conns) == 0 {
			return nil
		}
		target := d.conns[d.connCursor].Name
		d.wsConnName = target
		d.wsLoading = true
		d.tab = ServerTabWorkspaces
		return ActionCmd{Cmd: d.loadWorkspacesCmd(target, "")}
	case "o":
		if len(d.conns) == 0 {
			return nil
		}
		target := d.conns[d.connCursor].Name
		d.CloseResources()
		return ActionSwitchWorkspaceTarget{
			Mode:           workspace.EndpointRemote,
			ConnectionName: target,
		}
	case "d":
		if len(d.conns) == 0 {
			return nil
		}
		name := d.conns[d.connCursor].Name
		if d.defaultConn == name && d.execMode == config.ExecutionModeRemote {
			d.defaultConn = ""
			d.execMode = config.ExecutionModeInProcess
			_ = d.saveGlobalField("options.default_connection", "")
			_ = d.saveGlobalField("options.execution_mode", config.ExecutionModeInProcess)
			d.status = "Cleared default remote connection (execution mode: in-process)."
		} else {
			d.defaultConn = name
			d.execMode = config.ExecutionModeRemote
			_ = d.saveGlobalField("options.default_connection", name)
			_ = d.saveGlobalField("options.execution_mode", config.ExecutionModeRemote)
			d.status = fmt.Sprintf("Set default remote connection to %q.", name)
		}
	case "R":
		if len(d.conns) == 0 {
			return nil
		}
		d.formMode = scFormRename
		d.formStep = 0
		d.inputA.SetValue(d.conns[d.connCursor].Name)
		d.inputA.CursorEnd()
		return ActionCmd{Cmd: d.inputA.Focus()}
	case "x":
		if len(d.conns) == 0 {
			return nil
		}
		d.confirmAction = "delete-conn"
		d.confirmTarget = d.conns[d.connCursor].Name
	}
	return nil
}

func (d *ServerConnections) wsBrowserDirs() []proto.BrowserEntry {
	var dirs []proto.BrowserEntry
	for _, e := range d.wsBrowser.Entries {
		if e.Directory {
			dirs = append(dirs, e)
		}
	}
	return dirs
}

func (d *ServerConnections) wsRowCount() int {
	// 2 quick-switch local rows + active remote workspaces + remote dirs.
	return 2 + len(d.wsItems) + len(d.wsBrowserDirs())
}

func (d *ServerConnections) handleWorkspacesKey(press tea.KeyPressMsg) Action {
	total := d.wsRowCount()
	switch press.String() {
	case "up", "k":
		if total > 0 {
			d.wsCursor = (d.wsCursor + total - 1) % total
		}
	case "down", "j":
		if total > 0 {
			d.wsCursor = (d.wsCursor + 1) % total
		}
	case "r":
		if d.wsConnName != "" {
			d.wsLoading = true
			return ActionCmd{Cmd: d.loadWorkspacesCmd(d.wsConnName, d.wsBrowser.Path)}
		}
	case "backspace":
		if d.wsConnName != "" && d.wsBrowser.Parent != "" {
			d.wsLoading = true
			return ActionCmd{Cmd: d.loadWorkspacesCmd(d.wsConnName, d.wsBrowser.Parent)}
		}
	case "enter":
		if d.wsCursor == 0 {
			d.CloseResources()
			return ActionSwitchWorkspaceTarget{Mode: workspace.EndpointInProcess}
		}
		if d.wsCursor == 1 {
			d.CloseResources()
			return ActionSwitchWorkspaceTarget{Mode: workspace.EndpointLocalDaemon}
		}
		idx := d.wsCursor - 2
		if idx < len(d.wsItems) {
			ws := d.wsItems[idx]
			d.CloseResources()
			return ActionSwitchWorkspaceTarget{
				Mode:           workspace.EndpointRemote,
				ConnectionName: d.wsConnName,
				WorkspaceID:    ws.ID,
				Path:           ws.Path,
			}
		}
		dirIdx := idx - len(d.wsItems)
		dirs := d.wsBrowserDirs()
		if dirIdx >= 0 && dirIdx < len(dirs) {
			dir := dirs[dirIdx]
			d.wsLoading = true
			return ActionCmd{Cmd: d.loadWorkspacesCmd(d.wsConnName, dir.Path)}
		}
	case "o":
		if d.wsConnName != "" && d.wsBrowser.Path != "" {
			d.CloseResources()
			return ActionSwitchWorkspaceTarget{
				Mode:           workspace.EndpointRemote,
				ConnectionName: d.wsConnName,
				Path:           d.wsBrowser.Path,
			}
		}
	}
	return nil
}

func (d *ServerConnections) handleDaemonKey(press tea.KeyPressMsg) Action {
	switch press.String() {
	case "r":
		d.daemonLoading = true
		return ActionCmd{Cmd: d.loadDaemonCmd()}
	case "enter", "m":
		next := config.ExecutionModeLocalDaemon
		switch d.execMode {
		case config.ExecutionModeLocalDaemon:
			if d.defaultConn != "" {
				next = config.ExecutionModeRemote
			} else {
				next = config.ExecutionModeInProcess
			}
		case config.ExecutionModeRemote:
			next = config.ExecutionModeInProcess
		}
		if err := d.saveGlobalField("options.execution_mode", next); err != nil {
			d.errMsg = err.Error()
			return nil
		}
		d.execMode = next
		d.status = "Default execution mode set to " + next + "."
	case "s":
		if d.serviceErr == nil {
			if d.serviceStatus.Active {
				return ActionCmd{Cmd: func() tea.Msg {
					return scActionDoneMsg{status: "Stopped Crux server service.", err: daemon.Stop(context.Background())}
				}}
			}
			return ActionCmd{Cmd: func() tea.Msg {
				return scActionDoneMsg{status: "Started Crux server service.", err: daemon.Start(context.Background())}
			}}
		}
	case "t":
		if d.serviceErr == nil {
			return ActionCmd{Cmd: func() tea.Msg {
				return scActionDoneMsg{status: "Restarted Crux server service.", err: daemon.Restart(context.Background())}
			}}
		}
	case "i":
		defHost := "tcp://0.0.0.0:9090"
		if len(d.ifaces) > 0 {
			defHost = connection.FormatTCPAddress(d.ifaces[0].IP, 9090)
		}
		d.formMode = scFormInstallDaemon
		d.formStep = 0
		d.inputA.SetValue(defHost)
		d.inputA.CursorEnd()
		return ActionCmd{Cmd: d.inputA.Focus()}
	case "u":
		if d.serviceErr == nil {
			d.confirmAction = "uninstall-daemon"
			d.confirmTarget = d.serviceStatus.Metadata.Path
		}
	}
	return nil
}

func (d *ServerConnections) handleHostPairingKey(press tea.KeyPressMsg) Action {
	switch press.String() {
	case "up", "k":
		if len(d.clients) > 0 {
			d.clientCursor = (d.clientCursor + len(d.clients) - 1) % len(d.clients)
		}
	case "down", "j":
		if len(d.clients) > 0 {
			d.clientCursor = (d.clientCursor + 1) % len(d.clients)
		}
	case "left", "h":
		if len(d.ifaces) > 0 {
			d.ifaceIdx = (d.ifaceIdx + len(d.ifaces) - 1) % len(d.ifaces)
		}
	case "right", "l":
		if len(d.ifaces) > 0 {
			d.ifaceIdx = (d.ifaceIdx + 1) % len(d.ifaces)
		}
	case "g":
		ip := "0.0.0.0"
		if len(d.ifaces) > 0 && d.ifaceIdx < len(d.ifaces) {
			ip = d.ifaces[d.ifaceIdx].IP
		} else {
			d.errMsg = "No non-loopback network interface detected."
			return nil
		}
		d.enrollStatus = "Starting temporary enrollment listener…"
		return ActionCmd{Cmd: d.startEnrollmentCmd(ip, d.pairPort)}
	case "c":
		if d.activeEnroll != nil {
			cmd := fmt.Sprintf("crux connect <name> --pair %s", d.activeEnroll.SetupCode())
			clipboard.WriteText(cmd)
			d.status = "Copied pairing command to clipboard."
			return ActionCmd{Cmd: tea.SetClipboard(cmd)}
		}
	case "x":
		if len(d.clients) > 0 {
			c := d.clients[d.clientCursor]
			if c.Authorized {
				d.confirmAction = "revoke-client"
				d.confirmTarget = c.Name
			}
		}
	case "r":
		d.clientsLoading = true
		return ActionCmd{Cmd: d.loadClientsCmd()}
	}
	return nil
}

// Draw implements [Dialog].
func (d *ServerConnections) Draw(scr uv.Screen, area uv.Rectangle) *tea.Cursor {
	t := d.styles
	g := fullScreenGeometry(area)
	title := common.DialogTitle(t, "Server & Connections", g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)

	tabY := g.originY + lipgloss.Height(title)
	tabBar, spans := renderFullScreenTabs(t, serverConnTabLabels, int(d.tab), d.hoveredTab, g.innerWidth, g.originX, tabY)
	d.tabSpans = spans

	divider := fullScreenDivider(t, g.innerWidth)

	var banner string
	switch {
	case d.errMsg != "":
		banner = t.Tool.HookDenied.Render("Error: ") + t.Dialog.NormalItem.Render(ansi.Truncate(d.errMsg, max(10, g.innerWidth-8), "…"))
	case d.status != "":
		banner = t.Tool.HookOK.Render("● ") + t.Dialog.NormalItem.Render(ansi.Truncate(d.status, max(10, g.innerWidth-3), "…"))
	case d.confirmAction != "":
		banner = t.Dialog.SelectedItem.Render(fmt.Sprintf("Confirm %s for %q? [y] Yes  [n/esc] Cancel", d.confirmAction, d.confirmTarget))
	default:
		banner = t.Dialog.SecondaryText.Render(ansi.Truncate("mTLS remote servers, workspace switching, local daemon & live pairing", g.innerWidth, "…"))
	}

	var body string
	bodyY := tabY + lipgloss.Height(tabBar) + lipgloss.Height(divider) + lipgloss.Height(banner)
	if d.formMode != scFormNone {
		form := d.renderForm() + "\n\n"
		body = form
		bodyY += lipgloss.Height(form)
	}
	d.rowSpans = d.rowSpans[:0]
	switch d.tab {
	case ServerTabConnections:
		body += d.renderConnectionsTab(g.innerWidth, g.originX, bodyY)
	case ServerTabWorkspaces:
		body += d.renderWorkspacesTab(g.innerWidth, g.originX, bodyY)
	case ServerTabLocalDaemon:
		body += d.renderDaemonTab(g.innerWidth, g.originX, bodyY)
	case ServerTabHostPairing:
		body += d.renderHostPairingTab(g.innerWidth, g.originX, bodyY)
	}

	helpLine := renderDialogHelp(t, &d.help, d, g.innerWidth)
	chromeH := lipgloss.Height(title) + lipgloss.Height(tabBar) + lipgloss.Height(divider) + lipgloss.Height(banner) + lipgloss.Height(helpLine) + 1
	bodyHeight := max(6, g.innerH-chromeH)
	bodyBox := lipgloss.NewStyle().Width(g.innerWidth).Height(bodyHeight).MaxHeight(bodyHeight).Render(body)

	content := lipgloss.JoinVertical(lipgloss.Left, title, tabBar, divider, banner, bodyBox, helpLine)
	drawFullScreenView(scr, area, t.Background, g.padX, g.padY, content)
	return nil
}

// ShortHelp implements [help.KeyMap].
func (d *ServerConnections) ShortHelp() []key.Binding {
	return []key.Binding{d.km.Tab, d.km.Nav, d.km.Select, d.km.Close}
}

// FullHelp implements [help.KeyMap].
func (d *ServerConnections) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}

func (d *ServerConnections) renderForm() string {
	var b strings.Builder
	switch d.formMode {
	case scFormPair:
		b.WriteString("Pair New Server (tab switches fields, enter submits, esc cancels):\n")
		b.WriteString("  Name:       " + d.inputA.View() + "\n")
		b.WriteString("  Setup code: " + d.inputB.View())
	case scFormRename:
		b.WriteString("Rename Connection (enter saves, esc cancels):\n")
		b.WriteString("  New name: " + d.inputA.View())
	case scFormInstallDaemon:
		b.WriteString("Install OS Server Service (enter installs, esc cancels):\n")
		b.WriteString("  Listen host: " + d.inputA.View())
	}
	return b.String()
}

func (d *ServerConnections) activateRow(idx int) Action {
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	switch d.tab {
	case ServerTabConnections:
		d.connCursor = idx
		return d.handleConnectionsKey(enter)
	case ServerTabWorkspaces:
		d.wsCursor = idx
		return d.handleWorkspacesKey(enter)
	case ServerTabLocalDaemon:
		return d.handleDaemonKey(enter)
	case ServerTabHostPairing:
		d.clientCursor = idx
		return nil
	}
	return nil
}

func (d *ServerConnections) renderConnectionsTab(width, originX, bodyY int) string {
	var b strings.Builder
	if d.connLoading {
		b.WriteString("Loading and probing saved connections…\n")
		return b.String()
	}
	if len(d.conns) == 0 {
		b.WriteString("No saved remote connections yet.\n\n")
		b.WriteString("  1. On your server host, run:  crux server setup   (or: crux server pair)\n")
		b.WriteString("  2. Press [p] here to paste the one-time setup code and name the host.\n")
		b.WriteString("  3. Or press [2] Workspaces to switch between In-Process and Local Daemon.\n")
		return b.String()
	}
	activeName := ""
	if d.com != nil && d.com.Workspace != nil {
		activeName = workspace.EndpointOf(d.com.Workspace).ConnectionName
	}
	for i, c := range d.conns {
		prefix := "  "
		if i == d.connCursor {
			prefix = "▸ "
		}
		state := "…"
		if p, ok := d.probes[c.Name]; ok {
			if p.Authorized {
				state = fmt.Sprintf("● %dms", p.Latency.Milliseconds())
			} else {
				state = "○ offline"
			}
		}
		tags := ""
		if c.Name == d.defaultConn {
			tags += " [default]"
		}
		if c.Name == activeName {
			tags += " [active]"
		}
		line := fmt.Sprintf("%s%-18s %-28s %-12s%s", prefix, c.Name, c.Address, state, tags)
		d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, bodyY+i, originX+width, bodyY+i+1)})
		b.WriteString(ansi.Truncate(line, width, "…") + "\n")
	}
	b.WriteString("\n" + d.styles.Dialog.SecondaryText.Render("[enter] browse workspaces  [o] open directly  [p] pair  [d] toggle default  [R] rename  [x] remove  [r] probe"))
	return b.String()
}

func (d *ServerConnections) renderWorkspacesTab(width, originX, bodyY int) string {
	var b strings.Builder
	cur := func(idx int) string {
		if d.wsCursor == idx {
			return "▸ "
		}
		return "  "
	}
	row := 0
	d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: 0, rect: image.Rect(originX, bodyY+row, originX+width, bodyY+row+1)})
	b.WriteString(cur(0) + "Local In-Process (single process, current directory)\n")
	row++
	d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: 1, rect: image.Rect(originX, bodyY+row, originX+width, bodyY+row+1)})
	b.WriteString(cur(1) + "Local Persistent Daemon (" + d.localAddr + ")\n")
	row++
	b.WriteString("\n")
	row++
	if d.wsConnName == "" {
		b.WriteString(d.styles.Dialog.SecondaryText.Render("Select a remote connection on Tab 1 to browse its workspaces."))
		return b.String()
	}
	b.WriteString(d.styles.Dialog.NormalItem.Bold(true).Render("Remote: "+d.wsConnName) + "\n")
	row++
	if d.wsLoading {
		b.WriteString("Loading remote workspaces and directory listing…\n")
		return b.String()
	}
	if d.wsError != "" {
		b.WriteString(d.styles.LSP.ErrorDiagnostic.Render(d.wsError) + "\n")
		return b.String()
	}
	for i, ws := range d.wsItems {
		d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: 2 + i, rect: image.Rect(originX, bodyY+row, originX+width, bodyY+row+1)})
		b.WriteString(ansi.Truncate(fmt.Sprintf("%s[ws] %s", cur(2+i), ws.Path), width, "…") + "\n")
		row++
	}
	if d.wsBrowser.Path != "" {
		b.WriteString(d.styles.Dialog.SecondaryText.Render("Directory: "+d.wsBrowser.Path) + "\n")
		row++
	}
	for i, dir := range d.wsBrowserDirs() {
		d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: 2 + len(d.wsItems) + i, rect: image.Rect(originX, bodyY+row, originX+width, bodyY+row+1)})
		b.WriteString(ansi.Truncate(fmt.Sprintf("%s[dir] %s/", cur(2+len(d.wsItems)+i), dir.Name), width, "…") + "\n")
		row++
	}
	b.WriteString("\n" + d.styles.Dialog.SecondaryText.Render("[enter] switch/enter dir  [o] open current dir  [backspace] parent  [r] refresh"))
	return b.String()
}

func (d *ServerConnections) renderDaemonTab(width, originX, bodyY int) string {
	var b strings.Builder
	d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: 0, rect: image.Rect(originX, bodyY, originX+width, bodyY+1)})
	b.WriteString(fmt.Sprintf("Default execution mode:  %s  ([enter/m] cycle)\n", d.execMode))
	localState := "stopped"
	if d.localActive {
		localState = "active"
	}
	b.WriteString(fmt.Sprintf("Local socket daemon:     %s (%s)\n\n", localState, d.localAddr))

	if d.daemonLoading {
		b.WriteString("Checking OS user service status…\n")
		return b.String()
	}
	if d.serviceErr != nil {
		b.WriteString(fmt.Sprintf("Network server service:  not installed (%v)\n", d.serviceErr))
		b.WriteString(d.styles.Dialog.SecondaryText.Render("\n[i] install user service (launchd/systemd/openrc/runit)  [r] refresh"))
		return b.String()
	}
	svcState := "inactive"
	if d.serviceStatus.Active {
		svcState = "active"
	}
	b.WriteString(fmt.Sprintf("Network server service:  %s (%s)\n", svcState, d.serviceStatus.Metadata.Manager))
	if d.serviceStatus.Metadata.Host != "" {
		b.WriteString(fmt.Sprintf("Listen host:             %s\n", d.serviceStatus.Metadata.Host))
	}
	b.WriteString(fmt.Sprintf("Unit/plist path:         %s\n", d.serviceStatus.Metadata.Path))
	if d.daemonLogs != "" {
		b.WriteString("\nRecent logs:\n")
		for _, line := range strings.Split(d.daemonLogs, "\n") {
			b.WriteString("  " + ansi.Truncate(line, width-2, "…") + "\n")
		}
	}
	b.WriteString("\n" + d.styles.Dialog.SecondaryText.Render("[s] start/stop  [t] restart  [u] uninstall  [r] refresh"))
	return b.String()
}

func (d *ServerConnections) renderHostPairingTab(width, originX, bodyY int) string {
	var b strings.Builder
	row := 0
	if len(d.ifaces) > 0 && d.ifaceIdx < len(d.ifaces) {
		iface := d.ifaces[d.ifaceIdx]
		b.WriteString(fmt.Sprintf("Advertise interface:  %s — %s:%s  ([←/→] cycle)\n", iface.Interface, iface.IP, d.pairPort))
	} else {
		b.WriteString("Advertise interface:  none detected\n")
	}
	row++
	if d.activeEnroll != nil {
		cmd := fmt.Sprintf("crux connect <name> --pair %s", d.activeEnroll.SetupCode())
		b.WriteString(fmt.Sprintf("Enrollment listener:  %s -> server %s\n", d.activeEnroll.EnrollAddress(), d.activeEnroll.Address()))
		row++
		b.WriteString("Client command:\n  " + ansi.Truncate(cmd, width-2, "…") + "\n")
		row += 2
	}
	if d.enrollStatus != "" {
		b.WriteString(d.styles.Dialog.SecondaryText.Render(d.enrollStatus) + "\n")
		row++
	}
	b.WriteString("\nAuthorized clients:\n")
	row += 2
	if d.clientsLoading {
		b.WriteString("  Loading…\n")
	} else if len(d.clients) == 0 {
		b.WriteString("  None authorized yet. Press [g] to generate a single-use pairing command.\n")
	} else {
		for i, c := range d.clients {
			prefix := "  "
			if i == d.clientCursor {
				prefix = "▸ "
			}
			state := "revoked"
			if c.Authorized {
				state = "authorized"
			}
			d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, bodyY+row, originX+width, bodyY+row+1)})
			b.WriteString(fmt.Sprintf("%s%-18s %-12s %s  live=%s\n", prefix, c.Name, shortHex(c.Fingerprint), state, c.LiveUseState))
			row++
		}
	}
	b.WriteString("\n" + d.styles.Dialog.SecondaryText.Render("[g] generate live pairing code  [c] copy command  [x] revoke selected client  [r] refresh"))
	return b.String()
}

func resolveExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved, nil
	}
	return exe, nil
}
