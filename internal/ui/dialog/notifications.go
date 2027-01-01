package dialog

import "github.com/example-git/crux/internal/ui/notification"

const NotificationsID = "notifications"

const (
	notificationRow  = 12
	searchToolsRow   = notificationRow + 1
	subagentLimitRow = searchToolsRow + 1
	resetConfigRow   = subagentLimitRow + 1
	generalRowCount  = resetConfigRow + 1
)

type notificationStyle struct {
	id, title, description string
}

var notificationStyles = []notificationStyle{
	{"auto", "Auto", "Automatically select the best backend for this terminal."},
	{"native", "Native", "Use system notifications."},
	{"osc", "OSC", "Use terminal OSC escape sequences."},
	{"bell", "Bell", "Ring the terminal bell."},
	{"disabled", "Disabled", "Turn off notifications."},
}

func notificationIndex(id string) int {
	for i, style := range notificationStyles {
		if style.id == id {
			return i
		}
	}
	return 0
}

func (s *Settings) FocusNotifications() {
	s.tab, s.genCursor = SettingsTabGeneral, notificationRow
	s.nav.sidebar = false
}

func (s *Settings) cycleNotifications() Action {
	next := (s.notificationIndex + 1) % len(notificationStyles)
	if notificationStyles[next].id == "native" && !notification.NativeSupported {
		next++
	}
	style := notificationStyles[next]
	if s.saveGlobalField("options.notifications", style.id) != nil {
		return nil
	}
	s.notificationIndex = next
	return ActionSelectNotificationStyle{Style: style.id}
}
