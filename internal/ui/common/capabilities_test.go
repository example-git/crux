package common

import (
	"testing"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/stretchr/testify/require"
)

func TestSupportsKittyUnicodePlaceholders(t *testing.T) {
	t.Parallel()

	t.Run("ghostty with OK response", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tuiloop.TerminalVersionMsg{Name: "ghostty 1.4.1"})
		caps.Update(termbuf.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.True(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("kitty via TERM with OK response", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tuiloop.EnvMsg{"TERM=xterm-kitty"})
		caps.Update(termbuf.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.True(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("ghostty via env inside tmux", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tuiloop.EnvMsg{"TERM=tmux-256color", "GHOSTTY_RESOURCES_DIR=/Applications/Ghostty.app/Contents/Resources/ghostty"})
		caps.Update(termbuf.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("error response does not enable kitty graphics", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tuiloop.TerminalVersionMsg{Name: "ghostty 1.4.1"})
		caps.Update(termbuf.KittyGraphicsEvent{Payload: []byte("EINVAL:unsupported")})
		require.False(t, caps.SupportsKittyGraphics())
		require.False(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("iterm2 falls back even if kitty graphics is true", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tuiloop.EnvMsg{"TERM_PROGRAM=iTerm.app"})
		caps.Update(tuiloop.TerminalVersionMsg{Name: "iTerm2 3.5.10"})
		caps.Update(termbuf.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.False(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("wezterm falls back even if kitty graphics is true", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tuiloop.TerminalVersionMsg{Name: "WezTerm 20240203"})
		caps.Update(termbuf.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.False(t, caps.SupportsKittyUnicodePlaceholders())
	})
}

func TestSupportsProgressBarAndPointerShapes(t *testing.T) {
	t.Parallel()
	require.True(t, SupportsProgressBar(termbuf.Environ{"TERM_PROGRAM=WezTerm"}, ""))
	require.True(t, SupportsProgressBar(termbuf.Environ{"TERM=xterm-kitty"}, ""))
	require.True(t, SupportsProgressBar(termbuf.Environ{"TERM=foot"}, ""))
	require.True(t, SupportsProgressBar(termbuf.Environ{"VTE_VERSION=7600"}, ""))
	require.True(t, SupportsProgressBar(termbuf.Environ{"WT_SESSION=abc"}, ""))
	require.False(t, SupportsProgressBar(termbuf.Environ{"TERM=xterm-256color"}, ""))
	require.False(t, SupportsProgressBar(termbuf.Environ{"VTE_VERSION=7400"}, ""))

	var emptyCaps Capabilities
	require.False(t, emptyCaps.SupportsPointerShapes())

	var ghosttyCaps Capabilities
	ghosttyCaps.Update(tuiloop.EnvMsg{"TERM=xterm-ghostty"})
	require.True(t, ghosttyCaps.SupportsPointerShapes())

	var dumbCaps Capabilities
	dumbCaps.Update(tuiloop.EnvMsg{"TERM=dumb"})
	require.False(t, dumbCaps.SupportsPointerShapes())
}
