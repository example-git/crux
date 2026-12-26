//go:build !windows

package client

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"github.com/example-git/crux/internal/peercred"
)

// verifyUnixPeer fails unless the server on the other end of conn, a
// connection to the unix socket at path, runs as the current effective user.
func verifyUnixPeer(conn net.Conn, path string) error {
	return verifyUnixPeerUID(conn, path, os.Geteuid())
}

func verifyUnixPeerUID(conn net.Conn, path string, wantUID int) error {
	uid, err := connPeerUID(conn, path)
	if err != nil {
		return fmt.Errorf("failed to verify the owner of server socket %q: %w", path, err)
	}
	if uid != wantUID {
		return fmt.Errorf("server socket %q is owned by another user (uid %d, not %d)", path, uid, wantUID)
	}
	return nil
}

func connPeerUID(conn net.Conn, path string) (int, error) {
	uid, err := peercred.UID(conn)
	if !errors.Is(err, errors.ErrUnsupported) {
		return uid, err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("unsupported file info %T", fi.Sys())
	}
	return int(st.Uid), nil
}
