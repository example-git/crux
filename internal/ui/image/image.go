package image

import (
	"bytes"
	"encoding/base64"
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

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/ansi/kitty"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/imageutil"
	"github.com/example-git/crux/internal/ui/util"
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

// kittyImageID maps an imageKey to a 24-bit TrueColor-safe Kitty image ID
// strictly in [0x010100..0xFFFFFF] (or > 0xFF) so bits 24..31 are always 0
// (requiring only 2 diacritics: row and column), never colliding with 8-bit
// indexed colors or capability query ID 31.
func kittyImageID(key imageKey) int {
	h := key.Hash() & 0xFFFFFF
	if h <= 0xFF {
		h |= 0x010100
	}
	return int(h)
}

// CellSize represents the size of a single terminal cell in pixels.
type CellSize struct {
	Width, Height int
}

func effectiveCellSize(cs CellSize) CellSize {
	if cs.Width <= 0 || cs.Height <= 0 {
		return CellSize{Width: 10, Height: 20}
	}
	return cs
}

type cachedImage struct {
	img            image.Image
	cols, rows     int
	kittyCols      int
	kittyRows      int
	inlineRendered string
}

const (
	maxInlinePreviewFileBytes = 10 << 20
	maxCachedSourceDim        = 1600
	maxKittyDiacriticCoord    = 297
	maxCachedSourceImages     = 24
	maxCachedPreviewImages    = 32
	maxSourceBytes            = 48 << 20
	maxPreviewBytes           = 24 << 20
	maxKittyTransmitted       = 64
	maxFailedImages           = 64
)

var (
	sourceImages          = map[string]image.Image{}
	sourceImageOrder      []string
	cachedImages          = map[imageKey]cachedImage{}
	cachedImageOrder      []imageKey
	kittyTransmitted      = map[imageKey]bool{}
	kittyTransmittedOrder []imageKey
	failedImages          = map[string]struct{}{}
	failedImageOrder      []string
	cachedMutex           sync.RWMutex
)

func pixelBytes(img image.Image) int {
	switch p := img.(type) {
	case nil:
		return 0
	case *image.Gray:
		return cap(p.Pix)
	case *image.YCbCr:
		return cap(p.Y) + cap(p.Cb) + cap(p.Cr)
	case *image.RGBA:
		return cap(p.Pix)
	case *image.NRGBA:
		return cap(p.Pix)
	default:
		return img.Bounds().Dx() * img.Bounds().Dy() * 8
	}
}

func putSourceImageLocked(id string, img image.Image) {
	if _, exists := sourceImages[id]; !exists {
		if len(sourceImages) >= maxCachedSourceImages && len(sourceImageOrder) > 0 {
			evict := sourceImageOrder[0]
			sourceImageOrder = sourceImageOrder[1:]
			delete(sourceImages, evict)
		}
		sourceImageOrder = append(sourceImageOrder, id)
	}
	sourceImages[id] = img
	bytes := 0
	for _, src := range sourceImages {
		bytes += pixelBytes(src)
	}
	for bytes > maxSourceBytes && len(sourceImageOrder) > 1 {
		old := sourceImageOrder[0]
		sourceImageOrder = sourceImageOrder[1:]
		bytes -= pixelBytes(sourceImages[old])
		delete(sourceImages, old)
	}
}

func putCachedImageLocked(key imageKey, entry cachedImage) {
	if _, exists := cachedImages[key]; !exists {
		if len(cachedImages) >= maxCachedPreviewImages && len(cachedImageOrder) > 0 {
			evict := cachedImageOrder[0]
			cachedImageOrder = cachedImageOrder[1:]
			evictPreviewLocked(evict)
		}
		cachedImageOrder = append(cachedImageOrder, key)
	}
	cachedImages[key] = entry
	bytes := 0
	for _, preview := range cachedImages {
		bytes += pixelBytes(preview.img) + len(preview.inlineRendered)
	}
	for bytes > maxPreviewBytes && len(cachedImageOrder) > 1 {
		old := cachedImageOrder[0]
		cachedImageOrder = cachedImageOrder[1:]
		preview := cachedImages[old]
		bytes -= pixelBytes(preview.img) + len(preview.inlineRendered)
		evictPreviewLocked(old)
	}
}

func evictPreviewLocked(key imageKey) {
	delete(cachedImages, key)
	if kittyTransmitted[key] {
		delete(kittyTransmitted, key)
		for i, k := range kittyTransmittedOrder {
			if k == key {
				kittyTransmittedOrder = append(kittyTransmittedOrder[:i], kittyTransmittedOrder[i+1:]...)
				break
			}
		}
	}
}

func putKittyTransmittedLocked(key imageKey) {
	if !kittyTransmitted[key] {
		if len(kittyTransmitted) >= maxKittyTransmitted && len(kittyTransmittedOrder) > 0 {
			evict := kittyTransmittedOrder[0]
			kittyTransmittedOrder = kittyTransmittedOrder[1:]
			delete(kittyTransmitted, evict)
		}
		kittyTransmittedOrder = append(kittyTransmittedOrder, key)
	}
	kittyTransmitted[key] = true
}

func putFailedImageLocked(id string) {
	if _, exists := failedImages[id]; !exists {
		if len(failedImages) >= maxFailedImages && len(failedImageOrder) > 0 {
			evict := failedImageOrder[0]
			failedImageOrder = failedImageOrder[1:]
			delete(failedImages, evict)
		}
		failedImageOrder = append(failedImageOrder, id)
	}
	failedImages[id] = struct{}{}
}

// ResetCache clears the image cache, freeing all cached decoded images.
func ResetCache() {
	cachedMutex.Lock()
	clear(sourceImages)
	sourceImageOrder = nil
	clear(cachedImages)
	cachedImageOrder = nil
	clear(kittyTransmitted)
	kittyTransmittedOrder = nil
	clear(failedImages)
	failedImageOrder = nil
	cachedMutex.Unlock()
}

// HasPreviewSource reports whether the decoded source image for id is cached.
func HasPreviewSource(id string) bool {
	if id == "" {
		return false
	}
	cachedMutex.RLock()
	_, ok := sourceImages[id]
	cachedMutex.RUnlock()
	return ok
}

// HasKittyTransmitted reports whether the image for (id, cols, rows) has been
// transmitted as a Kitty U=1 virtual placement.
func HasKittyTransmitted(id string, cols, rows int) bool {
	if id == "" || cols <= 0 || rows <= 0 {
		return false
	}
	key := imageKey{id: id, cols: cols, rows: rows}
	cachedMutex.RLock()
	ok := kittyTransmitted[key]
	cachedMutex.RUnlock()
	return ok
}

func decodeAndCacheSource(id string, raw []byte) (image.Image, bool) {
	if id == "" || len(raw) == 0 {
		return nil, false
	}
	cachedMutex.RLock()
	if src, ok := sourceImages[id]; ok {
		cachedMutex.RUnlock()
		return src, true
	}
	if _, failed := failedImages[id]; failed {
		cachedMutex.RUnlock()
		return nil, false
	}
	cachedMutex.RUnlock()

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		cachedMutex.Lock()
		putFailedImageLocked(id)
		cachedMutex.Unlock()
		return nil, false
	}
	fittedSrc := imageutil.Fit(img, maxCachedSourceDim, maxCachedSourceDim)
	cachedMutex.Lock()
	putSourceImageLocked(id, fittedSrc)
	cachedMutex.Unlock()
	return fittedSrc, true
}

func cacheSourceImage(id string, img image.Image) image.Image {
	if id == "" || img == nil {
		return img
	}
	cachedMutex.RLock()
	if src, ok := sourceImages[id]; ok {
		cachedMutex.RUnlock()
		return src
	}
	cachedMutex.RUnlock()

	fittedSrc := imageutil.Fit(img, maxCachedSourceDim, maxCachedSourceDim)
	cachedMutex.Lock()
	putSourceImageLocked(id, fittedSrc)
	cachedMutex.Unlock()
	return fittedSrc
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
	cachedMutex.RUnlock()

	src, ok := decodeAndCacheSource(id, raw)
	if !ok {
		return false
	}
	fitImage(id, src, CellSize{}, cols, rows)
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
	src := cached.img
	if src == nil {
		src = sourceImages[id]
	}
	cachedMutex.RUnlock()
	if isKitty {
		return EncodingKitty.Render(id, cols, rows)
	}
	if ok && cached.inlineRendered != "" {
		return cached.inlineRendered
	}
	if src == nil {
		return ""
	}
	rendered := renderHalfBlocks(src, cols, rows)
	cachedMutex.Lock()
	cur, exists := cachedImages[key]
	if !exists {
		cur = cachedImage{
			img:  src,
			cols: cols,
			rows: rows,
		}
	}
	cur.inlineRendered = rendered
	putCachedImageLocked(key, cur)
	cachedMutex.Unlock()
	return rendered
}

// PreviewInfo keeps layout independent of the encoded tool payload.
type PreviewInfo struct {
	Width, Height, EncodedSize int
}

func PreviewHeader(data string) PreviewInfo {
	cfg, _, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if err != nil {
		return PreviewInfo{EncodedSize: len(data)}
	}
	return PreviewInfo{Width: cfg.Width, Height: cfg.Height, EncodedSize: len(data)}
}

// InlinePreviewRows measures a tool preview without decoding or caching pixels.
func InlinePreviewRows(id, data string, cols, rows int) int {
	return PreviewInfo{}.Rows(id, data, cols, rows)
}

func (info PreviewInfo) Rows(id, data string, cols, rows int) int {
	key := imageKey{id: id, cols: cols, rows: rows}
	cachedMutex.RLock()
	cached, ok := cachedImages[key]
	src := sourceImages[id]
	kitty := kittyTransmitted[key]
	_, failed := failedImages[id]
	cachedMutex.RUnlock()
	if kitty {
		if !ok {
			return 0
		}
		if cached.kittyCols > 0 && cached.kittyRows > 0 {
			rows = min(rows, cached.kittyRows)
		}
		return min(rows, maxKittyDiacriticCoord)
	}
	if cached.inlineRendered != "" {
		return strings.Count(cached.inlineRendered, "\n") + 1
	}
	var w, h int
	if cached.img != nil {
		src = cached.img
	}
	if src != nil {
		w, h = src.Bounds().Dx(), src.Bounds().Dy()
	} else {
		if failed {
			return 0
		}
		if info.EncodedSize == 0 {
			info = PreviewHeader(data)
		}
		if info.Width <= 0 || info.Height <= 0 {
			return 0
		}
		// Match the source and preview fits performed on a cold CachePreviewBytes.
		w, h = imageutil.FitSize(info.Width, info.Height, maxCachedSourceDim, maxCachedSourceDim)
		cs := effectiveCellSize(CellSize{})
		w, h = imageutil.FitSize(w, h, cols*cs.Width, rows*cs.Height)
	}
	_, drawH := halfBlockSize(w, h, cols, rows)
	return drawH / 2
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
	drawW, drawH := halfBlockSize(srcW, srcH, cols, rows)
	scaled := imageutil.Resize(img, drawW, drawH)
	sb := scaled.Bounds()
	outRows := drawH / 2
	var b strings.Builder
	b.Grow(outRows * drawW * 28)
	for r := range outRows {
		if r > 0 {
			b.WriteByte('\n')
		}
		pyTop := sb.Min.Y + r*2
		pyBot := sb.Min.Y + min(sb.Dy()-1, r*2+1)
		for c := range drawW {
			px := sb.Min.X + c
			tr, tg, tb, _ := scaled.At(px, pyTop).RGBA()
			br, bg, bb, _ := scaled.At(px, pyBot).RGBA()
			fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀", tr>>8, tg>>8, tb>>8, br>>8, bg>>8, bb>>8)
		}
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

func halfBlockSize(srcW, srcH, cols, rows int) (int, int) {
	drawW, drawH := cols, srcH*cols/max(1, srcW)
	if drawH > rows*2 {
		drawH = rows * 2
		drawW = max(1, srcW*drawH/max(1, srcH))
	}
	drawH = max(2, drawH)
	return drawW, drawH + drawH%2
}

// Limit concurrent pixel and scaler scratch buffers across asynchronous previews.
var previewWorkers = make(chan struct{}, 2)

func acquirePreviewWorker() func() {
	previewWorkers <- struct{}{}
	return func() { <-previewWorkers }
}

// PreloadFilePreviewCmd loads an image file off-thread and caches inline preview
// sizes so chat card rendering never performs disk IO during Draw/Update.
func PreloadFilePreviewCmd(path string, sizes ...[2]int) tuiloop.Cmd {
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
	return func() tuiloop.Msg {
		defer acquirePreviewWorker()()
		src, ok := loadOrCachedFileSource(id, path)
		if !ok {
			return nil
		}
		cachedAny := false
		for _, sz := range sizes {
			if sz[0] <= 0 || sz[1] <= 0 {
				continue
			}
			fitImage(id, src, CellSize{Width: 10, Height: 20}, sz[0], sz[1])
			cachedAny = true
		}
		if !cachedAny {
			return nil
		}
		return TransmittedMsg{ID: id}
	}
}

func loadOrCachedFileSource(id, path string) (image.Image, bool) {
	cachedMutex.RLock()
	if src, ok := sourceImages[id]; ok {
		cachedMutex.RUnlock()
		return src, true
	}
	if _, failed := failedImages[id]; failed {
		cachedMutex.RUnlock()
		return nil, false
	}
	cachedMutex.RUnlock()

	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxInlinePreviewFileBytes {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return decodeAndCacheSource(id, data)
}

func encodeKittyVirtualPlacement(buf *bytes.Buffer, id string, src image.Image, cs CellSize, cols, rows int, tmux bool) error {
	if src == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	key := imageKey{id: id, cols: cols, rows: rows}
	effCS := effectiveCellSize(cs)
	fitted := imageutil.Fit(src, cols*effCS.Width, rows*effCS.Height)
	bounds := fitted.Bounds()
	imgWidth := bounds.Dx()
	imgHeight := bounds.Dy()
	kittyCols := max(1, min(cols, (imgWidth+effCS.Width/2)/effCS.Width))
	kittyRows := max(1, min(rows, (imgHeight+effCS.Height/2)/effCS.Height))
	kittyCols = min(kittyCols, maxKittyDiacriticCoord)
	kittyRows = min(kittyRows, maxKittyDiacriticCoord)

	if err := kitty.EncodeGraphics(buf, fitted, &kitty.Options{
		ID:               kittyImageID(key),
		Action:           kitty.TransmitAndPut,
		Transmission:     kitty.Direct,
		Format:           kitty.PNG,
		Columns:          kittyCols,
		Rows:             kittyRows,
		VirtualPlacement: true,
		Quite:            2,
		Chunk:            true,
		ChunkFormatter: func(chunk string) string {
			if tmux {
				return ansi.TmuxPassthrough(chunk)
			}
			return chunk
		},
	}); err != nil {
		return err
	}

	cachedMutex.Lock()
	putCachedImageLocked(key, cachedImage{
		img:       fitted,
		cols:      cols,
		rows:      rows,
		kittyCols: kittyCols,
		kittyRows: kittyRows,
	})
	putKittyTransmittedLocked(key)
	cachedMutex.Unlock()
	return nil
}

// TransmitPreviewBase64Cmd decodes a base64 image off-thread and caches or
// transmits Kitty U=1 virtual placements for the requested bounding boxes.
func TransmitPreviewBase64Cmd(enc Encoding, id, b64Data string, cs CellSize, tmux bool, sizes ...[2]int) tuiloop.Cmd {
	if id == "" || b64Data == "" || len(sizes) == 0 {
		return nil
	}
	if PreviewSizesReady(enc, id, sizes) {
		return nil
	}
	if enc != EncodingKitty {
		return func() tuiloop.Msg {
			defer acquirePreviewWorker()()
			src, ok := decodeOrCachedBase64Source(id, b64Data)
			if !ok {
				return nil
			}
			cachedAny := false
			for _, sz := range sizes {
				if sz[0] <= 0 || sz[1] <= 0 {
					continue
				}
				fitImage(id, src, CellSize{Width: 10, Height: 20}, sz[0], sz[1])
				cachedAny = true
			}
			if !cachedAny {
				return nil
			}
			return TransmittedMsg{ID: id}
		}
	}

	var notifyID string
	return tuiloop.Sequence(
		func() tuiloop.Msg {
			defer acquirePreviewWorker()()
			src, ok := decodeOrCachedBase64Source(id, b64Data)
			if !ok {
				return nil
			}
			var buf bytes.Buffer
			for _, sz := range sizes {
				if sz[0] <= 0 || sz[1] <= 0 || HasKittyTransmitted(id, sz[0], sz[1]) {
					continue
				}
				if err := encodeKittyVirtualPlacement(&buf, id, src, cs, sz[0], sz[1], tmux); err != nil {
					slog.Error("Failed to encode image for kitty graphics", "err", err)
					return nil
				}
			}
			if buf.Len() == 0 {
				return nil
			}
			notifyID = id
			return tuiloop.RawMsg{Msg: buf.String()}
		},
		func() tuiloop.Msg {
			if notifyID == "" {
				return nil
			}
			return TransmittedMsg{ID: notifyID}
		},
	)
}

// TransmitPreviewFileCmd loads an image file off-thread and caches or
// transmits Kitty U=1 virtual placements for the requested bounding boxes.
func TransmitPreviewFileCmd(enc Encoding, path string, cs CellSize, tmux bool, sizes ...[2]int) tuiloop.Cmd {
	if strings.TrimSpace(path) == "" || len(sizes) == 0 {
		return nil
	}
	if enc != EncodingKitty {
		return PreloadFilePreviewCmd(path, sizes...)
	}
	id := "file:" + path
	if PreviewSizesReady(enc, id, sizes) {
		return nil
	}

	var notifyID string
	return tuiloop.Sequence(
		func() tuiloop.Msg {
			defer acquirePreviewWorker()()
			src, ok := loadOrCachedFileSource(id, path)
			if !ok {
				return nil
			}
			var buf bytes.Buffer
			for _, sz := range sizes {
				if sz[0] <= 0 || sz[1] <= 0 || HasKittyTransmitted(id, sz[0], sz[1]) {
					continue
				}
				if err := encodeKittyVirtualPlacement(&buf, id, src, cs, sz[0], sz[1], tmux); err != nil {
					slog.Error("Failed to encode file image for kitty graphics", "err", err)
					return nil
				}
			}
			if buf.Len() == 0 {
				return nil
			}
			notifyID = id
			return tuiloop.RawMsg{Msg: buf.String()}
		},
		func() tuiloop.Msg {
			if notifyID == "" {
				return nil
			}
			return TransmittedMsg{ID: notifyID}
		},
	)
}

func decodeOrCachedBase64Source(id, b64Data string) (image.Image, bool) {
	cachedMutex.RLock()
	if src, ok := sourceImages[id]; ok {
		cachedMutex.RUnlock()
		return src, true
	}
	if _, failed := failedImages[id]; failed {
		cachedMutex.RUnlock()
		return nil, false
	}
	cachedMutex.RUnlock()

	raw, err := base64.StdEncoding.DecodeString(b64Data)
	if err != nil {
		cachedMutex.Lock()
		putFailedImageLocked(id)
		cachedMutex.Unlock()
		return nil, false
	}
	return decodeAndCacheSource(id, raw)
}

func PreviewSizesReady(enc Encoding, id string, sizes [][2]int) bool {
	for _, sz := range sizes {
		if sz[0] <= 0 || sz[1] <= 0 {
			continue
		}
		if enc == EncodingKitty {
			if !HasKittyTransmitted(id, sz[0], sz[1]) {
				return false
			}
		} else {
			if !HasTransmitted(id, sz[0], sz[1]) {
				return false
			}
		}
	}
	return true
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

	effCS := effectiveCellSize(cs)
	maxWidth := cols * effCS.Width
	maxHeight := rows * effCS.Height

	img = imageutil.Fit(img, maxWidth, maxHeight)

	cachedMutex.Lock()
	putCachedImageLocked(key, cachedImage{
		img:  img,
		cols: cols,
		rows: rows,
	})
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
func (e Encoding) Transmit(id string, img image.Image, cs CellSize, cols, rows int, tmux bool) tuiloop.Cmd {
	if img == nil {
		return nil
	}

	key := imageKey{id: id, cols: cols, rows: rows}

	cachedMutex.RLock()
	_, ok := cachedImages[key]
	isKitty := kittyTransmitted[key]
	cachedMutex.RUnlock()
	if (e == EncodingKitty && isKitty) || (e != EncodingKitty && ok) {
		return nil
	}

	if e != EncodingKitty {
		return func() tuiloop.Msg {
			src := cacheSourceImage(id, img)
			cachedMutex.Lock()
			putCachedImageLocked(key, cachedImage{
				img:  src,
				cols: cols,
				rows: rows,
			})
			cachedMutex.Unlock()
			return TransmittedMsg{ID: key.ID()}
		}
	}

	var transmittedID string
	return tuiloop.Sequence(
		func() tuiloop.Msg {
			src := cacheSourceImage(id, img)
			var buf bytes.Buffer
			if err := encodeKittyVirtualPlacement(&buf, id, src, cs, cols, rows, tmux); err != nil {
				slog.Error("Failed to encode image for kitty graphics", "err", err)
				return util.InfoMsg{
					Type: util.InfoTypeError,
					Msg:  "failed to encode image",
				}
			}
			transmittedID = key.ID()
			return tuiloop.RawMsg{Msg: buf.String()}
		},
		func() tuiloop.Msg {
			if transmittedID == "" {
				return nil
			}
			return TransmittedMsg{ID: transmittedID}
		},
	)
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
		return renderHalfBlocks(img, cols, rows)
	case EncodingKitty:
		drawCols, drawRows := cols, rows
		if cached.kittyCols > 0 && cached.kittyRows > 0 {
			drawCols = min(cols, cached.kittyCols)
			drawRows = min(rows, cached.kittyRows)
		}
		drawCols = min(drawCols, maxKittyDiacriticCoord)
		drawRows = min(drawRows, maxKittyDiacriticCoord)
		if drawCols <= 0 || drawRows <= 0 {
			return ""
		}

		imgID := kittyImageID(key)
		fg := color.RGBA{
			R: uint8((imgID >> 16) & 0xff), //nolint:gosec
			G: uint8((imgID >> 8) & 0xff),  //nolint:gosec
			B: uint8(imgID & 0xff),         //nolint:gosec
			A: 0xff,
		}
		fgStyle := ansi.NewStyle().ForegroundColor(fg).String()

		var buf bytes.Buffer
		for y := range drawRows {
			buf.WriteString(fgStyle)
			rowDiacritic := kitty.Diacritic(y)
			for x := range drawCols {
				buf.WriteRune(kitty.Placeholder)
				buf.WriteRune(rowDiacritic)
				buf.WriteRune(kitty.Diacritic(x))
			}
			// Reset foreground color only so surrounding panel background is preserved.
			buf.WriteString("\x1b[39m")
			if y < drawRows-1 {
				buf.WriteByte('\n')
			}
		}

		return buf.String()

	default:
		return ""
	}
}
