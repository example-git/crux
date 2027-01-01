//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || aix
// +build darwin dragonfly freebsd linux netbsd openbsd solaris aix

package termbuf

import (
	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/foundation/switchboard"
)

func makeRaw(inTty, outTty outpost.File) (inTtyState, outTtyState *outpost.State, err error) {
	if inTty == nil && outTty == nil {
		return nil, nil, ErrNotTerminal
	}

	// Check if we have a terminal.
	for _, f := range []outpost.File{inTty, outTty} {
		if f == nil {
			continue
		}
		inTtyState, err = outpost.MakeRaw(f.Fd())
		if err == nil {
			break
		}
	}

	if err != nil {
		return nil, nil, err //nolint:wrapcheck
	}

	return inTtyState, outTtyState, nil
}

func getWinsize(inTty, outTty outpost.File) (ws Winsize, err error) {
	// Try both inTty and outTty to get the size.
	err = ErrNotTerminal
	for _, f := range []outpost.File{inTty, outTty} {
		if f == nil {
			continue
		}
		size, err := switchboard.GetWinsize(int(f.Fd()))
		if err == nil {
			return Winsize(*size), nil
		}
	}
	return
}

func getSize(inTty, outTty outpost.File) (w, h int, err error) {
	ws, err := getWinsize(inTty, outTty)
	return int(ws.Col), int(ws.Row), err
}

func optimizeMovements(state *outpost.State) (useTabs, useBspace bool) {
	return supportsHardTabs(uint64(state.Oflag)), supportsBackspace(uint64(state.Lflag)) //nolint:unconvert,nolintlint
}
