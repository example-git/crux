//go:build linux || darwin || freebsd

package peercred

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnixPeerCredentials(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "p.sock")
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	defer ln.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	clientConn, err := net.Dial("unix", path)
	require.NoError(t, err)
	defer clientConn.Close()

	serverConn := <-accepted
	defer serverConn.Close()

	for _, conn := range []net.Conn{clientConn, serverConn} {
		uid, err := UID(conn)
		require.NoError(t, err)
		require.Equal(t, os.Geteuid(), uid)

		if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
			pid, err := PID(conn)
			require.NoError(t, err)
			require.Equal(t, os.Getpid(), pid)
		}
	}
}
