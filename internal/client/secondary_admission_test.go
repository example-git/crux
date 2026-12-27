package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/proto"
	"github.com/stretchr/testify/require"
)

func testSecondaryProposal(t *testing.T, providerID string) *config.RemoteRuntimeProposal {
	t.Helper()
	prop := config.RemoteRuntimeProposal{
		Version:  config.RemoteRuntimeVersion,
		Revision: 1,
		Providers: []config.RemoteProviderDefinition{
			{
				Config: config.ProviderConfig{
					ID: providerID,
				},
			},
		},
	}
	digest, err := config.RemoteRuntimeDigest(prop)
	require.NoError(t, err)
	prop.Digest = digest
	return &prop
}

func testProviderConfig(ids ...string) *config.Config {
	providers := csync.NewMap[string, config.ProviderConfig]()
	for _, id := range ids {
		providers.Set(id, config.ProviderConfig{ID: id})
	}
	return &config.Config{Providers: providers}
}

func newSecondaryAdmissionTestServer(t *testing.T, principal string, handleCreate func(http.ResponseWriter, *http.Request, proto.CreateWorkspaceRequest)) *httptest.Server {
	t.Helper()
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/runtime-capabilities":
			require.NoError(t, json.NewEncoder(w).Encode(workspaceChannelTestCapabilities(principal)))
		case "/v1/workspaces":
			require.Equal(t, http.MethodPost, r.Method)
			var req proto.CreateWorkspaceRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			handleCreate(w, r, req)
		default:
			http.NotFound(w, r)
		}
	}))
}

func newTestClientForTLSServer(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	return &Client{
		h:        srv.Client(),
		network:  "tcp",
		addr:     strings.TrimPrefix(srv.URL, "https://"),
		clientID: "test",
		secure:   true,
	}
}

func TestSecondaryJoinAdmissionDiagnostics(t *testing.T) {
	primaryPrincipal := strings.Repeat("a", 64)
	secondaryPrincipal := strings.Repeat("b", 64)
	aliasID := "openai@" + secondaryPrincipal[:8]

	t.Run("disjoint-success", func(t *testing.T) {
		srv := newSecondaryAdmissionTestServer(t, secondaryPrincipal, func(w http.ResponseWriter, _ *http.Request, req proto.CreateWorkspaceRequest) {
			require.Len(t, req.Runtime.Providers, 1)
			require.Equal(t, "fixture-b", req.Runtime.Providers[0].Config.ID)
			resp := proto.Workspace{
				ID:     "ws-1",
				Path:   req.Workspace.Path,
				Config: testProviderConfig("fixture-a", "fixture-b"),
				Authority: &config.RemoteAuthority{
					Mode:                 "client",
					Principal:            primaryPrincipal,
					Revision:             2,
					Digest:               "merged-digest",
					AllowSecondaryOwners: true,
					ProviderOwners: map[string]string{
						"fixture-a": primaryPrincipal,
						"fixture-b": secondaryPrincipal,
					},
				},
			}
			require.NoError(t, json.NewEncoder(w).Encode(resp))
		})
		defer srv.Close()

		c := newTestClientForTLSServer(t, srv)
		ws, err := c.CreateWorkspace(t.Context(), proto.Workspace{
			Path:          "/tmp/ws-1",
			AuthorityMode: "client",
			Runtime:       testSecondaryProposal(t, "fixture-b"),
		})
		require.NoError(t, err)
		require.Equal(t, "ws-1", ws.ID)
		require.Equal(t, secondaryPrincipal, ws.Authority.ProviderOwners["fixture-b"])
		require.Equal(t, primaryPrincipal, ws.Authority.Principal)
	})

	t.Run("colliding-namespaced-success", func(t *testing.T) {
		var attempts atomic.Int32
		srv := newSecondaryAdmissionTestServer(t, secondaryPrincipal, func(w http.ResponseWriter, _ *http.Request, req proto.CreateWorkspaceRequest) {
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusConflict)
				require.NoError(t, json.NewEncoder(w).Encode(proto.Error{Message: `secondary client provider "openai" collides with the primary owner`}))
				return
			}
			require.Len(t, req.Runtime.Providers, 1)
			require.Equal(t, aliasID, req.Runtime.Providers[0].Config.ID)
			require.Equal(t, "openai", req.Runtime.Providers[0].LocalProviderID)
			resp := proto.Workspace{
				ID:     "ws-2",
				Path:   req.Workspace.Path,
				Config: testProviderConfig("openai", aliasID),
				Authority: &config.RemoteAuthority{
					Mode:                 "client",
					Principal:            primaryPrincipal,
					Revision:             2,
					Digest:               "merged-digest-2",
					AllowSecondaryOwners: true,
					ProviderOwners: map[string]string{
						"openai": primaryPrincipal,
						aliasID:  secondaryPrincipal,
					},
				},
			}
			require.NoError(t, json.NewEncoder(w).Encode(resp))
		})
		defer srv.Close()

		c := newTestClientForTLSServer(t, srv)
		ws, err := c.CreateWorkspace(t.Context(), proto.Workspace{
			Path:          "/tmp/ws-2",
			AuthorityMode: "client",
			Runtime:       testSecondaryProposal(t, "openai"),
		})
		require.NoError(t, err)
		require.Equal(t, int32(2), attempts.Load())
		require.Equal(t, primaryPrincipal, ws.Authority.Principal)
		require.Equal(t, primaryPrincipal, ws.Authority.ProviderOwners["openai"])
		require.Equal(t, secondaryPrincipal, ws.Authority.ProviderOwners[aliasID])
	})

	t.Run("missing-submitted-provider", func(t *testing.T) {
		srv := newSecondaryAdmissionTestServer(t, secondaryPrincipal, func(w http.ResponseWriter, _ *http.Request, req proto.CreateWorkspaceRequest) {
			resp := proto.Workspace{
				ID:     "ws-3",
				Path:   req.Workspace.Path,
				Config: testProviderConfig("fixture-a"),
				Authority: &config.RemoteAuthority{
					Mode:                 "client",
					Principal:            primaryPrincipal,
					Revision:             2,
					Digest:               "merged-digest-3",
					AllowSecondaryOwners: true,
					ProviderOwners: map[string]string{
						"fixture-a": primaryPrincipal,
					},
				},
			}
			require.NoError(t, json.NewEncoder(w).Encode(resp))
		})
		defer srv.Close()

		c := newTestClientForTLSServer(t, srv)
		_, err := c.CreateWorkspace(t.Context(), proto.Workspace{
			Path:          "/tmp/ws-3",
			AuthorityMode: "client",
			Runtime:       testSecondaryProposal(t, "fixture-b"),
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "is missing submitted provider")
		require.Contains(t, err.Error(), "fixture-b")
		require.Contains(t, err.Error(), secondaryPrincipal)
		require.NotContains(t, err.Error(), "attributed submitted provider")
	})

	t.Run("incorrect-owner-principal", func(t *testing.T) {
		srv := newSecondaryAdmissionTestServer(t, secondaryPrincipal, func(w http.ResponseWriter, _ *http.Request, req proto.CreateWorkspaceRequest) {
			resp := proto.Workspace{
				ID:     "ws-4",
				Path:   req.Workspace.Path,
				Config: testProviderConfig("openai", aliasID),
				Authority: &config.RemoteAuthority{
					Mode:                 "client",
					Principal:            primaryPrincipal,
					Revision:             2,
					Digest:               "merged-digest-4",
					AllowSecondaryOwners: true,
					ProviderOwners: map[string]string{
						"openai": primaryPrincipal,
						aliasID:  primaryPrincipal,
					},
				},
			}
			require.NoError(t, json.NewEncoder(w).Encode(resp))
		})
		defer srv.Close()

		c := newTestClientForTLSServer(t, srv)
		_, err := c.CreateWorkspace(t.Context(), proto.Workspace{
			Path:          "/tmp/ws-4",
			AuthorityMode: "client",
			Runtime:       testSecondaryProposal(t, aliasID),
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "attributed submitted provider")
		require.Contains(t, err.Error(), aliasID)
		require.Contains(t, err.Error(), primaryPrincipal)
		require.Contains(t, err.Error(), secondaryPrincipal)
	})

	t.Run("missing-owner-attribution", func(t *testing.T) {
		srv := newSecondaryAdmissionTestServer(t, secondaryPrincipal, func(w http.ResponseWriter, _ *http.Request, req proto.CreateWorkspaceRequest) {
			resp := proto.Workspace{
				ID:     "ws-5",
				Path:   req.Workspace.Path,
				Config: testProviderConfig("fixture-a", "fixture-b"),
				Authority: &config.RemoteAuthority{
					Mode:                 "client",
					Principal:            primaryPrincipal,
					Revision:             2,
					Digest:               "merged-digest-5",
					AllowSecondaryOwners: true,
				},
			}
			require.NoError(t, json.NewEncoder(w).Encode(resp))
		})
		defer srv.Close()

		c := newTestClientForTLSServer(t, srv)
		_, err := c.CreateWorkspace(t.Context(), proto.Workspace{
			Path:          "/tmp/ws-5",
			AuthorityMode: "client",
			Runtime:       testSecondaryProposal(t, "fixture-b"),
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "attributed submitted provider")
		require.Contains(t, err.Error(), "fixture-b")
		require.Contains(t, err.Error(), "<unattributed>")
		require.Contains(t, err.Error(), secondaryPrincipal)
	})

	t.Run("primary-owner-digest-mismatch-preserved", func(t *testing.T) {
		srv := newSecondaryAdmissionTestServer(t, primaryPrincipal, func(w http.ResponseWriter, _ *http.Request, req proto.CreateWorkspaceRequest) {
			resp := proto.Workspace{
				ID:     "ws-6",
				Path:   req.Workspace.Path,
				Config: testProviderConfig("fixture-a"),
				Authority: &config.RemoteAuthority{
					Mode:                 "client",
					Principal:            primaryPrincipal,
					Revision:             1,
					Digest:               "wrong-digest",
					AllowSecondaryOwners: true,
				},
			}
			require.NoError(t, json.NewEncoder(w).Encode(resp))
		})
		defer srv.Close()

		c := newTestClientForTLSServer(t, srv)
		_, err := c.CreateWorkspace(t.Context(), proto.Workspace{
			Path:          "/tmp/ws-6",
			AuthorityMode: "client",
			Runtime:       testSecondaryProposal(t, "fixture-a"),
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "does not match submitted client authority")
		require.Contains(t, err.Error(), "digest")
	})
}
