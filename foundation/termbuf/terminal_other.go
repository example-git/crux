//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !aix && !windows
// +build !darwin,!dragonfly,!freebsd,!linux,!netbsd,!openbsd,!solaris,!aix,!windows

package termbuf

import "github.com/example-git/crux/foundation/outpost"

func makeRaw(_, _ outpost.File) (inTtyState, outTtyState *outpost.State, err error) {
	return nil, nil, ErrPlatformNotSupported
}

func getSize(_, _ outpost.File) (w, h int, err error) {
	return 0, 0, ErrPlatformNotSupported
}

func getWinsize(_, _ outpost.File) (ws Winsize, err error) {
	return Winsize{}, ErrPlatformNotSupported
}

func optimizeMovements(*outpost.State) (useTabs, useBspace bool) {
	return false, false
}
