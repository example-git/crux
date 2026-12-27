package image

import (
	"fmt"
	stdimage "image"
	"testing"

	"github.com/stretchr/testify/require"
)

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
