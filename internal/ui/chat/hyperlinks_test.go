package chat

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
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

	// file:// URLs are wrapped identically to http(s), with trailing punctuation outside.
	for _, uri := range []string{
		"file:///Users/example/crush/main.go",
		"file:///Users/example/crush/main.go#L42",
		"file:///Users/example/crush/main.go#L42-L58",
		"file:///Users/example/crush/main.go:42",
	} {
		wrapped := WrapOSC8URLs("Open " + uri + ".")
		require.Equal(t, "Open "+ansi.SetHyperlink(uri)+uri+ansi.ResetHyperlink()+".", wrapped)
	}

	// Bare schemes without a path are ignored.
	require.Equal(t, "file://", WrapOSC8URLs("file://"))
	require.Equal(t, "file:///", WrapOSC8URLs("file:///"))

	// Already-wrapped WrapOSC8FilePath output is not double-wrapped.
	existing := WrapOSC8FilePath("main.go", filepath.Join(t.TempDir(), "main.go"))
	require.Equal(t, existing, WrapOSC8URLs(existing))
}

func TestWrapOSC8FilePath(t *testing.T) {
	t.Parallel()
	rel := WrapOSC8FilePath("internal/ui/model/ui.go", "internal/ui/model/ui.go")
	require.Equal(t, "internal/ui/model/ui.go", rel)

	absPath := filepath.Join(t.TempDir(), "internal", "ui", "model", "ui.go")
	slashPath := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	wantURI := (&url.URL{Scheme: "file", Path: slashPath}).String()
	abs := WrapOSC8FilePath("ui.go", absPath)
	require.Contains(t, wantURI, "file:///")
	require.Equal(t, ansi.SetHyperlink(wantURI)+"ui.go"+ansi.ResetHyperlink(), abs)
}

func TestParseFileLinkTarget(t *testing.T) {
	t.Parallel()

	wd := t.TempDir()
	relFile := filepath.Join(wd, "rel", "file.go")
	require.NoError(t, os.MkdirAll(filepath.Dir(relFile), 0o755))
	require.NoError(t, os.WriteFile(relFile, []byte("package rel\n"), 0o644))

	cases := []struct {
		name    string
		raw     string
		want    FileLinkTarget
		wantErr bool
	}{
		{name: "fragment L", raw: "file:///tmp/a.go#L42", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 42}},
		{name: "fragment range", raw: "file:///tmp/a.go#L42-L58", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 42}},
		{name: "fragment line col", raw: "file:///tmp/a.go#L42C10", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 42, Column: 10}},
		{name: "fragment numeric col", raw: "file:///tmp/a.go#42:8", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 42, Column: 8}},
		{name: "query line col", raw: "file:///tmp/a.go?line=19&col=4", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 19, Column: 4}},
		{name: "path colon line", raw: "file:///tmp/a.go:77", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 77}},
		{name: "path colon line col", raw: "file:///tmp/a.go:77:5", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 77, Column: 5}},
		{name: "percent-encoded space", raw: "file:///tmp/my%20dir/a.go#L3", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/my dir/a.go"), Line: 3}},
		{name: "localhost", raw: "file://localhost/tmp/a.go#L12", want: FileLinkTarget{Path: filepath.FromSlash("/tmp/a.go"), Line: 12}},
		{name: "windows drive 3-slash", raw: "file:///C:/proj/a.go#L42", want: FileLinkTarget{Path: filepath.FromSlash("C:/proj/a.go"), Line: 42}},
		{name: "windows drive 2-slash", raw: "file://C:/proj/a.go:77:5", want: FileLinkTarget{Path: filepath.FromSlash("C:/proj/a.go"), Line: 77, Column: 5}},
		{name: "workspace relative", raw: "file://rel/file.go#L9", want: FileLinkTarget{Path: relFile, Line: 9}},
		{name: "reject remote host", raw: "file://remote.example/share/file.go", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseFileLinkTarget(tc.raw, wd)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestBuildFileEditorCommand(t *testing.T) {
	ctx := t.Context()
	cases := []struct {
		name   string
		editor string
		visual string
		target FileLinkTarget
		want   []string
	}{
		{name: "nvim no line", editor: "nvim", target: FileLinkTarget{Path: "/tmp/a.go"}, want: []string{"nvim", "/tmp/a.go"}},
		{name: "nvim line", editor: "nvim", target: FileLinkTarget{Path: "/tmp/a.go", Line: 27}, want: []string{"nvim", "+27", "/tmp/a.go"}},
		{name: "nvim line col", editor: "nvim", target: FileLinkTarget{Path: "/tmp/a.go", Line: 27, Column: 4}, want: []string{"nvim", "+call cursor(27,4)", "/tmp/a.go"}},
		{name: "nano line col", editor: "nano", target: FileLinkTarget{Path: "/tmp/a.go", Line: 10, Column: 2}, want: []string{"nano", "+10,2", "/tmp/a.go"}},
		{name: "hx line col", editor: "hx", target: FileLinkTarget{Path: "/tmp/a.go", Line: 10, Column: 2}, want: []string{"hx", "/tmp/a.go:10:2"}},
		{name: "code wait line", editor: "code --wait", target: FileLinkTarget{Path: "/tmp/a.go", Line: 15}, want: []string{"code", "--wait", "--goto", "/tmp/a.go:15"}},
		{name: "cursor line col", editor: "cursor", target: FileLinkTarget{Path: "/tmp/a.go", Line: 8, Column: 3}, want: []string{"cursor", "--goto", "/tmp/a.go:8:3"}},
		{name: "zed line", editor: "zed", target: FileLinkTarget{Path: "/tmp/a.go", Line: 5}, want: []string{"zed", "/tmp/a.go:5"}},
		{name: "subl line", editor: "subl", target: FileLinkTarget{Path: "/tmp/a.go", Line: 5}, want: []string{"subl", "/tmp/a.go:5"}},
		{name: "visual fallback", editor: "", visual: "vim", target: FileLinkTarget{Path: "/tmp/a.go", Line: 9}, want: []string{"vim", "+9", "/tmp/a.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("EDITOR", tc.editor)
			t.Setenv("VISUAL", tc.visual)
			cmd, err := BuildFileEditorCommand(ctx, tc.target)
			require.NoError(t, err)
			require.Equal(t, tc.want, cmd.Args)
		})
	}
}
