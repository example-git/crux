package chat

import (
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/ui/anim"
	"github.com/example-git/crux/internal/ui/attachments"
	"github.com/example-git/crux/internal/ui/brand"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/list"
	"github.com/example-git/crux/internal/ui/styles"
)

// MessageLeftPaddingTotal is the total width that is taken up by the border +
// padding. We also cap the width so text is readable to the maxTextWidth(120).
const MessageLeftPaddingTotal = 2

// maxTextWidth is the maximum width text messages can be
const maxTextWidth = 120

// Identifiable is an interface for items that can provide a unique identifier.
type Identifiable interface {
	ID() string
}

// Animatable is an interface for items that support animation.
type Animatable interface {
	StartAnimation() tuiloop.Cmd
	Animate(msg anim.StepMsg) tuiloop.Cmd
}

// Expandable is an interface for items that can be expanded or collapsed.
type Expandable interface {
	// ToggleExpanded toggles the expanded state of the item. It returns
	// whether the item is now expanded.
	ToggleExpanded() bool
}

// KeyEventHandler is an interface for items that can handle key events.
type KeyEventHandler interface {
	HandleKeyEvent(key tuiloop.KeyMsg) (bool, tuiloop.Cmd)
}

// MessageItem represents a [message.Message] item that can be displayed in the
// UI and be part of a [list.List] identifiable by a unique ID.
type MessageItem interface {
	list.Item
	list.RawRenderable
	Identifiable
}

// HighlightableMessageItem is a message item that supports highlighting.
type HighlightableMessageItem interface {
	MessageItem
	list.Highlightable
}

// FocusableMessageItem is a message item that supports focus.
type FocusableMessageItem interface {
	MessageItem
	list.Focusable
}

// SendMsg represents a message to send a chat message.
type SendMsg struct {
	Text        string
	Attachments []message.Attachment
}

// SearchHighlightSpan represents a single-line transcript search match span
// in 0-based RawRender content coordinates.
type SearchHighlightSpan struct {
	Line        int
	StartCol    int
	EndCol      int
	ItemIdx     int
	NeedsExpand bool
}

// SearchHighlightable is implemented by chat items that can highlight multiple
// transcript search matches with distinct passive and active styles.
type SearchHighlightable interface {
	SetSearchHighlights(spans []SearchHighlightSpan, selected int, passive, active termbuf.Style) bool
}

// SearchExpandable is implemented by collapsible chat items whose hidden
// content can be searched and auto-expanded when a match is focused.
type SearchExpandable interface {
	IsExpanded() bool
	SetExpanded(expanded bool)
	RawRenderExpanded(width int) string
}

type highlightableMessageItem struct {
	// version is the parent item's version counter. SetHighlight
	// bumps it on every observable change so the F6 list memo and
	// any frozen entry get invalidated when a selection drag enters
	// or leaves the item.
	version *list.Versioned

	startLine          int
	startCol           int
	endLine            int
	endCol             int
	defaultHighlighter list.Highlighter
	highlighter        list.Highlighter

	searchSpans        []SearchHighlightSpan
	searchSelected     int
	searchPassiveStyle termbuf.Style
	searchActiveStyle  termbuf.Style
}

var (
	_ list.Highlightable  = (*highlightableMessageItem)(nil)
	_ SearchHighlightable = (*highlightableMessageItem)(nil)
)

// SetCustomHighlighter temporarily overrides the highlight style (for example
// during in-transcript search). Passing nil restores the default selection style.
func (h *highlightableMessageItem) SetCustomHighlighter(custom list.Highlighter) {
	if custom == nil {
		h.highlighter = h.defaultHighlighter
	} else {
		h.highlighter = custom
	}
	if h.version != nil {
		h.version.Bump()
	}
}

// SetSearchHighlights updates multi-span search highlights on this item,
// bumping the item version only when the spans actually change.
func (h *highlightableMessageItem) SetSearchHighlights(spans []SearchHighlightSpan, selected int, passive, active termbuf.Style) bool {
	if len(spans) == 0 && len(h.searchSpans) == 0 {
		return false
	}
	// Coordinates are immutable for the lifetime of a search. Navigation
	// changes only the active offset, not the shared result slice.
	if len(spans) == len(h.searchSpans) && &spans[0] == &h.searchSpans[0] &&
		h.searchSelected == selected && h.searchPassiveStyle == passive && h.searchActiveStyle == active {
		return false
	}
	h.searchSpans = spans
	h.searchSelected = selected
	h.searchPassiveStyle = passive
	h.searchActiveStyle = active
	if h.version != nil {
		h.version.Bump()
	}
	return true
}

// isHighlighted returns true if the item has a highlight range or search spans set.
func (h *highlightableMessageItem) isHighlighted() bool {
	return h.startLine != -1 || h.endLine != -1 || len(h.searchSpans) > 0
}

// renderHighlighted highlights the content if necessary.
func (h *highlightableMessageItem) renderHighlighted(content string, width, height int) string {
	if h.startLine != -1 || h.endLine != -1 {
		area := image.Rect(0, 0, width, height)
		return list.Highlight(content, area, h.startLine, h.startCol, h.endLine, h.endCol, h.highlighter)
	}
	if len(h.searchSpans) > 0 {
		area := image.Rect(0, 0, width, height)
		spans := make([]list.HighlightSpan, 0, len(h.searchSpans))
		for i, s := range h.searchSpans {
			if s.EndCol <= s.StartCol {
				continue
			}
			st := h.searchPassiveStyle
			if i == h.searchSelected {
				st = h.searchActiveStyle
			}
			spans = append(spans, list.HighlightSpan{
				Line:     s.Line,
				StartCol: s.StartCol,
				EndCol:   s.EndCol,
				Style:    st,
			})
		}
		return list.HighlightSpans(content, area, spans)
	}
	return content
}

// SetHighlight implements list.Highlightable.
func (h *highlightableMessageItem) SetHighlight(startLine int, startCol int, endLine int, endCol int) {
	// Adjust columns for the style's left inset (border + padding) since we
	// highlight the content only.
	offset := MessageLeftPaddingTotal
	newStartCol := max(0, startCol-offset)
	newEndCol := endCol
	if endCol >= 0 {
		newEndCol = max(0, endCol-offset)
	}
	if startLine == endLine && newStartCol == newEndCol {
		startLine, newStartCol, endLine, newEndCol = -1, -1, -1, -1
	}
	if h.startLine == startLine && h.startCol == newStartCol && h.endLine == endLine && h.endCol == newEndCol {
		return
	}
	h.startLine = startLine
	h.startCol = newStartCol
	h.endLine = endLine
	h.endCol = newEndCol
	if h.version != nil {
		h.version.Bump()
	}
}

// Highlight implements list.Highlightable.
func (h *highlightableMessageItem) Highlight() (startLine int, startCol int, endLine int, endCol int) {
	return h.startLine, h.startCol, h.endLine, h.endCol
}

func defaultHighlighter(sty *styles.Styles, v *list.Versioned) *highlightableMessageItem {
	hl := list.ToHighlighter(sty.TextSelection)
	return &highlightableMessageItem{
		version:            v,
		startLine:          -1,
		startCol:           -1,
		endLine:            -1,
		endCol:             -1,
		defaultHighlighter: hl,
		highlighter:        hl,
	}
}

// cacheClearable is implemented by message items that cache rendered
// output and can be asked to drop the cache.
type cacheClearable interface {
	clearCache()
}

// ClearItemCaches drops any cached rendered output on each item so the
// next render uses the current styles. It also bumps each item's
// version so the F6 list-level memo invalidates frozen entries on
// the next render.
func ClearItemCaches(items []MessageItem) {
	for _, item := range items {
		if cc, ok := item.(cacheClearable); ok {
			cc.clearCache()
		}
		if v, ok := item.(interface{ Bump() }); ok {
			v.Bump()
		}
	}
}

// cachedMessageItem caches rendered message content to avoid re-rendering.
//
// This should be used by any message that can store a cached version of its render. e.x user,assistant... and so on
//
// THOUGHT(kujtim): we should consider if its efficient to store the render for different widths
// the issue with that could be memory usage
type cachedMessageItem struct {
	// rendered is the cached rendered string
	rendered string
	// width and height are the dimensions of the cached render
	width  int
	height int

	// prefixedRendered caches the per-line-prefixed Render output (the
	// result of splitting RawRender by newlines and prepending a focus
	// or selection prefix to every line). Items rebuild this every
	// frame today; caching it keyed by (prefixedWidth, prefixedKey)
	// turns Render into a pointer return when item state is stable.
	//
	// Invalidation lives in clearCache; callers must additionally
	// bypass this cache whenever the prefixed output would not be
	// stable (spinner ticks, active highlight ranges) by not calling
	// setCachedPrefixedRender for those frames.
	prefixedRendered string
	prefixedWidth    int
	prefixedKey      uint64
}

// getCachedRender returns the cached render if it exists for the given width.
func (c *cachedMessageItem) getCachedRender(width int) (string, int, bool) {
	if c.width == width && c.rendered != "" {
		return c.rendered, c.height, true
	}
	return "", 0, false
}

// setCachedRender sets the cached render.
func (c *cachedMessageItem) setCachedRender(rendered string, width, height int) {
	c.rendered = rendered
	c.width = width
	c.height = height
}

// getCachedPrefixedRender returns the cached prefixed render if it exists
// for the given (width, key). The key encodes any state that changes the
// per-line prefix (focused/blurred, compact, ...).
func (c *cachedMessageItem) getCachedPrefixedRender(width int, key uint64) (string, bool) {
	if c.prefixedRendered != "" && c.prefixedWidth == width && c.prefixedKey == key {
		return c.prefixedRendered, true
	}
	return "", false
}

// setCachedPrefixedRender stores the cached prefixed render.
func (c *cachedMessageItem) setCachedPrefixedRender(rendered string, width int, key uint64) {
	c.prefixedRendered = rendered
	c.prefixedWidth = width
	c.prefixedKey = key
}

func (c *cachedMessageItem) RenderCacheBytes() int {
	return len(c.rendered) + len(c.prefixedRendered)
}

func (c *cachedMessageItem) ReleaseRenderCache() {
	c.clearCache()
}

// clearCache clears the cached render.
func (c *cachedMessageItem) clearCache() {
	c.rendered = ""
	c.width = 0
	c.height = 0
	c.prefixedRendered = ""
	c.prefixedWidth = 0
	c.prefixedKey = 0
}

// focusableMessageItem is a base struct for message items that can be focused.
type focusableMessageItem struct {
	// version is the parent item's version counter. SetFocused
	// bumps it whenever focus actually flips so the F6 list memo
	// invalidates the per-line focus prefix.
	version *list.Versioned
	focused bool
}

// newFocusableMessageItem returns a focusableMessageItem wired to the
// shared version counter.
func newFocusableMessageItem(v *list.Versioned) *focusableMessageItem {
	return &focusableMessageItem{version: v}
}

// SetFocused implements MessageItem.
func (f *focusableMessageItem) SetFocused(focused bool) {
	if f.focused == focused {
		return
	}
	f.focused = focused
	if f.version != nil {
		f.version.Bump()
	}
}

// AssistantInfoID returns a stable ID for assistant info items.
func AssistantInfoID(messageID string) string {
	return fmt.Sprintf("%s:assistant-info", messageID)
}

// AssistantInfoItem renders model info and response time after assistant completes.
type AssistantInfoItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem

	id                  string
	message             *message.Message
	sty                 *styles.Styles
	cfg                 *config.Config
	lastUserMessageTime time.Time
}

// NewAssistantInfoItem creates a new AssistantInfoItem.
func NewAssistantInfoItem(sty *styles.Styles, message *message.Message, cfg *config.Config, lastUserMessageTime time.Time) MessageItem {
	v := list.NewVersioned()
	return &AssistantInfoItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		id:                       AssistantInfoID(message.ID),
		message:                  message,
		sty:                      sty,
		cfg:                      cfg,
		lastUserMessageTime:      lastUserMessageTime,
	}
}

// Finished implements list.Item. Assistant info blocks render a fixed
// model/duration footer once the assistant turn finishes; the data
// is immutable after construction so the entry is safe to freeze.
func (a *AssistantInfoItem) Finished() bool {
	return true
}

// ID implements MessageItem.
func (a *AssistantInfoItem) ID() string {
	return a.id
}

// RawRender implements MessageItem.
func (a *AssistantInfoItem) RawRender(width int) string {
	innerWidth := max(0, width-MessageLeftPaddingTotal)
	content, height, ok := a.getCachedRender(innerWidth)
	if !ok {
		content = a.renderContent(innerWidth)
		height = termstyle.Height(content)
		a.setCachedRender(content, innerWidth, height)
	}
	return a.renderHighlighted(content, innerWidth, height)
}

// Render implements MessageItem.
func (a *AssistantInfoItem) Render(width int) string {
	// AssistantInfoItem uses a single, state-independent prefix; key 0
	// is sufficient. Bypass the prefix cache while a highlight is active.
	useCache := !a.isHighlighted()
	if useCache {
		if cached, ok := a.getCachedPrefixedRender(width, 0); ok {
			return cached
		}
	}
	prefix := a.sty.Messages.SectionHeader.Render()
	lines := strings.Split(a.RawRender(width), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	out := strings.Join(lines, "\n")
	if useCache {
		a.setCachedPrefixedRender(out, width, 0)
	}
	return out
}

func (a *AssistantInfoItem) renderContent(width int) string {
	finishData := a.message.FinishPart()
	if finishData == nil {
		return ""
	}
	finishTime := time.Unix(finishData.Time, 0)
	duration := finishTime.Sub(a.lastUserMessageTime)
	infoMsg := a.sty.Messages.AssistantInfoDuration.Render(fmt.Sprintf("in %s", duration))
	icon := a.sty.Messages.AssistantInfoIcon.Render(styles.ModelIcon)
	model := a.cfg.GetModel(a.message.Provider, a.message.Model)
	if model == nil {
		model = &catalog.Model{Name: "Unknown Model"}
	}
	modelFormatted := a.sty.Messages.AssistantInfoModel.Render(model.Name)
	providerName := a.message.Provider
	if providerConfig, ok := a.cfg.Providers.Get(a.message.Provider); ok {
		providerName = providerConfig.Name
	}
	providerStyle := a.sty.Messages.AssistantInfoProvider
	if providerBrand := brand.ForProvider(a.message.Provider); providerBrand != nil {
		providerStyle = providerStyle.Foreground(providerBrand.Accent)
	}
	provider := providerStyle.Render(fmt.Sprintf("via %s", providerName))
	assistant := fmt.Sprintf("%s %s %s %s", icon, modelFormatted, provider, infoMsg)
	return common.Section(a.sty, assistant, width)
}

// cappedMessageWidth returns the maximum width for message content for readability.
func cappedMessageWidth(availableWidth int) int {
	return min(availableWidth-MessageLeftPaddingTotal, maxTextWidth)
}

// ExtractMessageItems extracts [MessageItem]s from a [message.Message]. It
// returns all parts of the message as [MessageItem]s.
//
// For assistant messages with tool calls, pass a toolResults map to link results.
// Use BuildToolResultMap to create this map from all messages in a session.
func ExtractMessageItems(sty *styles.Styles, msg *message.Message, toolResults map[string]message.ToolResult, workingDir string) []MessageItem {
	switch msg.Role {
	case message.User:
		if item, ok := newTaskNotificationMessageItem(sty, msg); ok {
			return []MessageItem{item}
		}
		// Reconstruct shell command items from ShellCommand parts.
		var items []MessageItem
		for _, part := range msg.Parts {
			if sc, ok := part.(message.ShellCommand); ok {
				items = append(items, NewShellItem(sty, sc.Command, sc.Output, sc.ExitCode))
			}
		}
		if len(items) > 0 {
			return items
		}
		r := attachments.NewRenderer(
			sty.Attachments.Normal,
			sty.Attachments.Deleting,
			sty.Attachments.Image,
			sty.Attachments.Text,
			sty.Attachments.Skill,
			sty.Attachments.Remove,
		)
		return []MessageItem{NewUserMessageItem(sty, msg, r)}
	case message.Assistant:
		var items []MessageItem
		if ShouldRenderAssistantMessage(msg) {
			items = append(items, NewAssistantMessageItem(sty, msg))
		}
		for _, tc := range msg.ToolCalls() {
			var result *message.ToolResult
			if tr, ok := toolResults[tc.ID]; ok {
				result = &tr
			}
			items = append(items, NewToolMessageItem(
				sty,
				msg.ID,
				tc,
				result,
				msg.FinishReason() == message.FinishReasonCanceled,
				workingDir,
			))
		}
		return items
	}
	return []MessageItem{}
}

// ShouldRenderAssistantMessage determines if an assistant message should be rendered
//
// In some cases the assistant message only has tools so we do not want to render an
// empty message.
func ShouldRenderAssistantMessage(msg *message.Message) bool {
	content := strings.TrimSpace(msg.Content().Text)
	thinking := strings.TrimSpace(msg.ReasoningContent().Thinking)
	isCancelled := msg.FinishReason() == message.FinishReasonCanceled
	hasToolCalls := len(msg.ToolCalls()) > 0
	return !hasToolCalls || content != "" || thinking != "" || msg.IsThinking() || msg.IsErrorLike() || isCancelled
}

// BuildToolResultMap creates a map of tool call IDs to their results from a list of messages.
// Tool result messages (role == message.Tool) contain the results that should be linked
// to tool calls in assistant messages.
func BuildToolResultMap(messages []*message.Message) map[string]message.ToolResult {
	resultMap := make(map[string]message.ToolResult)
	for _, msg := range messages {
		if msg.Role == message.Tool {
			for _, result := range msg.ToolResults() {
				if result.ToolCallID != "" {
					resultMap[result.ToolCallID] = result
				}
			}
		}
	}
	return resultMap
}
