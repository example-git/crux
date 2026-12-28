package config

import (
	"cmp"
	"context"
	"errors"

	"github.com/example-git/crux/internal/oauth"
	"github.com/example-git/crux/internal/oauth/accounts"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
	"github.com/example-git/crux/internal/providerregistry"
)

var (
	ErrProviderUsageAuthority  = errors.New("provider usage runtime changed")
	ErrProviderUsageOwner      = errors.New("provider usage owner changed")
	ErrProviderUsageCredential = errors.New("provider usage credential changed")
)

// ClientUsageFetcher delegates zero-credential OAuth provider usage queries
// over the peer channel to the owning client without sending tokens to the server.
type ClientUsageFetcher func(ctx context.Context, snapshot RuntimeSnapshot, binding RemoteCredentialBinding, request ProviderUsageRequest) (*oauthusage.Usage, error)

func (s *ConfigStore) SetClientUsageFetcher(fetcher ClientUsageFetcher) {
	s.clientRefreshMu.Lock()
	defer s.clientRefreshMu.Unlock()
	if s.RuntimeRevocation() != nil {
		return
	}
	s.clientUsageFetcher = fetcher
}

func (s *ConfigStore) getClientUsageFetcher() ClientUsageFetcher {
	s.clientRefreshMu.Lock()
	defer s.clientRefreshMu.Unlock()
	return s.clientUsageFetcher
}

// ProviderUsageRequest carries only public selection identity. The authenticated
// workspace supplies the principal; no credential or account lookup is requested.
type ProviderUsageRequest struct {
	Owner    providerregistry.RegistrationOwner `json:"owner"`
	Revision uint64                             `json:"revision"`
	Digest   string                             `json:"digest"`
}

type ProviderUsageResult struct {
	Usage    *oauthusage.Usage `json:"usage"`
	Revision uint64            `json:"revision"`
	Digest   string            `json:"digest"`
}

// PrepareProviderUsage captures the selected local owner and exact configured
// token without I/O. The returned operation checks that selection before and
// after execution, preserving the local UI's account replacement semantics.
func PrepareProviderUsage(current func() *Config, owner providerregistry.RegistrationOwner) oauthusage.Request {
	cfg := current()
	if cfg == nil || cfg.Providers == nil {
		return func(context.Context) (*oauthusage.Usage, error) { return nil, ErrProviderUsageOwner }
	}
	registration, registered := cfg.ProviderRegistration(owner.ProviderID)
	provider, configured := cfg.Providers.Get(owner.ProviderID)
	if !registered || registration.Owner() != owner || !configured || provider.Disable {
		return func(context.Context) (*oauthusage.Usage, error) { return nil, ErrProviderUsageOwner }
	}
	token := providerUsageToken(provider, registration.QuotaCredential)
	validate := func() error {
		cfg := current()
		if cfg == nil || cfg.Providers == nil {
			return ErrProviderUsageOwner
		}
		active, ok := cfg.ProviderRegistration(owner.ProviderID)
		if !ok || active.Owner() != owner || active.QuotaCredential != registration.QuotaCredential {
			return ErrProviderUsageOwner
		}
		provider, ok := cfg.Providers.Get(owner.ProviderID)
		if !ok || provider.Disable || providerUsageToken(provider, active.QuotaCredential) != token {
			return ErrProviderUsageCredential
		}
		return nil
	}
	return func(ctx context.Context) (*oauthusage.Usage, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := validate(); err != nil {
			return nil, err
		}
		result, err := oauthusage.FetchWithTokenForOwner(ctx, owner.ProviderID, token, registration.Quota, validate)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return result, nil
	}
}

func providerUsageToken(provider ProviderConfig, credential providerregistry.QuotaCredential) string {
	if provider.OAuthToken == nil {
		return ""
	}
	switch credential {
	case "", providerregistry.QuotaCredentialAccessToken:
		return provider.OAuthToken.AccessToken
	case providerregistry.QuotaCredentialRefreshToken:
		return provider.OAuthToken.RefreshToken
	default:
		return ""
	}
}

// ProviderUsage admits against one immutable runtime. Client-owned operations
// keep that captured runtime while in flight; the client rejects stale results.
// Server-owned operations retain local current-owner/current-token validation.
func (s *ConfigStore) ProviderUsage(ctx context.Context, request ProviderUsageRequest) (*ProviderUsageResult, error) {
	snapshot := s.RuntimeSnapshot()
	result := &ProviderUsageResult{}
	current := s.Config
	if authority := snapshot.RemoteAuthority(); authority != nil {
		result.Revision, result.Digest = authority.Revision, authority.Digest
		current = snapshot.Config
	}
	if request.Revision != result.Revision || request.Digest != result.Digest {
		return nil, ErrProviderUsageAuthority
	}
	if err := snapshot.ClientProviderUnavailable(request.Owner.ProviderID); err != nil {
		return nil, err
	}
	cfg := current()
	if cfg == nil || cfg.Providers == nil {
		return nil, ErrProviderUsageOwner
	}
	registration, registered := cfg.ProviderRegistration(request.Owner.ProviderID)
	provider, configured := cfg.Providers.Get(request.Owner.ProviderID)
	if !registered || registration.Owner() != request.Owner || !configured || provider.Disable {
		return nil, ErrProviderUsageOwner
	}
	if binding, relayed := snapshot.ClientProviderRelayed(request.Owner.ProviderID); relayed {
		fetcher := s.getClientUsageFetcher()
		if fetcher == nil {
			return nil, ErrProviderUsageCredential
		}
		usage, err := fetcher(ctx, snapshot, binding, request)
		if err != nil {
			return nil, err
		}
		result.Usage = usage
		return result, nil
	}
	ctx, err := snapshot.contextWithClientNativeIdentity(ctx, request.Owner)
	if err != nil {
		return nil, err
	}
	usage, err := PrepareProviderUsage(current, request.Owner)(ctx)
	if err != nil {
		return nil, err
	}
	result.Usage = usage
	return result, nil
}

// FetchRelayedProviderUsage executes a zero-credential provider usage query on
// the owning client against the exact accepted provider definition and OAuth
// account/token fingerprint.
func (s *ConfigStore) FetchRelayedProviderUsage(ctx context.Context, workspaceProviderID, localProviderID, expectedDefDigest, expectedAuthKind, expectedAccountID, expectedCredentialID string) (*oauthusage.Usage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot := s.RuntimeSnapshot()
	if err := verifyRelayedUsageDefinition(snapshot, localProviderID, expectedDefDigest); err != nil {
		return nil, err
	}
	cfg := snapshot.Config()
	if cfg == nil || cfg.Providers == nil {
		return nil, ErrProviderUsageOwner
	}
	registration, registered := cfg.ProviderRegistration(localProviderID)
	provider, configured := cfg.Providers.Get(localProviderID)
	if !registered || !configured || provider.Disable {
		return nil, ErrProviderUsageOwner
	}
	expectedOwner := registration.Owner()
	oauthTok, err := resolveRelayedUsageOAuthToken(ctx, snapshot, expectedOwner, provider, expectedAuthKind, expectedAccountID, expectedCredentialID)
	if err != nil {
		return nil, err
	}
	token := providerUsageToken(ProviderConfig{OAuthToken: oauthTok}, registration.QuotaCredential)
	if token == "" {
		return nil, ErrProviderUsageCredential
	}
	validate := func() error {
		curSnap := s.RuntimeSnapshot()
		if err := verifyRelayedUsageDefinition(curSnap, localProviderID, expectedDefDigest); err != nil {
			return err
		}
		curCfg := curSnap.Config()
		if curCfg == nil || curCfg.Providers == nil {
			return ErrProviderUsageOwner
		}
		active, ok := curCfg.ProviderRegistration(localProviderID)
		if !ok || active.Owner() != expectedOwner || active.QuotaCredential != registration.QuotaCredential {
			return ErrProviderUsageOwner
		}
		curProvider, ok := curCfg.Providers.Get(localProviderID)
		if !ok || curProvider.Disable {
			return ErrProviderUsageCredential
		}
		curTok, err := resolveRelayedUsageOAuthToken(ctx, curSnap, expectedOwner, curProvider, expectedAuthKind, expectedAccountID, expectedCredentialID)
		if err != nil {
			return err
		}
		if providerUsageToken(ProviderConfig{OAuthToken: curTok}, active.QuotaCredential) != token {
			return ErrProviderUsageCredential
		}
		return nil
	}
	result, err := oauthusage.FetchWithTokenForOwner(ctx, cmp.Or(workspaceProviderID, localProviderID), token, registration.Quota, validate)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func verifyRelayedUsageDefinition(snapshot RuntimeSnapshot, localProviderID, expectedDefDigest string) error {
	if expectedDefDigest == "" {
		return nil
	}
	def, _, err := snapshot.ClientProviderRefreshDefinition(localProviderID)
	if err != nil {
		return ErrProviderUsageOwner
	}
	actualDigest, err := def.LocalRefreshIdentityDigest()
	if err != nil || actualDigest != expectedDefDigest {
		return ErrProviderUsageOwner
	}
	return nil
}

func resolveRelayedUsageOAuthToken(ctx context.Context, snapshot RuntimeSnapshot, owner providerregistry.RegistrationOwner, provider ProviderConfig, expectedAuthKind, expectedAccountID, expectedCredentialID string) (*oauth.Token, error) {
	switch expectedAuthKind {
	case AuthKindOAuthAccount:
		if owner.AccountNamespace == "" || expectedAccountID == "" || expectedCredentialID == "" {
			return nil, ErrProviderUsageCredential
		}
		state, err := captureRuntimeAccounts(ctx, snapshot, []string{owner.AccountNamespace})
		if err != nil {
			return nil, ErrProviderUsageCredential
		}
		for _, candidate := range state.Entries(owner.AccountNamespace) {
			if candidate.ID == expectedAccountID {
				if accounts.CredentialID(candidate) != expectedCredentialID {
					return nil, ErrProviderUsageCredential
				}
				return candidate.Token(), nil
			}
		}
		return nil, ErrProviderUsageCredential
	case AuthKindOAuthToken:
		if provider.OAuthToken == nil || expectedCredentialID == "" || OAuthTokenCredentialID(provider.OAuthToken) != expectedCredentialID {
			return nil, ErrProviderUsageCredential
		}
		return provider.OAuthToken, nil
	default:
		return nil, ErrProviderUsageCredential
	}
}
