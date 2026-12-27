package tools

import (
	"testing"

	"github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/stretchr/testify/require"
)

func TestMCPToolInfoInlinesLocalDefsAndHandlesCycles(t *testing.T) {
	t.Parallel()
	schema := map[string]any{
		"type": "object",
		"$defs": map[string]any{
			"Filter": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"field": map[string]any{"type": "string"},
					"child": map[string]any{"$ref": "#/$defs/Filter"},
				},
			},
		},
		"properties": map[string]any{
			"where": map[string]any{
				"$ref":        "#/$defs/Filter",
				"description": "override description",
			},
		},
		"required": []any{"where"},
	}

	tool := &Tool{
		mcpName: "srv",
		tool: &mcp.Tool{
			Name:        "query",
			Description: "Run query",
			InputSchema: schema,
		},
	}

	info := tool.Info()
	require.Equal(t, []string{"where"}, info.Required)
	where, ok := info.Parameters["where"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "object", where["type"])
	require.Equal(t, "override description", where["description"])
	_, hasRef := where["$ref"]
	require.False(t, hasRef, "$ref should be inlined away")
	props, ok := where["properties"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, props, "field")
	// Recursive child ref degrades safely to {}.
	child, ok := props["child"].(map[string]any)
	require.True(t, ok)
	require.Empty(t, child)
}
