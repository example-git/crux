package diffview

import (
	"github.com/charmbracelet/x/exp/charmtone"
	"github.com/example-git/crux/foundation/termstyle"
)

// LineStyle defines the styles for a given line type in the diff view.
type LineStyle struct {
	LineNumber termstyle.Style
	Symbol     termstyle.Style
	Code       termstyle.Style
}

// Style defines the overall style for the diff view, including styles for
// different line types such as divider, missing, equal, insert, and delete
// lines.
type Style struct {
	DividerLine LineStyle
	MissingLine LineStyle
	EqualLine   LineStyle
	InsertLine  LineStyle
	DeleteLine  LineStyle
	Filename    LineStyle
}

// DefaultLightStyle provides a default light theme style for the diff view.
func DefaultLightStyle() Style {
	return Style{
		DividerLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Iron).
				Background(charmtone.Thunder),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Oyster).
				Background(charmtone.Anchovy),
		},
		MissingLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Background(charmtone.Sash),
			Code: termstyle.NewStyle().
				Background(charmtone.Sash),
		},
		EqualLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Char).
				Background(charmtone.Sash),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Pepper).
				Background(charmtone.Salt),
		},
		InsertLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Turtle).
				Background(termstyle.Color("#c8e6c9")),
			Symbol: termstyle.NewStyle().
				Foreground(charmtone.Turtle).
				Background(termstyle.Color("#e8f5e9")),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Pepper).
				Background(termstyle.Color("#e8f5e9")),
		},
		DeleteLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Cherry).
				Background(termstyle.Color("#ffcdd2")),
			Symbol: termstyle.NewStyle().
				Foreground(charmtone.Cherry).
				Background(termstyle.Color("#ffebee")),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Pepper).
				Background(termstyle.Color("#ffebee")),
		},
		Filename: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Iron).
				Background(charmtone.Thunder),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Iron).
				Background(charmtone.Thunder),
		},
	}
}

// DefaultDarkStyle provides a default dark theme style for the diff view.
func DefaultDarkStyle() Style {
	return Style{
		DividerLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Smoke).
				Background(charmtone.Sapphire),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Smoke).
				Background(charmtone.Ox),
		},
		MissingLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Background(charmtone.Char),
			Code: termstyle.NewStyle().
				Background(charmtone.Char),
		},
		EqualLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Sash).
				Background(charmtone.Char),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Salt).
				Background(charmtone.Pepper),
		},
		InsertLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Turtle).
				Background(termstyle.Color("#293229")),
			Symbol: termstyle.NewStyle().
				Foreground(charmtone.Turtle).
				Background(termstyle.Color("#303a30")),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Salt).
				Background(termstyle.Color("#303a30")),
		},
		DeleteLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Cherry).
				Background(termstyle.Color("#332929")),
			Symbol: termstyle.NewStyle().
				Foreground(charmtone.Cherry).
				Background(termstyle.Color("#3a3030")),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Salt).
				Background(termstyle.Color("#3a3030")),
		},
		Filename: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(charmtone.Smoke).
				Background(charmtone.Sapphire),
			Code: termstyle.NewStyle().
				Foreground(charmtone.Smoke).
				Background(charmtone.Sapphire),
		},
	}
}
