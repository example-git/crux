package chat

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"
)

func TestWrapOSC8URLs(t *testing.T) {
	t.Parallel()

	// Fast bailout with no URLs returns identical string.
	plain := "no links here at all"
	require.Equal(t, plain, WrapOSC8URLs(plain))

	// Bare URL gets wrapped and trailing sentence punctuation stays outside.
	got := WrapOSC8URLs("See https://example.com/docs?a=1.")
	require.Contains(t, got, ansi.SetHyperlink("https://example.com/docs?a=1")+"https://example.com/docs?a=1"+ansi.ResetHyperlink()+".")

	// Balanced parens inside URL stay inside.
	wiki := WrapOSC8URLs("Ref: https://en.wikipedia.org/wiki/Go_(programming_language), cool")
	require.Contains(t, wiki, ansi.SetHyperlink("https://en.wikipedia.org/wiki/Go_(programming_language)")+"https://en.wikipedia.org/wiki/Go_(programming_language)"+ansi.ResetHyperlink()+",")

	// Already-linked OSC 8 span is not double-wrapped.
	already := ansi.SetHyperlink("https://example.com") + "https://example.com" + ansi.ResetHyperlink()
	require.Equal(t, already, WrapOSC8URLs(already))

	// ANSI styling codes do not corrupt URL boundaries.
	styled := "\x1b[34mhttps://example.org/foo\x1b[0m"
	require.Equal(t, "\x1b[34m"+ansi.SetHyperlink("https://example.org/foo")+"https://example.org/foo"+ansi.ResetHyperlink()+"\x1b[0m", WrapOSC8URLs(styled))
}

func TestWrapOSC8FilePath(t *testing.T) {
	t.Parallel()
	rel := WrapOSC8FilePath("internal/ui/model/ui.go", "internal/ui/model/ui.go")
	require.Equal(t, "internal/ui/model/ui.go", rel)

	abs := WrapOSC8FilePath("ui.go", "/Users/example/crush/internal/ui/model/ui.go")
	require.Equal(t, ansi.SetHyperlink("file:///Users/example/crush/internal/ui/model/ui.go")+"ui.go"+ansi.ResetHyperlink(), abs)
}
