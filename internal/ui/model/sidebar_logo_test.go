package model

import (
	"image"
	"testing"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/stretchr/testify/require"
)

func TestSidebarLogoClickTogglesProviderAndCruxBranding(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.layout.sidebar = image.Rect(10, 5, 42, 35)
	ui.brand = &providerBrand{
		Title:  "CODEX",
		GradA:  termstyle.Color("#111111"),
		GradB:  termstyle.Color("#222222"),
		Accent: termstyle.Color("#333333"),
	}
	ui.sidebarBrandLogoHeight = 6
	ui.cacheSidebarLogo(ui.layout.sidebar.Dx())
	providerLogo := ui.sidebarLogo

	require.Same(t, ui.brand, ui.sidebarBrand())
	require.True(t, ui.handleSidebarLogoClick(tuiloop.MouseClickMsg(tuiloop.Mouse{
		X:      12,
		Y:      7,
		Button: termbuf.MouseLeft,
	})))
	require.True(t, ui.sidebarShowCruxLogo)
	require.Nil(t, ui.sidebarBrand())
	require.NotEqual(t, providerLogo, ui.sidebarLogo)

	require.True(t, ui.handleSidebarLogoClick(tuiloop.MouseClickMsg(tuiloop.Mouse{
		X:      12,
		Y:      7,
		Button: termbuf.MouseLeft,
	})))
	require.False(t, ui.sidebarShowCruxLogo)
	require.Same(t, ui.brand, ui.sidebarBrand())
	require.Equal(t, providerLogo, ui.sidebarLogo)
}

func TestSidebarLogoClickIgnoresUnavailableAndNonLogoClicks(t *testing.T) {
	t.Parallel()

	ui := newTestUI()
	ui.layout.sidebar = image.Rect(10, 5, 42, 35)
	ui.sidebarBrandLogoHeight = 6
	leftClick := tuiloop.MouseClickMsg(tuiloop.Mouse{
		X:      12,
		Y:      7,
		Button: termbuf.MouseLeft,
	})

	require.False(t, ui.handleSidebarLogoClick(leftClick))

	ui.brand = &providerBrand{Title: "CODEX"}
	require.False(t, ui.handleSidebarLogoClick(tuiloop.MouseClickMsg(tuiloop.Mouse{
		X:      12,
		Y:      12,
		Button: termbuf.MouseLeft,
	})))
	require.False(t, ui.handleSidebarLogoClick(tuiloop.MouseClickMsg(tuiloop.Mouse{
		X:      12,
		Y:      7,
		Button: termbuf.MouseRight,
	})))
	require.False(t, ui.sidebarShowCruxLogo)
}
