package tuiloop

import "github.com/example-git/crux/foundation/termbuf"

// KeyMod represents modifier keys.
type KeyMod = termbuf.KeyMod

// Modifier keys.
const (
	ModShift = termbuf.ModShift
	ModAlt   = termbuf.ModAlt
	ModCtrl  = termbuf.ModCtrl
	ModMeta  = termbuf.ModMeta

	// These modifiers are used with the Kitty protocol.
	// XXX: Meta and Super are swapped in the Kitty protocol,
	// this is to preserve compatibility with XTerm modifiers.

	ModHyper = termbuf.ModHyper
	ModSuper = termbuf.ModSuper // Windows/Command keys

	// These are key lock states.

	ModCapsLock   = termbuf.ModCapsLock
	ModNumLock    = termbuf.ModNumLock
	ModScrollLock = termbuf.ModScrollLock // Defined in Windows API only
)
