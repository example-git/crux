package tea

import (
	uv "github.com/example-git/crux/foundation/ultraviolet"
)

func (p *Program) forwardInput(events <-chan uv.Event) {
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
func (p *Program) translateInputEvent(e uv.Event) Msg {
	switch e := e.(type) {
	case uv.ClipboardEvent:
		return ClipboardMsg(e)
	case uv.ForegroundColorEvent:
		return ForegroundColorMsg(e)
	case uv.BackgroundColorEvent:
		return BackgroundColorMsg(e)
	case uv.CursorColorEvent:
		return CursorColorMsg(e)
	case uv.CursorPositionEvent:
		return CursorPositionMsg(e)
	case uv.FocusEvent:
		return FocusMsg(e)
	case uv.BlurEvent:
		return BlurMsg(e)
	case uv.KeyPressEvent:
		return KeyPressMsg(e)
	case uv.KeyReleaseEvent:
		return KeyReleaseMsg(e)
	case uv.MouseClickEvent:
		return MouseClickMsg(e)
	case uv.MouseMotionEvent:
		return MouseMotionMsg(e)
	case uv.MouseReleaseEvent:
		return MouseReleaseMsg(e)
	case uv.MouseWheelEvent:
		return MouseWheelMsg(e)
	case uv.PasteEvent:
		return PasteMsg(e)
	case uv.PasteStartEvent:
		return PasteStartMsg(e)
	case uv.PasteEndEvent:
		return PasteEndMsg(e)
	case uv.WindowSizeEvent:
		return WindowSizeMsg(e)
	case uv.CapabilityEvent:
		return CapabilityMsg(e)
	case uv.TerminalVersionEvent:
		return TerminalVersionMsg(e)
	case uv.KeyboardEnhancementsEvent:
		return KeyboardEnhancementsMsg(e)
	case uv.ModeReportEvent:
		return ModeReportMsg(e)
	case uv.DarkColorSchemeEvent:
		return DarkColorSchemeMsg(e)
	case uv.LightColorSchemeEvent:
		return LightColorSchemeMsg(e)
	}
	return e
}
