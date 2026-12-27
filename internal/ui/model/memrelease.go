package model

import (
	"runtime/debug"
	"time"

	"github.com/example-git/crux/foundation/tuiloop"
)

// memReleaseDelay is how long the chat must stay on one session before the
// memory the previous one held is returned, so flicking through sessions
// pays for one release rather than one per switch.
const memReleaseDelay = time.Second

// memReleaseIdleDelay is how long the agent must remain idle after a turn
// before returning freed heap to the OS, throttled by memReleaseCooldown.
const (
	memReleaseIdleDelay = 2 * time.Second
	memReleaseCooldown  = 60 * time.Second
)

// memReleaseMsg asks for the freed memory to be returned to the OS. seq
// matches the switch that scheduled it, so a later switch supersedes it.
type memReleaseMsg struct{ seq uint64 }

type memReleaseTickMsg struct {
	gen uint64
}

type memReleaseTracker struct {
	gen         uint64
	lastRelease time.Time
	cancel      chan struct{}
}

func (m *UI) cancelIdleMemRelease() {
	if m.memRelease.cancel != nil {
		close(m.memRelease.cancel)
		m.memRelease.cancel = nil
	}
}

// scheduleMemRelease returns freed memory to the OS once the chat settles
// after its items were replaced. The Go runtime keeps freed heap mapped
// for reuse, so without this a long session left behind stays in RSS.
func (m *UI) scheduleMemRelease() tuiloop.Cmd {
	m.memReleaseSeq++
	seq := m.memReleaseSeq
	return tuiloop.Tick(memReleaseDelay, func(time.Time) tuiloop.Msg {
		return memReleaseMsg{seq: seq}
	})
}

// releaseMemory runs the release off the update loop: it forces a full
// collection, which would hitch the UI if it ran in Update.
func (m *UI) releaseMemory(msg memReleaseMsg) tuiloop.Cmd {
	if msg.seq != m.memReleaseSeq {
		return nil
	}
	return m.runFreeOSMemory()
}

func (m *UI) scheduleIdleMemRelease() tuiloop.Cmd {
	if m.isAgentBusy() {
		return nil
	}
	m.cancelIdleMemRelease()
	m.memRelease.gen++
	gen := m.memRelease.gen
	cancelCh := make(chan struct{})
	m.memRelease.cancel = cancelCh
	return func() tuiloop.Msg {
		timer := time.NewTimer(memReleaseIdleDelay)
		defer timer.Stop()
		select {
		case <-timer.C:
			return memReleaseTickMsg{gen: gen}
		case <-cancelCh:
			return nil
		}
	}
}

func (m *UI) handleMemReleaseTick(msg memReleaseTickMsg) tuiloop.Cmd {
	if msg.gen != m.memRelease.gen || m.isAgentBusy() {
		return nil
	}
	if !m.memRelease.lastRelease.IsZero() && time.Since(m.memRelease.lastRelease) < memReleaseCooldown {
		return nil
	}
	m.memRelease.lastRelease = time.Now()
	return m.runFreeOSMemory()
}

func (m *UI) runFreeOSMemory() tuiloop.Cmd {
	release := m.freeOSMemory
	if release == nil {
		release = debug.FreeOSMemory
	}
	return func() tuiloop.Msg {
		release()
		return nil
	}
}
