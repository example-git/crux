//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris || aix || zos
// +build darwin dragonfly freebsd linux netbsd openbsd solaris aix zos

package tuiloop

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/example-git/crux/foundation/outpost"
)

func (p *Program) initInput() (err error) {
	// Check if input is a terminal
	if f, ok := p.input.(outpost.File); ok && outpost.IsTerminal(f.Fd()) {
		p.ttyInput = f
		p.previousTtyInputState, err = outpost.MakeRaw(p.ttyInput.Fd())
		if err != nil {
			return fmt.Errorf("error entering raw mode: %w", err)
		}

		// OPTIM: We can use hard tabs and backspaces to optimize cursor
		// movements. This is based on termios settings support and whether
		// they exist and enabled.
		p.checkOptimizedMovements(p.previousTtyInputState)
	}

	if f, ok := p.output.(outpost.File); ok && outpost.IsTerminal(f.Fd()) {
		p.ttyOutput = f
	}

	return nil
}

const suspendSupported = true

// Send SIGTSTP to the entire process group.
func suspendProcess() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGCONT)
	defer signal.Stop(c)
	_ = syscall.Kill(0, syscall.SIGTSTP)
	// blocks until a CONT happens...
	<-c
}
