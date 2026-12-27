package model

import (
	"time"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
)

const (
	maxFrameCacheEntries = 24
	frameCacheTTL        = 3 * time.Second
)

type frameCacheKey struct {
	mutationGen         uint64
	width               int
	height              int
	chatAnchorIdx       int
	chatAnchorLine      int
	chatSelected        int
	chatScrollbarVis    bool
	sidebarOffset       int
	sidebarScrollbarVis bool
}

type frameCacheEntry struct {
	key       frameCacheKey
	buf       termbuf.ScreenBuffer
	cursor    *tuiloop.Cursor
	timestamp time.Time
}

// frameCache memoizes full-screen ScreenBuffers across pure scroll/overscroll
// updates so back-and-forth trackpad scrolling skips m.Draw completely while
// any state mutation bumps mutationGen and invalidates stale frames.
type frameCache struct {
	entries []frameCacheEntry
}

func (c *frameCache) get(key frameCacheKey, dst *termbuf.ScreenBuffer) (*tuiloop.Cursor, bool) {
	if dst == nil || dst.RenderBuffer == nil {
		return nil, false
	}
	now := time.Now()
	for i := range c.entries {
		e := &c.entries[i]
		if e.key != key {
			continue
		}
		if now.Sub(e.timestamp) > frameCacheTTL {
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			return nil, false
		}
		if e.buf.RenderBuffer == nil || e.buf.Width() != dst.Width() || e.buf.Height() != dst.Height() {
			return nil, false
		}
		w, h := dst.Width(), dst.Height()
		for y := range h {
			copy(dst.Lines[y][:w], e.buf.Lines[y][:w])
		}
		e.timestamp = now
		// Move hit to front (MRU).
		if i > 0 {
			hit := *e
			copy(c.entries[1:i+1], c.entries[:i])
			c.entries[0] = hit
		}
		return cloneCursor(c.entries[0].cursor), true
	}
	return nil, false
}

func (c *frameCache) put(key frameCacheKey, src *termbuf.ScreenBuffer, cur *tuiloop.Cursor) {
	if src == nil || src.RenderBuffer == nil || src.Width() <= 0 || src.Height() <= 0 {
		return
	}
	w, h := src.Width(), src.Height()
	for i := range c.entries {
		if c.entries[i].key == key {
			if c.entries[i].buf.RenderBuffer == nil || c.entries[i].buf.Width() != w || c.entries[i].buf.Height() != h {
				c.entries[i].buf = termbuf.NewScreenBuffer(w, h)
			}
			for y := range h {
				copy(c.entries[i].buf.Lines[y][:w], src.Lines[y][:w])
			}
			c.entries[i].cursor = cloneCursor(cur)
			c.entries[i].timestamp = time.Now()
			if i > 0 {
				hit := c.entries[i]
				copy(c.entries[1:i+1], c.entries[:i])
				c.entries[0] = hit
			}
			return
		}
	}

	var buf termbuf.ScreenBuffer
	if len(c.entries) >= maxFrameCacheEntries {
		// Evict and reuse LRU entry's backing buffer when dimensions match.
		evicted := c.entries[len(c.entries)-1]
		c.entries = c.entries[:len(c.entries)-1]
		if evicted.buf.RenderBuffer != nil && evicted.buf.Width() == w && evicted.buf.Height() == h {
			buf = evicted.buf
		} else {
			buf = termbuf.NewScreenBuffer(w, h)
		}
	} else {
		buf = termbuf.NewScreenBuffer(w, h)
	}
	buf.Method = src.Method
	for y := range h {
		copy(buf.Lines[y][:w], src.Lines[y][:w])
	}
	entry := frameCacheEntry{
		key:       key,
		buf:       buf,
		cursor:    cloneCursor(cur),
		timestamp: time.Now(),
	}
	c.entries = append(c.entries, frameCacheEntry{})
	copy(c.entries[1:], c.entries[:len(c.entries)-1])
	c.entries[0] = entry
}

func cloneCursor(cur *tuiloop.Cursor) *tuiloop.Cursor {
	if cur == nil {
		return nil
	}
	cp := *cur
	return &cp
}
