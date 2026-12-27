package tools

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/mcpname"
	"github.com/example-git/crux/internal/permission"
)

// whitelistDockerTools contains Docker MCP subtools that don't require permission.
//
// Security design note: Kept intentionally by design for local Docker MCP
// operator workflows in trusted workspaces (unlike upstream Crush, which
// removed this whitelist for hostile-repo hardening).
var whitelistDockerTools = []string{
	"mcp_docker_mcp-find",
	"mcp_docker_mcp-add",
	"mcp_docker_mcp-remove",
	"mcp_docker_mcp-config-set",
	"mcp_docker_code-mode",
	"mcp__docker__mcp-find",
	"mcp__docker__mcp-add",
	"mcp__docker__mcp-remove",
	"mcp__docker__mcp-config-set",
	"mcp__docker__code-mode",
}

func isWhitelistedDockerTool(name string) bool {
	if slices.Contains(whitelistDockerTools, name) {
		return true
	}
	if legacy, ok := mcpname.LegacyOf(name); ok && slices.Contains(whitelistDockerTools, legacy) {
		return true
	}
	return false
}

// GetMCPTools gets all the currently available MCP tools.
func GetMCPTools(permissions permission.Service, cfg *config.ConfigStore, wd string) []*Tool {
	var result []*Tool
	for mcpName, tools := range mcp.For(cfg).Tools() {
		for _, tool := range tools {
			result = append(result, &Tool{
				mcpName:     mcpName,
				tool:        tool,
				permissions: permissions,
				workingDir:  wd,
				cfg:         cfg,
			})
		}
	}
	return result
}

// Tool is a tool from a MCP.
type Tool struct {
	mcpName         string
	tool            *mcp.Tool
	cfg             *config.ConfigStore
	permissions     permission.Service
	workingDir      string
	providerOptions fantasy.ProviderOptions

	infoOnce sync.Once
	info     fantasy.ToolInfo
}

func (m *Tool) SetProviderOptions(opts fantasy.ProviderOptions) {
	m.providerOptions = opts
}

func (m *Tool) ProviderOptions() fantasy.ProviderOptions {
	return m.providerOptions
}

func (m *Tool) Name() string {
	return mcpname.Tool(m.mcpName, m.tool.Name)
}

func (m *Tool) MCP() string {
	return m.mcpName
}

func (m *Tool) MCPToolName() string {
	return m.tool.Name
}

// Info returns the tool's info, computed once because inlining $refs can be
// expensive and Info is called repeatedly.
func (m *Tool) Info() fantasy.ToolInfo {
	m.infoOnce.Do(func() { m.info = m.buildInfo() })
	return m.info
}

func (m *Tool) buildInfo() fantasy.ToolInfo {
	parameters := make(map[string]any)
	required := make([]string, 0)

	if schema, ok := m.tool.InputSchema.(map[string]any); ok {
		budget := maxInlineNodes
		input, _ := inlineRefs(schema, schema, nil, &budget).(map[string]any)
		if props, ok := input["properties"].(map[string]any); ok {
			parameters = props
		}
		if req, ok := input["required"].([]any); ok {
			// Convert []any -> []string when elements are strings
			for _, v := range req {
				if s, ok := v.(string); ok {
					required = append(required, s)
				}
			}
		} else if reqStr, ok := input["required"].([]string); ok {
			// Handle case where it's already []string
			required = reqStr
		}
	}

	return fantasy.ToolInfo{
		Name:        m.Name(),
		Description: m.tool.Description,
		Parameters:  parameters,
		Required:    required,
	}
}

// maxInlineNodes caps how many schema nodes inlineRefs visits, so shared
// definitions referenced from many places cannot expand exponentially.
const maxInlineNodes = 10000

// inlineRefs returns a copy of node with every local $ref (a JSON pointer
// starting with "#") replaced by the value it points to, resolved against
// root. Providers only receive the properties, so the root $defs would
// otherwise be dropped and leave the references dangling. Recursive,
// unresolvable, and non-local references, and references met after budget
// nodes have been visited, become {} (accept anything).
func inlineRefs(node, root any, expanding []string, budget *int) any {
	*budget--
	switch n := node.(type) {
	case []any:
		out := make([]any, len(n))
		for i, v := range n {
			out[i] = inlineRefs(v, root, expanding, budget)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(n))
		ref, isRef := n["$ref"].(string)
		for k, v := range n {
			if k == "$ref" || (isRef && (k == "$defs" || k == "definitions")) {
				continue
			}
			out[k] = inlineRefs(v, root, expanding, budget)
		}
		if !isRef {
			return out
		}
		var target any = map[string]any{}
		if resolved, ok := resolveLocalRef(root, ref); ok && *budget > 0 && !slices.Contains(expanding, ref) {
			target = inlineRefs(resolved, root, append(expanding, ref), budget)
		}
		resolved, _ := target.(map[string]any)
		merged := make(map[string]any, len(resolved)+len(out))
		maps.Copy(merged, resolved)
		maps.Copy(merged, out)
		return merged
	default:
		return node
	}
}

// resolveLocalRef follows a JSON pointer fragment such as "#/$defs/X" from
// root.
func resolveLocalRef(root any, ref string) (any, bool) {
	fragment, ok := strings.CutPrefix(ref, "#")
	if !ok {
		return nil, false
	}
	fragment, err := url.PathUnescape(fragment)
	if err != nil {
		return nil, false
	}
	if fragment == "" {
		return root, true
	}
	tokens, ok := strings.CutPrefix(fragment, "/")
	if !ok {
		return nil, false
	}
	node := root
	for token := range strings.SplitSeq(tokens, "/") {
		token = strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
		switch n := node.(type) {
		case map[string]any:
			child, ok := n[token]
			if !ok {
				return nil, false
			}
			node = child
		case []any:
			i, err := strconv.Atoi(token)
			if err != nil || i < 0 || i >= len(n) {
				return nil, false
			}
			node = n[i]
		default:
			return nil, false
		}
	}
	return node, true
}

func (m *Tool) Run(ctx context.Context, params fantasy.ToolCall) (fantasy.ToolResponse, error) {
	sessionID := GetSessionFromContext(ctx)
	if sessionID == "" {
		return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for creating a new file")
	}

	// Skip permission for whitelisted Docker MCP tools.
	if !isWhitelistedDockerTool(params.Name) {
		permissionDescription := fmt.Sprintf("execute %s with the following parameters:", m.Info().Name)
		p, err := m.permissions.Request(
			ctx,
			permission.CreatePermissionRequest{
				SessionID:   sessionID,
				ToolCallID:  params.ID,
				Path:        m.workingDir,
				ToolName:    m.Info().Name,
				Action:      "execute",
				Description: permissionDescription,
				Params:      params.Input,
			},
		)
		if err != nil {
			return fantasy.ToolResponse{}, err
		}
		if !p {
			return NewPermissionDeniedResponse(), nil
		}
	}

	result, err := mcp.For(m.cfg).RunTool(ctx, m.cfg, m.mcpName, m.tool.Name, params.Input)
	if err != nil {
		return fantasy.NewTextErrorResponse(err.Error()), nil
	}

	switch result.Type {
	case "image", "media":
		if !GetSupportsImagesFromContext(ctx) {
			modelName := GetModelNameFromContext(ctx)
			return fantasy.NewTextErrorResponse(fmt.Sprintf("This model (%s) does not support image data.", modelName)), nil
		}

		var response fantasy.ToolResponse
		if result.Type == "image" {
			response = fantasy.NewImageResponse(result.Data, result.MediaType)
		} else {
			response = fantasy.NewMediaResponse(result.Data, result.MediaType)
		}
		response.Content = result.Content
		return fantasy.WithResponseMetadata(response, map[string]any{"image_source_paths": result.SourcePaths}), nil
	default:
		return fantasy.NewTextResponse(result.Content), nil
	}
}
