package common

import (
	"testing"

	tea "github.com/example-git/crux/foundation/bubbletea"
	uv "github.com/example-git/crux/foundation/ultraviolet"
	"github.com/stretchr/testify/require"
)

func TestSupportsKittyUnicodePlaceholders(t *testing.T) {
	t.Parallel()

	t.Run("ghostty with OK response", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tea.TerminalVersionMsg{Name: "ghostty 1.4.1"})
		caps.Update(uv.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.True(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("kitty via TERM with OK response", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tea.EnvMsg{"TERM=xterm-kitty"})
		caps.Update(uv.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.True(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("ghostty via env inside tmux", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tea.EnvMsg{"TERM=tmux-256color", "GHOSTTY_RESOURCES_DIR=/Applications/Ghostty.app/Contents/Resources/ghostty"})
		caps.Update(uv.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("error response does not enable kitty graphics", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tea.TerminalVersionMsg{Name: "ghostty 1.4.1"})
		caps.Update(uv.KittyGraphicsEvent{Payload: []byte("EINVAL:unsupported")})
		require.False(t, caps.SupportsKittyGraphics())
		require.False(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("iterm2 falls back even if kitty graphics is true", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tea.EnvMsg{"TERM_PROGRAM=iTerm.app"})
		caps.Update(tea.TerminalVersionMsg{Name: "iTerm2 3.5.10"})
		caps.Update(uv.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.False(t, caps.SupportsKittyUnicodePlaceholders())
	})

	t.Run("wezterm falls back even if kitty graphics is true", func(t *testing.T) {
		t.Parallel()
		var caps Capabilities
		caps.Update(tea.TerminalVersionMsg{Name: "WezTerm 20240203"})
		caps.Update(uv.KittyGraphicsEvent{Payload: []byte("OK")})
		require.True(t, caps.SupportsKittyGraphics())
		require.False(t, caps.SupportsKittyUnicodePlaceholders())
	})
}
