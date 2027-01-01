//go:build darwin || linux || solaris || aix
// +build darwin linux solaris aix

package tuiloop

import (
	"github.com/example-git/crux/foundation/outpost"
	"golang.org/x/sys/unix"
)

func (p *Program) checkOptimizedMovements(s *outpost.State) {
	p.useHardTabs = s.Oflag&unix.TABDLY == unix.TAB0
	p.useBackspace = s.Lflag&unix.BSDLY == unix.BS0
}
