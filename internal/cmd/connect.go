package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/workspace"
	"github.com/spf13/cobra"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	connectLocalDaemon bool
	connectInProcess   bool
	connectPairCode    string
)

var connectCmd = &cobra.Command{
	Use:   "connect [name]",
	Short: "Connect to a remote Crux server, pair a new one, or attach to the local daemon",
	Long: `Client-side entry point for connecting to Crux execution backends.

  crux connect                         Open the full-screen Server & Connections hub
  crux connect <name> --pair <code>    Pair with a remote server using a one-time setup code and browse its workspaces
  crux connect <name>                  Browse workspaces and directories on a saved remote server
  crux connect --local-daemon          Attach to the persistent local Unix socket / named-pipe daemon
  crux connect --in-process            Run locally in a single process`,
	Example: `  # Open the interactive Server & Connections hub
  crux connect

  # Pair with a remote server using the code printed by 'crux server setup' or 'crux server pair'
  crux connect prod --pair SETUP_CODE

  # Open the full-screen workspace browser on a saved server
  crux connect prod

  # Attach directly to a remote directory without opening the browser
  crux connect prod --cwd /srv/projects/api`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if connectLocalDaemon && connectInProcess {
			return errors.New("--local-daemon and --in-process are mutually exclusive")
		}
		if connectPairCode != "" {
			if len(args) != 1 {
				return errors.New("--pair requires a connection name: crux connect <name> --pair <setup-code>")
			}
			saved, err := connection.Pair(cmd.Context(), args[0], connectPairCode)
			if err != nil {
				return err
			}
			if err := waitForPairedServer(cmd.Context(), saved); err != nil {
				return fmt.Errorf("paired and saved connection %s, but the server did not become ready: %w", saved.Name, err)
			}
			cmd.Printf("Paired connection %s with %s.\n", saved.Name, saved.Address)
		}
		if connectInProcess {
			return runWithWorkspaceSupervisor(cmd, workspaceSwitchTarget{Mode: workspace.EndpointInProcess})
		}
		if connectLocalDaemon {
			return runWithWorkspaceSupervisor(cmd, workspaceSwitchTarget{Mode: workspace.EndpointLocalDaemon})
		}
		if len(args) == 1 {
			name := strings.TrimSpace(args[0])
			saved, exists, err := connection.Get(cmd.Context(), name)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("saved connection not found: %s (use --pair <setup-code> to pair a new server)", name)
			}
			cwdChanged := cmd.Flags().Lookup("cwd") != nil && cmd.Flags().Lookup("cwd").Changed
			if cwdChanged {
				cwd, err := ResolveCwd(cmd)
				if err != nil {
					return err
				}
				return runWithWorkspaceSupervisor(cmd, workspaceSwitchTarget{
					Mode:           workspace.EndpointRemote,
					ConnectionName: saved.Name,
					Path:           cwd,
				})
			}
			prevConn := connectionName
			connectionName = saved.Name
			defer func() { connectionName = prevConn }()
			return runServerMenu(cmd)
		}

		// No target specified: open the interactive Server & Connections hub
		// when running in a terminal.
		if !outpost.IsTerminal(os.Stdin.Fd()) || !outpost.IsTerminal(os.Stdout.Fd()) {
			return errors.New("specify a connection name, --local-daemon, or --in-process in non-interactive mode")
		}
		return runConnectionsHub(cmd)
	},
}

func readGlobalConfigString(path string) string {
	data, err := os.ReadFile(config.GlobalConfigData())
	if err != nil || len(data) == 0 {
		return ""
	}
	res := gjson.GetBytes(data, path)
	if res.Type != gjson.String {
		return ""
	}
	return strings.TrimSpace(res.String())
}

func setGlobalConfigField(path string, value any) error {
	cfgPath := config.GlobalConfigData()
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		data = []byte("{}\n")
	}
	updated, err := sjson.SetBytes(data, path, value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		return err
	}
	return config.AtomicWriteFile(cfgPath, updated, 0o600)
}

func clearGlobalDefaultConnection() error {
	if err := setGlobalConfigField("options.default_connection", ""); err != nil {
		return err
	}
	if readGlobalConfigString("options.execution_mode") == config.ExecutionModeRemote {
		return setGlobalConfigField("options.execution_mode", config.ExecutionModeInProcess)
	}
	return nil
}

func init() {
	connectCmd.Flags().BoolVar(&connectLocalDaemon, "local-daemon", false, "Attach to the persistent local Unix socket / named-pipe server")
	connectCmd.Flags().BoolVar(&connectInProcess, "in-process", false, "Run locally in-process")
	connectCmd.Flags().StringVar(&connectPairCode, "pair", "", "Pair with a one-time setup code before connecting")
	rootCmd.AddCommand(connectCmd)
}
