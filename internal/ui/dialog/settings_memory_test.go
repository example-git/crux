package dialog

import (
	"image"
	"os"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/automemory"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/stretchr/testify/require"
)

func TestMemorySingleLineRowsAndTabs(t *testing.T) {
	t.Parallel()
	s, _ := newSettingsTestDialog(t, SettingsTabMemory)
	s.mem.hoveredRow = 1
	for i := range 3 {
		line := ansi.Strip(s.memoryListRow(32, i, 0, strings.Repeat("長い topic ", 8)))
		require.NotContains(t, line, "\n")
		require.Equal(t, 32, ansi.StringWidth(line))
		require.True(t, strings.HasSuffix(strings.TrimSpace(line), "…"))
	}
	for _, tab := range []int{memoryTabProject, memoryTabConflicts, memoryTabHistory, memoryTabUser} {
		s.HandleMsg(tuiloop.KeyPressMsg{Code: tuiloop.KeyRight})
		require.Equal(t, tab, s.activeMemoryTab())
	}
	for _, width := range []int{42, 120} {
		s.drawMemoryTab(width, 20, 3, 4)
		for _, tab := range []int{memoryTabHistory, memoryTabProject, memoryTabConflicts, memoryTabUser} {
			pt := s.mem.tabSpans[tab].Min
			require.True(t, s.memoryPointerAt(pt.X, pt.Y))
			s.handleMemoryClick(pt.X, pt.Y)
			require.Equal(t, tab, s.activeMemoryTab())
		}
	}
}

func TestSettingsMemoryTabBrowsePinAppliesToMoveAndRender(t *testing.T) {
	t.Setenv("CRUX_DISABLE_AUTO_MEMORY", "")
	t.Setenv("CRUX_AUTO_MEMORY_DIR", "")
	t.Setenv("CRUX_GLOBAL_DATA", t.TempDir())

	workDir := t.TempDir()
	svc := automemory.NewService(workDir)
	_, err := svc.Upsert(t.Context(), automemory.ScopeUser, automemory.Entry{
		File:        "media-rule",
		Name:        "Media rule",
		Description: "Limit scans in media directories",
		Type:        "feedback",
		Content:     "Do not recursively scan Downloads.",
		Source:      automemory.SourceAgent,
	})
	require.NoError(t, err)

	sty := styles.ThemeForProvider("")
	com := &common.Common{
		Styles: &sty,
		Workspace: &settingsTestWorkspace{
			cfg:     &config.Config{Options: &config.Options{}},
			workDir: workDir,
		},
	}

	s := NewSettings(com, SettingsTabMemory)
	msg := s.loadMemoryCmd()()
	act := s.HandleMsg(msg)
	if cmdAct, ok := act.(ActionCmd); ok && cmdAct.Cmd != nil {
		s.HandleMsg(cmdAct.Cmd())
	}

	require.Len(t, s.mem.userOverview.Entries, 1)
	require.Equal(t, "media-rule.md", s.mem.userOverview.Entries[0].File)

	// Render full-screen at standard terminal size without panic or empty body.
	scr := termbuf.NewScreenBuffer(120, 36)
	s.Draw(scr, image.Rect(0, 0, 120, 36))
	rendered := scr.Render()
	require.Contains(t, rendered, "7 Memory")
	require.Contains(t, rendered, "Media rule")
	require.Contains(t, rendered, "Do not recursively scan Downloads.")

	// Pin via 'p'.
	pinAct := s.HandleMsg(tuiloop.KeyPressMsg{Text: "p"})
	cmdAct, ok := pinAct.(ActionCmd)
	require.True(t, ok)
	reloadAct := s.HandleMsg(cmdAct.Cmd())
	if rc, ok := reloadAct.(ActionCmd); ok && rc.Cmd != nil {
		s.HandleMsg(rc.Cmd())
	}
	require.True(t, s.mem.userOverview.Entries[0].Pinned)

	// Edit in $EDITOR flow: start -> modify temp file -> finish.
	editAct := s.HandleMsg(tuiloop.KeyPressMsg{Text: "e"})
	req, ok := editAct.(ActionSettingsEditMemory)
	require.True(t, ok)
	require.FileExists(t, req.TempPath)
	edited := "---\nname: Media rule\ndescription: Limit scans in media directories\ntype: feedback\npinned: true\napplies_to: [\"~/Downloads/**\"]\n---\n\nOnly skip recursive find in Downloads.\n"
	require.NoError(t, os.WriteFile(req.TempPath, []byte(edited), 0o600))
	saveAct := s.HandleMsg(MemoryEditorFinishedMsg{Req: req})
	saveCmd, ok := saveAct.(ActionCmd)
	require.True(t, ok)
	reloadAct = s.HandleMsg(saveCmd.Cmd())
	if rc, ok := reloadAct.(ActionCmd); ok && rc.Cmd != nil {
		s.HandleMsg(rc.Cmd())
	}
	require.Equal(t, []string{"~/Downloads/**"}, s.mem.userOverview.Entries[0].AppliesTo)
	require.True(t, s.mem.userOverview.Entries[0].Excluded)

	// Cycle to History without leaving the user scope.
	s.HandleMsg(tuiloop.KeyPressMsg{Text: "v"})
	s.HandleMsg(tuiloop.KeyPressMsg{Text: "v"})
	require.Equal(t, memoryViewHistory, s.mem.view)
	scr2 := termbuf.NewScreenBuffer(120, 36)
	s.Draw(scr2, image.Rect(0, 0, 120, 36))
	require.Contains(t, scr2.Render(), "media-rule.md")
}
