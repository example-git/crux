package image

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/ansi/kitty"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/stretchr/testify/require"
)

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	return testRectPNGBytes(t, 16, 16)
}

func testRectPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{
				R: uint8((x * 255) / max(1, w)),
				G: uint8((y * 255) / max(1, h)),
				B: 200,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func collectSequenceMsgs(cmd tuiloop.Cmd) []tuiloop.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	rv := reflect.ValueOf(msg)
	if rv.Kind() == reflect.Slice && rv.Type().Elem() == reflect.TypeFor[tuiloop.Cmd]() {
		var out []tuiloop.Msg
		for i := range rv.Len() {
			sub, _ := rv.Index(i).Interface().(tuiloop.Cmd)
			out = append(out, collectSequenceMsgs(sub)...)
		}
		return out
	}
	return []tuiloop.Msg{msg}
}

func TestCachePreviewBytesAndRenderInlinePreview(t *testing.T) {
	ResetCache()
	t.Cleanup(ResetCache)

	raw := testPNGBytes(t)
	require.True(t, CachePreviewBytes("view-1", raw, 16, 6))
	rendered := RenderInlinePreview("view-1", 16, 6)
	require.NotEmpty(t, rendered)
	require.Contains(t, rendered, "▀")

	// Resizing to another dimension uses the cached source without re-decoding.
	resized := RenderInlinePreview("view-1", 10, 4)
	require.NotEmpty(t, resized)
	require.Contains(t, resized, "▀")

	// Corrupt bytes are rejected and memoized as failed.
	require.False(t, CachePreviewBytes("corrupt-1", []byte("not-an-image"), 16, 6))
	require.Empty(t, RenderInlinePreview("corrupt-1", 16, 6))
}

func TestPreloadFilePreviewCmd(t *testing.T) {
	ResetCache()
	t.Cleanup(ResetCache)

	path := filepath.Join(t.TempDir(), "sample.png")
	require.NoError(t, os.WriteFile(path, testPNGBytes(t), 0o644))

	cmd := PreloadFilePreviewCmd(path, [2]int{20, 8})
	require.NotNil(t, cmd)
	msg := cmd()
	transmitted, ok := msg.(TransmittedMsg)
	require.True(t, ok)
	require.Equal(t, "file:"+path, transmitted.ID)
	require.NotEmpty(t, RenderInlinePreview("file:"+path, 20, 8))
}

func TestTransmitPreviewBase64KittyVirtualPlacementAndScreenBuffer(t *testing.T) {
	ResetCache()
	t.Cleanup(ResetCache)

	// Portrait 100x200 image into 20x10 cells with 10x20 px cells -> fits to 100x200 px => 10x10 cells (not stretched to 20x10).
	raw := testRectPNGBytes(t, 100, 200)
	b64 := base64.StdEncoding.EncodeToString(raw)

	cmd := TransmitPreviewBase64Cmd(EncodingKitty, "tool:portrait", b64, CellSize{Width: 10, Height: 20}, false, [2]int{20, 10})
	require.NotNil(t, cmd)
	msgs := collectSequenceMsgs(cmd)
	require.Len(t, msgs, 2)

	rawMsg, ok := msgs[0].(tuiloop.RawMsg)
	require.True(t, ok, "first message in sequence must be tea.RawMsg")
	payload, ok := rawMsg.Msg.(string)
	require.True(t, ok)
	require.Contains(t, payload, "\x1b_G")
	require.Contains(t, payload, "U=1")
	require.Contains(t, payload, "f=100")
	require.Contains(t, payload, "q=2")
	require.Contains(t, payload, "c=10")
	require.Contains(t, payload, "r=10")

	transmitted, ok := msgs[1].(TransmittedMsg)
	require.True(t, ok, "second message in sequence must be TransmittedMsg")
	require.Equal(t, "tool:portrait", transmitted.ID)
	require.True(t, HasKittyTransmitted("tool:portrait", 20, 10))

	rendered := RenderInlinePreview("tool:portrait", 20, 10)
	require.NotEmpty(t, rendered)
	require.Contains(t, rendered, string(kitty.Placeholder))
	lines := strings.Split(rendered, "\n")
	require.Len(t, lines, 10)

	// Verify both WcWidth and GraphemeWidth measure every placeholder cell as width 1
	// and preserve the 24-bit foreground RGB image ID even after lipgloss panel wrapping.
	panel := termstyle.NewStyle().
		Background(termstyle.Color("#1e1e24")).
		Padding(0, 1).
		Width(24).
		Render(rendered)

	wantID := kittyImageID(imageKey{id: "tool:portrait", cols: 20, rows: 10})
	wantR := uint8((wantID >> 16) & 0xff)
	wantG := uint8((wantID >> 8) & 0xff)
	wantB := uint8(wantID & 0xff)

	for _, method := range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
		buf := termbuf.NewScreenBuffer(24, 10)
		buf.Method = method
		termbuf.NewStyledString(panel).Draw(buf, buf.Bounds())

		for y := range 10 {
			for x := range 10 {
				cell := buf.CellAt(x+1, y) // +1 for Padding(0, 1)
				require.NotNil(t, cell)
				require.Equal(t, 1, cell.Width)
				wantContent := string([]rune{kitty.Placeholder, kitty.Diacritic(y), kitty.Diacritic(x)})
				require.Equal(t, wantContent, cell.Content)
				require.NotNil(t, cell.Style.Fg)
				r, g, b, _ := cell.Style.Fg.RGBA()
				require.Equal(t, wantR, uint8(r>>8))
				require.Equal(t, wantG, uint8(g>>8))
				require.Equal(t, wantB, uint8(b>>8))
			}
		}
	}
}
