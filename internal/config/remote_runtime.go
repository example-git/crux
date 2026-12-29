package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"

	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/oauth"
	"github.com/example-git/crux/internal/oauth/accounts"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerplugin/manifest"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/example-git/crux/internal/redact"
)

var (
	ErrRemoteRuntimeRevision = errors.New("client runtime revision changed")
	ErrClientRuntimeManaged  = errors.New("this runtime is owned by the connected client; update or refresh it on that client and submit the next runtime revision")
)

// RegisterRemoteRuntimeSecrets runs only after admission selects client mode.
// Redaction outlives the workspace to protect delayed asynchronous log entries.
func (s *ConfigStore) RegisterRemoteRuntimeSecrets() {
	snapshot := s.RuntimeSnapshot()
	if !snapshot.IsClientOwned() {
		return
	}
	registerConfigSecrets(snapshot.Config())
	if index := snapshot.clientRuntime.proposal.CodebaseIndex; index != nil {
		redact.Register(index.AccessToken)
	}
	registerImageBrowserSecrets(snapshot.clientRuntime.proposal.ImageBrowserCredentials)
	for _, identity := range snapshot.clientRuntime.proposal.ImageClientIdentities {
		redact.Register(identity.Version, identity.UserAgent)
	}
	redact.RegisterJSONValue(snapshot.clientRuntime.proposal.CredentialEnvironment)
	for _, definition := range snapshot.clientRuntime.proposal.Providers {
		if definition.NativeIdentity != nil {
			redact.Register(definition.NativeIdentity.UserAgent, definition.NativeIdentity.Version, definition.NativeIdentity.Originator)
		}
		if definition.ClientIdentity != nil {
			redact.Register(definition.ClientIdentity.Version, definition.ClientIdentity.UserAgent)
		}
		if definition.GeminiProjectID != nil {
			redact.RegisterJSONValue(*definition.GeminiProjectID)
		}
	}
	for _, content := range snapshot.clientRuntime.proposal.ProviderContextInstructions {
		redact.RegisterJSONValue(content)
	}
	for _, binding := range snapshot.clientRuntime.proposal.Credentials {
		registerOAuthTokenSecrets(binding.OAuthToken)
		if binding.Account != nil {
			registerAccountSecrets(*binding.Account)
		}
	}
}

const (
	RemoteRuntimeVersion = 1
	// v26 includes use_responses_lite in model definitions. Reject older
	// receivers before sending a runtime they cannot decode consistently.
	RemoteRuntimeCompiler     = "crux-declarative-runtime-v26"
	MaxRemoteRuntimeBytes     = 96 << 20
	MaxRemoteRuntimeBundles   = 64
	MaxRemoteRuntimeProviders = 64
)

// RemoteRuntimeProposal is private admission/update input. It must never be
// embedded in Workspace discovery, public events, logs or acknowledgements.
// Definitions, credential bindings, and image credentials can all contain
// private resolved client inputs. Bundles retain original bytes and digests.
type RemoteRuntimeProposal struct {
	CodebaseIndex               *RemoteCodebaseIndex `json:"codebase_index,omitempty"`
	collectionSource            *runtimeCollectionSource
	Version                     int                                 `json:"version"`
	Revision                    uint64                              `json:"revision"`
	Digest                      string                              `json:"digest"`
	Bundles                     []providerplugin.TransportBundle    `json:"bundles"`
	Providers                   []RemoteProviderDefinition          `json:"providers"`
	Models                      map[SelectedModelType]SelectedModel `json:"models"`
	Controls                    RemoteRuntimeControls               `json:"controls"`
	Credentials                 []RemoteCredentialBinding           `json:"credentials"`
	Images                      *ImageConfiguration                 `json:"images,omitempty"`
	Memories                    *Memories                           `json:"memories,omitempty"`
	ImageBrowserCredentials     []RemoteImageBrowserCredential      `json:"image_browser_credentials,omitempty"`
	ImageClientIdentities       []RemoteImageClientIdentity         `json:"image_client_identities,omitempty"`
	CredentialEnvironment       map[string]string                   `json:"credential_environment,omitempty"`
	ProviderContextInstructions map[string]string                   `json:"provider_context_instructions,omitempty"`
	// AllowSecondaryOwners is an explicit, primary-owner-controlled opt-in.
	// It must be true on the primary owner's own accepted proposal before
	// any other authenticated principal may join this client-authority
	// workspace as a secondary owner (see AdmitSecondaryClientAuthority).
	// Without it, a distinct principal targeting the same workspace path is
	// flatly rejected (backend.ErrWorkspaceAuthority) exactly as if no
	// multi-owner support existed, preserving workspace isolation between
	// unrelated authenticated clients by default.
	AllowSecondaryOwners bool `json:"allow_secondary_owners,omitempty"`
}

type RemoteProviderDefinition struct {
	Unloaded        *ProviderLoadIssue              `json:"unloaded,omitempty"`
	Config          ProviderConfig                  `json:"config"`
	LocalProviderID string                          `json:"local_provider_id,omitempty"`
	BundleDigest    string                          `json:"bundle_digest,omitempty"`
	ClientIdentity  *ResolvedProviderClientIdentity `json:"client_identity,omitempty"`
	GeminiProjectID *string                         `json:"gemini_project_id,omitempty"`
	NativeIdentity  *NativeIdentity                 `json:"native_identity,omitempty"`
}

// EffectiveLocalProviderID returns the provider ID on the owning client's
// local ConfigStore. It differs from Config.ID only when a secondary owner's
// provider has been aliased to avoid collisions in a multiuser workspace.
func (d RemoteProviderDefinition) EffectiveLocalProviderID() string {
	if d.LocalProviderID != "" {
		return d.LocalProviderID
	}
	return d.Config.ID
}

type RemoteCredentialBinding struct {
	Owner        providerregistry.RegistrationOwner `json:"owner"`
	Generation   uint64                             `json:"generation"`
	APIKey       string                             `json:"api_key,omitempty"`
	Unavailable  bool                               `json:"unavailable,omitempty"`
	Account      *accounts.Entry                    `json:"account,omitempty"`
	OAuthToken   *oauth.Token                       `json:"oauth_token,omitempty"`
	ClientRelay  bool                               `json:"client_relay,omitempty"`
	AuthKind     string                             `json:"auth_kind,omitempty"`
	AccountID    string                             `json:"account_id,omitempty"`
	CredentialID string                             `json:"credential_id,omitempty"`
	ExpiresAt    int64                              `json:"expires_at,omitempty"`
}

// RemoteAuthority is the redacted acknowledgement, bound by the receiver to the
// authenticated principal. Credential values and private definitions are absent.
type RemoteAuthority struct {
	Mode      string                  `json:"mode"`
	Principal string                  `json:"principal"`
	Revision  uint64                  `json:"revision"`
	Digest    string                  `json:"digest"`
	Accounts  []RemoteAccountIdentity `json:"accounts"`
	// AllowSecondaryOwners mirrors RemoteRuntimeProposal.AllowSecondaryOwners
	// from the primary owner's currently accepted proposal. It is the sole
	// gate backend.checkWorkspaceReuse consults before permitting a distinct
	// principal to attempt secondary-owner admission on this workspace.
	AllowSecondaryOwners bool `json:"allow_secondary_owners,omitempty"`
	// ProviderOwners maps each accepted provider ID (including namespaced
	// secondary aliases) to its owning authenticated mTLS principal. Populated
	// only when multi-owner bookkeeping is active so single-owner authority
	// acknowledgements remain unchanged.
	ProviderOwners map[string]string `json:"provider_owners,omitempty"`
}

type RemoteAccountIdentity struct {
	ProviderID string `json:"provider_id"`
	AccountID  string `json:"account_id,omitempty"`
	Generation uint64 `json:"generation"`
}

type clientRuntimeState struct {
	authority RemoteAuthority
	proposal  RemoteRuntimeProposal
	bundles   map[string]providerplugin.DetachedBundle
	local     bool
	// Immutable receiver-local history; intentionally absent from proposal/wire data.
	withdrawnAt map[providerregistry.RegistrationOwner]uint64
	// secondaryOwners and providerOwner support asymmetric multi-owner
	// client-authority workspaces: a second distinct principal may contribute
	// its own disjoint provider/model manifest to a workspace whose primary
	// client authority is authority.Principal. Both are receiver-local
	// bookkeeping, intentionally absent from the wire proposal/digest, and
	// are preserved (not reset) across a primary ReplaceRemoteRuntime call.
	// See AdmitSecondaryClientAuthority and RuntimeSnapshot.ProviderOwnerPrincipal.
	secondaryOwners map[string]*clientRuntimeOwner
	providerOwner   map[string]string
}

// clientRuntimeOwner is one additional principal's own accepted contribution
// to a shared client-authority workspace, kept separately from the merged
// clientRuntimeState.proposal so it can be re-validated and re-merged
// whenever the primary owner replaces its own runtime.
type clientRuntimeOwner struct {
	principal string
	proposal  RemoteRuntimeProposal
}

// RemoteRuntimeDigest binds the entire private proposal, including exact
// account/generation/token choices. JSON map keys have deterministic ordering.
// Its value authenticates content only; it never grants principal authority.
func RemoteRuntimeDigest(proposal RemoteRuntimeProposal) (string, error) {
	proposal.Digest = ""
	data, err := json.Marshal(proposal)
	if err != nil {
		return "", errors.New("runtime proposal cannot be encoded")
	}
	if len(data) > MaxRemoteRuntimeBytes {
		return "", errors.New("runtime proposal exceeds receiver byte limit")
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (state *clientRuntimeState) snapshotAuthority() RemoteAuthority {
	authority := state.authority
	authority.Accounts = slices.Clone(authority.Accounts)
	if len(state.secondaryOwners) > 0 || len(state.providerOwner) > 0 {
		owners := make(map[string]string, len(state.proposal.Providers))
		for _, def := range state.proposal.Providers {
			if owner, ok := state.providerOwner[def.Config.ID]; ok && owner != "" {
				owners[def.Config.ID] = owner
			} else {
				owners[def.Config.ID] = authority.Principal
			}
		}
		authority.ProviderOwners = owners
	}
	return authority
}

func (s *ConfigStore) RemoteAuthority() *RemoteAuthority {
	s.configMu.RLock()
	defer s.configMu.RUnlock()
	if s.clientRuntime == nil {
		return nil
	}
	authority := s.clientRuntime.snapshotAuthority()
	return &authority
}

func (s RuntimeSnapshot) IsClientOwned() bool { return s.clientRuntime != nil }

func (s RuntimeSnapshot) RemoteAuthority() *RemoteAuthority {
	if s.clientRuntime == nil {
		return nil
	}
	authority := s.clientRuntime.snapshotAuthority()
	return &authority
}

// ClientImageBundle distinguishes an absent client binding from server-owned
// mode. handled=true errors must never fall back to the host plugin manager.
func (s RuntimeSnapshot) ClientImageBundle(owner providerplugin.ImageOwner) (bundle providerplugin.RegisteredImageBundle, handled bool, err error) {
	if err := s.RuntimeRevocation(); err != nil {
		return bundle, true, err
	}
	if s.clientRuntime == nil {
		return bundle, false, nil
	}
	if s.config.Images != nil {
		for _, configured := range s.config.Images.Providers {
			if configured.Owner != owner {
				continue
			}
			for _, credential := range configured.Credentials {
				if s.config.providerLoadIssue(credential.ProviderID) != nil {
					return bundle, true, fmt.Errorf("image provider requires unloaded provider %q", credential.ProviderID)
				}
			}
		}
	}
	value, ok := s.clientRuntime.bundles[owner.Digest]
	if !ok || value.ID() != owner.PluginID || value.Version() != owner.Version || value.ProviderID() != owner.Backend {
		return bundle, true, errors.New("selected client image bundle is unavailable")
	}
	image := value.Image()
	if image == nil {
		return bundle, true, errors.New("selected client bundle is not an image provider")
	}
	return providerplugin.RegisteredImageBundle{Manifest: *image, Digest: value.Digest()}, true, nil
}

// ReplaceRemoteRuntime stages a complete candidate and publishes only after
// principal/revision checks and dependent runtime preparation succeed. Readers
// retain their prior captured Config, accounts, assets and revision unchanged.
func (s *ConfigStore) ReplaceRemoteRuntime(ctx context.Context, proposal RemoteRuntimeProposal, principal string, expectedRevision uint64) (*RemoteAuthority, error) {
	if err := s.RuntimeRevocation(); err != nil {
		return nil, err
	}
	s.writeMu.RLock()
	if s.clientRuntime == nil || s.clientRuntime.authority.Principal != principal {
		s.writeMu.RUnlock()
		return nil, errors.New("runtime replacement requires its owning client principal")
	}
	workingDir, dataDir, debug := s.workingDir, s.config.Options.DataDirectory, s.config.Options.Debug
	baseEnvironment := cloneEnvironment(s.baseEnvironment)
	local := s.clientRuntime.local
	secondaryOwners := s.clientRuntime.secondaryOwners
	s.writeMu.RUnlock()
	// A primary replace only ever supplies the primary owner's own providers.
	// Any already-admitted secondary owners' disjoint contributions must be
	// re-merged so this replace does not silently drop them.
	effectiveProposal := proposal
	if len(secondaryOwners) > 0 {
		merged, err := mergeClientRuntimeProposals(proposal, secondaryOwners)
		if err != nil {
			return nil, err
		}
		merged.Digest = ""
		digest, err := RemoteRuntimeDigest(merged)
		if err != nil {
			return nil, err
		}
		merged.Digest = digest
		effectiveProposal = merged
	}
	candidate, err := compileClientRuntime(workingDir, dataDir, debug, effectiveProposal, principal, baseEnvironment, local)
	if err != nil {
		return nil, err
	}
	if len(secondaryOwners) > 0 {
		candidate.clientRuntime.secondaryOwners = secondaryOwners
		candidate.clientRuntime.providerOwner = computeProviderOwners(principal, proposal.Providers, secondaryOwners)
	}
	// Prepared models inherit the live store's retirement even though their
	// publication identity remains the unpublished candidate's identity.
	candidate.runtimeParent = s
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.RuntimeRevocation(); err != nil {
		return nil, err
	}
	if s.clientRuntime == nil || s.clientRuntime.authority.Principal != principal {
		return nil, errors.New("client runtime ownership changed")
	}
	if s.clientRuntime.authority.Revision != expectedRevision || expectedRevision == ^uint64(0) || proposal.Revision != expectedRevision+1 {
		return nil, ErrRemoteRuntimeRevision
	}
	// Preserve execution-host tool/UI settings while replacing all client-owned
	// provider fields and controls, without provider/model fallback or disk reload.
	next := s.Config().cloneForWrite()
	next.Providers = candidate.config.Providers
	next.Models = candidate.config.Models
	next.Images = candidate.config.Images
	next.Memories = candidate.config.Memories
	next.Tools.CodebaseSearch = cloneCodebaseSettings(candidate.config.Tools.CodebaseSearch)
	proposal.Controls.applyToConfig(next)
	next.bindProviderScan(*candidate.config.providerScan)
	next.captureExplicitModels()
	next.SetupAgents()
	candidate.setConfig(next)
	s.configMu.Lock()
	previous := s.runtimeSnapshotLocked(s.config, s.resolver, s.providerRegistry, s.effectiveEnvironment)
	s.configMu.Unlock()
	candidate.clientRuntime.withdrawnAt = clientProviderWithdrawals(previous, candidate.RuntimeSnapshot())
	runtimeCandidate, err := s.prepareRuntimeGeneration(ctx, candidate.RuntimeSnapshot())
	if err != nil {
		return nil, fmt.Errorf("prepare client runtime replacement: %w", err)
	}
	committed := false
	defer func() {
		if !committed && runtimeCandidate.Abort != nil {
			runtimeCandidate.Abort()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	registerConfigSecrets(next)
	if index := candidate.clientRuntime.proposal.CodebaseIndex; index != nil {
		redact.Register(index.AccessToken)
	}
	redact.RegisterJSONValue(candidate.clientRuntime.proposal.CredentialEnvironment)
	for _, definition := range candidate.clientRuntime.proposal.Providers {
		if definition.NativeIdentity != nil {
			redact.Register(definition.NativeIdentity.UserAgent, definition.NativeIdentity.Version, definition.NativeIdentity.Originator)
		}
		if definition.ClientIdentity != nil {
			redact.Register(definition.ClientIdentity.Version, definition.ClientIdentity.UserAgent)
		}
		if definition.GeminiProjectID != nil {
			redact.RegisterJSONValue(*definition.GeminiProjectID)
		}
	}
	for _, account := range candidate.ephemeralAccounts {
		registerAccountSecrets(account.Entry)
	}
	s.configMu.Lock()
	if err := s.RuntimeRevocation(); err != nil {
		s.configMu.Unlock()
		return nil, err
	}
	s.publishConfigLocked(next)
	s.providerRegistry = candidate.providerRegistry
	s.knownProviders = candidate.knownProviders
	s.ephemeralAccounts = candidate.ephemeralAccounts
	s.clientRuntime = candidate.clientRuntime
	s.effectiveEnvironment = candidate.effectiveEnvironment
	s.resolver = candidate.resolver
	s.configMu.Unlock()
	if runtimeCandidate.Commit != nil {
		runtimeCandidate.Commit()
	}
	committed = true
	return candidate.RemoteAuthority(), nil
}

// CompileRemoteRuntime constructs a detached candidate without calling Load,
// a provider scan, migration, account-store access, or global publication. Its
// caller owns atomic admission/publication and must supply a verified principal.
func CompileRemoteRuntime(workingDir, dataDir string, debug bool, proposal RemoteRuntimeProposal, principal string, baseEnvironment env.Env) (*ConfigStore, error) {
	return compileClientRuntime(workingDir, dataDir, debug, proposal, principal, baseEnvironment, false)
}

func CompileLocalRuntime(workingDir, dataDir string, debug bool, proposal RemoteRuntimeProposal, baseEnvironment env.Env) (*ConfigStore, error) {
	return compileClientRuntime(workingDir, dataDir, debug, proposal, "", baseEnvironment, true)
}

func compileClientRuntime(workingDir, dataDir string, debug bool, proposal RemoteRuntimeProposal, principal string, baseEnvironment env.Env, local bool) (*ConfigStore, error) {
	if proposal.Version != RemoteRuntimeVersion {
		return nil, errors.New("unsupported client runtime protocol version")
	}
	if proposal.Revision == 0 {
		return nil, errors.New("runtime revision must be positive")
	}
	if local {
		if principal != "" {
			return nil, errors.New("local client runtime cannot include a remote principal")
		}
	} else {
		if len(principal) != 64 {
			return nil, errors.New("verified client principal is required")
		}
		if _, err := hex.DecodeString(principal); err != nil {
			return nil, errors.New("invalid verified client principal")
		}
	}
	if len(proposal.Bundles) > MaxRemoteRuntimeBundles || len(proposal.Providers) == 0 || len(proposal.Providers) > MaxRemoteRuntimeProviders || len(proposal.Credentials) > MaxRemoteRuntimeProviders {
		return nil, errors.New("runtime item count exceeds receiver limits")
	}
	if err := validateProviderContextInstructions(proposal); err != nil {
		return nil, err
	}
	digest, err := RemoteRuntimeDigest(proposal)
	if err != nil {
		return nil, err
	}
	if proposal.Digest != digest {
		return nil, errors.New("runtime snapshot digest mismatch")
	}
	// Own every mutable input before compilation; later caller mutations must
	// not alter accepted configuration, raw account metadata or selected models.
	encoded, err := json.Marshal(proposal)
	if err != nil {
		return nil, errors.New("runtime proposal cannot be copied")
	}
	var owned RemoteRuntimeProposal
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if decoder.Decode(&owned) != nil {
		return nil, errors.New("runtime proposal cannot be decoded")
	}
	proposal = owned
	bundles := map[string]providerplugin.DetachedBundle{}
	bundleIDs := map[string]bool{}
	providerIDs := map[string]bool{}
	var totalBytes int64
	for _, input := range proposal.Bundles {
		for _, file := range input.Files {
			totalBytes += int64(len(file.Data))
			if totalBytes > providerplugin.MaxBundleBytes {
				return nil, errors.New("runtime bundle bytes exceed receiver limits")
			}
		}
		bundle, err := providerplugin.ValidateDetachedBundle(input)
		if err != nil {
			return nil, err
		}
		if bundleIDs[bundle.ID()] {
			return nil, errors.New("duplicate runtime bundle identity")
		}
		bundleIDs[bundle.ID()] = true
		// Image backend identities are a separate namespace from inference.
		key := bundle.ProviderID()
		if bundle.Type() == manifest.PluginTypeImageProvider {
			key = "image:" + key
		}
		if providerIDs[key] {
			return nil, errors.New("duplicate runtime provider identity")
		}
		providerIDs[key] = true
		bundles[bundle.Digest()] = bundle
	}
	providers := csync.NewMap[string, ProviderConfig]()
	scan := ProviderScan{presetReferences: map[string]ProviderPresetReference{}, pluginStatuses: map[string]providerplugin.Status{}, ownerModes: map[string]providerregistry.OwnerMode{}}
	var registrations []providerregistry.Registration
	usedBundles := map[string]bool{}
	// An unavailable definition may retain incomplete credential properties
	// for owner-side setup. Its full binding is validated below; the marker
	// never permits construction or substitutes a receiver credential.
	declaredUnavailable := map[string]bool{}
	declaredRelayed := map[string]bool{}
	unloaded := map[string]bool{}
	for _, binding := range proposal.Credentials {
		if binding.Unavailable {
			declaredUnavailable[binding.Owner.ProviderID] = true
		}
		if binding.ClientRelay {
			declaredRelayed[binding.Owner.ProviderID] = true
		}
	}
	for _, definition := range proposal.Providers {
		provider := definition.Config
		id := provider.ID
		lookupID := definition.EffectiveLocalProviderID()
		if id == "" {
			return nil, errors.New("client provider ID is required")
		}
		if _, exists := providers.Get(id); exists {
			return nil, errors.New("duplicate client provider configuration")
		}
		if provider.APIKey != "" || provider.APIKeyTemplate != "" || provider.OAuthToken != nil {
			return nil, errors.New("provider tokens must use separate credential bindings")
		}
		if issue := definition.Unloaded; issue != nil {
			if issue.ProviderID != id || issue.Message == "" || len(issue.Message) > 8192 ||
				definition.BundleDigest != "" || definition.NativeIdentity != nil || definition.ClientIdentity != nil || definition.GeminiProjectID != nil ||
				!reflect.DeepEqual(provider, unloadedProviderConfig(provider)) {
				return nil, errors.New("invalid unloaded client provider definition")
			}
			unloaded[id] = true
			scan.LoadIssues = append(scan.LoadIssues, *issue)
			providers.Set(id, provider)
			continue
		}
		if err := validateCompleteProviderOwner(id, provider); err != nil {
			return nil, errors.New("client provider owner reference is invalid")
		}
		if err := validateNativeIdentity(provider.Owner.Construction, definition.NativeIdentity); err != nil {
			return nil, err
		}
		if provider.Owner.Construction == providerregistry.ConstructionGeminiAntigravity {
			if definition.GeminiProjectID == nil {
				return nil, errors.New("client Gemini provider requires a captured gemini_project_id string")
			}
		} else if definition.GeminiProjectID != nil {
			return nil, errors.New("client project metadata does not match its provider construction")
		}
		endpoint, err := url.Parse(provider.BaseURL)
		if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http" && endpoint.Scheme != "wss" && endpoint.Scheme != "ws") || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
			return nil, errors.New("client provider endpoint must be an explicit HTTP, HTTPS, or declared WebSocket destination")
		}
		var metadata catalog.Provider
		var executableRegistration *providerregistry.Registration
		switch provider.Owner.Type {
		case ProviderOwnerPlugin, ProviderOwnerPreset:
			bundle, ok := bundles[definition.BundleDigest]
			if !ok || bundle.ProviderID() != lookupID {
				return nil, errors.New("client provider requires its exact bundle digest")
			}
			usedBundles[bundle.Digest()] = true
			metadata, err = bundle.Catalog()
			if err != nil {
				return nil, err
			}
			if provider.Owner.Type == ProviderOwnerPlugin {
				full := bundle.Provider()
				if full == nil || provider.Plugin.ID != bundle.ID() || provider.Plugin.Version != bundle.Version() {
					return nil, errors.New("client plugin identity mismatch")
				}
				if isFullPluginReservedProviderID(lookupID) {
					return nil, errors.New("client plugin claims a reserved core identity")
				}
				if _, _, migrated := providerplugin.MigratedProviderPreset(lookupID); migrated {
					return nil, errors.New("client plugin claims a reserved preset identity")
				}
				registration, err := providerregistry.FromManifest(full.Manifest, full.StaticText)
				if err != nil {
					return nil, errors.New("client provider operations are incompatible with this host")
				}
				if lookupID != id {
					registration.ProviderID = id
					if registration.Manifest != nil {
						clonedManifest := *registration.Manifest
						clonedManifest.Provider.ID = id
						registration.Manifest = &clonedManifest
					}
				}
				if !reflect.DeepEqual(provider.Owner, providerOwnerReferenceForRegistration(registration)) {
					return nil, errors.New("client plugin construction mismatch")
				}
				if registration.Operation != nil {
					if _, err := registration.Operation.ResolveEndpoint(provider.BaseURL); err != nil {
						return nil, errors.New("client provider endpoint violates its declared destination policy")
					}
				}
				if _, err := providerregistry.BindRegistrationConfiguration(registration, provider.Configuration); err != nil && !declaredUnavailable[id] && !declaredRelayed[id] {
					return nil, errors.New("client provider configuration bindings are invalid")
				}
				registrations = append(registrations, registration)
				executableRegistration = &registrations[len(registrations)-1]
				scan.pluginStatuses[bundle.ID()] = providerplugin.Status{ID: bundle.ID(), ProviderID: id, Version: bundle.Version(), Digest: bundle.Digest(), State: providerplugin.StateRegistered, Trust: providerplugin.TrustTrusted, Compatibility: providerplugin.CompatibilityCompatible}
				scan.ownerModes[id] = providerregistry.OwnerPluginNative
			} else {
				if bundle.Preset() == nil || provider.Preset.ID != bundle.ID() || provider.Preset.Version != bundle.Version() || provider.Preset.Digest != bundle.Digest() {
					return nil, errors.New("client preset identity mismatch")
				}
				if _, core := coreProviderConstruction(lookupID); core {
					return nil, errors.New("client preset claims a reserved core identity")
				}
				if migratedProviderPresetMismatch(lookupID, bundle.ID(), bundle.Version(), bundle.Digest()) {
					return nil, errors.New("client preset requires its canonical digest")
				}
				scan.presetReferences[id] = *provider.Preset
			}
		case ProviderOwnerCore:
			if provider.Owner.Construction == providerregistry.ConstructionCodex || provider.Owner.Construction == providerregistry.ConstructionGeminiAntigravity {
				return nil, errors.New("unsupported provider: delegated construction requires a provider bundle")
			}
			if definition.BundleDigest != "" {
				return nil, errors.New("core provider cannot bind a plugin bundle")
			}
			found := false
			for _, registration := range providerregistry.Integrated() {
				if registration.ProviderID == lookupID && reflect.DeepEqual(provider.Owner, providerOwnerReferenceForRegistration(registration)) {
					if lookupID != id {
						registration.ProviderID = id
					}
					registrations = append(registrations, registration)
					executableRegistration = &registrations[len(registrations)-1]
					found = true
					break
				}
			}
			if !found {
				return nil, errors.New("client core construction is unavailable")
			}
		case ProviderOwnerCustom:
			if definition.BundleDigest != "" || provider.Owner.Construction != providerregistry.ConstructionOpenAICompat {
				return nil, errors.New("client custom provider construction is invalid")
			}
		default:
			return nil, errors.New("client provider authority is unsupported")
		}
		if provider.Owner.Construction == providerregistry.ConstructionAnthropicMessages && (executableRegistration == nil || executableRegistration.Operation == nil || executableRegistration.Operation.Anthropic == nil) {
			return nil, errors.New("client Anthropic identity declaration is unavailable")
		}
		var identityDeclaration *manifest.ResolvedClientIdentity
		if executableRegistration != nil {
			identityDeclaration = providerregistry.ClientIdentityForOperation(executableRegistration.Operation)
		}
		if identityDeclaration != nil || provider.Owner.Construction == providerregistry.ConstructionAnthropicMessages {
			if err := validateResolvedProviderClientIdentity(identityDeclaration, definition.ClientIdentity); err != nil {
				return nil, err
			}
		} else if definition.ClientIdentity != nil {
			return nil, errors.New("client identity does not match its provider construction")
		}
		if endpoint.Scheme == "wss" || endpoint.Scheme == "ws" {
			if provider.Owner.Construction != providerregistry.ConstructionCodex || provider.Owner.Type == ProviderOwnerCore && endpoint.Scheme != "wss" {
				return nil, errors.New("client endpoint scheme does not match its selected transport")
			}
		}
		// The client has already resolved endpoint, header, key and model
		// defaults. Do not merge server or manifest defaults into these values.
		seenModels := map[string]bool{}
		for _, model := range provider.Models {
			if model.ID == "" || seenModels[model.ID] {
				return nil, errors.New("duplicate or empty client model ID")
			}
			seenModels[model.ID] = true
		}
		metadata.ID = catalog.ProviderID(id)
		metadata.Name = provider.Name
		metadata.Type = provider.Type
		metadata.APIEndpoint = provider.BaseURL
		metadata.Models = slices.Clone(provider.Models)
		scan.Providers = append(scan.Providers, metadata)
		providers.Set(id, provider)
	}
	for digest, bundle := range bundles {
		if !usedBundles[digest] && bundle.Type() != manifest.PluginTypeImageProvider {
			return nil, errors.New("runtime contains an unbound inference bundle")
		}
	}
	registry, err := providerregistry.New(registrations...)
	if err != nil {
		return nil, errors.New("client runtime registry has incompatible or conflicting owners")
	}
	scan.Registry = registry
	options, err := proposal.Controls.options()
	if err != nil {
		return nil, err
	}
	cfg := &Config{Providers: providers, Models: maps.Clone(proposal.Models), Images: cloneImageConfiguration(proposal.Images), Memories: cloneMemories(proposal.Memories), Options: options, Permissions: proposal.Controls.permissions()}
	if baseEnvironment == nil {
		baseEnvironment = env.NewFromMap(map[string]string{})
	}
	if err := cfg.setDefaultsFromEnvironment(workingDir, dataDir, baseEnvironment); err != nil {
		return nil, errors.New("client runtime defaults are invalid")
	}
	if err := proposal.CodebaseIndex.validate(); err != nil {
		return nil, err
	}
	if proposal.CodebaseIndex != nil {
		cfg.Tools.CodebaseSearch = cloneCodebaseSettings(proposal.CodebaseIndex.Settings)
	}
	cfg.Tools.CodebaseSearch = ResolveRemoteCodebaseIndexSettings(cfg.Tools.CodebaseSearch, workingDir, cfg.Options.DataDirectory)
	cfg.Options.Debug = debug
	cfg.captureExplicitModels()
	cfg.bindProviderScan(scan)
	if err := cfg.ValidateProviderToolingInstructions(); err != nil {
		return nil, errors.New("client provider tooling instruction profile is invalid")
	}
	for id, provider := range providers.Seq2() {
		if unloaded[id] {
			continue
		}
		if _, ok := providerOwnerForProvider(cfg, registry, id, provider); !ok {
			return nil, errors.New("client provider owner cannot be activated")
		}
		if err := cfg.ValidateProviderConfiguration(id, provider.Configuration); err != nil && !declaredUnavailable[id] && !declaredRelayed[id] {
			return nil, errors.New("client provider configuration violates its schema")
		}
	}
	authority := RemoteAuthority{Mode: "client", Principal: principal, Revision: proposal.Revision, Digest: digest, AllowSecondaryOwners: proposal.AllowSecondaryOwners}
	forwarded := map[string]ForwardedAccount{}
	credentialProviders := map[string]bool{}
	unavailable := map[string]bool{}
	relayed := map[string]bool{}
	for _, binding := range proposal.Credentials {
		id := binding.Owner.ProviderID
		provider, ok := providers.Get(id)
		if !ok || credentialProviders[id] || binding.Generation == 0 {
			return nil, errors.New("invalid or duplicate client credential binding")
		}
		expected, ok := providerOwnerForProvider(cfg, registry, id, provider)
		if !ok || expected != binding.Owner {
			return nil, errors.New("client credential does not match its exact provider owner")
		}
		credentialProviders[id] = true
		if binding.Unavailable && (binding.APIKey != "" || binding.Account != nil || binding.OAuthToken != nil) {
			return nil, errors.New("unavailable client credential cannot contain a secret")
		}
		unavailable[id] = binding.Unavailable
		if binding.ClientRelay {
			if binding.APIKey != "" || binding.Account != nil || binding.OAuthToken != nil {
				return nil, errors.New("client-relayed credential binding cannot carry secret material")
			}
			relayed[id] = true
			identity := RemoteAccountIdentity{ProviderID: id, Generation: binding.Generation, AccountID: binding.AccountID}
			if !binding.Unavailable {
				switch binding.AuthKind {
				case AuthKindAPIKey, AuthKindConfig:
					if binding.CredentialID == "" {
						return nil, errors.New("client-relayed credential binding requires a credential fingerprint")
					}
				case AuthKindOAuthAccount:
					registration, ok := cfg.ProviderRegistration(id)
					if !ok || registration.OAuth == nil || expected.AccountNamespace == "" || binding.AccountID == "" || binding.CredentialID == "" {
						return nil, errors.New("invalid client-relayed OAuth account binding")
					}
					provider.OAuthToken = &oauth.Token{ExpiresAt: binding.ExpiresAt}
				case AuthKindOAuthToken:
					registration, ok := cfg.ProviderRegistration(id)
					if !ok || registration.OAuth == nil || !expected.HasOAuth || expected.AccountNamespace != "" || binding.CredentialID == "" {
						return nil, errors.New("invalid client-relayed namespace-free OAuth token binding")
					}
					provider.OAuthToken = &oauth.Token{ExpiresAt: binding.ExpiresAt}
				case AuthKindNone:
				default:
					return nil, errors.New("invalid client-relayed credential auth kind")
				}
			}
			providers.Set(id, provider)
			authority.Accounts = append(authority.Accounts, identity)
			continue
		}
		if !binding.Unavailable && providerMissingConfigurationCredentials(RuntimeSnapshot{config: cfg, registry: registry}, provider) {
			return nil, errors.New("client provider requires its declared configuration credentials")
		}
		identity := RemoteAccountIdentity{ProviderID: id, Generation: binding.Generation}
		if binding.Account != nil {
			registration, ok := cfg.ProviderRegistration(id)
			if !ok || registration.OAuth == nil || expected.AccountNamespace == "" || binding.Account.ID == "" || binding.Account.AccessToken == "" || binding.APIKey != "" || binding.OAuthToken != nil {
				return nil, errors.New("invalid client OAuth account binding")
			}
			provider.OAuthToken = binding.Account.Token()
			provider.APIKey = binding.Account.AccessToken
			identity.AccountID = binding.Account.ID
			forwarded[expected.AccountNamespace] = ForwardedAccount{Owner: expected, Entry: *binding.Account}
		} else if binding.OAuthToken != nil {
			registration, ok := cfg.ProviderRegistration(id)
			if !ok || registration.OAuth == nil || !expected.HasOAuth || expected.AccountNamespace != "" || binding.APIKey != "" {
				return nil, errors.New("invalid namespace-free client OAuth token binding")
			}
			if err := validateRemoteOAuthToken(binding.OAuthToken); err != nil {
				return nil, err
			}
			provider.OAuthToken = cloneOAuthToken(binding.OAuthToken)
			provider.APIKey = binding.OAuthToken.AccessToken
		} else {
			provider.APIKey = binding.APIKey
		}
		provider.APIKeyTemplate = provider.APIKey
		providers.Set(id, provider)
		authority.Accounts = append(authority.Accounts, identity)
	}
	if err := validateForwardedAccounts(cfg, forwarded); err != nil {
		return nil, errors.New("client accounts cannot bind to the runtime")
	}
	if err := cfg.Images.Validate(); err != nil {
		return nil, errors.New("client image configuration is invalid")
	}
	declaredEnvironment := map[string]bool{}
	if cfg.Images != nil {
		checkImage := func(owner providerplugin.ImageOwner) error {
			bundle, ok := bundles[owner.Digest]
			if !ok || bundle.Type() != manifest.PluginTypeImageProvider || bundle.ID() != owner.PluginID || bundle.Version() != owner.Version || bundle.ProviderID() != owner.Backend {
				return errors.New("client image selection requires its exact received bundle")
			}
			for _, credential := range bundle.Image().Credentials {
				if credential.Source == "environment" {
					declaredEnvironment[credential.Environment] = true
					if proposal.CredentialEnvironment[credential.Environment] == "" {
						return errors.New("selected client image environment credential is missing")
					}
				}
			}
			return nil
		}
		for _, owner := range cfg.Images.Preferred {
			if err := checkImage(owner); err != nil {
				return nil, err
			}
		}
		for _, image := range cfg.Images.Providers {
			if err := checkImage(image.Owner); err != nil {
				return nil, err
			}
			for _, owner := range image.Credentials {
				if unloaded[owner.ProviderID] {
					continue
				}
				actual, ok := providerOwnerForConfig(cfg, registry, owner.ProviderID)
				if !ok || actual != owner || !credentialProviders[owner.ProviderID] {
					return nil, errors.New("client image credential requires its exact received provider binding")
				}
			}
		}
	}
	if len(proposal.CredentialEnvironment) > 256 {
		return nil, errors.New("too many client image environment credentials")
	}
	if err := validateRemoteImageBrowsers(proposal, bundles); err != nil {
		return nil, err
	}
	if err := validateRemoteImageIdentities(proposal, bundles); err != nil {
		return nil, err
	}
	for name, value := range proposal.CredentialEnvironment {
		if !declaredEnvironment[name] || len(value) > 1<<20 {
			return nil, errors.New("undeclared or oversized client image environment credential")
		}
	}
	if len(cfg.Models) == 0 && len(unloaded) == 0 {
		return nil, errors.New("client selected models are required")
	}
	for kind, selected := range cfg.Models {
		if kind != SelectedModelTypeLarge && kind != SelectedModelTypeSmall {
			return nil, errors.New("unsupported client model role")
		}
		provider, ok := providers.Get(selected.Provider)
		if !ok {
			return nil, fmt.Errorf("selected %s client provider is missing", kind)
		}
		if unloaded[selected.Provider] {
			continue
		}
		if !slices.ContainsFunc(provider.Models, func(model catalog.Model) bool { return model.ID == selected.Model }) {
			return nil, fmt.Errorf("selected %s client model is unavailable", kind)
		}
		if unavailable[selected.Provider] || provider.Disable || relayed[selected.Provider] {
			continue
		}
		registration, registered := cfg.ProviderRegistration(selected.Provider)
		if registered && registration.OAuth != nil && provider.OAuthToken == nil && !registrationAPIKeySlotSupported(registration) {
			return nil, fmt.Errorf("selected %s client provider requires its selected OAuth account", kind)
		}
		requiresAPI := !registered || registration.Manifest == nil
		if registered && registration.Manifest != nil {
			for _, credential := range registration.Manifest.Capabilities.Credentials {
				if credential.Kind != "none" && credential.ConfigProperty == "" {
					requiresAPI = true
				}
			}
		}
		if requiresAPI && provider.APIKey == "" {
			return nil, fmt.Errorf("selected %s client provider requires its client credential", kind)
		}
	}
	cfg.SetupAgents()
	return &ConfigStore{config: cfg, publicationSequence: 1, workingDir: workingDir, baseEnvironment: cloneEnvironment(baseEnvironment), effectiveEnvironment: env.NewFromMap(maps.Clone(proposal.CredentialEnvironment)), resolver: IdentityResolver(), providerRegistry: registry, knownProviders: cloneProviderCatalog(scan.Providers), ephemeralAccounts: forwarded, clientRuntime: &clientRuntimeState{authority: authority, proposal: proposal, bundles: bundles, local: local}}, nil
}

// ClientProviderRelayed reports whether providerID uses zero-credential
// client-side LLM relay and returns its accepted non-secret binding.
func (s RuntimeSnapshot) ClientProviderRelayed(providerID string) (RemoteCredentialBinding, bool) {
	if !s.IsClientOwned() {
		return RemoteCredentialBinding{}, false
	}
	for _, binding := range s.clientRuntime.proposal.Credentials {
		if binding.Owner.ProviderID == providerID && binding.ClientRelay {
			return binding, true
		}
	}
	return RemoteCredentialBinding{}, false
}

// ClientProviderUnavailable returns an explicit accepted client availability
// state. A missing unmarked binding remains an admission error.
func (s RuntimeSnapshot) ClientProviderUnavailable(id string) error {
	if err := s.RuntimeRevocation(); err != nil {
		return err
	}
	if !s.IsClientOwned() {
		return nil
	}
	if issue := s.config.providerLoadIssue(id); issue != nil {
		return fmt.Errorf("client provider %s was not loaded: %s", id, issue.Message)
	}
	if provider, ok := s.config.Providers.Get(id); ok && provider.Disable {
		return fmt.Errorf("client provider %s is disabled", id)
	}
	for _, credential := range s.clientRuntime.proposal.Credentials {
		if credential.Owner.ProviderID == id && credential.Unavailable {
			return fmt.Errorf("client provider %s has no credential; sign in on the owning client", id)
		}
	}
	return nil
}

// ClientGeminiProjectID reads the admitted private definition, never server environment.
func (s RuntimeSnapshot) ClientGeminiProjectID(id string) (string, error) {
	if s.clientRuntime == nil {
		return "", errors.New("client project authority is unavailable")
	}
	for _, definition := range s.clientRuntime.proposal.Providers {
		if definition.Config.ID == id && definition.GeminiProjectID != nil {
			return *definition.GeminiProjectID, nil
		}
	}
	return "", errors.New("captured client Gemini project metadata is unavailable")
}
