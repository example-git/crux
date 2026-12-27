//go:build !windows
// +build !windows

package clihelp

import (
	"io"
)

func enableVirtualTerminalProcessing(io.Writer) error { return nil }
