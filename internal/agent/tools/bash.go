package tools

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/example-git/crux/foundation/ansi"

	fantasy "github.com/example-git/crux/foundation"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/fsext"
	"github.com/example-git/crux/internal/pathtranslate"
	"github.com/example-git/crux/internal/permission"
	"github.com/example-git/crux/internal/shell"
	"github.com/example-git/crux/internal/subagentscript"
	"github.com/example-git/crux/internal/task"
)

type BashParams struct {
	Description     string `json:"description,omitempty" description:"Optional but strongly encouraged: a short user-facing label explaining the purpose of the command (about 30 characters)."`
	Command         string `json:"command" description:"The command to execute"`
	WorkingDir      string `json:"working_dir,omitempty" description:"The working directory to execute the command in (defaults to current directory)"`
	RunInBackground bool   `json:"run_in_background,omitempty" description:"Set to true (boolean) to run this command in the background. Use task_output to read the output later."`
	TTY             bool   `json:"tty,omitempty" description:"Set to true (boolean) to run this foreground command in a real interactive terminal. Use this for sudo and other commands that require a TTY or terminal input."`
	Timeout         int    `json:"timeout,omitempty" description:"Seconds to wait for the command to finish before it is killed and the call fails (default: 120, max: 600)"`
}

type BashPermissionsParams struct {
	Description     string `json:"description"`
	Command         string `json:"command"`
	WorkingDir      string `json:"working_dir"`
	RunInBackground bool   `json:"run_in_background"`
	TTY             bool   `json:"tty"`
	Timeout         int    `json:"timeout"`
}

type BashResponseMetadata struct {
	StartTime        int64  `json:"start_time"`
	EndTime          int64  `json:"end_time"`
	Output           string `json:"output"`
	OutputRef        string `json:"output_ref,omitempty"`
	Description      string `json:"description"`
	WorkingDirectory string `json:"working_directory"`
	Background       bool   `json:"background,omitempty"`
	ShellID          string `json:"shell_id,omitempty"`
}

const (
	BashToolName = "bash"

	DefaultBashTimeout = 120 // Seconds before a foreground command is killed
	MaxBashTimeout     = 600
	MaxOutputLength    = 30000
	BashNoOutput       = "no output"
)

//go:embed bash.md.tpl
var bashDescriptionTmpl []byte

var bashDescriptionTpl = template.Must(
	template.New("bashDescription").
		Parse(string(bashDescriptionTmpl)),
)

type bashDescriptionData struct {
	BannedCommands  string
	MaxOutputLength int
	GhAvailable     bool
}

// policyOverrides and bannedCommands intentionally omit operator debugging
// tools such as sudo, ssh, scp, env, nohup, and xargs (and Crux does not force
// git core.hooksPath=/dev/null or core.fsmonitor=false).
//
// Security design note: Crux is designed for trusted local workspaces and
// incident debugging where the operator owns the machine. Hardcoding shell
// wrapper or remote-admin bans here blocks legitimate troubleshooting workflows;
// untrusted boundaries are enforced at external plugins, remote mTLS, and
// outbound provider/network layers instead.
var policyOverrides = []string{
	"ssh",
	"scp",
}

var bannedCommands = []string{
	// Network/Download tools
	"alias",
	"aria2c",
	"axel",
	"chrome",
	"curl",
	"curlie",
	"firefox",
	"http-prompt",
	"httpie",
	"links",
	"lynx",
	"nc",
	"safari",
	"telnet",
	"w3m",
	"wget",
	"xh",

	// System administration
	"doas",
	"su",

	// Package managers
	"apk",
	"apt",
	"apt-cache",
	"apt-get",
	"dnf",
	"dpkg",
	"emerge",
	"home-manager",
	"makepkg",
	"opkg",
	"pacman",
	"paru",
	"pkg",
	"pkg_add",
	"pkg_delete",
	"portage",
	"rpm",
	"yay",
	"yum",
	"zypper",

	// System modification
	"at",
	"batch",
	"chkconfig",
	"crontab",
	"fdisk",
	"mkfs",
	"mount",
	"parted",
	"service",
	"systemctl",
	"umount",

	// Network configuration
	"firewall-cmd",
	"ifconfig",
	"ip",
	"iptables",
	"netstat",
	"pfctl",
	"route",
	"ufw",
}

type argumentBlockSpec struct {
	command string
	subcmds []string
	flags   []string
}

var defaultArgumentBlockSpecs = []argumentBlockSpec{
	// System package managers
	{command: "apk", subcmds: []string{"add"}},
	{command: "apt", subcmds: []string{"install"}},
	{command: "apt-get", subcmds: []string{"install"}},
	{command: "dnf", subcmds: []string{"install"}},
	{command: "pacman", flags: []string{"-S"}},
	{command: "pkg", subcmds: []string{"install"}},
	{command: "yum", subcmds: []string{"install"}},
	{command: "zypper", subcmds: []string{"install"}},

	// Language-specific package managers
	{command: "brew", subcmds: []string{"install"}},
	{command: "cargo", subcmds: []string{"install"}},
	{command: "gem", subcmds: []string{"install"}},
	{command: "go", subcmds: []string{"install"}},
	{command: "npm", subcmds: []string{"install"}, flags: []string{"--global"}},
	{command: "npm", subcmds: []string{"install"}, flags: []string{"-g"}},
	{command: "pip", subcmds: []string{"install"}, flags: []string{"--user"}},
	{command: "pip3", subcmds: []string{"install"}, flags: []string{"--user"}},
	{command: "pnpm", subcmds: []string{"add"}, flags: []string{"--global"}},
	{command: "pnpm", subcmds: []string{"add"}, flags: []string{"-g"}},
	{command: "yarn", subcmds: []string{"global", "add"}},

	// `go test -exec` can run arbitrary commands
	{command: "go", subcmds: []string{"test"}, flags: []string{"-exec"}},
}

func bashDescription(effectiveBanned []string) string {
	bannedCommandsStr := strings.Join(effectiveBanned, ", ")
	if bannedCommandsStr == "" {
		bannedCommandsStr = "(none — disabled by configuration)"
	}
	var out bytes.Buffer
	if err := bashDescriptionTpl.Execute(&out, bashDescriptionData{
		BannedCommands:  bannedCommandsStr,
		MaxOutputLength: MaxOutputLength,
		GhAvailable:     ghAvailable,
	}); err != nil {
		// this should never happen.
		panic("failed to execute bash description template: " + err.Error())
	}
	return out.String()
}

func blockFuncs() []shell.BlockFunc {
	fns, _ := resolveBlockFuncs(nil)
	return fns
}

func resolveBlockFuncs(permCfg *config.Permissions) ([]shell.BlockFunc, []string) {
	unblocked := make(map[string]struct{})
	var extraBlocked []string
	if permCfg != nil {
		for _, cmd := range permCfg.AllowedCommands {
			if name := strings.ToLower(strings.TrimSpace(cmd)); name != "" {
				unblocked[name] = struct{}{}
			}
		}
		for _, cmd := range permCfg.BlockedCommands {
			if name := strings.TrimSpace(cmd); name != "" {
				extraBlocked = append(extraBlocked, name)
			}
		}
	}

	var effectiveBanned []string
	var fns []shell.BlockFunc

	if !permCfg.CommandBlocklistDisabled() {
		for _, cmd := range bannedCommands {
			if _, ok := unblocked[strings.ToLower(cmd)]; ok {
				continue
			}
			effectiveBanned = append(effectiveBanned, cmd)
		}
		for _, spec := range defaultArgumentBlockSpecs {
			if _, ok := unblocked[strings.ToLower(spec.command)]; ok {
				continue
			}
			fns = append(fns, shell.ArgumentsBlocker(spec.command, spec.subcmds, spec.flags))
		}
	}

	for _, cmd := range extraBlocked {
		if _, ok := unblocked[strings.ToLower(cmd)]; ok {
			continue
		}
		effectiveBanned = append(effectiveBanned, cmd)
	}

	if len(effectiveBanned) > 0 {
		fns = append([]shell.BlockFunc{shell.CommandsBlocker(effectiveBanned)}, fns...)
	}
	return fns, effectiveBanned
}

func resolveSafeCommands(permCfg *config.Permissions) []string {
	if permCfg == nil || len(permCfg.SafeCommands) == 0 {
		return safeCommands
	}
	out := make([]string, 0, len(safeCommands)+len(permCfg.SafeCommands))
	out = append(out, safeCommands...)
	for _, cmd := range permCfg.SafeCommands {
		if trimmed := strings.TrimSpace(cmd); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func NewBashTool(backgroundShells *shell.BackgroundShellManager, permissions permission.Service, workingDir string, environments ...[]string) fantasy.AgentTool {
	return NewBashToolWithConfig(backgroundShells, permissions, nil, workingDir, environments...)
}

func NewBashToolWithConfig(backgroundShells *shell.BackgroundShellManager, permissions permission.Service, permCfg *config.Permissions, workingDir string, environments ...[]string) fantasy.AgentTool {
	var environment []string
	if len(environments) > 0 {
		environment = append([]string(nil), environments[0]...)
	}
	activeBlockFuncs, effectiveBanned := resolveBlockFuncs(permCfg)
	activeSafeCommands := resolveSafeCommands(permCfg)
	return fantasy.NewAgentTool(
		BashToolName,
		bashDescription(effectiveBanned),
		func(ctx context.Context, params BashParams, call fantasy.ToolCall) (response fantasy.ToolResponse, resultErr error) {
			environment := subagentscript.Environment(ctx, environment)
			ctx = protectedShellContext(ctx, permissions, call.ID)
			if permission.IsSubagent(ctx) {
				ctx = shell.WithRedirectCapture(ctx)
			}
			defer func() {
				paths, err := shell.ReadOutputPaths(ctx)
				if err != nil {
					response = fantasy.ToolResponse{}
					resultErr = errors.Join(resultErr, err)
					return
				}
				if resultErr != nil {
					response.Content = resultErr.Error()
				}
				response, err = withShellOutputPaths(ctx, response, paths, false)
				if err != nil {
					resultErr = errors.Join(resultErr, err)
				}
			}()
			if params.TTY && params.RunInBackground {
				return fantasy.NewTextErrorResponse("tty=true cannot be combined with run_in_background=true"), nil
			}
			if params.RunInBackground && permission.IsSubagent(ctx) {
				return fantasy.NewTextErrorResponse(permission.ErrSubagentBackgroundTask.Error()), nil
			}
			if params.Command == "" {
				return fantasy.NewTextErrorResponse("missing command"), nil
			}

			// Determine working directory
			execWorkingDir := cmp.Or(params.WorkingDir, workingDir)

			isSafeReadOnly := false
			command := strings.TrimSpace(params.Command)

			if !containsCommandChaining(params.Command) {
				for _, safe := range activeSafeCommands {
					if strings.HasPrefix(command, safe) {
						if len(command) == len(safe) || command[len(safe)] == ' ' || command[len(safe)] == '\t' {
							isSafeReadOnly = true
							break
						}
					}
				}
			}

			sessionID := GetSessionFromContext(ctx)
			if sessionID == "" {
				return fantasy.ToolResponse{}, fmt.Errorf("session ID is required for executing shell command")
			}
			shellOwnership := task.OwnershipFromContext(ctx)
			if shellOwnership.ParentSessionID == "" {
				shellOwnership.ParentSessionID = sessionID
			}
			shellOwnership.OriginToolCallID = call.ID
			if !isSafeReadOnly {
				p, err := permissions.Request(
					ctx,
					permission.CreatePermissionRequest{
						SessionID:   sessionID,
						Path:        execWorkingDir,
						ToolCallID:  call.ID,
						ToolName:    BashToolName,
						Action:      "execute",
						Description: fmt.Sprintf("Execute command: %s", params.Command),
						Params:      BashPermissionsParams(params),
					},
				)
				if err != nil {
					return fantasy.ToolResponse{}, err
				}
				if !p {
					return NewPermissionDeniedResponse(), nil
				}
			}

			if params.TTY {
				startTime := time.Now()
				timeoutSecs := cmp.Or(params.Timeout, DefaultBashTimeout)
				timeoutSecs = min(timeoutSecs, MaxBashTimeout)
				execCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSecs)*time.Second)
				defer cancel()

				terminal, err := openAgentTerminal()
				if err != nil {
					return fantasy.NewTextErrorResponse(fmt.Sprintf("Interactive TTY unavailable: %v", err)), nil
				}
				defer terminal.Close()

				var output bytes.Buffer
				commandShell := shell.NewShell(&shell.Options{
					WorkingDir: execWorkingDir,
					Env:        environment,
					BlockFuncs: activeBlockFuncs,
				})
				execErr := commandShell.ExecTTY(execCtx, params.Command, terminal, io.MultiWriter(terminal, &output))
				if execCtx.Err() == context.DeadlineExceeded {
					partial := truncateOutput(output.String(), ctx)
					message := fmt.Sprintf("Command timed out after %d seconds and was killed.", timeoutSecs)
					if partial != "" {
						message += "\n\nPartial output before the kill:\n\n" + partial
					}
					return fantasy.NewTextErrorResponse(message), nil
				}
				if execCtx.Err() != nil {
					return fantasy.ToolResponse{}, execCtx.Err()
				}

				stdout := formatOutput(output.String(), "", execErr, ctx)
				metadata := BashResponseMetadata{
					StartTime:        startTime.UnixMilli(),
					EndTime:          time.Now().UnixMilli(),
					Output:           stdout,
					Description:      params.Description,
					WorkingDirectory: commandShell.GetWorkingDir(),
				}
				if stdout == "" {
					return fantasy.WithResponseMetadata(fantasy.NewTextResponse(BashNoOutput), metadata), nil
				}
				stdout += fmt.Sprintf("\n\n<cwd>%s</cwd>", normalizeWorkingDir(commandShell.GetWorkingDir()))
				return fantasy.WithResponseMetadata(fantasy.NewTextResponse(stdout), metadata), nil
			}

			// If explicitly requested as background, start immediately with detached context
			if params.RunInBackground {
				startTime := time.Now()
				bgManager := backgroundShells
				bgManager.Cleanup()
				// Use background context so it continues after tool returns
				bgShell, err := bgManager.StartOwnedWithEnvironment(context.WithoutCancel(ctx), execWorkingDir, activeBlockFuncs, params.Command, params.Description, shellOwnership, environment)
				if err != nil {
					return fantasy.ToolResponse{}, fmt.Errorf("error starting background shell: %w", err)
				}

				// Wait a short time to detect fast failures (blocked commands, syntax errors, etc.)
				// while waking immediately if the shell exits early.
				fastFailTimer := time.NewTimer(1 * time.Second)
				select {
				case <-bgShell.Done():
					fastFailTimer.Stop()
				case <-fastFailTimer.C:
				case <-ctx.Done():
					fastFailTimer.Stop()
				}
				stdout, stderr, done, execErr := bgShell.GetOutput()

				if done {
					// Command failed or completed very quickly
					bgManager.Remove(bgShell.ID)

					interrupted := shell.IsInterrupt(execErr)
					exitCode := shell.ExitCode(execErr)
					if exitCode == 0 && !interrupted && execErr != nil {
						return fantasy.ToolResponse{}, fmt.Errorf("[Job %s] error executing command: %w", bgShell.ID, execErr)
					}

					stdout = formatOutput(stdout, stderr, execErr, ctx)

					metadata := BashResponseMetadata{
						StartTime:        startTime.UnixMilli(),
						EndTime:          time.Now().UnixMilli(),
						Output:           stdout,
						Description:      params.Description,
						Background:       params.RunInBackground,
						WorkingDirectory: bgShell.WorkingDir,
						OutputRef:        bgShell.OutputRef(),
					}
					if stdout == "" {
						return fantasy.WithResponseMetadata(fantasy.NewTextResponse(BashNoOutput), metadata), nil
					}
					stdout += fmt.Sprintf("\n\n<cwd>%s</cwd>", normalizeWorkingDir(bgShell.WorkingDir))
					return fantasy.WithResponseMetadata(fantasy.NewTextResponse(stdout), metadata), nil
				}

				// Still running after fast-failure check - return as background job
				bgShell.MarkBackgrounded()
				metadata := BashResponseMetadata{
					StartTime:        startTime.UnixMilli(),
					EndTime:          time.Now().UnixMilli(),
					Description:      params.Description,
					WorkingDirectory: bgShell.WorkingDir,
					OutputRef:        bgShell.OutputRef(),
					Background:       true,
					ShellID:          bgShell.ID,
				}
				response := fmt.Sprintf("Background shell started with ID: %s\n\nUse task_output to view output or task_stop to terminate.", bgShell.ID)
				return fantasy.WithResponseMetadata(fantasy.NewTextResponse(response), metadata), nil
			}

			// Start synchronous execution with timeout and user-detach support
			startTime := time.Now()

			// Start with detached context so it can survive if the user
			// sends it to the background.
			bgManager := backgroundShells
			bgManager.Cleanup()
			bgShell, err := bgManager.StartOwnedWithEnvironment(context.WithoutCancel(ctx), execWorkingDir, activeBlockFuncs, params.Command, params.Description, shellOwnership, environment)
			if err != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("error starting shell: %w", err)
			}

			// Mark the shell as foreground so the user can press ctrl+b
			// to send it to the background while we wait.
			bgShell.SetForeground(true)
			defer bgShell.SetForeground(false)
			foregroundWait := bgManager.ForegroundWaits.Register(GetSessionFromContext(ctx))
			defer bgManager.ForegroundWaits.Remove(foregroundWait)

			// Wait for completion, timeout, user detach, or cancellation.
			timeoutSecs := cmp.Or(params.Timeout, DefaultBashTimeout)
			timeoutSecs = min(timeoutSecs, MaxBashTimeout)
			timeoutTimer := time.NewTimer(time.Duration(timeoutSecs) * time.Second)
			defer timeoutTimer.Stop()

			var stdout, stderr string
			var done, timedOut, detached bool
			var execErr error

		waitLoop:
			for {
				select {
				case <-bgShell.Done():
					stdout, stderr, _, execErr = bgShell.GetOutput()
					break waitLoop
				case <-timeoutTimer.C:
					detached = bgManager.ForegroundWaits.Remove(foregroundWait)
					stdout, stderr, done, execErr = bgShell.GetOutput()
					if !done && !detached {
						timedOut = true
					}
					break waitLoop
				case <-foregroundWait.Detached:
					stdout, stderr, done, execErr = bgShell.GetOutput()
					detached = !done
					break waitLoop
				case <-bgShell.Detached():
					stdout, stderr, done, execErr = bgShell.GetOutput()
					if !done {
						detached = true
					}
					break waitLoop
				case <-ctx.Done():
					if bgManager.ForegroundWaits.Remove(foregroundWait) {
						detached = true
						break waitLoop
					}
					// Incoming context was cancelled while waiting.
					// Kill the shell and return error
					bgManager.Kill(bgShell.ID)
					return fantasy.ToolResponse{}, ctx.Err()
				}
			}

			if timedOut {
				// The command exceeded its timeout: kill it and fail the
				// call. The model must handle this explicitly instead of
				// silently continuing with a hidden background job.
				bgManager.Kill(bgShell.ID)
				bgManager.Remove(bgShell.ID)
				partial := formatOutput(stdout, stderr, nil, ctx)
				msg := fmt.Sprintf("Command timed out after %d seconds and was killed.\n\nIf the command legitimately needs more time, retry with a larger timeout value. If it is a long-running process (server, watcher), retry with run_in_background=true.", timeoutSecs)
				if partial != "" {
					msg += "\n\nPartial output before the kill:\n\n" + partial
				}
				return fantasy.NewTextErrorResponse(msg), nil
			}

			if detached {
				// The user pressed ctrl+b: leave the command running as a
				// background job and tell the model.
				bgShell.MarkBackgrounded()
				metadata := BashResponseMetadata{
					StartTime:        startTime.UnixMilli(),
					EndTime:          time.Now().UnixMilli(),
					Description:      params.Description,
					WorkingDirectory: bgShell.WorkingDir,
					OutputRef:        bgShell.OutputRef(),
					Background:       true,
					ShellID:          bgShell.ID,
				}
				response := fmt.Sprintf("The user sent this command to the background.\n\nBackground shell ID: %s\n\nUse task_output to view output or task_stop to terminate.", bgShell.ID)
				return fantasy.WithResponseMetadata(fantasy.NewTextResponse(response), metadata), nil
			}

			// Command completed within the timeout - return synchronously.
			// Remove from background manager since we're returning directly
			// Don't call Kill() as it cancels the context and corrupts the exit code
			bgManager.Remove(bgShell.ID)

			interrupted := shell.IsInterrupt(execErr)
			exitCode := shell.ExitCode(execErr)
			if exitCode == 0 && !interrupted && execErr != nil {
				return fantasy.ToolResponse{}, fmt.Errorf("[Job %s] error executing command: %w", bgShell.ID, execErr)
			}

			stdout = formatOutput(stdout, stderr, execErr, ctx)

			metadata := BashResponseMetadata{
				StartTime:        startTime.UnixMilli(),
				EndTime:          time.Now().UnixMilli(),
				Output:           stdout,
				Description:      params.Description,
				Background:       params.RunInBackground,
				WorkingDirectory: bgShell.WorkingDir,
				OutputRef:        bgShell.OutputRef(),
			}
			if stdout == "" {
				return fantasy.WithResponseMetadata(fantasy.NewTextResponse(BashNoOutput), metadata), nil
			}
			stdout += fmt.Sprintf("\n\n<cwd>%s</cwd>", normalizeWorkingDir(bgShell.WorkingDir))
			return fantasy.WithResponseMetadata(fantasy.NewTextResponse(stdout), metadata), nil
		},
	)
}

// formatOutput formats the output of a completed command with error handling
func formatOutput(stdout, stderr string, execErr error, contexts ...context.Context) string {
	interrupted := shell.IsInterrupt(execErr)
	exitCode := shell.ExitCode(execErr)

	stdout = truncateOutput(stdout, contexts...)
	stderr = truncateOutput(stderr, contexts...)

	errorMessage := stderr
	if errorMessage == "" && execErr != nil {
		errorMessage = execErr.Error()
	}

	if interrupted {
		if errorMessage != "" {
			errorMessage += "\n"
		}
		errorMessage += "Command was aborted before completion"
	} else if exitCode != 0 {
		if errorMessage != "" {
			errorMessage += "\n"
		}
		errorMessage += fmt.Sprintf("Exit code %d", exitCode)
	}

	hasBothOutputs := stdout != "" && stderr != ""

	if hasBothOutputs {
		stdout += "\n"
	}

	if errorMessage != "" {
		stdout += "\n" + errorMessage
	}

	return stdout
}

func TruncateOutput(content string) string {
	if ansi.StringWidth(content) <= MaxOutputLength {
		return content
	}

	halfLength := MaxOutputLength / 2
	start := ansi.Truncate(content, halfLength, "")
	end := ansi.TruncateLeft(content, ansi.StringWidth(content)-halfLength, "")

	truncatedLinesCount := max(strings.Count(content, "\n")-strings.Count(start, "\n")-strings.Count(end, "\n"), 0)
	return fmt.Sprintf("%s\n\n... [%d lines truncated] ...\n\n%s", start, truncatedLinesCount, end)
}

func truncateOutput(content string, contexts ...context.Context) string {
	if len(contexts) == 0 || pathtranslate.FromContext(contexts[0]).Fingerprint() == "" || ansi.StringWidth(content) <= MaxOutputLength {
		return TruncateOutput(content)
	}
	halfLength := MaxOutputLength / 2
	start := ansi.Truncate(content, halfLength, "")
	end := ansi.TruncateLeft(content, ansi.StringWidth(content)-halfLength, "")
	if boundary := strings.LastIndexByte(start, '\n'); boundary >= 0 {
		start = start[:boundary]
	} else {
		start = ""
	}
	if boundary := strings.IndexByte(end, '\n'); boundary >= 0 {
		end = end[boundary+1:]
	} else {
		end = ""
	}
	truncatedLines := max(strings.Count(content, "\n")-strings.Count(start, "\n")-strings.Count(end, "\n"), 0)
	return fmt.Sprintf("%s\n\n... [%d lines truncated] ...\n\n%s", start, truncatedLines, end)
}

func normalizeWorkingDir(path string) string {
	if runtime.GOOS == "windows" {
		path = strings.ReplaceAll(path, fsext.WindowsWorkingDirDrive(), "")
	}
	return filepath.ToSlash(path)
}
