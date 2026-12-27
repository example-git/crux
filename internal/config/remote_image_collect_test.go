package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/example-git/crux/internal/env"
	"github.com/example-git/crux/internal/providerplugin"
	"github.com/example-git/crux/internal/providerplugin/manifest"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/stretchr/testify/require"
)

func installTestImageBundle(t *testing.T, root string, value manifest.ImageManifest) (providerplugin.ImageOwner, providerplugin.TransportBundle) {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	source := filepath.Join(root, "image-src-"+value.ID)
	require.NoError(t, os.MkdirAll(source, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(source, "manifest.json"), data, 0o600))
	manager, err := providerplugin.NewManager(t.Context(), providerplugin.DefaultPaths(filepath.Join(root, "img-data-"+value.ID), filepath.Join(root, "img-cache-"+value.ID)))
	require.NoError(t, err)
	defer manager.Close()
	_, err = manager.Install(t.Context(), providerplugin.InstallRequest{Source: source, Trust: true})
	require.NoError(t, err)
	owner, err := manager.CaptureImageOwner(value.Backend)
	require.NoError(t, err)
	bundles, err := manager.ExportRegisteredBundles(manager.Snapshot().Revision, map[string]string{owner.PluginID: owner.Digest})
	require.NoError(t, err)
	require.Len(t, bundles, 1)
	return owner, bundles[0]
}

func TestCollectRemoteRuntimeSkipsUninstalledAndStaleImagePlugins(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	store, _, _, _ := setupReloadPluginStore(t)
	snap := store.RuntimeSnapshot()
	_, actualOwner, err := snap.clientProviderDefinitionRaw("example-echo")
	require.NoError(t, err)

	staleOwner := actualOwner
	staleOwner.ManifestVersion = "0.0.1"

	uninstalledCodexImages := providerplugin.ImageOwner{
		Backend:  "codex",
		PluginID: "private.codex.images",
		Version:  "1.0.0",
		Digest:   strings.Repeat("1", 64),
	}
	uninstalledFlowImages := providerplugin.ImageOwner{
		Backend:  "flow",
		PluginID: "private.flow.images",
		Version:  "1.0.0",
		Digest:   strings.Repeat("2", 64),
	}

	next := store.Config().cloneForWrite()
	next.Images = &ImageConfiguration{
		Preferred: []providerplugin.ImageOwner{uninstalledCodexImages, uninstalledFlowImages},
		Providers: map[string]ImageProviderConfiguration{
			"codex": {
				Owner:       uninstalledCodexImages,
				Credentials: map[string]providerregistry.RegistrationOwner{"account": staleOwner},
			},
			"flow": {
				Owner:           uninstalledFlowImages,
				BrowserProfiles: map[string]string{"browser": strings.Repeat("b", 64)},
			},
		},
	}
	store.setConfig(next)

	proposal, err := store.CollectRemoteRuntime(t.Context(), 1)
	require.NoError(t, err)
	require.Nil(t, proposal.Images, "uninstalled image plugins must be omitted from remote runtime proposals")
	require.Empty(t, proposal.ImageBrowserCredentials)
	require.Empty(t, proposal.ImageClientIdentities)
	require.Len(t, proposal.Credentials, 1)
	require.True(t, proposal.Credentials[0].ClientRelay, "LLM provider must remain client-relayed when referencing image plugin is uninstalled")
	require.Empty(t, proposal.Credentials[0].APIKey)
	require.Nil(t, proposal.Credentials[0].Account)
	require.Nil(t, proposal.Credentials[0].OAuthToken)

	root := t.TempDir()
	_, err = CompileRemoteRuntime(root, filepath.Join(root, "remote"), false, proposal, strings.Repeat("a", 64), SnapshotEnvironment())
	require.NoError(t, err)

	// Ensure PrepareAuthenticationReconciliation also skips uninstalled image plugins
	// whose Owner is non-zero and not captured in providerScan.bundles.
	f := newAuthenticationMutationFixture(t, ScopeWorkspace, false)
	recCfg := f.store.Config().cloneForWrite()
	staleAuthOwner := f.owner
	staleAuthOwner.ManifestVersion = "0.0.1"
	recCfg.Images = &ImageConfiguration{
		Preferred: []providerplugin.ImageOwner{uninstalledCodexImages},
		Providers: map[string]ImageProviderConfiguration{
			"codex": {
				Owner:       uninstalledCodexImages,
				Credentials: map[string]providerregistry.RegistrationOwner{"account": staleAuthOwner},
			},
		},
	}
	f.store.setConfig(recCfg)
	_, err = f.store.PrepareAuthenticationReconciliation(t.Context(), f.capture(t), f.owner, AuthenticationReconciliationEffect{AccountID: "first"})
	require.NoError(t, err)
}

func TestCollectRemoteRuntimeRetainsInstalledImagePluginAndDropsBrokenSibling(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("TEST_IMG_KEY", "synthetic-img-secret")

	store, _, _, _ := setupReloadPluginStore(t)
	snap := store.RuntimeSnapshot()
	_, actualOwner, err := snap.clientProviderDefinitionRaw("example-echo")
	require.NoError(t, err)

	// Simulate a previous ManifestVersion stored inside images.providers.*.credentials.
	staleOwner := actualOwner
	staleOwner.ManifestVersion = "0.0.1"

	root := t.TempDir()
	validManifest := manifest.ImageManifest{
		PluginType: manifest.PluginTypeImageProvider, ManifestVersion: 1, ID: "test.valid-images", Version: "1.0.0", Name: "Valid images", Description: "Valid image plugin",
		Publisher: manifest.Publisher{ID: "test", Name: "Test"}, Compatibility: manifest.Compatibility{HostAPI: manifest.VersionBounds{Min: 1, Max: 1}},
		Backend: "valid-images", Configuration: manifest.Configuration{Schema: map[string]any{"type": "object", "additionalProperties": false}},
		Credentials: []manifest.ImageCredential{
			{ID: "key", Source: "environment", Environment: "TEST_IMG_KEY"},
			{ID: "access", Source: "provider", Provider: "example-echo"},
		},
		Origins: []manifest.ImageOrigin{{URL: "https://images.example.invalid", Credentials: []string{"key", "access"}}},
		Models:  []manifest.ImageModel{{ID: "model", Name: "Model"}}, DefaultModel: "model",
		Options:  manifest.ImageOptions{Quality: []string{"auto"}, Background: []string{"auto"}, Sizes: []string{"auto"}, OutputExtension: ".png"},
		Limits:   manifest.ImageLimits{Concurrency: 1, Variants: 1, InputImages: 1, InputBytes: 1024, TotalInputBytes: 1024, OutputBytes: 1024, ResponseBytes: 4096, TimeoutSeconds: 10},
		Generate: "generate", VariantMode: "individual",
		Workflows: map[string]manifest.ImageWorkflow{"generate": {Steps: []manifest.ImageStep{{ID: "value", Value: &manifest.ImageValue{Object: map[string]manifest.ImageValue{}}}}, Result: manifest.ImageValue{Array: []manifest.ImageValue{}}}},
	}
	validOwner, validBundle := installTestImageBundle(t, root, validManifest)

	missingEnvManifest := validManifest
	missingEnvManifest.ID = "test.missing-env-images"
	missingEnvManifest.Backend = "missing-env-images"
	missingEnvManifest.Credentials = []manifest.ImageCredential{{ID: "key", Source: "environment", Environment: "DEFINITELY_UNSET_IMG_KEY"}}
	missingEnvManifest.Origins = []manifest.ImageOrigin{{URL: "https://images.example.invalid", Credentials: []string{"key"}}}
	missingEnvOwner, missingEnvBundle := installTestImageBundle(t, root, missingEnvManifest)

	uninstalledOwner := providerplugin.ImageOwner{
		Backend:  "gone",
		PluginID: "test.gone-images",
		Version:  "1.0.0",
		Digest:   strings.Repeat("3", 64),
	}

	next := store.Config().cloneForWrite()
	scan := cloneProviderScan(*next.providerScan)
	if scan.bundles == nil {
		scan.bundles = map[string]providerplugin.TransportBundle{}
	}
	scan.bundles[validBundle.Digest] = validBundle
	scan.bundles[missingEnvBundle.Digest] = missingEnvBundle
	next.providerScan = &scan
	next.Images = &ImageConfiguration{
		Preferred: []providerplugin.ImageOwner{uninstalledOwner, validOwner, missingEnvOwner},
		Providers: map[string]ImageProviderConfiguration{
			uninstalledOwner.Backend: {Owner: uninstalledOwner},
			validOwner.Backend: {
				Owner:       validOwner,
				Credentials: map[string]providerregistry.RegistrationOwner{"access": staleOwner},
			},
			missingEnvOwner.Backend: {Owner: missingEnvOwner},
		},
	}
	store.setConfig(next)

	proposal, err := store.CollectRemoteRuntime(t.Context(), 1)
	require.NoError(t, err)
	require.NotNil(t, proposal.Images)
	require.Equal(t, []providerplugin.ImageOwner{validOwner}, proposal.Images.Preferred)
	require.Len(t, proposal.Images.Providers, 1)
	kept, ok := proposal.Images.Providers[validOwner.Backend]
	require.True(t, ok)
	require.Equal(t, actualOwner, kept.Credentials["access"], "stale provider credential ManifestVersion must be rebound to active owner")
	require.Equal(t, "synthetic-img-secret", proposal.CredentialEnvironment["TEST_IMG_KEY"])

	receiverDir := t.TempDir()
	_, err = CompileRemoteRuntime(receiverDir, filepath.Join(receiverDir, "remote"), false, proposal, strings.Repeat("a", 64), env.NewFromMap(map[string]string{"HOME": receiverDir}))
	require.NoError(t, err)
}
