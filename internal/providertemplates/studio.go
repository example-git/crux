package providertemplates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerplugin/manifest"
)

type OAuthSpec struct{ ClientID, AuthorizeURL, TokenURL, Scopes string }

func (o OAuthSpec) apply(m *manifest.Manifest) error {
	scopes := strings.Fields(strings.ReplaceAll(o.Scopes, ",", " "))
	if strings.TrimSpace(o.ClientID) == "" || len(scopes) == 0 {
		return errors.New("OAuth requires a public client ID and scopes")
	}
	c := &m.Capabilities
	for _, ep := range []struct{ id, raw string }{{"authorize", o.AuthorizeURL}, {"token", o.TokenURL}} {
		u, err := url.Parse(ep.raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return fmt.Errorf("%s endpoint requires an HTTPS URL", ep.id)
		}
		c.Endpoints = append(c.Endpoints, manifest.Endpoint{ID: ep.id, BaseURL: ep.raw, AllowedSchemes: []string{"https"}, AllowedHosts: []string{strings.ToLower(u.Hostname())}, Override: "forbidden"})
	}
	m.Provider.AccountNamespace = m.Provider.ID
	c.Credentials = []manifest.Credential{{ID: "account", Kind: "oauth2", Audience: []string{"api"}, Scopes: scopes, LegacyFields: []string{"oauth"}}}
	c.Endpoints[0].Credential = "account"
	literal := func(name, value string) manifest.FieldRule {
		return manifest.FieldRule{Name: name, Value: manifest.Template{Kind: "literal", Value: value}}
	}
	ref := func(name, value string) manifest.FieldRule {
		return manifest.FieldRule{Name: name, Value: manifest.Template{Kind: "context", Ref: "oauth." + value}}
	}
	client := literal("client_id", o.ClientID)
	c.OAuth = []manifest.OAuthFlow{{
		ID: "login", Credential: "account", AuthorizationEndpoint: "authorize", TokenEndpoint: "token", ClientID: client.Value, Scopes: scopes, PKCE: "required-s256", TimeoutSeconds: 300,
		Redirect:      manifest.OAuthRedirect{Mode: "loopback-dynamic", CallbackPath: "/callback", StateRequired: true},
		TokenRequest:  manifest.TokenRequest{Encoding: "form", AuthStyle: "params", Code: []manifest.FieldRule{literal("grant_type", "authorization_code"), client, ref("code", "code"), ref("redirect_uri", "redirect_uri"), ref("code_verifier", "pkce_verifier")}, Refresh: []manifest.FieldRule{literal("grant_type", "refresh_token"), client, ref("refresh_token", "refresh_token")}},
		TokenResponse: manifest.TokenResponse{AccessTokenPointer: "/access_token", RefreshTokenPointer: "/refresh_token", ExpiresInPointer: "/expires_in", PreserveRefreshToken: true, MaxBodyBytes: 1 << 20},
	}}
	return nil
}

// StudioDraft holds a detached snapshot. Only the installer publishes changes.
type StudioDraft struct {
	Files                        map[string][]byte
	pluginID, providerID, digest string
}

func NewStudioDraft(spec CustomProviderSpec) (*StudioDraft, error) {
	root, err := os.MkdirTemp("", "crux-studio-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	dir, id, provider, err := MaterializeCustomBundle(root, spec)
	if err != nil {
		return nil, err
	}
	d := &StudioDraft{Files: map[string][]byte{}, pluginID: id, providerID: provider}
	for _, name := range []string{"manifest.json", "branding.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		d.Files[name] = data
	}
	return d, nil
}

func (s Service) EditDraft(ctx context.Context, id, provider, digest string) (*StudioDraft, error) {
	m, err := s.openManager(ctx)
	if err != nil {
		return nil, err
	}
	defer m.Close()
	bundles, err := m.ExportRegisteredBundles(m.Snapshot().Revision, map[string]string{id: digest})
	if err != nil {
		return nil, err
	}
	d := &StudioDraft{Files: map[string][]byte{}, pluginID: id, providerID: provider, digest: digest}
	for _, f := range bundles[0].Files {
		d.Files[f.Path] = f.Data
	}
	return d, nil
}

func (s Service) PublishDraft(ctx context.Context, d *StudioDraft, ws WorkspaceMutator) (string, error) {
	var identity struct {
		ID               string
		Provider, Preset struct{ ID string }
	}
	if err := json.Unmarshal(d.Files["manifest.json"], &identity); err != nil {
		return "", err
	}
	if identity.ID != d.pluginID || (identity.Provider.ID != d.providerID && identity.Preset.ID != d.providerID) {
		return "", errors.New("plugin and provider IDs must match the draft owner")
	}
	dir, err := os.MkdirTemp("", "crux-studio-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	for name, data := range d.Files {
		if !filepath.IsLocal(name) {
			return "", errors.New("invalid bundle path")
		}
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return "", err
		}
	}
	m, err := s.openManager(ctx)
	if err != nil {
		return "", err
	}
	defer m.Close()
	revision := m.Snapshot().Revision
	if d.digest != "" {
		if _, err := m.ExportRegisteredBundles(revision, map[string]string{d.pluginID: d.digest}); err != nil {
			return "", err
		}
	}
	if _, err := m.Install(ctx, providerplugin.InstallRequest{Source: dir, Trust: true, Update: d.digest != "", ExpectedRevision: revision}); err != nil {
		return "", err
	}
	if ws != nil {
		if err := ws.ReloadProviders(ctx); err != nil {
			return d.providerID, fmt.Errorf("installed, but provider reload failed: %w", err)
		}
	}
	return d.providerID, nil
}
