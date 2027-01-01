//go:build darwin
// +build darwin

package switchboard

import "syscall"

func init() {
	allLineOpts[IUTF8] = syscall.IUTF8
}
