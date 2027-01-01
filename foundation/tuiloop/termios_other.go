//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !solaris && !aix
// +build !windows,!darwin,!dragonfly,!freebsd,!linux,!solaris,!aix

package tuiloop

import "github.com/example-git/crux/foundation/outpost"

func (*Program) checkOptimizedMovements(*outpost.State) {}
