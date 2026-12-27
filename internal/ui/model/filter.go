package model

import (
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/common"
)

type Filter struct{}

func NewFilter() *Filter {
	return &Filter{}
}

func (f *Filter) Filter(_ tuiloop.Model, msg tuiloop.Msg) tuiloop.Msg {
	if wheel, ok := msg.(tuiloop.MouseWheelMsg); ok {
		dx, dy := wheelDeltas(wheel.Mouse())
		return common.CoalescedWheelMsg{Mouse: wheel.Mouse(), DeltaX: dx, DeltaY: dy}
	}
	return msg
}

func (f *Filter) Coalesce(previous, next tuiloop.Msg) (tuiloop.Msg, bool) {
	if motion, ok := next.(tuiloop.MouseMotionMsg); ok {
		prior, ok := previous.(tuiloop.MouseMotionMsg)
		if ok && prior.Button == motion.Button && prior.Mod == motion.Mod {
			return motion, true
		}
		return nil, false
	}
	wheel, ok := next.(tuiloop.MouseWheelMsg)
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

func wheelDeltas(mouse tuiloop.Mouse) (float64, float64) {
	switch mouse.Button {
	case tuiloop.MouseWheelUp:
		return 0, -1
	case tuiloop.MouseWheelDown:
		return 0, 1
	case tuiloop.MouseWheelLeft:
		return -1, 0
	case tuiloop.MouseWheelRight:
		return 1, 0
	default:
		return 0, 0
	}
}
