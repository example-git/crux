//go:build windows
// +build windows

package clihelp

import (
	"fmt"
	"io"

	"github.com/example-git/crux/foundation/outpost"
	"golang.org/x/sys/windows"
)

func enableVirtualTerminalProcessing(w io.Writer) error {
	f, ok := w.(outpost.File)
	if !ok || !outpost.IsTerminal(f.Fd()) {
		return nil
	}
	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(f.Fd()), &mode); err != nil {
		return fmt.Errorf("error getting console mode: %w", err)
	}

	if err := windows.SetConsoleMode(windows.Handle(f.Fd()),
		mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return fmt.Errorf("error setting console mode: %w", err)
	}

	return nil
}
