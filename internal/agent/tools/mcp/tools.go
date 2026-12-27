package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/example-git/crux/internal/config"
	mcpoauth "github.com/example-git/crux/internal/oauth/mcp"
	"github.com/example-git/crux/internal/pathtranslate"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Tool = mcp.Tool

// ToolResult represents the result of running an MCP tool.
type ToolResult struct {
	Type        string
	Content     string
	Data        []byte
	MediaType   string
	SourcePaths []string
}

// Tools returns all available MCP tools.
func (runtime *Manager) Tools() iter.Seq2[string, []*Tool] {
	if runtime.ctx.Err() != nil {
		return func(func(string, []*Tool) bool) {}
	}
	return runtime.allTools.Seq2()
}

// RunTool runs an MCP tool with the given input parameters.
func (runtime *Manager) RunTool(ctx context.Context, cfg *config.ConfigStore, name, toolName string, input string) (ToolResult, error) {
	if err := runtime.requireStore(cfg); err != nil {
		return ToolResult{}, err
	}
	ctx, done, admissionErr := runtime.admit(ctx)
	if admissionErr != nil {
		return ToolResult{}, admissionErr
	}
	defer done()
	var args map[string]any
	if err := json.Unmarshal([]byte(input), &args); err != nil {
		return ToolResult{}, fmt.Errorf("error parsing parameters: %s", err)
	}

	c, err := runtime.getOrRenewClient(ctx, cfg, name)
	if err != nil {
		return ToolResult{}, err
	}
	result, err := c.CallTool(ctx, &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil && ctx.Err() == nil {
		runtime.lastHealthy.Del(name)
		renewed, renewErr := runtime.getOrRenewClient(ctx, cfg, name)
		if renewErr != nil {
			return ToolResult{}, renewErr
		}
		if renewed != c {
			c = renewed
			result, err = c.CallTool(ctx, &mcp.CallToolParams{
				Name:      toolName,
				Arguments: args,
			})
		}
	}
	if err != nil {
		return ToolResult{}, err
	}
	runtime.recordHealthy(name, c)

	if len(result.Content) == 0 {
		return ToolResult{Type: "text", Content: ""}, nil
	}

	var textParts []string
	var imageData []byte
	var imageMimeType string
	var imageSources []string
	var audioData []byte
	var audioMimeType string

	for _, v := range result.Content {
		switch content := v.(type) {
		case *mcp.TextContent:
			textParts = append(textParts, content.Text)
		case *mcp.ImageContent:
			if imageData == nil {
				var err error
				imageSources, err = ImageSourceMetadata(content.Meta)
				if err != nil {
					return ToolResult{}, err
				}
				imageData = content.Data
				imageMimeType = content.MIMEType
			}
		case *mcp.AudioContent:
			if audioData == nil {
				audioData = content.Data
				audioMimeType = content.MIMEType
			}
		case *mcp.EmbeddedResource:
			resource, err := ResourceResult([]*ResourceContents{content.Resource})
			if err != nil {
				return ToolResult{}, err
			}
			if resource.Content != "" {
				textParts = append(textParts, resource.Content)
			}
			if resource.Type == "image" && imageData == nil {
				sources, err := ImageSourceMetadata(content.Meta)
				if err != nil {
					return ToolResult{}, err
				}
				imageData, imageMimeType, imageSources = resource.Data, resource.MediaType, resource.SourcePaths
				imageSources = append(imageSources, sources...)
			}
		default:
			textParts = append(textParts, fmt.Sprintf("%v", v))
		}
	}

	textContent := strings.Join(textParts, "\n")

	// We need to make sure the data is base64
	// when using something like docker + playwright the data was not returned correctly.
	if imageData != nil {
		sources, err := ImageSourceMetadata(result.Meta)
		if err != nil {
			return ToolResult{}, err
		}
		imageSources = append(imageSources, sources...)
		return ToolResult{
			Type:        "image",
			Content:     textContent,
			Data:        ensureRawBytes(imageData),
			MediaType:   imageMimeType,
			SourcePaths: imageSources,
		}, nil
	}

	if audioData != nil {
		return ToolResult{
			Type:      "media",
			Content:   textContent,
			Data:      ensureRawBytes(audioData),
			MediaType: audioMimeType,
		}, nil
	}

	return ToolResult{
		Type:    "text",
		Content: textContent,
	}, nil
}

func ImageSourceMetadata(metadata mcp.Meta) ([]string, error) {
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	return pathtranslate.ToolImageSources(string(encoded), "")
}

func ResourceResult(contents []*ResourceContents) (ToolResult, error) {
	result := ToolResult{Type: "text"}
	var textParts []string
	for _, content := range contents {
		if content == nil {
			continue
		}
		data := content.Blob
		mediaType := content.MIMEType
		if len(data) == 0 && strings.HasPrefix(strings.ToLower(mediaType), "image/") {
			data = []byte(content.Text)
		}
		if len(data) > 0 {
			data = ensureRawBytes(data)
			detected := http.DetectContentType(data)
			if strings.HasPrefix(strings.ToLower(mediaType), "image/") || strings.HasPrefix(detected, "image/") {
				if result.Type == "image" {
					return ToolResult{}, fmt.Errorf("MCP resource responses with multiple images are not supported")
				}
				if !strings.HasPrefix(strings.ToLower(mediaType), "image/") {
					mediaType = detected
				}
				result.Type, result.Data, result.MediaType = "image", data, mediaType
				sources, err := ImageSourceMetadata(content.Meta)
				if err != nil {
					return ToolResult{}, err
				}
				result.SourcePaths = append(sources, content.URI)
				continue
			}
		}
		if content.Text != "" {
			textParts = append(textParts, content.Text)
		} else if len(content.Blob) > 0 {
			textParts = append(textParts, string(content.Blob))
		}
	}
	result.Content = strings.Join(textParts, "\n")
	return result, nil
}

// RefreshTools gets the updated list of tools from the MCP and updates the
// workspace state.
func (runtime *Manager) RefreshTools(ctx context.Context, cfg *config.ConfigStore, name string) {
	if err := runtime.requireStore(cfg); err != nil {
		return
	}
	ctx, done, admissionErr := runtime.serverOperation(ctx, name)
	if admissionErr != nil {
		return
	}
	defer done()
	session, ok := runtime.sessions.Get(name)
	if !ok {
		slog.Warn("Refresh tools: no session", "name", name)
		return
	}

	tools, err := getTools(mcpoauth.WithoutInteractive(ctx), session)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, mcpoauth.ErrInteractiveAuthRequired) {
			if errors.Is(err, context.DeadlineExceeded) {
				runtime.markStale(name, "tools", func() { runtime.RefreshTools(context.Background(), cfg, name) })
			}
			slog.Warn("Refresh tools skipped; keeping live session", "name", name, "error", err)
			return
		}
		runtime.updateState(name, StateError, err, nil, Counts{})
		return
	}

	toolCount := runtime.updateTools(cfg, name, tools)

	prev, _ := runtime.states.Get(name)
	prev.Counts.Tools = toolCount
	runtime.updateState(name, StateConnected, nil, session, prev.Counts)
}

// registerSessionTools lists the tools a live session exposes and writes them
// into the shared registry, returning the number registered after any
// configured allow/deny filtering. It is the single seam through which a
// (re)connected session's tools enter the registry, so both the initial
// connect and a lazy renew repopulate the tool list the agent sends to the LLM
// instead of leaving it empty.
func (runtime *Manager) registerSessionTools(ctx context.Context, cfg *config.ConfigStore, name string, sess *ClientSession) (int, error) {
	tools, err := getTools(ctx, sess)
	if err != nil {
		return 0, err
	}
	return runtime.updateTools(cfg, name, tools), nil
}

func getTools(ctx context.Context, session *ClientSession) ([]*Tool, error) {
	// Always call ListTools to get the actual available tools.
	// The InitializeResult Capabilities.Tools field may be an empty object {},
	// which is valid per MCP spec, but we still need to call ListTools to discover tools.
	result, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	return result.Tools, nil
}

func (runtime *Manager) updateTools(cfg *config.ConfigStore, name string, tools []*Tool) int {
	mcpCfg, ok := cfg.Config().MCP[name]
	if ok {
		tools = filterTools(mcpCfg, tools)
	}
	if len(tools) == 0 {
		runtime.allTools.Del(name)
		return 0
	}
	runtime.allTools.Set(name, tools)
	return len(tools)
}

// filterTools filters tools based on enabled_tools (allow list) and
// disabled_tools (deny list) from the MCP config.
func filterTools(mcpCfg config.MCPConfig, tools []*Tool) []*Tool {
	if len(mcpCfg.EnabledTools) > 0 {
		filtered := make([]*Tool, 0, len(mcpCfg.EnabledTools))
		for _, tool := range tools {
			if slices.Contains(mcpCfg.EnabledTools, tool.Name) {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}

	if len(mcpCfg.DisabledTools) > 0 {
		filtered := make([]*Tool, 0, len(tools))
		for _, tool := range tools {
			if !slices.Contains(mcpCfg.DisabledTools, tool.Name) {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}

	return tools
}

// ensureRawBytes normalizes MCP media data into raw binary bytes.
//
// The MCP Go SDK's json.Unmarshal normally base64-decodes
// ImageContent.Data into raw bytes automatically. However, some MCP
// transports (notably Docker over stdio) can deliver data in
// unexpected formats. This function handles both cases:
//
//   - If data looks like a valid base64 string (ASCII-only, decodable)
//     it is decoded and the raw bytes are returned.
//   - If data is already raw binary (contains bytes > 127) it is
//     returned as-is.
func ensureRawBytes(data []byte) []byte {
	if len(data) == 0 {
		return data
	}

	normalized := normalizeBase64Input(data)
	if decoded, ok := decodeBase64(normalized); ok {
		return decoded
	}

	// Already raw binary — return unchanged.
	return data
}

func normalizeBase64Input(data []byte) []byte {
	normalized := strings.Join(strings.Fields(string(data)), "")
	return []byte(normalized)
}

func decodeBase64(data []byte) ([]byte, bool) {
	if len(data) == 0 {
		return data, true
	}

	for _, b := range data {
		if b > 127 {
			return nil, false
		}
	}

	s := string(data)
	decoded, err := base64.StdEncoding.DecodeString(s)
	if err == nil {
		return decoded, true
	}
	decoded, err = base64.RawStdEncoding.DecodeString(s)
	if err == nil {
		return decoded, true
	}
	return nil, false
}
