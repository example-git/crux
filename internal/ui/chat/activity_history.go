package chat

import (
	"fmt"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/ui/list"
	"github.com/example-git/crux/internal/ui/styles"
)

const ActivityHistoryLimit = 20

const activityHistoryStubID = "activity-history-stub"

type activityHistoryStubItem struct {
	*list.Versioned
	*highlightableMessageItem
	*focusableMessageItem
	count    int
	hidden   []MessageItem
	expanded bool
	sty      *styles.Styles
}

var (
	_ Expandable          = (*activityHistoryStubItem)(nil)
	_ SearchExpandable    = (*activityHistoryStubItem)(nil)
	_ list.Focusable      = (*activityHistoryStubItem)(nil)
	_ list.MouseClickable = (*activityHistoryStubItem)(nil)
)

func (a *activityHistoryStubItem) IsExpanded() bool {
	return a.expanded
}

func (a *activityHistoryStubItem) SetExpanded(expanded bool) {
	if len(a.hidden) == 0 || a.expanded == expanded {
		return
	}
	a.expanded = expanded
	a.Bump()
}

func (a *activityHistoryStubItem) rawContent(width int, expanded bool) string {
	if !expanded || len(a.hidden) == 0 {
		suffix := ""
		if len(a.hidden) > 0 {
			suffix = " [click or space to expand]"
		}
		return a.sty.Resource.AdditionalText.Render(fmt.Sprintf("… %d older agent/task activities hidden%s", a.count, suffix))
	}
	parts := make([]string, 0, len(a.hidden)+1)
	parts = append(parts, a.sty.Resource.AdditionalText.Render(fmt.Sprintf("▾ %d older agent/task activities [click or space to collapse]", a.count)))
	childWidth := max(1, width-MessageLeftPaddingTotal)
	for _, item := range a.hidden {
		parts = append(parts, item.Render(childWidth))
	}
	return strings.Join(parts, "\n\n")
}

func (a *activityHistoryStubItem) RawRenderExpanded(width int) string {
	return a.rawContent(width, true)
}

func newActivityHistoryStubItem(sty *styles.Styles, count int, hidden []MessageItem, expanded bool) *activityHistoryStubItem {
	v := list.NewVersioned()
	return &activityHistoryStubItem{
		Versioned:                v,
		highlightableMessageItem: defaultHighlighter(sty, v),
		focusableMessageItem:     newFocusableMessageItem(v),
		count:                    count,
		hidden:                   hidden,
		expanded:                 expanded,
		sty:                      sty,
	}
}

func (a *activityHistoryStubItem) ID() string {
	return activityHistoryStubID
}

func (a *activityHistoryStubItem) Finished() bool {
	return true
}

// Hidden children can change independently of the stub's render version.
func (a *activityHistoryStubItem) SearchCacheable() bool {
	return len(a.hidden) == 0
}

func (a *activityHistoryStubItem) ToggleExpanded() bool {
	if len(a.hidden) == 0 {
		return false
	}
	a.expanded = !a.expanded
	a.Bump()
	return a.expanded
}

func (a *activityHistoryStubItem) HandleMouseClick(btn ansi.MouseButton, _, _ int) bool {
	return btn == ansi.MouseLeft && len(a.hidden) > 0
}

func (a *activityHistoryStubItem) RawRender(width int) string {
	raw := a.rawContent(width, a.expanded)
	innerWidth := max(1, width-MessageLeftPaddingTotal)
	return a.renderHighlighted(raw, innerWidth, termstyle.Height(raw))
}

func (a *activityHistoryStubItem) Render(width int) string {
	style := a.sty.Messages.ToolCallBlurred
	if a.focused {
		style = a.sty.Messages.ToolCallFocused
	}
	prefix := style.Render()
	lines := strings.Split(a.RawRender(width), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

func CompactActivityHistory(sty *styles.Styles, items []MessageItem, limit int) []MessageItem {
	if limit < 0 {
		limit = 0
	}

	hiddenCount := 0
	var priorHidden []MessageItem
	priorExpanded := false
	activityCount := 0
	stubIndex := -1
	for i, item := range items {
		if stub, ok := item.(*activityHistoryStubItem); ok {
			hiddenCount += stub.count
			priorHidden = append(priorHidden, stub.hidden...)
			priorExpanded = priorExpanded || stub.expanded
			if stubIndex < 0 {
				stubIndex = i
			}
			continue
		}
		if IsAgentTaskActivity(item) && item.Finished() {
			activityCount++
		}
	}

	pruneCount := max(0, activityCount-limit)
	if pruneCount == 0 && hiddenCount == 0 {
		return items
	}

	pruned := make([]MessageItem, 0, len(priorHidden)+pruneCount)
	pruned = append(pruned, priorHidden...)
	remaining := pruneCount
	for _, item := range items {
		if remaining > 0 && IsAgentTaskActivity(item) && item.Finished() {
			pruned = append(pruned, item)
			remaining--
		}
	}

	stub := newActivityHistoryStubItem(sty, hiddenCount+pruneCount, pruned, priorExpanded)
	result := make([]MessageItem, 0, len(items)-pruneCount)
	remaining = pruneCount
	stubAdded := false
	for i, item := range items {
		if _, ok := item.(*activityHistoryStubItem); ok {
			if !stubAdded && i == stubIndex {
				result = append(result, stub)
				stubAdded = true
			}
			continue
		}
		if remaining > 0 && IsAgentTaskActivity(item) && item.Finished() {
			if !stubAdded && stubIndex < 0 {
				result = append(result, stub)
				stubAdded = true
			}
			remaining--
			continue
		}
		result = append(result, item)
	}
	return result
}

func IsToolActivity(item list.Item) bool {
	switch item.(type) {
	case ToolMessageItem, *activityHistoryStubItem, *taskNotificationMessageItem:
		return true
	default:
		return false
	}
}

func IsAgentTaskActivity(item MessageItem) bool {
	if _, ok := item.(*taskNotificationMessageItem); ok {
		return true
	}
	toolItem, ok := item.(ToolMessageItem)
	if !ok {
		return false
	}
	switch toolItem.ToolCall().Name {
	case agent.AgentToolName,
		tools.TaskListToolName,
		tools.TaskOutputToolName,
		tools.TaskStopToolName,
		tools.TaskRestartToolName,
		tools.TaskContinueToolName,
		tools.JobListToolName,
		tools.JobOutputToolName,
		tools.JobKillToolName:
		return true
	default:
		return false
	}
}
