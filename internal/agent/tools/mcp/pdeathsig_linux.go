package mcp

import "syscall"

// killWithParent ties a child stdio server's lifetime to the OS thread that
// started it on Linux so a crashed Crux process does not leave orphans.
func killWithParent(attr *syscall.SysProcAttr) {
	attr.Pdeathsig = syscall.SIGKILL
}
