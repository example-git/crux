package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	oauthusage "github.com/example-git/crux/internal/oauth/usage"
	"github.com/stretchr/testify/require"
)

func sidebarFrameText(m *UI) string {
	frame := m.View()
	area := m.layout.sidebar
	lines := strings.Split(frame.Content, "\n")
	var sidebar []string
	for y := area.Min.Y; y < area.Max.Y && y < len(lines); y++ {
		sidebar = append(sidebar, ansi.Strip(ansi.Cut(lines[y], area.Min.X, area.Max.X)))
	}
	return strings.Join(sidebar, "\n")
}

func TestSidebarResourceSpacing(t *testing.T) {
	p, err := NewPreview()
	require.NoError(t, err)
	_, err = p.Render(PreviewOptions{Example: "tool-bash", Model: "dummy-coder", Scenario: "working", Cols: 120, Rows: 100})
	require.NoError(t, err)
	m := p.ui
	lines := strings.Split(m.sidebarContent, "\n")
	for _, id := range []string{"model", "session", "lsp", "mcp", "skills"} {
		row, ok := m.sidebarSectionHeaders[id]
		require.True(t, ok, id)
		require.Empty(t, strings.TrimSpace(ansi.Strip(lines[row+1])), "%s should have one heading gap", id)
		require.NotEmpty(t, strings.TrimSpace(ansi.Strip(lines[row+2])), "%s must not add a second blank row", id)
	}
}

func TestSidebarUsageRemainsVisibleBelowLogo(t *testing.T) {
	for _, rows := range []int{100, 45, 25, 15} {
		t.Run(fmt.Sprint(rows), func(t *testing.T) {
			p, err := NewPreview()
			require.NoError(t, err)
			_, err = p.Render(PreviewOptions{Example: "tool-bash", Model: "dummy-coder", Scenario: "working", Cols: 120, Rows: rows})
			require.NoError(t, err)
			m := p.ui
			m.providerUsage = &oauthusage.Usage{Windows: []oauthusage.Window{{Name: "5h", Percent: 25}, {Name: "weekly", Percent: 60}}}
			// A prior collapsed usage section or collapsed model must not hide
			// provider quota now that it belongs to the header.
			m.sidebarCollapsed = map[string]bool{"model": true, "usage": true}
			frame := sidebarFrameText(m)
			require.Contains(t, frame, "75% left")
			require.Contains(t, frame, "40% left")
			require.NotContains(t, frame, "Provider Usage")
			require.NotContains(t, m.sidebarSectionHeaders, "usage")
			if modelRow := strings.Index(frame, "Model / Context"); modelRow >= 0 {
				require.Less(t, strings.Index(frame, "40% left"), modelRow)
			}
			logoHeight := 0
			if m.sidebarDrawLogo != "" {
				logoHeight = termstyle.Height(m.sidebarDrawLogo)
			}
			click := tuiloop.MouseClickMsg{X: m.layout.sidebar.Min.X + 2, Y: m.layout.sidebar.Min.Y + 1 + logoHeight, Button: termbuf.MouseLeft}
			require.False(t, m.handleSidebarSectionClick(click), "quota rows are not collapsible headings")
			require.False(t, m.handleSidebarLogoClick(click), "quota rows are outside the logo toggle")
			for _, usage := range []*oauthusage.Usage{nil, {}} {
				m.providerUsage = usage
				frame = sidebarFrameText(m)
				require.NotContains(t, frame, "% left")
				require.NotContains(t, frame, "Provider Usage")
			}
		})
	}
}

func TestUsageBarsKeepLongWindowNamesVisible(t *testing.T) {
	m := newTestUI()
	m.providerUsage = &oauthusage.Usage{Windows: []oauthusage.Window{{Name: "A long provider quota window", Percent: 30}, {Name: "週間使用量", Percent: 100}}}
	for _, width := range []int{30, 12, 6} {
		lines := strings.Split(m.usageBars(width, true), "\n")
		require.Len(t, lines, 2)
		require.Contains(t, ansi.Strip(lines[0]), "70%")
		require.Contains(t, ansi.Strip(lines[1]), "0%")
		for _, line := range lines {
			require.LessOrEqual(t, ansi.StringWidth(line), width)
		}
	}
}
