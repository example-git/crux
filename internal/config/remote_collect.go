package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/example-git/crux/internal/oauth"
	"github.com/example-git/crux/internal/oauth/accounts"
	"github.com/example-git/crux/internal/oauth/useragent"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/providertransport"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func cloneTransportBundles(values map[string]providerplugin.TransportBundle) map[string]providerplugin.TransportBundle {
	result := make(map[string]providerplugin.TransportBundle, len(values))
	for digest, bundle := range values {
		bundle.Files = slices.Clone(bundle.Files)
		for i := range bundle.Files {
			bundle.Files[i].Data = slices.Clone(bundle.Files[i].Data)
		}
		result[digest] = bundle
	}
	return result
}

// CollectRemoteRuntime captures one accepted configuration generation. Accounts
// are read only for selected owners and must match that generation's token.
// It never reopens a bundle path or substitutes another provider/account.
func (s *ConfigStore) CollectRemoteRuntime(ctx context.Context, revision uint64) (RemoteRuntimeProposal, error) {
	return s.CollectRemoteRuntimeWithUnavailable(ctx, revision, nil)
}

// CollectRemoteRuntimeWithUnavailable records intentional client logout without
// keeping the receiver's old secret or choosing a different provider.
func (s *ConfigStore) CollectRemoteRuntimeWithUnavailable(ctx context.Context, revision uint64, removed map[providerregistry.RegistrationOwner]bool) (RemoteRuntimeProposal, error) {
	var snapshot RuntimeSnapshot
	for {
		var err error
		snapshot, err = s.captureRemoteCollectionRuntime(ctx)
		if err != nil {
			return RemoteRuntimeProposal{}, err
		}
		if err := snapshot.prepareNativeIdentities(ctx); err != nil {
			return RemoteRuntimeProposal{}, err
		}
		if err := snapshot.prepareImageBrowserCredentials(ctx); err != nil {
			return RemoteRuntimeProposal{}, err
		}
		if err := lockAuthenticationMutex(ctx, s.writeMu.TryRLock, s.writeMu.RUnlock); err != nil {
			return RemoteRuntimeProposal{}, err
		}
		if err := lockAuthenticationMutex(ctx, s.configMu.TryLock, s.configMu.Unlock); err != nil {
			s.writeMu.RUnlock()
			return RemoteRuntimeProposal{}, err
		}
		current := s.runtimeSnapshotLocked(s.config, s.resolver, s.providerRegistry, s.effectiveEnvironment)
		s.configMu.Unlock()
		if snapshot.SamePublication(current) && snapshot.nativeIdentities == current.nativeIdentities {
			break
		}
		s.writeMu.RUnlock()
	}
	defer s.writeMu.RUnlock()
	return collectRemoteRuntime(ctx, snapshot, revision, removed, snapshot.Resolve, func(ctx context.Context, owner providerregistry.RegistrationOwner) (*accounts.Entry, error) {
		state, err := captureRuntimeAccounts(ctx, snapshot, []string{owner.AccountNamespace})
		if err != nil {
			return nil, err
		}
		active := state.ActiveID(owner.AccountNamespace)
		for _, entry := range state.Entries(owner.AccountNamespace) {
			if entry.ID == active {
				return &entry, nil
			}
		}
		return nil, nil
	})
}

// Capture only immutable state, with the same cancelable lock waits as the
// collection transaction. Native version discovery runs after both unlocks.
func (s *ConfigStore) captureRemoteCollectionRuntime(ctx context.Context) (RuntimeSnapshot, error) {
	if err := lockAuthenticationMutex(ctx, s.writeMu.TryRLock, s.writeMu.RUnlock); err != nil {
		return RuntimeSnapshot{}, err
	}
	defer s.writeMu.RUnlock()
	if err := lockAuthenticationMutex(ctx, s.configMu.TryLock, s.configMu.Unlock); err != nil {
		return RuntimeSnapshot{}, err
	}
	defer s.configMu.Unlock()
	return s.runtimeSnapshotLocked(s.config, s.resolver, s.providerRegistry, s.effectiveEnvironment), nil
}

// account resolves only a selected owner. Authentication completion supplies
// its retained observation; ordinary collection preserves its current reader.
//
// The returned map lists, per rebound provider ID, the exact "api_key"/
// "oauth" field values now held in memory. Binding here only ever mutates
// cfg in memory; a provider that was not selected when the owning client's
// config was last durably written can otherwise be left with a stale
// on-disk credential indefinitely. A caller that owns disk persistence
// (i.e. is not a read-only preview) must mirror these fields onto disk so a
// later strict refresh's disk-consistency check does not mistake this
// known, intentional in-memory rebind for an unexplained credential change.
func bindSelectedRemoteAccounts(ctx context.Context, snapshot RuntimeSnapshot, cfg *Config) (map[string]map[string]any, error) {
	selected := make(map[string]bool)
	for _, model := range cfg.Models {
		selected[model.Provider] = true
	}
	if images := snapshot.remoteEligibleImages(false); images != nil {
		for _, image := range images.Providers {
			for _, owner := range image.Credentials {
				selected[owner.ProviderID] = true
			}
		}
	}
	owners := make(map[string]providerregistry.RegistrationOwner)
	var namespaces []string
	for _, providerID := range slices.Sorted(maps.Keys(selected)) {
		provider, ok := cfg.authenticationCollectionProvider(providerID)
		if !ok {
			continue
		}
		owner, active := snapshot.ProviderOwnerFor(providerID, provider)
		if !active || !owner.HasOAuth || owner.AccountNamespace == "" {
			continue
		}
		owners[providerID] = owner
		namespaces = append(namespaces, owner.AccountNamespace)
	}
	if len(namespaces) == 0 {
		return nil, nil
	}
	before, err := captureRuntimeAccounts(ctx, snapshot, namespaces)
	if err != nil {
		return nil, err
	}
	updates := make(map[string]map[string]any)
	for _, providerID := range slices.Sorted(maps.Keys(owners)) {
		owner := owners[providerID]
		activeID := before.ActiveID(owner.AccountNamespace)
		var selected *accounts.Entry
		for _, entry := range before.Entries(owner.AccountNamespace) {
			if entry.ID == activeID {
				entry := entry
				selected = &entry
				break
			}
		}
		if selected == nil || selected.ID == "" || selected.AccessToken == "" {
			continue
		}
		provider, configured := cfg.Providers.Get(providerID)
		registration, registered := snapshot.ProviderRegistrationFor(providerID, provider)
		if !configured || !registered || registration.Owner() != owner || registration.OAuth == nil {
			return nil, fmt.Errorf("selected client provider %q has no active OAuth owner", providerID)
		}
		// Skip providers already matching the active account: this keeps
		// reload/startup binding a no-op write for the common case and, more
		// importantly, means any caller that mirrors updates onto disk only
		// ever touches the providers that were actually stale.
		if providerHasAccount(provider, *selected) {
			continue
		}
		applyOAuthTokenToProvider(&provider, selected.Token(), registration)
		cfg.Providers.Set(providerID, provider)
		updates[providerID] = map[string]any{"api_key": selected.AccessToken, "oauth": selected.Token()}
	}
	after, err := captureRuntimeAccounts(ctx, snapshot, namespaces)
	if err != nil {
		return nil, err
	}
	if !before.SameObservation(after) {
		return nil, errors.New("selected client account changed while loading remote configuration")
	}
	return updates, nil
}

// persistRemoteAccountBindings durably mirrors the in-memory provider
// credential fields bindSelectedRemoteAccounts just applied onto the given
// scope's config file on disk. bindSelectedRemoteAccounts only ever mutates
// the in-memory Config; without this, a provider that was rebound to its
// active account after the owning client's config was already loaded (for
// example by switching the selected model to a provider that was not
// selected at startup) keeps its old, stale credential on disk indefinitely.
// A later strict refresh (RefreshSelectedOAuthAccountForRuntime) reads that
// stale disk copy directly and rejects the refresh as an unexplained
// credential change, even though nothing was actually rotated or changed by
// the user. Callers must not invoke this for a read-only preview load.
func (s *ConfigStore) persistRemoteAccountBindings(scope Scope, updates map[string]map[string]any) error {
	if len(updates) == 0 {
		return nil
	}
	return s.atomicWrite(scope, func(data []byte) ([]byte, error) {
		if len(data) == 0 || !gjson.ValidBytes(data) {
			data = []byte("{}")
		}
		for providerID, fields := range updates {
			for key, value := range fields {
				var err error
				data, err = sjson.SetBytes(data, "providers."+providerID+"."+key, value)
				if err != nil {
					return nil, fmt.Errorf("persist rebound credential for provider %q: %w", providerID, err)
				}
			}
		}
		return data, nil
	})
}

func collectRemoteRuntime(ctx context.Context, snapshot RuntimeSnapshot, revision uint64, removed map[providerregistry.RegistrationOwner]bool, resolve func(string) (string, error), account func(context.Context, providerregistry.RegistrationOwner) (*accounts.Entry, error)) (RemoteRuntimeProposal, error) {
	if snapshot.IsClientOwned() {
		return RemoteRuntimeProposal{}, errors.New("collect runtime on its owning client")
	}
	cfg := snapshot.Config()
	eligibleImages := snapshot.remoteEligibleImages(true)
	proposal := RemoteRuntimeProposal{Version: RemoteRuntimeVersion, Revision: revision, Models: maps.Clone(cfg.Models), Images: eligibleImages, Memories: cloneMemories(cfg.Memories), Controls: remoteControlsFromConfig(cfg)}
	proposal.CodebaseIndex = snapshot.collectCodebaseIndex(ctx)
	var err error
	proposal.ProviderContextInstructions, err = collectProviderContextInstructions(ctx, snapshot, proposal.Models)
	if err != nil {
		return proposal, err
	}
	proposal.ImageBrowserCredentials, err = snapshot.collectedImageBrowserCredentialsFor(eligibleImages)
	if err != nil {
		return proposal, err
	}
	proposal.ImageClientIdentities = snapshot.collectedImageClientIdentitiesFor(eligibleImages)
	selected := make(map[string]bool)
	for _, model := range proposal.Models {
		selected[model.Provider] = true
	}
	for _, issue := range cfg.ProviderLoadIssues() {
		selected[issue.ProviderID] = true
	}
	wantedBundles := make(map[string]bool)
	imageBoundProviders := make(map[string]bool)
	var relayedAccounts map[providerregistry.RegistrationOwner]accounts.Entry
	var relayedOAuthTokens map[providerregistry.RegistrationOwner]*oauth.Token
	if proposal.Images != nil {
		for _, owner := range proposal.Images.Preferred {
			wantedBundles[owner.Digest] = true
		}
		for _, image := range proposal.Images.Providers {
			wantedBundles[image.Owner.Digest] = true
			for _, owner := range image.Credentials {
				selected[owner.ProviderID] = true
				imageBoundProviders[owner.ProviderID] = true
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(selected)) {
		provider, ok := cfg.authenticationCollectionProvider(id)
		if issue := cfg.providerLoadIssue(id); issue != nil {
			provider.ID = id
			proposal.Providers = append(proposal.Providers, RemoteProviderDefinition{Config: unloadedProviderConfig(provider), Unloaded: issue})
			continue
		}
		if !ok {
			return proposal, fmt.Errorf("selected client provider %q is unavailable", id)
		}
		definition, owner, err := snapshot.clientProviderDefinition(ctx, id, resolve)
		if err != nil {
			return proposal, err
		}
		if definition.BundleDigest != "" {
			wantedBundles[definition.BundleDigest] = true
		}
		credential := RemoteCredentialBinding{Owner: owner, Generation: revision, Unavailable: removed[owner] || provider.Disable || providerMissingConfigurationCredentials(snapshot, provider)}
		if err := snapshot.validateResolvedProviderAPIKeyOwner(provider); err != nil {
			return proposal, err
		}
		key := ""
		if !credential.Unavailable {
			key, err = ResolveProviderAPIKey(provider, resolve)
			if err != nil {
				return proposal, errors.New("selected client API credential cannot be resolved")
			}
		}
		credential.APIKey = key
		if !credential.Unavailable && provider.resolvedAPIKey == nil && owner.HasOAuth && owner.AccountNamespace == "" {
			if provider.OAuthToken == nil {
				if key != "" {
					return proposal, errors.New("namespace-free client OAuth credential has no saved token; reload client configuration")
				}
				credential.Unavailable = true
			} else {
				if err := validateRemoteOAuthToken(provider.OAuthToken); err != nil {
					return proposal, err
				}
				if key != provider.OAuthToken.AccessToken {
					return proposal, errors.New("namespace-free client OAuth token does not match its configured credential")
				}
				credential.OAuthToken, credential.APIKey = cloneOAuthToken(provider.OAuthToken), ""
			}
		} else if !credential.Unavailable && provider.resolvedAPIKey == nil && (provider.OAuthToken != nil || owner.HasOAuth) {
			entry, err := account(ctx, owner)
			if err != nil {
				return proposal, errors.New("selected client account cannot be read")
			}
			selectedAccess := key
			if provider.OAuthToken != nil {
				selectedAccess = provider.OAuthToken.AccessToken
			}
			if entry == nil && key == "" && provider.OAuthToken == nil {
				// A never-configured or logged-out selected OAuth provider is
				// a valid unavailable runtime. It must remain discoverable so
				// its owning client can begin login. Saved credential/account
				// disagreements below still require explicit reconciliation.
				credential.Unavailable = true
			} else if entry == nil || entry.ID == "" || entry.AccessToken != selectedAccess || provider.OAuthToken != nil && entry.RefreshToken != provider.OAuthToken.RefreshToken {
				return proposal, fmt.Errorf("selected client account for provider %q changed; reload client configuration before reconnecting", id)
			}
			credential.Account, credential.APIKey = entry, ""
		}
		if credential.Unavailable {
			credential.APIKey = ""
			credential.Account = nil
			credential.OAuthToken = nil
		}
		if owner.Construction == providerregistry.ConstructionGeminiAntigravity && definition.GeminiProjectID != nil && *definition.GeminiProjectID == "" && !credential.Unavailable {
			registration, ok := snapshot.ProviderRegistrationFor(id, provider)
			if !ok || registration.Owner() != owner || registration.Gemini == nil || definition.NativeIdentity == nil {
				return proposal, errors.New("selected client Gemini project resolver is unavailable")
			}
			accessToken := credential.APIKey
			if credential.Account != nil {
				accessToken = credential.Account.AccessToken
			}
			if credential.OAuthToken != nil {
				accessToken = credential.OAuthToken.AccessToken
			}
			projectContext, err := useragent.ContextWithGeminiIdentity(ctx, *definition.NativeIdentity)
			if err != nil {
				return proposal, err
			}
			if snapshot.publicationStore != nil {
				projectContext = providertransport.ContextWithOwnerValidator(projectContext, func() error {
					return snapshot.publicationStore.ValidateRegistrationOwner(owner)
				})
			}
			project := registration.Gemini.ProjectForCredential(projectContext, accessToken)
			if err := providertransport.ValidateContextOwner(projectContext); err != nil {
				return proposal, err
			}
			if err := ctx.Err(); err != nil {
				return proposal, err
			}
			definition.GeminiProjectID = &project
		}
		// For LLM-only providers (not bound to imagegen plugin execution),
		// strip all credential material from the wire proposal and replace it
		// with a non-secret, client-salted HMAC fingerprint + auth metadata.
		// Upstream LLM calls execute on the owning client over the peer relay.
		if !imageBoundProviders[id] {
			cleanedCfg, secretConfig := stripSecretProviderConfiguration(snapshot, id, definition.Config)
			definition.Config = cleanedCfg
			credential.ClientRelay = true
			if !credential.Unavailable {
				switch {
				case credential.Account != nil:
					credential.AuthKind = AuthKindOAuthAccount
					credential.AccountID = credential.Account.ID
					credential.CredentialID = accounts.CredentialID(*credential.Account)
					credential.ExpiresAt = credential.Account.Token().ExpiresAt
					if relayedAccounts == nil {
						relayedAccounts = make(map[providerregistry.RegistrationOwner]accounts.Entry)
					}
					entryCopy := *credential.Account
					if len(credential.Account.Raw) > 0 {
						entryCopy.Raw = append([]byte(nil), credential.Account.Raw...)
					}
					relayedAccounts[owner] = entryCopy
				case credential.OAuthToken != nil:
					credential.AuthKind = AuthKindOAuthToken
					credential.CredentialID = OAuthTokenCredentialID(credential.OAuthToken)
					credential.ExpiresAt = credential.OAuthToken.ExpiresAt
					if relayedOAuthTokens == nil {
						relayedOAuthTokens = make(map[providerregistry.RegistrationOwner]*oauth.Token)
					}
					relayedOAuthTokens[owner] = cloneOAuthToken(credential.OAuthToken)
				case credential.APIKey != "":
					credential.AuthKind = AuthKindAPIKey
					credential.CredentialID = relayAPIKeyCredentialIDForDir(relayStateDirForSnapshot(snapshot), owner, credential.APIKey, secretConfig)
				case len(secretConfig) > 0:
					credential.AuthKind = AuthKindConfig
					credential.CredentialID = relayAPIKeyCredentialIDForDir(relayStateDirForSnapshot(snapshot), owner, "", secretConfig)
				default:
					credential.AuthKind = AuthKindNone
					credential.CredentialID = relayAPIKeyCredentialIDForDir(relayStateDirForSnapshot(snapshot), owner, "", nil)
				}
			}
			credential.APIKey = ""
			credential.Account = nil
			credential.OAuthToken = nil
		}
		proposal.Providers = append(proposal.Providers, definition)
		proposal.Credentials = append(proposal.Credentials, credential)
	}
	for _, digest := range slices.Sorted(maps.Keys(wantedBundles)) {
		if cfg.providerScan == nil {
			return proposal, errors.New("client bundle scan is unavailable")
		}
		bundle, ok := cfg.providerScan.bundles[digest]
		if !ok {
			return proposal, errors.New("selected bundle was not captured in the accepted client generation; reload client configuration")
		}
		detached, err := providerplugin.ValidateDetachedBundle(bundle)
		if err != nil {
			return proposal, err
		}
		if image := detached.Image(); image != nil {
			for _, credential := range image.Credentials {
				if credential.Source != "environment" {
					continue
				}
				value := snapshot.Getenv(credential.Environment)
				if value == "" {
					return proposal, errors.New("selected client image environment credential is missing")
				}
				if proposal.CredentialEnvironment == nil {
					proposal.CredentialEnvironment = map[string]string{}
				}
				proposal.CredentialEnvironment[credential.Environment] = value
			}
		}
		proposal.Bundles = append(proposal.Bundles, bundle)
	}
	// The result owns its bytes, maps and account metadata independently of the
	// captured local generation, including caller-side edits for later revisions.
	data, err := json.Marshal(proposal)
	if err != nil {
		return proposal, errors.New("client runtime cannot be encoded")
	}
	var result RemoteRuntimeProposal
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return result, errors.New("client runtime cannot be copied")
	}
	result.Digest, err = RemoteRuntimeDigest(result)
	if err != nil {
		return result, err
	}
	result.collectionSource = &runtimeCollectionSource{
		runtime:            snapshot,
		digest:             result.Digest,
		relayedAccounts:    relayedAccounts,
		relayedOAuthTokens: relayedOAuthTokens,
	}
	return result, nil
}
