package tuiloop

import (
	"fmt"

	"github.com/example-git/crux/foundation/termbuf"
)

const (
	// KeyExtended is a special key code used to signify that a key event
	// contains multiple runes.
	KeyExtended = termbuf.KeyExtended
)

// Special key symbols.
const (

	// Special keys.

	KeyUp     = termbuf.KeyUp
	KeyDown   = termbuf.KeyDown
	KeyRight  = termbuf.KeyRight
	KeyLeft   = termbuf.KeyLeft
	KeyBegin  = termbuf.KeyBegin
	KeyFind   = termbuf.KeyFind
	KeyInsert = termbuf.KeyInsert
	KeyDelete = termbuf.KeyDelete
	KeySelect = termbuf.KeySelect
	KeyPgUp   = termbuf.KeyPgUp
	KeyPgDown = termbuf.KeyPgDown
	KeyHome   = termbuf.KeyHome
	KeyEnd    = termbuf.KeyEnd

	// Keypad keys.

	KeyKpEnter    = termbuf.KeyKpEnter
	KeyKpEqual    = termbuf.KeyKpEqual
	KeyKpMultiply = termbuf.KeyKpMultiply
	KeyKpPlus     = termbuf.KeyKpPlus
	KeyKpComma    = termbuf.KeyKpComma
	KeyKpMinus    = termbuf.KeyKpMinus
	KeyKpDecimal  = termbuf.KeyKpDecimal
	KeyKpDivide   = termbuf.KeyKpDivide
	KeyKp0        = termbuf.KeyKp0
	KeyKp1        = termbuf.KeyKp1
	KeyKp2        = termbuf.KeyKp2
	KeyKp3        = termbuf.KeyKp3
	KeyKp4        = termbuf.KeyKp4
	KeyKp5        = termbuf.KeyKp5
	KeyKp6        = termbuf.KeyKp6
	KeyKp7        = termbuf.KeyKp7
	KeyKp8        = termbuf.KeyKp8
	KeyKp9        = termbuf.KeyKp9

	// The following are keys defined in the Kitty keyboard protocol.
	// XXX: Investigate the names of these keys.
	KeyKpSep    = termbuf.KeyKpSep
	KeyKpUp     = termbuf.KeyKpUp
	KeyKpDown   = termbuf.KeyKpDown
	KeyKpLeft   = termbuf.KeyKpLeft
	KeyKpRight  = termbuf.KeyKpRight
	KeyKpPgUp   = termbuf.KeyKpPgUp
	KeyKpPgDown = termbuf.KeyKpPgDown
	KeyKpHome   = termbuf.KeyKpHome
	KeyKpEnd    = termbuf.KeyKpEnd
	KeyKpInsert = termbuf.KeyKpInsert
	KeyKpDelete = termbuf.KeyKpDelete
	KeyKpBegin  = termbuf.KeyKpBegin

	// Function keys.

	KeyF1  = termbuf.KeyF1
	KeyF2  = termbuf.KeyF2
	KeyF3  = termbuf.KeyF3
	KeyF4  = termbuf.KeyF4
	KeyF5  = termbuf.KeyF5
	KeyF6  = termbuf.KeyF6
	KeyF7  = termbuf.KeyF7
	KeyF8  = termbuf.KeyF8
	KeyF9  = termbuf.KeyF9
	KeyF10 = termbuf.KeyF10
	KeyF11 = termbuf.KeyF11
	KeyF12 = termbuf.KeyF12
	KeyF13 = termbuf.KeyF13
	KeyF14 = termbuf.KeyF14
	KeyF15 = termbuf.KeyF15
	KeyF16 = termbuf.KeyF16
	KeyF17 = termbuf.KeyF17
	KeyF18 = termbuf.KeyF18
	KeyF19 = termbuf.KeyF19
	KeyF20 = termbuf.KeyF20
	KeyF21 = termbuf.KeyF21
	KeyF22 = termbuf.KeyF22
	KeyF23 = termbuf.KeyF23
	KeyF24 = termbuf.KeyF24
	KeyF25 = termbuf.KeyF25
	KeyF26 = termbuf.KeyF26
	KeyF27 = termbuf.KeyF27
	KeyF28 = termbuf.KeyF28
	KeyF29 = termbuf.KeyF29
	KeyF30 = termbuf.KeyF30
	KeyF31 = termbuf.KeyF31
	KeyF32 = termbuf.KeyF32
	KeyF33 = termbuf.KeyF33
	KeyF34 = termbuf.KeyF34
	KeyF35 = termbuf.KeyF35
	KeyF36 = termbuf.KeyF36
	KeyF37 = termbuf.KeyF37
	KeyF38 = termbuf.KeyF38
	KeyF39 = termbuf.KeyF39
	KeyF40 = termbuf.KeyF40
	KeyF41 = termbuf.KeyF41
	KeyF42 = termbuf.KeyF42
	KeyF43 = termbuf.KeyF43
	KeyF44 = termbuf.KeyF44
	KeyF45 = termbuf.KeyF45
	KeyF46 = termbuf.KeyF46
	KeyF47 = termbuf.KeyF47
	KeyF48 = termbuf.KeyF48
	KeyF49 = termbuf.KeyF49
	KeyF50 = termbuf.KeyF50
	KeyF51 = termbuf.KeyF51
	KeyF52 = termbuf.KeyF52
	KeyF53 = termbuf.KeyF53
	KeyF54 = termbuf.KeyF54
	KeyF55 = termbuf.KeyF55
	KeyF56 = termbuf.KeyF56
	KeyF57 = termbuf.KeyF57
	KeyF58 = termbuf.KeyF58
	KeyF59 = termbuf.KeyF59
	KeyF60 = termbuf.KeyF60
	KeyF61 = termbuf.KeyF61
	KeyF62 = termbuf.KeyF62
	KeyF63 = termbuf.KeyF63

	// The following are keys defined in the Kitty keyboard protocol.
	// XXX: Investigate the names of these keys.

	KeyCapsLock    = termbuf.KeyCapsLock
	KeyScrollLock  = termbuf.KeyScrollLock
	KeyNumLock     = termbuf.KeyNumLock
	KeyPrintScreen = termbuf.KeyPrintScreen
	KeyPause       = termbuf.KeyPause
	KeyMenu        = termbuf.KeyMenu

	KeyMediaPlay        = termbuf.KeyMediaPlay
	KeyMediaPause       = termbuf.KeyMediaPause
	KeyMediaPlayPause   = termbuf.KeyMediaPlayPause
	KeyMediaReverse     = termbuf.KeyMediaReverse
	KeyMediaStop        = termbuf.KeyMediaStop
	KeyMediaFastForward = termbuf.KeyMediaFastForward
	KeyMediaRewind      = termbuf.KeyMediaRewind
	KeyMediaNext        = termbuf.KeyMediaNext
	KeyMediaPrev        = termbuf.KeyMediaPrev
	KeyMediaRecord

	KeyLowerVol = termbuf.KeyLowerVol
	KeyRaiseVol = termbuf.KeyRaiseVol
	KeyMute     = termbuf.KeyMute

	KeyLeftShift      = termbuf.KeyLeftShift
	KeyLeftAlt        = termbuf.KeyLeftAlt
	KeyLeftCtrl       = termbuf.KeyLeftCtrl
	KeyLeftSuper      = termbuf.KeyLeftSuper
	KeyLeftHyper      = termbuf.KeyLeftHyper
	KeyLeftMeta       = termbuf.KeyLeftMeta
	KeyRightShift     = termbuf.KeyRightShift
	KeyRightAlt       = termbuf.KeyRightAlt
	KeyRightCtrl      = termbuf.KeyRightCtrl
	KeyRightSuper     = termbuf.KeyRightSuper
	KeyRightHyper     = termbuf.KeyRightHyper
	KeyRightMeta      = termbuf.KeyRightMeta
	KeyIsoLevel3Shift = termbuf.KeyIsoLevel3Shift
	KeyIsoLevel5Shift = termbuf.KeyIsoLevel5Shift

	// Special names in C0.

	KeyBackspace = termbuf.KeyBackspace
	KeyTab       = termbuf.KeyTab
	KeyEnter     = termbuf.KeyEnter
	KeyReturn    = termbuf.KeyReturn
	KeyEscape    = termbuf.KeyEscape
	KeyEsc       = termbuf.KeyEsc

	// Special names in G0.

	KeySpace = termbuf.KeySpace
)

// KeyPressMsg represents a key press message.
type KeyPressMsg Key

// String implements [fmt.Stringer] and is quite useful for matching key
// events. For details, on what this returns see [Key.String].
func (k KeyPressMsg) String() string {
	return Key(k).String()
}

// Keystroke returns the keystroke representation of the [Key]. While less type
// safe than looking at the individual fields, it will usually be more
// convenient and readable to use this method when matching against keys.
//
// Note that modifier keys are always printed in the following order:
//   - ctrl
//   - alt
//   - shift
//   - meta
//   - hyper
//   - super
//
// For example, you'll always see "ctrl+shift+alt+a" and never
// "shift+ctrl+alt+a".
func (k KeyPressMsg) Keystroke() string {
	return termbuf.Key(k).Keystroke()
}

// Key returns the underlying key event. This is a syntactic sugar for casting
// the key event to a [Key].
func (k KeyPressMsg) Key() Key {
	return Key(k)
}

// KeyReleaseMsg represents a key release message.
type KeyReleaseMsg Key

// String implements [fmt.Stringer] and is quite useful for matching key
// events. For details, on what this returns see [Key.String].
func (k KeyReleaseMsg) String() string {
	return Key(k).String()
}

// Keystroke returns the keystroke representation of the [Key]. While less type
// safe than looking at the individual fields, it will usually be more
// convenient and readable to use this method when matching against keys.
//
// Note that modifier keys are always printed in the following order:
//   - ctrl
//   - alt
//   - shift
//   - meta
//   - hyper
//   - super
//
// For example, you'll always see "ctrl+shift+alt+a" and never
// "shift+ctrl+alt+a".
func (k KeyReleaseMsg) Keystroke() string {
	return termbuf.Key(k).Keystroke()
}

// Key returns the underlying key event. This is a convenience method and
// syntactic sugar to satisfy the [KeyMsg] interface, and cast the key event to
// [Key].
func (k KeyReleaseMsg) Key() Key {
	return Key(k)
}

// KeyMsg represents a key event. This can be either a key press or a key
// release event.
type KeyMsg interface {
	fmt.Stringer

	// Key returns the underlying key event.
	Key() Key
}

// Key represents a Key press or release event. It contains information about
// the Key pressed, like the runes, the type of Key, and the modifiers pressed.
// There are a couple general patterns you could use to check for key presses
// or releases:
//
//	// Switch on the string representation of the key (shorter)
//	switch msg := msg.(type) {
//	case KeyPressMsg:
//	    switch msg.String() {
//	    case "enter":
//	        fmt.Println("you pressed enter!")
//	    case "a":
//	        fmt.Println("you pressed a!")
//	    }
//	}
//
//	// Switch on the key type (more foolproof)
//	switch msg := msg.(type) {
//	case KeyMsg:
//	    // catch both KeyPressMsg and KeyReleaseMsg
//	    switch key := msg.Key(); key.Code {
//	    case KeyEnter:
//	        fmt.Println("you pressed enter!")
//	    default:
//	        switch key.Text {
//	        case "a":
//	            fmt.Println("you pressed a!")
//	        }
//	    }
//	}
//
// Note that [Key.Text] will be empty for special keys like [KeyEnter],
// [KeyTab], and for keys that don't represent printable characters like key
// combos with modifier keys. In other words, [Key.Text] is populated only for
// keys that represent printable characters shifted or unshifted (like 'a',
// 'A', '1', '!', etc.).
type Key struct {
	// Text contains the actual characters received. This usually the same as
	// [Key.Code]. When [Key.Text] is non-empty, it indicates that the key
	// pressed represents printable character(s).
	Text string

	// Mod represents modifier keys, like [ModCtrl], [ModAlt], and so on.
	Mod KeyMod

	// Code represents the key pressed. This is usually a special key like
	// [KeyTab], [KeyEnter], [KeyF1], or a printable character like 'a'.
	Code rune

	// ShiftedCode is the actual, shifted key pressed by the user. For example,
	// if the user presses shift+a, or caps lock is on, [Key.ShiftedCode] will
	// be 'A' and [Key.Code] will be 'a'.
	//
	// In the case of non-latin keyboards, like Arabic, [Key.ShiftedCode] is the
	// unshifted key on the keyboard.
	//
	// This is only available with the Kitty Keyboard Protocol or the Windows
	// Console API.
	ShiftedCode rune

	// BaseCode is the key pressed according to the standard PC-101 key layout.
	// On international keyboards, this is the key that would be pressed if the
	// keyboard was set to US PC-101 layout.
	//
	// For example, if the user presses 'q' on a French AZERTY keyboard,
	// [Key.BaseCode] will be 'q'.
	//
	// This is only available with the Kitty Keyboard Protocol or the Windows
	// Console API.
	BaseCode rune

	// IsRepeat indicates whether the key is being held down and sending events
	// repeatedly.
	//
	// This is only available with the Kitty Keyboard Protocol or the Windows
	// Console API.
	IsRepeat bool
}

// String implements [fmt.Stringer] and is quite useful for matching key
// events. It will return the textual representation of the [Key] if there is
// one, otherwise, it will fallback to [Key.Keystroke].
//
// For example, you'll always get "?" and instead of "shift+/" on a US ANSI
// keyboard.
func (k Key) String() string {
	return termbuf.Key(k).String()
}

// Keystroke returns the keystroke representation of the [Key]. While less type
// safe than looking at the individual fields, it will usually be more
// convenient and readable to use this method when matching against keys.
//
// Note that modifier keys are always printed in the following order:
//   - ctrl
//   - alt
//   - shift
//   - meta
//   - hyper
//   - super
//
// For example, you'll always see "ctrl+shift+alt+a" and never
// "shift+ctrl+alt+a".
func (k Key) Keystroke() string {
	return termbuf.Key(k).Keystroke()
}
