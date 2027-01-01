package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/example-git/crux/foundation/liaison/protocol"
	"github.com/example-git/crux/internal/agent"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/message"
	"github.com/example-git/crux/internal/proto"
)

func (c *Client) Browse(ctx context.Context, path string) (proto.BrowserListing, error) {
	query := url.Values{}
	if path != "" {
		query.Set("path", path)
	}
	rsp, err := c.get(ctx, "/browser", query, nil)
	if err != nil {
		return proto.BrowserListing{}, fmt.Errorf("failed to browse server path: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.BrowserListing{}, fmt.Errorf("failed to browse server path: %w", err)
	}
	var listing proto.BrowserListing
	if err := json.NewDecoder(rsp.Body).Decode(&listing); err != nil {
		return proto.BrowserListing{}, fmt.Errorf("failed to decode browser listing: %w", err)
	}
	return listing, nil
}

// ListWorkspaces retrieves all workspaces from the server.
func (c *Client) ListWorkspaces(ctx context.Context) ([]proto.Workspace, error) {
	rsp, err := c.get(ctx, "/workspaces", nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to list workspaces: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to list workspaces: status code %d", rsp.StatusCode)
	}
	var workspaces []proto.Workspace
	if err := json.NewDecoder(rsp.Body).Decode(&workspaces); err != nil {
		return nil, fmt.Errorf("failed to decode workspaces: %w", err)
	}
	for i := range workspaces {
		if err := bindWorkspaceProviderOwners(&workspaces[i]); err != nil {
			return nil, fmt.Errorf("failed to bind workspace provider owners: %w", err)
		}
	}
	return workspaces, nil
}

func (c *Client) RefreshWorkspaces(ctx context.Context) ([]proto.Workspace, error) {
	return c.ListWorkspaces(ctx)
}

// CreateWorkspace creates a new workspace on the server.
func (c *Client) CreateWorkspace(ctx context.Context, ws proto.Workspace) (*proto.Workspace, error) {
	ws.ClientID = c.clientID
	if len(ws.ForwardedProviders) > 0 || len(ws.ForwardedAccounts) > 0 {
		return nil, errors.New("legacy forwarding is unsupported; collect a client runtime snapshot")
	}
	mode := ws.AuthorityMode
	if mode == "" && c.secure {
		mode = "client"
	}
	if mode == "" {
		mode = "server"
	}
	if mode != "client" && mode != "server" {
		return nil, fmt.Errorf("unsupported workspace authority mode %q", mode)
	}
	headers := http.Header{"Content-Type": []string{"application/json"}}
	var capabilities *proto.RemoteRuntimeCapabilities
	var err error
	if mode == "client" {
		capabilities, err = c.NegotiateRemoteRuntime(ctx)
		if err != nil {
			return nil, err
		}
		if err := validateRemoteRuntimeCapabilities(capabilities, ws.Runtime); err != nil {
			return nil, err
		}
		headers = runtimeHeaders()
	}
	body := jsonBody(proto.CreateWorkspaceRequest{Workspace: ws, AuthorityMode: mode, Runtime: ws.Runtime})
	if capabilities != nil && body.Len() > capabilities.MaxRequestBytes {
		return nil, errors.New("client runtime exceeds remote request byte limit")
	}
	rsp, err := c.post(ctx, "/workspaces", nil, body, headers)
	if err != nil {
		return nil, fmt.Errorf("failed to create workspace: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		// If joining a shared multiuser workspace as a secondary owner fails
		// because both users have the same provider ID (e.g. "anthropic" or
		// "openai"), transparently alias our provider IDs with our principal
		// prefix while retaining LocalProviderID for local LLM execution.
		if mode == "client" && capabilities != nil && ws.Runtime != nil && rsp.StatusCode == http.StatusConflict && strings.Contains(err.Error(), "collides") {
			if aliased, aliasErr := config.NamespaceRemoteProposalForSecondary(*ws.Runtime, capabilities.Principal); aliasErr == nil {
				ws.Runtime = &aliased
				retryBody := jsonBody(proto.CreateWorkspaceRequest{Workspace: ws, AuthorityMode: mode, Runtime: ws.Runtime})
				if retryBody.Len() > capabilities.MaxRequestBytes {
					return nil, errors.New("client runtime exceeds remote request byte limit")
				}
				retryRsp, retryErr := c.post(ctx, "/workspaces", nil, retryBody, headers)
				if retryErr != nil {
					return nil, fmt.Errorf("failed to create workspace: %w", retryErr)
				}
				defer retryRsp.Body.Close()
				if err := checkStatus(retryRsp); err != nil {
					return nil, fmt.Errorf("failed to create workspace: %w", err)
				}
				rsp = retryRsp
			} else {
				return nil, fmt.Errorf("failed to create workspace: %w", err)
			}
		} else {
			return nil, fmt.Errorf("failed to create workspace: %w", err)
		}
	}
	var created proto.Workspace
	if err := json.NewDecoder(rsp.Body).Decode(&created); err != nil {
		return nil, fmt.Errorf("failed to decode workspace: %w", err)
	}
	if err := bindWorkspaceProviderOwners(&created); err != nil {
		return nil, fmt.Errorf("failed to bind workspace provider owners: %w", err)
	}
	if capabilities != nil {
		isSecondaryJoin := created.Authority != nil && created.Authority.Mode == "client" && created.Authority.AllowSecondaryOwners && created.Authority.Principal != "" && created.Authority.Principal != capabilities.Principal
		if isSecondaryJoin {
			if err := validateSecondaryJoinAcknowledgement(created, ws.Runtime, capabilities.Principal); err != nil {
				return nil, err
			}
		} else {
			if mismatch := remoteAuthorityMismatch(created.Authority, capabilities.Principal, ws.Runtime); mismatch != "" {
				return nil, fmt.Errorf("remote workspace acknowledgement does not match submitted client authority: %s", mismatch)
			}
		}
	}
	if mode == "client" {
		created.Creation = &proto.Workspace{Path: created.Path, DataDir: created.RequestedDataDir, Debug: created.Debug, YOLO: created.YOLO, Channels: append([]string(nil), created.Channels...), Version: ws.Version}
		// Private local state is never reconstructed from redacted discovery.
		data, err := json.Marshal(ws.Runtime)
		if err != nil {
			return nil, errors.New("cannot retain accepted client runtime")
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&created.Runtime); err != nil {
			return nil, err
		}
		if err := created.Runtime.RetainCollectionSource(*ws.Runtime); err != nil {
			return nil, fmt.Errorf("cannot retain accepted client runtime source: %w", err)
		}
	}
	created.AuthorityMode = mode
	c.retainWorkspaceAttachment(created.ID, created.Authority)
	return &created, nil
}

// GetWorkspace retrieves a workspace from the server.
func (c *Client) GetWorkspace(ctx context.Context, id string) (*proto.Workspace, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}
	var ws proto.Workspace
	decoder := json.NewDecoder(rsp.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&ws); err != nil {
		return nil, fmt.Errorf("failed to decode workspace: %w", err)
	}
	if ws.ID != id {
		return nil, fmt.Errorf("workspace response changed identity from %q to %q", id, ws.ID)
	}
	if err := bindWorkspaceProviderOwners(&ws); err != nil {
		return nil, fmt.Errorf("failed to bind workspace provider owners: %w", err)
	}
	return &ws, nil
}

func bindWorkspaceProviderOwners(workspace *proto.Workspace) error {
	if workspace == nil || workspace.Config == nil {
		return nil
	}
	return workspace.Config.BindProviderSurfaceOwners(workspace.ProviderSurfaces)
}

func (c *Client) OpenWorkspace(ctx context.Context, id string) (*proto.Workspace, error) {
	workspace, err := c.GetWorkspace(ctx, id)
	if err != nil {
		return nil, err
	}
	if workspace.Authority == nil {
		return nil, errors.New("workspace has no accepted authority")
	}
	attachment := proto.WorkspaceAttachment{Mode: workspace.Authority.Mode, Revision: workspace.Authority.Revision, Digest: workspace.Authority.Digest}
	if err := attachment.Validate(); err != nil {
		return nil, err
	}
	if workspace.Authority.Mode == "client" {
		capabilities, err := c.NegotiateRemoteRuntime(ctx)
		if err != nil {
			return nil, err
		}
		if workspace.Authority.Principal != capabilities.Principal {
			return nil, errors.New("workspace authority principal does not match the authenticated client")
		}
	}
	c.retainWorkspaceAttachment(workspace.ID, workspace.Authority)
	return workspace, nil
}

// DeleteWorkspace deletes a workspace on the server.
func (c *Client) DeleteWorkspace(ctx context.Context, id string) error {
	q := url.Values{"client_id": []string{c.clientID}}
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s", id), q, nil)
	if err != nil {
		return fmt.Errorf("failed to delete workspace: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to delete workspace: status code %d", rsp.StatusCode)
	}
	return nil
}

func (c *Client) CloseIdleWorkspace(ctx context.Context, id string) error {
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s/idle", id), nil, nil)
	if err != nil {
		return fmt.Errorf("failed to close idle workspace: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to close idle workspace: %w", err)
	}
	return nil
}

func (c *Client) SetCurrentSession(ctx context.Context, workspaceID, sessionID string) error {
	selection, err := c.PrepareCurrentSession(workspaceID, sessionID, nil)
	if err != nil {
		return err
	}
	return c.SendCurrentSessionSelection(ctx, workspaceID, selection)
}

// SubscribeEvents subscribes to the shared workspace channel.
func (c *Client) SubscribeEvents(ctx context.Context, id string, authority ...config.RemoteAuthority) (<-chan any, error) {
	channel, err := c.getWorkspaceChannel(ctx, id, authority...)
	if err != nil {
		return nil, fmt.Errorf("failed to subscribe to workspace channel: %w", err)
	}
	return channel.subscribe(ctx), nil
}

// GetLSPDiagnostics retrieves LSP diagnostics for a specific LSP client.
func (c *Client) GetLSPDiagnostics(ctx context.Context, id string, lspName string) (map[protocol.DocumentURI][]protocol.Diagnostic, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/lsps/%s/diagnostics", id, lspName), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get LSP diagnostics: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get LSP diagnostics: status code %d", rsp.StatusCode)
	}
	var diagnostics map[protocol.DocumentURI][]protocol.Diagnostic
	if err := json.NewDecoder(rsp.Body).Decode(&diagnostics); err != nil {
		return nil, fmt.Errorf("failed to decode LSP diagnostics: %w", err)
	}
	return diagnostics, nil
}

// GetLSPs retrieves the LSP client states for a workspace.
func (c *Client) GetLSPs(ctx context.Context, id string) (map[string]proto.LSPClientInfo, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/lsps", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get LSPs: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get LSPs: status code %d", rsp.StatusCode)
	}
	var lsps map[string]proto.LSPClientInfo
	if err := json.NewDecoder(rsp.Body).Decode(&lsps); err != nil {
		return nil, fmt.Errorf("failed to decode LSPs: %w", err)
	}
	return lsps, nil
}

// MCPGetStates retrieves the MCP client states for a workspace.
func (c *Client) MCPGetStates(ctx context.Context, id string) (map[string]proto.MCPClientInfo, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/states", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get MCP states: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get MCP states: status code %d", rsp.StatusCode)
	}
	var states map[string]proto.MCPClientInfo
	if err := json.NewDecoder(rsp.Body).Decode(&states); err != nil {
		return nil, fmt.Errorf("failed to decode MCP states: %w", err)
	}
	return states, nil
}

// MCPPendingAuth retrieves the MCP servers awaiting OAuth authentication
// for a workspace.
func (c *Client) MCPPendingAuth(ctx context.Context, id string) ([]proto.MCPPendingAuthServer, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/pending-auth", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get MCP pending auth: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get MCP pending auth: status code %d", rsp.StatusCode)
	}
	var pending []proto.MCPPendingAuthServer
	if err := json.NewDecoder(rsp.Body).Decode(&pending); err != nil {
		return nil, fmt.Errorf("failed to decode MCP pending auth: %w", err)
	}
	return pending, nil
}

// MCPAuthURL retrieves the current OAuth authorization URL for a named MCP
// server, if a flow is in progress.
func (c *Client) MCPAuthURL(ctx context.Context, id, name string) (string, error) {
	q := url.Values{"name": []string{name}}
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/mcp/auth-url", id), q, nil)
	if err != nil {
		return "", fmt.Errorf("failed to get MCP auth URL: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to get MCP auth URL: status code %d", rsp.StatusCode)
	}
	var resp proto.MCPAuthResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return "", fmt.Errorf("failed to decode MCP auth URL: %w", err)
	}
	return resp.AuthURL, nil
}

// MCPAuthenticate runs the OAuth flow for a named MCP server. The server's
// local browser is suppressed; the caller is responsible for surfacing the
// authorization URL (via polling [Client.MCPPendingAuth] / state events)
// and opening it on the user's machine. The call blocks until the flow
// completes, fails, or ctx is cancelled.
func (c *Client) MCPAuthenticate(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/auth", id), nil,
		jsonBody(proto.MCPNameRequest{Name: name}),
		http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to authenticate MCP: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		var e proto.Error
		if err := json.NewDecoder(rsp.Body).Decode(&e); err == nil && e.Message != "" {
			return fmt.Errorf("failed to authenticate MCP: %s", e.Message)
		}
		return fmt.Errorf("failed to authenticate MCP: status code %d", rsp.StatusCode)
	}
	return nil
}

// MCPRefreshPrompts refreshes prompts for a named MCP client.
func (c *Client) MCPRefreshPrompts(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/refresh-prompts", id), nil,
		jsonBody(struct {
			Name string `json:"name"`
		}{Name: name}),
		http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to refresh MCP prompts: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to refresh MCP prompts: status code %d", rsp.StatusCode)
	}
	return nil
}

// MCPRefreshResources refreshes resources for a named MCP client.
func (c *Client) MCPRefreshResources(ctx context.Context, id, name string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/mcp/refresh-resources", id), nil,
		jsonBody(struct {
			Name string `json:"name"`
		}{Name: name}),
		http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to refresh MCP resources: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to refresh MCP resources: status code %d", rsp.StatusCode)
	}
	return nil
}

// ClearAgentSessionQueuedPrompts clears the queued prompts for a session.
func (c *Client) ClearAgentSessionQueuedPrompts(ctx context.Context, id string, sessionID string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/prompts/clear", id, sessionID), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to clear session agent queued prompts: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to clear session agent queued prompts: status code %d", rsp.StatusCode)
	}
	return nil
}

// GetAgentInfo retrieves the agent status for a workspace.
func (c *Client) GetAgentInfo(ctx context.Context, id string) (*proto.AgentInfo, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get agent status: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get agent status: %w", err)
	}
	var info proto.AgentInfo
	if err := json.NewDecoder(rsp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("failed to decode agent status: %w", err)
	}
	return &info, nil
}

func (c *Client) GetAgentInstructions(ctx context.Context, id string) (agent.InstructionSnapshot, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/instructions", id), nil, nil)
	if err != nil {
		return agent.InstructionSnapshot{}, fmt.Errorf("failed to get agent instructions: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return agent.InstructionSnapshot{}, fmt.Errorf("failed to get agent instructions: %w", err)
	}
	var snapshot agent.InstructionSnapshot
	if err := json.NewDecoder(rsp.Body).Decode(&snapshot); err != nil {
		return agent.InstructionSnapshot{}, fmt.Errorf("failed to decode agent instructions: %w", err)
	}
	return snapshot, nil
}

// UpdateAgent triggers an agent model update on the server.
func (c *Client) UpdateAgent(ctx context.Context, id string, expected config.AgentModelState) error {
	if err := expected.Validate(); err != nil {
		return fmt.Errorf("failed to update agent: %w", err)
	}
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/update", id), nil, jsonBody(proto.AgentUpdateRequest{
		State: expected,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to update agent: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to update agent: status code %d", rsp.StatusCode)
	}
	return nil
}

func (c *Client) AgentFiles(ctx context.Context, id string, request proto.AgentFilesRequest) ([]proto.AgentFile, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/definitions/files", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, err
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp, http.StatusOK); err != nil {
		return nil, err
	}
	var files []proto.AgentFile
	if err := json.NewDecoder(rsp.Body).Decode(&files); err != nil {
		return nil, err
	}
	return files, nil
}

func (c *Client) CreateAgentDefinition(ctx context.Context, id string, request proto.CreateAgentDefinitionRequest) (string, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/definitions", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return "", fmt.Errorf("failed to create agent definition: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp, http.StatusCreated); err != nil {
		return "", fmt.Errorf("failed to create agent definition: %w", err)
	}
	var response proto.CreateAgentDefinitionResponse
	if err := json.NewDecoder(rsp.Body).Decode(&response); err != nil {
		return "", fmt.Errorf("failed to decode agent definition response: %w", err)
	}
	return response.Path, nil
}

// SendMessage sends a message to the agent for a workspace.
//
// When runID is non-empty it is echoed back on the resulting
// proto.RunComplete event, giving the caller a unique correlator
// for completion detection. Pass "" when the caller does not need
// to distinguish its own turn's terminal event from any concurrent
// turn on the same session (e.g. interactive TUI usage).
func (c *Client) SendMessage(ctx context.Context, id string, sessionID, runID, prompt string, attachments ...message.Attachment) error {
	return c.SendMessageWithPermissionMode(ctx, id, sessionID, runID, prompt, proto.AgentPermissionInteractive, attachments...)
}

func (c *Client) SendMessageWithPermissionMode(ctx context.Context, id string, sessionID, runID, prompt string, permissionMode proto.AgentPermissionMode, attachments ...message.Attachment) error {
	return c.SendAgentMessage(ctx, id, proto.AgentMessage{
		SessionID:                 sessionID,
		RunID:                     runID,
		Prompt:                    prompt,
		TurnInstructions:          agent.TurnInstructionsFromContext(ctx),
		InstructionIsolation:      agent.InstructionIsolationFromContext(ctx),
		InstructionIsolationTools: agent.InstructionIsolationToolsFromContext(ctx),
		Attachments:               proto.AttachmentsFromMessage(attachments),
		PermissionMode:            permissionMode,
	})
}

func (c *Client) SendAgentMessage(ctx context.Context, id string, request proto.AgentMessage) error {
	if c.LocalRuntimeStore() != nil {
		_, _ = c.ensurePeerChannel(ctx)
	}
	request.SubmissionID = agent.SubmissionIDFromContext(ctx)
	request.DeliveryMode = string(agent.DeliveryModeFromContext(ctx))
	request.RequireActiveRun = request.RequireActiveRun || agent.RequireActiveRunFromContext(ctx)
	if effort := agent.AnalysisEffortFromContext(ctx); effort != "" {
		request.AnalysisEffort = effort
	}
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to send message to agent: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode == http.StatusAccepted {
		switch rsp.Header.Get("X-Crux-Admission") {
		case "queue_paused":
			return agent.ErrQueuePaused
		case "context_pending":
			return agent.ErrContextPending
		}
	}
	if rsp.StatusCode != http.StatusOK && rsp.StatusCode != http.StatusAccepted {
		if msg := decodeErrorMessage(rsp.Body); msg != "" {
			return fmt.Errorf("failed to send message to agent: status code %d: %s", rsp.StatusCode, msg)
		}
		return fmt.Errorf("failed to send message to agent: status code %d", rsp.StatusCode)
	}
	return nil
}

// decodeErrorMessage attempts to decode the response body as a
// proto.Error and returns its message. It returns an empty string
// when the body is empty or cannot be decoded into a proto.Error
// with a non-empty message, letting callers fall back to a
// status-only error.
func decodeErrorMessage(body io.Reader) string {
	var e proto.Error
	if err := json.NewDecoder(body).Decode(&e); err != nil {
		return ""
	}
	return e.Message
}

// RunShellCommand runs a shell command in the workspace without triggering the agent.
func (c *Client) RunShellCommand(ctx context.Context, id, sessionID, command string, termWidth int) (proto.ShellCommandResponse, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/shell", id, sessionID), nil, jsonBody(proto.ShellCommandRequest{
		Command:   command,
		TermWidth: termWidth,
	}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.ShellCommandResponse{}, fmt.Errorf("failed to run shell command: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.ShellCommandResponse{}, fmt.Errorf("failed to run shell command: %w", err)
	}
	var resp proto.ShellCommandResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return proto.ShellCommandResponse{}, fmt.Errorf("failed to decode shell command response: %w", err)
	}
	return resp, nil
}

// GetAgentSessionInfo retrieves the agent session info for a workspace.
func (c *Client) GetAgentSessionInfo(ctx context.Context, id string, sessionID string) (*proto.AgentSession, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get session agent info: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get session agent info: status code %d", rsp.StatusCode)
	}
	var info proto.AgentSession
	if err := json.NewDecoder(rsp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("failed to decode session agent info: %w", err)
	}
	return &info, nil
}

// AgentSummarizeSession requests a session summarization.
func (c *Client) AgentSummarizeSession(ctx context.Context, id string, sessionID string) error {
	if c.LocalRuntimeStore() != nil {
		_, _ = c.ensurePeerChannel(ctx)
	}
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/summarize", id, sessionID), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to summarize session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to summarize session: %w", err)
	}
	return nil
}

// SessionRewind rewinds a session to a given message, optionally
// summarizing first and restoring file snapshots.
func (c *Client) SessionRewind(ctx context.Context, id, sessionID, messageID string, summarize, restoreFiles bool) error {
	if c.LocalRuntimeStore() != nil {
		_, _ = c.ensurePeerChannel(ctx)
	}
	body := jsonBody(map[string]any{"message_id": messageID, "summarize": summarize, "restore_files": restoreFiles})
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/rewind", id, sessionID), nil, body, http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to rewind session: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to rewind session: status code %d", rsp.StatusCode)
	}
	return nil
}

func (c *Client) SessionRollback(ctx context.Context, id, sessionID, messageID string) (proto.SessionRollbackResponse, error) {
	body := jsonBody(map[string]string{"message_id": messageID})
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/rollback", id, sessionID), nil, body, http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.SessionRollbackResponse{}, fmt.Errorf("failed to rollback session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.SessionRollbackResponse{}, fmt.Errorf("failed to rollback session: %w", err)
	}
	var result proto.SessionRollbackResponse
	if err := json.NewDecoder(rsp.Body).Decode(&result); err != nil {
		return proto.SessionRollbackResponse{}, fmt.Errorf("failed to decode rollback response: %w", err)
	}
	return result, nil
}

// AgentSuggestPrompt requests a predicted next user message for a session.
func (c *Client) AgentSuggestPrompt(ctx context.Context, id, sessionID string) (string, error) {
	if c.LocalRuntimeStore() != nil {
		_, _ = c.ensurePeerChannel(ctx)
	}
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/suggest", id, sessionID), nil, nil, nil)
	if err != nil {
		return "", fmt.Errorf("failed to suggest prompt: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to suggest prompt: status code %d", rsp.StatusCode)
	}
	var out struct {
		Suggestion string `json:"suggestion"`
	}
	if err := json.NewDecoder(rsp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("failed to decode suggestion: %w", err)
	}
	return out.Suggestion, nil
}

// AgentDetachForegroundJobs sends foreground-waited commands to the
// background. Returns how many were detached.
func (c *Client) ForegroundTaskControl(ctx context.Context, id, sessionID string, detach bool) (int, error) {
	path := fmt.Sprintf("/workspaces/%s/agent/jobs/detach", id)
	query := url.Values{"session_id": {sessionID}}
	var rsp *http.Response
	var err error
	if detach {
		rsp, err = c.post(ctx, path, query, nil, nil)
	} else {
		rsp, err = c.get(ctx, path, query, nil)
	}
	if err != nil {
		return 0, err
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("foreground task control: status code %d", rsp.StatusCode)
	}
	var out struct {
		Count int `json:"count"`
	}
	if err := json.NewDecoder(rsp.Body).Decode(&out); err != nil {
		return 0, err
	}
	return out.Count, nil
}

func (c *Client) AgentDetachForegroundJobs(ctx context.Context, id string) (int, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/jobs/detach", id), nil, nil, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to detach jobs: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("failed to detach jobs: status code %d", rsp.StatusCode)
	}
	var out struct {
		Detached int `json:"detached"`
	}
	if err := json.NewDecoder(rsp.Body).Decode(&out); err != nil {
		return 0, fmt.Errorf("failed to decode detach response: %w", err)
	}
	return out.Detached, nil
}

// InitiateAgentProcessing triggers agent initialization on the server.
func (c *Client) InitiateAgentProcessing(ctx context.Context, id string, interactive bool) error {
	if c.LocalRuntimeStore() != nil {
		_, _ = c.ensurePeerChannel(ctx)
	}
	body := jsonBody(proto.AgentInitRequest{Interactive: interactive})
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/init", id), nil, body, http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to initiate session agent processing: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to initiate session agent processing: status code %d", rsp.StatusCode)
	}
	return nil
}

// ListMessages retrieves all messages for a session as proto types.
func (c *Client) ListMessages(ctx context.Context, id string, sessionID string) ([]proto.Message, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/messages", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get messages: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get messages: status code %d", rsp.StatusCode)
	}
	var msgs []proto.Message
	if err := json.NewDecoder(rsp.Body).Decode(&msgs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to decode messages: %w", err)
	}
	return msgs, nil
}

// GetSession retrieves a specific session as a proto type.
func (c *Client) GetSession(ctx context.Context, id string, sessionID string) (*proto.Session, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get session: %w", err)
	}
	var sess proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sess); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &sess, nil
}

// ListSessionHistoryFiles retrieves history files for a session as proto types.
func (c *Client) ListSessionHistoryFiles(ctx context.Context, id string, sessionID string) ([]proto.File, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/history", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get session history files: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get session history files: status code %d", rsp.StatusCode)
	}
	var files []proto.File
	if err := json.NewDecoder(rsp.Body).Decode(&files); err != nil {
		return nil, fmt.Errorf("failed to decode session history files: %w", err)
	}
	return files, nil
}

// CreateSession creates a new session in a workspace as a proto type.
func (c *Client) CreateSession(ctx context.Context, id string, title string) (*proto.Session, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions", id), nil, jsonBody(proto.Session{Title: title}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to create session: status code %d", rsp.StatusCode)
	}
	var sess proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sess); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &sess, nil
}

// ForkSession creates a persisted copy of a session and its messages.
func (c *Client) ForkSession(ctx context.Context, id, sessionID string) (*proto.Session, error) {
	return c.forkSession(ctx, id, sessionID, nil)
}

func (c *Client) ForkSessionWithOrigin(ctx context.Context, id, sessionID string) (*proto.Session, error) {
	return c.forkSession(ctx, id, sessionID, url.Values{"record_origin": {"true"}})
}

func (c *Client) ForkSessionAt(ctx context.Context, id, sessionID, upToMessageID string, recordOrigin bool) (*proto.Session, error) {
	query := url.Values{}
	if recordOrigin {
		query.Set("record_origin", "true")
	}
	if upToMessageID != "" {
		query.Set("up_to_message_id", upToMessageID)
	}
	return c.forkSession(ctx, id, sessionID, query)
}

func (c *Client) forkSession(ctx context.Context, id, sessionID string, query url.Values) (*proto.Session, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/fork", id, sessionID), query, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to fork session: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to fork session: status code %d", rsp.StatusCode)
	}
	var sess proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sess); err != nil {
		return nil, fmt.Errorf("failed to decode forked session: %w", err)
	}
	return &sess, nil
}

// ListSessions lists all sessions in a workspace as proto types.
func (c *Client) ListSessions(ctx context.Context, id string) ([]proto.Session, error) {
	return c.listSessions(ctx, id, nil)
}

func (c *Client) ListArchivedSessions(ctx context.Context, id string) ([]proto.Session, error) {
	return c.listSessions(ctx, id, url.Values{"archived": {"true"}})
}

func (c *Client) listSessions(ctx context.Context, id string, query url.Values) ([]proto.Session, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions", id), query, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get sessions: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to get sessions: %w", err)
	}
	var sessions []proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sessions); err != nil {
		return nil, fmt.Errorf("failed to decode sessions: %w", err)
	}
	return sessions, nil
}

// GrantPermission grants a permission on a workspace. The returned
// bool reports whether this call resolved the pending request (true)
// or found it already resolved by a previous caller (false). A false
// value is not an error — it just means another subscriber resolved
// the same request first.
func (c *Client) GrantPermission(ctx context.Context, id string, req proto.PermissionGrant) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/permissions/grant", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to grant permission: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("failed to grant permission: status code %d", rsp.StatusCode)
	}
	var resp proto.PermissionGrantResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode grant permission response: %w", err)
	}
	return resp.Resolved, nil
}

// AnswerQuestionBatch submits answers for a batch question on a
// workspace. Returns true if this call resolved the pending
// request, false if already resolved by another caller.
func (c *Client) AnswerQuestionBatch(ctx context.Context, id string, req proto.QuestionAnswer) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/questions/answer", id), nil, jsonBody(req), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return false, fmt.Errorf("failed to answer question batch: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("failed to answer question batch: status code %d", rsp.StatusCode)
	}
	var resp proto.QuestionAnswerResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode answer question batch response: %w", err)
	}
	return resp.Resolved, nil
}

// CancelQuestionBatch cancels the pending question batch on a
// workspace. Returns true if a question was cancelled, false if
// none was pending.
func (c *Client) CancelQuestionBatch(ctx context.Context, id string) (bool, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/questions/cancel", id), nil, nil, http.Header{})
	if err != nil {
		return false, fmt.Errorf("failed to cancel question batch: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("failed to cancel question batch: status code %d", rsp.StatusCode)
	}
	var resp proto.QuestionAnswerResponse
	if err := json.NewDecoder(rsp.Body).Decode(&resp); err != nil {
		return false, fmt.Errorf("failed to decode cancel question batch response: %w", err)
	}
	return resp.Resolved, nil
}

// SetPermissionsSkipRequests sets the skip-requests flag for a workspace.
func (c *Client) SetPermissionsSkipRequests(ctx context.Context, id string, skip bool) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/permissions/skip", id), nil, jsonBody(proto.PermissionSkipRequest{Skip: skip}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to set permissions skip requests: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to set permissions skip requests: status code %d", rsp.StatusCode)
	}
	return nil
}

// GetPermissionsSkipRequests retrieves the skip-requests flag for a workspace.
func (c *Client) GetPermissionsSkipRequests(ctx context.Context, id string) (bool, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/permissions/skip", id), nil, nil)
	if err != nil {
		return false, fmt.Errorf("failed to get permissions skip requests: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("failed to get permissions skip requests: status code %d", rsp.StatusCode)
	}
	var skip proto.PermissionSkipRequest
	if err := json.NewDecoder(rsp.Body).Decode(&skip); err != nil {
		return false, fmt.Errorf("failed to decode permissions skip requests: %w", err)
	}
	return skip.Skip, nil
}

// GetConfig retrieves the workspace-specific configuration.
func (c *Client) GetConfig(ctx context.Context, id string) (*config.Config, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/config", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get config: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get config: status code %d", rsp.StatusCode)
	}
	var cfg config.Config
	if err := json.NewDecoder(rsp.Body).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("failed to decode config: %w", err)
	}
	return &cfg, nil
}

func jsonBody(v any) *bytes.Buffer {
	b := new(bytes.Buffer)
	m, _ := json.Marshal(v)
	b.Write(m)
	return b
}

// SaveSession updates a session in a workspace, returning a proto type.
func (c *Client) SaveSession(ctx context.Context, id string, sess proto.Session) (*proto.Session, error) {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s", id, sess.ID), nil, jsonBody(sess), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to save session: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to save session: status code %d", rsp.StatusCode)
	}
	var saved proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&saved); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &saved, nil
}

func (c *Client) SetSessionMode(ctx context.Context, id, sessionID, mode string) (*proto.Session, error) {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/mode", id, sessionID), nil, jsonBody(proto.Session{Mode: mode}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to set session mode: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to set session mode: status code %d", rsp.StatusCode)
	}
	var saved proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&saved); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &saved, nil
}

func (c *Client) SetSessionAnalysisEffort(ctx context.Context, id, sessionID, effort string) (*proto.Session, error) {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/analysis-effort", id, sessionID), nil, jsonBody(proto.Session{AnalysisEffort: effort}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to set session analysis effort: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to set session analysis effort: %w", err)
	}
	var saved proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&saved); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &saved, nil
}

func (c *Client) SetSessionModels(ctx context.Context, id, sessionID string, revision int64, models config.AgentModelState) (*proto.Session, error) {
	response, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s", id, sessionID), nil, jsonBody(map[string]any{"model_selection": proto.SessionModelsRequest{Revision: revision, Models: models}}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to set session models: %w", err)
	}
	defer response.Body.Close()
	if err := checkStatus(response); err != nil {
		return nil, fmt.Errorf("failed to set session models: %w", err)
	}
	var saved proto.Session
	if err := json.NewDecoder(response.Body).Decode(&saved); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &saved, nil
}

func (c *Client) UpdateSessionGoal(ctx context.Context, id, sessionID string, request proto.SessionGoalRequest) (*proto.Session, error) {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/goal", id, sessionID), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to update session goal: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to update session goal: %w", err)
	}
	var saved proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&saved); err != nil {
		return nil, fmt.Errorf("failed to decode session: %w", err)
	}
	return &saved, nil
}

func (c *Client) RenameSession(ctx context.Context, id, sessionID, title string) (*proto.Session, error) {
	rsp, err := c.put(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/title", id, sessionID), nil, jsonBody(proto.Session{Title: title}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return nil, fmt.Errorf("failed to rename session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to rename session: %w", err)
	}
	var saved proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&saved); err != nil {
		return nil, fmt.Errorf("failed to decode renamed session: %w", err)
	}
	return &saved, nil
}

func (c *Client) ArchiveSession(ctx context.Context, id, sessionID string) ([]proto.Session, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/archive", id, sessionID), nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to archive session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to archive session: %w", err)
	}
	var sessions []proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sessions); err != nil {
		return nil, fmt.Errorf("failed to decode archived sessions: %w", err)
	}
	return sessions, nil
}

func (c *Client) UnarchiveSession(ctx context.Context, id, sessionID string) (*proto.Session, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/unarchive", id, sessionID), nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to unarchive session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to unarchive session: %w", err)
	}
	var current proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&current); err != nil {
		return nil, fmt.Errorf("failed to decode unarchived session: %w", err)
	}
	return &current, nil
}

// DeleteSession deletes a session from a workspace.
func (c *Client) DeleteSession(ctx context.Context, id string, sessionID string) error {
	rsp, err := c.delete(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s", id, sessionID), nil, nil)
	if err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to delete session: status code %d", rsp.StatusCode)
	}
	return nil
}

func (c *Client) DeleteSessionSubtree(ctx context.Context, id, sessionID string) ([]proto.Session, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/delete", id, sessionID), nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to delete session subtree: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return nil, fmt.Errorf("failed to delete session subtree: %w", err)
	}
	var sessions []proto.Session
	if err := json.NewDecoder(rsp.Body).Decode(&sessions); err != nil {
		return nil, fmt.Errorf("failed to decode deleted sessions: %w", err)
	}
	return sessions, nil
}

// ListUserMessages retrieves user-role messages for a session as proto types.
func (c *Client) ListUserMessages(ctx context.Context, id string, sessionID string) ([]proto.Message, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/messages/user", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get user messages: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get user messages: status code %d", rsp.StatusCode)
	}
	var msgs []proto.Message
	if err := json.NewDecoder(rsp.Body).Decode(&msgs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to decode user messages: %w", err)
	}
	return msgs, nil
}

// ListAllUserMessages retrieves all user-role messages across sessions as proto types.
func (c *Client) ListAllUserMessages(ctx context.Context, id string) ([]proto.Message, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/messages/user", id), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get all user messages: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get all user messages: status code %d", rsp.StatusCode)
	}
	var msgs []proto.Message
	if err := json.NewDecoder(rsp.Body).Decode(&msgs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to decode all user messages: %w", err)
	}
	return msgs, nil
}

// CancelAgentSession cancels an ongoing agent operation for a session.
func (c *Client) CancelAgentSession(ctx context.Context, id string, sessionID string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/cancel", id, sessionID), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to cancel agent session: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to cancel agent session: status code %d", rsp.StatusCode)
	}
	return nil
}

// GetAgentSessionQueuedPromptsList retrieves the list of queued prompts for a session.
func (c *Client) GetAgentSessionQueuedPromptsList(ctx context.Context, id string, sessionID string) ([]proto.QueuedPrompt, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/sessions/%s/prompts/list", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get queued prompts list: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get queued prompts list: status code %d", rsp.StatusCode)
	}
	var prompts []proto.QueuedPrompt
	if err := json.NewDecoder(rsp.Body).Decode(&prompts); err != nil {
		return nil, fmt.Errorf("failed to decode queued prompts list: %w", err)
	}
	return prompts, nil
}

// GetDefaultSmallModel retrieves the default small model for a provider.
func (c *Client) GetDefaultSmallModel(ctx context.Context, id string, providerID string) (*config.SelectedModel, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/agent/default-small-model", id), url.Values{"provider_id": []string{providerID}}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get default small model: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get default small model: status code %d", rsp.StatusCode)
	}
	var model config.SelectedModel
	if err := json.NewDecoder(rsp.Body).Decode(&model); err != nil {
		return nil, fmt.Errorf("failed to decode default small model: %w", err)
	}
	return &model, nil
}

func (c *Client) SearchWorkspaceFiles(ctx context.Context, id string, request proto.WorkspaceFileSearchRequest) (proto.WorkspaceFileSearchResponse, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/files/search", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.WorkspaceFileSearchResponse{}, fmt.Errorf("failed to search workspace files: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.WorkspaceFileSearchResponse{}, fmt.Errorf("failed to search workspace files: %w", err)
	}
	var response proto.WorkspaceFileSearchResponse
	if err := json.NewDecoder(rsp.Body).Decode(&response); err != nil {
		return proto.WorkspaceFileSearchResponse{}, fmt.Errorf("failed to decode workspace file search: %w", err)
	}
	return response, nil
}

func (c *Client) StartWorkspaceFileSearchSession(ctx context.Context, id string, request proto.WorkspaceFileSearchSessionStartRequest) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/files/search/sessions/start", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to start workspace file search session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to start workspace file search session: %w", err)
	}
	return nil
}

func (c *Client) BeginWorkspaceFileSearchSessionUpdate(ctx context.Context, id string, request proto.WorkspaceFileSearchSessionBeginRequest) (proto.WorkspaceFileSearchSessionBeginResponse, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/files/search/sessions/begin", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.WorkspaceFileSearchSessionBeginResponse{}, fmt.Errorf("failed to update workspace file search session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.WorkspaceFileSearchSessionBeginResponse{}, fmt.Errorf("failed to update workspace file search session: %w", err)
	}
	var response proto.WorkspaceFileSearchSessionBeginResponse
	if err := json.NewDecoder(rsp.Body).Decode(&response); err != nil {
		return proto.WorkspaceFileSearchSessionBeginResponse{}, fmt.Errorf("failed to decode workspace file search session update: %w", err)
	}
	return response, nil
}

func (c *Client) CompleteWorkspaceFileSearchSessionUpdate(ctx context.Context, id string, request proto.WorkspaceFileSearchSessionCompleteRequest) (proto.WorkspaceFileSearchSessionCompleteResponse, error) {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/files/search/sessions/complete", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return proto.WorkspaceFileSearchSessionCompleteResponse{}, fmt.Errorf("failed to complete workspace file search session update: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return proto.WorkspaceFileSearchSessionCompleteResponse{}, fmt.Errorf("failed to complete workspace file search session update: %w", err)
	}
	var response proto.WorkspaceFileSearchSessionCompleteResponse
	if err := json.NewDecoder(rsp.Body).Decode(&response); err != nil {
		return proto.WorkspaceFileSearchSessionCompleteResponse{}, fmt.Errorf("failed to decode workspace file search session result: %w", err)
	}
	return response, nil
}

func (c *Client) StopWorkspaceFileSearchSession(ctx context.Context, id string, request proto.WorkspaceFileSearchSessionRequest) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/files/search/sessions/stop", id), nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to stop workspace file search session: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to stop workspace file search session: %w", err)
	}
	return nil
}

func (c *Client) CloseWorkspaceFileSearchOwner(ctx context.Context, request proto.WorkspaceFileSearchOwnerRequest) error {
	rsp, err := c.post(ctx, "/files/search/owners/close", nil, jsonBody(request), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to close workspace file search owner: %w", err)
	}
	defer rsp.Body.Close()
	if err := checkStatus(rsp); err != nil {
		return fmt.Errorf("failed to close workspace file search owner: %w", err)
	}
	return nil
}

func (c *Client) FileTrackerRecordRead(ctx context.Context, id string, sessionID, path string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/filetracker/read", id), nil, jsonBody(struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
	}{SessionID: sessionID, Path: path}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to record file read: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to record file read: status code %d", rsp.StatusCode)
	}
	return nil
}

// FileTrackerLastReadTime returns the last read time for a file in a
// session.
func (c *Client) FileTrackerLastReadTime(ctx context.Context, id string, sessionID, path string) (time.Time, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/filetracker/lastread", id), url.Values{
		"session_id": []string{sessionID},
		"path":       []string{path},
	}, nil)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to get last read time: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return time.Time{}, fmt.Errorf("failed to get last read time: status code %d", rsp.StatusCode)
	}
	var t time.Time
	if err := json.NewDecoder(rsp.Body).Decode(&t); err != nil {
		return time.Time{}, fmt.Errorf("failed to decode last read time: %w", err)
	}
	return t, nil
}

// FileTrackerListReadFiles returns the list of read files for a session.
func (c *Client) FileTrackerListReadFiles(ctx context.Context, id string, sessionID string) ([]string, error) {
	rsp, err := c.get(ctx, fmt.Sprintf("/workspaces/%s/sessions/%s/filetracker/files", id, sessionID), nil, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get read files: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to get read files: status code %d", rsp.StatusCode)
	}
	var files []string
	if err := json.NewDecoder(rsp.Body).Decode(&files); err != nil {
		return nil, fmt.Errorf("failed to decode read files: %w", err)
	}
	return files, nil
}

// LSPStart starts an LSP server for a path.
func (c *Client) LSPStart(ctx context.Context, id string, path string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/lsps/start", id), nil, jsonBody(struct {
		Path string `json:"path"`
	}{Path: path}), http.Header{"Content-Type": []string{"application/json"}})
	if err != nil {
		return fmt.Errorf("failed to start LSP: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to start LSP: status code %d", rsp.StatusCode)
	}
	return nil
}

// LSPStopAll stops all LSP servers for a workspace.
func (c *Client) LSPStopAll(ctx context.Context, id string) error {
	rsp, err := c.post(ctx, fmt.Sprintf("/workspaces/%s/lsps/stop", id), nil, nil, nil)
	if err != nil {
		return fmt.Errorf("failed to stop LSPs: %w", err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to stop LSPs: status code %d", rsp.StatusCode)
	}
	return nil
}
