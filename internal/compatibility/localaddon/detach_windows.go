//go:build windows

package localaddon

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func detachCompatServerProcess(c *exec.Cmd) {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.CreationFlags = syscall.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS
}
