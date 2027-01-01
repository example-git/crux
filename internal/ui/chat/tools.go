package chat

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/termstyle/tree"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/diff"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/hooks"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/redact"
	"github.com/example-git/crux/internal/stringext"
	"github.com/example-git/crux/internal/ui/anim"
	"github.com/example-git/crux/internal/ui/common"
	fimage "github.com/example-git/crux/internal/ui/image"
	"github.com/example-git/crux/internal/ui/list"
	"github.com/example-git/crux/internal/ui/styles"
)

// responseContextHeight limits the number of lines displayed in tool output.
const responseContextHeight = 10

// ToolStatus represents the current state of a tool call.
type ToolStatus int

const (
	ToolStatusAwaitingPermission ToolStatus = iota
	ToolStatusRunning
	ToolStatusSuccess
	ToolStatusError
	ToolStatusCanceled
)

// ToolMessageItem represents a tool call message in the chat UI.
type ToolMessageItem interface {
	MessageItem

	ToolCall() message.ToolCall
	SetToolCall(tc message.ToolCall)
	Result() *message.ToolResult
	SetResult(res *message.ToolResult)
	MessageID() string
	SetMessageID(id string)
	SetStatus(status ToolStatus)
	Status() ToolStatus
}

// Compactable is an interface for tool items that can render in a compacted mode.
// When compact mode is enabled, tools render as a compact single-line header.
type Compactable interface {
	SetCompact(compact bool)
}

// SpinningState contains the state passed to SpinningFunc for custom spinning logic.
type SpinningState struct {
	ToolCall message.ToolCall
	Result   *message.ToolResult
	Status   ToolStatus
}

// IsCanceled returns true if the tool status is canceled.
func (s *SpinningState) IsCanceled() bool {
	return s.Status == ToolStatusCanceled
}

// HasResult returns true if the result is not nil.
func (s *SpinningState) HasResult() bool {
	return s.Result != nil
}

// SpinningFunc is a function type for custom spinning logic.
// Returns true if the tool should show the spinning animation.
type SpinningFunc func(state SpinningState) bool

// DefaultToolRenderContext implements the default [ToolRenderer] interface.
type DefaultToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (d *DefaultToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	return "TODO: Implement Tool Renderer For: " + opts.ToolCall.Name
}

// ToolRenderOpts contains the data needed to render a tool call.
type ToolRenderOpts struct {
	ToolCall        message.ToolCall
	Result          *message.ToolResult
	Anim            *anim.Anim
	ExpandedContent bool
	Compact         bool
	IsSpinning      bool
	Status          ToolStatus
	measureOnly     bool
}

// IsPending returns true if the tool call is still pending (not finished and
// not canceled).
func (o *ToolRenderOpts) IsPending() bool {
	return !o.ToolCall.Finished && !o.IsCanceled()
}

// IsCanceled returns true if the tool status is canceled.
func (o *ToolRenderOpts) IsCanceled() bool {
	return o.Status == ToolStatusCanceled
}

// HasResult returns true if the result is not nil.
func (o *ToolRenderOpts) HasResult() bool {
	return o.Result != nil
}

// HasEmptyResult returns true if the result is nil or has empty content.
func (o *ToolRenderOpts) HasEmptyResult() bool {
	return o.Result == nil || o.Result.Content == ""
}

// ToolRenderer represents an interface for rendering tool calls.
type ToolRenderer interface {
	RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string
}

// ToolRendererFunc is a function type that implements the [ToolRenderer] interface.
type ToolRendererFunc func(sty *styles.Styles, width int, opts *ToolRenderOpts) string

// RenderTool implements the ToolRenderer interface.
func (f ToolRendererFunc) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	return f(sty, width, opts)
}

// baseToolMessageItem represents a tool call message that can be displayed in the UI.
type baseToolMessageItem struct {
	*list.Versioned
	*highlightableMessageItem
	*cachedMessageItem
	*focusableMessageItem

	toolRenderer ToolRenderer
	toolCall     message.ToolCall
	result       *message.ToolResult
	messageID    string
	status       ToolStatus
	// we use this so we can efficiently cache
	// tools that have a capped width (e.x bash.. and others)
	hasCappedWidth bool
	// isCompact indicates this tool should render in compact mode.
	isCompact bool
	// spinningFunc allows tools to override the default spinning logic.
	// If nil, uses the default: !toolCall.Finished && !canceled.
	spinningFunc SpinningFunc

	sty             *styles.Styles
	anim            *anim.Anim
	expandedContent bool
}

var _ Expandable = (*baseToolMessageItem)(nil)

// newBaseToolMessageItem is the internal constructor for base tool message items.
func newBaseToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	toolRenderer ToolRenderer,
	canceled bool,
) *baseToolMessageItem {
	// we only do full width for diffs (as far as I know)
	hasCappedWidth := toolCall.Name != tools.EditToolName && toolCall.Name != tools.MultiEditToolName

	status := ToolStatusRunning
	if canceled {
		status = ToolStatusCanceled
	}

	v := list.NewVersioned()
	t := &baseToolMessageItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		cachedMessageItem:        &cachedMessageItem{},
		focusableMessageItem:     newFocusableMessageItem(v),
		sty:                      sty,
		toolRenderer:             toolRenderer,
		toolCall:                 toolCall,
		result:                   result,
		status:                   status,
		hasCappedWidth:           hasCappedWidth,
	}
	t.anim = anim.New(anim.Settings{
		ID:          toolCall.ID,
		Size:        15,
		GradColorA:  sty.WorkingGradFromColor,
		GradColorB:  sty.WorkingGradToColor,
		LabelColor:  sty.WorkingLabelColor,
		CycleColors: true,
	})

	return t
}

// NewToolMessageItem creates a new [ToolMessageItem] based on the tool call name.
//
// It returns a specific tool message item type if implemented, otherwise it
// returns a generic tool message item. The messageID is the ID of the assistant
// message containing this tool call.
func NewToolMessageItem(
	sty *styles.Styles,
	messageID string,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
	workingDir string,
) ToolMessageItem {
	var item ToolMessageItem
	switch toolCall.Name {
	case tools.BashToolName:
		item = NewBashToolMessageItem(sty, toolCall, result, canceled, workingDir)
	case tools.JQToolName:
		item = NewJQToolMessageItem(sty, toolCall, result, canceled)
	case tools.JobOutputToolName:
		item = NewJobOutputToolMessageItem(sty, toolCall, result, canceled)
	case tools.JobKillToolName:
		item = NewJobKillToolMessageItem(sty, toolCall, result, canceled)
	case tools.ViewToolName:
		item = NewViewToolMessageItem(sty, toolCall, result, canceled)
	case tools.WriteToolName:
		item = NewWriteToolMessageItem(sty, toolCall, result, canceled)
	case tools.EditToolName:
		item = NewEditToolMessageItem(sty, toolCall, result, canceled)
	case tools.MultiEditToolName:
		item = NewMultiEditToolMessageItem(sty, toolCall, result, canceled)
	case tools.SearchToolName:
		item = NewSearchToolMessageItem(sty, toolCall, result, canceled, workingDir)
	case tools.LSToolName:
		item = NewLSToolMessageItem(sty, toolCall, result, canceled)
	case tools.SkillLoadToolName:
		item = newBaseToolMessageItem(sty, toolCall, result, &skillLoadRenderContext{}, canceled)
	case tools.DownloadToolName:
		item = NewDownloadToolMessageItem(sty, toolCall, result, canceled)
	case tools.ImagegenToolName:
		item = newImagegenToolMessageItem(sty, toolCall, result, canceled)
	case tools.FetchToolName:
		item = NewFetchToolMessageItem(sty, toolCall, result, canceled)
	case tools.SourcegraphToolName:
		item = NewSourcegraphToolMessageItem(sty, toolCall, result, canceled)
	case tools.CodebaseSearchToolName:
		item = newCodebaseSearchToolMessageItem(sty, toolCall, result, canceled)
	case tools.DiagnosticsToolName:
		item = NewDiagnosticsToolMessageItem(sty, toolCall, result, canceled)
	case tools.TrafficLogsToolName:
		item = NewTrafficLogsToolMessageItem(sty, toolCall, result, canceled)
	case tools.TrafficLogDetailToolName:
		item = NewTrafficLogDetailToolMessageItem(sty, toolCall, result, canceled)
	case tools.TrafficLogSearchToolName:
		item = NewTrafficLogSearchToolMessageItem(sty, toolCall, result, canceled)
	case tools.TrafficCaptureToolName:
		item = NewTrafficCaptureToolMessageItem(sty, toolCall, result, canceled)
	case agent.AgentToolName:
		item = NewAgentToolMessageItem(sty, toolCall, result, canceled)
	case tools.AgenticFetchToolName:
		item = NewAgenticFetchToolMessageItem(sty, toolCall, result, canceled)
	case tools.WebFetchToolName:
		item = NewWebFetchToolMessageItem(sty, toolCall, result, canceled)
	case tools.WebSearchToolName:
		item = NewWebSearchToolMessageItem(sty, toolCall, result, canceled)
	case tools.TodosToolName:
		item = NewTodosToolMessageItem(sty, toolCall, result, canceled)
	case tools.QuestionToolName:
		item = NewQuestionToolMessageItem(sty, toolCall, result, canceled)
	case tools.ReferencesToolName:
		item = NewReferencesToolMessageItem(sty, toolCall, result, canceled)
	case tools.DefinitionToolName:
		item = NewDefinitionToolMessageItem(sty, toolCall, result, canceled)
	case tools.RenameToolName:
		item = NewRenameToolMessageItem(sty, toolCall, result, canceled)
	case tools.ReplaceSymbolToolName:
		item = NewReplaceSymbolToolMessageItem(sty, toolCall, result, canceled)
	case tools.CallHierarchyToolName:
		item = NewCallHierarchyToolMessageItem(sty, toolCall, result, canceled)
	case tools.SymbolsToolName:
		item = NewSymbolsToolMessageItem(sty, toolCall, result, canceled)
	case tools.LSPRestartToolName:
		item = NewLSPRestartToolMessageItem(sty, toolCall, result, canceled)
	case config.ToolPaletteName:
		item = NewToolPaletteMessageItem(sty, toolCall, result, canceled)
	case tools.ConversationHistoryToolName,
		tools.MemoryListToolName,
		tools.MemoryUpsertToolName,
		tools.MemoryRemoveToolName,
		tools.ProjectCreateToolName,
		tools.ProjectStatusToolName,
		tools.ProjectUpdateToolName,
		tools.ProjectNotesToolName,
		tools.ProjectCompleteToolName,
		tools.TaskListToolName,
		tools.TaskOutputToolName,
		tools.TaskStopToolName,
		tools.TaskRestartToolName,
		tools.TaskContinueToolName:
		item = newActionToolMessageItem(sty, toolCall, result, canceled)
	default:
		if IsDockerMCPTool(toolCall.Name) {
			item = NewDockerMCPToolMessageItem(sty, toolCall, result, canceled)
		} else if strings.HasPrefix(toolCall.Name, "mcp_") {
			item = NewMCPToolMessageItem(sty, toolCall, result, canceled)
		} else {
			item = NewGenericToolMessageItem(sty, toolCall, result, canceled)
		}
	}
	item.SetMessageID(messageID)
	return item
}

// SetCompact implements the Compactable interface.
func (t *baseToolMessageItem) SetCompact(compact bool) {
	if t.isCompact == compact {
		return
	}
	t.isCompact = compact
	t.clearCache()
	t.Bump()
}

// ID returns the unique identifier for this tool message item.
func (t *baseToolMessageItem) ID() string {
	return t.toolCall.ID
}

// StartAnimation starts the assistant message animation if it should be spinning.
func (t *baseToolMessageItem) StartAnimation() tuiloop.Cmd {
	if !t.isSpinning() {
		return nil
	}
	return t.anim.Start()
}

// Animate progresses the assistant message animation if it should be spinning.
//
// Bumps the F6 list-cache version so the next draw re-renders this
// item: a spinner tick mutates anim's internal frame counter, which
// changes the rendered output but is invisible to the per-item
// caches. Without the bump the list cache would serve the previously
// rendered frame indefinitely and the spinner would appear frozen.
// The ID gate keeps unrelated ticks (routed here by a future change
// to chat.Animate's dispatch) from churning the cache.
func (t *baseToolMessageItem) Animate(msg anim.StepMsg) tuiloop.Cmd {
	if !t.isSpinning() {
		return nil
	}
	if msg.ID != t.toolCall.ID {
		return nil
	}
	t.Bump()
	return t.anim.Animate(msg)
}

// MeasureHeight skips pixel rendering for offscreen View results. The prefix
// is applied per line and does not change the number of lines.
func (t *baseToolMessageItem) MeasureHeight(width int) (int, bool) {
	v, ok := t.toolRenderer.(*ViewToolRenderContext)
	if !ok || t.result == nil || (t.result.Data == "" && v.preview.EncodedSize == 0) ||
		!strings.HasPrefix(t.result.MIMEType, "image/") || t.isSpinning() || t.isHighlighted() {
		return 0, false
	}
	return strings.Count(t.rawRender(width, true), "\n") + 1, true
}

// RawRender implements [MessageItem].
func (t *baseToolMessageItem) RawRender(width int) string {
	return t.rawRender(width, false)
}

func (t *baseToolMessageItem) rawRender(width int, measureOnly bool) string {
	prefixWidth := MessageLeftPaddingTotal
	if t.isCompact {
		prefixWidth = termstyle.Width(t.sty.Messages.ToolCallCompact.Render())
	}
	toolItemWidth := max(1, width-prefixWidth)
	if t.hasCappedWidth {
		toolItemWidth = min(toolItemWidth, maxTextWidth)
	}

	content, height, ok := t.getCachedRender(toolItemWidth)
	// if we are spinning or there is no cache rerender
	if !ok || t.isSpinning() {
		content = t.toolRenderer.RenderTool(t.sty, toolItemWidth, &ToolRenderOpts{
			ToolCall:        t.toolCall,
			Result:          t.result,
			Anim:            t.anim,
			ExpandedContent: t.expandedContent,
			Compact:         t.isCompact,
			IsSpinning:      t.isSpinning(),
			Status:          t.computeStatus(),
			measureOnly:     measureOnly,
		})

		// Prepend hook indicator if hooks ran for this tool call.
		if t.result != nil {
			if hookLine := toolOutputHookIndicator(t.sty, t.result.Metadata, toolItemWidth); hookLine != "" {
				content = hookLine + "\n\n" + content
			}
		}

		if measureOnly {
			return content
		}
		height = termstyle.Height(content)
		// cache the rendered content
		t.setCachedRender(content, toolItemWidth, height)
	}

	return t.renderHighlighted(content, toolItemWidth, height)
}

// Render renders the tool message item at the given width.
func (t *baseToolMessageItem) Render(width int) string {
	// Cache the prefixed output keyed by (width, prefix variant).
	// Bypass the cache while spinning (RawRender output is
	// frame-dependent) or while a highlight range is active.
	useCache := !t.isSpinning() && !t.isHighlighted()
	var key uint64
	switch {
	case t.isCompact:
		key = 2
	case t.focused:
		key = 1
	default:
		key = 0
	}
	if useCache {
		if cached, ok := t.getCachedPrefixedRender(width, key); ok {
			return cached
		}
	}
	var prefix string
	if t.isCompact {
		prefix = t.sty.Messages.ToolCallCompact.Render()
	} else if t.focused {
		prefix = t.sty.Messages.ToolCallFocused.Render()
	} else {
		prefix = t.sty.Messages.ToolCallBlurred.Render()
	}
	lines := strings.Split(t.RawRender(width), "\n")
	for i, ln := range lines {
		lines[i] = prefix + ln
	}
	out := strings.Join(lines, "\n")
	if useCache {
		t.setCachedPrefixedRender(out, width, key)
	}
	return out
}

// ToolCall returns the tool call associated with this message item.
func (t *baseToolMessageItem) ToolCall() message.ToolCall {
	return t.toolCall
}

// SetToolCall sets the tool call associated with this message item.
func (t *baseToolMessageItem) SetToolCall(tc message.ToolCall) {
	t.toolCall = tc
	t.clearCache()
	t.Bump()
}

// Result returns the tool result associated with this message item.
func (t *baseToolMessageItem) Result() *message.ToolResult {
	return t.result
}

// SetResult sets the tool result associated with this message item.
func (t *baseToolMessageItem) SetResult(res *message.ToolResult) {
	if v, ok := t.toolRenderer.(*ViewToolRenderContext); ok {
		v.preview = fimage.PreviewInfo{}
	}
	t.result = res
	t.clearCache()
	t.Bump()
}

// SetPreviewInfo keeps layout and copy metadata when pixels are loaded on demand.
func (t *baseToolMessageItem) SetPreviewInfo(info fimage.PreviewInfo) {
	if v, ok := t.toolRenderer.(*ViewToolRenderContext); ok {
		v.preview = info
		t.clearCache()
		t.Bump()
	}
}

// MessageID returns the ID of the message containing this tool call.
func (t *baseToolMessageItem) MessageID() string {
	return t.messageID
}

// SetMessageID sets the ID of the message containing this tool call.
// MessageID is metadata only and does not affect the rendered output,
// so we deliberately do not bump the version here.
func (t *baseToolMessageItem) SetMessageID(id string) {
	t.messageID = id
}

// SetStatus sets the tool status.
func (t *baseToolMessageItem) SetStatus(status ToolStatus) {
	if t.status == status {
		return
	}
	t.status = status
	t.clearCache()
	t.Bump()
}

// Status returns the current tool status.
func (t *baseToolMessageItem) Status() ToolStatus {
	return t.status
}

// computeStatus computes the effective status considering the result.
func (t *baseToolMessageItem) computeStatus() ToolStatus {
	if t.result != nil {
		if t.result.IsError {
			return ToolStatusError
		}
		return ToolStatusSuccess
	}
	return t.status
}

// isSpinning returns true if the tool should show animation.
func (t *baseToolMessageItem) isSpinning() bool {
	if t.spinningFunc != nil {
		return t.spinningFunc(SpinningState{
			ToolCall: t.toolCall,
			Result:   t.result,
			Status:   t.status,
		})
	}
	return !t.toolCall.Finished && t.status != ToolStatusCanceled
}

// SetSpinningFunc sets a custom function to determine if the tool should spin.
func (t *baseToolMessageItem) SetSpinningFunc(fn SpinningFunc) {
	t.spinningFunc = fn
}

// IsExpanded implements [SearchExpandable].
func (t *baseToolMessageItem) IsExpanded() bool {
	return t.expandedContent
}

// SetExpanded implements [SearchExpandable].
func (t *baseToolMessageItem) SetExpanded(expanded bool) {
	if t.expandedContent == expanded {
		return
	}
	t.expandedContent = expanded
	t.clearCache()
	t.Bump()
}

// RawRenderExpanded implements [SearchExpandable] without mutating the item's
// collapsed state or render cache.
func (t *baseToolMessageItem) RawRenderExpanded(width int) string {
	prefixWidth := MessageLeftPaddingTotal
	if t.isCompact {
		prefixWidth = termstyle.Width(t.sty.Messages.ToolCallCompact.Render())
	}
	toolItemWidth := max(1, width-prefixWidth)
	if t.hasCappedWidth {
		toolItemWidth = min(toolItemWidth, maxTextWidth)
	}
	content := t.toolRenderer.RenderTool(t.sty, toolItemWidth, &ToolRenderOpts{
		ToolCall:        t.toolCall,
		Result:          t.result,
		Anim:            t.anim,
		ExpandedContent: true,
		Compact:         t.isCompact,
		IsSpinning:      t.isSpinning(),
		Status:          t.computeStatus(),
	})
	if t.result != nil {
		if hookLine := toolOutputHookIndicator(t.sty, t.result.Metadata, toolItemWidth); hookLine != "" {
			content = hookLine + "\n\n" + content
		}
	}
	return content
}

// ToggleExpanded toggles the expanded state of the thinking box.
func (t *baseToolMessageItem) ToggleExpanded() bool {
	if t.toolCall.Name == tools.TodosToolName && t.computeStatus() != ToolStatusError {
		return false
	}
	t.expandedContent = !t.expandedContent
	t.clearCache()
	t.Bump()
	return t.expandedContent
}

// Finished implements list.Item. A tool call is freezable once the
// tool call itself is marked finished AND a result has been recorded
// (or it has been canceled). Tools that override the spinning logic
// via spinningFunc would short-circuit live ticks; we still gate
// freezing on isSpinning to keep the contract conservative.
func (t *baseToolMessageItem) Finished() bool {
	if t.isSpinning() {
		return false
	}
	if t.status == ToolStatusCanceled {
		return true
	}
	return t.toolCall.Finished && t.result != nil
}

// HandleMouseClick implements MouseClickable.
func (t *baseToolMessageItem) HandleMouseClick(btn ansi.MouseButton, x, y int) bool {
	return btn == ansi.MouseLeft
}

// HandleKeyEvent implements KeyEventHandler.
func (t *baseToolMessageItem) HandleKeyEvent(key tuiloop.KeyMsg) (bool, tuiloop.Cmd) {
	switch key.String() {
	case "c", "y":
		text := t.formatCleanToolForCopy()
		return true, common.CopyToClipboard(text, "Tool content copied to clipboard")
	case "C", "Y":
		text := t.formatToolForCopy()
		return true, common.CopyToClipboard(text, "Tool content copied to clipboard")
	}
	return false, nil
}

// formatCleanToolForCopy returns raw tool output/code/command without markdown
// wrapper headings or bold labels for quick interactive copy.
func (t *baseToolMessageItem) formatCleanToolForCopy() string {
	switch t.toolCall.Name {
	case tools.BashToolName:
		var params tools.BashParams
		_ = json.Unmarshal([]byte(t.toolCall.Input), &params)
		var meta tools.BashResponseMetadata
		if t.result != nil {
			_ = json.Unmarshal([]byte(t.result.Metadata), &meta)
		}
		output := meta.Output
		if output == "" && t.result != nil && t.result.Content != tools.BashNoOutput {
			output = t.result.Content
		}
		output = ansi.Strip(strings.TrimRight(output, "\n"))
		if output != "" {
			return output
		}
		return params.Command
	case tools.ViewToolName:
		if t.result != nil {
			var meta tools.ViewResponseMetadata
			if json.Unmarshal([]byte(t.result.Metadata), &meta) == nil && meta.Content != "" {
				return meta.Content
			}
			return t.result.Content
		}
	case tools.WriteToolName:
		var params tools.WriteParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil && params.Content != "" {
			return params.Content
		}
	}
	if t.result != nil && t.result.Content != "" {
		return ansi.Strip(t.result.Content)
	}
	return t.formatToolForCopy()
}

// ExtractSelection implements [CleanCopyable].
func (t *baseToolMessageItem) ExtractSelection(width, startLine, startCol, endLine, endCol int) (string, bool) {
	toolItemWidth := cappedMessageWidth(width)
	content, _, ok := t.getCachedRender(toolItemWidth)
	if !ok {
		content = t.RawRender(width)
	}
	return extractToolOrShellSelection(content, t.cleanSelectionSource(), toolItemWidth, startLine, startCol, endLine, endCol)
}

// LogicalLineSpan implements [CleanCopyable].
func (t *baseToolMessageItem) LogicalLineSpan(width, visualLine int) (int, int) {
	toolItemWidth := cappedMessageWidth(width)
	content, _, ok := t.getCachedRender(toolItemWidth)
	if !ok {
		content = t.RawRender(width)
	}
	raw := t.cleanSelectionSource()
	if raw == "" {
		return visualLine, visualLine
	}
	buf, lineCount := renderToScreenBuffer(content, toolItemWidth)
	if visualLine < 0 || visualLine >= lineCount {
		return visualLine, visualLine
	}
	rawLines := make([]string, lineCount)
	for y := range lineCount {
		rawLines[y] = rowSliceText(buf.Line(y), 0, buf.Width(), nil, false, true)
	}
	if gutterW := detectLineNumberGutter(rawLines, 0, lineCount-1); gutterW > 0 {
		lo, hi := visualLine, visualLine
		for lo > 0 && strings.TrimSpace(rowSliceText(buf.Line(lo), 0, gutterW, nil, false, true)) == "" {
			lo--
		}
		for hi+1 < lineCount && strings.TrimSpace(rowSliceText(buf.Line(hi+1), 0, gutterW, nil, false, true)) == "" &&
			!disclosureFooterRE.MatchString(strings.TrimSpace(rawLines[hi+1])) {
			hi++
		}
		return lo, hi
	}
	vrows := make([]bufRow, lineCount)
	for y := range lineCount {
		vrows[y] = bufRow{text: rawLines[y], isBlank: strings.TrimSpace(rawLines[y]) == ""}
	}
	rowToLogical, _ := buildLogicalRowMap(vrows, strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n"))
	target := rowToLogical[visualLine]
	if target < 0 {
		return visualLine, visualLine
	}
	lo, hi := visualLine, visualLine
	for lo > 0 && rowToLogical[lo-1] == target {
		lo--
	}
	for hi+1 < lineCount && rowToLogical[hi+1] == target {
		hi++
	}
	return lo, hi
}

func (t *baseToolMessageItem) cleanSelectionSource() string {
	switch t.toolCall.Name {
	case tools.BashToolName:
		var meta tools.BashResponseMetadata
		if t.result != nil {
			_ = json.Unmarshal([]byte(t.result.Metadata), &meta)
		}
		if meta.Output != "" {
			return ansi.Strip(meta.Output)
		}
		if t.result != nil {
			return ansi.Strip(t.result.Content)
		}
	case tools.ViewToolName:
		if t.result != nil {
			var meta tools.ViewResponseMetadata
			if json.Unmarshal([]byte(t.result.Metadata), &meta) == nil && meta.Content != "" {
				return meta.Content
			}
			return t.result.Content
		}
	default:
		if t.result != nil {
			return ansi.Strip(t.result.Content)
		}
	}
	return ""
}

// pendingTool renders a tool that is still in progress with an animation.
func pendingTool(sty *styles.Styles, name string, anim *anim.Anim, nested bool) string {
	icon := sty.Tool.IconPending.Render()
	nameStyle := sty.Tool.NameNormal
	if nested {
		nameStyle = sty.Tool.NameNested
	}
	toolName := nameStyle.Render(name)

	var animView string
	if anim != nil {
		animView = anim.Render()
	}

	return fmt.Sprintf("%s %s %s", icon, toolName, animView)
}

// pendingToolWithParam renders a streaming tool call header with a live
// partial parameter preview (e.g. file path or command prefix) alongside the
// spinner before the JSON arguments finish closing.
func pendingToolWithParam(sty *styles.Styles, name, param string, anim *anim.Anim, nested bool) string {
	param = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(param, "\n", " "), "\t", " "))
	if param == "" {
		return pendingTool(sty, name, anim, nested)
	}
	param = ansi.Truncate(param, 64, "…")
	icon := sty.Tool.IconPending.Render()
	nameStyle := sty.Tool.NameNormal
	if nested {
		nameStyle = sty.Tool.NameNested
	}
	var animView string
	if anim != nil {
		animView = anim.Render()
	}
	return fmt.Sprintf("%s %s %s %s", icon, nameStyle.Render(name), sty.Tool.ParamMain.Render(param), animView)
}

// toolEarlyStateContent handles error/cancelled/pending states before content rendering.
// Returns the rendered output and true if early state was handled.
func toolEarlyStateContent(sty *styles.Styles, opts *ToolRenderOpts, width int) (string, bool) {
	var msg string
	switch opts.Status {
	case ToolStatusError:
		msg = toolErrorContent(sty, opts.Result, width, opts.ExpandedContent)
	case ToolStatusCanceled:
		msg = sty.Tool.StateCancelled.Render("Canceled.")
	case ToolStatusAwaitingPermission:
		msg = sty.Tool.StateWaiting.Render("Requesting permission...")
	case ToolStatusRunning:
		msg = sty.Tool.StateWaiting.Render("Waiting for tool response...")
	default:
		return "", false
	}
	return msg, true
}

// toolErrorContent formats an error message with an ERROR or WARN tag.
func toolErrorContent(sty *styles.Styles, result *message.ToolResult, width int, expanded ...bool) string {
	if result == nil {
		return ""
	}
	content := common.StripCursorControl(result.Content)
	tag := sty.Tool.ErrorTag.Render("ERROR")
	textStyle := sty.Tool.ErrorMessage
	if strings.Contains(content, "User denied permission") || strings.Contains(content, "User cancelled") {
		tag = sty.Tool.WarnTag.Render("WARN")
		textStyle = sty.Tool.WarnMessage
	}
	isExpanded := len(expanded) > 0 && expanded[0]
	flat := strings.ReplaceAll(content, "\n", " ")
	available := max(1, width-termstyle.Width(tag)-1)
	if isExpanded {
		return tag + "\n" + textStyle.Render(ansi.Hardwrap(content, max(1, width), true)) + "\n" + renderOutputFooter(sty, width, summaryDisclosure("Error details", true), sty.PanelBackground)
	}
	body := tag + " " + textStyle.Render(ansi.Truncate(flat, available, "…"))
	if strings.Contains(content, "\n") || ansi.StringWidth(flat) > available {
		body += "\n" + renderOutputFooter(sty, width, summaryDisclosure("Error details", false), sty.PanelBackground)
	}
	return body
}

// toolIcon returns the status icon for a tool call.
// toolIcon returns the status icon for a tool call based on its status.
func toolIcon(sty *styles.Styles, status ToolStatus) string {
	switch status {
	case ToolStatusSuccess:
		return sty.Tool.IconSuccess.String()
	case ToolStatusError:
		return sty.Tool.IconError.String()
	case ToolStatusCanceled:
		return sty.Tool.IconCancelled.String()
	default:
		return sty.Tool.IconPending.String()
	}
}

// toolParamList formats tool parameters as "main (key=value, ...)" with truncation.
// When opts.ExpandedContent is true, the output wraps instead of truncating.
func toolParamList(sty *styles.Styles, params []string, width int, opts *ToolRenderOpts) string {
	// minSpaceForMainParam is the min space required for the main param
	// if this is less that the value set we will only show the main param nothing else
	const minSpaceForMainParam = 30
	if len(params) == 0 {
		return ""
	}

	mainParam := params[0]

	// Build key=value pairs from remaining params (consecutive key, value pairs).
	var kvPairs []string
	for i := 1; i+1 < len(params); i += 2 {
		if params[i+1] != "" {
			kvPairs = append(kvPairs, fmt.Sprintf("%s=%s", params[i], params[i+1]))
		}
	}

	// Try to include key=value pairs if there's enough space.
	output := mainParam
	if len(kvPairs) > 0 {
		partsStr := strings.Join(kvPairs, ", ")
		if remaining := width - termstyle.Width(partsStr) - 3; remaining >= minSpaceForMainParam {
			output = fmt.Sprintf("%s (%s)", mainParam, partsStr)
		}
	}

	if width >= 0 && (opts == nil || !opts.ExpandedContent) {
		output = ansi.Truncate(output, width, "…")
	} else if opts != nil && opts.ExpandedContent && width > 0 && termstyle.Width(output) > width {
		output = ansi.Hardwrap(output, width, false)
	}
	return sty.Tool.ParamMain.Render(output)
}

// toolHeader builds the tool header line: "● ToolName params..."
// When opts.ExpandedContent is true, long parameters wrap instead of truncating.
func toolHeader(sty *styles.Styles, status ToolStatus, name string, width int, opts *ToolRenderOpts, params ...string) string {
	nested := opts != nil && opts.Compact
	icon := toolIcon(sty, status)
	nameStyle := sty.Tool.NameNormal
	if nested {
		nameStyle = sty.Tool.NameNested
	}
	toolName := nameStyle.Render(name)
	prefix := fmt.Sprintf("%s %s ", icon, toolName)
	prefixWidth := termstyle.Width(prefix)
	remainingWidth := width - prefixWidth
	paramsStr := toolParamList(sty, params, remainingWidth, opts)

	// When expanded, toolParamList may return multiple lines. Indent
	// continuation lines to align with the first line's param text.
	if strings.Contains(paramsStr, "\n") {
		lines := strings.Split(paramsStr, "\n")
		indent := strings.Repeat(" ", prefixWidth)
		for i := 1; i < len(lines); i++ {
			lines[i] = indent + lines[i]
		}
		return prefix + strings.Join(lines, "\n")
	}
	return prefix + paramsStr
}

// preSliceCollapsedLines returns at most maxLines lines from content when
// collapsed, avoiding full-string normalization/ANSI-remapping on huge outputs.
func preSliceCollapsedLines(content string, maxLines int) (string, bool) {
	if maxLines <= 0 || len(content) <= 4096 {
		return content, false
	}
	seen := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			seen++
			if seen >= maxLines {
				return content[:i], i+1 < len(content)
			}
		}
	}
	return content, false
}

// toolOutputPlainContent renders plain text with optional expansion support.
func toolOutputPlainContent(sty *styles.Styles, content string, width int, expanded bool) string {
	content = redact.StripNote(content)
	preClipped := false
	if !expanded {
		content, preClipped = preSliceCollapsedLines(content, responseContextHeight+2)
	}
	content = stringext.NormalizeSpace(content)
	content = common.StripCursorControl(content)
	content = common.RemapANSI16(content, sty.ANSI)
	lines := strings.Split(content, "\n")
	limit := len(lines)
	if !expanded {
		limit = min(limit, responseContextHeight)
		if width < 70 {
			limit = min(limit, 4)
		}
	}
	innerWidth := summaryContentWidth(sty, width)
	rows := make([]string, 0, limit)
	clipped := preClipped || limit < len(lines)
	for _, line := range lines[:limit] {
		if expanded {
			line = ansi.Hardwrap(line, innerWidth, true)
		} else {
			clipped = clipped || ansi.StringWidth(line) > innerWidth
			line = ansi.Truncate(line, innerWidth, "…")
		}
		rows = append(rows, line)
	}
	footer := ""
	if expanded || clipped {
		footer = summaryDisclosure("Full output", expanded)
	}
	return renderSummaryPanel(sty, width, rows, footer)
}

// toolOutputCodeContent renders code with syntax highlighting and line numbers.
func toolOutputCodeContent(sty *styles.Styles, path, content string, offset, width int, expanded bool) string {
	bodyWidth := toolBodyWidth(sty, width)
	body := toolOutputCodePanel(sty, path, content, offset, bodyWidth, expanded)
	body += "\n" + renderOutputFooter(sty, bodyWidth, summaryDisclosure("Full code", expanded), sty.PanelBackground)
	return sty.Tool.Body.Render(body)
}

func toolOutputCodePanel(sty *styles.Styles, path, content string, offset, width int, expanded bool) string {
	content = redact.StripNote(content)
	content = stringext.NormalizeSpace(content)

	lines := strings.Split(content, "\n")
	maxLines := responseContextHeight
	if expanded {
		maxLines = len(lines)
	}

	// Truncate if needed.
	displayLines := lines
	if len(lines) > maxLines {
		displayLines = lines[:maxLines]
	}

	bg := sty.Tool.ContentCodeBg
	highlighted, _ := common.SyntaxHighlight(sty, strings.Join(displayLines, "\n"), path, bg)
	highlightedLines := strings.Split(highlighted, "\n")

	// Calculate line number width.
	maxLineNumber := len(displayLines) + offset
	maxDigits := getDigits(maxLineNumber)
	numFmt := fmt.Sprintf("%%%dd", maxDigits)

	bodyWidth := width
	codeWidth := max(1, bodyWidth-maxDigits-sty.Tool.ContentLineNumber.GetHorizontalFrameSize())

	var out []string
	for i, ln := range highlightedLines {
		lineNum := sty.Tool.ContentLineNumber.Render(fmt.Sprintf(numFmt, i+1+offset))

		textWidth := max(1, codeWidth-sty.Tool.ContentCodeLine.GetHorizontalPadding())
		if expanded {
			ln = ansi.Hardwrap(ln, textWidth, true)
		} else {
			ln = ansi.Truncate(ln, textWidth, "…")
		}
		for row, text := range strings.Split(ln, "\n") {
			if row > 0 {
				lineNum = sty.Tool.ContentLineNumber.Render(strings.Repeat(" ", maxDigits))
			}
			codeLine := sty.Tool.ContentCodeLine.Width(codeWidth).Render(text)
			out = append(out, termstyle.JoinHorizontal(termstyle.Left, lineNum, codeLine))
		}
	}

	return strings.Join(out, "\n")
}

// toolOutputImageContent renders image data with size info.
func toolOutputImageContent(sty *styles.Styles, data, mediaType string) string {
	return toolOutputImageHeader(sty, len(data), mediaType)
}

func toolOutputImageHeader(sty *styles.Styles, encodedSize int, mediaType string) string {
	dataSize := encodedSize * 3 / 4
	sizeStr := formatSize(dataSize)

	return sty.Tool.Body.Render(fmt.Sprintf(
		"%s %s %s %s",
		sty.Tool.ResourceLoadedText.Render("Loaded Image"),
		sty.Tool.ResourceLoadedIndicator.Render(styles.ArrowRightIcon),
		sty.Tool.MediaType.Render(mediaType),
		sty.Tool.ResourceSize.Render(sizeStr),
	))
}

func inlineImagePreviewDimensions(bodyWidth int, expanded bool) (cols, rows int) {
	avail := max(12, bodyWidth-2)
	if expanded {
		return min(60, avail), 26
	}
	return min(40, avail), 12
}

// InlineImagePreviewSizes returns the collapsed and expanded (cols, rows)
// bounding boxes used by inline image tool cards for a chat viewport width.
func InlineImagePreviewSizes(sty *styles.Styles, chatWidth int) [2][2]int {
	toolItemWidth := min(max(1, chatWidth-MessageLeftPaddingTotal), maxTextWidth)
	bodyWidth := toolBodyWidth(sty, toolItemWidth)
	cCols, cRows := inlineImagePreviewDimensions(bodyWidth, false)
	eCols, eRows := inlineImagePreviewDimensions(bodyWidth, true)
	return [2][2]int{{cCols, cRows}, {eCols, eRows}}
}

func renderInlineImagePanel(sty *styles.Styles, preview string, bodyWidth int, expanded bool) string {
	panel := termstyle.NewStyle().
		Background(sty.PanelBackground).
		Padding(0, 1).
		Width(max(1, bodyWidth)).
		Render(preview)
	footer := renderOutputFooter(sty, bodyWidth, summaryDisclosure("Image preview", expanded), sty.PanelBackground)
	return panel + "\n" + footer
}

func toolOutputImagePreviewContent(sty *styles.Styles, id, data, mediaType string, width int, expanded, measureOnly bool, info fimage.PreviewInfo) string {
	header := toolOutputImageHeader(sty, max(len(data), info.EncodedSize), mediaType)
	bodyWidth := toolBodyWidth(sty, width)
	if id == "" || bodyWidth < 16 {
		return header
	}
	cols, rows := inlineImagePreviewDimensions(bodyWidth, expanded)
	previewID := "tool:" + id
	if measureOnly || (data == "" && !fimage.HasTransmitted(previewID, cols, rows) && !fimage.HasPreviewSource(previewID)) {
		n := info.Rows(previewID, data, cols, rows)
		if n == 0 {
			return header
		}
		placeholder := strings.Repeat(" \n", n-1) + " "
		return header + "\n" + sty.Tool.Body.Render(renderInlineImagePanel(sty, placeholder, bodyWidth, expanded))
	}
	if data != "" && !fimage.HasPreviewSource(previewID) && !fimage.HasTransmitted(previewID, cols, rows) {
		if raw, err := base64.StdEncoding.DecodeString(data); err == nil {
			fimage.CachePreviewBytes(previewID, raw, cols, rows)
		}
	}
	preview := fimage.RenderInlinePreview(previewID, cols, rows)
	if preview == "" {
		return header
	}
	return header + "\n" + sty.Tool.Body.Render(renderInlineImagePanel(sty, preview, bodyWidth, expanded))
}

// toolOutputSkillContent renders a skill loaded indicator.
func toolOutputSkillContent(sty *styles.Styles, name, description string) string {
	return sty.Tool.Body.Render(fmt.Sprintf(
		"%s %s %s %s",
		sty.Tool.ResourceLoadedText.Render("Loaded Skill"),
		sty.Tool.ResourceLoadedIndicator.Render(styles.ArrowRightIcon),
		sty.Tool.ResourceName.Render(name),
		sty.Tool.ResourceSize.Render(description),
	))
}

// toolOutputHookIndicator renders hook indicator lines from tool metadata.
// Returns empty string if no hook metadata is present. Hook names are
// sanitized (newlines replaced with ¶) and truncated to fit the available
// horizontal space.
func toolOutputHookIndicator(sty *styles.Styles, metadata string, width int) string {
	if metadata == "" {
		return ""
	}
	var meta struct {
		Hook *hooks.HookMetadata `json:"hook"`
	}
	if err := json.Unmarshal([]byte(metadata), &meta); err != nil || meta.Hook == nil {
		return ""
	}
	h := meta.Hook
	if len(h.Hooks) == 0 {
		return ""
	}

	// Sanitize names (replace newlines with ¶) and compute max widths
	// for the name, matcher, and detail columns so they align. The name
	// column is capped at maxHookNameWidth characters.
	const maxHookNameWidth = 30
	sanitizedNames := make([]string, len(h.Hooks))
	details := make([]string, len(h.Hooks))
	maxNameWidth := 0
	maxMatcherWidth := 0
	maxDetailWidth := 0
	for i, hi := range h.Hooks {
		sanitizedNames[i] = strings.ReplaceAll(hi.Name, "\n", "¶")
		w := termstyle.Width(sty.Tool.HookName.Render(sanitizedNames[i]))
		if w > maxNameWidth {
			maxNameWidth = w
		}
		if hi.Matcher != "" {
			mw := termstyle.Width(sty.Tool.HookMatcher.Render(hi.Matcher))
			if mw > maxMatcherWidth {
				maxMatcherWidth = mw
			}
		}
		details[i] = hookDetail(sty, hi)
		if dw := termstyle.Width(details[i]); dw > maxDetailWidth {
			maxDetailWidth = dw
		}
	}

	if maxNameWidth > maxHookNameWidth {
		maxNameWidth = maxHookNameWidth
	}

	// Cap the name column so the widest line still fits in width. The
	// per-line layout is:
	//   "Hook " + name(padded) + [" " + matcher(padded)] + " → " + detail
	if width > 0 {
		fixed := termstyle.Width(sty.Tool.HookLabel.Render("Hook")) + 1
		if maxMatcherWidth > 0 {
			fixed += 1 + maxMatcherWidth
		}
		fixed += 1 + termstyle.Width(sty.Tool.HookArrow.Render(styles.ArrowRightIcon)) + 1
		fixed += maxDetailWidth
		if budget := width - fixed; budget < maxNameWidth {
			maxNameWidth = max(1, budget)
		}
	}

	var lines []string
	for i, hi := range h.Hooks {
		name := truncateHookName(sanitizedNames[i], maxNameWidth)
		lines = append(lines, renderHookLine(sty, hi, name, details[i], maxNameWidth, maxMatcherWidth))
	}
	return strings.Join(lines, "\n")
}

// truncateHookName truncates a hook name to fit within maxWidth cells,
// using left-truncation for absolute paths (e.g. `…/format.sh`) and
// right-truncation for everything else. Left-truncation is only applied
// when the name looks unambiguously like a path: absolute, single-line,
// and contains no spaces.
func truncateHookName(name string, maxWidth int) string {
	if ansi.StringWidth(name) <= maxWidth {
		return name
	}
	if isLikelyPath(name) {
		// ansi.TruncateLeft removes n graphemes from the start; pick n
		// so the result plus the "…" prefix fits in maxWidth.
		n := ansi.StringWidth(name) - maxWidth + 1
		return ansi.TruncateLeft(name, n, "…")
	}
	return ansi.Truncate(name, maxWidth, "…")
}

// isLikelyPath reports whether s looks unambiguously like a filesystem
// path, suitable for left-truncation. We accept absolute paths and
// relative paths that contain a separator and no shell-ish characters.
func isLikelyPath(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\n¶'\"|&;<>$`*?(){}[]\\") {
		return false
	}
	if filepath.IsAbs(s) {
		return true
	}
	return strings.Contains(s, "/")
}

// renderHookLine renders a single hook indicator line with aligned columns.
func renderHookLine(sty *styles.Styles, hi hooks.HookInfo, rawName, detail string, maxNameWidth, maxMatcherWidth int) string {
	name := sty.Tool.HookName.Render(rawName)
	namePad := strings.Repeat(" ", max(0, maxNameWidth-termstyle.Width(name)))

	var matcherPart string
	if maxMatcherWidth > 0 {
		if hi.Matcher != "" {
			matcher := sty.Tool.HookMatcher.Render(hi.Matcher)
			matcherPad := strings.Repeat(" ", maxMatcherWidth-termstyle.Width(matcher))
			matcherPart = " " + matcher + matcherPad
		} else {
			matcherPart = " " + strings.Repeat(" ", maxMatcherWidth)
		}
	}

	labelStyle := sty.Tool.HookLabel
	arrowStyle := sty.Tool.HookArrow
	if hi.Decision == "deny" {
		labelStyle = sty.Tool.HookDeniedLabel
		arrowStyle = sty.Tool.HookDeniedLabel
	}

	return fmt.Sprintf(
		"%s %s%s%s %s %s",
		labelStyle.Render("Hook"),
		name,
		namePad,
		matcherPart,
		arrowStyle.Render(styles.ArrowRightIcon),
		detail,
	)
}

// hookDetail returns the styled detail text for a single hook result.
func hookDetail(sty *styles.Styles, hi hooks.HookInfo) string {
	const (
		okMessage      = "OK"
		denialMessage  = "Denied"
		rewroteMessage = "Rewrote Output"
	)
	switch hi.Decision {
	case "deny":
		if hi.Reason != "" {
			return sty.Tool.HookDenied.Render(denialMessage) + " " + sty.Tool.HookDeniedReason.Render(hi.Reason)
		}
		return sty.Tool.HookDenied.Render(denialMessage)
	case "allow":
		result := sty.Tool.HookOK.Render(okMessage)
		if hi.InputRewrite {
			result += " " + sty.Tool.HookRewrote.Render(rewroteMessage)
		}
		return result
	default:
		result := sty.Tool.HookOK.Render(okMessage)
		if hi.InputRewrite {
			result += " " + sty.Tool.HookRewrote.Render(rewroteMessage)
		}
		return result
	}
}

// getDigits returns the number of digits in a number.
func getDigits(n int) int {
	if n == 0 {
		return 1
	}
	if n < 0 {
		n = -n
	}
	digits := 0
	for n > 0 {
		n /= 10
		digits++
	}
	return digits
}

// formatSize formats byte size into human readable format.
func formatSize(bytes int) string {
	const (
		kb = 1024
		mb = kb * 1024
	)
	switch {
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// toolOutputDiffContent renders a diff between old and new content.
func toolOutputDiffContent(sty *styles.Styles, file, oldContent, newContent string, width int, expanded bool) string {
	bodyWidth := toolBodyWidth(sty, width)

	formatter := common.DiffFormatter(sty).
		Before(file, oldContent).
		After(file, newContent).
		Wrap(expanded).
		Width(bodyWidth)

	if !expanded {
		formatter = formatter.Height(responseContextHeight + 1)
	}

	// Use split view for wide terminals.
	if width > maxTextWidth {
		formatter = formatter.Split()
	}

	formatted := formatter.String()
	lines := strings.Split(formatted, "\n")

	// Truncate if needed.
	maxLines := responseContextHeight
	if expanded {
		maxLines = len(lines)
	}

	if len(lines) > maxLines && !expanded {
		formatted = strings.Join(lines[:maxLines], "\n")
	}

	formatted += "\n" + renderOutputFooter(sty, bodyWidth, summaryDisclosure("Full diff", expanded), sty.PanelBackground)
	return sty.Tool.Body.Render(formatted)
}

// formatTimeout converts timeout seconds to a duration string (e.g., "30s").
// Returns empty string if timeout is 0.
func formatTimeout(timeout int) string {
	if timeout == 0 {
		return ""
	}
	return fmt.Sprintf("%ds", timeout)
}

// formatNonZero returns string representation of non-zero integers, empty string for zero.
func formatNonZero(value int) string {
	if value == 0 {
		return ""
	}
	return fmt.Sprintf("%d", value)
}

// toolOutputMultiEditDiffContent renders a diff with optional failed edits note.
func toolOutputMultiEditDiffContent(sty *styles.Styles, file string, meta tools.MultiEditResponseMetadata, totalEdits, width int, expanded bool) string {
	bodyWidth := toolBodyWidth(sty, width)

	formatter := common.DiffFormatter(sty).
		Before(file, meta.OldContent).
		After(file, meta.NewContent).
		Wrap(expanded).
		Width(bodyWidth)

	if !expanded {
		formatter = formatter.Height(responseContextHeight + 1)
	}

	// Use split view for wide terminals.
	if width > maxTextWidth {
		formatter = formatter.Split()
	}

	formatted := formatter.String()
	lines := strings.Split(formatted, "\n")

	// Truncate if needed.
	maxLines := responseContextHeight
	if expanded {
		maxLines = len(lines)
	}

	if len(lines) > maxLines && !expanded {
		formatted = strings.Join(lines[:maxLines], "\n")
	}

	// Add failed edits note if any exist.
	if len(meta.EditsFailed) > 0 {
		noteTag := sty.Tool.NoteTag.Render("Note")
		noteMsg := fmt.Sprintf("%d of %d edits succeeded", meta.EditsApplied, totalEdits)
		note := fmt.Sprintf("%s %s", noteTag, sty.Tool.NoteMessage.Render(noteMsg))
		formatted = formatted + "\n\n" + note
	}

	formatted += "\n" + renderOutputFooter(sty, bodyWidth, summaryDisclosure("Full diff", expanded), sty.PanelBackground)
	return sty.Tool.Body.Render(formatted)
}

// roundedEnumerator creates a tree enumerator with rounded corners.
func roundedEnumerator(lPadding, width int) tree.Enumerator {
	if width == 0 {
		width = 2
	}
	if lPadding == 0 {
		lPadding = 1
	}
	return func(children tree.Children, index int) string {
		line := strings.Repeat("─", width)
		padding := strings.Repeat(" ", lPadding)
		if children.Length()-1 == index {
			return padding + "╰" + line
		}
		return padding + "├" + line
	}
}

// toolOutputMarkdownContent renders markdown content with optional truncation.
func toolOutputMarkdownContent(sty *styles.Styles, content string, width int, expanded bool) string {
	return sty.Tool.Body.Render(toolOutputMarkdownPanel(sty, content, toolBodyWidth(sty, width), expanded))
}

func toolOutputMarkdownPanel(sty *styles.Styles, content string, width int, expanded bool) string {
	content = redact.StripNote(content)
	content = stringext.NormalizeSpace(content)
	renderer := common.QuietMarkdownRenderer(sty, summaryContentWidth(sty, width))
	mu := common.LockMarkdownRenderer(renderer)
	mu.Lock()
	rendered, err := renderer.Render(content)
	mu.Unlock()
	if err != nil {
		return toolOutputPlainContent(sty, content, width, expanded)
	}

	lines := strings.Split(trimMarkdownMargins(rendered), "\n")
	maxLines := responseContextHeight
	if expanded {
		maxLines = len(lines)
	}

	var out []string
	for i, ln := range lines {
		if i >= maxLines {
			break
		}
		out = append(out, ln)
	}

	footer := ""
	if expanded || len(lines) > maxLines {
		footer = summaryDisclosure("Full output", expanded)
	}
	return renderSummaryPanel(sty, width, out, footer)
}

// formatToolForCopy formats the tool call for clipboard copying.
func (t *baseToolMessageItem) formatToolForCopy() string {
	var parts []string

	toolName := prettifyToolName(t.toolCall.Name)
	parts = append(parts, fmt.Sprintf("## %s Tool Call", toolName))

	if t.toolCall.Input != "" {
		params := t.formatParametersForCopy()
		if params != "" {
			parts = append(parts, "### Parameters:")
			parts = append(parts, params)
		}
	}

	if t.result != nil && t.result.ToolCallID != "" {
		if t.result.IsError {
			parts = append(parts, "### Error:")
			parts = append(parts, t.result.Content)
		} else {
			parts = append(parts, "### Result:")
			content := t.formatResultForCopy()
			if content != "" {
				parts = append(parts, content)
			}
		}
	} else if t.status == ToolStatusCanceled {
		parts = append(parts, "### Status:")
		parts = append(parts, "Cancelled")
	} else {
		parts = append(parts, "### Status:")
		parts = append(parts, "Pending...")
	}

	return strings.Join(parts, "\n\n")
}

// formatParametersForCopy formats tool parameters for clipboard copying.
func (t *baseToolMessageItem) formatParametersForCopy() string {
	switch t.toolCall.Name {
	case tools.BashToolName:
		var params tools.BashParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			cmd := strings.ReplaceAll(params.Command, "\n", " ")
			cmd = strings.ReplaceAll(cmd, "\t", "    ")
			return fmt.Sprintf("**Command:** %s", cmd)
		}
	case tools.ViewToolName:
		var params tools.ViewParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**File:** %s", fsext.PrettyPath(params.FilePath)))
			if params.Limit > 0 {
				parts = append(parts, fmt.Sprintf("**Limit:** %d", params.Limit))
			}
			if params.Offset > 0 {
				parts = append(parts, fmt.Sprintf("**Offset:** %d", params.Offset))
			}
			return strings.Join(parts, "\n")
		}
	case tools.EditToolName:
		var params tools.EditParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**File:** %s", fsext.PrettyPath(params.FilePath))
		}
	case tools.MultiEditToolName:
		var params tools.MultiEditParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**File:** %s", fsext.PrettyPath(params.FilePath)))
			parts = append(parts, fmt.Sprintf("**Edits:** %d", len(params.Edits)))
			return strings.Join(parts, "\n")
		}
	case tools.WriteToolName:
		var params tools.WriteParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**File:** %s", fsext.PrettyPath(params.FilePath))
		}
	case tools.FetchToolName:
		var params tools.FetchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**URL:** %s", params.URL))
			if params.Format != "" {
				parts = append(parts, fmt.Sprintf("**Format:** %s", params.Format))
			}
			if params.Timeout > 0 {
				parts = append(parts, fmt.Sprintf("**Timeout:** %ds", params.Timeout))
			}
			return strings.Join(parts, "\n")
		}
	case tools.AgenticFetchToolName:
		var params tools.AgenticFetchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			if params.URL != "" {
				parts = append(parts, fmt.Sprintf("**URL:** %s", params.URL))
			}
			if params.Prompt != "" {
				parts = append(parts, fmt.Sprintf("**Prompt:** %s", params.Prompt))
			}
			return strings.Join(parts, "\n")
		}
	case tools.WebFetchToolName:
		var params tools.WebFetchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**URL:** %s", params.URL)
		}
	case tools.SearchToolName:
		var params tools.SearchParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			parts := []string{
				fmt.Sprintf("**Mode:** %s", params.Mode),
				fmt.Sprintf("**Pattern:** %s", params.Pattern),
			}
			if params.Path != "" {
				parts = append(parts, fmt.Sprintf("**Path:** %s", params.Path))
			}
			if params.Include != "" {
				parts = append(parts, fmt.Sprintf("**Include:** %s", params.Include))
			}
			if params.LiteralText {
				parts = append(parts, "**Literal:** true")
			}
			return strings.Join(parts, "\n")
		}
	case tools.LSToolName:
		var params tools.LSParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			path := params.Path
			if path == "" {
				path = "."
			}
			return fmt.Sprintf("**Path:** %s", fsext.PrettyPath(path))
		}
	case tools.DownloadToolName:
		var params tools.DownloadParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**URL:** %s", params.URL))
			parts = append(parts, fmt.Sprintf("**File Path:** %s", fsext.PrettyPath(params.FilePath)))
			if params.Timeout > 0 {
				parts = append(parts, fmt.Sprintf("**Timeout:** %s", (time.Duration(params.Timeout)*time.Second).String()))
			}
			return strings.Join(parts, "\n")
		}
	case tools.SourcegraphToolName:
		var params tools.SourcegraphParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			var parts []string
			parts = append(parts, fmt.Sprintf("**Query:** %s", params.Query))
			if params.Count > 0 {
				parts = append(parts, fmt.Sprintf("**Count:** %d", params.Count))
			}
			if params.ContextWindow > 0 {
				parts = append(parts, fmt.Sprintf("**Context:** %d", params.ContextWindow))
			}
			return strings.Join(parts, "\n")
		}
	case tools.DiagnosticsToolName:
		return "**Project:** diagnostics"
	case agent.AgentToolName:
		var params agent.AgentParams
		if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
			return fmt.Sprintf("**Task:**\n%s", params.Prompt)
		}
	}

	var params map[string]any
	if json.Unmarshal([]byte(t.toolCall.Input), &params) == nil {
		var parts []string
		for key, value := range params {
			displayKey := strings.ReplaceAll(key, "_", " ")
			if len(displayKey) > 0 {
				displayKey = strings.ToUpper(displayKey[:1]) + displayKey[1:]
			}
			parts = append(parts, fmt.Sprintf("**%s:** %v", displayKey, value))
		}
		return strings.Join(parts, "\n")
	}

	return ""
}

// formatResultForCopy formats tool results for clipboard copying.
func (t *baseToolMessageItem) formatResultForCopy() string {
	if t.result == nil {
		return ""
	}

	if v, ok := t.toolRenderer.(*ViewToolRenderContext); ok && v.preview.EncodedSize > 0 {
		return fmt.Sprintf("[Image: %s]", t.result.MIMEType)
	}
	if t.result.Data != "" {
		if strings.HasPrefix(t.result.MIMEType, "image/") {
			return fmt.Sprintf("[Image: %s]", t.result.MIMEType)
		}
		return fmt.Sprintf("[Media: %s]", t.result.MIMEType)
	}

	switch t.toolCall.Name {
	case tools.BashToolName:
		return t.formatBashResultForCopy()
	case tools.ViewToolName:
		return t.formatViewResultForCopy()
	case tools.EditToolName:
		return t.formatEditResultForCopy()
	case tools.MultiEditToolName:
		return t.formatMultiEditResultForCopy()
	case tools.WriteToolName:
		return t.formatWriteResultForCopy()
	case tools.FetchToolName:
		return t.formatFetchResultForCopy()
	case tools.AgenticFetchToolName:
		return t.formatAgenticFetchResultForCopy()
	case tools.WebFetchToolName:
		return t.formatWebFetchResultForCopy()
	case agent.AgentToolName:
		return t.formatAgentResultForCopy()
	case tools.DownloadToolName, tools.SearchToolName, tools.LSToolName, tools.SourcegraphToolName, tools.DiagnosticsToolName, tools.TodosToolName:
		return fmt.Sprintf("```\n%s\n```", t.result.Content)
	default:
		return t.result.Content
	}
}

// formatBashResultForCopy formats bash tool results for clipboard.
func (t *baseToolMessageItem) formatBashResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var meta tools.BashResponseMetadata
	if t.result.Metadata != "" {
		json.Unmarshal([]byte(t.result.Metadata), &meta)
	}

	output := meta.Output
	if output == "" && t.result.Content != tools.BashNoOutput {
		output = t.result.Content
	}

	if output == "" {
		return ""
	}

	return fmt.Sprintf("```bash\n%s\n```", output)
}

// formatViewResultForCopy formats view tool results for clipboard.
func (t *baseToolMessageItem) formatViewResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var meta tools.ViewResponseMetadata
	if t.result.Metadata != "" {
		json.Unmarshal([]byte(t.result.Metadata), &meta)
	}

	if meta.Content == "" {
		return t.result.Content
	}

	lang := ""
	if meta.FilePath != "" {
		ext := strings.ToLower(filepath.Ext(meta.FilePath))
		switch ext {
		case ".go":
			lang = "go"
		case ".js", ".mjs":
			lang = "javascript"
		case ".ts":
			lang = "typescript"
		case ".py":
			lang = "python"
		case ".rs":
			lang = "rust"
		case ".java":
			lang = "java"
		case ".c":
			lang = "c"
		case ".cpp", ".cc", ".cxx":
			lang = "cpp"
		case ".sh", ".bash":
			lang = "bash"
		case ".json":
			lang = "json"
		case ".yaml", ".yml":
			lang = "yaml"
		case ".xml":
			lang = "xml"
		case ".html":
			lang = "html"
		case ".css":
			lang = "css"
		case ".md":
			lang = "markdown"
		}
	}

	var result strings.Builder
	if lang != "" {
		fmt.Fprintf(&result, "```%s\n", lang)
	} else {
		result.WriteString("```\n")
	}
	result.WriteString(meta.Content)
	result.WriteString("\n```")

	return result.String()
}

// formatEditResultForCopy formats edit tool results for clipboard.
func (t *baseToolMessageItem) formatEditResultForCopy() string {
	if t.result == nil || t.result.Metadata == "" {
		if t.result != nil {
			return t.result.Content
		}
		return ""
	}

	var meta tools.EditResponseMetadata
	if json.Unmarshal([]byte(t.result.Metadata), &meta) != nil {
		return t.result.Content
	}

	var params tools.EditParams
	json.Unmarshal([]byte(t.toolCall.Input), &params)

	var result strings.Builder

	if meta.OldContent != "" || meta.NewContent != "" {
		fileName := params.FilePath
		if fileName != "" {
			fileName = fsext.PrettyPath(fileName)
		}
		diffContent, additions, removals := diff.GenerateDiff(meta.OldContent, meta.NewContent, fileName)

		fmt.Fprintf(&result, "Changes: +%d -%d\n", additions, removals)
		result.WriteString("```diff\n")
		result.WriteString(diffContent)
		result.WriteString("\n```")
	}

	return result.String()
}

// formatMultiEditResultForCopy formats multi-edit tool results for clipboard.
func (t *baseToolMessageItem) formatMultiEditResultForCopy() string {
	if t.result == nil || t.result.Metadata == "" {
		if t.result != nil {
			return t.result.Content
		}
		return ""
	}

	var meta tools.MultiEditResponseMetadata
	if json.Unmarshal([]byte(t.result.Metadata), &meta) != nil {
		return t.result.Content
	}

	var params tools.MultiEditParams
	json.Unmarshal([]byte(t.toolCall.Input), &params)

	var result strings.Builder
	if meta.OldContent != "" || meta.NewContent != "" {
		fileName := params.FilePath
		if fileName != "" {
			fileName = fsext.PrettyPath(fileName)
		}
		diffContent, additions, removals := diff.GenerateDiff(meta.OldContent, meta.NewContent, fileName)

		fmt.Fprintf(&result, "Changes: +%d -%d\n", additions, removals)
		result.WriteString("```diff\n")
		result.WriteString(diffContent)
		result.WriteString("\n```")
	}

	return result.String()
}

// formatWriteResultForCopy formats write tool results for clipboard.
func (t *baseToolMessageItem) formatWriteResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.WriteParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	lang := ""
	if params.FilePath != "" {
		ext := strings.ToLower(filepath.Ext(params.FilePath))
		switch ext {
		case ".go":
			lang = "go"
		case ".js", ".mjs":
			lang = "javascript"
		case ".ts":
			lang = "typescript"
		case ".py":
			lang = "python"
		case ".rs":
			lang = "rust"
		case ".java":
			lang = "java"
		case ".c":
			lang = "c"
		case ".cpp", ".cc", ".cxx":
			lang = "cpp"
		case ".sh", ".bash":
			lang = "bash"
		case ".json":
			lang = "json"
		case ".yaml", ".yml":
			lang = "yaml"
		case ".xml":
			lang = "xml"
		case ".html":
			lang = "html"
		case ".css":
			lang = "css"
		case ".md":
			lang = "markdown"
		}
	}

	var result strings.Builder
	fmt.Fprintf(&result, "File: %s\n", fsext.PrettyPath(params.FilePath))
	if lang != "" {
		fmt.Fprintf(&result, "```%s\n", lang)
	} else {
		result.WriteString("```\n")
	}
	result.WriteString(params.Content)
	result.WriteString("\n```")

	return result.String()
}

// formatFetchResultForCopy formats fetch tool results for clipboard.
func (t *baseToolMessageItem) formatFetchResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.FetchParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	var result strings.Builder
	if params.URL != "" {
		fmt.Fprintf(&result, "URL: %s\n", params.URL)
	}
	if params.Format != "" {
		fmt.Fprintf(&result, "Format: %s\n", params.Format)
	}
	if params.Timeout > 0 {
		fmt.Fprintf(&result, "Timeout: %ds\n", params.Timeout)
	}
	result.WriteString("\n")

	result.WriteString(t.result.Content)

	return result.String()
}

// formatAgenticFetchResultForCopy formats agentic fetch tool results for clipboard.
func (t *baseToolMessageItem) formatAgenticFetchResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.AgenticFetchParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	var result strings.Builder
	if params.URL != "" {
		fmt.Fprintf(&result, "URL: %s\n", params.URL)
	}
	if params.Prompt != "" {
		fmt.Fprintf(&result, "Prompt: %s\n\n", params.Prompt)
	}

	result.WriteString("```markdown\n")
	result.WriteString(t.result.Content)
	result.WriteString("\n```")

	return result.String()
}

// formatWebFetchResultForCopy formats web fetch tool results for clipboard.
func (t *baseToolMessageItem) formatWebFetchResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var params tools.WebFetchParams
	if json.Unmarshal([]byte(t.toolCall.Input), &params) != nil {
		return t.result.Content
	}

	var result strings.Builder
	fmt.Fprintf(&result, "URL: %s\n\n", params.URL)
	result.WriteString("```markdown\n")
	result.WriteString(t.result.Content)
	result.WriteString("\n```")

	return result.String()
}

// formatAgentResultForCopy formats agent tool results for clipboard.
func (t *baseToolMessageItem) formatAgentResultForCopy() string {
	if t.result == nil {
		return ""
	}

	var result strings.Builder

	if t.result.Content != "" {
		fmt.Fprintf(&result, "```markdown\n%s\n```", t.result.Content)
	}

	return result.String()
}

// prettifyToolName returns a human-readable name for tool names.
func prettifyToolName(name string) string {
	switch name {
	case agent.AgentToolName:
		return "Agent"
	case tools.BashToolName:
		return "Bash"
	case tools.JobOutputToolName:
		return "Job: Output"
	case tools.JobKillToolName:
		return "Job: Kill"
	case tools.DownloadToolName:
		return "Download"
	case tools.EditToolName:
		return "Edit"
	case tools.MultiEditToolName:
		return "Multi-Edit"
	case tools.FetchToolName:
		return "Fetch"
	case tools.AgenticFetchToolName:
		return "Agentic Fetch"
	case tools.WebFetchToolName:
		return "Fetch"
	case tools.WebSearchToolName:
		return "Search"
	case tools.SearchToolName:
		return "Search"
	case tools.LSToolName:
		return "List"
	case tools.SourcegraphToolName:
		return "Sourcegraph"
	case tools.TrafficCaptureToolName:
		return "Traffic Capture"
	case tools.TodosToolName:
		return "To-Do"
	case tools.ViewToolName:
		return "View"
	case tools.WriteToolName:
		return "Write"
	default:
		return humanizedToolName(name)
	}
}
