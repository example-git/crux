package list

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type budgetItem struct {
	Versioned
	text, cached string
	renders      int
}

func (i *budgetItem) Render(int) string {
	i.renders++
	i.cached = i.text
	return i.cached
}

func (i *budgetItem) Finished() bool        { return true }
func (i *budgetItem) RenderCacheBytes() int { return len(i.cached) }
func (i *budgetItem) ReleaseRenderCache()   { i.cached = "" }

func TestRenderBudgetKeepsHeightsAndRehydratesVisibleItems(t *testing.T) {
	first := &budgetItem{text: "one\ntwo"}
	last := &budgetItem{text: strings.Repeat("z", 128)}
	l := NewList(first, last)
	l.SetSize(160, 2)
	l.SetRenderBudget(64)
	l.Prewarm(0, 2)
	require.Empty(t, first.cached)
	require.Nil(t, l.cache[first].lines)
	require.Equal(t, 3, l.TotalHeight())
	require.Equal(t, 1, first.renders)
	require.Equal(t, "one\ntwo", l.Render())
	require.Equal(t, 2, first.renders)
	require.Empty(t, last.cached)
	require.LessOrEqual(t, l.budget.used, l.budget.limit)
	l.Prewarm(0, 2)
	require.Equal(t, 1, last.renders)
	first.text = "changed"
	first.Bump()
	require.Equal(t, "changed\n"+last.text, l.Render())
	require.Equal(t, 2, l.TotalHeight())
}

func TestRenderBudgetReleasesRawOnlyItemsAndRemovedReferences(t *testing.T) {
	a, b := &budgetItem{cached: "abc"}, &budgetItem{cached: "def"}
	l := NewList(a, b)
	l.SetRenderBudget(4)
	l.TrackRender(a)
	l.TrackRender(b)
	require.Empty(t, a.cached)
	require.Equal(t, 3, l.budget.used)
	l.RemoveItem(1)
	require.Zero(t, l.budget.used)
	require.Nil(t, l.items[:2][1])
	a.cached = "abc"
	l.TrackRender(a)
	l.SetItems()
	require.Empty(t, l.budget.entries)
	require.Zero(t, l.budget.order.Len())
}
