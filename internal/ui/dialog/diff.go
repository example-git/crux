package dialog

import (
	"fmt"
	"strings"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/foundation/tuiwidgets/help"
	"github.com/example-git/crux/foundation/tuiwidgets/key"
	"github.com/example-git/crux/foundation/tuiwidgets/viewport"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/ui/common"
)

// DiffID is the identifier for the modified-files diff dialog.
const DiffID = "diff"

// DiffFile describes a modified file shown in the Diff modal.
type DiffFile struct {
	Path      string
	Before    string
	After     string
	Created   bool
	Additions int
	Deletions int
}

// Diff displays unified or split diffs for session-modified files.
type Diff struct {
	com           *common.Common
	files         []DiffFile
	selected      int
	fullscreen    bool
	viewport      viewport.Model
	viewportDirty bool

	diffSplitMode        *bool
	defaultDiffSplitMode bool
	diffXOffset          int
	cachedContent        string

	help   help.Model
	keyMap diffKeyMap
}

type diffKeyMap struct {
	Close            key.Binding
	ToggleDiffMode   key.Binding
	ToggleFullscreen key.Binding
	PrevFile         key.Binding
	NextFile         key.Binding
	ScrollUp         key.Binding
	ScrollDown       key.Binding
	PageUp           key.Binding
	PageDown         key.Binding
	ScrollLeft       key.Binding
	ScrollRight      key.Binding
}

func defaultDiffKeyMap() diffKeyMap {
	return diffKeyMap{
		Close: key.NewBinding(
			key.WithKeys("esc", "q"),
			key.WithHelp("esc", "close"),
		),
		ToggleDiffMode: key.NewBinding(
			key.WithKeys("t"),
			key.WithHelp("t", "toggle diff"),
		),
		ToggleFullscreen: key.NewBinding(
			key.WithKeys("f"),
			key.WithHelp("f", "fullscreen"),
		),
		PrevFile: key.NewBinding(
			key.WithKeys("[", "left", "h", "shift+tab"),
			key.WithHelp("[/]", "switch file"),
		),
		NextFile: key.NewBinding(
			key.WithKeys("]", "right", "l", "tab"),
			key.WithHelp("]", "next file"),
		),
		ScrollUp: key.NewBinding(
			key.WithKeys("shift+up", "K", "up", "k"),
			key.WithHelp("↑/↓", "scroll"),
		),
		ScrollDown: key.NewBinding(
			key.WithKeys("shift+down", "J", "down", "j"),
			key.WithHelp("↓", "scroll down"),
		),
		PageUp: key.NewBinding(
			key.WithKeys("pgup", "ctrl+u"),
			key.WithHelp("pgup", "page up"),
		),
		PageDown: key.NewBinding(
			key.WithKeys("pgdown", "ctrl+d"),
			key.WithHelp("pgdn", "page down"),
		),
		ScrollLeft: key.NewBinding(
			key.WithKeys("shift+left", "H"),
			key.WithHelp("H/L", "pan"),
		),
		ScrollRight: key.NewBinding(
			key.WithKeys("shift+right", "L"),
			key.WithHelp("L", "pan right"),
		),
	}
}

var _ Dialog = (*Diff)(nil)

// NewDiff creates a new diff modal displaying the provided modified files.
func NewDiff(com *common.Common, files []DiffFile, initialIndex int) *Diff {
	h := help.New()
	h.Styles = com.Styles.DialogHelpStyles()

	km := defaultDiffKeyMap()
	vp := viewport.New()
	vp.KeyMap = viewport.KeyMap{
		Up:           km.ScrollUp,
		Down:         km.ScrollDown,
		PageUp:       km.PageUp,
		PageDown:     km.PageDown,
		Left:         key.NewBinding(key.WithDisabled()),
		Right:        key.NewBinding(key.WithDisabled()),
		HalfPageUp:   key.NewBinding(key.WithDisabled()),
		HalfPageDown: key.NewBinding(key.WithDisabled()),
	}

	if len(files) > 0 {
		initialIndex = max(0, min(initialIndex, len(files)-1))
	} else {
		initialIndex = 0
	}

	return &Diff{
		com:           com,
		files:         append([]DiffFile(nil), files...),
		selected:      initialIndex,
		viewport:      vp,
		viewportDirty: true,
		help:          h,
		keyMap:        km,
	}
}

// ID implements [Dialog].
func (*Diff) ID() string {
	return DiffID
}

// SelectedIndex returns the index of the currently displayed file.
func (d *Diff) SelectedIndex() int {
	return d.selected
}

// IsSplitMode reports whether the diff is currently displayed side-by-side.
func (d *Diff) IsSplitMode() bool {
	if d.diffSplitMode != nil {
		return *d.diffSplitMode
	}
	return d.defaultDiffSplitMode
}

// HandleMsg implements [Dialog].
func (d *Diff) HandleMsg(msg tuiloop.Msg) Action {
	switch msg := msg.(type) {
	case tuiloop.KeyPressMsg:
		switch {
		case key.Matches(msg, d.keyMap.Close):
			return ActionClose{}
		case key.Matches(msg, d.keyMap.ToggleDiffMode):
			next := !d.IsSplitMode()
			d.diffSplitMode = &next
			d.viewportDirty = true
		case key.Matches(msg, d.keyMap.ToggleFullscreen):
			d.fullscreen = !d.fullscreen
			d.viewportDirty = true
		case key.Matches(msg, d.keyMap.PrevFile):
			if len(d.files) > 1 {
				d.selected = (d.selected - 1 + len(d.files)) % len(d.files)
				d.diffXOffset = 0
				d.viewport.GotoTop()
				d.viewportDirty = true
			}
		case key.Matches(msg, d.keyMap.NextFile):
			if len(d.files) > 1 {
				d.selected = (d.selected + 1) % len(d.files)
				d.diffXOffset = 0
				d.viewport.GotoTop()
				d.viewportDirty = true
			}
		case key.Matches(msg, d.keyMap.ScrollLeft):
			d.diffXOffset = max(0, d.diffXOffset-horizontalScrollStep)
			d.viewportDirty = true
		case key.Matches(msg, d.keyMap.ScrollRight):
			d.diffXOffset += horizontalScrollStep
			d.viewportDirty = true
		case key.Matches(msg, d.keyMap.ScrollUp),
			key.Matches(msg, d.keyMap.ScrollDown),
			key.Matches(msg, d.keyMap.PageUp),
			key.Matches(msg, d.keyMap.PageDown):
			d.viewport, _ = d.viewport.Update(msg)
		}
	case common.CoalescedWheelMsg:
		if msg.DeltaX < 0 {
			d.diffXOffset = max(0, d.diffXOffset-horizontalScrollStep)
			d.viewportDirty = true
		} else if msg.DeltaX > 0 {
			d.diffXOffset += horizontalScrollStep
			d.viewportDirty = true
		} else {
			d.viewport, _ = d.viewport.Update(tuiloop.MouseWheelMsg(msg.Mouse))
		}
	}
	return nil
}

// ShortHelp implements [help.KeyMap].
func (d *Diff) ShortHelp() []key.Binding {
	bindings := []key.Binding{
		d.keyMap.ToggleDiffMode,
		d.keyMap.ToggleFullscreen,
		d.keyMap.ScrollUp,
		d.keyMap.ScrollLeft,
	}
	if len(d.files) > 1 {
		bindings = append(bindings, d.keyMap.PrevFile)
	}
	bindings = append(bindings, d.keyMap.Close)
	return bindings
}

// FullHelp implements [help.KeyMap].
func (d *Diff) FullHelp() [][]key.Binding {
	return [][]key.Binding{d.ShortHelp()}
}

func (d *Diff) dialogSize(area termbuf.Rectangle) (width, maxHeight int) {
	forceFullscreen := area.Dx() <= minWindowWidth || area.Dy() <= minWindowHeight
	if forceFullscreen || d.fullscreen {
		return area.Dx(), area.Dy()
	}
	width = min(int(float64(area.Dx())*diffSizeRatio), diffMaxWidth)
	maxHeight = int(float64(area.Dy()) * diffSizeRatio)
	return max(1, min(width, area.Dx())), max(1, min(maxHeight, area.Dy()))
}

func (d *Diff) renderHeader(contentWidth int) string {
	t := d.com.Styles
	if len(d.files) == 0 {
		title := common.DialogTitle(t, "Modified Files", max(1, contentWidth-t.Dialog.Title.GetHorizontalFrameSize()), t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)
		return t.Dialog.Title.Render(title)
	}
	file := d.files[d.selected]
	pretty := fsext.PrettyPath(file.Path)
	var stats []string
	if file.Created {
		stats = append(stats, "new")
	}
	if file.Additions > 0 {
		stats = append(stats, fmt.Sprintf("+%d", file.Additions))
	}
	if file.Deletions > 0 {
		stats = append(stats, fmt.Sprintf("-%d", file.Deletions))
	}
	prefix := ""
	if len(d.files) > 1 {
		prefix = fmt.Sprintf("[%d/%d] ", d.selected+1, len(d.files))
	}
	headerText := prefix + pretty
	if len(stats) > 0 {
		headerText += " (" + strings.Join(stats, " ") + ")"
	}
	title := common.DialogTitle(t, headerText, max(1, contentWidth-t.Dialog.Title.GetHorizontalFrameSize()), t.Dialog.TitleGradFromColor, t.Dialog.TitleGradToColor)
	return t.Dialog.Title.Render(title)
}

func (d *Diff) renderDiff(width int) string {
	if len(d.files) == 0 {
		return d.com.Styles.Files.EmptyMessage.Render("No modified files in this session")
	}
	if !d.viewportDirty {
		return d.cachedContent
	}
	file := d.files[d.selected]
	pretty := fsext.PrettyPath(file.Path)
	formatter := common.DiffFormatter(d.com.Styles).
		Before(pretty, file.Before).
		After(pretty, file.After).
		XOffset(d.diffXOffset).
		Width(max(1, width))
	if d.IsSplitMode() {
		formatter = formatter.Split()
	} else {
		formatter = formatter.Unified()
	}
	d.cachedContent = formatter.String()
	return d.cachedContent
}

// Draw implements [Dialog].
func (d *Diff) Draw(scr termbuf.Screen, area termbuf.Rectangle) *tuiloop.Cursor {
	if area.Dx() < 4 || area.Dy() < 4 {
		return nil
	}
	t := d.com.Styles
	width, maxHeight := d.dialogSize(area)
	dialogStyle := t.Dialog.View.Width(width).Padding(0, 1)
	const dialogHorizontalPadding = 2
	contentWidth := max(1, width-t.Dialog.View.GetHorizontalFrameSize()-dialogHorizontalPadding)

	d.defaultDiffSplitMode = width >= splitModeMinWidth
	header := d.renderHeader(contentWidth)
	helpView := ShortHelpLine(&d.help, d.ShortHelp(), contentWidth)

	viewportWidth := max(1, contentWidth-1) // Reserve column for scrollbar.
	if d.viewport.Width() != viewportWidth {
		d.viewportDirty = true
	}
	renderedContent := d.renderDiff(viewportWidth)

	fixedHeight := termstyle.Height(header) + termstyle.Height(helpView) + dialogStyle.GetVerticalFrameSize() + 2
	availableHeight := max(1, maxHeight-fixedHeight)

	d.viewport.SetWidth(viewportWidth)
	d.viewport.SetHeight(availableHeight)
	if d.viewportDirty {
		d.viewport.SetContent(renderedContent)
		d.viewportDirty = false
	}

	content := joinScrollbar(t, d.viewport.View(), availableHeight, d.viewport.TotalLineCount(), availableHeight, d.viewport.YOffset())
	inner := termstyle.JoinVertical(termstyle.Left, header, "", content, "", helpView)
	view := dialogStyle.Render(inner)
	DrawCenterCursor(scr, area, view, nil)
	return nil
}
