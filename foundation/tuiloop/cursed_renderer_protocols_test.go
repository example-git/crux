package tuiloop

import (
	"bytes"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
)

func TestShouldQuerySynchronizedOutput(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		env  []string
		want bool
	}{
		{name: "ssh xterm-256color", env: []string{"TERM=xterm-256color", "SSH_TTY=/dev/pts/1"}, want: true},
		{name: "tmux inside ssh", env: []string{"TERM=tmux-256color", "SSH_TTY=/dev/pts/1", "TMUX=/tmp/tmux-1000/default,1,0"}, want: true},
		{name: "ghostty", env: []string{"TERM=xterm-ghostty", "TERM_PROGRAM=ghostty"}, want: true},
		{name: "apple terminal excluded", env: []string{"TERM=xterm-256color", "TERM_PROGRAM=Apple_Terminal"}, want: false},
		{name: "dumb excluded", env: []string{"TERM=dumb"}, want: false},
		{name: "empty term excluded", env: []string{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := shouldQuerySynchronizedOutput(termbuf.Environ(tc.env)); got != tc.want {
				t.Fatalf("shouldQuerySynchronizedOutput(%v) = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

func TestFormatClipboardSequence(t *testing.T) {
	t.Parallel()
	raw := ansi.SetClipboard(ansi.SystemClipboard, "hello")
	if got := formatClipboardSequence(termbuf.Environ{"TERM=xterm-256color"}, ansi.SystemClipboard, "hello"); got != raw {
		t.Fatalf("expected raw OSC 52 without TMUX, got %q", got)
	}
	inTmux := formatClipboardSequence(termbuf.Environ{"TMUX=/tmp/tmux-1000/default,1,0"}, ansi.SystemClipboard, "hello")
	want := raw + ansi.TmuxPassthrough(raw)
	if inTmux != want {
		t.Fatalf("expected raw + tmux passthrough OSC 52, got %q want %q", inTmux, want)
	}
	big := strings.Repeat("x", maxTmuxOSC52Bytes+10)
	bigWant := ansi.SetClipboard(ansi.SystemClipboard, big)
	if got := formatClipboardSequence(termbuf.Environ{"TMUX=/tmp/tmux-1000/default,1,0"}, ansi.SystemClipboard, big); got != bigWant {
		t.Fatalf("expected oversized OSC 52 to omit tmux passthrough wrapper")
	}
}

func TestCursedRendererPointerAndColorScheme(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 20, 4)

	r.render(View{
		Content:           "hi",
		AltScreen:         true,
		MouseCursor:       MouseCursorPointer,
		ReportColorScheme: true,
	})
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	first := out.String()
	for _, want := range []string{ansi.SetModeLightDark, ansi.RequestLightDarkReport, ansi.SetPointerShape("pointer")} {
		if !strings.Contains(first, want) {
			t.Fatalf("first flush missing %q in %q", want, first)
		}
	}

	out.Reset()
	r.render(View{
		Content:           "hi",
		AltScreen:         true,
		MouseCursor:       MouseCursorDefault,
		ReportColorScheme: false,
	})
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	second := out.String()
	for _, want := range []string{ansi.ResetModeLightDark, ansi.SetPointerShape("default")} {
		if !strings.Contains(second, want) {
			t.Fatalf("second flush missing %q in %q", want, second)
		}
	}

	// Ensure close() also resets active pointer shape and color scheme mode.
	r.render(View{
		Content:           "hi",
		AltScreen:         true,
		MouseCursor:       MouseCursorText,
		ReportColorScheme: true,
	})
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := r.close(); err != nil {
		t.Fatal(err)
	}
	closed := out.String()
	for _, want := range []string{ansi.ResetModeLightDark, ansi.SetPointerShape("default")} {
		if !strings.Contains(closed, want) {
			t.Fatalf("close() missing %q in %q", want, closed)
		}
	}
}

func TestCursedRendererStagedScreenAndRowDiff(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	r := newCursedRenderer(&out, []string{"TERM=xterm-256color"}, 20, 4)

	canvas := termbuf.NewScreenBuffer(20, 4)
	termbuf.NewStyledString("row0\nrow1\nrow2\nrow3").Draw(&canvas, canvas.Bounds())
	r.render(View{AltScreen: true, Screen: &canvas})
	// Mutate caller's canvas immediately after render(); flush must still see the staged frame.
	canvas.Clear()
	termbuf.NewStyledString("CORRUPTED").Draw(&canvas, canvas.Bounds())
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Contains(got, "CORRUPTED") || !strings.Contains(got, "row2") {
		t.Fatalf("stagedScreen failed to isolate caller canvas mutation: %q", got)
	}

	// Change only row1 and verify row0/row2/row3 are untouched.
	canvas.Clear()
	termbuf.NewStyledString("row0\nrowX\nrow2\nrow3").Draw(&canvas, canvas.Bounds())
	r.render(View{AltScreen: true, Screen: &canvas})
	out.Reset()
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	diff := out.String()
	if !strings.Contains(diff, "X") || strings.Contains(diff, "row2") || strings.Contains(diff, "row3") {
		t.Fatalf("expected row-diff flush to only update changed cell, got %q", diff)
	}
}

func TestTranslateInputColorSchemeEvents(t *testing.T) {
	t.Parallel()
	var p Program
	if _, ok := p.translateInputEvent(termbuf.DarkColorSchemeEvent{}).(DarkColorSchemeMsg); !ok {
		t.Fatal("expected DarkColorSchemeMsg")
	}
	if _, ok := p.translateInputEvent(termbuf.LightColorSchemeEvent{}).(LightColorSchemeMsg); !ok {
		t.Fatal("expected LightColorSchemeMsg")
	}
}
