package dialog

import (
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/viewport"
	"github.com/example-git/crux/internal/selfupdate"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/version"
)

const UpdateID = "crux-update"

type UpdateDialog struct {
	com                      *common.Common
	result                   selfupdate.Result
	view                     viewport.Model
	width, selected, hovered int
	buttons                  *termstyle.Compositor
}

type UpdateRendered struct {
	owner   *UpdateDialog
	width   int
	content string
}

func NewUpdateDialog(com *common.Common, result selfupdate.Result) *UpdateDialog {
	v := viewport.New()
	v.SetContent("Rendering release notes…")
	return &UpdateDialog{com: com, result: result, view: v, hovered: -1}
}

func (*UpdateDialog) ID() string { return UpdateID }

func (d *UpdateDialog) innerWidth(width int) int {
	return max(1, min(124, width-4)-d.com.Styles.Dialog.View.GetHorizontalFrameSize())
}

func (d *UpdateDialog) RenderNotes(width int) tuiloop.Cmd {
	w := max(1, d.innerWidth(width)-1)
	if d.width == w {
		return nil
	}
	d.width = w
	notes, styles := d.result.Notes, d.com.Styles
	return func() tuiloop.Msg {
		notes := strings.TrimSpace(ansi.Strip(notes))
		if notes == "" {
			notes = "No release notes were published."
		}
		r := common.MarkdownRenderer(styles, w)
		lock := common.LockMarkdownRenderer(r)
		lock.Lock()
		defer lock.Unlock()
		body, err := r.Render(notes)
		if err != nil {
			body = notes
		}
		return UpdateRendered{owner: d, width: w, content: ansi.Hardwrap(strings.Trim(body, "\n"), w, true)}
	}
}

func (d *UpdateDialog) activate(index int) Action {
	switch index {
	case 0:
		return ActionClose{}
	case 1:
		return ActionUpdate{Selected: d.result.Release, Ignore: true}
	case 2:
		if !d.result.Staged {
			return ActionUpdate{Selected: d.result.Release}
		}
	}
	return nil
}

func (d *UpdateDialog) HandleMsg(msg tuiloop.Msg) Action {
	switch v := msg.(type) {
	case UpdateRendered:
		if v.owner == d && v.width == d.width {
			d.view.SetContent(v.content)
		}
		return nil
	case tuiloop.KeyPressMsg:
		if key.Matches(v, CloseKey) {
			return ActionClose{}
		}
		count := 3
		if d.result.Staged {
			count = 2
		}
		switch v.String() {
		case "left", "shift+tab":
			d.selected = (d.selected + count - 1) % count
		case "right", "tab":
			d.selected = (d.selected + 1) % count
		case "enter":
			return d.activate(d.selected)
		case "home":
			d.view.GotoTop()
		case "end":
			d.view.GotoBottom()
		default:
			d.view, _ = d.view.Update(msg)
		}
	case tuiloop.MouseMotionMsg:
		d.hovered = common.HitButtonIndex(d.buttons, v.X, v.Y)
	case tuiloop.MouseClickMsg:
		if v.Button == termbuf.MouseLeft {
			return d.activate(common.HitButtonIndex(d.buttons, v.X, v.Y))
		}
	case common.CoalescedWheelMsg:
		d.view, _ = d.view.Update(tuiloop.MouseWheelMsg(v.Mouse))
	case tuiloop.MouseWheelMsg:
		d.view, _ = d.view.Update(v)
	}
	return nil
}

func (d *UpdateDialog) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	t := d.com.Styles
	w := d.innerWidth(area.Dx())
	labels := []string{"Not now", "Ignore until next update", "Install on exit"}
	status := "Update available"
	if d.result.Staged {
		labels = []string{"Close", "Ignore until next update"}
		status = "Verified · installs on exit"
	}
	opts := make([]common.ButtonOpts, len(labels))
	for i, label := range labels {
		opts[i] = common.ButtonOpts{Text: label, Padding: 1, Selected: i == d.selected, Hovered: i == d.hovered}
	}
	buttons := common.ButtonGroup(t, opts, "    ")
	if termstyle.Width(buttons) > w {
		buttons = common.ButtonGroup(t, opts, "\n\n")
	}
	buttons = termstyle.NewStyle().Width(w).Align(termstyle.Center).Render(buttons)
	header := t.Dialog.TitleText.Render("Crux "+d.result.Tag) + t.Dialog.SecondaryText.Render("  ·  "+status+"  ·  Current: "+version.Version)
	hint := t.Dialog.SecondaryText.Render("↑↓ / PgUp PgDn: scroll · Tab: choose · Enter: select · Esc: close")
	h := max(1, area.Dy()*3/4-t.Dialog.View.GetVerticalFrameSize()-termstyle.Height(buttons)-4)
	d.view.SetWidth(max(1, w-1))
	d.view.SetHeight(h)
	body := d.view.View()
	if n := d.view.TotalLineCount(); n > h {
		body = joinScrollbar(t, body, h, n, h, d.view.YOffset())
	}
	content := strings.Join([]string{ansi.Truncate(header, w, "…"), body, "", ansi.Truncate(hint, w, "…"), "", buttons}, "\n")
	frame := t.Dialog.View.Width(w + t.Dialog.View.GetHorizontalFrameSize()).Render(content)
	center := common.CenterRect(area, min(area.Dx(), termstyle.Width(frame)), min(area.Dy(), termstyle.Height(frame)))
	d.buttons = common.ButtonHitCompositorForView(t, opts, frame, center.Min.X, center.Min.Y)
	DrawCenter(scr, area, frame)
	return nil
}
