package dialog

import (
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/internal/ui/common"
)

// QuitID is the identifier for the quit dialog.
const QuitID = "quit"

// Quit represents a confirmation dialog for quitting the application.
type Quit struct {
	com              *common.Common
	selectedNo       bool // true if "No" button is selected
	hoveredButton    int
	buttonCompositor *termstyle.Compositor
	keyMap           struct {
		LeftRight,
		EnterSpace,
		Yes,
		No,
		Tab,
		Close key.Binding
	}
}

var _ Dialog = (*Quit)(nil)

// NewQuit creates a new quit confirmation dialog.
func NewQuit(com *common.Common) *Quit {
	q := &Quit{
		com:        com,
		selectedNo: true,
	}
	q.keyMap.LeftRight = key.NewBinding(
		key.WithKeys("left", "right"),
		key.WithHelp("←/→", "switch options"),
	)
	q.keyMap.EnterSpace = key.NewBinding(
		key.WithKeys("enter", " "),
		key.WithHelp("enter/space", "confirm"),
	)
	q.keyMap.Yes = key.NewBinding(
		key.WithKeys("y", "Y", "ctrl+c"),
		key.WithHelp("y/ctrl+c", "yes"),
	)
	q.keyMap.No = key.NewBinding(
		key.WithKeys("n", "N"),
		key.WithHelp("n/N", "no"),
	)
	q.keyMap.Tab = key.NewBinding(
		key.WithKeys("tab"),
		key.WithHelp("tab", "switch options"),
	)
	q.keyMap.Close = CloseKey
	return q
}

// ID implements [Model].
func (*Quit) ID() string {
	return QuitID
}

// HandleMsg implements [Model].
func (q *Quit) HandleMsg(msg tuiloop.Msg) Action {
	switch msg := msg.(type) {
	case tuiloop.KeyPressMsg:
		switch {
		case key.Matches(msg, q.keyMap.Yes):
			return ActionQuit{}
		case key.Matches(msg, q.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, q.keyMap.LeftRight, q.keyMap.Tab):
			q.selectedNo = !q.selectedNo
		case key.Matches(msg, q.keyMap.EnterSpace):
			if !q.selectedNo {
				return ActionQuit{}
			}
			return ActionClose{}
		case key.Matches(msg, q.keyMap.No, q.keyMap.Close):
			return ActionClose{}
		}
	case tuiloop.MouseClickMsg:
		if msg.Button != termbuf.MouseLeft {
			return nil
		}
		switch common.HitButtonIndex(q.buttonCompositor, msg.X, msg.Y) {
		case 0:
			q.selectedNo = false
			return ActionQuit{}
		case 1:
			q.selectedNo = true
			return ActionClose{}
		}
	case tuiloop.MouseMotionMsg:
		q.hoveredButton = common.HitButtonIndex(q.buttonCompositor, msg.X, msg.Y) + 1
	}

	return nil
}

// Draw implements [Dialog].
func (q *Quit) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	const (
		question    = "Are you sure you want to quit?"
		hintLineOne = "Select Yep, press y, or press ctrl+c again"
		hintLineTwo = "to confirm quitting."
	)
	var (
		baseStyle = q.com.Styles.Dialog.Quit.Content
		hintStyle = q.com.Styles.Dialog.Quit.Hint
	)
	buttonOpts := []common.ButtonOpts{
		{Text: "Yep!", Selected: !q.selectedNo, Hovered: q.hoveredButton == 1, Padding: 3},
		{Text: "Nope", Selected: q.selectedNo, Hovered: q.hoveredButton == 2, Padding: 3},
	}
	buttons := common.ButtonGroup(q.com.Styles, buttonOpts, " ")
	content := baseStyle.Render(
		termstyle.JoinVertical(
			termstyle.Center,
			question,
			"",
			buttons,
			"",
			hintStyle.Render(hintLineOne),
			hintStyle.Render(hintLineTwo),
		),
	)

	frameStyle := q.com.Styles.Dialog.Quit.Frame
	maxWidth := area.Dx() - frameStyle.GetHorizontalBorderSize()
	if maxWidth < termstyle.Width(content) {
		frameStyle = frameStyle.Padding(1, 0)
	}
	view := frameStyle.Render(content)
	viewWidth, viewHeight := termstyle.Size(view)
	center := common.CenterRect(area, min(viewWidth, area.Dx()), min(viewHeight, area.Dy()))
	q.buttonCompositor = common.ButtonHitCompositorForView(q.com.Styles, buttonOpts, view, center.Min.X, center.Min.Y)
	DrawCenter(scr, area, view)
	return nil
}

// ShortHelp implements [help.KeyMap].
func (q *Quit) ShortHelp() []key.Binding {
	return []key.Binding{
		q.keyMap.LeftRight,
		q.keyMap.EnterSpace,
	}
}

// FullHelp implements [help.KeyMap].
func (q *Quit) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{q.keyMap.LeftRight, q.keyMap.EnterSpace, q.keyMap.Yes, q.keyMap.No},
		{q.keyMap.Tab, q.keyMap.Close},
	}
}
