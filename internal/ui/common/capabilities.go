package common

import (
	"bytes"
	"slices"
	"strconv"
	"strings"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/lexicon"
	"github.com/example-git/crux/foundation/spectrum"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"

	"github.com/example-git/crux/internal/ui/notification"
)

// Capabilities define different terminal capabilities supported.
type Capabilities struct {
	// Profile is the terminal color profile used to determine how colors are
	// rendered.
	Profile spectrum.Profile
	// Columns is the number of character columns in the terminal.
	Columns int
	// Rows is the number of character rows in the terminal.
	Rows int
	// PixelX is the width of the terminal in pixels.
	PixelX int
	// PixelY is the height of the terminal in pixels.
	PixelY int
	// KittyGraphics indicates whether the terminal supports the Kitty graphics
	// protocol.
	KittyGraphics bool
	// SixelGraphics indicates whether the terminal supports Sixel graphics.
	SixelGraphics bool
	// Env is the terminal environment variables.
	Env termbuf.Environ
	// TerminalVersion is the terminal version string.
	TerminalVersion string
	// ReportFocusEvents indicates whether the terminal supports focus events.
	ReportFocusEvents bool
	// OSC99Notifications indicates whether the terminal supports OSC 99 notifications.
	OSC99Notifications bool
	// PointerShapes indicates whether the terminal is known to support OSC 22
	// mouse pointer shape changes (pointer/text/default).
	PointerShapes bool
}

// Update updates the capabilities based on the given message.
func (c *Capabilities) Update(msg any) {
	switch m := msg.(type) {
	case tuiloop.EnvMsg:
		c.Env = termbuf.Environ(m)
		c.PointerShapes = detectPointerShapeSupport(c.Env, c.TerminalVersion)
	case tuiloop.ColorProfileMsg:
		c.Profile = m.Profile
	case tuiloop.WindowSizeMsg:
		c.Columns = m.Width
		c.Rows = m.Height
	case termbuf.PixelSizeEvent:
		c.PixelX = m.Width
		c.PixelY = m.Height
	case termbuf.KittyGraphicsEvent:
		if bytes.HasPrefix(m.Payload, []byte("OK")) {
			c.KittyGraphics = true
		}
	case termbuf.PrimaryDeviceAttributesEvent:
		if slices.Contains(m, 4) {
			c.SixelGraphics = true
		}
	case tuiloop.TerminalVersionMsg:
		c.TerminalVersion = m.Name
		c.PointerShapes = detectPointerShapeSupport(c.Env, c.TerminalVersion)
	case tuiloop.ModeReportMsg:
		switch m.Mode {
		case ansi.ModeFocusEvent:
			c.ReportFocusEvents = modeSupported(m.Value)
		}
	case termbuf.UnknownOscEvent:
		if notification.DetectOSC99Support(string(m)) {
			c.OSC99Notifications = true
		}
	}
}

// QueryCmd returns a [tuiloop.Cmd] that queries the terminal for different
// capabilities.
func QueryCmd(env termbuf.Environ) tuiloop.Cmd {
	var sb strings.Builder
	sb.WriteString(ansi.RequestPrimaryDeviceAttributes)
	sb.WriteString(ansi.QueryModifyOtherKeys)
	sb.WriteString(ansi.RequestModeFocusEvent)
	sb.WriteString(notification.OSC99QuerySequence())

	// Queries that should only be sent to "smart" normal terminals.
	shouldQueryFor := shouldQueryCapabilities(env)
	if shouldQueryFor {
		sb.WriteString(ansi.RequestNameVersion)
		sb.WriteString(ansi.WindowOp(14)) // Window size in pixels
		kittyReq := ansi.KittyGraphics([]byte("AAAA"), "i=31", "s=1", "v=1", "a=q", "t=d", "f=24")
		if _, isTmux := env.LookupEnv("TMUX"); isTmux {
			kittyReq = ansi.TmuxPassthrough(kittyReq)
		}
		sb.WriteString(kittyReq)
	}

	return tuiloop.Raw(sb.String())
}

// SupportsTrueColor returns true if the terminal supports true color.
func (c Capabilities) SupportsTrueColor() bool {
	return c.Profile == spectrum.TrueColor
}

// SupportsKittyGraphics returns true if the terminal supports Kitty graphics.
func (c Capabilities) SupportsKittyGraphics() bool {
	return c.KittyGraphics
}

// SupportsKittyUnicodePlaceholders reports whether the terminal supports Kitty
// Graphics Protocol U=1 Unicode virtual placements (U+10EEEE). Ghostty and
// Kitty support U=1 natively; terminals with partial Kitty graphics (such as
// WezTerm or iTerm2) do not support U+10EEEE placeholders and would render
// missing-glyph tofu boxes instead.
func (c Capabilities) SupportsKittyUnicodePlaceholders() bool {
	if !c.KittyGraphics {
		return false
	}
	ver := strings.ToLower(c.TerminalVersion)
	if strings.Contains(ver, "ghostty") || strings.Contains(ver, "kitty") {
		return true
	}
	term := strings.ToLower(c.Env.Getenv("TERM"))
	if strings.Contains(term, "ghostty") || strings.Contains(term, "kitty") {
		return true
	}
	termProg := strings.ToLower(c.Env.Getenv("TERM_PROGRAM"))
	if strings.Contains(termProg, "ghostty") || strings.Contains(termProg, "kitty") {
		return true
	}
	if _, ok := c.Env.LookupEnv("GHOSTTY_RESOURCES_DIR"); ok {
		return true
	}
	if _, ok := c.Env.LookupEnv("KITTY_WINDOW_ID"); ok {
		return true
	}
	return false
}

// SupportsSixelGraphics returns true if the terminal supports Sixel graphics.
func (c Capabilities) SupportsSixelGraphics() bool {
	return c.SixelGraphics
}

// SupportsPointerShapes reports whether OSC 22 pointer shape updates should be
// emitted for this terminal.
func (c Capabilities) SupportsPointerShapes() bool {
	return c.PointerShapes
}

// SupportsProgressBar reports whether the terminal supports OSC 9;4 progress
// bars based on environment variables and optional XTVERSION string.
func SupportsProgressBar(env termbuf.Environ, termVersion string) bool {
	if _, ok := env.LookupEnv("WT_SESSION"); ok {
		return true
	}
	if _, ok := env.LookupEnv("CONEMUANSI"); ok {
		return true
	}
	if vteRaw := env.Getenv("VTE_VERSION"); vteRaw != "" {
		if vteVer, err := strconv.Atoi(vteRaw); err == nil && vteVer >= 7600 {
			return true
		}
	}
	progressTerms := []string{
		"ghostty", "iterm2", "iterm.app", "wezterm", "kitty",
		"rio", "foot", "contour", "konsole", "mintty",
		"warp", "tabby", "hyper",
	}
	for _, candidate := range []string{env.Getenv("TERM_PROGRAM"), env.Getenv("TERM"), termVersion} {
		lower := strings.ToLower(candidate)
		if lower != "" && lexicon.ContainsAnyOf(lower, progressTerms...) {
			return true
		}
	}
	return false
}

func detectPointerShapeSupport(env termbuf.Environ, termVersion string) bool {
	if len(env) == 0 && termVersion == "" {
		return false
	}
	termType := strings.ToLower(env.Getenv("TERM"))
	if termType == "dumb" {
		return false
	}
	if env.Getenv("VTE_VERSION") != "" {
		return true
	}
	pointerTerms := []string{
		"ghostty", "kitty", "wezterm", "alacritty", "foot",
		"rio", "contour", "iterm", "xterm",
	}
	for _, candidate := range []string{env.Getenv("TERM_PROGRAM"), termType, termVersion} {
		lower := strings.ToLower(candidate)
		if lower != "" && lexicon.ContainsAnyOf(lower, pointerTerms...) {
			return true
		}
	}
	return false
}

// CellSize returns the size of a single terminal cell in pixels.
func (c Capabilities) CellSize() (width, height int) {
	if c.Columns == 0 || c.Rows == 0 {
		return 0, 0
	}
	return c.PixelX / c.Columns, c.PixelY / c.Rows
}

func modeSupported(v ansi.ModeSetting) bool {
	return v.IsSet() || v.IsReset()
}

// kittyTerminals defines terminals supporting querying capabilities.
var kittyTerminals = []string{"alacritty", "ghostty", "kitty", "rio", "wezterm"}

func shouldQueryCapabilities(env termbuf.Environ) bool {
	const osVendorTypeApple = "Apple"
	termType := env.Getenv("TERM")
	termProg, okTermProg := env.LookupEnv("TERM_PROGRAM")
	_, okSSHTTY := env.LookupEnv("SSH_TTY")
	if okTermProg && strings.Contains(termProg, osVendorTypeApple) {
		return false
	}
	return (!okTermProg && !okSSHTTY) ||
		(!strings.Contains(termProg, osVendorTypeApple) && !okSSHTTY) ||
		// Terminals that do support XTVERSION.
		lexicon.ContainsAnyOf(termType, kittyTerminals...)
}
