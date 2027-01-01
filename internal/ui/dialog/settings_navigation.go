package dialog

import (
	"image"
	"strconv"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/styles"
)

type settingsPane struct{ termbuf.Screen }

func paneStyles(scr termbuf.Screen, t *styles.Styles) *styles.Styles {
	if _, embedded := scr.(settingsPane); !embedded {
		return t
	}
	local := *t
	local.Dialog.View = t.Dialog.View.UnsetBorderStyle().UnsetBorderTop().UnsetBorderBottom().UnsetBorderLeft().UnsetBorderRight().Padding(1, 2)
	return &local
}

// SettingsPage maps a navigation destination to its native editor.
type SettingsPage struct {
	Category, Title, PreviewID, DialogID string
	Tab                                  SettingsTab
	ServerTab                            ServerConnectionsTab
}

var globalPages = []SettingsPage{
	{"General", "Preferences", "settings", SettingsID, SettingsTabGeneral, 0},
	{"Providers", "Provider Studio", "provider-studio", ProviderStudioID, 0, 0},
	{"Providers", "Accounts", "settings-accounts", AccountSwitcherID, 0, 0},
	{"Context", "Summarization", "settings-summarization", SettingsID, SettingsTabSummarization, 0},
	{"Context", "Instructions", "instructions", InstructionsID, 0, 0},
	{"Context", "Memory", "settings-memory", SettingsID, SettingsTabMemory, 0},
	{"Agents & Tools", "Tool Policies", "settings-tools", SettingsID, SettingsTabTools, 0},
	{"Agents & Tools", "Agents", "settings-agents", AgentDefinitionsID, 0, 0},
	{"Connections", "Remote Servers", "server-connections", ServerConnectionsID, 0, ServerTabConnections},
	{"Connections", "Workspaces", "server-workspaces", ServerConnectionsID, 0, ServerTabWorkspaces},
	{"Connections", "Local Daemon", "server-daemon", ServerConnectionsID, 0, ServerTabLocalDaemon},
	{"Connections", "Pair Clients", "server-pairing", ServerConnectionsID, 0, ServerTabHostPairing},
	{"Diagnostics", "Usage Statistics", "settings-stats", SettingsID, SettingsTabStats, 0},
	{"Diagnostics", "Storage", "settings-storage", SettingsID, SettingsTabStorage, 0},
	{"Diagnostics", "Recent Errors", "settings-errors", ErrorsID, 0, 0},
}

func GlobalSettingsPages() []SettingsPage { return append([]SettingsPage(nil), globalPages...) }

func (s *Settings) pages() ([]SettingsPage, int) {
	if s.menu != nil {
		pages := make([]SettingsPage, len(s.menu.sections))
		for i, sec := range s.menu.sections {
			category := menuText(sec.Category)
			if category == "" {
				category = menuText(sec.Title)
			}
			pages[i] = SettingsPage{Category: category, Title: menuText(sec.Title), PreviewID: "workspace-settings-" + sec.ID}
		}
		return pages, s.menu.section
	}
	for i, p := range globalPages {
		if p.DialogID == SettingsID && p.Tab == s.tab {
			return globalPages, i
		}
	}
	return globalPages, 0
}

type settingsNavigation struct {
	sidebar    bool
	tabs, rows []termbuf.Rectangle
	hover      image.Point
}

func (n *settingsNavigation) hit(x, y int) int {
	if i := hitFullScreenTab(n.tabs, x, y); i >= 0 {
		return i
	}
	return hitFullScreenTab(n.rows, x, y)
}

func groups(pages []SettingsPage, current int) (categories, sections []int, active, row int) {
	seen := map[string]bool{}
	for i, p := range pages {
		if !seen[p.Category] {
			seen[p.Category] = true
			if p.Category == pages[current].Category {
				active = len(categories)
			}
			categories = append(categories, i)
		}
		if p.Category == pages[current].Category {
			if i == current {
				row = len(sections)
			}
			sections = append(sections, i)
		}
	}
	return
}

func (n *settingsNavigation) input(msg tuiloop.Msg, pages []SettingsPage, current int, numbers bool) (int, bool) {
	if len(pages) == 0 {
		return -1, false
	}
	switch m := msg.(type) {
	case tuiloop.MouseMotionMsg:
		n.hover = image.Pt(m.X, m.Y)
	case tuiloop.MouseClickMsg:
		if m.Button != termbuf.MouseLeft {
			break
		}
		i := n.hit(m.X, m.Y)
		n.sidebar = false
		if i >= 0 {
			return i, true
		}
	case tuiloop.KeyPressMsg:
		cats, sections, c, r := groups(pages, current)
		k := m.String()
		switch k {
		case "tab", "shift+tab":
			step := 1
			if k == "shift+tab" {
				step = -1
			}
			target := cats[(c+step+len(cats))%len(cats)]
			_, next, _, _ := groups(pages, target)
			n.sidebar = len(next) > 1
			return target, true
		case "esc":
			if !n.sidebar && len(sections) > 1 {
				n.sidebar = true
				return -1, true
			}
		case "down", "up", "j", "k":
			if n.sidebar && len(sections) > 1 {
				step := 1
				if k == "up" || k == "k" {
					step = -1
				}
				return sections[(r+step+len(sections))%len(sections)], true
			}
		case "right", "enter":
			if n.sidebar {
				n.sidebar = false
				return -1, true
			}
		default:
			if numbers || n.sidebar {
				if i, err := strconv.Atoi(k); err == nil && i > 0 && i <= len(cats) {
					n.sidebar = false
					return cats[i-1], true
				}
			}
		}
		if n.sidebar && k != "esc" && k != "alt+esc" && k != "ctrl+c" {
			return -1, true
		}
	}
	return -1, false
}

func (n *settingsNavigation) draw(scr termbuf.Screen, a termbuf.Rectangle, t *styles.Styles, pages []SettingsPage, current int, workspace bool) termbuf.Rectangle {
	cats, sections, active, row := groups(pages, current)
	n.tabs = make([]termbuf.Rectangle, len(pages))
	n.rows = make([]termbuf.Rectangle, len(pages))
	drawFullScreenView(scr, a, t.Background, 0, 0, "")
	title := "Global Settings"
	if workspace {
		title = "Workspace Settings"
	}
	hint := "Tab category · Esc sections"
	if n.sidebar {
		hint = "↑↓ section · Enter edit · Esc close"
	} else if len(sections) == 1 {
		hint = "Tab category · Esc close"
	}
	width := max(1, a.Dx()-2)
	line := func(y int, text string) {
		termbuf.NewStyledString(ansi.Truncate(text, width, "…")).Draw(scr, image.Rect(a.Min.X+1, y, a.Max.X-1, y+1))
	}
	if width < 55 {
		hint = "Tab · Esc back"
	}
	hint = t.Dialog.SecondaryText.Padding(0).Render(hint)
	line(a.Min.Y, common.DialogTitle(t, title, max(len(title), width-ansi.StringWidth(hint)-1), t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)+" "+hint)
	y := a.Min.Y + 1
	bar := func(ids []int, selected int, spans []termbuf.Rectangle, category bool) {
		labels := make([]string, len(ids))
		hover := -1
		for i, id := range ids {
			label := pages[id].Title
			if category {
				label = pages[id].Category
				if width < 78 && !workspace {
					label = []string{"General", "Providers", "Context", "Tools", "Servers", "Usage"}[i]
				}
				if width >= 94 && !workspace {
					label = strconv.Itoa(i+1) + " " + label
				}
			}
			labels[i] = label
		}
		// Wrap complete labels so every section remains clickable on compact screens.
		for start := 0; start < len(ids); {
			end, w := start, 0
			for end < len(ids) {
				size := ansi.StringWidth(labels[end]) + 3
				if end > start && w+size > width+1 {
					break
				}
				w += size
				end++
			}
			text, rects := renderFullScreenTabs(t, labels[start:end], selected-start, hover, width, a.Min.X+1, y)
			for j, rect := range rects {
				spans[ids[start+j]] = rect
				if n.hover.In(rect) {
					hover = j
				}
			}
			if hover >= 0 {
				text, _ = renderFullScreenTabs(t, labels[start:end], selected-start, hover, width, a.Min.X+1, y)
				hover = -1
			}
			line(y, text)
			y++
			start = end
		}
	}
	bar(cats, active, n.tabs, true)
	if len(sections) > 1 && a.Dx() < 94 {
		bar(sections, row, n.rows, false)
	}
	line(y, fullScreenDivider(t, width))
	y++
	a.Min.Y = y
	if len(sections) > 1 && a.Dx() >= 94 {
		w := min(25, a.Dx()/5)
		for i, id := range sections {
			rect := image.Rect(a.Min.X+1, y+i, a.Min.X+w, y+i+1)
			n.rows[id] = rect
			style := t.Dialog.NormalItem
			prefix := "  "
			if i == row {
				style = t.Dialog.SelectedItem
				if n.sidebar {
					prefix = "› "
				}
			} else if n.hover.In(rect) {
				style = style.Underline(true)
			}
			termbuf.NewStyledString(style.Width(w-1).Render(ansi.Truncate(prefix+pages[id].Title, w-1, "…"))).Draw(scr, rect)
		}
		termbuf.NewStyledString(t.Dialog.SecondaryText.Padding(0).Render(strings.Repeat("│\n", max(0, a.Dy())))).Draw(scr, image.Rect(a.Min.X+w, y, a.Min.X+w+1, a.Max.Y))
		a.Min.X += w + 1
	}
	return a
}
