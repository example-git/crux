package chat

import (
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestPartialJSONStreamingHeaders(t *testing.T) {
	t.Parallel()

	require.Equal(t, "/Users/example/crush/main.go", partialJSONString(`{"file_path":"/Users/example/crush/main.go`, "file_path"))
	require.Equal(t, "ls -la", partialJSONString(`{"command":"ls -la`, "command"))
	require.Equal(t, "enable", partialJSONString(`{"action":"enable","tools":["@lsp","@web`, "action"))
	require.Equal(t, []string{"@lsp", "@web"}, partialJSONStringList(`{"action":"enable","tools":["@lsp","@web`, "tools"))
	require.Equal(t, "", partialJSONString(`{"other":"val"}`, "file_path"))

	sty := styles.ThemeForProvider("")
	pending := NewToolMessageItem(&sty, "message", message.ToolCall{
		ID:    "tc-1",
		Name:  "view",
		Input: `{"file_path":"/tmp/sample.go`,
	}, nil, false, "")
	rendered := ansi.Strip(pending.Render(80))
	require.Contains(t, rendered, "View")
	require.Contains(t, rendered, "sample.go")
}

func TestToolPaletteCardRenderer(t *testing.T) {
	t.Parallel()

	sty := styles.ThemeForProvider("")
	tc := message.ToolCall{
		ID:       "tp-1",
		Name:     config.ToolPaletteName,
		Input:    `{"action":"enable","tools":["@lsp","@web"]}`,
		Finished: true,
	}
	res := &message.ToolResult{
		ToolCallID: "tp-1",
		Name:       config.ToolPaletteName,
		Content:    "Enabled 2 tool(s): lsp_references, fetch\n\nActive (16): bash, view\nInactive (40): none",
	}

	item := NewToolMessageItem(&sty, "message", tc, res, false, "")
	_, ok := item.(*ToolPaletteMessageItem)
	require.True(t, ok)

	collapsed := ansi.Strip(item.Render(100))
	require.Contains(t, collapsed, "Tools")
	require.Contains(t, collapsed, "enable @lsp, @web")
	require.Contains(t, collapsed, "16 active")
	require.NotContains(t, collapsed, "Inactive (40)")

	item.(*ToolPaletteMessageItem).ToggleExpanded()
	expanded := ansi.Strip(item.Render(100))
	require.Contains(t, expanded, "Inactive (40)")
}
