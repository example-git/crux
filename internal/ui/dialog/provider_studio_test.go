package dialog

import (
	"path/filepath"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/providertemplates"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/stretchr/testify/require"
)

func TestProviderStudioTabsFilterInstallAndTwoChoiceRemove(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	t.Setenv("CRUX_GLOBAL_DATA", dataDir)
	t.Setenv("CRUX_CACHE_DIR", cacheDir)
	t.Setenv("CRUX_PROVIDER_PROFILE", string(config.ProviderProfilePluginCompat))

	svc := providertemplates.Service{DataDir: dataDir, CacheDir: cacheDir}
	com := common.DefaultCommon(nil)
	studio := NewProviderStudioWithService(com, true, svc)
	require.Equal(t, ProviderStudioID, studio.ID())
	// Onboarding with no non-core providers defaults to Quick Setup.
	require.Equal(t, studioTabQuickSetup, studio.tab)

	// Filter Quick Setup and navigate with ^n / ^N.
	studio.setupFilter.SetValue("openai")
	studio.applySetupFilter()
	require.NotEmpty(t, studio.setupView)
	studio.HandleMsg(tuiloop.KeyPressMsg{Code: 'n', Mod: tuiloop.ModCtrl})
	studio.HandleMsg(tuiloop.KeyPressMsg{Code: 'n', ShiftedCode: 'N', Mod: tuiloop.ModCtrl | tuiloop.ModShift})
	require.Equal(t, 0, studio.setupCursor)

	// Install the selected template via Enter -> async ActionCmd -> ActionProviderStudioReloaded.
	action := studio.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEnter})
	cmdAction, ok := action.(ActionCmd)
	require.True(t, ok)
	require.NotNil(t, cmdAction.Cmd)
	msg := cmdAction.Cmd()
	reloaded, ok := msg.(ActionProviderStudioReloaded)
	require.True(t, ok)
	require.NoError(t, reloaded.Err)
	require.NotEmpty(t, reloaded.ProviderID)

	// Refresh studio with snapshot so the installed template appears in Installed tab.
	snapCmd := studio.RefreshFromReload(reloaded)
	require.NotNil(t, snapCmd)
	studio.HandleMsg(snapCmd())
	require.Equal(t, studioTabInstalled, studio.tab)

	// Select the newly installed provider and press ctrl+x to open two-choice removal confirmation.
	foundIdx := -1
	for i, item := range studio.installedView {
		if item.providerID == reloaded.ProviderID {
			foundIdx = i
			break
		}
	}
	require.GreaterOrEqual(t, foundIdx, 0)
	studio.installedCursor = foundIdx
	studio.HandleMsg(tuiloop.KeyPressMsg{Code: 'x', Mod: tuiloop.ModCtrl})
	require.True(t, studio.confirmRemoveActive)
	require.Equal(t, 0, studio.confirmRemoveChoice)

	// Confirm dialog renders both removal options cleanly at narrow and wide terminal sizes.
	for _, size := range [][2]int{{70, 24}, {140, 42}} {
		scr := termbuf.NewScreenBuffer(size[0], size[1])
		studio.Draw(scr, scr.Bounds())
		rendered := ansi.Strip(scr.Render())
		require.Contains(t, rendered, "Provider Studio")
		if size[0] >= 100 {
			require.Contains(t, rendered, "Remove bundle only")
			require.Contains(t, rendered, "Purge bundle + config + credentials")
		}
	}

	// Cancel confirmation via Esc, then test all 4 tabs render cleanly without panics.
	studio.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyEscape})
	require.False(t, studio.confirmRemoveActive)
	for _, tab := range []studioTab{studioTabInstalled, studioTabQuickSetup, studioTabCustomBuilder, studioTabImportBundle} {
		studio.setTab(tab)
		scr := termbuf.NewScreenBuffer(120, 36)
		studio.Draw(scr, scr.Bounds())
		require.NotEmpty(t, ansi.Strip(scr.Render()))
	}
}
