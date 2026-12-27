package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/server"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/example-git/crux/internal/ui/menushell"
	ui "github.com/example-git/crux/internal/ui/model"
	"github.com/example-git/crux/internal/version"
	"github.com/example-git/crux/internal/workspace"
	"github.com/spf13/cobra"
)

type workspaceSwitchTarget struct {
	Mode           workspace.EndpointMode
	ConnectionName string
	WorkspaceID    string
	Path           string
}

var forceLocalMode bool

func resolveStartupExecutionTarget(cmd *cobra.Command) workspaceSwitchTarget {
	if forceLocalMode {
		return workspaceSwitchTarget{Mode: workspace.EndpointInProcess}
	}
	if connectionName != "" {
		return workspaceSwitchTarget{Mode: workspace.EndpointRemote, ConnectionName: connectionName}
	}
	if hostFlag := cmd.Flags().Lookup("host"); hostFlag != nil && hostFlag.Changed {
		return workspaceSwitchTarget{Mode: workspace.EndpointLocalDaemon}
	}
	if useClientServer() {
		return workspaceSwitchTarget{Mode: workspace.EndpointLocalDaemon}
	}
	switch readGlobalConfigString("options.execution_mode") {
	case config.ExecutionModeLocalDaemon:
		return workspaceSwitchTarget{Mode: workspace.EndpointLocalDaemon}
	case config.ExecutionModeRemote:
		if def := readGlobalConfigString("options.default_connection"); def != "" {
			return workspaceSwitchTarget{Mode: workspace.EndpointRemote, ConnectionName: def}
		}
	}
	return workspaceSwitchTarget{Mode: workspace.EndpointInProcess}
}

func runConnectionsHub(cmd *cobra.Command) error {
	model := menushell.NewConnections(dialog.ServerTabConnections)
	var environment termbuf.Environ = os.Environ()
	program := tuiloop.NewProgram(model, tuiloop.WithEnvironment(environment), tuiloop.WithContext(cmd.Context()))
	if _, err := program.Run(); err != nil {
		return fmt.Errorf("run connections hub: %w", err)
	}
	picked := model.Target()
	if picked == nil {
		return nil
	}
	return runWithWorkspaceSupervisor(cmd, workspaceSwitchTarget{
		Mode:           picked.Mode,
		ConnectionName: picked.ConnectionName,
		WorkspaceID:    picked.WorkspaceID,
		Path:           picked.Path,
	})
}

func runWithWorkspaceSupervisor(cmd *cobra.Command, initial workspaceSwitchTarget) error {
	target := initial
	first := true
	for {
		ws, cleanup, err := openWorkspaceTarget(cmd, target)
		if err != nil {
			if !first {
				slog.Error("Workspace switch failed", "mode", target.Mode, "connection", target.ConnectionName, "error", err)
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Could not switch to %s (%s): %v\n", target.Mode, target.ConnectionName, err)
				// Fall back cleanly to local in-process if a remote switch fails.
				if target.Mode != workspace.EndpointInProcess {
					target = workspaceSwitchTarget{Mode: workspace.EndpointInProcess}
					continue
				}
			}
			return err
		}
		first = false

		com := common.DefaultCommon(ws)
		model := ui.New(com, "", false, "")
		inputFilter := ui.NewFilter()
		var environment termbuf.Environ = os.Environ()
		program := tuiloop.NewProgram(
			model,
			tuiloop.WithEnvironment(environment),
			tuiloop.WithContext(cmd.Context()),
			tuiloop.WithFilter(inputFilter.Filter),
			tuiloop.WithInputCoalescer(inputFilter.Coalesce),
		)
		go ws.Subscribe(program)
		_, runErr := program.Run()
		next := model.RequestedSwitch()
		cleanup()
		if runErr != nil {
			slog.Error("TUI run error", "error", runErr)
			return errors.New("Crux crashed. Copy the stack trace above and report it at https://github.com/example-git/crux/issues/new?template=bug.yml")
		}
		if next == nil {
			if target.Mode == workspace.EndpointInProcess {
				printSessionResume(model)
			}
			return nil
		}
		target = workspaceSwitchTarget{
			Mode:           next.Mode,
			ConnectionName: next.ConnectionName,
			WorkspaceID:    next.WorkspaceID,
			Path:           next.Path,
		}
	}
}

func openWorkspaceTarget(cmd *cobra.Command, target workspaceSwitchTarget) (workspace.Workspace, func(), error) {
	switch target.Mode {
	case workspace.EndpointInProcess:
		return setupLocalWorkspace(cmd)
	case workspace.EndpointLocalDaemon:
		prevConn := connectionName
		connectionName = ""
		defer func() { connectionName = prevConn }()
		ws, cleanup, err := setupClientServerWorkspace(cmd)
		if err != nil {
			return nil, nil, err
		}
		if cw, ok := ws.(*workspace.ClientWorkspace); ok {
			cw.SetEndpointInfo(workspace.EndpointInfo{
				Mode:    workspace.EndpointLocalDaemon,
				Address: clientHost,
			})
		}
		return ws, cleanup, nil
	case workspace.EndpointRemote:
		return openRemoteWorkspaceTarget(cmd, target)
	default:
		return setupLocalWorkspace(cmd)
	}
}

func openRemoteWorkspaceTarget(cmd *cobra.Command, target workspaceSwitchTarget) (workspace.Workspace, func(), error) {
	saved, exists, err := connection.Get(cmd.Context(), target.ConnectionName)
	if err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, fmt.Errorf("saved connection not found: %s", target.ConnectionName)
	}
	hostURL, err := server.ParseHostURL(saved.Address)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid saved connection address: %w", err)
	}
	if err := ensureServer(cmd, hostURL); err != nil {
		return nil, nil, err
	}
	localCwd, err := ResolveCwd(cmd)
	if err != nil {
		return nil, nil, err
	}
	remotePath := target.Path
	if remotePath == "" {
		remotePath = localCwd
	}
	workspaceClient, err := client.NewAuthenticatedClient(remotePath, saved)
	if err != nil {
		return nil, nil, err
	}
	retire := true
	defer func() {
		if retire {
			_ = workspaceClient.RetireClient(context.Background())
		}
	}()
	debug, _ := cmd.Flags().GetBool("debug")
	if _, err := workspaceClient.NegotiateRemoteRuntime(cmd.Context()); err != nil {
		return nil, nil, err
	}
	var remoteWorkspace *proto.Workspace
	request := proto.Workspace{Path: remotePath, Debug: debug, Version: version.Version, AuthorityMode: "client"}
	revision := uint64(1)
	if target.WorkspaceID != "" {
		remoteWorkspace, err = workspaceClient.OpenWorkspace(cmd.Context(), target.WorkspaceID)
		if err != nil {
			return nil, nil, err
		}
		request.Path = remoteWorkspace.Path
		request.DataDir = remoteWorkspace.RequestedDataDir
		request.Channels = remoteWorkspace.Channels
		request.YOLO = remoteWorkspace.YOLO
		if remoteWorkspace.Authority == nil {
			return nil, nil, errors.New("remote workspace has no accepted authority")
		}
		request.AuthorityMode = remoteWorkspace.Authority.Mode
		if request.AuthorityMode == "client" {
			revision = remoteWorkspace.Authority.Revision + 1
		}
	}
	if request.AuthorityMode == "client" {
		request.Runtime, err = collectRemoteProviderStateForClient(cmd.Context(), workspaceClient, debug, revision, request.Path)
		if err != nil {
			return nil, nil, err
		}
		if remoteWorkspace != nil {
			if _, err := workspaceClient.ReplaceRemoteRuntime(cmd.Context(), remoteWorkspace.ID, remoteWorkspace.Authority.Revision, *request.Runtime); err != nil {
				return nil, nil, err
			}
		}
	}
	remoteWorkspace, err = workspaceClient.CreateWorkspace(cmd.Context(), request)
	if err != nil {
		return nil, nil, err
	}
	clientWorkspace := workspace.NewClientWorkspace(workspaceClient, *remoteWorkspace)
	clientWorkspace.SetEndpointInfo(workspace.EndpointInfo{
		Mode:           workspace.EndpointRemote,
		ConnectionName: saved.Name,
		Address:        saved.Address,
		WorkspaceID:    remoteWorkspace.ID,
	})
	retire = false
	if remoteWorkspace.Config != nil && remoteWorkspace.Config.IsConfigured() {
		if err := clientWorkspace.InitCoderAgent(cmd.Context()); err != nil {
			slog.Error("Failed to initialize coder agent", "error", err)
		}
	}
	return clientWorkspace, clientWorkspace.Shutdown, nil
}
