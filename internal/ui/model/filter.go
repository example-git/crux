package model

import (
	tea "github.com/example-git/crux/foundation/bubbletea"
	"github.com/example-git/crux/internal/ui/common"
)

type Filter struct{}

func NewFilter() *Filter {
	return &Filter{}
}

func (f *Filter) Filter(_ tea.Model, msg tea.Msg) tea.Msg {
	if wheel, ok := msg.(tea.MouseWheelMsg); ok {
		dx, dy := wheelDeltas(wheel.Mouse())
		return common.CoalescedWheelMsg{Mouse: wheel.Mouse(), DeltaX: dx, DeltaY: dy}
	}
	return msg
}

func (f *Filter) Coalesce(previous, next tea.Msg) (tea.Msg, bool) {
	if motion, ok := next.(tea.MouseMotionMsg); ok {
		prior, ok := previous.(tea.MouseMotionMsg)
		if ok && prior.Button == motion.Button && prior.Mod == motion.Mod {
			return motion, true
		}
		return nil, false
	}
	wheel, ok := next.(tea.MouseWheelMsg)
	if !ok {
		return nil, false
	}
	prior, ok := f.Filter(nil, previous).(common.CoalescedWheelMsg)
	if !ok || prior.Mouse != wheel.Mouse() {
		return nil, false
	}
	dx, dy := wheelDeltas(wheel.Mouse())
	prior.DeltaX += dx
	prior.DeltaY += dy
	return prior, true
}

func wheelDeltas(mouse tea.Mouse) (float64, float64) {
	switch mouse.Button {
	case tea.MouseWheelUp:
		return 0, -1
	case tea.MouseWheelDown:
		return 0, 1
	case tea.MouseWheelLeft:
		return -1, 0
	case tea.MouseWheelRight:
		return 1, 0
	default:
		return 0, 0
	}
}
