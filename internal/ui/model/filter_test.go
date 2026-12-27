package model

import (
	"testing"

	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/stretchr/testify/require"
)

func wheelUp() tuiloop.MouseWheelMsg {
	return tuiloop.MouseWheelMsg(tuiloop.Mouse{Button: tuiloop.MouseWheelUp})
}

func wheelDown() tuiloop.MouseWheelMsg {
	return tuiloop.MouseWheelMsg(tuiloop.Mouse{Button: tuiloop.MouseWheelDown})
}

func TestFilterSingleWheel(t *testing.T) {
	t.Parallel()
	msg := NewFilter().Filter(nil, wheelDown())
	require.Equal(t, common.CoalescedWheelMsg{Mouse: wheelDown().Mouse(), DeltaY: 1}, msg)
}

func TestFilterCoalescesPendingWheelDistance(t *testing.T) {
	t.Parallel()
	filter := NewFilter()
	var pending tuiloop.Msg = wheelDown()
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
	for _, next := range []tuiloop.Msg{
		wheelUp(),
		tuiloop.MouseWheelMsg{Button: tuiloop.MouseWheelDown, X: 1},
		tuiloop.MouseWheelMsg{Button: tuiloop.MouseWheelDown, Mod: tuiloop.ModShift},
		tuiloop.KeyPressMsg{Code: 'a'},
		tuiloop.MouseClickMsg{Button: tuiloop.MouseLeft},
		tuiloop.MouseReleaseMsg{Button: tuiloop.MouseLeft},
	} {
		_, merged := filter.Coalesce(wheelDown(), next)
		require.False(t, merged)
	}
}

func TestFilterCoalescesLatestMotion(t *testing.T) {
	t.Parallel()
	filter := NewFilter()
	for _, button := range []tuiloop.MouseButton{tuiloop.MouseNone, tuiloop.MouseLeft} {
		previous := tuiloop.MouseMotionMsg{X: 80, Y: 10, Button: button}
		next := tuiloop.MouseMotionMsg{X: 15, Y: 10, Button: button}
		merged, ok := filter.Coalesce(previous, next)
		require.True(t, ok)
		require.Equal(t, next, merged)
		require.Equal(t, next, filter.Filter(nil, next))
	}
}

func TestFilterNonMouseMessagesPassThrough(t *testing.T) {
	t.Parallel()
	msg := tuiloop.KeyPressMsg{Code: 'a'}
	require.Equal(t, msg, NewFilter().Filter(nil, msg))
}
