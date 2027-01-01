//go:build windows
// +build windows

package tuiloop

import "github.com/example-git/crux/foundation/outpost"

func (p *Program) checkOptimizedMovements(*outpost.State) {
	p.useHardTabs = true
	p.useBackspace = true
}
