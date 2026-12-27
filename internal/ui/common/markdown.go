package common

import (
	"image/color"
	"sync"

	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/example-git/crux/foundation/mdrender"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/ui/xchroma"
)

const formatterName = "crux"

func init() {
	// NOTE: Glamour does not offer us an option to pass the formatter
	// implementation directly. We need to register and use by name.
	var zero color.Color
	formatters.Register(formatterName, xchroma.Formatter(zero, nil))
}

// mdCacheMu guards mdCache and quietMDCache.
//
// Lock ordering: when both mdCacheMu and rendererLocksMu are
// needed (only in InvalidateMarkdownRendererCache), acquire
// mdCacheMu FIRST, then rendererLocksMu. No other call site may
// hold rendererLocksMu while acquiring mdCacheMu.
var (
	mdCacheMu       sync.Mutex
	mdCache         = map[int]*mdrender.TermRenderer{}
	quietMDCache    = map[int]*mdrender.TermRenderer{}
	thinkingMDCache = map[int]*mdrender.TermRenderer{}
)

// MarkdownRenderer returns a glamour [mdrender.TermRenderer] configured with
// the given styles and width. Renderers are memoized per width and shared
// across callers; call InvalidateMarkdownRendererCache when the active
// styles change.
//
// The returned renderer is NOT safe for concurrent Render calls
// (goldmark's BlockStack carries state across the public Render
// API). Crux's TUI is single-threaded so production never
// contends, but parallel callers (most notably parallel tests)
// must serialize via [LockMarkdownRenderer]. Treat the renderer
// as effectively pinned to one goroutine at a time.
func MarkdownRenderer(sty *styles.Styles, width int) *mdrender.TermRenderer {
	mdCacheMu.Lock()
	defer mdCacheMu.Unlock()
	if r, ok := mdCache[width]; ok {
		return r
	}
	r, _ := mdrender.NewTermRenderer(
		mdrender.WithStyles(sty.Markdown),
		mdrender.WithWordWrap(width),
		mdrender.WithChromaFormatter(formatterName),
	)
	mdCache[width] = r
	return r
}

// QuietMarkdownRenderer returns a glamour [mdrender.TermRenderer] with no colors
// (plain text with structure) and the given width. Renderers are memoized per
// width and shared across callers. Same concurrency contract as
// [MarkdownRenderer]: serialize via [LockMarkdownRenderer].
func QuietMarkdownRenderer(sty *styles.Styles, width int) *mdrender.TermRenderer {
	mdCacheMu.Lock()
	defer mdCacheMu.Unlock()
	if r, ok := quietMDCache[width]; ok {
		return r
	}
	r, _ := mdrender.NewTermRenderer(
		mdrender.WithStyles(sty.QuietMarkdown),
		mdrender.WithWordWrap(width),
		mdrender.WithChromaFormatter(formatterName),
	)
	quietMDCache[width] = r
	return r
}

func ThinkingMarkdownRenderer(sty *styles.Styles, width int) *mdrender.TermRenderer {
	mdCacheMu.Lock()
	defer mdCacheMu.Unlock()
	if r, ok := thinkingMDCache[width]; ok {
		return r
	}
	r, _ := mdrender.NewTermRenderer(
		mdrender.WithStyles(sty.ThinkingMarkdown),
		mdrender.WithWordWrap(width),
		mdrender.WithChromaFormatter(formatterName),
	)
	thinkingMDCache[width] = r
	return r
}

// InvalidateMarkdownRendererCache drops every cached renderer
// AND every per-renderer mutex in a single atomic critical
// section so the two maps cannot disagree mid-toggle. Call this
// whenever the active styles change so subsequent renderers
// pick up the new ansi.StyleConfig.
//
// Existing holders of an old mutex (mid-Render goroutines) keep
// their reference safely; new renderers minted after the
// invalidation get freshly minted mutexes.
//
// Lock ordering: mdCacheMu is acquired first, then
// rendererLocksMu — see the comments on each mutex.
func InvalidateMarkdownRendererCache() {
	mdCacheMu.Lock()
	defer mdCacheMu.Unlock()
	rendererLocksMu.Lock()
	defer rendererLocksMu.Unlock()

	mdCache = map[int]*mdrender.TermRenderer{}
	quietMDCache = map[int]*mdrender.TermRenderer{}
	thinkingMDCache = map[int]*mdrender.TermRenderer{}
	rendererLocks = map[*mdrender.TermRenderer]*sync.Mutex{}
}

// rendererLocksMu guards rendererLocks. We key per-renderer
// mutexes by pointer so the lock granularity matches the
// renderer cache granularity (one mutex per (width, palette)
// renderer instance, not one mutex for the entire cache).
//
// Lock ordering: when both mdCacheMu and rendererLocksMu are
// needed (only in InvalidateMarkdownRendererCache), acquire
// mdCacheMu FIRST, then rendererLocksMu.
var (
	rendererLocksMu sync.Mutex
	rendererLocks   = map[*mdrender.TermRenderer]*sync.Mutex{}
)

// LockMarkdownRenderer returns the per-renderer mutex used to
// serialize concurrent Render calls on a shared
// [mdrender.TermRenderer] instance. The returned [*sync.Mutex] is
// stable for the lifetime of the renderer (i.e. until
// [InvalidateMarkdownRendererCache] is called).
//
// Callers that issue more than one Render call in the same
// logical operation should hold the mutex for the entire
// sequence so other goroutines do not interleave their own
// Render calls and corrupt the renderer state. F8's
// streamingMarkdown is the immediate consumer; other call
// sites that today issue exactly one Render call per item
// render are safe without locking under the single-threaded
// TUI Update loop, but should adopt this lock if they ever run
// in parallel (e.g. background prerender workers).
func LockMarkdownRenderer(r *mdrender.TermRenderer) *sync.Mutex {
	rendererLocksMu.Lock()
	defer rendererLocksMu.Unlock()
	if mu, ok := rendererLocks[r]; ok {
		return mu
	}
	mu := &sync.Mutex{}
	rendererLocks[r] = mu
	return mu
}
