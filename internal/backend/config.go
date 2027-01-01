package backend

import (
	"context"
	"errors"
	"fmt"

	"github.com/example-git/crux/internal/agent"
	mcptools "github.com/example-git/crux/internal/agent/tools/mcp"
	"github.com/example-git/crux/internal/commands"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/skills"
)

// publishConfigChanged publishes a ConfigChanged event on the workspace's
// event broker so all subscribers (e.g. remote clients) refresh their
// cached config snapshot. It also re-initializes any MCP servers whose
// configuration changed as a result of the write.
func publishConfigChanged(ws *Workspace) {
	if ws == nil || ws.App == nil {
		return
	}

	// Re-init MCP servers whose config changed. MCP state is process-global,
	// so this only needs to happen once regardless of which workspace
	// triggered the write. Run async so unrelated config writes (model
	// switches, API keys) don't block on MCP reconciliation. Bound to the
	// workspace ctx so teardown cancels any in-flight init.
	go mcptools.For(ws.Cfg).Reinitialize(ws.ctx, ws.Cfg)

	ws.SendEvent(pubsub.Event[proto.ConfigChanged]{
		Type:    pubsub.UpdatedEvent,
		Payload: proto.ConfigChanged{WorkspaceID: ws.ID},
	})
}

func (b *Backend) ConfigRequirements() proto.ConfigRequirements {
	return proto.ConfigRequirements{}
}

// MCPResourceContents holds the contents of an MCP resource returned
// by the backend.
type MCPResourceContents struct {
	SourcePaths []string `json:"source_paths,omitempty"`
	URI         string   `json:"uri"`
	MIMEType    string   `json:"mime_type,omitempty"`
	Text        string   `json:"text,omitempty"`
	Blob        []byte   `json:"blob,omitempty"`
}

func (b *Backend) SettingsMenu(ctx context.Context, id string) (config.SettingsDocument, error) {
	ws, err := b.GetWorkspace(id)
	if err != nil {
		return config.SettingsDocument{}, err
	}
	return ws.Cfg.SettingsMenu()
}

// SetConfigField sets a key/value pair in the config file for the
// given scope.
func (b *Backend) SetConfigField(workspaceID string, scope config.Scope, key string, value any) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SetConfigField(scope, key, value); err != nil {
		return err
	}
	if coordinator := ws.CurrentAgentCoordinator(); skills.ConfigKeyAffectsDiscovery(key) && coordinator != nil {
		if err := coordinator.UpdateModels(ws.ctx); err != nil {
			return fmt.Errorf("refresh agent after skill configuration change: %w", err)
		}
	}
	publishConfigChanged(ws)
	return nil
}

// RemoveConfigField removes a key from the config file for the given
// scope.
func (b *Backend) RemoveConfigField(workspaceID string, scope config.Scope, key string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.RemoveConfigField(scope, key); err != nil {
		return err
	}
	if coordinator := ws.CurrentAgentCoordinator(); skills.ConfigKeyAffectsDiscovery(key) && coordinator != nil {
		if err := coordinator.UpdateModels(ws.ctx); err != nil {
			return fmt.Errorf("refresh agent after skill configuration change: %w", err)
		}
	}
	publishConfigChanged(ws)
	return nil
}

// UpdatePreferredModel updates the preferred model for the given type
// and persists it to the config file at the given scope.
func (b *Backend) UpdatePreferredModel(workspaceID string, scope config.Scope, modelType config.SelectedModelType, model config.SelectedModel, owner providerregistry.RegistrationOwner) (config.AgentModelState, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return config.AgentModelState{}, err
	}
	state, err := ws.Cfg.UpdatePreferredModelForOwner(scope, modelType, model, owner)
	if err != nil {
		return config.AgentModelState{}, err
	}
	publishConfigChanged(ws)
	return state, nil
}

func (b *Backend) SetProviderDisabled(workspaceID string, scope config.Scope, owner providerregistry.RegistrationOwner, disabled bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SetProviderDisabled(scope, owner, disabled); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// ReloadWorkspaceConfig re-scans provider plugins and reloads config from disk.
func (b *Backend) ReloadWorkspaceConfig(ctx context.Context, workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.ReloadFromDisk(ctx); err != nil {
		return err
	}
	if coordinator := ws.CurrentAgentCoordinator(); coordinator != nil {
		if cfg := ws.Cfg.Config(); cfg != nil && cfg.IsConfigured() {
			_ = coordinator.UpdateModels(ctx)
		}
	}
	publishConfigChanged(ws)
	return nil
}

// SetCompactMode sets the compact mode setting and persists it.
func (b *Backend) SetCompactMode(workspaceID string, scope config.Scope, enabled bool) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SetCompactMode(scope, enabled); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// SetProviderAPIKey sets the API key for a provider and persists it.
func (b *Backend) SetProviderAPIKey(workspaceID string, scope config.Scope, providerID string, apiKey any) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	owner, err := config.ProviderCredentialOwner(providerID, apiKey)
	if err != nil {
		return err
	}
	if err := ws.Cfg.SetProviderAPIKey(scope, providerID, apiKey); err != nil {
		return err
	}
	ws.Cfg.SignalAuthComplete(owner)
	publishConfigChanged(ws)
	return nil
}

func (b *Backend) RemoveProviderCredentials(workspaceID string, scope config.Scope, owner providerregistry.RegistrationOwner) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := ws.Cfg.RemoveProviderCredentials(scope, owner); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// RefreshOAuthToken refreshes the OAuth token for a provider.
func (b *Backend) RefreshOAuthToken(ctx context.Context, workspaceID string, scope config.Scope, owner providerregistry.RegistrationOwner) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if owner.ProviderID == "" {
		return fmt.Errorf("OAuth refresh initiating owner is required")
	}
	if _, err := ws.Cfg.RefreshOAuthTokenForOwner(ctx, scope, owner); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// ProjectNeedsInitialization checks whether the project in this
// workspace needs initialization.
func (b *Backend) ProjectNeedsInitialization(workspaceID string) (bool, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return false, err
	}
	return config.ProjectNeedsInitialization(ws.Cfg)
}

// MarkProjectInitialized marks the project as initialized.
func (b *Backend) MarkProjectInitialized(workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	if err := config.MarkProjectInitialized(ws.Cfg); err != nil {
		return err
	}
	publishConfigChanged(ws)
	return nil
}

// InitializePrompt builds the initialization prompt for the workspace.
func (b *Backend) InitializePrompt(workspaceID string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return agent.InitializePrompt(ws.Cfg)
}

// ReadSkill reads a skill's content by ID.
func (b *Backend) ReadSkill(ctx context.Context, workspaceID, skillID string) ([]byte, proto.SkillReadResult, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, proto.SkillReadResult{}, err
	}

	mgr := ws.Skills
	content, result, err := skills.ReadContent(
		mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir(), skillID,
	)
	if err != nil {
		return nil, proto.SkillReadResult{}, err
	}
	return content, proto.SkillReadResult{
		Name:        result.Name,
		Description: result.Description,
		Source:      string(result.Source),
		Builtin:     result.Builtin,
	}, nil
}

// ListSkills returns the effective visible skills for a workspace.
func (b *Backend) ListSkills(workspaceID string) ([]proto.SkillInfo, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	mgr := ws.Skills
	entries := skills.Catalog(mgr.ActiveSkills(), mgr.ResolvedPaths(), mgr.WorkingDir())
	result := make([]proto.SkillInfo, len(entries))
	for i, entry := range entries {
		result[i] = proto.SkillInfo{
			ID:            entry.ID,
			Name:          entry.Name,
			Description:   entry.Description,
			Label:         entry.Label,
			Source:        string(entry.Source),
			UserInvocable: entry.UserInvocable,
		}
	}
	return result, nil
}

func (b *Backend) SkillCatalog(ctx context.Context, workspaceID string, forceReload bool) (proto.SkillCatalogResponse, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return proto.SkillCatalogResponse{}, err
	}
	if forceReload {
		if coordinator := ws.CurrentAgentCoordinator(); coordinator != nil {
			if err := coordinator.UpdateModels(ctx); err != nil {
				return proto.SkillCatalogResponse{}, err
			}
		} else {
			discovery := skillsDiscoveryConfig(ws.Cfg)
			allSkills, activeSkills, states := skills.DiscoverFromConfig(discovery)
			ws.Skills.ReplaceSnapshot(skills.Snapshot{
				AllSkills:     allSkills,
				ActiveSkills:  activeSkills,
				States:        states,
				ResolvedPaths: discovery.ResolvePaths(),
			})
		}
	}
	snapshot := ws.Skills.Snapshot()
	active := make(map[string]struct{}, len(snapshot.ActiveSkills))
	for _, skill := range snapshot.ActiveSkills {
		active[skill.SkillFilePath] = struct{}{}
	}
	catalog := skills.Catalog(snapshot.AllSkills, snapshot.ResolvedPaths, ws.Skills.WorkingDir())
	result := proto.SkillCatalogResponse{
		Skills: make([]proto.SkillCatalogEntry, len(catalog)),
		States: skillStatesToProto(snapshot.States),
	}
	for i, entry := range catalog {
		_, enabled := active[entry.ID]
		result.Skills[i] = proto.SkillCatalogEntry{
			ID:            entry.ID,
			Name:          entry.Name,
			Description:   entry.Description,
			Source:        string(entry.Source),
			UserInvocable: entry.UserInvocable,
			Enabled:       enabled,
		}
	}
	return result, nil
}

// EnableDockerMCP validates Docker MCP availability, stages the
// configuration, starts the MCP client, and persists the config.
func (b *Backend) EnableDockerMCP(ctx context.Context, workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	mcpConfig, err := ws.Cfg.PrepareDockerMCPConfig()
	if err != nil {
		return err
	}

	if err := mcptools.For(ws.Cfg).InitializeSingle(ctx, config.DockerMCPName, ws.Cfg); err != nil {
		disableErr := mcptools.For(ws.Cfg).DisableSingle(ws.Cfg, config.DockerMCPName)
		ws.Cfg.RemoveDockerMCPInMemory()
		return fmt.Errorf("failed to start docker MCP: %w", errors.Join(err, disableErr))
	}

	if err := ws.Cfg.PersistDockerMCPConfig(mcpConfig); err != nil {
		disableErr := mcptools.For(ws.Cfg).DisableSingle(ws.Cfg, config.DockerMCPName)
		ws.Cfg.RemoveDockerMCPInMemory()
		return fmt.Errorf("docker MCP started but failed to persist configuration: %w", errors.Join(err, disableErr))
	}

	publishConfigChanged(ws)
	return nil
}

// DisableDockerMCP closes the Docker MCP client, removes the
// configuration, and persists the change.
func (b *Backend) DisableDockerMCP(workspaceID string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}

	if err := mcptools.For(ws.Cfg).DisableSingle(ws.Cfg, config.DockerMCPName); err != nil {
		return fmt.Errorf("failed to disable docker MCP: %w", err)
	}

	if err := ws.Cfg.DisableDockerMCP(); err != nil {
		return err
	}

	publishConfigChanged(ws)
	return nil
}

// RefreshMCPTools refreshes the tools for a named MCP server.
func (b *Backend) RefreshMCPTools(ctx context.Context, workspaceID, name string) error {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return err
	}
	mcptools.For(ws.Cfg).RefreshTools(ctx, ws.Cfg, name)
	return nil
}

// ReadMCPResource reads a resource from a named MCP server.
func (b *Backend) ReadMCPResource(ctx context.Context, workspaceID, name, uri string) ([]MCPResourceContents, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	contents, err := mcptools.For(ws.Cfg).ReadResource(ctx, ws.Cfg, name, uri)
	if err != nil {
		return nil, err
	}
	result := make([]MCPResourceContents, len(contents))
	for i, c := range contents {
		if c == nil {
			continue
		}
		sources, err := mcptools.ImageSourceMetadata(c.Meta)
		if err != nil {
			return nil, err
		}
		result[i] = MCPResourceContents{
			SourcePaths: append(sources, c.URI),
			URI:         c.URI,
			MIMEType:    c.MIMEType,
			Text:        c.Text,
			Blob:        c.Blob,
		}
	}
	return result, nil
}

// GetMCPPrompt retrieves a prompt from a named MCP server.
func (b *Backend) GetMCPPrompt(workspaceID, clientID, promptID string, args map[string]string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return commands.GetMCPPrompt(ws.Cfg, clientID, promptID, args)
}

func (b *Backend) ListMCPPrompts(workspaceID string) ([]proto.MCPPrompt, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	prompts, err := commands.LoadMCPPrompts(ws.Cfg)
	if err != nil {
		return nil, err
	}
	result := make([]proto.MCPPrompt, len(prompts))
	for i, prompt := range prompts {
		arguments := make([]proto.MCPPromptArgument, len(prompt.Arguments))
		for j, argument := range prompt.Arguments {
			arguments[j] = proto.MCPPromptArgument{
				ID:          argument.ID,
				Title:       argument.Title,
				Description: argument.Description,
				Required:    argument.Required,
			}
		}
		result[i] = proto.MCPPrompt{
			ID:          prompt.ID,
			Title:       prompt.Title,
			Description: prompt.Description,
			PromptID:    prompt.PromptID,
			ClientID:    prompt.ClientID,
			Arguments:   arguments,
		}
	}
	return result, nil
}

// GetWorkingDir returns the working directory for a workspace.
func (b *Backend) GetWorkingDir(workspaceID string) (string, error) {
	ws, err := b.GetWorkspace(workspaceID)
	if err != nil {
		return "", err
	}
	return ws.Cfg.WorkingDir(), nil
}
