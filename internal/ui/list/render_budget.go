package list

import (
	"container/list"
	"strconv"
)

// RenderCache accounts for derived content held outside the list itself.
// Releasing it must not change the item's state, version or dimensions.
type RenderCache interface {
	RenderCacheBytes() int
	ReleaseRenderCache()
}

type renderBudget struct {
	limit, used int
	order       list.List
	entries     map[Item]*list.Element
}

type renderWeight struct {
	item Item
	size int
}

// SetRenderBudget enables byte-based eviction before the first render.
func (l *List) SetRenderBudget(bytes int) {
	l.budget = &renderBudget{limit: bytes, entries: make(map[Item]*list.Element)}
}

func (b *renderBudget) forget(item Item) {
	if b == nil {
		return
	}
	if e := b.entries[item]; e != nil {
		b.used -= b.order.Remove(e).(*renderWeight).size
		delete(b.entries, item)
	}
}

// TrackRender also covers raw renders requested by search and selection.
func (l *List) TrackRender(item Item) {
	b := l.budget
	if b == nil {
		return
	}
	size := 0
	if entry := l.cache[item]; entry != nil {
		size = len(entry.content) + cap(entry.lines)*2*(strconv.IntSize/8)
	}
	if cache, ok := item.(RenderCache); ok {
		size += cache.RenderCacheBytes()
	}
	if size == 0 {
		b.forget(item)
		return
	}
	if e := b.entries[item]; e != nil {
		weight := e.Value.(*renderWeight)
		b.used -= weight.size
		weight.size = size
		b.order.MoveToFront(e)
	} else {
		b.entries[item] = b.order.PushFront(&renderWeight{item, size})
	}
	b.used += size
	// Keep the current item even when it alone exceeds the budget. Its
	// caller still needs the lines, and scrolling within it should be cheap.
	for b.used > b.limit && b.order.Len() > 1 {
		old := b.order.Back().Value.(*renderWeight).item
		b.forget(old)
		if entry := l.cache[old]; entry != nil {
			entry.content, entry.lines = "", nil
		}
		if cache, ok := old.(RenderCache); ok {
			cache.ReleaseRenderCache()
		}
	}
}
