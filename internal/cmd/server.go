package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/internal/config"
	cruxlog "github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/server"
	"github.com/spf13/cobra"
)

var (
	serverHost           string
	serverWorkspaceRoots []string
)

func init() {
	serverCmd.Flags().StringVarP(&serverHost, "host", "H", server.DefaultHost(), "Server host (TCP or Unix socket)")
	serverCmd.Flags().StringArrayVar(&serverWorkspaceRoots, "workspace-root", nil, "Additional server workspace root (repeatable)")
	rootCmd.AddCommand(serverCmd)
}

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Run or manage a Crux server host",
	Long: `Host-side commands for running a Crux execution server.

  crux server setup     First-time setup: create mTLS identity, pair first client, install/start OS user service
  crux server pair      Add another client to a running server with zero downtime
  crux server daemon    Manage the installed OS user service (launchd on macOS; systemd/openrc/runit on Linux)
  crux server reset     Reset server identity, authorized clients, and OS service (--all-config resets user config too)
  crux server           Run the server directly in the foreground (local Unix socket by default, or mTLS TCP with --host)`,
	Example: `  # First-time remote host onboarding (auto-detects advertise IP interactively)
  crux server setup

  # Add another client to an already-running server without restarting it
  crux server pair

  # Check status and recent logs for the background server service
  crux server daemon status
  crux server daemon logs --lines 50

  # Reset server configuration (or add --all-config to back up and reset global user config too)
  crux server reset
  crux server reset --all-config

  # Run an authenticated TCP server directly in the foreground
  crux server --host tcp://0.0.0.0:9090 --workspace-root /srv/projects`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return runServer(cmd, serverHost, serverWorkspaceRoots)
	},
}

func runServer(cmd *cobra.Command, host string, workspaceRoots []string) error {
	dataDir, err := cmd.Flags().GetString("data-dir")
	if err != nil {
		return fmt.Errorf("failed to get data directory: %v", err)
	}
	debug, err := cmd.Flags().GetBool("debug")
	if err != nil {
		return fmt.Errorf("failed to get debug flag: %v", err)
	}
	hostURL, err := server.ParseHostURL(host)
	if err != nil {
		return fmt.Errorf("invalid server host: %v", err)
	}
	cfg, err := loadServerConfig(hostURL, dataDir, debug)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %v", err)
	}
	logFile := filepath.Join(config.GlobalCacheDir(), "server-"+safeHostName(hostURL), "crux.log")
	if outpost.IsTerminal(os.Stderr.Fd()) {
		cruxlog.Setup(logFile, debug, os.Stderr)
	} else {
		cruxlog.Setup(logFile, debug)
	}
	srv := server.NewServer(cfg, hostURL.Scheme, hostURL.Host)
	applySoftMemoryLimit()
	if err := srv.SetWorkspaceRoots(workspaceRoots); err != nil {
		return fmt.Errorf("configure workspace roots: %w", err)
	}
	if hostURL.Scheme == "tcp" && !server.IsLoopbackHost(hostURL) {
		if err := srv.EnableNetworkAuth(cmd.Context()); err != nil {
			return fmt.Errorf("configure network authentication: %w", err)
		}
	}
	srv.SetLogger(slog.Default())
	slog.Info("Starting Crux server...", "addr", host)
	errch := make(chan error, 1)
	sigch := make(chan os.Signal, 1)
	sigs := []os.Signal{os.Interrupt}
	sigs = append(sigs, addSignals(sigs)...)
	signal.Notify(sigch, sigs...)
	defer signal.Stop(sigch)
	go func() { errch <- srv.ListenAndServe() }()
	select {
	case <-sigch:
		slog.Info("Received interrupt signal...")
	case err = <-errch:
		if err != nil && !errors.Is(err, server.ErrServerClosed) {
			_ = srv.Close()
			slog.Error("Server error", "error", err)
			return fmt.Errorf("server error: %v", err)
		}
	}
	if errors.Is(err, server.ErrServerClosed) {
		return nil
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Second)
	defer cancel()
	slog.Info("Shutting down...")
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("Failed to shutdown server", "error", err)
		return fmt.Errorf("failed to shutdown server: %v", err)
	}
	return nil
}

func loadServerConfig(hostURL *url.URL, dataDir string, debug bool) (*config.ConfigStore, error) {
	if hostURL.Scheme == "tcp" && !server.IsLoopbackHost(hostURL) {
		return nil, nil
	}
	return config.Load(config.GlobalWorkspaceDir(), dataDir, debug)
}
