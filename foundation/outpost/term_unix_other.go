//go:build aix || linux || solaris || zos
// +build aix linux solaris zos

package outpost

import "golang.org/x/sys/unix"

const (
	ioctlReadTermios  = unix.TCGETS
	ioctlWriteTermios = unix.TCSETS
)
