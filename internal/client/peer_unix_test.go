//go:build linux || darwin || freebsd

package client

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerifyUnixPeer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "s.sock")
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "unix", path)
	require.NoError(t, err)
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	require.NoError(t, err)
	defer conn.Close()

	require.NoError(t, verifyUnixPeer(conn, path))

	err = verifyUnixPeerUID(conn, path, os.Geteuid()+1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "owned by another user")
}
