package notification

import (
	"log/slog"

	"github.com/example-git/crux/foundation/tuiloop"
)

// BellBackend sends notifications by triggering the terminal bell. This is the
// most basic notification mechanism and works in virtually all terminals, but
// provides no visual message — just an audible or visual alert depending on
// terminal configuration.
type BellBackend struct{}

// NewBellBackend creates a new bell notification backend.
func NewBellBackend() *BellBackend {
	return &BellBackend{}
}

// Send returns a [tuiloop.Cmd] that triggers the terminal bell character (\x07).
// The terminal will emit an audible beep or visual flash based on user
// configuration. No message text is displayed.
func (b *BellBackend) Send(n Notification) tuiloop.Cmd {
	slog.Debug("Sending bell notification", "title", n.Title, "message", n.Message)

	return tuiloop.Raw("\x07")
}
