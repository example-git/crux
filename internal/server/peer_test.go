//go:build linux || darwin || freebsd

package server

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "crux-peer-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestUnixListenerRejectsWrongPeerUID(t *testing.T) {
	t.Parallel()

	path := filepath.Join(shortSocketDir(t), "p.sock")

	ln, _, err := listen("unix", path)
	require.NoError(t, err)
	defer ln.Close()

	ul, ok := ln.(*unixListener)
	require.True(t, ok)
	ul.expectedUID = os.Geteuid() + 1

	acceptDone := make(chan error, 1)
	go func() {
		conn, acceptErr := ln.Accept()
		if conn != nil {
			_ = conn.Close()
		}
		acceptDone <- acceptErr
	}()

	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(context.Background(), "unix", path)
	require.NoError(t, err)
	defer conn.Close()

	// The listener must reject the mismatched peer and close the server end.
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	_, readErr := conn.Read(buf)
	require.Error(t, readErr, "expected server to close rejected peer connection")

	require.NoError(t, ln.Close())
	require.Error(t, <-acceptDone)
}

func TestUnixListenerCloseDoesNotRemoveReplacementSocket(t *testing.T) {
	t.Parallel()

	path := filepath.Join(shortSocketDir(t), "r.sock")

	ln1, _, err := listen("unix", path)
	require.NoError(t, err)

	// Simulate a replacement server binding the same path after removing it.
	require.NoError(t, os.Remove(path))
	ln2, _, err := listen("unix", path)
	require.NoError(t, err)
	defer ln2.Close()

	// Closing the older listener must not unlink ln2's socket inode.
	require.NoError(t, ln1.Close())
	_, err = os.Lstat(path)
	require.NoError(t, err, "replacement socket must remain on disk")
}
