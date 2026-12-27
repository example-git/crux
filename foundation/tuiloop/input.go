package tuiloop

import (
	"github.com/example-git/crux/foundation/termbuf"
)

func (p *Program) forwardInput(events <-chan termbuf.Event) {
	pending := make([]Msg, 0, 256)
	for events != nil || len(pending) > 0 {
		input := events
		if len(pending) == cap(pending) {
			input = nil
		}
		var output chan Msg
		var next Msg
		if len(pending) > 0 {
			output, next = p.msgs, pending[0]
		}
		select {
		case <-p.ctx.Done():
			return
		case event, ok := <-input:
			if !ok {
				events = nil
				continue
			}
			msg := p.translateInputEvent(event)
			if len(pending) > 0 {
				last := len(pending) - 1
				if merged, ok := p.inputCoalescer(pending[last], msg); ok {
					pending[last] = merged
					continue
				}
			}
			pending = append(pending, msg)
		case output <- next:
			copy(pending, pending[1:])
			pending[len(pending)-1] = nil
			pending = pending[:len(pending)-1]
		}
	}
}

// translateInputEvent translates an input event into a Bubble Tea Msg.
func (p *Program) translateInputEvent(e termbuf.Event) Msg {
	switch e := e.(type) {
	case termbuf.ClipboardEvent:
		return ClipboardMsg(e)
	case termbuf.ForegroundColorEvent:
		return ForegroundColorMsg(e)
	case termbuf.BackgroundColorEvent:
		return BackgroundColorMsg(e)
	case termbuf.CursorColorEvent:
		return CursorColorMsg(e)
	case termbuf.CursorPositionEvent:
		return CursorPositionMsg(e)
	case termbuf.FocusEvent:
		return FocusMsg(e)
	case termbuf.BlurEvent:
		return BlurMsg(e)
	case termbuf.KeyPressEvent:
		return KeyPressMsg(e)
	case termbuf.KeyReleaseEvent:
		return KeyReleaseMsg(e)
	case termbuf.MouseClickEvent:
		return MouseClickMsg(e)
	case termbuf.MouseMotionEvent:
		return MouseMotionMsg(e)
	case termbuf.MouseReleaseEvent:
		return MouseReleaseMsg(e)
	case termbuf.MouseWheelEvent:
		return MouseWheelMsg(e)
	case termbuf.PasteEvent:
		return PasteMsg(e)
	case termbuf.PasteStartEvent:
		return PasteStartMsg(e)
	case termbuf.PasteEndEvent:
		return PasteEndMsg(e)
	case termbuf.WindowSizeEvent:
		return WindowSizeMsg(e)
	case termbuf.CapabilityEvent:
		return CapabilityMsg(e)
	case termbuf.TerminalVersionEvent:
		return TerminalVersionMsg(e)
	case termbuf.KeyboardEnhancementsEvent:
		return KeyboardEnhancementsMsg(e)
	case termbuf.ModeReportEvent:
		return ModeReportMsg(e)
	case termbuf.DarkColorSchemeEvent:
		return DarkColorSchemeMsg(e)
	case termbuf.LightColorSchemeEvent:
		return LightColorSchemeMsg(e)
	}
	return e
}
