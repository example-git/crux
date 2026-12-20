package localaddon

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/compatibility"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/server"
	"github.com/stretchr/testify/require"
)

func TestRemoteCompatibilityBridgeRejectsMissingSavedConnection(t *testing.T) {
	origLookup := codexRemoteConnectionLookup
	codexRemoteConnectionLookup = func(context.Context, string) (connection.Connection, bool, error) {
		return connection.Connection{}, false, nil
	}
	t.Cleanup(func() { codexRemoteConnectionLookup = origLookup })

	origLocal := codexClientFactory
	localCalled := false
	codexClientFactory = func(string) (*client.Client, error) {
		localCalled = true
		return nil, nil
	}
	t.Cleanup(func() { codexClientFactory = origLocal })

	_, err := newCodexNativeBridge(
		t.Context(),
		compatibility.Invocation{Env: []string{RemoteConnectionEnv + "=missing-remote"}},
		compatibility.Request{WorkingDir: t.TempDir()},
	)
	require.ErrorContains(t, err, `saved connection "missing-remote" from CRUX_CONNECTION not found`)
	require.False(t, localCalled, "missing CRUX_CONNECTION must fail explicitly without falling back to local server")
}

func TestRemoteCompatibilityBridgeNegotiatesClientAuthority(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	global := filepath.Join(root, "global")
	require.NoError(t, os.MkdirAll(global, 0o700))
	document := []byte(`{"options":{"disable_default_providers":true},"providers":{"fixture":{"type":"openai-compat","base_url":"https://example.invalid/v1","api_key":"synthetic-settings-key","models":[{"id":"model","default_max_tokens":100}]}},"models":{"large":{"provider":"fixture","model":"model"},"small":{"provider":"fixture","model":"model"}}}`)
	require.NoError(t, os.WriteFile(filepath.Join(global, "crux.json"), document, 0o600))
	base := env.NewFromMap(map[string]string{
		"HOME":                  root,
		"USERPROFILE":           root,
		"AI_CLI_DIR":            filepath.Join(root, "accounts"),
		"CRUX_GLOBAL_CONFIG":    global,
		"CRUX_GLOBAL_DATA":      filepath.Join(root, "data"),
		"CRUX_CACHE_DIR":        filepath.Join(root, "cache"),
		"CRUX_PROVIDER_PROFILE": string(config.ProviderProfileCoreOnly),
	})
	store, err := config.LoadIsolated(root, filepath.Join(root, "workspace"), false, base)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	nativeServer := server.NewServer(store, "unix", "")
	nativeServer.Backend().SetIdleShutdownDelay(time.Hour)
	defer nativeServer.Backend().Shutdown()

	var sawCapabilities atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/runtime-capabilities" {
			sawCapabilities.Store(true)
		}
		nativeServer.Handler().ServeHTTP(w, r)
	})

	socketDir, err := os.MkdirTemp("", "crx-rem-")
	require.NoError(t, err)
	defer func() { require.NoError(t, os.RemoveAll(socketDir)) }()
	socketPath := filepath.Join(socketDir, "native.sock")
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", socketPath)
	require.NoError(t, err)
	httpServer := &http.Server{Handler: handler}
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	defer func() {
		require.NoError(t, httpServer.Close())
		require.ErrorIs(t, <-served, http.ErrServerClosed)
	}()

	origLocal := codexClientFactory
	codexClientFactory = func(string) (*client.Client, error) {
		t.Fatal("local client factory must not be called when CRUX_CONNECTION is set")
		return nil, nil
	}
	t.Cleanup(func() { codexClientFactory = origLocal })

	origLookup := codexRemoteConnectionLookup
	codexRemoteConnectionLookup = func(_ context.Context, name string) (connection.Connection, bool, error) {
		require.Equal(t, "paired-box", name)
		return connection.Connection{Name: name, Address: "unix://" + socketPath}, true, nil
	}
	t.Cleanup(func() { codexRemoteConnectionLookup = origLookup })

	origRemoteFactory := codexRemoteClientFactory
	codexRemoteClientFactory = func(cwd string, _ connection.Connection) (*client.Client, error) {
		return client.NewClient(cwd, "unix", socketPath)
	}
	t.Cleanup(func() { codexRemoteClientFactory = origRemoteFactory })

	origCollector := codexRemoteRuntimeCollector
	codexRemoteRuntimeCollector = func(collectCtx context.Context, c *client.Client, _ bool, revision uint64, _ func(*config.ConfigStore) error, _ ...string) (*config.RemoteRuntimeProposal, error) {
		if c != nil {
			c.SetLocalRuntimeStore(store)
		}
		proposal, collectErr := store.CollectRemoteRuntime(collectCtx, revision)
		if collectErr != nil {
			return nil, collectErr
		}
		return &proposal, nil
	}
	t.Cleanup(func() { codexRemoteRuntimeCollector = origCollector })

	bridge, err := newNativeCompatBridge(
		ctx,
		compatibility.Invocation{Env: []string{RemoteConnectionEnv + "=paired-box", "SECRET_LOCAL_ONLY=1"}},
		compatibility.Request{WorkingDir: root},
	)
	require.NoError(t, err)
	require.True(t, sawCapabilities.Load(), "remote compatibility bridge must negotiate runtime capabilities")
	ws := bridge.base.workspaces[root]
	require.NotNil(t, ws)
	require.NotNil(t, ws.value.Authority)
	require.Equal(t, "client", ws.value.Authority.Mode)
	require.NoError(t, bridge.Close())
}
