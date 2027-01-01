package imageattachment

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"

	"github.com/example-git/crux/internal/imageutil"
)

func TestProviderImageFidelity(t *testing.T) {
	bounds := image.Rect(3, 5, 264, 198)
	sheet := image.NewNRGBA(bounds)
	photo := image.NewYCbCr(bounds, image.YCbCrSubsampleRatio420)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			v := uint8(x*53 + y*37)
			sheet.SetNRGBA(x, y, color.NRGBA{R: v, G: ^v, B: uint8(x * y), A: uint8(x + y)})
			photo.Y[photo.YOffset(x, y)] = v
			i := photo.COffset(x, y)
			photo.Cb[i], photo.Cr[i] = uint8(x*y), ^v
		}
	}
	encode := func(src image.Image) []byte {
		t.Helper()
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 85}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	for _, src := range []image.Image{sheet, photo, flattenAlpha(sheet, "white")} {
		for _, size := range []image.Point{{X: 173, Y: 129}, {X: 87, Y: 64}, {X: 1, Y: 1}, {X: 261, Y: 77}} {
			want := imageutil.Resize(src, size.X, size.Y).(*image.NRGBA)
			got := imageutil.Downscale(src, size.X, size.Y).(*image.NRGBA)
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("%T at %v: changed resampled pixels", src, size)
			}
			if !bytes.Equal(encode(want), encode(jpegInput(got))) {
				t.Fatalf("%T at %v: changed JPEG", src, size)
			}
			flat := image.NewRGBA(want.Bounds())
			draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
			draw.Draw(flat, flat.Bounds(), want, image.Point{}, draw.Over)
			if !bytes.Equal(encode(flat), encode(flattenAlpha(got, "white"))) {
				t.Fatalf("%T at %v: changed flattened JPEG", src, size)
			}
		}
	}
}
