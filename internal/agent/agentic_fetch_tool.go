package agent

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	fantasy "github.com/example-git/crux/foundation"

	"github.com/example-git/crux/internal/agent/prompt"
	"github.com/example-git/crux/internal/agent/tools"
	"github.com/example-git/crux/internal/config"
	cruxlog "github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/question"
	"github.com/example-git/crux/internal/redact"
)

//go:embed templates/agentic_fetch.md
var agenticFetchToolDescription string

// agenticFetchValidationResult holds the validated parameters from the tool call context.
type agenticFetchValidationResult struct {
	SessionID      string
	AgentMessageID string
}

// validateAgenticFetchParams validates the tool call parameters and extracts required context values.
func validateAgenticFetchParams(ctx context.Context, params tools.AgenticFetchParams) (agenticFetchValidationResult, error) {
	if params.Mode != "" && params.Mode != "normal" && params.Mode != "user" {
		return agenticFetchValidationResult{}, errors.New("mode must be normal or user")
	}
	if params.Mode == "user" && params.URL != "" {
		target, err := url.Parse(params.URL)
		if err != nil || target.Hostname() == "" || (target.Scheme != "http" && target.Scheme != "https") {
			return agenticFetchValidationResult{}, errors.New("URL must be a valid HTTP or HTTPS URL")
		}
		if target.User != nil {
			return agenticFetchValidationResult{}, errors.New("user-mode URLs must not contain embedded credentials")
		}
	}
	if params.Prompt == "" {
		return agenticFetchValidationResult{}, errors.New("prompt is required")
	}

	sessionID := tools.GetSessionFromContext(ctx)
	if sessionID == "" {
		return agenticFetchValidationResult{}, errors.New("session id missing from context")
	}

	agentMessageID := tools.GetMessageFromContext(ctx)
	if agentMessageID == "" {
		return agenticFetchValidationResult{}, errors.New("agent message id missing from context")
	}

	return agenticFetchValidationResult{
		SessionID:      sessionID,
		AgentMessageID: agentMessageID,
	}, nil
}

//go:embed templates/agentic_fetch_prompt.md.tpl
var agenticFetchPromptTmpl []byte

func (c *coordinator) agenticFetchTool(_ context.Context, client *http.Client) (fantasy.AgentTool, error) {
	if client == nil {
		transport := cruxlog.CloneDefaultHTTPTransport()
		transport.MaxIdleConns = 100
		transport.MaxIdleConnsPerHost = 10
		transport.IdleConnTimeout = 90 * time.Second

		client = &http.Client{
			Timeout:   30 * time.Second,
			Transport: cruxlog.WrapHTTPTransport(transport),
		}
	}

	return fantasy.NewParallelAgentTool(
		tools.AgenticFetchToolName,
		agenticFetchToolDescription,
		func(ctx context.Context, params tools.AgenticFetchParams, call fantasy.ToolCall) (response fantasy.ToolResponse, err error) {
			if params.Mode == "user" {
				defer func() {
					response.Content = redact.String(response.Content)
					if err != nil && ctx.Err() == nil {
						response = fantasy.NewTextErrorResponse(redact.String(err.Error()))
						err = nil
					}
				}()
			}
			validationResult, err := validateAgenticFetchParams(ctx, params)
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}

			// Determine description based on mode.
			var description string
			if params.URL != "" {
				description = fmt.Sprintf("Fetch and analyze content from URL: %s", params.URL)
			} else {
				description = "Search the web and analyze results"
			}

			p, err := c.permissions.Request(
				ctx,
				permission.CreatePermissionRequest{
					SessionID:   validationResult.SessionID,
					Path:        c.cfg.WorkingDir(),
					ToolCallID:  call.ID,
					ToolName:    tools.AgenticFetchToolName,
					Action:      "fetch",
					Description: description,
					Params:      tools.AgenticFetchPermissionsParams(params),
				},
			)
			if err != nil {
				return fantasy.ToolResponse{}, err
			}
			if !p {
				return tools.NewPermissionDeniedResponse(), nil
			}

			tmpDir, err := os.MkdirTemp(c.cfg.Config().Options.DataDirectory, "crux-fetch-*")
			if err != nil {
				return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to create temporary directory: %s", err)), nil
			}
			defer os.RemoveAll(tmpDir)

			identity := tools.FetchIdentity{
				Mode:        params.Mode,
				Browser:     c.browserFetch,
				SessionID:   validationResult.SessionID,
				Environment: c.modelSnapshotForContext(ctx).Environment(),
			}
			var fullPrompt string

			if params.URL != "" {
				// URL mode: fetch the URL content first.
				content, err := tools.FetchURLAndConvertWithIdentity(ctx, client, params.URL, call.ID, identity)
				if errors.Is(err, question.ErrCancelled) {
					return tools.NewPermissionDeniedResponse(), nil
				}
				if err != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to fetch URL: %s", err)), nil
				}

				hasLargeContent := len(content) > tools.LargeContentThreshold

				if hasLargeContent {
					tempFile, err := os.CreateTemp(tmpDir, "page-*.md")
					if err != nil {
						return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to create temporary file: %s", err)), nil
					}
					tempFilePath := tempFile.Name()

					if _, err := tempFile.WriteString(content); err != nil {
						tempFile.Close()
						return fantasy.NewTextErrorResponse(fmt.Sprintf("Failed to write content to file: %s", err)), nil
					}
					tempFile.Close()

					fullPrompt = fmt.Sprintf("%s\n\nThe web page from %s has been saved to: %s\n\nUse view and Search in content mode to analyze this file and extract the requested information.", params.Prompt, params.URL, tempFilePath)
				} else {
					fullPrompt = fmt.Sprintf("%s\n\nWeb page URL: %s\n\n<webpage_content>\n%s\n</webpage_content>", params.Prompt, params.URL, content)
				}
			} else {
				// Search mode: let the sub-agent search and fetch as needed.
				fullPrompt = fmt.Sprintf("%s\n\nUse the web_search tool to find relevant information. Break down the question into smaller, focused searches if needed. After searching, use web_fetch to get detailed content from the most relevant results.", params.Prompt)
			}

			promptOpts := []prompt.Option{
				prompt.WithWorkingDir(tmpDir),
			}

			promptTemplate, err := prompt.NewPrompt("agentic_fetch", string(agenticFetchPromptTmpl), promptOpts...)
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("error creating prompt: %s", err)
			}

			runtimeSnapshot := c.modelSnapshotForContext(ctx)
			cfg := runtimeSnapshot.Config()
			_, small, err := c.buildAgentModelsWithSnapshot(ctx, config.Agent{Model: config.SelectedModelTypeLarge}, true, runtimeSnapshot)
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("error building models: %s", err)
			}

			roleInstructions, err := promptTemplate.BuildInstructionsWithSnapshot(ctx, small.ModelCfg.Provider, small.Model.Model(), c.cfg, runtimeSnapshot)
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("error building system prompt: %s", err)
			}
			mainPromptTemplate, err := c.currentSubagentPromptTemplate()
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("error building main prompt: %s", err)
			}
			mainInstructions, err := mainPromptTemplate.BuildInstructionsWithSnapshot(ctx, small.ModelCfg.Provider, small.Model.Model(), c.cfg, runtimeSnapshot)
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("error building main instructions: %s", err)
			}
			instructions := applySubagentInstructions(mainInstructions, true, roleInstructions.String())

			smallProviderCfg, ok := cfg.Providers.Get(small.ModelCfg.Provider)
			if !ok {
				return fantasy.ToolResponse{}, errors.New("small model provider not configured")
			}

			webClient := client
			if webClient == nil {
				webClient = tools.NewFetchHTTPClient(30*time.Second, cfg.Permissions.MetadataFetchAllowed())
			}
			webFetchTool := tools.NewWebFetchToolWithIdentity(tmpDir, webClient, identity)
			webSearchTool := tools.NewWebSearchTool(client)
			fetchTools := []fantasy.AgentTool{
				webFetchTool,
				webSearchTool,
				tools.NewSearchTool(nil, tmpDir, c.cfg.Config().Tools.Search),
				tools.NewSourcegraphTool(client),
				tools.NewViewTool(c.lspManager, c.permissions, c.filetracker, nil, tmpDir),
			}

			// Sub-agent tools run without hook interception. The top-level
			// `agentic_fetch` call itself is already wrapped from the coder's
			// side; firing hooks again for every inner tool call would run
			// the user's hooks N times per delegated turn.

			agent := NewSessionAgent(SessionAgentOptions{
				LargeModel:              small, // Use small model for both (fetch doesn't need large)
				SmallModel:              small,
				SystemPromptPrefix:      smallProviderCfg.SystemPromptPrefix,
				Instructions:            instructions,
				RuntimeSnapshot:         runtimeSnapshot,
				IsSubAgent:              true,
				DisableAutoSummarize:    cfg.Options.DisableAutoSummarize,
				SummarizationContextCap: cfg.Options.SummarizationContextCap,
				SummarizationMaxTokens:  cfg.Options.SummarizationMaxTokens,
				SummarizationFastMode:   cfg.Options.SummarizationFastMode,
				CodexCompactionV2:       cfg.Options.CodexCompactionV2,
				IsYolo:                  c.permissions.SkipRequests(),
				Sessions:                c.sessions,
				Messages:                c.messages,
				Tools:                   fetchTools,
			})

			return c.runSubAgent(ctx, subAgentParams{
				Agent:          agent,
				SessionID:      validationResult.SessionID,
				AgentMessageID: validationResult.AgentMessageID,
				ToolCallID:     call.ID,
				Prompt:         fullPrompt,
				SessionTitle:   "Fetch Analysis",
				SessionSetup: func(sessionID string) {
					c.permissions.AutoApproveSession(sessionID)
				},
			})
		},
	), nil
}
