package config

import (
	"context"
	"errors"
	"fmt"

	"github.com/example-git/crux/internal/oauth"
	"github.com/example-git/crux/internal/oauth/accounts"
	"github.com/example-git/crux/internal/providerregistry"
)

// runtimeCollectionSource binds the original, possibly unresolved local config
// to one successfully collected proposal. It stays on the owning client; JSON
// transport cannot create this proof or carry its captured host environment.
type runtimeCollectionSource struct {
	runtime            RuntimeSnapshot
	digest             string
	relayedAccounts    map[providerregistry.RegistrationOwner]accounts.Entry
	relayedOAuthTokens map[providerregistry.RegistrationOwner]*oauth.Token
}

func (runtimeCollectionSource) MarshalJSON() ([]byte, error) {
	return nil, errors.New("runtime collection sources are private")
}

func (runtimeCollectionSource) String() string   { return "[private runtime collection source]" }
func (runtimeCollectionSource) GoString() string { return "[private runtime collection source]" }
func (runtimeCollectionSource) Format(state fmt.State, _ rune) {
	_, _ = state.Write([]byte("[private runtime collection source]"))
}

// CollectionConfig returns the read-only config admitted by successful local
// collection. Manually constructed, decoded and rebound proposals return nil.
// Callers must not mutate the returned config, just as with RuntimeSnapshot.
func (p RemoteRuntimeProposal) CollectionConfig() *Config {
	if p.collectionSource == nil || p.collectionSource.digest == "" || p.collectionSource.digest != p.Digest {
		return nil
	}
	return p.collectionSource.runtime.Config()
}

func (p RemoteRuntimeProposal) ReadConfigView(ctx context.Context, scope Scope) (ConfigReadView, error) {
	if p.CollectionConfig() == nil {
		return ConfigReadView{}, errors.New("accepted client configuration provenance is unavailable")
	}
	snapshot := p.collectionSource.runtime
	return readConfigView(ctx, snapshot.Config(), snapshot.readOverrides, scope)
}

// RetainCollectionSource preserves private local provenance across a JSON copy
// only when the copied wire content still has the source's collected digest.
// A source without provenance clears it, preserving manual-proposal support.
// This operation performs no credential resolution or filesystem access.
func (p *RemoteRuntimeProposal) RetainCollectionSource(source RemoteRuntimeProposal) error {
	if p == nil {
		return errors.New("runtime collection destination is unavailable")
	}
	if source.collectionSource == nil {
		p.collectionSource = nil
		return nil
	}
	if source.CollectionConfig() == nil || source.Digest != p.Digest {
		return errors.New("runtime collection source digest changed")
	}
	digest, err := RemoteRuntimeDigest(*p)
	if err != nil || digest != p.Digest {
		return errors.New("runtime collection content does not match its source")
	}
	p.collectionSource = source.collectionSource
	return nil
}

// CapturedRelayedOAuthCredential returns the client-local OAuth entry or token
// that was stripped when collecting p, matched strictly by owner, account ID,
// and credential fingerprint. It never reads disk or environment state and
// returns nil when p has no local collection provenance.
func (p RemoteRuntimeProposal) CapturedRelayedOAuthCredential(owner providerregistry.RegistrationOwner, accountID, credentialID string) (*accounts.Entry, *oauth.Token) {
	if p.collectionSource == nil || p.collectionSource.digest == "" || p.collectionSource.digest != p.Digest {
		return nil, nil
	}
	if entry, ok := p.collectionSource.relayedAccounts[owner]; ok && entry.ID == accountID && accounts.CredentialID(entry) == credentialID {
		entryCopy := entry
		if len(entry.Raw) > 0 {
			entryCopy.Raw = append([]byte(nil), entry.Raw...)
		}
		return &entryCopy, nil
	}
	if tok, ok := p.collectionSource.relayedOAuthTokens[owner]; ok && accountID == "" && OAuthTokenCredentialID(tok) == credentialID {
		return nil, cloneOAuthToken(tok)
	}
	return nil, nil
}
