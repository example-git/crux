//go:build !linux && !windows

package mcp

import "syscall"

// killWithParent is a no-op on non-Linux Unix platforms.
func killWithParent(*syscall.SysProcAttr) {}
