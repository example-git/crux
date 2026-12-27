package menushell

import (
	"strings"

	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/example-git/crux/internal/ui/styles"
)

// ConnectionsModel hosts [dialog.ServerConnections] standalone before a
// workspace is open (e.g., `crux connect` with zero saved connections).
type ConnectionsModel struct {
	styles  styles.Styles
	width   int
	height  int
	overlay *dialog.Overlay
	dlg     *dialog.ServerConnections
	target  *dialog.ActionSwitchWorkspaceTarget
	done    bool
}

// NewConnections constructs a standalone Server & Connections TUI shell.
func NewConnections(initialTab dialog.ServerConnectionsTab) *ConnectionsModel {
	st := styles.ThemeForProvider("")
	return &ConnectionsModel{
		styles: st,
		width:  100,
		height: 30,
		dlg:    dialog.NewServerConnections(&common.Common{Styles: &st}, initialTab),
	}
}

// Target returns the selected workspace target, or nil if dismissed.
func (m *ConnectionsModel) Target() *dialog.ActionSwitchWorkspaceTarget {
	return m.target
}

// Init implements [tea.Model].
func (m *ConnectionsModel) Init() tea.Cmd {
	m.overlay = dialog.NewOverlay(m.dlg)
	return m.dlg.InitialCmd()
}

// Update implements [tea.Model].
func (m *ConnectionsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.width = ws.Width
		m.height = ws.Height
		return m, nil
	}
	if m.overlay == nil || !m.overlay.HasDialogs() {
		return m, nil
	}
	switch a := m.overlay.Update(msg).(type) {
	case dialog.ActionSwitchWorkspaceTarget:
		m.dlg.CloseResources()
		cp := a
		m.target = &cp
		m.done = true
		return m, tea.Quit
	case dialog.ActionClose:
		m.dlg.CloseResources()
		m.done = true
		return m, tea.Quit
	case dialog.ActionCmd:
		return m, a.Cmd
	}
	return m, nil
}

// View implements [tea.Model].
func (m *ConnectionsModel) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.BackgroundColor = m.styles.Background
	v.WindowTitle = "crux connections"
	v.MouseMode = tea.MouseModeCellMotion

	canvas := uv.NewScreenBuffer(m.width, m.height)
	if m.overlay != nil {
		v.Cursor = m.overlay.Draw(canvas, canvas.Bounds())
	}
	content := strings.ReplaceAll(canvas.Render(), "\r\n", "\n")
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	v.Content = strings.Join(lines, "\n")
	return v
}
