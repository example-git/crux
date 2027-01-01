package model

import (
	"strings"
	"time"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/example-git/crux/internal/ui/util"
)

// DefaultStatusTTL is the default time-to-live for status messages.
const DefaultStatusTTL = 5 * time.Second

// Status is the status bar and help model.
type Status struct {
	com      *common.Common
	hideHelp bool
	help     help.Model
	helpKm   help.KeyMap
	msg      util.InfoMsg
	// onProblem receives every error and warning shown in the status
	// line, regardless of which caller set it, so the full text can be
	// retained for the Recent Errors dialog.
	onProblem           func(util.InfoMsg)
	shortHelpCacheWidth int
	shortHelpCacheKey   string
	shortHelpCacheView  string
}

// NewStatus creates a new status bar and help model.
func NewStatus(com *common.Common, km help.KeyMap) *Status {
	s := new(Status)
	s.com = com
	s.help = help.New()
	s.help.Styles = com.Styles.Help
	s.helpKm = km
	return s
}

// SetProblemHandler registers the observer invoked for every error or
// warning message set on the status line.
func (s *Status) SetProblemHandler(fn func(util.InfoMsg)) {
	s.onProblem = fn
}

// SetInfoMsg sets the status info message.
func (s *Status) SetInfoMsg(msg util.InfoMsg) {
	s.msg = msg
	if s.onProblem != nil && (msg.Type == util.InfoTypeError || msg.Type == util.InfoTypeWarn) && msg.Msg != "" {
		s.onProblem(msg)
	}
}

// ClearInfoMsg clears the status info message.
func (s *Status) ClearInfoMsg() {
	s.msg = util.InfoMsg{}
}

// SetWidth sets the width of the status bar and help view.
func (s *Status) SetWidth(width int) {
	helpStyle := s.com.Styles.Status.Help
	horizontalPadding := helpStyle.GetPaddingLeft() + helpStyle.GetPaddingRight()
	s.help.SetWidth(width - horizontalPadding)
}

// ShowingAll returns whether the full help view is shown.
func (s *Status) ShowingAll() bool {
	return s.help.ShowAll
}

// ToggleHelp toggles the full help view.
func (s *Status) ToggleHelp() {
	s.help.ShowAll = !s.help.ShowAll
}

// SetHideHelp sets whether the app is on the onboarding flow.
func (s *Status) SetHideHelp(hideHelp bool) {
	s.hideHelp = hideHelp
}

// Draw draws the status bar onto the screen.
func (s *Status) Draw(scr termbuf.Screen, area termbuf.Rectangle) {
	if !s.hideHelp && s.helpKm != nil {
		visible := area.Intersect(scr.Bounds())
		style := s.com.Styles.Status.Help
		width := max(0, visible.Dx()-style.GetHorizontalFrameSize())
		s.help.SetWidth(width)
		view := s.help.View(s.helpKm)
		if !s.help.ShowAll {
			view = s.renderShortHelp(width)
		}
		helpView := style.Render(view)
		termbuf.NewStyledString(helpView).Draw(scr, visible)
	}

	visibleArea := area.Intersect(scr.Bounds())
	info := s.renderInfo(visibleArea.Dx())
	if info == "" {
		return
	}
	termbuf.NewStyledString(info).Draw(scr, visibleArea)
}

func (s *Status) renderShortHelp(width int) string {
	if width <= 0 || s.helpKm == nil {
		return ""
	}
	shortBindings := s.helpKm.ShortHelp()
	fullGroups := s.helpKm.FullHelp()
	cacheKey := shortHelpBindingsKey(shortBindings, fullGroups)
	if width == s.shortHelpCacheWidth && cacheKey == s.shortHelpCacheKey {
		return s.shortHelpCacheView
	}
	bindings := shortBindings
	if ansi.StringWidth(dialog.ShortHelpLine(&s.help, bindings, 1<<20)) > width {
		ordered := make([]key.Binding, 0, len(bindings))
		for priority := 0; priority < 4; priority++ {
			for _, binding := range bindings {
				rank := 3
				switch binding.Help().Desc {
				case "commands":
					rank = 1
				case "help", "more":
					rank = 2
				}
				for _, name := range binding.Keys() {
					if name == "esc" || name == "ctrl+b" {
						rank = 0
					}
				}
				if rank == priority {
					ordered = append(ordered, binding)
				}
			}
		}
		bindings = ordered
	}
	bindings = append([]key.Binding(nil), bindings...)
	for _, group := range fullGroups {
		bindings = append(bindings, group...)
	}
	seen := make(map[string]bool)
	unique := make([]key.Binding, 0, len(bindings))
	for _, binding := range bindings {
		identity := strings.Join(binding.Keys(), "\x00")
		if binding.Enabled() && !seen[identity] {
			seen[identity] = true
			unique = append(unique, binding)
		}
	}
	budget := width
	tail := " " + s.help.Styles.Ellipsis.Inline(true).Render("…")
	if ansi.StringWidth(dialog.ShortHelpLine(&s.help, unique, 1<<20)) > width {
		budget = max(0, width-ansi.StringWidth(tail))
	}
	selected := make([]key.Binding, 0, len(unique))
	omitted := false
	for _, binding := range unique {
		candidate := append(selected, binding)
		if ansi.StringWidth(dialog.ShortHelpLine(&s.help, candidate, 1<<20)) > budget {
			omitted = true
			continue
		}
		selected = candidate
	}
	view := dialog.ShortHelpLine(&s.help, selected, width)
	if omitted {
		if ansi.StringWidth(view)+ansi.StringWidth(tail) <= width {
			view += tail
		}
	}
	s.shortHelpCacheWidth = width
	s.shortHelpCacheKey = cacheKey
	s.shortHelpCacheView = view
	return view
}

func shortHelpBindingsKey(short []key.Binding, full [][]key.Binding) string {
	var b strings.Builder
	writeBinding := func(binding key.Binding) {
		if binding.Enabled() {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		h := binding.Help()
		b.WriteString(h.Key)
		b.WriteByte('\x1f')
		b.WriteString(h.Desc)
		b.WriteByte('\x1e')
	}
	for _, binding := range short {
		writeBinding(binding)
	}
	b.WriteByte('\x1d')
	for _, group := range full {
		for _, binding := range group {
			writeBinding(binding)
		}
	}
	return b.String()
}

func (s *Status) renderInfo(width int) string {
	if width <= 0 || s.msg.IsEmpty() {
		return ""
	}

	var indicatorStyle termstyle.Style
	var messageStyle termstyle.Style
	switch s.msg.Type {
	case util.InfoTypeError:
		indicatorStyle = s.com.Styles.Status.ErrorIndicator
		messageStyle = s.com.Styles.Status.ErrorMessage
	case util.InfoTypeWarn:
		indicatorStyle = s.com.Styles.Status.WarnIndicator
		messageStyle = s.com.Styles.Status.WarnMessage
	case util.InfoTypeUpdate:
		indicatorStyle = s.com.Styles.Status.UpdateIndicator
		messageStyle = s.com.Styles.Status.UpdateMessage
	case util.InfoTypeInfo:
		indicatorStyle = s.com.Styles.Status.InfoIndicator
		messageStyle = s.com.Styles.Status.InfoMessage
	case util.InfoTypeSuccess:
		indicatorStyle = s.com.Styles.Status.SuccessIndicator
		messageStyle = s.com.Styles.Status.SuccessMessage
	}

	indicator := indicatorStyle.String()
	indicatorWidth := termstyle.Width(indicator)
	if indicatorWidth >= width {
		return ansi.Truncate(indicator, width, "")
	}

	remaining := width - indicatorWidth
	messageFrame := messageStyle.GetHorizontalFrameSize()
	if remaining <= messageFrame {
		return indicator
	}

	messageWidth := remaining - messageFrame
	message := strings.ReplaceAll(s.msg.Msg, "\n", " ")
	if s.msg.Type == util.InfoTypeError {
		const hint = " · /errors for full text"
		if hintWidth := termstyle.Width(hint); messageWidth > hintWidth*3 {
			message = ansi.Truncate(message, messageWidth-hintWidth, "…") + hint
		}
	}
	message = ansi.Truncate(message, messageWidth, "…")
	if message == "" {
		return indicator
	}
	if width := termstyle.Width(message); width < messageWidth {
		message += strings.Repeat(" ", messageWidth-width)
	}
	return indicator + messageStyle.Render(message)
}

// clearInfoMsgCmd returns a command that clears the info message after the
// given TTL.
func clearInfoMsgCmd(ttl time.Duration) tuiloop.Cmd {
	return tuiloop.Tick(ttl, func(time.Time) tuiloop.Msg {
		return util.ClearStatusMsg{}
	})
}
