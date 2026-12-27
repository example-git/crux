//go:build !windows

package server

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/example-git/crux/internal/peercred"
)

// staleSocketDialTimeout bounds the probe used to detect whether a Unix
// socket file on disk is backed by a live listener.
const staleSocketDialTimeout = 200 * time.Millisecond

// listen binds a net.Listener on the given network and address.
//
// For unix sockets it self-heals from stale socket files: if the path
// already exists on disk, it first probes with a short net.DialTimeout.
// A successful dial means a live server owns the socket, so we proceed
// to net.Listen (which surfaces the usual "address already in use"
// error). A failed dial that isStaleSocketErr classifies as stale
// triggers an os.Remove of the path (ignoring fs.ErrNotExist) before
// the bind.
//
// Unix listeners only accept connections from the current effective UID
// (via [peercred.UID]) and only unlink their socket file on Close when
// the path still refers to the inode they bound.
func listen(network, address string) (net.Listener, bool, error) {
	var removedStale bool
	file := network == "unix" && address != "" && address[0] != '@'
	if file {
		parent := filepath.Dir(address)
		if _, err := os.Stat(parent); errors.Is(err, fs.ErrNotExist) {
			if err := os.MkdirAll(parent, 0o700); err != nil {
				return nil, false, err
			}
		} else {
			switch filepath.Base(parent) {
			case "crux", ".crux", "sockets", "run":
				_ = os.Chmod(parent, 0o700)
			}
		}
		if _, err := os.Stat(address); err == nil {
			conn, dialErr := net.DialTimeout(network, address, staleSocketDialTimeout) //nolint:noctx
			if dialErr == nil {
				// A live server owns the socket. Fall through to
				// net.Listen so the caller sees the standard
				// "address already in use" error.
				conn.Close()
			} else if isStaleSocketErr(dialErr) {
				rmErr := os.Remove(address)
				switch {
				case rmErr == nil:
					removedStale = true
				case errors.Is(rmErr, fs.ErrNotExist):
					// Another process removed it between our
					// stat and remove; treat as a no-op.
				default:
					return nil, false, rmErr
				}
			}
		}
	}
	//nolint:noctx
	ln, err := net.Listen(network, address)
	if err != nil {
		return nil, removedStale, err
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		return ln, removedStale, nil
	}
	if file {
		if err := os.Chmod(address, 0o600); err != nil {
			_ = ul.Close()
			return nil, removedStale, err
		}
	}
	ul.SetUnlinkOnClose(false)
	l := &unixListener{Listener: ul, path: address, expectedUID: os.Geteuid()}
	if file {
		if fi, err := os.Lstat(address); err == nil {
			l.bound = fi
		}
	}
	return l, removedStale, nil
}

// unixListener rejects other users' connections and removes its socket file
// on Close only while the path still refers to the socket it bound, unlike
// Go's default unlink which can remove a replacement server's socket.
type unixListener struct {
	net.Listener
	path        string
	expectedUID int
	bound       os.FileInfo
	unlinkOnce  sync.Once
}

// Accept returns the next connection that passes [checkPeerUID].
func (l *unixListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if err := checkPeerUID(conn, l.expectedUID); err != nil {
			slog.Warn("Rejected unix connection", "address", l.path, "error", err)
			_ = conn.Close()
			continue
		}
		return conn, nil
	}
}

// checkPeerUID fails unless conn's peer runs as wantUID or peer credentials are unsupported.
func checkPeerUID(conn net.Conn, wantUID int) error {
	uid, err := peercred.UID(conn)
	switch {
	case errors.Is(err, errors.ErrUnsupported):
		return nil
	case err != nil:
		return err
	case uid != wantUID:
		return fmt.Errorf("peer uid %d is not %d", uid, wantUID)
	}
	return nil
}

// Close removes the socket file if it is still the one this listener
// bound, then closes the listener.
func (l *unixListener) Close() error {
	l.unlinkOnce.Do(func() {
		if l.bound != nil {
			if current, err := os.Lstat(l.path); err == nil && os.SameFile(l.bound, current) {
				_ = os.Remove(l.path)
			}
		}
	})
	return l.Listener.Close()
}
