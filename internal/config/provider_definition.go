package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/example-git/crux/internal/oauth/accounts"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerregistry"
)

// ClientProviderDefinition exports the exact captured provider definition
// without reading accounts or reopening bundle files. Refresh preconditions and
// whole-runtime collection must use the same representation.
func (snapshot RuntimeSnapshot) ClientProviderDefinition(id string) (RemoteProviderDefinition, providerregistry.RegistrationOwner, error) {
	return snapshot.clientProviderDefinition(context.Background(), id, snapshot.Resolve)
}

func (snapshot RuntimeSnapshot) RetainedClientProviderDefinition(id string) (RemoteProviderDefinition, providerregistry.RegistrationOwner, error) {
	if !snapshot.IsClientOwned() || snapshot.clientRuntime == nil {
		return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, errors.New("accepted client runtime is unavailable")
	}
	for _, definition := range snapshot.clientRuntime.proposal.Providers {
		if definition.Config.ID != id {
			continue
		}
		owner, ok := snapshot.ProviderOwnerFor(id, definition.Config)
		if !ok {
			return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, errors.New("accepted client provider has no active exact owner")
		}
		return definition, owner, nil
	}
	return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, errors.New("provider definition is absent from the accepted client runtime")
}

func (snapshot RuntimeSnapshot) clientProviderDefinition(ctx context.Context, id string, resolve func(string) (string, error)) (RemoteProviderDefinition, providerregistry.RegistrationOwner, error) {
	definition, owner, err := snapshot.clientProviderDefinitionRaw(id)
	if err != nil {
		return definition, owner, err
	}
	if nativeConstruction(owner.Construction) {
		identity, identityErr := snapshot.nativeIdentities.resolve(ctx, owner.Construction)
		if identityErr != nil {
			return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, identityErr
		}
		definition.NativeIdentity = &identity
	}
	provider, _ := snapshot.config.authenticationCollectionProvider(id)
	registration, registered := snapshot.ProviderRegistrationFor(id, provider)
	if owner.Construction == providerregistry.ConstructionAnthropicMessages && (!registered || registration.Operation == nil || registration.Operation.Anthropic == nil) {
		return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, errors.New("selected client Anthropic identity declaration is unavailable")
	}
	declaration := providerregistry.ClientIdentityForOperation(registration.Operation)
	if declaration != nil || owner.Construction == providerregistry.ConstructionAnthropicMessages {
		identity := ResolvedProviderClientIdentity{}
		if declaration != nil {
			identity, err = snapshot.nativeIdentities.resolveProvider(ctx, declaration)
			if err != nil {
				return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, err
			}
		}
		definition.ClientIdentity = &identity
	}
	if err := snapshot.validateResolvedProviderEndpointOwner(provider); err != nil {
		return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, err
	}
	definition.Config.BaseURL, err = ResolveProviderEndpoint(provider, resolve)
	if err != nil {
		return RemoteProviderDefinition{}, providerregistry.RegistrationOwner{}, errors.New("selected client endpoint cannot be resolved")
	}
	return definition, owner, nil
}

// Raw definitions are compared while account/config locks are held. They use
// immutable config/scan/environment data only and never acquire ConfigStore.writeMu.
func (snapshot RuntimeSnapshot) clientProviderDefinitionRaw(id string) (RemoteProviderDefinition, providerregistry.RegistrationOwner, error) {
	var zero RemoteProviderDefinition
	var noOwner providerregistry.RegistrationOwner
	if snapshot.IsClientOwned() {
		return zero, noOwner, errors.New("collect provider definition on its owning client")
	}
	cfg := snapshot.Config()
	if cfg == nil {
		return zero, noOwner, errors.New("captured provider runtime is required")
	}
	provider, ok := cfg.authenticationCollectionProvider(id)
	if !ok {
		return zero, noOwner, fmt.Errorf("selected client provider %q is unavailable", id)
	}
	owner, ok := snapshot.ProviderOwnerFor(id, provider)
	if !ok {
		return zero, noOwner, errors.New("selected client provider has no active exact owner")
	}
	if err := snapshot.validateResolvedConfigurationCredentials(provider); err != nil {
		return zero, noOwner, err
	}
	definition := RemoteProviderDefinition{Config: cloneProviderConfig(provider)}
	if owner.Construction == providerregistry.ConstructionGeminiAntigravity {
		project := snapshot.Getenv("GEMINI_PROJECT_ID")
		definition.GeminiProjectID = &project
	}
	if provider.Plugin != nil {
		if cfg.providerScan == nil {
			return zero, noOwner, errors.New("selected provider scan is unavailable")
		}
		status, ok := cfg.providerScan.pluginStatuses[provider.Plugin.ID]
		if !ok || status.State != providerplugin.StateRegistered || status.Version != provider.Plugin.Version {
			return zero, noOwner, errors.New("selected provider bundle generation is unavailable")
		}
		definition.BundleDigest = status.Digest
	} else if provider.Preset != nil {
		definition.BundleDigest = provider.Preset.Digest
	}
	definition.Config.APIKey, definition.Config.APIKeyTemplate, definition.Config.OAuthToken = "", "", nil
	definition.Config.resolvedAPIKey = nil
	definition.Config.resolvedEndpoint = nil
	definition.Config.resolvedCredentials = nil
	return definition, owner, nil
}

// An explicit, loaded OAuth definition remains collectable before login. The
// candidate is not inserted into Config.Providers, so local readiness,
// migration and authentication status retain their unconfigured behavior.
func (c *Config) authenticationCollectionProvider(id string) (ProviderConfig, bool) {
	if c == nil {
		return ProviderConfig{}, false
	}
	if c.Providers != nil {
		if provider, ok := c.Providers.Get(id); ok {
			return provider, true
		}
	}
	provider, ok := c.authenticationCandidates[id]
	return cloneProviderConfig(provider), ok
}

// ProviderDefinitionDigest binds executable provider configuration and the
// exact bundle digest without including the separately carried account token.
func (p RemoteRuntimeProposal) ProviderDefinitionDigest(providerID string) (string, error) {
	for _, definition := range p.Providers {
		if definition.Config.ID == providerID {
			return definition.Digest()
		}
	}
	return "", errors.New("provider definition is absent from the client runtime")
}

// ProviderDefinitionRefreshDigest computes the refresh identity digest for
// providerID, excluding credential-derived GeminiProjectID so an expired token
// that resolved "" before refresh and a project ID after refresh does not fail
// completion verification.
func (p RemoteRuntimeProposal) ProviderDefinitionRefreshDigest(providerID string) (string, error) {
	for _, definition := range p.Providers {
		if definition.Config.ID == providerID {
			return definition.RefreshIdentityDigest()
		}
	}
	return "", errors.New("provider definition is absent from the client runtime")
}

// RefreshIdentityDigest excludes credential-derived fields (GeminiProjectID)
// that can legitimately transition when rotating an expired OAuth token.
func (definition RemoteProviderDefinition) RefreshIdentityDigest() (string, error) {
	clone := definition
	clone.GeminiProjectID = nil
	return clone.Digest()
}

// LocalRefreshIdentityDigest normalizes aliased secondary provider IDs back to
// the owning client's local provider ID and excludes credential-derived
// GeminiProjectID so server-side relayed definitions and client-side local
// definitions compare identically.
func (definition RemoteProviderDefinition) LocalRefreshIdentityDigest() (string, error) {
	clone := definition
	clone.Config.ID = definition.EffectiveLocalProviderID()
	clone.LocalProviderID = ""
	clone.GeminiProjectID = nil
	return clone.Digest()
}

// LocalRelayCredentialIdentity resolves the owning client's live credential
// fingerprint using the same rules as collectRemoteRuntime so ClientLLMExecutor
// can reject calls whose local account, API key, or secret config diverged from
// the accepted workspace runtime.
func (snapshot RuntimeSnapshot) LocalRelayCredentialIdentity(ctx context.Context, providerID string) (authKind, accountID, credentialID string, err error) {
	cfg := snapshot.Config()
	if cfg == nil {
		return "", "", "", errors.New("client local configuration is unavailable")
	}
	provider, ok := cfg.authenticationCollectionProvider(providerID)
	if !ok {
		return "", "", "", fmt.Errorf("client provider %q is not configured locally", providerID)
	}
	owner, ok := snapshot.ProviderOwnerFor(providerID, provider)
	if !ok {
		return "", "", "", fmt.Errorf("client provider %q has no active owner", providerID)
	}
	if provider.Disable || providerMissingConfigurationCredentials(snapshot, provider) {
		return "", "", "", fmt.Errorf("client provider %q is unavailable or missing credentials", providerID)
	}
	if err := snapshot.validateResolvedProviderAPIKeyOwner(provider); err != nil {
		return "", "", "", err
	}
	key, err := ResolveProviderAPIKey(provider, snapshot.Resolve)
	if err != nil {
		return "", "", "", errors.New("client API credential cannot be resolved")
	}
	if provider.resolvedAPIKey == nil && owner.HasOAuth && owner.AccountNamespace == "" {
		if provider.OAuthToken == nil {
			return "", "", "", errors.New("namespace-free client OAuth credential has no saved token")
		}
		if key != provider.OAuthToken.AccessToken {
			return "", "", "", errors.New("namespace-free client OAuth token does not match configured credential")
		}
		return AuthKindOAuthToken, "", OAuthTokenCredentialID(provider.OAuthToken), nil
	}
	if provider.resolvedAPIKey == nil && (provider.OAuthToken != nil || owner.HasOAuth) {
		state, err := captureRuntimeAccounts(ctx, snapshot, []string{owner.AccountNamespace})
		if err != nil {
			return "", "", "", errors.New("client account store cannot be read")
		}
		activeID := state.ActiveID(owner.AccountNamespace)
		var entry *accounts.Entry
		for _, candidate := range state.Entries(owner.AccountNamespace) {
			if candidate.ID == activeID {
				e := candidate
				entry = &e
				break
			}
		}
		if entry == nil || entry.ID == "" || entry.AccessToken == "" {
			return "", "", "", fmt.Errorf("client account for provider %q is unavailable", providerID)
		}
		return AuthKindOAuthAccount, entry.ID, accounts.CredentialID(*entry), nil
	}
	stripped := cloneProviderConfig(provider)
	stripped.APIKey, stripped.APIKeyTemplate, stripped.OAuthToken = "", "", nil
	stripped.resolvedAPIKey = nil
	stripped.resolvedEndpoint = nil
	stripped.resolvedCredentials = nil
	_, secretConfig := stripSecretProviderConfiguration(snapshot, providerID, stripped)
	switch {
	case key != "":
		return AuthKindAPIKey, "", relayAPIKeyCredentialIDForDir(relayStateDirForSnapshot(snapshot), owner, key, secretConfig), nil
	case len(secretConfig) > 0:
		return AuthKindConfig, "", relayAPIKeyCredentialIDForDir(relayStateDirForSnapshot(snapshot), owner, "", secretConfig), nil
	default:
		return AuthKindNone, "", relayAPIKeyCredentialIDForDir(relayStateDirForSnapshot(snapshot), owner, "", nil), nil
	}
}

// ClientProviderRefreshDefinition returns the wire-stripped provider definition
// matching what the owning client publishes in RemoteRuntimeProposal so refresh
// identity comparisons succeed for zero-credential relayed providers.
func (snapshot RuntimeSnapshot) ClientProviderRefreshDefinition(id string) (RemoteProviderDefinition, providerregistry.RegistrationOwner, error) {
	definition, owner, err := snapshot.ClientProviderDefinition(id)
	if err != nil {
		return definition, owner, err
	}
	imageBound := false
	if images := snapshot.remoteEligibleImages(false); images != nil {
		for _, image := range images.Providers {
			for _, cred := range image.Credentials {
				if cred.ProviderID == id {
					imageBound = true
					break
				}
			}
		}
	}
	if !imageBound {
		cleanedCfg, _ := stripSecretProviderConfiguration(snapshot, id, definition.Config)
		definition.Config = cleanedCfg
	}
	return definition, owner, nil
}

func (definition RemoteProviderDefinition) Digest() (string, error) {
	data, err := json.Marshal(definition)
	if err != nil {
		return "", errors.New("provider definition cannot be encoded")
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}
