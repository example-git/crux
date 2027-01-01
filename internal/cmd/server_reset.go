package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/daemon"
	"github.com/spf13/cobra"
)

var (
	serverResetAllConfig   bool
	serverResetKeepService bool
	serverResetForce       bool
)

var serverResetCmd = &cobra.Command{
	Use:   "reset",
	Short: "Reset server identity, client authorizations, and OS service (or full Crux config)",
	Long: `Reset this host's Crux server configuration so it can be set up fresh with 'crux server setup'.

By default, stops and uninstalls the OS user service (unless --keep-service is passed)
and clears the server mTLS identity, authorized clients, authorization records, and
revocation history from connections.json. Outbound saved client connections and global
user config are preserved.

Pass --all-config to also clear saved client connections and pending pairings, and to
back up and reset global user configuration files (crux.json/cruxrc) under
~/.ai-cli/backups/config-<timestamp>/.`,
	Example: `  # Reset server identity, authorized clients, and OS service (interactive confirm)
  crux server reset

  # Reset both server state and global Crux user configuration (backed up first)
  crux server reset --all-config

  # Non-interactive server-only reset, keeping the installed OS service unit
  crux server reset --keep-service --force`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if !serverResetForce {
			input, ok := cmd.InOrStdin().(*os.File)
			if !ok || !outpost.IsTerminal(input.Fd()) {
				return errors.New("server reset requires confirmation; rerun with --force in non-interactive use")
			}
			prompt := "Reset server configuration (service, mTLS identity, authorized clients & revocation history)? [y/N] "
			if serverResetAllConfig {
				prompt = "Reset server configuration AND global Crux user config (backed up) + saved client connections? [y/N] "
			}
			if _, err := fmt.Fprint(cmd.ErrOrStderr(), prompt); err != nil {
				return err
			}
			answer, err := readEnrollmentApproval(cmd.Context(), input)
			if err != nil {
				return err
			}
			answer = strings.ToLower(strings.TrimSpace(answer))
			if answer != "y" && answer != "yes" {
				return errors.New("server reset cancelled")
			}
		}

		ctx := commandContext(cmd)
		if !serverResetKeepService && supportedDaemonOS() {
			err := daemon.Uninstall(ctx)
			switch {
			case err == nil:
				cmd.Println("Stopped and uninstalled Crux server service.")
			case errors.Is(err, daemon.ErrServiceNotInstalled):
			default:
				return err
			}
		}

		summary, err := connection.ResetServerState(ctx, serverResetAllConfig)
		if err != nil {
			return err
		}
		cmd.Printf(
			"Cleared server state (server-identity=%t, authorized=%d, records=%d, revocations=%d",
			summary.HadServerIdentity,
			summary.AuthorizedRemoved,
			summary.RecordsCleared,
			summary.RevocationsCleared,
		)
		if serverResetAllConfig {
			cmd.Printf(", connections=%d, pending-cleared=%t", summary.ConnectionsCleared, summary.PendingPairingsCleared)
		}
		cmd.Println(").")

		if serverResetAllConfig {
			cfgRes, err := config.ResetGlobalUserConfig()
			if err != nil {
				return err
			}
			if len(cfgRes.FilesReset) > 0 {
				cmd.Printf("Backed up and reset %d user config file(s) (backup: %s).\n", len(cfgRes.FilesReset), cfgRes.BackupDir)
			} else {
				cmd.Println("No user config files existed; defaults are active.")
			}
		}

		cmd.Println("Server configuration reset complete. Run `crux server setup` to initialize a fresh server.")
		return nil
	},
}

func init() {
	serverResetCmd.Flags().BoolVar(&serverResetAllConfig, "all-config", false, "Also back up and reset global user config (crux.json/cruxrc) and saved client connections")
	serverResetCmd.Flags().BoolVar(&serverResetKeepService, "keep-service", false, "Keep the installed OS user service instead of stopping and uninstalling it")
	serverResetCmd.Flags().BoolVarP(&serverResetForce, "force", "f", false, "Skip interactive reset confirmation")
	serverCmd.AddCommand(serverResetCmd)
}
