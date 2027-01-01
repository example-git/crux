package styles

import (
	"image/color"
	"math"

	"github.com/example-git/crux/foundation/blacksite"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/internal/ui/brand"
	"github.com/example-git/crux/internal/ui/diffview"
)

// ThemeKeyForProvider returns a stable identifier for the theme
// associated with the given provider ID. Providers that share a theme
// yield the same key, so callers can cheaply detect when switching
// providers would not actually change the active theme and skip the
// expensive style rebuild. This is the single source of truth for the
// provider-to-theme mapping; [ThemeForProvider] builds on it.
func ThemeKeyForProvider(providerID string) string {
	return ThemeKeyForProviderWithMode(providerID, false)
}

// ThemeKeyForProviderWithMode returns a stable theme cache key for providerID
// and color scheme polarity (dark when light is false, light when true).
func ThemeKeyForProviderWithMode(providerID string, light bool) string {
	key := "default"
	if providerID != "" {
		key = providerID
	}
	if light {
		return key + ":light"
	}
	return key
}

// ThemeForProvider returns the Styles associated with the given provider
// ID. Providers with a known brand get the default theme re-accented with
// their brand gradient; unknown or empty provider IDs yield the default
// Crux-accented Charmtone Pantera theme.
func ThemeForProvider(providerID string) Styles {
	return ThemeForProviderWithMode(providerID, false)
}

// ThemeForProviderWithMode returns the dark or light Styles associated with
// providerID.
func ThemeForProviderWithMode(providerID string, light bool) Styles {
	var s Styles
	if light {
		s = CharmtoneLight()
	} else {
		s = CharmtonePantera()
	}
	if b := brand.ForProvider(providerID); b != nil {
		ApplyBrandAccents(&s, b.GradA, b.GradB, b.Accent)
	}
	return s
}

// CharmtoneLight returns a high-contrast light counterpart to CharmtonePantera
// for adaptive terminal color-scheme synchronization (DEC mode 2031).
func CharmtoneLight() Styles {
	bgBase := color.NRGBA{R: 0xF6, G: 0xF5, B: 0xF2, A: 0xFF}
	panelBackground := color.NRGBA{R: 0xEA, G: 0xE8, B: 0xE3, A: 0xFF}
	bgLess := color.NRGBA{R: 0xE2, G: 0xDF, B: 0xD7, A: 0xFF}
	bgMost := color.NRGBA{R: 0xD4, G: 0xD1, B: 0xC8, A: 0xFF}
	ink := color.NRGBA{R: 0x1C, G: 0x1B, B: 0x22, A: 0xFF}
	inkSubtle := color.NRGBA{R: 0x38, G: 0x36, B: 0x42, A: 0xFF}
	inkMoreSubtle := color.NRGBA{R: 0x4F, G: 0x4C, B: 0x5C, A: 0xFF}
	inkMostSubtle := color.NRGBA{R: 0x5E, G: 0x5A, B: 0x6B, A: 0xFF}

	s := quickStyle(quickStyleOpts{
		primary:   color.NRGBA{R: 0x4B, G: 0x36, B: 0xB8, A: 0xFF},
		secondary: color.NRGBA{R: 0xB3, G: 0x2E, B: 0x7A, A: 0xFF},
		accent:    color.NRGBA{R: 0x14, G: 0x7A, B: 0x3E, A: 0xFF},
		keyword:   color.NRGBA{R: 0x9C, G: 0x2F, B: 0x63, A: 0xFF},

		fgBase:       ink,
		fgSubtle:     inkSubtle,
		fgMoreSubtle: inkMoreSubtle,
		fgMostSubtle: inkMostSubtle,

		onPrimary: bgBase,

		bgBase:         bgBase,
		bgLeastVisible: panelBackground,
		bgLessVisible:  bgLess,
		bgMostVisible:  bgMost,

		separator: bgMost,

		destructive:       color.NRGBA{R: 0xB4, G: 0x23, B: 0x18, A: 0xFF},
		error:             color.NRGBA{R: 0xA6, G: 0x1B, B: 0x1B, A: 0xFF},
		warningSubtle:     color.NRGBA{R: 0x8F, G: 0x5B, B: 0x00, A: 0xFF},
		warning:           color.NRGBA{R: 0x9A, G: 0x5B, B: 0x00, A: 0xFF},
		attention:         color.NRGBA{R: 0xB5, G: 0x47, B: 0x08, A: 0xFF},
		busy:              color.NRGBA{R: 0x6B, G: 0x62, B: 0x00, A: 0xFF},
		info:              color.NRGBA{R: 0x0B, G: 0x5B, B: 0xA8, A: 0xFF},
		infoMoreSubtle:    color.NRGBA{R: 0x1A, G: 0x66, B: 0x8A, A: 0xFF},
		infoMostSubtle:    color.NRGBA{R: 0x3E, G: 0x4C, B: 0x7A, A: 0xFF},
		success:           color.NRGBA{R: 0x11, G: 0x70, B: 0x45, A: 0xFF},
		successMoreSubtle: color.NRGBA{R: 0x1B, G: 0x6E, B: 0x3E, A: 0xFF},
		successMostSubtle: color.NRGBA{R: 0x19, G: 0x68, B: 0x34, A: 0xFF},

		ansiBlack:   ink,
		ansiRed:     color.NRGBA{R: 0xB4, G: 0x23, B: 0x18, A: 0xFF},
		ansiGreen:   color.NRGBA{R: 0x11, G: 0x70, B: 0x45, A: 0xFF},
		ansiYellow:  color.NRGBA{R: 0x8F, G: 0x5B, B: 0x00, A: 0xFF},
		ansiBlue:    color.NRGBA{R: 0x1D, G: 0x4E, B: 0xD8, A: 0xFF},
		ansiMagenta: color.NRGBA{R: 0x9C, G: 0x2F, B: 0x63, A: 0xFF},
		ansiCyan:    color.NRGBA{R: 0x0E, G: 0x6B, B: 0x8A, A: 0xFF},
		ansiWhite:   inkMoreSubtle,

		ansiBrightBlack:   inkMostSubtle,
		ansiBrightRed:     color.NRGBA{R: 0xD9, G: 0x2D, B: 0x20, A: 0xFF},
		ansiBrightGreen:   color.NRGBA{R: 0x06, G: 0x76, B: 0x47, A: 0xFF},
		ansiBrightYellow:  color.NRGBA{R: 0x93, G: 0x5B, B: 0x00, A: 0xFF},
		ansiBrightBlue:    color.NRGBA{R: 0x25, G: 0x63, B: 0xEB, A: 0xFF},
		ansiBrightMagenta: color.NRGBA{R: 0xC1, G: 0x15, B: 0x74, A: 0xFF},
		ansiBrightCyan:    color.NRGBA{R: 0x08, G: 0x74, B: 0x91, A: 0xFF},
		ansiBrightWhite:   inkSubtle,
	})

	// Override fields hardcoded to dark palettes in quickStyle.
	s.Diff = diffview.DefaultLightStyle()
	editorBase := termstyle.NewStyle().Background(bgBase).Foreground(ink)
	s.Editor.Background = bgBase
	s.Editor.Textarea.Focused.Base = editorBase
	s.Editor.Textarea.Focused.Text = editorBase
	s.Editor.Textarea.Focused.CursorLine = editorBase
	s.Editor.Textarea.Focused.LineNumber = editorBase.Foreground(inkMostSubtle)
	s.Editor.Textarea.Focused.CursorLineNumber = editorBase.Foreground(inkMostSubtle)
	s.Editor.Textarea.Focused.Placeholder = editorBase.Foreground(inkMostSubtle)
	s.Editor.Textarea.Focused.Prompt = editorBase.Foreground(color.NRGBA{R: 0x14, G: 0x7A, B: 0x3E, A: 0xFF})
	s.Editor.Textarea.Blurred.Base = editorBase
	s.Editor.Textarea.Blurred.Text = editorBase.Foreground(inkMoreSubtle)
	s.Editor.Textarea.Blurred.CursorLine = editorBase
	s.Editor.Textarea.Blurred.LineNumber = editorBase.Foreground(inkMostSubtle)
	s.Editor.Textarea.Blurred.CursorLineNumber = editorBase.Foreground(inkMostSubtle)
	s.Editor.Textarea.Blurred.Placeholder = editorBase.Foreground(inkMostSubtle)
	s.Editor.Textarea.Blurred.Prompt = editorBase.Foreground(inkMoreSubtle)

	s.TaskPanel.OutputBackground = termstyle.Color("#F0EFEA")
	s.TaskPanel.OutputForeground = ink
	s.TaskPanel.ControlsBackground = bgLess
	s.TaskPanel.Title = termstyle.NewStyle().Foreground(ink).Background(panelBackground).Bold(true)
	s.TaskPanel.Metadata = termstyle.NewStyle().Foreground(inkMoreSubtle).Background(panelBackground)

	ApplyBrandAccents(&s, s.Logo.TitleColorA, s.Logo.TitleColorB, blacksite.Charple)
	return s
}

// CharmtonePantera returns the Charmtone dark theme. It's the default style
// for the UI.
func CharmtonePantera() Styles {
	panelBackground := color.NRGBA{R: 0x18, G: 0x17, B: 0x1D, A: 0xFF}
	s := quickStyle(quickStyleOpts{
		primary:   blacksite.Charple,
		secondary: blacksite.Dolly,
		accent:    blacksite.Bok,
		keyword:   blacksite.Blush,

		fgBase:       blacksite.Sash,
		fgMoreSubtle: blacksite.Squid,
		fgSubtle:     blacksite.Smoke,
		fgMostSubtle: blacksite.Oyster,

		onPrimary: blacksite.Butter,

		bgBase:         blacksite.Pepper,
		bgLeastVisible: panelBackground,
		bgLessVisible:  blacksite.Char,
		bgMostVisible:  blacksite.Iron,

		separator: blacksite.Char,

		destructive:       blacksite.Coral,
		error:             blacksite.Sriracha,
		warningSubtle:     blacksite.Zest,
		warning:           blacksite.Mustard,
		attention:         blacksite.Tang,
		busy:              blacksite.Citron,
		info:              blacksite.Malibu,
		infoMoreSubtle:    blacksite.Sardine,
		infoMostSubtle:    blacksite.Damson,
		success:           blacksite.Julep,
		successMoreSubtle: blacksite.Bok,
		successMostSubtle: blacksite.Guac,

		// ANSI 16-color palette for remapping raw terminal output
		// (e.g. bang-mode shell commands) onto legible Charmtone colors.
		ansiBlack:   blacksite.BBQ,
		ansiRed:     blacksite.Coral,
		ansiGreen:   blacksite.Guac,
		ansiYellow:  blacksite.Mustard,
		ansiBlue:    blacksite.Charple,
		ansiMagenta: blacksite.Dolly,
		ansiCyan:    blacksite.Malibu,
		ansiWhite:   blacksite.Smoke,

		ansiBrightBlack:   blacksite.Iron,
		ansiBrightRed:     blacksite.Tuna,
		ansiBrightGreen:   blacksite.Julep,
		ansiBrightYellow:  blacksite.Zest,
		ansiBrightBlue:    blacksite.Guppy,
		ansiBrightMagenta: blacksite.Blush,
		ansiBrightCyan:    blacksite.Sardine,
		ansiBrightWhite:   blacksite.Salt,
	})

	// Bang ! prompt overrides - use Salt/Hazy/Larple colors.
	s.Editor.PromptBangIconFocused = s.Editor.PromptBangIconFocused.
		Foreground(blacksite.Salt).
		Background(blacksite.Hazy)
	s.Editor.PromptBangDotsFocused = s.Editor.PromptBangDotsFocused.
		Foreground(blacksite.Hazy)
	s.Editor.PromptBangDotsBlurred = s.Editor.PromptBangDotsBlurred.
		Foreground(blacksite.Larple)

	// Shell bar/prompt overrides - use Charple/Iron/Hazy colors.
	s.Messages.ShellBarFocused = s.Messages.ShellBarFocused.
		BorderForeground(blacksite.Charple)
	s.Messages.ShellBarBlurred = s.Messages.ShellBarBlurred.
		BorderForeground(blacksite.Iron)
	s.Messages.ShellPrompt = s.Messages.ShellPrompt.
		Foreground(blacksite.Hazy)
	s.Messages.ShellPromptBlurred = s.Messages.ShellPromptBlurred.
		Foreground(blacksite.Hazy)

	// Default Crux branding: dialogs and menus follow the logo gradient
	// rather than the inherited Charmtone purple primary.
	ApplyBrandAccents(&s, s.Logo.TitleColorA, s.Logo.TitleColorB, s.Logo.TitleColorA)

	return s
}

// ApplyBrandAccents recolors the accent surfaces used by dialogs and menus
// (titles, headers, selected rows, frames, completions, and text selection)
// so they follow the active brand gradient instead of the theme's purple
// primary. gradA is used for accent text, gradA/gradB feed title gradients,
// and accent drives selection backgrounds and frame borders.
func ApplyBrandAccents(s *Styles, gradA, gradB, accent color.Color) {
	onAccent := contrastFg(accent)
	textAccent := ReadableText(gradA, s.Background)

	s.Dialog.Title = s.Dialog.Title.Foreground(textAccent)
	s.Dialog.TitleText = s.Dialog.TitleText.Foreground(textAccent)
	s.Dialog.TitleGradFromColor = gradA
	s.Dialog.TitleGradToColor = gradB
	s.Dialog.PrimaryText = s.Dialog.PrimaryText.Foreground(textAccent)
	s.Dialog.SelectedItem = s.Dialog.SelectedItem.Background(accent).Foreground(onAccent)
	s.Dialog.ListItem.InfoFocused = s.Dialog.ListItem.InfoFocused.Foreground(onAccent)
	s.Dialog.Sessions.InfoFocused = s.Dialog.Sessions.InfoFocused.Foreground(onAccent)
	s.Dialog.ScrollbarThumb = s.Dialog.ScrollbarThumb.Foreground(gradB)
	s.Dialog.View = s.Dialog.View.BorderForeground(gradB)
	s.Dialog.Quit.Frame = s.Dialog.Quit.Frame.BorderForeground(gradB)
	s.Dialog.Arguments.InputRequiredMarkFocused = s.Dialog.Arguments.InputRequiredMarkFocused.Foreground(textAccent)

	s.WorkingGradFromColor = gradA
	s.WorkingGradToColor = gradB

	s.Completions.Focused = s.Completions.Focused.Background(accent).Foreground(onAccent)
	s.TextSelection = s.TextSelection.Background(accent).Foreground(onAccent)
}

func ReadableText(foreground, background color.Color) color.Color {
	if foreground == nil || background == nil {
		return foreground
	}
	luminance := func(value color.Color) float64 {
		r, g, b, _ := value.RGBA()
		linear := func(channel uint32) float64 {
			value := float64(channel) / 65535
			if value <= 0.04045 {
				return value / 12.92
			}
			return math.Pow((value+0.055)/1.055, 2.4)
		}
		return 0.2126*linear(r) + 0.7152*linear(g) + 0.0722*linear(b)
	}
	backgroundLuminance := luminance(background)
	readable := func(value color.Color) bool {
		foregroundLuminance := luminance(value)
		return (max(foregroundLuminance, backgroundLuminance)+0.05)/(min(foregroundLuminance, backgroundLuminance)+0.05) >= 4.5
	}
	if readable(foreground) {
		return foreground
	}
	original := color.NRGBAModel.Convert(foreground).(color.NRGBA)
	darkenTowardBlack := backgroundLuminance > 0.5
	for step := 1; step <= 255; step++ {
		adjust := func(channel uint8) uint8 {
			if darkenTowardBlack {
				return uint8(int(channel) * (255 - step) / 255)
			}
			return uint8(int(channel) + (255-int(channel))*step/255)
		}
		candidate := color.NRGBA{R: adjust(original.R), G: adjust(original.G), B: adjust(original.B), A: original.A}
		if readable(candidate) {
			return candidate
		}
	}
	return foreground
}

// contrastFg picks a legible foreground for text rendered on the given
// background color: dark ink on light accents, light ink on dark accents.
func contrastFg(background color.Color) color.Color {
	r, g, b, _ := background.RGBA()
	// Perceived luminance weights in 16-bit channel space.
	luminance := (299*r + 587*g + 114*b) / 1000
	if luminance > 0x7FFF {
		return blacksite.Pepper
	}
	return blacksite.Butter
}
