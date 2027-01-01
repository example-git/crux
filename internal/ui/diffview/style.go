package diffview

import (
	"github.com/example-git/crux/foundation/blacksite"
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
				Foreground(blacksite.Iron).
				Background(blacksite.Thunder),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Oyster).
				Background(blacksite.Anchovy),
		},
		MissingLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Background(blacksite.Sash),
			Code: termstyle.NewStyle().
				Background(blacksite.Sash),
		},
		EqualLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Char).
				Background(blacksite.Sash),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Pepper).
				Background(blacksite.Salt),
		},
		InsertLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Turtle).
				Background(termstyle.Color("#c8e6c9")),
			Symbol: termstyle.NewStyle().
				Foreground(blacksite.Turtle).
				Background(termstyle.Color("#e8f5e9")),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Pepper).
				Background(termstyle.Color("#e8f5e9")),
		},
		DeleteLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Cherry).
				Background(termstyle.Color("#ffcdd2")),
			Symbol: termstyle.NewStyle().
				Foreground(blacksite.Cherry).
				Background(termstyle.Color("#ffebee")),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Pepper).
				Background(termstyle.Color("#ffebee")),
		},
		Filename: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Iron).
				Background(blacksite.Thunder),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Iron).
				Background(blacksite.Thunder),
		},
	}
}

// DefaultDarkStyle provides a default dark theme style for the diff view.
func DefaultDarkStyle() Style {
	return Style{
		DividerLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Smoke).
				Background(blacksite.Sapphire),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Smoke).
				Background(blacksite.Ox),
		},
		MissingLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Background(blacksite.Char),
			Code: termstyle.NewStyle().
				Background(blacksite.Char),
		},
		EqualLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Sash).
				Background(blacksite.Char),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Salt).
				Background(blacksite.Pepper),
		},
		InsertLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Turtle).
				Background(termstyle.Color("#293229")),
			Symbol: termstyle.NewStyle().
				Foreground(blacksite.Turtle).
				Background(termstyle.Color("#303a30")),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Salt).
				Background(termstyle.Color("#303a30")),
		},
		DeleteLine: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Cherry).
				Background(termstyle.Color("#332929")),
			Symbol: termstyle.NewStyle().
				Foreground(blacksite.Cherry).
				Background(termstyle.Color("#3a3030")),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Salt).
				Background(termstyle.Color("#3a3030")),
		},
		Filename: LineStyle{
			LineNumber: termstyle.NewStyle().
				Foreground(blacksite.Smoke).
				Background(blacksite.Sapphire),
			Code: termstyle.NewStyle().
				Foreground(blacksite.Smoke).
				Background(blacksite.Sapphire),
		},
	}
}
