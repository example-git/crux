package config

import (
	"testing"

	"github.com/example-git/crux/foundation/catalog"
	"github.com/stretchr/testify/require"
)

func TestCodexCatalogLitePrecedence(t *testing.T) {
	t.Parallel()
	enabled, disabled := true, false
	pc := ProviderConfig{Models: []catalog.Model{
		{ID: "override", UseResponsesLite: &enabled},
		{ID: "preserve", UseResponsesLite: &enabled},
	}}
	models := mergeCodexCatalog(pc, []codexCatalogRow{
		{ID: "override", UseResponsesLite: &disabled},
		{ID: "preserve"},
		{ID: "unknown"},
	})
	require.Len(t, models, 3)
	require.Equal(t, &disabled, models[0].UseResponsesLite)
	require.NotSame(t, &disabled, models[0].UseResponsesLite)
	require.Equal(t, &enabled, models[1].UseResponsesLite)
	require.NotSame(t, &enabled, models[1].UseResponsesLite)
	require.Nil(t, models[2].UseResponsesLite)
}
