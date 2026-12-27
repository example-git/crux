package model

import (
	"image"

	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/dialog"
)

type taskPanelReplyMsg struct {
	panel *dialog.Tasks
	msg   tuiloop.Msg
}

func wrapTaskPanelCmd(panel *dialog.Tasks, cmd tuiloop.Cmd) tuiloop.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tuiloop.Msg {
		msg := cmd()
		if batch, ok := msg.(tuiloop.BatchMsg); ok {
			commands := make(tuiloop.BatchMsg, len(batch))
			for i, child := range batch {
				commands[i] = wrapTaskPanelCmd(panel, child)
			}
			return commands
		}
		return taskPanelReplyMsg{panel: panel, msg: msg}
	}
}

func (m *UI) taskPanelVisible() bool {
	return m.taskPanel != nil && !m.taskPanelHidden
}

func (m *UI) hideTaskPanel() tuiloop.Cmd {
	m.cancelTaskPanelOpen()
	m.taskPanelHidden = true
	return m.restoreTaskPanelEditor()
}

func (m *UI) cancelTaskPanelOpen() {
	m.taskPanelOpenRequest++
	m.taskPanelOpenPending = false
}

func (m *UI) restoreTaskPanelEditor() tuiloop.Cmd {
	m.focus = uiFocusEditor
	m.updateLayoutAndSize()
	if m.activeInline != nil {
		m.activeInline.SetFocused(true)
		return nil
	}
	return m.textarea.Focus()
}

func (m *UI) handleTaskPanelMsg(msg tuiloop.Msg) tuiloop.Cmd {
	if m.taskPanel == nil {
		return nil
	}
	infoHeight := len(m.taskPanel.PanelInfoLines())
	defer func() {
		if m.taskPanelVisible() && len(m.taskPanel.PanelInfoLines()) != infoHeight {
			m.updateLayoutAndSize()
		}
	}()
	switch action := m.taskPanel.HandleMsg(msg).(type) {
	case dialog.ActionCmd:
		return wrapTaskPanelCmd(m.taskPanel, action.Cmd)
	case dialog.ActionClose:
		m.cancelTaskPanelOpen()
		m.taskPanel.ClosePanel()
		m.taskPanel = nil
		m.taskPanelHidden = false
		return m.restoreTaskPanelEditor()
	}
	return nil
}

func (m *UI) routeTaskPanelInput(msg tuiloop.Msg) (bool, tuiloop.Cmd) {
	if !m.taskPanelVisible() {
		return false, nil
	}
	var point image.Point
	switch event := msg.(type) {
	case tuiloop.PasteMsg:
		return true, m.handleTaskPanelMsg(msg)
	case tuiloop.MouseClickMsg:
		point = image.Pt(event.X, event.Y)
	case tuiloop.MouseReleaseMsg:
		point = image.Pt(event.X, event.Y)
	case tuiloop.MouseMotionMsg:
		point = image.Pt(event.X, event.Y)
	case tuiloop.MouseWheelMsg:
		point = image.Pt(event.X, event.Y)
	case common.CoalescedWheelMsg:
		point = image.Pt(event.Mouse.X, event.Mouse.Y)
	default:
		return false, nil
	}
	if m.taskPanel != nil && len(m.taskPanel.PanelInfoLines()) > 0 && point.In(m.layout.pills) {
		return true, nil
	}
	if point.In(m.layout.editor) {
		return true, m.handleTaskPanelMsg(msg)
	}
	return false, nil
}
