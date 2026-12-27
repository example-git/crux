package chat

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/ui/styles"
)

var activeCountRe = regexp.MustCompile(`(?m)^Active \((\d+)\):`)

// ToolPaletteMessageItem renders tool_palette calls as a compact 1-line card
// that expands on click to show the full active/inactive breakdown.
type ToolPaletteMessageItem struct {
	*baseToolMessageItem
}

var _ ToolMessageItem = (*ToolPaletteMessageItem)(nil)

// NewToolPaletteMessageItem creates a new [ToolPaletteMessageItem].
func NewToolPaletteMessageItem(
	sty *styles.Styles,
	toolCall message.ToolCall,
	result *message.ToolResult,
	canceled bool,
) ToolMessageItem {
	return &ToolPaletteMessageItem{
		baseToolMessageItem: newBaseToolMessageItem(sty, toolCall, result, &ToolPaletteRenderContext{}, canceled),
	}
}

// ToolPaletteRenderContext renders tool_palette tool messages.
type ToolPaletteRenderContext struct{}

type toolPaletteCallParams struct {
	Action string   `json:"action"`
	Tools  []string `json:"tools"`
}

func summarizeToolPaletteParams(raw string) []string {
	var p toolPaletteCallParams
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		p.Action = partialJSONString(raw, "action")
		p.Tools = partialJSONStringList(raw, "tools")
	}
	action := strings.TrimSpace(p.Action)
	if action == "" {
		return nil
	}
	if len(p.Tools) == 0 {
		return []string{action}
	}
	return []string{action + " " + strings.Join(p.Tools, ", ")}
}

// RenderTool implements [ToolRenderer].
func (r *ToolPaletteRenderContext) RenderTool(sty *styles.Styles, width int, opts *ToolRenderOpts) string {
	cappedWidth := width
	toolParams := summarizeToolPaletteParams(opts.ToolCall.Input)

	if opts.IsPending() {
		if len(toolParams) > 0 {
			return pendingToolWithParam(sty, "Tools", toolParams[0], opts.Anim, opts.Compact)
		}
		return pendingTool(sty, "Tools", opts.Anim, opts.Compact)
	}

	if opts.HasResult() && !opts.Result.IsError {
		if m := activeCountRe.FindStringSubmatch(opts.Result.Content); len(m) == 2 {
			suffix := m[1] + " active"
			if len(toolParams) > 0 {
				toolParams[0] += " · " + suffix
			} else {
				toolParams = []string{suffix}
			}
		}
	}

	header := toolHeader(sty, opts.Status, "Tools", cappedWidth, opts, toolParams...)
	if opts.Compact {
		return header
	}
	if earlyState, ok := toolEarlyStateContent(sty, opts, cappedWidth); ok {
		return joinToolParts(header, earlyState)
	}
	if opts.HasEmptyResult() || (!opts.ExpandedContent && !opts.Result.IsError) {
		return header
	}
	bodyWidth := toolBodyWidth(sty, cappedWidth)
	body := toolOutputPlainContent(sty, opts.Result.Content, bodyWidth, opts.ExpandedContent)
	return joinToolParts(header, body)
}
