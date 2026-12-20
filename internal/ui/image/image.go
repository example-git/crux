package image

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	tea "github.com/example-git/crux/foundation/bubbletea"
	"github.com/example-git/crux/internal/imageutil"
	"github.com/example-git/crux/internal/ui/util"
	paintbrush "github.com/jordanella/go-ansi-paintbrush"
	_ "golang.org/x/image/webp"
)

// TransmittedMsg is a message indicating that an image has been transmitted to
// the terminal.
type TransmittedMsg struct {
	ID string
}

// Encoding represents the encoding format of the image.
type Encoding byte

// Image encodings.
const (
	EncodingBlocks Encoding = iota
	EncodingKitty
)

type imageKey struct {
	id   string
	cols int
	rows int
}

// Hash returns a hash value for the image key.
// This uses FNV-32a for simplicity and speed.
func (k imageKey) Hash() uint32 {
	h := fnv.New32a()
	_, _ = io.WriteString(h, k.ID())
	return h.Sum32()
}

// ID returns a unique string representation of the image key.
func (k imageKey) ID() string {
	return fmt.Sprintf("%s-%dx%d", k.id, k.cols, k.rows)
}

// CellSize represents the size of a single terminal cell in pixels.
type CellSize struct {
	Width, Height int
}

type cachedImage struct {
	img            image.Image
	cols, rows     int
	inlineRendered string
}

const maxInlinePreviewFileBytes = 10 << 20

var (
	cachedImages     = map[imageKey]cachedImage{}
	kittyTransmitted = map[imageKey]bool{}
	failedImages     = map[string]struct{}{}
	cachedMutex      sync.RWMutex
)

// ResetCache clears the image cache, freeing all cached decoded images.
func ResetCache() {
	cachedMutex.Lock()
	clear(cachedImages)
	clear(kittyTransmitted)
	clear(failedImages)
	cachedMutex.Unlock()
}

// CachePreviewBytes decodes raw image bytes once and stores a fitted copy under
// (id, cols, rows) for fast inline rendering without re-decoding on every frame.
func CachePreviewBytes(id string, raw []byte, cols, rows int) bool {
	if id == "" || len(raw) == 0 || cols <= 0 || rows <= 0 {
		return false
	}
	key := imageKey{id: id, cols: cols, rows: rows}
	cachedMutex.RLock()
	if _, ok := cachedImages[key]; ok {
		cachedMutex.RUnlock()
		return true
	}
	if _, failed := failedImages[id]; failed {
		cachedMutex.RUnlock()
		return false
	}
	cachedMutex.RUnlock()

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		cachedMutex.Lock()
		failedImages[id] = struct{}{}
		cachedMutex.Unlock()
		return false
	}
	fitImage(id, img, CellSize{Width: 8, Height: 16}, cols, rows)
	return true
}

// RenderInlinePreview renders a previously cached image using Kitty placeholders
// when transmitted via Kitty graphics, or cached 24-bit ANSI half-block cells
// otherwise (race-free and allocation-free on repeat frames).
func RenderInlinePreview(id string, cols, rows int) string {
	if id == "" || cols <= 0 || rows <= 0 {
		return ""
	}
	key := imageKey{id: id, cols: cols, rows: rows}
	cachedMutex.RLock()
	cached, ok := cachedImages[key]
	isKitty := kittyTransmitted[key]
	cachedMutex.RUnlock()
	if !ok {
		return ""
	}
	if isKitty {
		return EncodingKitty.Render(id, cols, rows)
	}
	if cached.inlineRendered != "" {
		return cached.inlineRendered
	}
	rendered := renderHalfBlocks(cached.img, cols, rows)
	cachedMutex.Lock()
	if cur, exists := cachedImages[key]; exists {
		cur.inlineRendered = rendered
		cachedImages[key] = cur
	}
	cachedMutex.Unlock()
	return rendered
}

func renderHalfBlocks(img image.Image, cols, rows int) string {
	if img == nil || cols <= 0 || rows <= 0 {
		return ""
	}
	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return ""
	}
	// Preserve aspect ratio within (cols, rows*2) pixel grid.
	targetH := rows * 2
	drawW := cols
	drawH := (srcH * drawW) / max(1, srcW)
	if drawH > targetH {
		drawH = targetH
		drawW = max(1, (srcW*drawH)/max(1, srcH))
	}
	if drawH < 2 {
		drawH = 2
	}
	if drawH%2 == 1 {
		drawH++
	}
	outRows := drawH / 2
	var b strings.Builder
	b.Grow(outRows * drawW * 28)
	for r := range outRows {
		if r > 0 {
			b.WriteByte('\n')
		}
		pyTop := bounds.Min.Y + (r*2*srcH)/drawH
		pyBot := bounds.Min.Y + min(srcH-1, ((r*2+1)*srcH)/drawH)
		for c := range drawW {
			px := bounds.Min.X + (c*srcW)/drawW
			tr, tg, tb, _ := img.At(px, pyTop).RGBA()
			br, bg, bb, _ := img.At(px, pyBot).RGBA()
			fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀", tr>>8, tg>>8, tb>>8, br>>8, bg>>8, bb>>8)
		}
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

// PreloadFilePreviewCmd loads an image file off-thread and caches inline preview
// sizes so chat card rendering never performs disk IO during Draw/Update.
func PreloadFilePreviewCmd(path string, sizes ...[2]int) tea.Cmd {
	if strings.TrimSpace(path) == "" || len(sizes) == 0 {
		return nil
	}
	id := "file:" + path
	allCached := true
	for _, sz := range sizes {
		if !HasTransmitted(id, sz[0], sz[1]) {
			allCached = false
			break
		}
	}
	if allCached {
		return nil
	}
	return func() tea.Msg {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxInlinePreviewFileBytes {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		cachedAny := false
		for _, sz := range sizes {
			if CachePreviewBytes(id, data, sz[0], sz[1]) {
				cachedAny = true
			}
		}
		if !cachedAny {
			return nil
		}
		return TransmittedMsg{ID: id}
	}
}

// fitImage resizes the image to fit within the specified dimensions in
// terminal cells, maintaining the aspect ratio.
func fitImage(id string, img image.Image, cs CellSize, cols, rows int) image.Image {
	if img == nil {
		return nil
	}

	key := imageKey{id: id, cols: cols, rows: rows}

	cachedMutex.RLock()
	cached, ok := cachedImages[key]
	cachedMutex.RUnlock()
	if ok {
		return cached.img
	}

	if cs.Width == 0 || cs.Height == 0 {
		return img
	}

	maxWidth := cols * cs.Width
	maxHeight := rows * cs.Height

	img = imageutil.Fit(img, maxWidth, maxHeight)

	cachedMutex.Lock()
	cachedImages[key] = cachedImage{
		img:  img,
		cols: cols,
		rows: rows,
	}
	cachedMutex.Unlock()

	return img
}

// HasTransmitted checks if the image with the given ID has already been
// transmitted to the terminal.
func HasTransmitted(id string, cols, rows int) bool {
	key := imageKey{id: id, cols: cols, rows: rows}

	cachedMutex.RLock()
	_, ok := cachedImages[key]
	cachedMutex.RUnlock()
	return ok
}

// Transmit transmits the image data to the terminal if needed. This is used to
// cache the image on the terminal for later rendering.
func (e Encoding) Transmit(id string, img image.Image, cs CellSize, cols, rows int, tmux bool) tea.Cmd {
	if img == nil {
		return nil
	}

	key := imageKey{id: id, cols: cols, rows: rows}

	cachedMutex.RLock()
	_, ok := cachedImages[key]
	cachedMutex.RUnlock()
	if ok {
		return nil
	}

	cmd := func() tea.Msg {
		if e != EncodingKitty {
			cachedMutex.Lock()
			cachedImages[key] = cachedImage{
				img:  img,
				cols: cols,
				rows: rows,
			}
			cachedMutex.Unlock()
			return TransmittedMsg{ID: key.ID()}
		}

		var buf bytes.Buffer
		img := fitImage(id, img, cs, cols, rows)
		bounds := img.Bounds()
		imgWidth := bounds.Dx()
		imgHeight := bounds.Dy()
		imgID := int(key.Hash())
		if err := kitty.EncodeGraphics(&buf, img, &kitty.Options{
			ID:               imgID,
			Action:           kitty.TransmitAndPut,
			Transmission:     kitty.Direct,
			Format:           kitty.RGBA,
			ImageWidth:       imgWidth,
			ImageHeight:      imgHeight,
			Columns:          cols,
			Rows:             rows,
			VirtualPlacement: true,
			Quite:            1,
			Chunk:            true,
			ChunkFormatter: func(chunk string) string {
				if tmux {
					return ansi.TmuxPassthrough(chunk)
				}
				return chunk
			},
		}); err != nil {
			slog.Error("Failed to encode image for kitty graphics", "err", err)
			return util.InfoMsg{
				Type: util.InfoTypeError,
				Msg:  "failed to encode image",
			}
		}

		cachedMutex.Lock()
		kittyTransmitted[key] = true
		cachedMutex.Unlock()

		return tea.RawMsg{Msg: buf.String()}
	}

	return cmd
}

// Render renders the given image within the specified dimensions using the
// specified encoding.
func (e Encoding) Render(id string, cols, rows int) string {
	key := imageKey{id: id, cols: cols, rows: rows}
	cachedMutex.RLock()
	cached, ok := cachedImages[key]
	cachedMutex.RUnlock()
	if !ok {
		return ""
	}

	img := cached.img

	switch e {
	case EncodingBlocks:
		canvas := paintbrush.New()
		canvas.SetImage(img)
		canvas.SetWidth(cols)
		canvas.SetHeight(rows)
		canvas.Weights = map[rune]float64{
			'': .95,
			'': .95,
			'▁': .9,
			'▂': .9,
			'▃': .9,
			'▄': .9,
			'▅': .9,
			'▆': .85,
			'█': .85,
			'▊': .95,
			'▋': .95,
			'▌': .95,
			'▍': .95,
			'▎': .95,
			'▏': .95,
			'●': .95,
			'◀': .95,
			'▲': .95,
			'▶': .95,
			'▼': .9,
			'○': .8,
			'◉': .95,
			'◧': .9,
			'◨': .9,
			'◩': .9,
			'◪': .9,
		}
		canvas.Paint()
		return strings.TrimSpace(canvas.GetResult())
	case EncodingKitty:
		// Build Kitty graphics unicode place holders
		var fg color.Color
		var extra int
		var r, g, b int
		hashedID := key.Hash()
		id := int(hashedID)
		extra, r, g, b = id>>24&0xff, id>>16&0xff, id>>8&0xff, id&0xff

		if id <= 255 {
			fg = ansi.IndexedColor(b)
		} else {
			fg = color.RGBA{
				R: uint8(r), //nolint:gosec
				G: uint8(g), //nolint:gosec
				B: uint8(b), //nolint:gosec
				A: 0xff,
			}
		}

		fgStyle := ansi.NewStyle().ForegroundColor(fg).String()

		var buf bytes.Buffer
		for y := range rows {
			// As an optimization, we only write the fg color sequence id, and
			// column-row data once on the first cell. The terminal will handle
			// the rest.
			buf.WriteString(fgStyle)
			buf.WriteRune(kitty.Placeholder)
			buf.WriteRune(kitty.Diacritic(y))
			buf.WriteRune(kitty.Diacritic(0))
			if extra > 0 {
				buf.WriteRune(kitty.Diacritic(extra))
			}
			for x := 1; x < cols; x++ {
				buf.WriteString(fgStyle)
				buf.WriteRune(kitty.Placeholder)
			}
			if y < rows-1 {
				buf.WriteByte('\n')
			}
		}

		return buf.String()

	default:
		return ""
	}
}
