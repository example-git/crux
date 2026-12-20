package model

import (
	"testing"

	tea "github.com/example-git/crux/foundation/bubbletea"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/stretchr/testify/require"
)

func wheelUp() tea.MouseWheelMsg {
	return tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelUp})
}

func wheelDown() tea.MouseWheelMsg {
	return tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelDown})
}

func TestFilterSingleWheel(t *testing.T) {
	t.Parallel()
	msg := NewFilter().Filter(nil, wheelDown())
	require.Equal(t, common.CoalescedWheelMsg{Mouse: wheelDown().Mouse(), DeltaY: 1}, msg)
}

func TestFilterCoalescesPendingWheelDistance(t *testing.T) {
	t.Parallel()
	filter := NewFilter()
	var pending tea.Msg = wheelDown()
	for range 1000 {
		merged, ok := filter.Coalesce(pending, wheelDown())
		require.True(t, ok)
		pending = merged
	}
	require.Equal(t, float64(1001), pending.(common.CoalescedWheelMsg).DeltaY)
	require.Equal(t, pending, filter.Filter(nil, pending))
}

func TestFilterPreservesInputBoundaries(t *testing.T) {
	t.Parallel()
	filter := NewFilter()
	for _, next := range []tea.Msg{
		wheelUp(),
		tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 1},
		tea.MouseWheelMsg{Button: tea.MouseWheelDown, Mod: tea.ModShift},
		tea.KeyPressMsg{Code: 'a'},
		tea.MouseClickMsg{Button: tea.MouseLeft},
		tea.MouseReleaseMsg{Button: tea.MouseLeft},
	} {
		_, merged := filter.Coalesce(wheelDown(), next)
		require.False(t, merged)
	}
}

func TestFilterCoalescesLatestMotion(t *testing.T) {
	t.Parallel()
	filter := NewFilter()
	for _, button := range []tea.MouseButton{tea.MouseNone, tea.MouseLeft} {
		previous := tea.MouseMotionMsg{X: 80, Y: 10, Button: button}
		next := tea.MouseMotionMsg{X: 15, Y: 10, Button: button}
		merged, ok := filter.Coalesce(previous, next)
		require.True(t, ok)
		require.Equal(t, next, merged)
		require.Equal(t, next, filter.Filter(nil, next))
	}
}

func TestFilterNonMouseMessagesPassThrough(t *testing.T) {
	t.Parallel()
	msg := tea.KeyPressMsg{Code: 'a'}
	require.Equal(t, msg, NewFilter().Filter(nil, msg))
}
