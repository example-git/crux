package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"strconv"
	"strings"
	"syscall"
)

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
	listener, err := net.Listen("tcp", "127.0.0.1:"+port)
	if auto && errors.Is(err, syscall.EADDRINUSE) {
		return net.Listen("tcp", "127.0.0.1:0")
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
