package workspace

import (
	"context"

	"github.com/example-git/crux/internal/config"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
	"github.com/example-git/crux/internal/providerregistry"
)

func (w *AppWorkspace) PrepareProviderUsage(owner providerregistry.RegistrationOwner) oauthusage.Request {
	return config.PrepareProviderUsage(w.store.Config, owner)
}

func (w *ClientWorkspace) PrepareProviderUsage(owner providerregistry.RegistrationOwner) oauthusage.Request {
	request := config.ProviderUsageRequest{Owner: owner}
	id := w.workspaceID()
	validate := func() error {
		if w.workspaceID() != id {
			return config.ErrProviderUsageAuthority
		}
		return nil
	}
	var relayedLocal bool
	var relayedAccountID, relayedCredentialID string
	if authority := w.cached().Authority; authority != nil && authority.Mode == "client" {
		a := w.authority
		if a == nil {
			return func(context.Context) (*oauthusage.Usage, error) { return nil, config.ErrProviderUsageAuthority }
		}
		request.Revision, request.Digest = authority.Revision, authority.Digest
		principal := authority.Principal
		a.mu.Lock()
		for _, binding := range a.accepted.Credentials {
			if binding.Owner == owner && !binding.Unavailable && binding.ClientRelay {
				relayedLocal = true
				relayedAccountID = binding.AccountID
				relayedCredentialID = binding.CredentialID
				break
			}
		}
		acceptedCopy := a.accepted
		a.mu.Unlock()
		validate = func() error {
			a.mu.Lock()
			defer a.mu.Unlock()
			if w.workspaceID() != id || a.principal != principal || a.accepted.Revision != request.Revision || a.accepted.Digest != request.Digest || a.pending != nil {
				return config.ErrProviderUsageAuthority
			}
			return nil
		}
		if relayedLocal && a.store != nil {
			capturedBase := a.configView()
			usageConfig := func() *config.Config {
				base := capturedBase
				if base == nil || base.Providers == nil {
					return base
				}
				provider, ok := base.Providers.Get(owner.ProviderID)
				if !ok || provider.OAuthToken != nil {
					return base
				}
				entry, tok := acceptedCopy.CapturedRelayedOAuthCredential(owner, relayedAccountID, relayedCredentialID)
				if entry != nil {
					provider.OAuthToken = entry.Token()
				} else if tok != nil {
					provider.OAuthToken = tok
				} else {
					return base
				}
				cloned := base.RedactedForTransport()
				cloned.Providers.Set(owner.ProviderID, provider)
				return cloned
			}
			prepared := config.PrepareProviderUsage(usageConfig, owner)
			return func(ctx context.Context) (*oauthusage.Usage, error) {
				if err := validate(); err != nil {
					return nil, err
				}
				callCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				if w.subCtx != nil {
					stop := context.AfterFunc(w.subCtx, cancel)
					defer stop()
					if w.subCtx.Err() != nil {
						cancel()
					}
				}
				usage, err := prepared(callCtx)
				if authErr := validate(); authErr != nil {
					return nil, authErr
				}
				if err != nil {
					return nil, err
				}
				return usage, nil
			}
		}
	}
	return func(ctx context.Context) (*oauthusage.Usage, error) {
		if err := validate(); err != nil {
			return nil, err
		}
		result, err := w.client.ProviderUsage(ctx, id, request)
		if err != nil {
			return nil, err
		}
		if err := validate(); err != nil {
			return nil, err
		}
		return result.Usage, nil
	}
}
