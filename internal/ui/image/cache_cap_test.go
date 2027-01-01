package image

import (
	"fmt"
	stdimage "image"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreviewByteBudgetsEvictBeforeCountLimits(t *testing.T) {
	ResetCache()
	t.Cleanup(ResetCache)
	cachedMutex.Lock()
	defer cachedMutex.Unlock()
	// Reuse backing storage; each cache key is charged for its own image.
	img := stdimage.NewGray(stdimage.Rect(0, 0, 2048, 2048))
	first := imageKey{id: "0", cols: 4, rows: 2}
	for i := range maxSourceBytes/len(img.Pix) + 1 {
		key := imageKey{id: fmt.Sprint(i), cols: 4, rows: 2}
		putSourceImageLocked(key.id, img)
		putCachedImageLocked(key, cachedImage{img: img})
		putKittyTransmittedLocked(key)
	}
	require.NotContains(t, sourceImages, first.id)
	require.NotContains(t, cachedImages, first)
	require.NotContains(t, kittyTransmitted, first)
	require.Equal(t, maxSourceBytes/len(img.Pix), len(sourceImages))
	require.Equal(t, maxPreviewBytes/len(img.Pix), len(cachedImages))
}

func TestImageCachesRemainBounded(t *testing.T) {
	ResetCache()
	t.Cleanup(ResetCache)

	img := stdimage.NewRGBA(stdimage.Rect(0, 0, 16, 16))
	for i := range maxCachedSourceImages + 10 {
		id := fmt.Sprintf("img-%d", i)
		cacheSourceImage(id, img)
		fitImage(id, img, CellSize{Width: 10, Height: 20}, 4, 2)
		cachedMutex.Lock()
		putKittyTransmittedLocked(imageKey{id: id, cols: 4, rows: 2})
		putFailedImageLocked(fmt.Sprintf("bad-%d", i))
		cachedMutex.Unlock()
	}

	cachedMutex.RLock()
	defer cachedMutex.RUnlock()
	require.LessOrEqual(t, len(sourceImages), maxCachedSourceImages)
	require.LessOrEqual(t, len(cachedImages), maxCachedPreviewImages)
	require.LessOrEqual(t, len(kittyTransmitted), maxKittyTransmitted)
	require.LessOrEqual(t, len(failedImages), maxFailedImages)
}
