package imageutil

import (
	"image"
	"image/color"
	"math"

	"golang.org/x/image/draw"
)

type sampleWeight struct {
	index  int
	weight float64
}

type filterSpan struct {
	taps    []sampleWeight
	inverse float64
}

// Match x/image/draw's pixel centers, edge normalization and rounding order.
func downscaleFilter(src, dst int) []filterSpan {
	scale := float64(src) / float64(dst)
	radius := draw.CatmullRom.Support * scale
	step := 1 / scale
	spans := make([]filterSpan, dst)
	taps := make([]sampleWeight, 0, 4*src+dst)
	for i := range spans {
		center := float64((float64(i)+0.5)*scale) - 0.5
		start := len(taps)
		total := 0.0
		end := min(src, int(math.Ceil(center+radius)))
		for j := max(0, int(math.Floor(center-radius))); j < end; j++ {
			distance := math.Abs((center - float64(j)) * step)
			if distance >= draw.CatmullRom.Support {
				continue
			}
			w := draw.CatmullRom.At(distance)
			if w != 0 {
				taps = append(taps, sampleWeight{j, w})
				total += w
			}
		}
		spans[i] = filterSpan{taps[start:], 1 / total}
	}
	return spans
}

type filteredPixel struct{ r, g, b, a float64 }

func filterRow(dst []filteredPixel, pixels []color.RGBA64, spans []filterSpan) {
	for x, span := range spans {
		var p filteredPixel
		for _, tap := range span.taps {
			c := pixels[tap.index]
			p.r += float64(float64(c.R) * tap.weight)
			p.g += float64(float64(c.G) * tap.weight)
			p.b += float64(float64(c.B) * tap.weight)
			p.a += float64(float64(c.A) * tap.weight)
		}
		s := span.inverse / 65535
		dst[x] = filteredPixel{p.r * s, p.g * s, p.b * s, p.a * s}
	}
}

func channel16(v float64) uint16 {
	return uint16(min(65535, max(0, int(float64(v*65535)+0.5))))
}

// Downscale uses a sliding window of horizontally filtered rows instead of a
// width × source-height float64 image. Keep full precision until the final pass.
func Downscale(src image.Image, width, height int) image.Image {
	pixels, ok := src.(image.RGBA64Image)
	if !ok || width < 1 || height < 1 {
		return Resize(src, width, height)
	}
	b := src.Bounds()
	if width > b.Dx() || height > b.Dy() || (width == b.Dx() && height == b.Dy()) {
		return Resize(src, width, height)
	}
	xFilter := downscaleFilter(b.Dx(), width)
	yFilter := downscaleFilter(b.Dy(), height)
	window := 0
	for _, span := range yFilter {
		window = max(window, span.taps[len(span.taps)-1].index-span.taps[0].index+1)
	}
	rows := make([]filteredPixel, width*window)
	input := make([]color.RGBA64, b.Dx())
	line := make([]filteredPixel, width)
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	// Zero-weight taps can leave gaps, so track the actual row in each slot.
	rowIDs := make([]int, window)
	for y, span := range yFilter {
		clear(line)
		for _, tap := range span.taps {
			slot := tap.index % window
			start := slot * width
			row := rows[start : start+width]
			if rowIDs[slot] != tap.index+1 {
				for x := range input {
					input[x] = pixels.RGBA64At(b.Min.X+x, b.Min.Y+tap.index)
				}
				filterRow(row, input, xFilter)
				rowIDs[slot] = tap.index + 1
			}
			for x, c := range row {
				line[x].r += float64(c.r * tap.weight)
				line[x].g += float64(c.g * tap.weight)
				line[x].b += float64(c.b * tap.weight)
				line[x].a += float64(c.a * tap.weight)
			}
		}
		for x, p := range line {
			dst.SetRGBA64(x, y, color.RGBA64{
				R: channel16(min(p.r, p.a) * span.inverse),
				G: channel16(min(p.g, p.a) * span.inverse),
				B: channel16(min(p.b, p.a) * span.inverse),
				A: channel16(p.a * span.inverse),
			})
		}
	}
	return dst
}
