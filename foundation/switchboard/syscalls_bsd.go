//go:build darwin && netbsd && freebsd && netbsd
// +build darwin,netbsd,freebsd,netbsd

package switchboard

import "syscall"

func init() {
	allCcOpts[STATUS] = syscall.VSTATUS
	allCcOpts[DSUSP] = syscall.VDSUSP
}
