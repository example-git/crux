//go:build !windows

package localaddon

import (
	"os/exec"
	"syscall"
)

func detachCompatServerProcess(c *exec.Cmd) {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.Setsid = true
}
