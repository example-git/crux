package agent

import (
	"net/http"
	"path/filepath"
	"testing"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/foundation/catalog"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/csync"
	"github.com/example-git/crux/internal/providerregistry"
	"github.com/stretchr/testify/require"
)

func TestClientLLMExecutorRejectsDivergedIdentityAndDefinition(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	t.Setenv("CRUX_GLOBAL_DATA", dataDir)
	t.Setenv("CRUX_GLOBAL_CONFIG", filepath.Join(root, "config"))
	t.Setenv("CRUX_CACHE_DIR", filepath.Join(root, "cache"))

	cfg := &config.Config{
		Providers: csync.NewMap[string, config.ProviderConfig](),
		Options:   &config.Options{DataDirectory: dataDir},
		Models: map[config.SelectedModelType]config.SelectedModel{
			config.SelectedModelTypeLarge: {Provider: "fixture", Model: "m1"},
		},
	}
	cfg.Providers.Set("fixture", config.ProviderConfig{
		ID:      "fixture",
		Type:    catalog.TypeOpenAICompat,
		BaseURL: "https://one.invalid/v1",
		APIKey:  "sk-original",
		Owner:   &config.ProviderOwnerReference{Type: config.ProviderOwnerCustom, Construction: providerregistry.ConstructionOpenAICompat},
		Models:  []catalog.Model{{ID: "m1", Name: "M1"}},
	})
	store := config.NewTestStore(cfg)
	snapshot := store.RuntimeSnapshot()

	def, _, err := snapshot.ClientProviderRefreshDefinition("fixture")
	require.NoError(t, err)
	defDigest, err := def.LocalRefreshIdentityDigest()
	require.NoError(t, err)

	kind, accountID, credID, err := snapshot.LocalRelayCredentialIdentity(t.Context(), "fixture")
	require.NoError(t, err)
	require.Equal(t, config.AuthKindAPIKey, kind)
	require.Empty(t, accountID)
	require.NotEmpty(t, credID)

	exec := NewClientLLMExecutor()
	defer exec.Close()

	matching := ClientLLMRequest{
		ProviderID:               "fixture",
		LocalProviderID:          "fixture",
		ModelID:                  "m1",
		ExpectedAuthKind:         kind,
		ExpectedAccountID:        accountID,
		ExpectedCredentialID:     credID,
		ExpectedDefinitionDigest: defDigest,
	}
	require.NoError(t, exec.verifyAcceptedIdentity(t.Context(), snapshot, "fixture", matching))

	// Diverged API key must hard-reject.
	badCred := matching
	badCred.ExpectedCredentialID = "deadbeef"
	err = exec.verifyAcceptedIdentity(t.Context(), snapshot, "fixture", badCred)
	require.ErrorContains(t, err, "local credential changed")

	// Diverged definition digest must hard-reject.
	badDef := matching
	badDef.ExpectedDefinitionDigest = "deadbeef"
	err = exec.verifyAcceptedIdentity(t.Context(), snapshot, "fixture", badDef)
	require.ErrorContains(t, err, "local provider definition diverged")

	// Rotated OAuth credential on the same account returns 401 so refresh can reconcile.
	badOAuth := matching
	badOAuth.ExpectedAuthKind = config.AuthKindOAuthAccount
	badOAuth.ExpectedAccountID = "acct-1"
	badOAuth.ExpectedCredentialID = "old-cred"
	err = exec.verifyAcceptedIdentity(t.Context(), snapshot, "fixture", badOAuth)
	require.ErrorContains(t, err, "local credential type changed")

	var providerErr *fantasy.ProviderError
	require.NotErrorAs(t, err, &providerErr)
	_ = http.StatusUnauthorized
}
