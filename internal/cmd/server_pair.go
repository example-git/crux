package cmd

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/daemon"
	"github.com/example-git/crux/internal/server"
	"github.com/spf13/cobra"
)

var (
	serverPairHost           string
	serverPairAdvertise      string
	serverPairEnrollListen   string
	serverPairTTL            time.Duration
	serverPairRequireConfirm bool
)

var serverPairCmd = &cobra.Command{
	Use:   "pair",
	Short: "Pair an additional client with a running server (zero downtime)",
	Long: `Generate a one-time pairing code for an already-running Crux server.

Opens a temporary ephemeral enrollment listener without restarting the server daemon.
Once the client completes pairing, the running server admits it immediately.
Single-use setup tokens authorize automatically by default; pass --require-confirm
for interactive [y/N] approval on the server.`,
	Example: `  # Pair a new client with the installed daemon (auto-detects advertise IP interactively)
  crux server pair

  # Explicit target and advertise address
  crux server pair --server-host tcp://0.0.0.0:9090 --advertise tcp://192.0.2.10:9090`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		serverHost := strings.TrimSpace(serverPairHost)
		if serverHost == "" {
			if status, err := daemon.Status(cmd.Context()); err == nil && status.Metadata.Host != "" {
				serverHost = status.Metadata.Host
			} else {
				serverHost = "tcp://0.0.0.0:9090"
			}
		}
		return runServerPair(cmd, serverHost, serverPairAdvertise, serverPairEnrollListen, serverPairTTL, serverPairRequireConfirm)
	},
}

func runServerPair(cmd *cobra.Command, serverHost, advertise, enrollListen string, ttl time.Duration, requireConfirm bool) error {
	if ttl <= 0 {
		return errors.New("--enrollment-ttl must be positive")
	}
	hostURL, err := server.ParseHostURL(serverHost)
	if err != nil {
		return fmt.Errorf("invalid --server-host: %w", err)
	}
	if hostURL.Scheme != "tcp" || hostURL.Hostname() == "" || hostURL.Port() == "" {
		return errors.New("--server-host must use tcp://HOST:PORT")
	}
	if server.IsLoopbackHost(hostURL) {
		return errors.New("--server-host must be a non-loopback address for authenticated mTLS connections")
	}
	resolvedAdvertise, err := resolveAdvertiseAddress(cmd, hostURL, advertise)
	if err != nil {
		return err
	}
	finalAddr := serverHost
	if resolvedAdvertise != "" {
		finalAddr = resolvedAdvertise
	}
	normalizedFinal, err := connection.NormalizeConnectionAddress(finalAddr)
	if err != nil {
		return fmt.Errorf("invalid final server address: %w", err)
	}
	finalURL, err := url.Parse(normalizedFinal)
	if err != nil {
		return err
	}
	if strings.TrimSpace(enrollListen) == "" {
		enrollListen = "tcp://" + net.JoinHostPort(hostURL.Hostname(), "0")
	}
	enrollTemplate := "tcp://" + net.JoinHostPort(finalURL.Hostname(), finalURL.Port())
	if parsedListen, err := server.ParseHostURL(enrollListen); err == nil {
		if p, pErr := strconv.Atoi(parsedListen.Port()); pErr == nil && p > 0 {
			enrollTemplate = "tcp://" + net.JoinHostPort(finalURL.Hostname(), strconv.Itoa(p))
		}
	}
	if _, err := connection.EnsureServerIdentity(cmd.Context()); err != nil {
		return err
	}
	approver := setupEnrollmentApprover(cmd, requireConfirm)
	enrollment, err := connection.StartEnrollmentWithFinalAddress(cmd.Context(), enrollListen, enrollTemplate, normalizedFinal, ttl, approver)
	if err != nil {
		return err
	}
	defer enrollment.Close()

	cmd.Printf("Listening for one-time enrollment at %s -> server %s (expires in %s).\n\nRun on the client:\n  crux connections pair <name> %s\n  (or: crux connect <name> --pair %s)\n\n",
		enrollment.EnrollAddress(), enrollment.Address(), ttl.Round(time.Second), enrollment.SetupCode(), enrollment.SetupCode())
	result, err := enrollment.Wait(cmd.Context())
	if err != nil {
		return fmt.Errorf("client enrollment failed: %w", err)
	}
	if err := enrollment.Close(); err != nil {
		return fmt.Errorf("close enrollment listener: %w", err)
	}
	cmd.Printf("Authorized client %s (%s). The running server admits it immediately without restart.\n",
		result.Name, shortFingerprint(result.Fingerprint))
	return nil
}

func init() {
	serverPairCmd.Flags().StringVar(&serverPairHost, "server-host", "", "Target mTLS server address (defaults to installed daemon host, or tcp://0.0.0.0:9090)")
	serverPairCmd.Flags().StringVar(&serverPairAdvertise, "advertise", "", "Reachable tcp://HOST:PORT clients should connect to")
	serverPairCmd.Flags().StringVar(&serverPairEnrollListen, "enroll-listen", "", "Temporary enrollment listener address (defaults to an ephemeral port on --server-host's bind IP)")
	serverPairCmd.Flags().DurationVar(&serverPairTTL, "enrollment-ttl", 10*time.Minute, "One-time enrollment code lifetime")
	serverPairCmd.Flags().BoolVar(&serverPairRequireConfirm, "require-confirm", false, "Require interactive [y/N] confirmation even for valid single-use setup tokens")
	serverCmd.AddCommand(serverPairCmd)
}
