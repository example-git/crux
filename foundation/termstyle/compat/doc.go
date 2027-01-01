// Package compat is a compatibility layer for Lip Gloss that provides a way to
// deal with the hassle of setting up a writer. It's impure because it uses
// global variables, is not thread-safe, and only works with the default
// standard I/O streams.
//
// In case you want [os.Stderr] to be used as the default writer, you can set
// both [Writer] and [HasDarkBackground] to use [os.Stderr] with
// the following code:
//
//	import (
//		"os"
//
//		"github.com/example-git/crux/foundation/spectrum"
//		"github.com/example-git/crux/foundation/termstyle"
//		"github.com/example-git/crux/foundation/termstyle/compat"
//	)
//
//	func init() {
//		compat.Writer = spectrum.NewWriter(os.Stderr, os.Environ())
//		compat.HasDarkBackground, _ = termstyle.HasDarkBackground(os.Stdin, os.Stderr)
//	}
package compat
