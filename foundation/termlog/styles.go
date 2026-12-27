package termlog

import (
	"strings"

	"github.com/example-git/crux/foundation/termstyle"
)

// Styles defines the styles for the text logger.
type Styles struct {
	// Timestamp is the style for timestamps.
	Timestamp termstyle.Style

	// Caller is the style for source caller.
	Caller termstyle.Style

	// Prefix is the style for prefix.
	Prefix termstyle.Style

	// Message is the style for messages.
	Message termstyle.Style

	// Key is the style for keys.
	Key termstyle.Style

	// Value is the style for values.
	Value termstyle.Style

	// Separator is the style for separators.
	Separator termstyle.Style

	// Levels are the styles for each level.
	Levels map[Level]termstyle.Style

	// Keys overrides styles for specific keys.
	Keys map[string]termstyle.Style

	// Values overrides value styles for specific keys.
	Values map[string]termstyle.Style
}

// DefaultStyles returns the default styles.
func DefaultStyles() *Styles {
	// TODO handle this based on light/dark colors
	return &Styles{
		Timestamp: termstyle.NewStyle(),
		Caller:    termstyle.NewStyle().Faint(true),
		Prefix:    termstyle.NewStyle().Bold(true).Faint(true),
		Message:   termstyle.NewStyle(),
		Key:       termstyle.NewStyle().Faint(true),
		Value:     termstyle.NewStyle(),
		Separator: termstyle.NewStyle().Faint(true),
		Levels: map[Level]termstyle.Style{
			DebugLevel: termstyle.NewStyle().
				SetString(strings.ToUpper(DebugLevel.String())).
				Bold(true).
				MaxWidth(4).
				Foreground(termstyle.Color("63")),
			InfoLevel: termstyle.NewStyle().
				SetString(strings.ToUpper(InfoLevel.String())).
				Bold(true).
				MaxWidth(4).
				Foreground(termstyle.Color("86")),
			WarnLevel: termstyle.NewStyle().
				SetString(strings.ToUpper(WarnLevel.String())).
				Bold(true).
				MaxWidth(4).
				Foreground(termstyle.Color("192")),
			ErrorLevel: termstyle.NewStyle().
				SetString(strings.ToUpper(ErrorLevel.String())).
				Bold(true).
				MaxWidth(4).
				Foreground(termstyle.Color("204")),
			FatalLevel: termstyle.NewStyle().
				SetString(strings.ToUpper(FatalLevel.String())).
				Bold(true).
				MaxWidth(4).
				Foreground(termstyle.Color("134")),
		},
		Keys:   map[string]termstyle.Style{},
		Values: map[string]termstyle.Style{},
	}
}
