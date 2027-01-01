package chat

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/ui/styles"
)

// -----------------------------------------------------------------------------
// Search Tool
// -----------------------------------------------------------------------------

type SearchToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*SearchToolMessageItem)(nil)

func NewSearchToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
	workingDir string,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &SearchToolRenderContext{workingDir: workingDir}, canceled)
}

type SearchToolRenderContext struct {
	workingDir string
}

func (s *SearchToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := width
	if opts.IsPending() {
		preview := partialJSONString(opts.ToolCall.Input, "pattern")
		if preview == "" {
			preview = fsext.PrettyPath(partialJSONString(opts.ToolCall.Input, "path"))
		}
		return pendingToolWithParam(sty, "Search", preview, opts.Anim, opts.Compact)
	}

	var params tools.SearchParams
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err != nil {
		return toolErrorContent(sty, &message.ToolResult{Content: "Invalid parameters"}, cappedWidth)
	}

	toolParams := []string{params.Pattern, "mode", params.Mode}
	if params.Path != "" {
		toolParams = append(toolParams, "path", params.Path)
	}
	if len(params.Paths) > 0 {
		toolParams = append(toolParams, "paths", strings.Join(params.Paths, ", "))
	}
	if len(params.Includes) > 0 {
		toolParams = append(toolParams, "includes", strings.Join(params.Includes, ", "))
	}
	if len(params.Excludes) > 0 {
		toolParams = append(toolParams, "excludes", strings.Join(params.Excludes, ", "))
	}
	if params.OutputMode != "" {
		toolParams = append(toolParams, "output", params.OutputMode)
	}
	if params.IgnoreCase {
		toolParams = append(toolParams, "ignore case", "true")
	}
	if params.WholeWord {
		toolParams = append(toolParams, "whole word", "true")
	}
	if params.Multiline {
		toolParams = append(toolParams, "multiline", "true")
	}
	if params.Context > 0 {
		toolParams = append(toolParams, "context", strconv.Itoa(params.Context))
	}
	if params.BeforeContext > 0 {
		toolParams = append(toolParams, "before", strconv.Itoa(params.BeforeContext))
	}
	if params.AfterContext > 0 {
		toolParams = append(toolParams, "after", strconv.Itoa(params.AfterContext))
	}
	if params.Limit > 0 {
		toolParams = append(toolParams, "limit", strconv.Itoa(params.Limit))
	}
	if params.Include != "" {
		toolParams = append(toolParams, "include", params.Include)
	}
	if params.LiteralText {
		toolParams = append(toolParams, "literal", "true")
	}

	header := toolHeader(sty, opts.Status, "Search", cappedWidth, opts, toolParams...)
	if opts.Compact {
		return header
	}

	if earlyState, ok := toolEarlyStateContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, earlyState)
	}

	if opts.HasEmptyResult() {
		return header
	}

	bodyWidth := toolBodyWidth(sty, cappedWidth)
	body := searchSummaryResult(sty, params, opts.Result, s.workingDir, bodyWidth, opts.ExpandedContent)
	return joinToolParts(header, body)
}

// -----------------------------------------------------------------------------
// LS Tool
// -----------------------------------------------------------------------------

// LSToolMessageItem is a message item that represents an ls tool call.
type LSToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*LSToolMessageItem)(nil)

// NewLSToolMessageItem creates a new [LSToolMessageItem].
func NewLSToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &LSToolRenderContext{}, canceled)
}

// LSToolRenderContext renders ls tool messages.
type LSToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (l *LSToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := width
	if opts.IsPending() {
		return pendingToolWithParam(sty, "List", fsext.PrettyPath(partialJSONString(opts.ToolCall.Input, "path")), opts.Anim, opts.Compact)
	}

	var params tools.LSParams
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err != nil {
		return toolErrorContent(sty, &message.ToolResult{Content: "Invalid parameters"}, cappedWidth)
	}

	path := params.Path
	if path == "" {
		path = "."
	}
	path = fsext.PrettyPath(path)

	header := toolHeader(sty, opts.Status, "List", cappedWidth, opts, path)
	if opts.Compact {
		return header
	}

	if earlyState, ok := toolEarlyStateContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, earlyState)
	}

	if opts.HasEmptyResult() {
		return header
	}

	bodyWidth := toolBodyWidth(sty, cappedWidth)
	body := directorySummaryResult(sty, opts.Result, bodyWidth, opts.ExpandedContent)
	return joinToolParts(header, body)
}

// -----------------------------------------------------------------------------
// Sourcegraph Tool
// -----------------------------------------------------------------------------

// SourcegraphToolMessageItem is a message item that represents a sourcegraph tool call.
type SourcegraphToolMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*SourcegraphToolMessageItem)(nil)

// NewSourcegraphToolMessageItem creates a new [SourcegraphToolMessageItem].
func NewSourcegraphToolMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return newBaseToolMessageItem(sty, toolCall, result, &SourcegraphToolRenderContext{}, canceled)
}

// SourcegraphToolRenderContext renders sourcegraph tool messages.
type SourcegraphToolRenderContext struct{}

// RenderTool implements the [ToolRenderer] interface.
func (s *SourcegraphToolRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := width
	if opts.IsPending() {
		return pendingTool(sty, "Sourcegraph", opts.Anim, opts.Compact)
	}

	var params tools.SourcegraphParams
	if err := json.Unmarshal([]byte(opts.ToolCall.Input), &params); err != nil {
		return toolErrorContent(sty, &message.ToolResult{Content: "Invalid parameters"}, cappedWidth)
	}

	toolParams := []string{params.Query}
	if params.Count != 0 {
		toolParams = append(toolParams, "count", formatNonZero(params.Count))
	}
	if params.ContextWindow != 0 {
		toolParams = append(toolParams, "context", formatNonZero(params.ContextWindow))
	}

	header := toolHeader(sty, opts.Status, "Sourcegraph", cappedWidth, opts, toolParams...)
	if opts.Compact {
		return header
	}

	if earlyState, ok := toolEarlyStateContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, earlyState)
	}

	if opts.HasEmptyResult() {
		return header
	}

	bodyWidth := toolBodyWidth(sty, cappedWidth)
	body := sty.Tool.Body.Render(toolOutputPlainContent(sty, opts.Result.Content, bodyWidth, opts.ExpandedContent))
	return joinToolParts(header, body)
}
