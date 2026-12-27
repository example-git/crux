package notification

import "github.com/example-git/crux/foundation/tuiloop"

// NoopBackend is a no-op notification backend that does nothing.
// This is the default backend used when notifications are not supported.
type NoopBackend struct{}

// Send does nothing and returns nil.
func (NoopBackend) Send(_ Notification) tuiloop.Cmd {
	return nil
}
