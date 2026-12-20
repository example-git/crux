package image

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.Set(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 16), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestCachePreviewBytesAndRenderInlinePreview(t *testing.T) {
	ResetCache()
	t.Cleanup(ResetCache)

	raw := testPNGBytes(t)
	require.True(t, CachePreviewBytes("view-1", raw, 16, 6))
	rendered := RenderInlinePreview("view-1", 16, 6)
	require.NotEmpty(t, rendered)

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
