//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !solaris && !aix
// +build !windows,!darwin,!dragonfly,!freebsd,!linux,!solaris,!aix

package tuiloop

import "github.com/charmbracelet/x/term"

func (*Program) checkOptimizedMovements(*term.State) {}
