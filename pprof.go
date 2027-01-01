package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func pprofPortInUse(err error) bool {
	// Winsock reports WSAEADDRINUSE rather than the POSIX errno.
	return errors.Is(err, syscall.EADDRINUSE) || (runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10048)))
}

func listenPprof(profile, defaultPort string) (net.Listener, error) {
	profile = strings.TrimSpace(profile)
	auto := profile == "1" || strings.EqualFold(profile, "true")
	port := defaultPort
	if !auto {
		n, err := strconv.ParseUint(profile, 10, 16)
		if err != nil || n < 2 {
			return nil, fmt.Errorf("CRUX_PROFILE must be true, 1, or a port from 2 to 65535")
		}
		port = strconv.Itoa(int(n))
	}
	var lc net.ListenConfig
	listener, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:"+port)
	if auto && pprofPortInUse(err) {
		return lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	}
	return listener, err
}

func startPprof(profile string) {
	listener, err := listenPprof(profile, "6060")
	if err != nil {
		slog.Error("Failed to start pprof", "pid", os.Getpid(), "error", err)
		return
	}
	slog.Info("Serving pprof", "pid", os.Getpid(), "address", listener.Addr().String())
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	go func() {
		if err := http.Serve(listener, mux); err != nil {
			slog.Error("Failed to serve pprof", "pid", os.Getpid(), "error", err)
		}
	}()
}
