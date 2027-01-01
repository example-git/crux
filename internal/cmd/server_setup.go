package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/daemon"
	"github.com/example-git/crux/internal/server"
	"github.com/spf13/cobra"
)

var (
	serverSetupHost           string
	serverSetupAdvertise      string
	serverSetupManager        string
	serverSetupWorkspaceRoots []string
	serverSetupForeground     bool
	serverSetupRequireConfirm bool
	serverSetupTTL            time.Duration
)

var serverSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Set up and pair a new authenticated Crux server",
	Long: `First-time host onboarding for authenticated mTLS remote access.

Creates the server Ed25519 identity, opens a temporary enrollment listener, prints a
one-time 'crux connect <name> --pair <code>' command, and installs/starts the OS user
service (launchd on macOS; systemd/openrc/runit on Linux). Use --foreground to run in
the current terminal instead.

When --advertise is omitted in an interactive terminal, Crux prompts from detected
non-loopback interfaces. Single-use setup tokens authorize automatically by default;
pass --require-confirm to require interactive [y/N] approval on the server. If the user
service is already running, setup automatically switches to zero-downtime 'crux server pair'.`,
	Example: `  # Interactive setup (auto-detects advertise interface and installs service)
  crux server setup

  # Non-interactive setup with explicit advertise address and workspace root
  crux server setup --host tcp://0.0.0.0:9090 --advertise tcp://192.0.2.10:9090 --workspace-root /srv/projects`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		hostURL, err := server.ParseHostURL(serverSetupHost)
		if err != nil {
			return fmt.Errorf("invalid setup host: %w", err)
		}
		if serverSetupTTL <= 0 {
			return errors.New("--enrollment-ttl must be positive")
		}
		// If a user service daemon is already installed and active on macOS or
		// Linux, switch seamlessly to zero-downtime live client pairing instead
		// of failing on port/service conflicts.
		if supportedDaemonOS() && !serverSetupForeground {
			if status, statusErr := daemon.Status(cmd.Context()); statusErr == nil && status.Active {
				targetHost := status.Metadata.Host
				if targetHost == "" {
					targetHost = serverSetupHost
				}
				cmd.Printf("Crux server service is already running at %s; switching to live client pairing.\n", targetHost)
				return runServerPair(cmd, targetHost, serverSetupAdvertise, "", serverSetupTTL, serverSetupRequireConfirm)
			} else if statusErr == nil {
				return fmt.Errorf("Crux server service is already installed (inactive) at %s; start it with `crux server daemon start` or remove it with `crux server daemon uninstall`", status.Metadata.Path)
			} else if !errors.Is(statusErr, daemon.ErrServiceNotInstalled) {
				return statusErr
			}
		}

		advertise, err := resolveAdvertiseAddress(cmd, hostURL, serverSetupAdvertise)
		if err != nil {
			return err
		}
		if err := validateServerSetupAddresses(hostURL, advertise); err != nil {
			return err
		}
		probe := server.NewServer(nil, hostURL.Scheme, hostURL.Host)
		if err := probe.SetWorkspaceRoots(serverSetupWorkspaceRoots); err != nil {
			return fmt.Errorf("configure workspace roots: %w", err)
		}
		if _, err := connection.EnsureServerIdentity(cmd.Context()); err != nil {
			return err
		}
		approver := setupEnrollmentApprover(cmd, serverSetupRequireConfirm)
		enrollment, err := connection.StartEnrollment(cmd.Context(), serverSetupHost, advertise, serverSetupTTL, approver)
		if err != nil {
			return err
		}
		defer enrollment.Close()
		cmd.Printf("Waiting for one client registration at %s (expires in %s).\n\nRun on the client:\n  crux connections pair <name> %s\n  (or: crux connect <name> --pair %s)\n\n",
			enrollment.Address(), serverSetupTTL.Round(time.Second), enrollment.SetupCode(), enrollment.SetupCode())
		result, err := enrollment.Wait(cmd.Context())
		if err != nil {
			return fmt.Errorf("client enrollment failed: %w", err)
		}
		if err := enrollment.Close(); err != nil {
			return fmt.Errorf("close enrollment listener: %w", err)
		}
		cmd.Printf("Authorized client %s (%s).\n", result.Name, shortFingerprint(result.Fingerprint))
		if supportedDaemonOS() && !serverSetupForeground {
			executable, err := os.Executable()
			if err != nil {
				return fmt.Errorf("resolve Crux executable: %w", err)
			}
			if resolved, err := filepath.EvalSymlinks(executable); err == nil {
				executable = resolved
			}
			installed, err := daemon.Install(cmd.Context(), daemon.Manager(serverSetupManager), executable, serverSetupHost, serverSetupWorkspaceRoots)
			if err != nil {
				return fmt.Errorf("client was authorized, but service installation failed: %w; recover with `crux server daemon install --host %s`", err, serverSetupHost)
			}
			cmd.Printf("Installed and started the Crux server with %s: %s\n", installed.Manager, installed.Path)
			return nil
		}
		cmd.Println("Pairing complete. Starting the server in the foreground.")
		return runServer(cmd, serverSetupHost, serverSetupWorkspaceRoots)
	},
}

func supportedDaemonOS() bool {
	return runtime.GOOS == "linux" || runtime.GOOS == "darwin"
}

func setupEnrollmentApprover(cmd *cobra.Command, requireConfirm bool) connection.EnrollmentApprover {
	if requireConfirm {
		return commandEnrollmentApprover(cmd)
	}
	return connection.SingleUseTokenApprover(func(c connection.EnrollmentCandidate) {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Single-use token accepted for client %q (%s).\n", c.ClientName, shortFingerprint(c.ClientFingerprint))
	})
}

func shortFingerprint(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}

func resolveAdvertiseAddress(cmd *cobra.Command, hostURL *url.URL, explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit), nil
	}
	if hostURL == nil || !wildcardHost(hostURL.Hostname()) {
		return "", nil
	}
	port, err := strconv.Atoi(hostURL.Port())
	if err != nil || port <= 0 {
		return "", nil
	}
	addrs, _ := connection.DetectNonLoopbackAddrs()
	input, isFile := cmd.InOrStdin().(*os.File)
	interactive := isFile && outpost.IsTerminal(input.Fd())
	if !interactive {
		if len(addrs) == 0 {
			return "", errors.New("--advertise tcp://HOST:PORT is required when --host uses a wildcard address")
		}
		var suggestions strings.Builder
		suggestions.WriteString("--advertise tcp://HOST:PORT is required when --host uses a wildcard address. Detected interfaces:\n")
		for _, a := range addrs {
			fmt.Fprintf(&suggestions, "  %s (%s): --advertise %s\n", a.Interface, ifaceFamily(a.IPv6), connection.FormatTCPAddress(a.IP, port))
		}
		return "", errors.New(strings.TrimRight(suggestions.String(), "\n"))
	}
	return promptAdvertiseAddress(cmd, input, addrs, port)
}

func promptAdvertiseAddress(cmd *cobra.Command, input *os.File, addrs []connection.NetworkInterfaceAddr, port int) (string, error) {
	out := cmd.ErrOrStderr()
	reader := bufio.NewReader(input)
	if len(addrs) == 0 {
		_, _ = fmt.Fprintf(out, "Enter advertise address (tcp://HOST:%d): ", port)
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			return "", err
		}
		return normalizePromptedAddress(strings.TrimSpace(line), port)
	}
	if len(addrs) == 1 {
		def := connection.FormatTCPAddress(addrs[0].IP, port)
		_, _ = fmt.Fprintf(out, "Detected %s. Advertise address [%s]: ", addrs[0].Interface, def)
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			return def, nil
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return def, nil
		}
		return normalizePromptedAddress(trimmed, port)
	}
	_, _ = fmt.Fprintln(out, "Select advertise address for client pairing:")
	for i, a := range addrs {
		_, _ = fmt.Fprintf(out, "  [%d] %s (%s) — %s\n", i+1, a.Interface, ifaceFamily(a.IPv6), connection.FormatTCPAddress(a.IP, port))
	}
	_, _ = fmt.Fprint(out, "  [c] Custom host or IP\nChoice [1]: ")
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return connection.FormatTCPAddress(addrs[0].IP, port), nil
	}
	choice := strings.TrimSpace(line)
	if choice == "" {
		return connection.FormatTCPAddress(addrs[0].IP, port), nil
	}
	if strings.EqualFold(choice, "c") {
		_, _ = fmt.Fprintf(out, "Enter advertise host or tcp://HOST:%d: ", port)
		custom, err := reader.ReadString('\n')
		if err != nil && custom == "" {
			return "", err
		}
		return normalizePromptedAddress(strings.TrimSpace(custom), port)
	}
	idx, err := strconv.Atoi(choice)
	if err == nil && idx >= 1 && idx <= len(addrs) {
		return connection.FormatTCPAddress(addrs[idx-1].IP, port), nil
	}
	return normalizePromptedAddress(choice, port)
}

func normalizePromptedAddress(raw string, defaultPort int) (string, error) {
	if raw == "" {
		return "", errors.New("advertise address cannot be empty")
	}
	if !strings.Contains(raw, "://") {
		if _, _, err := net.SplitHostPort(raw); err == nil {
			raw = "tcp://" + raw
		} else {
			raw = connection.FormatTCPAddress(raw, defaultPort)
		}
	}
	return connection.NormalizeConnectionAddress(raw)
}

func ifaceFamily(ipv6 bool) string {
	if ipv6 {
		return "IPv6"
	}
	return "IPv4"
}

func validateServerSetupAddresses(hostURL *url.URL, advertisedAddress string) error {
	if hostURL.Scheme != "tcp" {
		return errors.New("server setup requires a TCP host")
	}
	if hostURL.Path != "" || hostURL.Hostname() == "" || hostURL.Port() == "" {
		return errors.New("server setup --host must use tcp://HOST:PORT")
	}
	listenPort, err := strconv.Atoi(hostURL.Port())
	if err != nil || listenPort < 0 || listenPort > 65535 {
		return fmt.Errorf("server setup --host has an invalid port: %s", hostURL.String())
	}
	if listenPort == 0 {
		return errors.New("server setup does not support port 0; choose the final server port explicitly")
	}
	if server.IsLoopbackHost(hostURL) {
		return errors.New("server setup does not support loopback TCP hosts because the final loopback server does not require mutual TLS; use a non-loopback host")
	}
	if wildcardHost(hostURL.Hostname()) && advertisedAddress == "" {
		return errors.New("--advertise tcp://HOST:PORT is required when --host uses a wildcard address")
	}
	if advertisedAddress == "" {
		return nil
	}
	normalized, err := connection.NormalizeConnectionAddress(advertisedAddress)
	if err != nil {
		return fmt.Errorf("invalid --advertise address: %w", err)
	}
	advertisedURL, err := server.ParseHostURL(normalized)
	if err != nil {
		return fmt.Errorf("invalid --advertise address: %w", err)
	}
	if server.IsLoopbackHost(advertisedURL) {
		return errors.New("--advertise must use a non-loopback address for authenticated remote connections")
	}
	if advertisedURL.Port() != strconv.Itoa(listenPort) {
		return errors.New("--advertise must use the same port as --host so enrollment and the final server endpoint stay consistent")
	}
	return nil
}

func wildcardHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "" || (ip != nil && ip.IsUnspecified())
}

func init() {
	serverSetupCmd.Flags().StringVar(&serverSetupHost, "host", "tcp://0.0.0.0:9090", "Temporary enrollment and final server listen address")
	serverSetupCmd.Flags().StringVar(&serverSetupAdvertise, "advertise", "", "Reachable tcp://HOST:PORT embedded in the client setup code")
	serverSetupCmd.Flags().StringVar(&serverSetupManager, "manager", string(daemon.ManagerAuto), "Service manager: auto, launchd, systemd, openrc, or runit")
	serverSetupCmd.Flags().StringArrayVar(&serverSetupWorkspaceRoots, "workspace-root", nil, "Additional server workspace root (repeatable)")
	serverSetupCmd.Flags().BoolVar(&serverSetupForeground, "foreground", false, "Run in the foreground instead of installing a user service")
	serverSetupCmd.Flags().BoolVar(&serverSetupRequireConfirm, "require-confirm", false, "Require interactive [y/N] confirmation even for valid single-use setup tokens")
	serverSetupCmd.Flags().DurationVar(&serverSetupTTL, "enrollment-ttl", 10*time.Minute, "One-time enrollment code lifetime")
	serverCmd.AddCommand(serverSetupCmd)
}
