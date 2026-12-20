package providertemplates

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/stretchr/testify/require"
)

func TestAllShippedTemplatesAndPresetsValidateAndScanCleanly(t *testing.T) {
	all := All()
	// 4 official APIs + 4 local servers + 26 Catwalk presets = 34 total.
	require.Len(t, all, 34)

	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	t.Setenv("CRUX_GLOBAL_DATA", dataDir)
	t.Setenv("CRUX_CACHE_DIR", cacheDir)
	t.Setenv("CRUX_PROVIDER_PROFILE", string(config.ProviderProfilePluginCompat))
	t.Setenv("CRUX_PROVIDER_PLUGINS", "")

	svc := Service{DataDir: dataDir, CacheDir: cacheDir}
	for _, entry := range all {
		_, err := svc.InstallTemplate(t.Context(), entry, nil)
		require.NoError(t, err, "template %s must install and trust cleanly", entry.ID)
	}

	snap, err := svc.Snapshot(t.Context())
	require.NoError(t, err)
	require.Len(t, snap.Plugins, len(all))
	for _, st := range snap.Plugins {
		require.Equal(t, providerplugin.StateRegistered, st.State, "plugin %s (%s) diagnostics: %+v", st.ID, st.ProviderID, st.Diagnostics)
		if expectedID, expectedVer, expectedDigest, migrated := providerplugin.CanonicalMigratedProviderPreset(st.ProviderID); migrated {
			require.Equal(t, expectedID, st.ID)
			require.Equal(t, expectedVer, st.Version)
			require.Equal(t, expectedDigest, st.Digest, "embedded preset %s must match canonical Catwalk digest", st.ProviderID)
		}
	}

	scan, err := config.FreshProviderScan(t.Context(), &config.Config{Options: &config.Options{}})
	require.NoError(t, err)
	require.Empty(t, scan.LoadIssues)

	// Confirm the native official API templates compiled into the registry with distinct non-colliding IDs.
	for _, id := range []string{"openai-api", "anthropic-api"} {
		reg, ok := scan.Registry.Lookup(id)
		require.True(t, ok, "expected native registration for %s", id)
		require.Empty(t, reg.Aliases, "official API template %s must not claim aliases that could collide with private plugins", id)
	}
	// Confirm every shipped template and embedded preset appears in scan.Providers.
	catalogIDs := make(map[string]bool, len(scan.Providers))
	for _, p := range scan.Providers {
		catalogIDs[string(p.ID)] = true
	}
	for _, entry := range all {
		require.True(t, catalogIDs[entry.ProviderID], "expected provider %s in FreshProviderScan catalog", entry.ProviderID)
	}
}

func TestBuildCustomBundleSupportsAllProtocolsAndRejectsReservedIDs(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	t.Setenv("CRUX_GLOBAL_DATA", dataDir)
	t.Setenv("CRUX_CACHE_DIR", cacheDir)
	t.Setenv("CRUX_PROVIDER_PROFILE", string(config.ProviderProfilePluginCompat))
	t.Setenv("CRUX_PROVIDER_PLUGINS", "")

	svc := Service{DataDir: dataDir, CacheDir: cacheDir}

	for _, tc := range []struct {
		name     string
		spec     CustomProviderSpec
		wantCons providerregistry.Construction
	}{
		{
			name: "openai-compat local",
			spec: CustomProviderSpec{
				Protocol: ProtocolOpenAICompat, Name: "Local Test", BaseURL: "http://127.0.0.1:19999/v1",
				RequireAPIKey: false, ModelIDs: []string{"my-local-model"},
			},
		},
		{
			name: "openai-responses remote",
			spec: CustomProviderSpec{
				Protocol: ProtocolOpenAIResponses, Name: "Custom Responses", BaseURL: "https://responses.example.invalid/v1",
				RequireAPIKey: true, ModelIDs: []string{"resp-1"},
			},
			wantCons: providerregistry.ConstructionOpenAIResponses,
		},
		{
			name: "anthropic-messages remote",
			spec: CustomProviderSpec{
				Protocol: ProtocolAnthropicMessages, Name: "Custom Anthropic", BaseURL: "https://anth.example.invalid",
				RequireAPIKey: true, ModelIDs: []string{"anth-1"},
			},
			wantCons: providerregistry.ConstructionAnthropicMessages,
		},
		{
			name: "gemini-generate-content remote",
			spec: CustomProviderSpec{
				Protocol: ProtocolGeminiContent, Name: "Custom Gemini", BaseURL: "https://gem.example.invalid",
				RequireAPIKey: true, ModelIDs: []string{"gem-1"},
			},
			wantCons: providerregistry.ConstructionGeminiContent,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := svc.InstallCustom(t.Context(), tc.spec, nil)
			require.NoError(t, err)
			require.NotEmpty(t, id)
		})
	}

	// Reserved core/migrated IDs are rejected with actionable error.
	_, err := svc.InstallCustom(t.Context(), CustomProviderSpec{
		Protocol: ProtocolOpenAICompat, Name: "Codex", ProviderID: "codex",
		BaseURL: "https://example.invalid/v1", ModelIDs: []string{"m1"},
	}, nil)
	require.ErrorContains(t, err, "reserved")

	scan, err := config.FreshProviderScan(t.Context(), &config.Config{Options: &config.Options{}})
	require.NoError(t, err)
	require.Empty(t, scan.LoadIssues)
	for _, id := range []string{"custom-responses", "custom-anthropic", "custom-gemini"} {
		_, ok := scan.Registry.Lookup(id)
		require.True(t, ok, "expected registered custom native provider %s", id)
	}
}

func TestProbeOpenAICompatModels(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/models", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "qwen2.5-coder:32b", "context_length": 65536},
				{"id": "llama3.3:latest"},
			},
		})
	}))
	t.Cleanup(srv.Close)

	models, err := ProbeOpenAICompatModels(t.Context(), srv.URL+"/v1", "")
	require.NoError(t, err)
	require.Len(t, models, 2)
	require.Equal(t, "llama3.3:latest", models[0].ID)
	require.Equal(t, "qwen2.5-coder:32b", models[1].ID)
	require.Equal(t, int64(65536), models[1].ContextWindow)
}
