package chat

import (
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestMarkdownToPlainText(t *testing.T) {
	t.Parallel()
	md := strings.Join([]string{
		"# Deploy Guide",
		"",
		"Run **`crux server setup`** with `--require-confirm` and check `snake_case_var`.",
		"See [docs](https://example.com/docs), <https://example.org>, and [local](#section).",
		"> Quoted *emphasis* and ~~removed~~ text plus a * b.",
		"",
		"```bash",
		"  echo '**literal** # not heading'",
		"```",
		"",
		"Heading Two",
		"-----------",
	}, "\n")

	want := strings.Join([]string{
		"Deploy Guide",
		"",
		"Run crux server setup with --require-confirm and check snake_case_var.",
		"See docs (https://example.com/docs), https://example.org, and local.",
		"Quoted emphasis and removed text plus a * b.",
		"",
		"  echo '**literal** # not heading'",
		"",
		"Heading Two",
	}, "\n")

	require.Equal(t, want, MarkdownToPlainText(md))
}

func TestFindSmartWordBoundaries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		line string
		col  int
		want string
	}{
		{line: "visit https://example.com/a/b?x=1&y=2, now", col: 12, want: "https://example.com/a/b?x=1&y=2"},
		{line: "open (/Users/example/crush/ui.go:42).", col: 15, want: "/Users/example/crush/ui.go:42"},
		{line: "pass --require-confirm flag", col: 10, want: "--require-confirm"},
		{line: "set options.tui.adaptive_theme=true", col: 10, want: "options.tui.adaptive_theme"},
		{line: "host 127.0.0.1:9443 ready", col: 8, want: "127.0.0.1:9443"},
	}
	for _, tc := range cases {
		s, e := FindSmartWordBoundaries(tc.line, tc.col)
		require.Equal(t, tc.want, tc.line[s:e], "line=%q col=%d", tc.line, tc.col)
	}
}

func TestExtractMarkdownSelectionUnwrapsSoftWrapAndStripsChrome(t *testing.T) {
	t.Parallel()
	st := styles.CharmtonePantera()
	raw := "## Summary\n\nThis is a very long sentence with `inline_code` and **bold** text that definitely wraps across multiple visual terminal lines when rendered narrow."
	rendered := strings.Join([]string{
		"## Summary",
		"",
		"This is a very long sentence with " + termstyle.NewStyle().Background(st.PanelBackground).Render(" inline_code ") + " and bold text",
		"that definitely wraps across multiple visual terminal lines",
		"when rendered narrow.",
	}, "\n")

	// Multi-line selection across the wrapped paragraph should unwrap to a single line!
	got, ok := extractMarkdownSelection(rendered, raw, st.PanelBackground, 70, 2, 0, 4, 70)
	require.True(t, ok)
	require.Equal(t, "This is a very long sentence with inline_code and bold text that definitely wraps across multiple visual terminal lines when rendered narrow.", got)

	// Heading hash stripped when selecting line 0.
	heading, ok := extractMarkdownSelection(rendered, raw, st.PanelBackground, 70, 0, 0, 0, 70)
	require.True(t, ok)
	require.Equal(t, "Summary", heading)

	// Triple-click logical span covers all 3 wrapped rows (2..4).
	lo, hi := markdownLogicalLineSpan(rendered, raw, st.PanelBackground, 70, 3)
	require.Equal(t, 2, lo)
	require.Equal(t, 4, hi)
}

func TestExtractMarkdownSelectionUnwrapsMidTokenURL(t *testing.T) {
	t.Parallel()
	st := styles.CharmtonePantera()
	longURL := "https://example.com/very/long/path/that/breaks/midtoken/without/spaces"
	rendered := "https://example.com/very/long/path/that/\nbreaks/midtoken/without/spaces"
	got, ok := extractMarkdownSelection(rendered, longURL, st.PanelBackground, 45, 0, 0, 1, 45)
	require.True(t, ok)
	require.Equal(t, longURL, got)
}

func TestExtractToolSelectionStripsGutterAndDiffPlus(t *testing.T) {
	t.Parallel()
	code := strings.Join([]string{
		" 1 fmt.Println(\"very long ",
		"   wrapped string literal\")",
		" 2 return nil",
		"▸ Full code",
	}, "\n")
	got, ok := extractToolOrShellSelection(code, "", 60, 0, 0, 3, 60)
	require.True(t, ok)
	require.Equal(t, "fmt.Println(\"very long wrapped string literal\")\nreturn nil", got)

	diff := strings.Join([]string{
		"+ lineOne()",
		"  contextLine()",
		"+ lineTwo()",
		"▸ Full diff",
	}, "\n")
	gotDiff, ok := extractToolOrShellSelection(diff, "", 60, 0, 0, 3, 60)
	require.True(t, ok)
	require.Equal(t, "lineOne()\ncontextLine()\nlineTwo()", gotDiff)

	// Mixed +/- diff preserves diff markers so removals remain unambiguous.
	mixedDiff := "- oldLine()\n+ newLine()"
	gotMixed, ok := extractToolOrShellSelection(mixedDiff, "", 60, 0, 0, 1, 60)
	require.True(t, ok)
	require.Equal(t, mixedDiff, gotMixed)
}
