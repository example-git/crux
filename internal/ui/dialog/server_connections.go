package dialog

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/textinput"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/clipboard"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/daemon"
	"github.com/example-git/crux/internal/home"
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
	"1 Remote Servers",
	"2 Workspaces",
	"3 Server Service",
	"4 Pair Incoming Clients",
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
		status         string
		removedConns   []string
		renamedFrom    string
		renamedTo      string
		resetServer    bool
		resetAllConfig bool
		err            error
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

	confirmAction  string // "delete-conn", "prune-offline-conns", "revoke-client", "uninstall-daemon", "reset-server"
	confirmTarget  string
	confirmTargets []string

	// Tab 1: Connections
	conns       []connection.Summary
	probes      map[string]connection.ProbeResult
	defaultConn string
	execMode    string
	connCursor  int
	connScroll  int
	connLoading bool

	// Tab 2: Workspaces
	wsConnName  string
	wsItems     []proto.Workspace
	wsBrowser   proto.BrowserListing
	wsCursor    int
	wsScroll    int
	wsFilter    string
	wsFiltering bool
	wsLoading   bool
	wsError     string

	// Tab 3: Local Daemon & OS Service
	serviceStatus daemon.ServiceStatus
	serviceErr    error
	localActive   bool
	localAddr     string
	daemonLogs    string
	daemonScroll  int
	daemonLoading bool

	// Tab 4: Host Pairing & Clients
	clients        []connection.AuthorizationRecord
	clientsLoading bool
	clientCursor   int
	clientScroll   int
	ifaces         []connection.NetworkInterfaceAddr
	ifaceIdx       int
	pairPort       string
	activeEnroll   *connection.EnrollmentListener
	enrollStatus   string

	lastListCapVal   int
	tabSpans         []termbuf.Rectangle
	hoveredTab       int
	rowSpans         []toolRowSpan
	hoveredRow       int
	deleteSpans      []toolRowSpan
	hoveredDeleteRow int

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
	for _, s := range d.deleteSpans {
		if !s.rect.Empty() && pt.In(s.rect) {
			return true
		}
	}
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
		com:              com,
		styles:           &t,
		tab:              initialTab,
		hoveredTab:       -1,
		hoveredRow:       -1,
		hoveredDeleteRow: -1,
		probes:           map[string]connection.ProbeResult{},
		localAddr:        server.DefaultHost(),
		pairPort:         "9090",
		lastListCapVal:   12,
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

// NewPreviewServerConnections builds a populated [ServerConnections] with no
// live network calls for the embedded TUI visual audit tool (`crux demo`).
func NewPreviewServerConnections(com *common.Common, initialTab ServerConnectionsTab) *ServerConnections {
	d := NewServerConnections(com, initialTab)
	d.conns = []connection.Summary{
		{Name: "prod-gpu", Address: "tcp://10.0.0.12:9090"},
		{Name: "homelab", Address: "tcp://192.168.1.44:9090"},
	}
	d.defaultConn = "prod-gpu"
	d.execMode = config.ExecutionModeRemote
	d.probes = map[string]connection.ProbeResult{
		"prod-gpu": {Name: "prod-gpu", Authorized: true, Reachable: true, Latency: 12 * time.Millisecond},
		"homelab":  {Name: "homelab", Authorized: false, Reachable: false},
	}
	d.wsConnName = "prod-gpu"
	for i := range 10 {
		d.wsItems = append(d.wsItems, proto.Workspace{
			ID:               fmt.Sprintf("ws-%02d", i+1),
			Path:             fmt.Sprintf("/srv/projects/service-%02d", i+1),
			ConnectedClients: i % 2,
		})
	}
	entries := make([]proto.BrowserEntry, 0, 28)
	for i := range 28 {
		name := fmt.Sprintf("repo-%02d", i+1)
		entries = append(entries, proto.BrowserEntry{Name: name, Path: "/srv/projects/" + name, Directory: true})
	}
	d.wsBrowser = proto.BrowserListing{
		Roots:   []string{"/srv/projects", "/opt/services"},
		Path:    "/srv/projects",
		Parent:  "/srv",
		Entries: entries,
	}
	d.localActive = true
	d.serviceErr = daemon.ErrServiceNotInstalled
	d.ifaces = []connection.NetworkInterfaceAddr{{Interface: "en0", IP: "10.0.0.21"}}
	d.clients = []connection.AuthorizationRecord{
		{Name: "laptop", Fingerprint: "abcdef1234567890", Authorized: true, LiveUseState: "idle"},
		{Name: "workstation", Fingerprint: "0123456789abcdef", Authorized: true, LiveUseState: "active"},
	}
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
func (d *ServerConnections) InitialCmd() tuiloop.Cmd {
	d.connLoading = true
	d.daemonLoading = true
	d.clientsLoading = true
	cmds := []tuiloop.Cmd{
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
	return tuiloop.Batch(cmds...)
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

func (d *ServerConnections) loadConnectionsCmd() tuiloop.Cmd {
	return func() tuiloop.Msg {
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

func (d *ServerConnections) loadWorkspacesCmd(connName, path string) tuiloop.Cmd {
	return func() tuiloop.Msg {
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

func (d *ServerConnections) loadDaemonCmd() tuiloop.Cmd {
	localAddr := d.localAddr
	return func() tuiloop.Msg {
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

func (d *ServerConnections) loadClientsCmd() tuiloop.Cmd {
	return func() tuiloop.Msg {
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

func (d *ServerConnections) startPairCmd(name, code string) tuiloop.Cmd {
	return func() tuiloop.Msg {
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

func (d *ServerConnections) startEnrollmentCmd(targetIP, portText string) tuiloop.Cmd {
	return func() tuiloop.Msg {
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

func waitEnrollmentCmd(l *connection.EnrollmentListener) tuiloop.Cmd {
	return func() tuiloop.Msg {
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
func (d *ServerConnections) HandleMsg(msg tuiloop.Msg) Action {
	if delta, ok := wheelDeltaLines(msg); ok {
		if d.formMode != scFormNone || d.confirmAction != "" {
			return nil
		}
		capRows := max(1, d.lastListCapVal)
		switch d.tab {
		case ServerTabConnections:
			d.connScroll, d.connCursor = applyWheelScroll(d.connScroll, d.connCursor, delta, capRows, len(d.conns))
		case ServerTabWorkspaces:
			d.wsScroll, d.wsCursor = applyWheelScroll(d.wsScroll, d.wsCursor, delta, capRows, d.wsRowCount())
		case ServerTabLocalDaemon:
			d.daemonScroll = max(0, d.daemonScroll+delta)
		case ServerTabHostPairing:
			d.clientScroll, d.clientCursor = applyWheelScroll(d.clientScroll, d.clientCursor, delta, capRows, len(d.clients))
		}
		return nil
	}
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
			if m.renamedFrom != "" && m.renamedTo != "" {
				if d.defaultConn == m.renamedFrom {
					d.defaultConn = m.renamedTo
					_ = d.saveGlobalField("options.default_connection", m.renamedTo)
				}
				if d.wsConnName == m.renamedFrom {
					d.wsConnName = m.renamedTo
				}
			}
			for _, name := range m.removedConns {
				if d.defaultConn == name {
					d.defaultConn = ""
					_ = d.saveGlobalField("options.default_connection", "")
					if d.execMode == config.ExecutionModeRemote {
						d.execMode = config.ExecutionModeInProcess
						_ = d.saveGlobalField("options.execution_mode", config.ExecutionModeInProcess)
					}
				}
				if d.wsConnName == name {
					d.wsConnName = ""
					d.wsItems = nil
					d.wsBrowser = proto.BrowserListing{}
				}
			}
			if m.resetServer {
				d.enrollStatus = ""
				d.activeEnroll = nil
			}
			if m.resetAllConfig {
				d.defaultConn = ""
				d.execMode = config.ExecutionModeInProcess
				d.wsConnName = ""
				d.wsItems = nil
				d.wsBrowser = proto.BrowserListing{}
			}
		}
		return ActionCmd{Cmd: tuiloop.Batch(d.loadConnectionsCmd(), d.loadDaemonCmd(), d.loadClientsCmd())}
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
		d.wsFilter = ""
		d.wsFiltering = false
		d.wsCursor = 0
		d.wsScroll = 0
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
	case tuiloop.MouseMotionMsg:
		d.hoveredTab = hitFullScreenTab(d.tabSpans, m.X, m.Y)
		d.hoveredRow = -1
		d.hoveredDeleteRow = -1
		pt := image.Pt(m.X, m.Y)
		for _, s := range d.deleteSpans {
			if !s.rect.Empty() && pt.In(s.rect) {
				d.hoveredDeleteRow = s.rowIdx
				return nil
			}
		}
		for _, s := range d.rowSpans {
			if !s.rect.Empty() && pt.In(s.rect) {
				d.hoveredRow = s.rowIdx
				break
			}
		}
		return nil
	case tuiloop.MouseClickMsg:
		if m.Button == termbuf.MouseLeft {
			if idx := hitFullScreenTab(d.tabSpans, m.X, m.Y); idx >= 0 && idx < len(serverConnTabLabels) {
				if d.formMode == scFormNone && d.confirmAction == "" {
					return d.setTab(ServerConnectionsTab(idx))
				}
			}
			if d.formMode == scFormNone && d.confirmAction == "" {
				pt := image.Pt(m.X, m.Y)
				for _, s := range d.deleteSpans {
					if !s.rect.Empty() && pt.In(s.rect) {
						return d.activateDeleteRow(s.rowIdx)
					}
				}
				for _, s := range d.rowSpans {
					if !s.rect.Empty() && pt.In(s.rect) {
						return d.activateRow(s.rowIdx)
					}
				}
			}
		}
		return nil
	case tuiloop.KeyPressMsg:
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

func (d *ServerConnections) handleKey(press tuiloop.KeyPressMsg) Action {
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

func (d *ServerConnections) removeSavedConnectionCmd(name string) tuiloop.Cmd {
	return func() tuiloop.Msg {
		err := connection.Remove(context.Background(), name)
		return scActionDoneMsg{
			status:       fmt.Sprintf("Removed connection %q.", name),
			removedConns: []string{name},
			err:          err,
		}
	}
}

func (d *ServerConnections) removeSavedConnectionsCmd(names []string) tuiloop.Cmd {
	targets := append([]string(nil), names...)
	return func() tuiloop.Msg {
		removed, err := connection.RemoveMany(context.Background(), targets)
		return scActionDoneMsg{
			status:       fmt.Sprintf("Pruned %d offline connection(s): %s.", len(removed), strings.Join(removed, ", ")),
			removedConns: removed,
			err:          err,
		}
	}
}

func (d *ServerConnections) resetServerCmd(allConfig bool) tuiloop.Cmd {
	return func() tuiloop.Msg {
		ctx := context.Background()
		if err := daemon.Uninstall(ctx); err != nil && !errors.Is(err, daemon.ErrServiceNotInstalled) {
			return scActionDoneMsg{err: err}
		}
		summary, err := connection.ResetServerState(ctx, allConfig)
		if err != nil {
			return scActionDoneMsg{err: err}
		}
		if allConfig {
			cfgRes, err := config.ResetGlobalUserConfig()
			if err != nil {
				return scActionDoneMsg{
					resetServer:    true,
					resetAllConfig: true,
					err:            err,
				}
			}
			msg := fmt.Sprintf("Reset server & global Crux config (authorized=%d, connections=%d).", summary.AuthorizedRemoved, summary.ConnectionsCleared)
			if cfgRes.BackupDir != "" {
				msg = fmt.Sprintf("Reset server & global Crux config (backup: %s).", home.Short(cfgRes.BackupDir))
			}
			return scActionDoneMsg{
				status:         msg,
				resetServer:    true,
				resetAllConfig: true,
			}
		}
		return scActionDoneMsg{
			status:      fmt.Sprintf("Reset server configuration (service, mTLS identity & %d client authorization(s) cleared).", summary.AuthorizedRemoved),
			resetServer: true,
		}
	}
}

func (d *ServerConnections) handleConfirmKey(press tuiloop.KeyPressMsg) Action {
	keyStr := strings.ToLower(press.String())
	if d.confirmAction == "reset-server" {
		switch keyStr {
		case "y", "enter":
			d.confirmAction = ""
			d.confirmTarget = ""
			d.confirmTargets = nil
			d.CloseResources()
			return ActionCmd{Cmd: d.resetServerCmd(false)}
		case "a":
			d.confirmAction = ""
			d.confirmTarget = ""
			d.confirmTargets = nil
			d.CloseResources()
			return ActionCmd{Cmd: d.resetServerCmd(true)}
		case "n", "esc":
			d.confirmAction = ""
			d.confirmTarget = ""
			d.confirmTargets = nil
		}
		return nil
	}
	switch keyStr {
	case "y", "enter":
		action, target := d.confirmAction, d.confirmTarget
		targets := append([]string(nil), d.confirmTargets...)
		d.confirmAction = ""
		d.confirmTarget = ""
		d.confirmTargets = nil
		switch action {
		case "delete-conn":
			return ActionCmd{Cmd: d.removeSavedConnectionCmd(target)}
		case "prune-offline-conns":
			return ActionCmd{Cmd: d.removeSavedConnectionsCmd(targets)}
		case "revoke-client":
			return ActionCmd{Cmd: func() tuiloop.Msg {
				_, err := connection.RevokeClientWithOutcome(context.Background(), target, "")
				return scActionDoneMsg{status: "Revoked client " + target + ".", err: err}
			}}
		case "uninstall-daemon":
			return ActionCmd{Cmd: func() tuiloop.Msg {
				err := daemon.Uninstall(context.Background())
				return scActionDoneMsg{status: "Uninstalled Crux server service.", err: err}
			}}
		}
	case "n", "esc":
		d.confirmAction = ""
		d.confirmTarget = ""
		d.confirmTargets = nil
	}
	return nil
}

func (d *ServerConnections) handleFormKey(press tuiloop.KeyPressMsg) Action {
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
			return ActionCmd{Cmd: func() tuiloop.Msg {
				err := connection.Rename(context.Background(), oldName, newName)
				return scActionDoneMsg{
					status:      fmt.Sprintf("Renamed %s -> %s.", oldName, newName),
					renamedFrom: oldName,
					renamedTo:   newName,
					err:         err,
				}
			}}
		case scFormInstallDaemon:
			host := strings.TrimSpace(d.inputA.Value())
			d.formMode = scFormNone
			d.inputA.Blur()
			return ActionCmd{Cmd: func() tuiloop.Msg {
				exe, err := resolveExecutablePath()
				if err != nil {
					return scActionDoneMsg{err: err}
				}
				res, err := daemon.Install(context.Background(), daemon.ManagerAuto, exe, host, nil)
				return scActionDoneMsg{status: fmt.Sprintf("Installed %s service (%s).", res.Manager, host), err: err}
			}}
		}
	}
	var cmd tuiloop.Cmd
	if d.formStep == 1 {
		d.inputB, cmd = d.inputB.Update(press)
	} else {
		d.inputA, cmd = d.inputA.Update(press)
	}
	return ActionCmd{Cmd: cmd}
}

func (d *ServerConnections) handleConnectionsKey(press tuiloop.KeyPressMsg) Action {
	capRows := max(1, d.lastListCapVal)
	switch press.String() {
	case "up", "k":
		if len(d.conns) > 0 {
			d.connCursor = (d.connCursor + len(d.conns) - 1) % len(d.conns)
			d.connScroll = clampScrollForCursor(d.connScroll, d.connCursor, capRows, len(d.conns))
		}
	case "down", "j":
		if len(d.conns) > 0 {
			d.connCursor = (d.connCursor + 1) % len(d.conns)
			d.connScroll = clampScrollForCursor(d.connScroll, d.connCursor, capRows, len(d.conns))
		}
	case "pgup", "ctrl+u":
		if len(d.conns) > 0 {
			d.connCursor = max(0, d.connCursor-max(1, capRows-2))
			d.connScroll = clampScrollForCursor(d.connScroll, d.connCursor, capRows, len(d.conns))
		}
	case "pgdown":
		if len(d.conns) > 0 {
			d.connCursor = min(len(d.conns)-1, d.connCursor+max(1, capRows-2))
			d.connScroll = clampScrollForCursor(d.connScroll, d.connCursor, capRows, len(d.conns))
		}
	case "home":
		d.connCursor = 0
		d.connScroll = 0
	case "end":
		if len(d.conns) > 0 {
			d.connCursor = len(d.conns) - 1
			d.connScroll = clampScrollForCursor(d.connScroll, d.connCursor, capRows, len(d.conns))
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
	case "x", "delete", "del", "backspace":
		if len(d.conns) == 0 {
			return nil
		}
		d.confirmAction = "delete-conn"
		d.confirmTarget = d.conns[d.connCursor].Name
		d.confirmTargets = nil
	case "X", "ctrl+d":
		if len(d.conns) == 0 {
			return nil
		}
		return ActionCmd{Cmd: d.removeSavedConnectionCmd(d.conns[d.connCursor].Name)}
	case "C":
		var offline []string
		for _, c := range d.conns {
			if p, ok := d.probes[c.Name]; ok && !p.Authorized {
				offline = append(offline, c.Name)
			}
		}
		if len(offline) == 0 {
			d.errMsg = ""
			d.status = "No offline saved connections to prune."
			return nil
		}
		d.confirmAction = "prune-offline-conns"
		d.confirmTargets = offline
		d.confirmTarget = fmt.Sprintf("%d offline (%s)", len(offline), strings.Join(offline, ", "))
	}
	return nil
}

func (d *ServerConnections) wsBrowserDirs() []proto.BrowserEntry {
	var dirs []proto.BrowserEntry
	needle := strings.ToLower(strings.TrimSpace(d.wsFilter))
	for _, e := range d.wsBrowser.Entries {
		if !e.Directory {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(e.Name), needle) {
			continue
		}
		dirs = append(dirs, e)
	}
	return dirs
}

func (d *ServerConnections) wsActiveRoot() string {
	best := ""
	for _, root := range d.wsBrowser.Roots {
		if pathWithinRoot(d.wsBrowser.Path, root) && len(root) > len(best) {
			best = root
		}
	}
	return best
}

func (d *ServerConnections) wsSwitchRoot(forward bool) Action {
	if d.wsConnName == "" || len(d.wsBrowser.Roots) < 2 || d.wsLoading {
		return nil
	}
	current := 0
	bestLen := -1
	for i, root := range d.wsBrowser.Roots {
		if pathWithinRoot(d.wsBrowser.Path, root) && len(root) > bestLen {
			current = i
			bestLen = len(root)
		}
	}
	delta := -1
	if forward {
		delta = 1
	}
	next := (current + delta + len(d.wsBrowser.Roots)) % len(d.wsBrowser.Roots)
	d.wsLoading = true
	return ActionCmd{Cmd: d.loadWorkspacesCmd(d.wsConnName, d.wsBrowser.Roots[next])}
}

func (d *ServerConnections) wsRowCount() int {
	// 2 quick-switch local rows + active remote workspaces + remote dirs.
	return 2 + len(d.wsItems) + len(d.wsBrowserDirs())
}

func (d *ServerConnections) handleWorkspacesKey(press tuiloop.KeyPressMsg) Action {
	if d.wsFiltering {
		switch press.String() {
		case "esc":
			d.wsFiltering = false
			d.wsFilter = ""
			d.wsCursor = 0
			d.wsScroll = 0
		case "enter":
			d.wsFiltering = false
		case "backspace":
			if d.wsFilter != "" {
				runes := []rune(d.wsFilter)
				d.wsFilter = string(runes[:len(runes)-1])
				d.wsCursor = 0
				d.wsScroll = 0
			}
		default:
			if press.Text != "" && !strings.ContainsAny(press.Text, "\r\n") {
				d.wsFilter += press.Text
				d.wsCursor = 0
				d.wsScroll = 0
			}
		}
		return nil
	}
	total := d.wsRowCount()
	capRows := max(1, d.lastListCapVal)
	switch press.String() {
	case "up", "k":
		if total > 0 {
			d.wsCursor = (d.wsCursor + total - 1) % total
			d.wsScroll = clampScrollForCursor(d.wsScroll, d.wsCursor, capRows, total)
		}
	case "down", "j":
		if total > 0 {
			d.wsCursor = (d.wsCursor + 1) % total
			d.wsScroll = clampScrollForCursor(d.wsScroll, d.wsCursor, capRows, total)
		}
	case "pgup", "ctrl+u":
		if total > 0 {
			d.wsCursor = max(0, d.wsCursor-max(1, capRows-2))
			d.wsScroll = clampScrollForCursor(d.wsScroll, d.wsCursor, capRows, total)
		}
	case "pgdown", "ctrl+d":
		if total > 0 {
			d.wsCursor = min(total-1, d.wsCursor+max(1, capRows-2))
			d.wsScroll = clampScrollForCursor(d.wsScroll, d.wsCursor, capRows, total)
		}
	case "home":
		d.wsCursor = 0
		d.wsScroll = 0
	case "end":
		if total > 0 {
			d.wsCursor = total - 1
			d.wsScroll = clampScrollForCursor(d.wsScroll, d.wsCursor, capRows, total)
		}
	case "left", "h":
		return d.wsSwitchRoot(false)
	case "right", "l":
		return d.wsSwitchRoot(true)
	case "/":
		if len(d.wsBrowser.Entries) > 0 {
			d.wsFiltering = true
			d.wsFilter = ""
			d.wsCursor = 0
			d.wsScroll = 0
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

func (d *ServerConnections) handleDaemonKey(press tuiloop.KeyPressMsg) Action {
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
				return ActionCmd{Cmd: func() tuiloop.Msg {
					return scActionDoneMsg{status: "Stopped Crux server service.", err: daemon.Stop(context.Background())}
				}}
			}
			return ActionCmd{Cmd: func() tuiloop.Msg {
				return scActionDoneMsg{status: "Started Crux server service.", err: daemon.Start(context.Background())}
			}}
		}
	case "t":
		if d.serviceErr == nil {
			return ActionCmd{Cmd: func() tuiloop.Msg {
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
			d.confirmTargets = nil
		}
	case "X":
		d.confirmAction = "reset-server"
		d.confirmTarget = "this host"
		d.confirmTargets = nil
	}
	return nil
}

func (d *ServerConnections) handleHostPairingKey(press tuiloop.KeyPressMsg) Action {
	capRows := max(1, d.lastListCapVal)
	switch press.String() {
	case "up", "k":
		if len(d.clients) > 0 {
			d.clientCursor = (d.clientCursor + len(d.clients) - 1) % len(d.clients)
			d.clientScroll = clampScrollForCursor(d.clientScroll, d.clientCursor, capRows, len(d.clients))
		}
	case "down", "j":
		if len(d.clients) > 0 {
			d.clientCursor = (d.clientCursor + 1) % len(d.clients)
			d.clientScroll = clampScrollForCursor(d.clientScroll, d.clientCursor, capRows, len(d.clients))
		}
	case "pgup", "ctrl+u":
		if len(d.clients) > 0 {
			d.clientCursor = max(0, d.clientCursor-max(1, capRows-2))
			d.clientScroll = clampScrollForCursor(d.clientScroll, d.clientCursor, capRows, len(d.clients))
		}
	case "pgdown", "ctrl+d":
		if len(d.clients) > 0 {
			d.clientCursor = min(len(d.clients)-1, d.clientCursor+max(1, capRows-2))
			d.clientScroll = clampScrollForCursor(d.clientScroll, d.clientCursor, capRows, len(d.clients))
		}
	case "home":
		d.clientCursor = 0
		d.clientScroll = 0
	case "end":
		if len(d.clients) > 0 {
			d.clientCursor = len(d.clients) - 1
			d.clientScroll = clampScrollForCursor(d.clientScroll, d.clientCursor, capRows, len(d.clients))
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
			return ActionCmd{Cmd: tuiloop.SetClipboard(cmd)}
		}
	case "x", "delete", "del", "backspace":
		if len(d.clients) > 0 {
			c := d.clients[d.clientCursor]
			if c.Authorized {
				d.confirmAction = "revoke-client"
				d.confirmTarget = c.Name
				d.confirmTargets = nil
			}
		}
	case "X":
		d.confirmAction = "reset-server"
		d.confirmTarget = "this host"
		d.confirmTargets = nil
	case "r":
		d.clientsLoading = true
		return ActionCmd{Cmd: d.loadClientsCmd()}
	}
	return nil
}

func (d *ServerConnections) tabSubtitle() string {
	switch d.tab {
	case ServerTabConnections:
		return "Client → Saved remote mTLS servers. Pair with a setup code [p], probe [r], or press [enter] to browse workspaces."
	case ServerTabWorkspaces:
		return "Switch active workspace: Local In-Process, Local Socket Daemon, or remote workspaces & directories on the selected server."
	case ServerTabLocalDaemon:
		return "This Machine → Default startup execution mode, local socket daemon, and OS background mTLS server service."
	case ServerTabHostPairing:
		return "This Machine (Host) → Generate a one-time setup code [g] to authorize another client, or revoke access [x]."
	default:
		return "mTLS remote servers, workspace switching, server service & client pairing"
	}
}

func (d *ServerConnections) tabActionBar() string {
	switch d.tab {
	case ServerTabConnections:
		return "[enter] workspaces  [o] open  [p] pair  [del/x] remove ([X/ctrl+d] instant · [C] prune offline)  [d] default  [R] rename  [r] probe"
	case ServerTabWorkspaces:
		return "[enter] switch/enter dir  [o] open current dir  [backspace] parent  [←/→] roots  [/] filter  [pgup/dn or scroll] move  [r] refresh"
	case ServerTabLocalDaemon:
		if d.serviceErr != nil {
			return "[enter/m] cycle startup mode  [i] install OS server service  [X] reset server  [r] refresh"
		}
		return "[enter/m] cycle startup mode  [s] start/stop  [t] restart  [u] uninstall  [X] reset server  [r] refresh"
	case ServerTabHostPairing:
		return "[g] generate code  [c] copy cmd  [←/→] interface  [del/x] revoke client  [X] reset server  [r] refresh"
	default:
		return ""
	}
}

// Draw implements [Dialog].
func (d *ServerConnections) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	return d.drawConnections(scr, area, false)
}

func (d *ServerConnections) drawConnections(scr termbuf.Screen, area termbuf.Rectangle, embedded bool) *tuiloop.Cursor {
	t := d.styles
	g := fullScreenGeometry(area)
	title := common.DialogTitle(t, "Server & Connections", g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)

	tabY := g.originY + termstyle.Height(title)
	tabBar, spans := renderFullScreenTabs(t, serverConnTabLabels, int(d.tab), d.hoveredTab, g.innerWidth, g.originX, tabY)
	d.tabSpans = spans
	if embedded {
		d.tabSpans = nil
		tabBar = common.DialogTitle(t, strings.TrimPrefix(serverConnTabLabels[d.tab], fmt.Sprintf("%d ", d.tab+1)), g.innerWidth, t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)
		title = ""
		tabY = g.originY
	}

	divider := fullScreenDivider(t, g.innerWidth)

	secMax := max(10, g.innerWidth-t.Dialog.SecondaryText.GetHorizontalFrameSize())
	var banner string
	switch {
	case d.confirmAction == "reset-server":
		banner = t.Dialog.SelectedItem.Render(ansi.Truncate("Reset this host? [y/enter] Server config only (service, identity & clients)  [a] Server + global Crux config (backed up)  [n/esc] Cancel", secMax, "…"))
	case d.confirmAction != "":
		banner = t.Dialog.SelectedItem.Render(ansi.Truncate(fmt.Sprintf("Confirm %s for %q? [y/enter] Yes  [n/esc] Cancel", d.confirmAction, d.confirmTarget), secMax, "…"))
	case d.errMsg != "":
		banner = t.Tool.HookDenied.Render("Error: ") + t.Dialog.NormalItem.Render(ansi.Truncate(d.errMsg, max(10, g.innerWidth-10), "…"))
	case d.status != "":
		banner = t.Tool.HookOK.Render("● ") + t.Dialog.NormalItem.Render(ansi.Truncate(d.status, max(10, g.innerWidth-5), "…"))
	default:
		banner = t.Dialog.SecondaryText.Render(ansi.Truncate(d.tabSubtitle(), secMax, "…"))
	}

	actionBar := t.Dialog.SecondaryText.Render(ansi.Truncate(d.tabActionBar(), secMax, "…"))
	helpLine := renderDialogHelp(t, &d.help, d, g.innerWidth)
	chromeH := termstyle.Height(title) + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(banner) + termstyle.Height(actionBar) + termstyle.Height(helpLine) + 1
	bodyHeight := max(5, g.innerH-chromeH)

	var body string
	bodyY := tabY + termstyle.Height(tabBar) + termstyle.Height(divider) + termstyle.Height(banner)
	availH := bodyHeight
	if d.formMode != scFormNone {
		form := d.renderForm() + "\n\n"
		body = form
		fh := termstyle.Height(form)
		bodyY += fh
		availH = max(3, availH-fh)
	}
	d.rowSpans = d.rowSpans[:0]
	d.deleteSpans = d.deleteSpans[:0]
	switch d.tab {
	case ServerTabConnections:
		body += d.renderConnectionsTab(g.innerWidth, availH, g.originX, bodyY)
	case ServerTabWorkspaces:
		body += d.renderWorkspacesTab(g.innerWidth, availH, g.originX, bodyY)
	case ServerTabLocalDaemon:
		body += d.renderDaemonTab(g.innerWidth, availH, g.originX, bodyY)
	case ServerTabHostPairing:
		body += d.renderHostPairingTab(g.innerWidth, availH, g.originX, bodyY)
	}

	bodyBox := termstyle.NewStyle().Width(g.innerWidth).Height(bodyHeight).MaxHeight(bodyHeight).Render(body)

	header := tabBar
	if !embedded {
		header = termstyle.JoinVertical(termstyle.Left, title, tabBar)
	}
	content := termstyle.JoinVertical(termstyle.Left, header, divider, banner, bodyBox, actionBar, helpLine)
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

func (d *ServerConnections) activateDeleteRow(idx int) Action {
	switch d.tab {
	case ServerTabConnections:
		if idx >= 0 && idx < len(d.conns) {
			d.connCursor = idx
			return ActionCmd{Cmd: d.removeSavedConnectionCmd(d.conns[idx].Name)}
		}
	case ServerTabHostPairing:
		if idx >= 0 && idx < len(d.clients) && d.clients[idx].Authorized {
			d.clientCursor = idx
			d.confirmAction = "revoke-client"
			d.confirmTarget = d.clients[idx].Name
			d.confirmTargets = nil
		}
	}
	return nil
}

func (d *ServerConnections) activateRow(idx int) Action {
	enter := tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter}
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

func (d *ServerConnections) renderConnectionsTab(width, bodyHeight, originX, bodyY int) string {
	var b strings.Builder
	if d.connLoading {
		return "Loading and probing saved connections…\n"
	}
	if len(d.conns) == 0 {
		b.WriteString("No saved remote connections yet.\n\n")
		b.WriteString("  1. On your server host, run:  crux server setup   (or `crux server pair` if already running)\n")
		b.WriteString("  2. Press [p] here to paste the one-time setup code and name the host.\n")
		b.WriteString("  3. Or press [2] Workspaces to switch between Local In-Process and Local Socket Daemon.\n")
		return b.String()
	}
	listCap := max(3, bodyHeight-1)
	d.lastListCapVal = listCap
	d.connScroll = clampScrollForCursor(d.connScroll, d.connCursor, listCap, len(d.conns))
	header := fmt.Sprintf("%-18s %-28s %-12s%s", "NAME", "ADDRESS", "STATUS", formatScrollRange(d.connScroll, listCap, len(d.conns)))
	b.WriteString(d.styles.Dialog.SecondaryText.Render(ansi.Truncate("  "+header, width, "…")) + "\n")

	activeName := ""
	if d.com != nil && d.com.Workspace != nil {
		activeName = workspace.EndpointOf(d.com.Workspace).ConnectionName
	}
	end := min(len(d.conns), d.connScroll+listCap)
	screenRow := 1
	for i := d.connScroll; i < end; i++ {
		c := d.conns[i]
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
		const delW = 5
		leftW := max(8, width-delW)
		rowY := bodyY + screenRow
		d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, rowY, originX+leftW, rowY+1)})
		d.deleteSpans = append(d.deleteSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX+leftW, rowY, originX+width, rowY+1)})
		st := d.styles.Dialog.NormalItem
		switch i {
		case d.connCursor:
			st = d.styles.Dialog.SelectedItem
		case d.hoveredRow:
			st = st.Underline(true)
		}
		delSt := st.Padding(0, 0)
		if i == d.hoveredDeleteRow {
			delSt = d.styles.Tool.HookDenied.Bold(true).Padding(0, 0)
		}
		leftInner := max(4, leftW-st.GetHorizontalFrameSize())
		leftRendered := st.Width(leftW).MaxWidth(leftW).Render(ansi.Truncate(line, leftInner, "…"))
		delRendered := delSt.Width(width - leftW).MaxWidth(width - leftW).Render(" [✕] ")
		b.WriteString(termstyle.JoinHorizontal(termstyle.Top, leftRendered, delRendered) + "\n")
		screenRow++
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (d *ServerConnections) renderWorkspacesTab(width, bodyHeight, originX, bodyY int) string {
	type wsRowItem struct {
		idx   int
		label string
	}

	headerLines := make([]string, 0, 3)
	if d.wsConnName == "" {
		headerLines = append(headerLines, d.styles.Dialog.SecondaryText.Render("Select a remote connection on Tab 1 to browse its workspaces."))
	} else {
		meta := "Remote: " + d.wsConnName
		if root := d.wsActiveRoot(); root != "" {
			meta += "  ·  Root: " + root
		}
		headerLines = append(headerLines, d.styles.Dialog.NormalItem.Bold(true).Render(ansi.Truncate(meta, width, "…")))
		if d.wsBrowser.Path != "" {
			headerLines = append(headerLines, d.styles.Dialog.SecondaryText.Render(ansi.Truncate("Directory: "+d.wsBrowser.Path, width, "…")))
		}
	}

	filterLines := 0
	if d.wsFiltering || d.wsFilter != "" {
		filterLines = 1
	}

	rows := []wsRowItem{
		{idx: 0, label: "[local] In-Process (single process, current directory)"},
		{idx: 1, label: "[local] Socket Daemon (" + d.localAddr + ")"},
	}
	if d.wsConnName != "" && !d.wsLoading && d.wsError == "" {
		for i, ws := range d.wsItems {
			rows = append(rows, wsRowItem{idx: 2 + i, label: "[ws]  " + ws.Path})
		}
		for i, dir := range d.wsBrowserDirs() {
			rows = append(rows, wsRowItem{idx: 2 + len(d.wsItems) + i, label: "[dir] " + dir.Name + "/"})
		}
	}

	listCap := max(3, bodyHeight-len(headerLines)-filterLines)
	d.lastListCapVal = listCap
	total := len(rows)
	d.wsScroll = clampScrollForCursor(d.wsScroll, d.wsCursor, listCap, total)

	if rng := formatScrollRange(d.wsScroll, listCap, total); rng != "" && len(headerLines) > 0 {
		headerLines[len(headerLines)-1] = d.styles.Dialog.SecondaryText.Render(ansi.Truncate(ansi.Strip(headerLines[len(headerLines)-1])+rng, width, "…"))
	}

	var out []string
	out = append(out, headerLines...)
	if d.wsFiltering {
		out = append(out, d.styles.Dialog.SecondaryText.Render(ansi.Truncate("Filter: "+d.wsFilter+"_  (Enter apply · Esc clear)", width, "…")))
	} else if d.wsFilter != "" {
		out = append(out, d.styles.Dialog.SecondaryText.Render(ansi.Truncate("Filter: "+d.wsFilter+"  (/ to edit)", width, "…")))
	}

	end := min(total, d.wsScroll+listCap)
	for i := d.wsScroll; i < end; i++ {
		item := rows[i]
		prefix := "  "
		if item.idx == d.wsCursor {
			prefix = "▸ "
		}
		screenY := bodyY + len(out)
		d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: item.idx, rect: image.Rect(originX, screenY, originX+width, screenY+1)})
		st := d.styles.Dialog.NormalItem
		switch item.idx {
		case d.wsCursor:
			st = d.styles.Dialog.SelectedItem
		case d.hoveredRow:
			st = st.Underline(true)
		}
		out = append(out, st.Width(width).Render(ansi.Truncate(prefix+item.label, width, "…")))
	}

	if d.wsLoading {
		out = append(out, d.styles.Dialog.SecondaryText.Render("Loading remote workspaces and directory listing…"))
	} else if d.wsError != "" {
		out = append(out, d.styles.LSP.ErrorDiagnostic.Render(ansi.Truncate(d.wsError, width, "…")))
	}
	return strings.Join(out, "\n")
}

func (d *ServerConnections) renderDaemonTab(width, bodyHeight, originX, bodyY int) string {
	var lines []string
	d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: 0, rect: image.Rect(originX, bodyY, originX+width, bodyY+1)})
	lines = append(lines, fmt.Sprintf("Default execution mode:  %s  ([enter/m] cycle)", d.execMode))
	localState := "stopped"
	if d.localActive {
		localState = "active"
	}
	lines = append(lines, fmt.Sprintf("Local socket daemon:     %s (%s)", localState, d.localAddr))
	lines = append(lines, "")

	if d.daemonLoading {
		lines = append(lines, "Checking OS user service status…")
	} else if d.serviceErr != nil {
		lines = append(lines, fmt.Sprintf("Remote server service:   not installed (%v)", d.serviceErr))
		lines = append(lines, d.styles.Dialog.SecondaryText.Render("Tip: `crux server setup` pairs your first client and installs this service automatically."))
	} else {
		svcState := "inactive"
		if d.serviceStatus.Active {
			svcState = "active"
		}
		lines = append(lines, fmt.Sprintf("Remote server service:   %s (%s)", svcState, d.serviceStatus.Metadata.Manager))
		if d.serviceStatus.Metadata.Host != "" {
			lines = append(lines, fmt.Sprintf("Listen host:             %s", d.serviceStatus.Metadata.Host))
		}
		lines = append(lines, fmt.Sprintf("Unit/plist path:         %s", d.serviceStatus.Metadata.Path))
		if d.daemonLogs != "" {
			lines = append(lines, "", "Recent logs:")
			for _, line := range strings.Split(d.daemonLogs, "\n") {
				lines = append(lines, "  "+ansi.Truncate(line, max(8, width-2), "…"))
			}
		}
	}
	lines = append(lines, "", "Reset server:            press [X] to reset server identity, authorized clients & service (or full Crux config)")
	maxScroll := max(0, len(lines)-bodyHeight)
	if d.daemonScroll > maxScroll {
		d.daemonScroll = maxScroll
	}
	end := min(len(lines), d.daemonScroll+bodyHeight)
	return strings.Join(lines[d.daemonScroll:end], "\n")
}

func (d *ServerConnections) renderHostPairingTab(width, bodyHeight, originX, bodyY int) string {
	var header []string
	if len(d.ifaces) > 0 && d.ifaceIdx < len(d.ifaces) {
		iface := d.ifaces[d.ifaceIdx]
		header = append(header, fmt.Sprintf("Advertise interface:  %s — %s:%s  ([←/→] cycle)", iface.Interface, iface.IP, d.pairPort))
	} else {
		header = append(header, "Advertise interface:  none detected")
	}
	if d.activeEnroll != nil {
		cmd := fmt.Sprintf("crux connect <name> --pair %s", d.activeEnroll.SetupCode())
		header = append(header,
			fmt.Sprintf("Enrollment listener:  %s -> server %s", d.activeEnroll.EnrollAddress(), d.activeEnroll.Address()),
			"Client command:",
			"  "+ansi.Truncate(cmd, max(8, width-2), "…"),
		)
	}
	if d.enrollStatus != "" {
		header = append(header, d.styles.Dialog.SecondaryText.Render(ansi.Truncate(d.enrollStatus, width, "…")))
	}
	header = append(header, "", "Authorized clients:")

	listCap := max(3, bodyHeight-len(header))
	d.lastListCapVal = listCap
	out := append([]string(nil), header...)
	if d.clientsLoading {
		out = append(out, "  Loading…")
		return strings.Join(out, "\n")
	}
	if len(d.clients) == 0 {
		out = append(out, "  None authorized yet. Press [g] to generate a single-use pairing command.")
		return strings.Join(out, "\n")
	}
	d.clientScroll = clampScrollForCursor(d.clientScroll, d.clientCursor, listCap, len(d.clients))
	if rng := formatScrollRange(d.clientScroll, listCap, len(d.clients)); rng != "" {
		out[len(out)-1] = "Authorized clients:" + rng
	}
	end := min(len(d.clients), d.clientScroll+listCap)
	for i := d.clientScroll; i < end; i++ {
		c := d.clients[i]
		prefix := "  "
		if i == d.clientCursor {
			prefix = "▸ "
		}
		state := "revoked"
		if c.Authorized {
			state = "authorized"
		}
		screenY := bodyY + len(out)
		st := d.styles.Dialog.NormalItem
		switch i {
		case d.clientCursor:
			st = d.styles.Dialog.SelectedItem
		case d.hoveredRow:
			st = st.Underline(true)
		}
		line := fmt.Sprintf("%s%-18s %-12s %s  live=%s", prefix, c.Name, shortHex(c.Fingerprint), state, c.LiveUseState)
		if c.Authorized {
			const delW = 5
			leftW := max(8, width-delW)
			d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, screenY, originX+leftW, screenY+1)})
			d.deleteSpans = append(d.deleteSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX+leftW, screenY, originX+width, screenY+1)})
			delSt := st.Padding(0, 0)
			if i == d.hoveredDeleteRow {
				delSt = d.styles.Tool.HookDenied.Bold(true).Padding(0, 0)
			}
			leftInner := max(4, leftW-st.GetHorizontalFrameSize())
			leftRendered := st.Width(leftW).MaxWidth(leftW).Render(ansi.Truncate(line, leftInner, "…"))
			delRendered := delSt.Width(width - leftW).MaxWidth(width - leftW).Render(" [✕] ")
			out = append(out, termstyle.JoinHorizontal(termstyle.Top, leftRendered, delRendered))
		} else {
			d.rowSpans = append(d.rowSpans, toolRowSpan{rowIdx: i, rect: image.Rect(originX, screenY, originX+width, screenY+1)})
			out = append(out, st.Width(width).Render(ansi.Truncate(line, width, "…")))
		}
	}
	return strings.Join(out, "\n")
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
