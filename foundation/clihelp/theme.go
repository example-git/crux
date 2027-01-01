package clihelp

import (
	"image/color"
	"os"
	"strings"
	"unicode"

	"github.com/example-git/crux/foundation/blacksite"
	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/foundation/termstyle"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// ColorScheme describes a colorscheme.
type ColorScheme struct {
	Base           color.Color
	Title          color.Color
	Description    color.Color
	Codeblock      color.Color
	Program        color.Color
	DimmedArgument color.Color
	Comment        color.Color
	Flag           color.Color
	FlagDefault    color.Color
	Command        color.Color
	QuotedString   color.Color
	Argument       color.Color
	Help           color.Color
	Dash           color.Color
	ErrorHeader    [2]color.Color // 0=fg 1=bg
	ErrorDetails   color.Color
}

// DefaultTheme is the default colorscheme.
//
// Deprecated: use [DefaultColorScheme] instead.
func DefaultTheme(isDark bool) ColorScheme {
	return DefaultColorScheme(termstyle.LightDark(isDark))
}

// DefaultColorScheme is the default colorscheme.
func DefaultColorScheme(c termstyle.LightDarkFunc) ColorScheme {
	return ColorScheme{
		Base:           c(blacksite.Charcoal, blacksite.Ash),
		Title:          blacksite.Charple,
		Codeblock:      c(blacksite.Salt, termstyle.Color("#2F2E36")),
		Program:        c(blacksite.Malibu, blacksite.Guppy),
		Command:        c(blacksite.Pony, blacksite.Cheeky),
		DimmedArgument: c(blacksite.Squid, blacksite.Oyster),
		Comment:        c(blacksite.Squid, termstyle.Color("#747282")),
		Flag:           c(termstyle.Color("#0CB37F"), blacksite.Guac),
		Argument:       c(blacksite.Charcoal, blacksite.Ash),
		Description:    c(blacksite.Charcoal, blacksite.Ash), // flag and command descriptions
		FlagDefault:    c(blacksite.Smoke, blacksite.Squid),  // flag default values in descriptions
		QuotedString:   c(blacksite.Coral, blacksite.Salmon),
		ErrorHeader: [2]color.Color{
			blacksite.Butter,
			blacksite.Cherry,
		},
	}
}

// AnsiColorScheme is a ANSI colorscheme.
func AnsiColorScheme(c termstyle.LightDarkFunc) ColorScheme {
	base := c(termstyle.Black, termstyle.White)
	return ColorScheme{
		Base:         base,
		Title:        termstyle.Blue,
		Description:  base,
		Comment:      c(termstyle.BrightWhite, termstyle.BrightBlack),
		Flag:         termstyle.Magenta,
		FlagDefault:  termstyle.BrightMagenta,
		Command:      termstyle.Cyan,
		QuotedString: termstyle.Green,
		Argument:     base,
		Help:         base,
		Dash:         base,
		ErrorHeader:  [2]color.Color{termstyle.Black, termstyle.Red},
		ErrorDetails: termstyle.Red,
	}
}

// Styles represents all the styles used.
type Styles struct {
	Text            termstyle.Style
	Title           termstyle.Style
	Span            termstyle.Style
	ErrorHeader     termstyle.Style
	ErrorText       termstyle.Style
	FlagDescription termstyle.Style
	FlagDefault     termstyle.Style
	Codeblock       Codeblock
	Program         Program
}

// Codeblock styles.
type Codeblock struct {
	Base    termstyle.Style
	Program Program
	Text    termstyle.Style
	Comment termstyle.Style
}

// Program name, args, flags, styling.
type Program struct {
	Name           termstyle.Style
	Command        termstyle.Style
	Flag           termstyle.Style
	Argument       termstyle.Style
	DimmedArgument termstyle.Style
	QuotedString   termstyle.Style
}

func mustColorscheme(cs func(termstyle.LightDarkFunc) ColorScheme) ColorScheme {
	var isDark bool
	if outpost.IsTerminal(os.Stdout.Fd()) {
		isDark = termstyle.HasDarkBackground(os.Stdin, os.Stdout)
	}
	return cs(termstyle.LightDark(isDark))
}

func makeStyles(cs ColorScheme) Styles {
	//nolint:mnd
	return Styles{
		Text: termstyle.NewStyle().Foreground(cs.Base),
		Title: termstyle.NewStyle().
			Bold(true).
			Foreground(cs.Title).
			Transform(strings.ToUpper).
			Padding(1, 0).
			Margin(0, 2),
		FlagDescription: termstyle.NewStyle().
			Foreground(cs.Description).
			Transform(titleFirstWord),
		FlagDefault: termstyle.NewStyle().
			Foreground(cs.FlagDefault),
		Codeblock: Codeblock{
			Base: termstyle.NewStyle().
				Background(cs.Codeblock).
				Foreground(cs.Base).
				MarginLeft(2).
				Padding(1, 2),
			Text: termstyle.NewStyle().
				Background(cs.Codeblock),
			Comment: termstyle.NewStyle().
				Background(cs.Codeblock).
				Foreground(cs.Comment),
			Program: Program{
				Name: termstyle.NewStyle().
					Background(cs.Codeblock).
					Foreground(cs.Program),
				Flag: termstyle.NewStyle().
					Background(cs.Codeblock).
					Foreground(cs.Flag),
				Argument: termstyle.NewStyle().
					Background(cs.Codeblock).
					Foreground(cs.Argument),
				DimmedArgument: termstyle.NewStyle().
					Background(cs.Codeblock).
					Foreground(cs.DimmedArgument),
				Command: termstyle.NewStyle().
					Background(cs.Codeblock).
					Foreground(cs.Command),
				QuotedString: termstyle.NewStyle().
					Background(cs.Codeblock).
					Foreground(cs.QuotedString),
			},
		},
		Program: Program{
			Name: termstyle.NewStyle().
				Foreground(cs.Program),
			Argument: termstyle.NewStyle().
				Foreground(cs.Argument),
			DimmedArgument: termstyle.NewStyle().
				Foreground(cs.DimmedArgument),
			Flag: termstyle.NewStyle().
				Foreground(cs.Flag),
			Command: termstyle.NewStyle().
				Foreground(cs.Command),
			QuotedString: termstyle.NewStyle().
				Foreground(cs.QuotedString),
		},
		Span: termstyle.NewStyle().
			Background(cs.Codeblock),
		ErrorText: termstyle.NewStyle().
			MarginLeft(2).
			Width(width() - 4).
			Transform(titleFirstWord),
		ErrorHeader: termstyle.NewStyle().
			Foreground(cs.ErrorHeader[0]).
			Background(cs.ErrorHeader[1]).
			Bold(true).
			Padding(0, 1).
			Margin(1).
			MarginLeft(2).
			SetString("ERROR"),
	}
}

func titleFirstWord(s string) string {
	// Find the first word, skipping any leading whitespace.
	runes := []rune(s)
	start := 0
	for start < len(runes) && unicode.IsSpace(runes[start]) {
		start++
	}
	if start >= len(runes) {
		return s
	}

	// Find the end of the first word.
	end := start
	for end < len(runes) && !unicode.IsSpace(runes[end]) {
		end++
	}

	// Capitalize the first word and reconstruct the string.
	firstWord := cases.Title(language.AmericanEnglish).String(string(runes[start:end]))
	return string(runes[:start]) + firstWord + string(runes[end:])
}
