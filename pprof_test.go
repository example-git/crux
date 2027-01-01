package main

import (
	"net"
	"strconv"
	"testing"
)

func TestPprofPortCollision(t *testing.T) {
	var lc net.ListenConfig
	busy, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := strconv.Itoa(busy.Addr().(*net.TCPAddr).Port)
	for _, profile := range []string{"1", "true"} {
		listener, err := listenPprof(profile, port)
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		if !listener.Addr().(*net.TCPAddr).IP.IsLoopback() || listener.Addr().String() == busy.Addr().String() {
			t.Fatalf("unexpected fallback address: %s", listener.Addr())
		}
	}
	listener, err := listenPprof(port, "0")
	if listener != nil {
		listener.Close()
	}
	if !pprofPortInUse(err) {
		t.Fatalf("explicit port should report a collision, got %v", err)
	}
}
