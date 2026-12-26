//go:build !linux && !darwin

package peercred

import "syscall"

func rawPID(syscall.RawConn) (int, error) {
	return 0, unsupported()
}
