package server_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/server"
	"github.com/example-git/crux/internal/stats"
	"github.com/stretchr/testify/require"
)

type relayTestHarness struct {
	srv        *server.Server
	serverCert string
	address    string
	identities map[string]connection.Identity
}

func newRelayTestHarness(t *testing.T, ctx context.Context, root string) *relayTestHarness {
	t.Helper()
	serverCert, err := connection.EnsureServerIdentity(ctx)
	require.NoError(t, err)
	h := &relayTestHarness{
		srv:        server.NewServer(nil, "tcp", "127.0.0.1:0"),
		serverCert: serverCert,
		identities: map[string]connection.Identity{},
	}
	require.NoError(t, h.srv.SetWorkspaceRoots([]string{root}))
	for _, name := range []string{"A", "B"} {
		id, err := connection.NewClientIdentity("relay-client-" + name)
		require.NoError(t, err)
		require.NoError(t, connection.AuthorizeClient(ctx, "relay-client-"+name, id.Certificate))
		h.identities[name] = id
	}
	require.NoError(t, h.srv.EnableNetworkAuth(ctx))
	tlsConfig, err := connection.ServerTLSConfig(ctx)
	require.NoError(t, err)
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	h.address = "tcp://" + listener.Addr().String()
	go func() { _ = h.srv.Serve(tls.NewListener(listener, tlsConfig)) }()
	t.Cleanup(func() {
		_ = h.srv.Close()
		for _, listed := range h.srv.Backend().ListWorkspaces() {
			if ws, err := h.srv.Backend().GetWorkspace(listed.ID); err == nil {
				ws.Shutdown()
			}
		}
	})
	return h
}

func (h *relayTestHarness) client(t *testing.T, name string) *client.Client {
	t.Helper()
	c, err := client.NewAuthenticatedClient("", connection.Connection{
		Name:              "relay-client-" + name,
		Address:           h.address,
		ServerCertificate: h.serverCert,
		Client:            h.identities[name],
	})
	require.NoError(t, err)
	return c
}

func writeClientOpenAICompatConfig(t *testing.T, root, providerID, baseURL, apiKey, modelID string) *config.ConfigStore {
	t.Helper()
	cfgDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	aiDir := filepath.Join(root, "ai-cli")
	for _, dir := range []string{cfgDir, dataDir, cacheDir, aiDir} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	raw, err := json.Marshal(map[string]any{
		"providers": map[string]any{
			providerID: map[string]any{
				"type":     string(catalog.TypeOpenAICompat),
				"api_key":  apiKey,
				"base_url": baseURL,
				"models": []map[string]any{
					{
						"id":                 modelID,
						"name":               "Relay Test Model",
						"context_window":     16384,
						"default_max_tokens": 256,
						"cost_per_1m_in":     2.0,
						"cost_per_1m_out":    4.0,
					},
				},
			},
		},
		"models": map[string]any{
			"large": map[string]string{"provider": providerID, "model": modelID},
			"small": map[string]string{"provider": providerID, "model": modelID},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "crux.json"), raw, 0o600))
	store, err := config.LoadIsolated(root, dataDir, false, env.NewFromMap(map[string]string{
		"HOME":               root,
		"USERPROFILE":        root,
		"AI_CLI_DIR":         aiDir,
		"CRUX_GLOBAL_CONFIG": cfgDir,
		"CRUX_GLOBAL_DATA":   dataDir,
		"CRUX_CACHE_DIR":     cacheDir,
		"XDG_CONFIG_HOME":    cfgDir,
		"XDG_DATA_HOME":      dataDir,
		"XDG_CACHE_HOME":     cacheDir,
	}))
	require.NoError(t, err)
	return store
}

// TestZeroCredentialLLMRelayWireShapeAndStats verifies that:
//  1. Zero API keys cross client -> server in RemoteRuntimeProposal or server config.
//  2. Outbound LLM HTTP requests execute on the client with exact Authorization,
//     User-Agent, custom headers, and integer JSON schema fields preserved.
//  3. Workstation-local remote usage stats ledger captures token/cost totals.
func TestZeroCredentialLLMRelayWireShapeAndStats(t *testing.T) {
	root := remoteOwnershipAcceptanceRoot(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	const clientAPIKey = "sk-zero-cred-client-only-secret-xyz"
	type capturedCall struct {
		auth      string
		userAgent string
		sessionID string
		purpose   string
		body      string
	}
	var mu sync.Mutex
	var calls []capturedCall
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, capturedCall{
			auth:      r.Header.Get("Authorization"),
			userAgent: r.Header.Get("User-Agent"),
			sessionID: r.Header.Get("x-session-id"),
			purpose:   r.Header.Get("x-request-purpose"),
			body:      string(body),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-relay-1","object":"chat.completion","model":"relay-model","choices":[{"index":0,"message":{"role":"assistant","content":"zero-credential relay ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":120,"completion_tokens":30,"total_tokens":150}}`))
	}))
	defer mockLLM.Close()

	h := newRelayTestHarness(t, ctx, root)
	clientRoot := filepath.Join(root, "client-a")
	store := writeClientOpenAICompatConfig(t, clientRoot, "relay-openai", mockLLM.URL+"/v1", clientAPIKey, "relay-model")
	proposal, err := store.CollectRemoteRuntime(ctx, 1)
	require.NoError(t, err)
	proposalBytes, err := json.Marshal(proposal)
	require.NoError(t, err)
	require.NotContains(t, string(proposalBytes), clientAPIKey, "API key must never appear in the wire proposal")
	require.True(t, proposal.Credentials[0].ClientRelay)
	require.Empty(t, proposal.Credentials[0].APIKey)
	require.NotEmpty(t, proposal.Credentials[0].CredentialID)

	c := h.client(t, "A")
	c.SetLocalRuntimeStore(store)
	workdir := filepath.Join(root, "relay-ws")
	require.NoError(t, os.MkdirAll(workdir, 0o700))
	created, err := c.CreateWorkspace(ctx, proto.Workspace{Path: workdir, Runtime: &proposal, AuthorityMode: "client"})
	require.NoError(t, err)
	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	_, err = c.SubscribeEvents(subCtx, created.ID)
	require.NoError(t, err)

	ws, err := h.srv.Backend().GetWorkspace(created.ID)
	require.NoError(t, err)
	serverProvider, ok := ws.Cfg.Config().Providers.Get("relay-openai")
	require.True(t, ok)
	require.Empty(t, serverProvider.APIKey, "server must never hold client API key in memory")

	coord := ws.CurrentAgentCoordinator()
	require.NotNil(t, coord)
	maxTokens := int64(64)
	resp, err := coord.Model().Model.Generate(ctx, fantasy.Call{
		Prompt:          fantasy.Prompt{fantasy.NewUserMessage("ping relay")},
		MaxOutputTokens: &maxTokens,
		UserAgent:       "crux-custom-ua/1.0",
		Headers: map[string]string{
			"x-session-id":      "sess-wire-shape",
			"x-request-purpose": "conversation",
		},
		Tools: []fantasy.Tool{
			fantasy.FunctionTool{
				Name:        "read_chunk",
				Description: "Reads a bounded chunk",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"limit": map[string]any{"type": "integer", "maximum": 4096},
					},
				},
			},
		},
	})
	require.NoError(t, err)
	require.Equal(t, "zero-credential relay ok", resp.Content.Text())

	mu.Lock()
	require.Len(t, calls, 1)
	got := calls[0]
	mu.Unlock()
	require.Equal(t, "Bearer "+clientAPIKey, got.auth)
	require.Equal(t, "crux-custom-ua/1.0", got.userAgent)
	require.Equal(t, "sess-wire-shape", got.sessionID)
	require.Equal(t, "conversation", got.purpose)
	require.Contains(t, got.body, `"maximum":4096`, "integer schema values must survive peer relay unchanged")
	require.Contains(t, got.body, `"max_tokens":64`)

	// Verify workstation-local remote relay stats ledger recorded the call in
	// the client's own isolated workspaces directory (never the server's).
	collected, err := stats.CollectAll(ctx, store.RuntimeSnapshot().CentralizedWorkspacesDir(), "")
	require.NoError(t, err)
	require.GreaterOrEqual(t, collected.Total.TotalPromptTokens, int64(120))
	require.GreaterOrEqual(t, collected.Total.TotalCompletionTokens, int64(30))
	require.Greater(t, collected.Total.TotalCost, 0.0)
}

// TestZeroCredentialMultiuserSameProviderIsolation proves two distinct mTLS
// principals can both contribute their own "openai" provider with distinct
// keys/endpoints to the same shared workspace without collision, and neither
// key ever touches cruxd.
func TestZeroCredentialMultiuserSameProviderIsolation(t *testing.T) {
	root := remoteOwnershipAcceptanceRoot(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	var mu sync.Mutex
	var hitsA, hitsB []string
	mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitsA = append(hitsA, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"a-1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"from-A"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer mockA.Close()
	mockB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitsB = append(hitsB, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"b-1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"from-B"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer mockB.Close()

	h := newRelayTestHarness(t, ctx, root)
	storeA := writeClientOpenAICompatConfig(t, filepath.Join(root, "user-a"), "openai", mockA.URL+"/v1", "sk-secret-user-A", "m")
	storeB := writeClientOpenAICompatConfig(t, filepath.Join(root, "user-b"), "openai", mockB.URL+"/v1", "sk-secret-user-B", "m")

	propA, err := storeA.CollectRemoteRuntime(ctx, 1)
	require.NoError(t, err)
	// Strip collectionSource via JSON round-trip before setting test opt-in.
	rawPropA, err := json.Marshal(propA)
	require.NoError(t, err)
	var copyPropA config.RemoteRuntimeProposal
	require.NoError(t, json.Unmarshal(rawPropA, &copyPropA))
	copyPropA.AllowSecondaryOwners = true
	copyPropA.Digest, err = config.RemoteRuntimeDigest(copyPropA)
	require.NoError(t, err)
	propA = copyPropA

	propB, err := storeB.CollectRemoteRuntime(ctx, 1)
	require.NoError(t, err)

	rawA, _ := json.Marshal(propA)
	rawB, _ := json.Marshal(propB)
	require.NotContains(t, string(rawA), "sk-secret-user-A")
	require.NotContains(t, string(rawB), "sk-secret-user-B")

	clientA := h.client(t, "A")
	clientA.SetLocalRuntimeStore(storeA)
	clientB := h.client(t, "B")
	clientB.SetLocalRuntimeStore(storeB)

	workdir := filepath.Join(root, "shared-ws")
	require.NoError(t, os.MkdirAll(workdir, 0o700))

	createdA, err := clientA.CreateWorkspace(ctx, proto.Workspace{Path: workdir, Runtime: &propA, AuthorityMode: "client"})
	require.NoError(t, err)
	subCtxA, subCancelA := context.WithCancel(ctx)
	defer subCancelA()
	_, err = clientA.SubscribeEvents(subCtxA, createdA.ID)
	require.NoError(t, err)
	createdB, err := clientB.CreateWorkspace(ctx, proto.Workspace{Path: workdir, Runtime: &propB, AuthorityMode: "client"})
	require.NoError(t, err)
	require.Equal(t, createdA.ID, createdB.ID)

	subCtxB, subCancelB := context.WithCancel(ctx)
	_, err = clientB.SubscribeEvents(subCtxB, createdB.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		count, ok := clientA.WorkspaceConnectedClients(createdA.ID)
		return ok && count == 2
	}, 5*time.Second, 20*time.Millisecond)
	subCancelB()
	require.Eventually(t, func() bool {
		count, ok := clientA.WorkspaceConnectedClients(createdA.ID)
		return ok && count == 1
	}, 5*time.Second, 20*time.Millisecond)

	ws, err := h.srv.Backend().GetWorkspace(createdA.ID)
	require.NoError(t, err)
	snap := ws.Cfg.RuntimeSnapshot()
	var aliasedB string
	for id := range snap.Config().Providers.Seq2() {
		if strings.HasPrefix(id, "openai@") {
			aliasedB = id
			break
		}
	}
	require.NotEmpty(t, aliasedB, "secondary principal's colliding provider should be namespaced")

	for _, id := range []string{"openai", aliasedB} {
		p, ok := snap.Config().Providers.Get(id)
		require.True(t, ok)
		require.Empty(t, p.APIKey)
	}

	respA, err := ws.CurrentAgentCoordinator().Model().Model.Generate(ctx, fantasy.Call{
		Prompt: fantasy.Prompt{fantasy.NewUserMessage("hello A")},
	})
	require.NoError(t, err)
	require.Equal(t, "from-A", respA.Content.Text())

	ownerA := snap.ProviderOwnerPrincipal("openai")
	ownerB := snap.ProviderOwnerPrincipal(aliasedB)
	require.NotEmpty(t, ownerA)
	require.NotEmpty(t, ownerB)
	require.NotEqual(t, ownerA, ownerB)
	require.NotNil(t, createdB.Authority)
	require.Equal(t, ownerA, createdB.Authority.ProviderOwners["openai"])
	require.Equal(t, ownerB, createdB.Authority.ProviderOwners[aliasedB])
	defB, _, err := snap.RetainedClientProviderDefinition(aliasedB)
	require.NoError(t, err)
	require.Equal(t, "openai", defB.EffectiveLocalProviderID())

	bindingB, relayedB := snap.ClientProviderRelayed(aliasedB)
	require.True(t, relayedB)
	require.Empty(t, bindingB.APIKey)
	require.NotEmpty(t, bindingB.CredentialID)

	mu.Lock()
	require.Equal(t, []string{"Bearer sk-secret-user-A"}, hitsA)
	require.Empty(t, hitsB)
	mu.Unlock()
}
