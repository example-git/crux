package workspace_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example-git/crux/foundation/tuiloop"

	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/oauth/accounts"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/providerauth"
	"github.com/example-git/crux/internal/providerregistry/registrytest"
	"github.com/example-git/crux/internal/pubsub"
	"github.com/example-git/crux/internal/server"
	"github.com/example-git/crux/internal/workspace"
	"github.com/stretchr/testify/require"
)

type refreshFixtureTransport func(*http.Request) (*http.Response, error)

func (f refreshFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientAuthorityTransactionsThroughTLS(t *testing.T) {
	xdgIsolate(t)
	t.Setenv("AI_CLI_DIR", t.TempDir())
	t.Setenv("CODEX_OAUTH_CLIENT_ID", "synthetic-client-id")
	var exchanges atomic.Int32
	tokenEndpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		require.Equal(t, "refresh_token", r.Form.Get("grant_type"))
		exchange := exchanges.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if exchange == 1 {
			require.Equal(t, "synthetic-second-refresh", r.Form.Get("refresh_token"))
			_, _ = w.Write([]byte(`{"access_token":"synthetic-rotated-access","refresh_token":"synthetic-rotated-refresh","expires_in":3600}`))
		} else {
			require.EqualValues(t, 2, exchange)
			require.Equal(t, "synthetic-rotated-refresh", r.Form.Get("refresh_token"))
			_, _ = w.Write([]byte(`{"access_token":"synthetic-auto-access","refresh_token":"synthetic-auto-refresh","expires_in":3600}`))
		}
	}))
	t.Cleanup(tokenEndpoint.Close)
	tokenURL, err := url.Parse(tokenEndpoint.URL)
	require.NoError(t, err)
	priorHTTPClient, priorTransport := http.DefaultClient, http.DefaultTransport
	http.DefaultClient = &http.Client{Transport: refreshFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "codex-token.example.invalid" || r.URL.Path != "/token" {
			return nil, fmt.Errorf("unexpected HTTP destination in isolated refresh fixture: %s", r.URL.Host)
		}
		clone := r.Clone(r.Context())
		clone.URL.Scheme, clone.URL.Host = tokenURL.Scheme, tokenURL.Host
		clone.Host = tokenURL.Host
		return tokenEndpoint.Client().Transport.RoundTrip(clone)
	})}
	http.DefaultTransport = http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient, http.DefaultTransport = priorHTTPClient, priorTransport })
	serverCode, err := connection.EnsureServerIdentity(t.Context())
	require.NoError(t, err)
	identity, err := connection.NewClientIdentity("transaction-client")
	require.NoError(t, err)
	require.NoError(t, connection.AuthorizeClient(t.Context(), "transaction-client", identity.Certificate))
	tlsConfig, err := connection.ServerTLSConfig(t.Context())
	require.NoError(t, err)
	s := server.NewServer(nil, "tcp", "127.0.0.1:0")
	require.NoError(t, s.EnableNetworkAuth(t.Context()))
	proxyTLS, err := connection.ClientTLSConfig(connection.Connection{ServerCertificate: serverCode, Client: identity})
	require.NoError(t, err)
	var loseAck, reject atomic.Bool
	var puts atomic.Int32
	var loseCompletion atomic.Bool
	var completions atomic.Int32
	var dropped sync.Map
	hs := startPeerChannelProxyServer(t, s.Handler(), tlsConfig, func(*http.Request) *tls.Config { return proxyTLS }, func(fromClient bool, envelope proto.PeerEnvelope) workspaceChannelProxyDecision {
		if fromClient {
			switch envelope.Type {
			case proto.PeerTypeRuntimeTransaction:
				puts.Add(1)
				if loseAck.Swap(false) {
					dropped.Store(envelope.MessageID, struct{}{})
				}
			case proto.PeerTypeModelSelectionSet:
				if reject.Load() {
					var request proto.PeerModelSelectionSet
					require.NoError(t, json.Unmarshal(envelope.Payload, &request))
					request.Runtime.ResultDigest = strings.Repeat("0", 64)
					payload, marshalErr := json.Marshal(request)
					require.NoError(t, marshalErr)
					envelope.Payload = payload
					return workspaceChannelProxyDecision{replacement: &envelope}
				}
			case proto.PeerTypeProviderRefreshCompleted:
				completions.Add(1)
				if loseCompletion.Swap(false) {
					dropped.Store(envelope.MessageID, struct{}{})
				}
			}
			return workspaceChannelProxyDecision{}
		}
		if envelope.Type == proto.PeerTypeAcknowledgement {
			if _, ok := dropped.LoadAndDelete(envelope.ReplyTo); ok {
				return workspaceChannelProxyDecision{drop: true, close: true}
			}
		}
		return workspaceChannelProxyDecision{}
	})
	t.Cleanup(func() { _ = s.Close() })

	// Only this client configuration is persisted by the client transaction. The
	// server has already loaded its identity and compiles detached runtimes.
	clientConfig := t.TempDir()
	t.Setenv("CRUX_GLOBAL_CONFIG", clientConfig)
	t.Setenv("CRUX_GLOBAL_DATA", t.TempDir())
	configFile := filepath.Join(clientConfig, "crux.json")
	require.NoError(t, os.WriteFile(configFile, []byte(`{
	 "providers":{"transaction-provider":{"id":"transaction-provider","name":"Client","type":"openai-compat","api_key":"synthetic-first","base_url":"https://client.invalid/v1","models":[{"id":"one","name":"One","context_window":8192,"default_max_tokens":1024},{"id":"two","name":"Two","context_window":8192,"default_max_tokens":1024}]},"additional-client-provider":{"id":"additional-client-provider","name":"Additional","type":"openai-compat","api_key":"synthetic-unselected","base_url":"https://additional.invalid/v1","models":[{"id":"additional","name":"Additional","context_window":8192,"default_max_tokens":1024}]}},
	 "models":{"large":{"provider":"transaction-provider","model":"one"},"small":{"provider":"transaction-provider","model":"one"}}
	}`), 0o600))
	store, err := config.Load(t.TempDir(), t.TempDir(), false)
	require.NoError(t, err)
	proposal, err := store.CollectRemoteRuntime(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, proposal.Providers, 1)
	require.Len(t, proposal.Credentials, 1)
	c, err := client.NewAuthenticatedClient(t.TempDir(), connection.Connection{Address: "tcp://" + strings.TrimPrefix(hs.URL, "https://"), ServerCertificate: serverCode, Client: identity})
	require.NoError(t, err)
	c.SetLocalRuntimeStore(store)
	remoteDataRoot := t.TempDir()
	canonicalDataRoot, err := filepath.EvalSymlinks(remoteDataRoot)
	require.NoError(t, err)
	created, err := c.CreateWorkspace(t.Context(), proto.Workspace{Path: t.TempDir(), DataDir: remoteDataRoot, AuthorityMode: "client", Runtime: &proposal})
	require.NoError(t, err)
	w := workspace.NewClientWorkspace(c, *created)
	t.Cleanup(w.Shutdown)
	require.NotNil(t, created.Runtime)
	require.Equal(t, canonicalDataRoot, created.RequestedDataDir)
	capabilities, err := c.NegotiateRemoteRuntime(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 10000, capabilities.DisconnectGraceMillis)
	encoded, err := json.Marshal(created)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "synthetic-first", "retained private state must stay out of discovery")
	owner, ok := store.Config().ProviderOwner("transaction-provider")
	require.True(t, ok)

	eventCtx, cancelEvents := context.WithCancel(t.Context())
	defer cancelEvents()
	events, err := s.Backend().SubscribeEvents(eventCtx, created.ID)
	require.NoError(t, err)
	loseAck.Store(true)
	require.NoError(t, w.SetProviderAPIKey(config.ScopeGlobal, owner.ProviderID, config.ProviderAPIKeyCredential{Owner: owner, APIKey: "synthetic-second"}))
	awaitChange := time.After(5 * time.Second)
waitForChange:
	for {
		select {
		case event := <-events:
			if changed, ok := event.Payload.(pubsub.Event[proto.ConfigChanged]); ok {
				require.Equal(t, created.ID, changed.Payload.WorkspaceID)
				break waitForChange
			}
		case <-awaitChange:
			t.Fatal("committed runtime did not publish ConfigChanged")
		}
	}
	accepted, err := c.GetWorkspace(t.Context(), created.ID)
	require.NoError(t, err)
	require.EqualValues(t, 2, accepted.Authority.Revision)
	require.EqualValues(t, 1, puts.Load(), "lost acknowledgement must not cause a duplicate update")
	local, err := os.ReadFile(config.GlobalConfigData())
	require.NoError(t, err)
	require.Contains(t, string(local), "synthetic-second")
	source, err := os.ReadFile(configFile)
	require.NoError(t, err)
	require.Contains(t, string(source), "synthetic-first")

	reject.Store(true)
	_, err = w.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: owner.ProviderID, Model: "two"}, owner)
	require.ErrorContains(t, err, "acknowledgement is pending")
	noChangeDeadline := time.After(100 * time.Millisecond)
assertNoChange:
	for {
		select {
		case event := <-events:
			_, changed := event.Payload.(pubsub.Event[proto.ConfigChanged])
			require.False(t, changed, "rejected runtime published ConfigChanged")
		case <-noChangeDeadline:
			break assertNoChange
		}
	}
	require.Equal(t, "one", w.Config().Models[config.SelectedModelTypeLarge].Model, "rejected state must not masquerade as accepted")
	accepted, err = c.GetWorkspace(t.Context(), created.ID)
	require.NoError(t, err)
	require.EqualValues(t, 2, accepted.Authority.Revision)
	beforeDisplayPuts := puts.Load()
	require.NoError(t, w.SetCompactMode(config.ScopeGlobal, true))
	require.Equal(t, beforeDisplayPuts, puts.Load(), "display changes must not publish a pending provider selection")
	require.True(t, w.Config().Options.TUI.CompactMode)
	require.Equal(t, "one", w.Config().Models[config.SelectedModelTypeLarge].Model)
	reject.Store(false)
	state, err := w.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, config.SelectedModel{Provider: owner.ProviderID, Model: "two"}, owner)
	require.NoError(t, err)
	require.NoError(t, w.UpdateAgentModel(context.Background(), state))
	require.Equal(t, "two", w.Config().Models[config.SelectedModelTypeLarge].Model)
	accepted, err = c.GetWorkspace(t.Context(), created.ID)
	require.NoError(t, err)
	require.EqualValues(t, 3, accepted.Authority.Revision)
	// Disabling a selection is a complete revision, not an invalid candidate
	// that silently leaves the previous credential active remotely.
	require.NoError(t, w.SetProviderDisabled(config.ScopeGlobal, owner, true))
	accepted, err = c.GetWorkspace(t.Context(), created.ID)
	require.NoError(t, err)
	require.EqualValues(t, 4, accepted.Authority.Revision)
	provider, _ := accepted.Config.Providers.Get(owner.ProviderID)
	require.True(t, provider.Disable)
	require.NoError(t, w.SetProviderDisabled(config.ScopeGlobal, owner, false))
	received, err := s.Backend().GetWorkspace(created.ID)
	require.NoError(t, err)
	active, _ := received.Cfg.Config().Providers.Get(owner.ProviderID)
	require.False(t, active.Disable)
	require.Empty(t, active.APIKey)
	activeBinding, activeRelayed := received.Cfg.RuntimeSnapshot().ClientProviderRelayed(owner.ProviderID)
	require.True(t, activeRelayed)
	require.NotEmpty(t, activeBinding.CredentialID)
	require.NoError(t, w.InitCoderAgent(t.Context()))
	coordinator := received.CurrentAgentCoordinator()
	require.NotNil(t, coordinator)
	require.Equal(t, owner.ProviderID, coordinator.Model().ModelCfg.Provider)
	additionalOwner, ok := w.Config().ProviderOwner("additional-client-provider")
	require.True(t, ok)
	_, alreadyPresent := received.Cfg.Config().Providers.Get(additionalOwner.ProviderID)
	require.False(t, alreadyPresent)
	additionalModel, err := w.GetDefaultSmallModel(additionalOwner.ProviderID)
	require.NoError(t, err)
	require.Equal(t, "additional", additionalModel.Model)
	_, err = w.UpdatePreferredModel(config.ScopeGlobal, config.SelectedModelTypeLarge, additionalModel, additionalOwner)
	require.NoError(t, err)
	added, found := received.Cfg.Config().Providers.Get(additionalOwner.ProviderID)
	require.True(t, found)
	require.Empty(t, added.APIKey)
	addedBinding, addedRelayed := received.Cfg.RuntimeSnapshot().ClientProviderRelayed(additionalOwner.ProviderID)
	require.True(t, addedRelayed)
	require.NotEmpty(t, addedBinding.CredentialID)
	require.Equal(t, additionalOwner.ProviderID, coordinator.Model().ModelCfg.Provider)
	seenSurfaces := map[string]bool{}
	for _, surface := range config.ProviderSurfaces(received.Cfg.Config()) {
		require.False(t, seenSurfaces[surface.ID], "provider surface %q is duplicated after incremental definition synchronization", surface.ID)
		seenSurfaces[surface.ID] = true
	}

	// A synthetic Codex bundle supplies the account and OAuth endpoint policy.
	t.Setenv("CRUX_PROVIDER_PROFILE", "plugin-compat")
	oauthConfig := t.TempDir()
	oauthData := t.TempDir()
	t.Setenv("CRUX_GLOBAL_CONFIG", oauthConfig)
	t.Setenv("CRUX_GLOBAL_DATA", oauthData)
	require.NoError(t, registrytest.Install(t.Context(), oauthData, os.Getenv("CRUX_CACHE_DIR"), *registrytest.Provider("codex").Manifest))
	firstAccount := accounts.Entry{ID: "first", AccessToken: "synthetic-first-account", RefreshToken: "synthetic-first-refresh", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), Raw: json.RawMessage(`{"account_id":"first-remote"}`)}
	secondAccount := accounts.Entry{ID: "second", AccessToken: "synthetic-second-account", RefreshToken: "synthetic-second-refresh", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), Raw: json.RawMessage(`{"account_id":"second-remote"}`)}
	require.NoError(t, accounts.Save(t.Context(), accounts.ProviderCodex, secondAccount))
	require.NoError(t, accounts.Save(t.Context(), accounts.ProviderCodex, firstAccount))
	require.NoError(t, os.WriteFile(filepath.Join(oauthConfig, "crux.json"), []byte(`{"providers":{"codex":{"plugin":{"id":"test.codex","version":"1.1.0"},"owner":{"type":"plugin","construction":"integrated-codex","compatibility_adapter":"integrated-codex"},"models":[{"id":"fixture-model","name":"Fixture"}]}},"models":{"large":{"provider":"codex","model":"fixture-model"},"small":{"provider":"codex","model":"fixture-model"}}}`), 0o600))
	// ScopeGlobal mutations write the data overlay. Keep the initial credential
	// there too, so logout removes it without exposing a lower-layer key.
	require.NoError(t, os.WriteFile(filepath.Join(oauthData, "crux.json"), []byte(`{"providers":{"codex":{"api_key":"synthetic-first-account"}}}`), 0o600))
	oauthStore, err := config.Load(t.TempDir(), t.TempDir(), false)
	require.NoError(t, err)
	oauthProposal, err := oauthStore.CollectRemoteRuntime(t.Context(), 1)
	require.NoError(t, err)
	oauthClient, err := client.NewAuthenticatedClient(t.TempDir(), connection.Connection{Address: "tcp://" + strings.TrimPrefix(hs.URL, "https://"), ServerCertificate: serverCode, Client: identity})
	require.NoError(t, err)
	oauthClient.SetLocalRuntimeStore(oauthStore)
	oauthCreated, err := oauthClient.CreateWorkspace(t.Context(), proto.Workspace{Path: t.TempDir(), AuthorityMode: "client", Runtime: &oauthProposal})
	require.NoError(t, err)
	oauthWorkspace := workspace.NewClientWorkspace(oauthClient, *oauthCreated)
	t.Cleanup(oauthWorkspace.Shutdown)
	registration, ok := oauthStore.ProviderRegistration("codex")
	require.True(t, ok)
	require.NoError(t, oauthWorkspace.InitCoderAgent(t.Context()))
	readAuthenticationAccounts := func() providerauth.AccountsState {
		snapshot, err := oauthWorkspace.ProviderAuthentication(t.Context())
		require.NoError(t, err)
		publicOwner := providerauth.PublicOwner(registration.Owner())
		found := false
		for _, status := range snapshot.Providers {
			if status.Owner == publicOwner {
				found = true
				break
			}
		}
		require.True(t, found, "the initiating owner must come from current authentication status")
		target := providerauth.Target{WorkspaceID: snapshot.WorkspaceID, Generation: snapshot.Generation, Owner: publicOwner}
		state, err := oauthWorkspace.ProviderAccounts(t.Context(), target)
		require.NoError(t, err)
		require.Equal(t, target, state.Target)
		return state
	}
	initialAccounts := readAuthenticationAccounts()
	require.Len(t, initialAccounts.Accounts, 2)
	require.Contains(t, []string{initialAccounts.Accounts[0].ID, initialAccounts.Accounts[1].ID}, secondAccount.ID)
	selectedModels := oauthWorkspace.Config().Models
	beforeSwitch := puts.Load()
	switchRequest := providerauth.SwitchRequest{OperationID: strings.Repeat("a", 32), Target: initialAccounts.Target, AccountID: secondAccount.ID}
	switched, err := oauthWorkspace.SwitchProviderAccount(t.Context(), switchRequest)
	require.NoError(t, err)
	require.NoError(t, switched.ValidateSwitch(switchRequest))
	require.NotNil(t, switched.Change)
	require.Equal(t, secondAccount.ID, switched.Change.Current.Status.ActiveAccountID)
	require.Equal(t, selectedModels, oauthWorkspace.Config().Models)
	require.Equal(t, beforeSwitch+1, puts.Load(), "the typed switch must publish exactly once after both local account writes")
	oauthReceiver, err := s.Backend().GetWorkspace(oauthCreated.ID)
	require.NoError(t, err)
	_, ok = oauthReceiver.Cfg.EphemeralAccount(registration.Owner())
	require.False(t, ok, "relayed OAuth account must not be stored on server")
	relayedBinding, relayed := oauthReceiver.Cfg.RuntimeSnapshot().ClientProviderRelayed(registration.Owner().ProviderID)
	require.True(t, relayed)
	require.Equal(t, config.AuthKindOAuthAccount, relayedBinding.AuthKind)
	require.Equal(t, secondAccount.ID, relayedBinding.AccountID)
	require.Equal(t, accounts.CredentialID(secondAccount), relayedBinding.CredentialID)
	priorAccounts, err := accounts.List(t.Context(), registration.AccountNamespace)
	require.NoError(t, err)
	require.Len(t, priorAccounts, 2)
	for _, entry := range priorAccounts {
		if entry.ID != firstAccount.ID {
			continue
		}
		require.Equal(t, firstAccount.AccessToken, entry.AccessToken)
		require.Equal(t, firstAccount.RefreshToken, entry.RefreshToken)
		require.Equal(t, firstAccount.ExpiresAt, entry.ExpiresAt)
		require.JSONEq(t, string(firstAccount.Raw), string(entry.Raw))
	}
	beforeRefresh := puts.Load()
	beforeRevision := oauthReceiver.Cfg.RemoteAuthority().Revision
	beforeRefreshAuthority := oauthWorkspace.AcceptedAuthority()
	require.NotNil(t, beforeRefreshAuthority)
	loseAck.Store(true)
	require.NoError(t, oauthWorkspace.RefreshOAuthToken(t.Context(), config.ScopeGlobal, registration.Owner()))
	require.EqualValues(t, 1, exchanges.Load())
	require.Equal(t, beforeRefresh+1, puts.Load())
	require.Equal(t, beforeRevision+1, oauthReceiver.Cfg.RemoteAuthority().Revision)
	_, ok = oauthReceiver.Cfg.EphemeralAccount(registration.Owner())
	require.False(t, ok, "relayed rotated OAuth account must not be stored on server")
	persisted, err := accounts.Active(t.Context(), registration.AccountNamespace)
	require.NoError(t, err)
	require.Equal(t, secondAccount.ID, persisted.ID)
	require.Equal(t, "synthetic-rotated-refresh", persisted.RefreshToken)
	require.JSONEq(t, string(secondAccount.Raw), string(persisted.Raw))
	relayedRotated, relayed := oauthReceiver.Cfg.RuntimeSnapshot().ClientProviderRelayed(registration.Owner().ProviderID)
	require.True(t, relayed)
	require.Equal(t, config.AuthKindOAuthAccount, relayedRotated.AuthKind)
	require.Equal(t, persisted.ID, relayedRotated.AccountID)
	require.Equal(t, accounts.CredentialID(*persisted), relayedRotated.CredentialID)
	localProvider, _ := oauthStore.Config().Providers.Get("codex")
	require.Equal(t, persisted.Token(), localProvider.OAuthToken)
	overlay, err := os.ReadFile(filepath.Join(oauthData, "crux.json"))
	require.NoError(t, err)
	require.Contains(t, string(overlay), "synthetic-rotated-refresh")
	// Request before subscription so successful delivery requires replay of
	// receiver state, then feed a duplicate event to the same client handler.
	admitted := oauthReceiver.Cfg.RuntimeSnapshot()
	type refreshResult struct {
		snapshot config.RuntimeSnapshot
		err      error
	}
	refreshResults := make(chan refreshResult, 1)
	refreshCtx, cancelRefresh := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancelRefresh()
	go func() {
		snapshot, err := oauthReceiver.Cfg.RequestClientRefresh(refreshCtx, admitted, registration.Owner())
		refreshResults <- refreshResult{snapshot, err}
	}()
	require.Eventually(t, func() bool { return len(oauthReceiver.Cfg.PendingClientRefreshes()) == 1 }, time.Second, 10*time.Millisecond)
	_, err = oauthClient.SubscribeEvents(refreshCtx, oauthCreated.ID, *beforeRefreshAuthority)
	require.ErrorContains(t, err, "different accepted runtime", "a lost reply cannot make the previous attachment current")
	refreshAuthority := oauthWorkspace.AcceptedAuthority()
	require.NotNil(t, refreshAuthority)
	require.Equal(t, beforeRevision+1, refreshAuthority.Revision)
	refreshEvents, err := oauthClient.SubscribeEvents(refreshCtx, oauthCreated.ID, *refreshAuthority)
	require.NoError(t, err)
	loseCompletion.Store(true)
	for {
		select {
		case event := <-refreshEvents:
			if oauthWorkspace.HandleClientRefreshEvent(refreshCtx, event) {
				require.True(t, oauthWorkspace.HandleClientRefreshEvent(refreshCtx, event))
				goto waitingForRefresh
			}
		case <-refreshCtx.Done():
			t.Fatal("pending refresh was not replayed over TLS")
		}
	}
waitingForRefresh:
	var automatic refreshResult
	select {
	case automatic = <-refreshResults:
		require.NoError(t, automatic.err)
	case <-refreshCtx.Done():
		t.Fatal("automatic refresh did not complete")
	}
	require.Eventually(t, func() bool { return completions.Load() == 2 }, 3*time.Second, 10*time.Millisecond)
	require.EqualValues(t, 2, exchanges.Load(), "duplicate events and a lost completion response must not repeat the automatic exchange")
	_, ok = automatic.snapshot.EphemeralAccount(registration.Owner())
	require.False(t, ok, "relayed auto-rotated OAuth account must not be stored on server")
	require.Equal(t, beforeRevision+2, automatic.snapshot.RemoteAuthority().Revision)
	persisted, err = accounts.Active(t.Context(), registration.AccountNamespace)
	require.NoError(t, err)
	require.Equal(t, "synthetic-auto-refresh", persisted.RefreshToken)
	relayedAuto, relayed := automatic.snapshot.ClientProviderRelayed(registration.Owner().ProviderID)
	require.True(t, relayed)
	require.Equal(t, config.AuthKindOAuthAccount, relayedAuto.AuthKind)
	require.Equal(t, persisted.ID, relayedAuto.AccountID)
	require.Equal(t, accounts.CredentialID(*persisted), relayedAuto.CredentialID)
	currentAccounts := readAuthenticationAccounts()
	logoutRequest := providerauth.LogoutRequest{OperationID: strings.Repeat("b", 32), Target: currentAccounts.Target}
	beforeLogout := puts.Load()
	loggedOut, err := oauthWorkspace.LogoutProvider(t.Context(), logoutRequest)
	require.NoError(t, err)
	require.NoError(t, loggedOut.ValidateLogout(logoutRequest))
	require.NotNil(t, loggedOut.Change)
	require.Empty(t, loggedOut.Change.Current.Accounts)
	require.Equal(t, selectedModels, oauthWorkspace.Config().Models)
	require.Equal(t, beforeLogout+1, puts.Load(), "the typed logout must publish exactly once")
	_, hasAccount := oauthReceiver.Cfg.EphemeralAccount(registration.Owner())
	require.False(t, hasAccount)
	require.ErrorContains(t, oauthReceiver.Cfg.RuntimeSnapshot().ClientProviderUnavailable("codex"), "has no credential")
	selectedProvider, _ := oauthReceiver.Cfg.Config().Providers.Get("codex")
	require.Empty(t, selectedProvider.APIKey)
	require.Nil(t, selectedProvider.OAuthToken)
	localAccount, err := accounts.Active(t.Context(), registration.AccountNamespace)
	require.NoError(t, err)
	require.Nil(t, localAccount)

	// Persist a session before actual TLS stream loss. The server's resolved
	// certificate directory must not be treated as a fresh data root on recovery.
	savedSession, err := w.CreateSession(t.Context(), "Retained client history")
	require.NoError(t, err)
	// A public config refresh drops the private SDK fields. Recovery must still
	// use the authority controller, not the redacted cached Workspace.
	publicEvents := make(chan any, 1)
	publicEvents <- pubsub.Event[proto.ConfigChanged]{Payload: proto.ConfigChanged{WorkspaceID: created.ID}}
	close(publicEvents)
	w.ConsumeEventsForTest(publicEvents, nil)
	require.NoError(t, store.SetProviderAPIKey(config.ScopeGlobal, additionalOwner.ProviderID, config.ProviderAPIKeyCredential{Owner: additionalOwner, APIKey: "synthetic-recollected-after-loss"}))
	seenSurfaces = map[string]bool{}
	for _, surface := range config.ProviderSurfaces(received.Cfg.Config()) {
		require.False(t, seenSurfaces[surface.ID], "provider surface %q changed after unrelated provider installation", surface.ID)
		seenSurfaces[surface.ID] = true
	}
	recollected, err := store.CollectRemoteRuntime(t.Context(), w.AcceptedAuthority().Revision+1)
	require.NoError(t, err)
	seenProviders := map[string]bool{}
	for _, definition := range recollected.Providers {
		require.False(t, seenProviders[definition.Config.ID], "recovery provider %q is duplicated", definition.Config.ID)
		seenProviders[definition.Config.ID] = true
	}
	t.Cleanup(workspace.SetChannelBackoffForTest(5*time.Millisecond, 25*time.Millisecond))
	done := make(chan struct{})
	go func() { w.RunSubscriptionForTest(func(tuiloop.Msg) {}); close(done) }()
	require.Eventually(t, func() bool { return received.ConnectedClients() == 1 }, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, c.DeleteWorkspace(t.Context(), created.ID))
	hs.closeChannelConnections()
	var serverRecovered *proto.Workspace
	require.Eventually(t, func() bool {
		for _, candidate := range s.Backend().ListWorkspacesForPrincipal(capabilities.Principal) {
			if candidate.Path == created.Path && candidate.ID != created.ID {
				copy := candidate
				serverRecovered = &copy
				return true
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond)
	seenSurfaces = map[string]bool{}
	for _, surface := range serverRecovered.ProviderSurfaces {
		require.False(t, seenSurfaces[surface.ID], "server recovery surface %q is duplicated", surface.ID)
		seenSurfaces[surface.ID] = true
	}
	require.Eventually(t, func() bool { return w.WorkspaceIDForTest() != created.ID }, 10*time.Second, 20*time.Millisecond)
	recovered, err := c.GetWorkspace(t.Context(), w.WorkspaceIDForTest())
	require.NoError(t, err)
	require.Equal(t, created.DataDir, recovered.DataDir)
	require.Equal(t, canonicalDataRoot, recovered.RequestedDataDir)
	recoveredReceiver, err := s.Backend().GetWorkspace(recovered.ID)
	require.NoError(t, err)
	recoveredProvider, ok := recoveredReceiver.Cfg.Config().Providers.Get(additionalOwner.ProviderID)
	require.True(t, ok)
	require.Empty(t, recoveredProvider.APIKey, "server must not retain client API key after recovery")
	relayedRecovered, relayed := recoveredReceiver.Cfg.RuntimeSnapshot().ClientProviderRelayed(additionalOwner.ProviderID)
	require.True(t, relayed)
	require.Equal(t, config.AuthKindAPIKey, relayedRecovered.AuthKind)
	require.NotEmpty(t, relayedRecovered.CredentialID)
	history, err := w.ListSessions(t.Context())
	require.NoError(t, err)
	foundSession := false
	for _, entry := range history {
		if entry.ID == savedSession.ID {
			foundSession = true
		}
	}
	require.True(t, foundSession, "recovery must restore the same history store")
	w.Shutdown()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("recovery subscription did not stop")
	}
}
