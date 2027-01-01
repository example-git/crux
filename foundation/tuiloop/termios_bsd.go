//go:build dragonfly || freebsd
// +build dragonfly freebsd

package tuiloop

import (
	"github.com/example-git/crux/foundation/outpost"
	"golang.org/x/sys/unix"
)

func (p *Program) checkOptimizedMovements(s *outpost.State) {
	p.useHardTabs = s.Oflag&unix.TABDLY == unix.TAB0
}
