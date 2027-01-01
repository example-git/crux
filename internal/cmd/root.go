package cmd

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/example-git/crux/foundation/ansi"
	"github.com/example-git/crux/foundation/blacksite"
	"github.com/example-git/crux/foundation/clihelp"
	"github.com/example-git/crux/foundation/outpost"
	"github.com/example-git/crux/foundation/spectrum"
	"github.com/example-git/crux/foundation/termbuf"
	"github.com/example-git/crux/foundation/termstyle"
	"github.com/example-git/crux/foundation/tuiloop"
	"github.com/example-git/crux/internal/app"
	"github.com/example-git/crux/internal/client"
	"github.com/example-git/crux/internal/config"
	"github.com/example-git/crux/internal/connection"
	"github.com/example-git/crux/internal/db"
	"github.com/example-git/crux/internal/lock"
	cruxlog "github.com/example-git/crux/internal/log"
	"github.com/example-git/crux/internal/projects"
	"github.com/example-git/crux/internal/proto"
	"github.com/example-git/crux/internal/server"
	"github.com/example-git/crux/internal/session"
	"github.com/example-git/crux/internal/skills"
	"github.com/example-git/crux/internal/ui/common"
	"github.com/example-git/crux/internal/ui/dialog"
	"github.com/example-git/crux/internal/ui/logo"
	"github.com/example-git/crux/internal/ui/menushell"
	ui "github.com/example-git/crux/internal/ui/model"
	"github.com/example-git/crux/internal/ui/styles"
	"github.com/example-git/crux/internal/version"
	"github.com/example-git/crux/internal/workspace"
	"github.com/spf13/cobra"
)

var (
	clientHost     string
	connectionName string
)

func init() {
	rootCmd.PersistentFlags().StringP("cwd", "c", "", "Current working directory")
	rootCmd.PersistentFlags().StringP("data-dir", "D", "", "Custom Crux data directory")
	rootCmd.PersistentFlags().BoolP("debug", "d", false, "Debug")
	rootCmd.PersistentFlags().StringVarP(&clientHost, "host", "H", server.DefaultHost(), "Connect to a specific Crux server host (for advanced users)")
	rootCmd.PersistentFlags().StringVar(&connectionName, "connection", "", "Use a saved authenticated server connection")
	rootCmd.PersistentFlags().BoolVar(&forceLocalMode, "local", false, "Force local in-process workspace mode, ignoring configured execution_mode / default_connection")
	rootCmd.Flags().BoolP("help", "h", false, "Help")
	rootCmd.Flags().BoolP("yolo", "y", false, "Automatically accept all permissions (dangerous mode)")
	rootCmd.Flags().String("initial-prompt", "", "Submit an initial prompt after startup")
	_ = rootCmd.Flags().MarkHidden("initial-prompt")
	rootCmd.PersistentFlags().StringSlice("channels", nil, "MCP servers to enable as channels (repeatable), e.g. --channels server:webhook")
	_ = rootCmd.PersistentFlags().MarkHidden("channels")
	rootCmd.Flags().StringP("session", "s", "", "Continue a previous session by ID")
	rootCmd.Flags().BoolP("continue", "C", false, "Continue the most recent session")
	rootCmd.MarkFlagsMutuallyExclusive("session", "continue")

	rootCmd.AddCommand(
		newAliasCommand(),
		newSubagentCommand(),
		runCmd,
		dirsCmd,
		projectsCmd,
		pluginsCmd,
		logsCmd,
		logoutCmd,
		schemaCmd,
		loginCmd,
		accountsCmd,
		exportCmd,
		importCmd,
		statsCmd,
		sessionCmd,
	)
}

var rootCmd = &cobra.Command{
	Use:   "crux",
	Short: "A terminal-first AI assistant for software development",
	Long:  "A glamorous, terminal-first AI assistant for software development and adjacent tasks",
	Example: `
# Run in interactive mode
crux

# Run non-interactively
crux run "Guess my 5 favorite Pokémon"

# Run non-interactively with pipes and redirection
cat README.md | crux run "make this more glamorous" > GLAMOROUS_README.md

# Run with debug logging in a specific directory
crux --debug --cwd /path/to/project

# Run in yolo mode (auto-accept all permissions; use with care)
crux --yolo

# Run with custom data directory
crux --data-dir /path/to/custom/.crux

# Continue a previous session
crux --session {session-id}

# Continue the most recent session
crux --continue

# Set up a remote server host and pair a client
crux server setup
crux connect box --pair SETUP_CODE

# Open the remote workspace browser or force local mode
crux connect box
crux --local
  `,
	RunE: func(cmd *cobra.Command, args []string) error {
		if shouldOpenServerMenu(cmd, args) {
			return runServerMenu(cmd)
		}
		target := resolveStartupExecutionTarget(cmd)
		if target.Mode == workspace.EndpointRemote && connectionName == "" && shouldOpenDefaultRemoteMenu(cmd, args) {
			prevConn := connectionName
			connectionName = target.ConnectionName
			defer func() { connectionName = prevConn }()
			return runServerMenu(cmd)
		}
		sessionID, _ := cmd.Flags().GetString("session")
		continueLast, _ := cmd.Flags().GetBool("continue")
		initialPrompt, _ := cmd.Flags().GetString("initial-prompt")
		if sessionID != "" || continueLast || initialPrompt != "" {
			ws, cleanup, err := setupWorkspaceWithProgressBar(cmd)
			if err != nil {
				return err
			}
			defer cleanup()
			if sessionID != "" {
				sess, err := resolveWorkspaceSessionID(cmd.Context(), ws, sessionID)
				if err != nil {
					return err
				}
				sessionID = sess.ID
			}
			return runWorkspaceTUIWithPrompt(cmd.Context(), ws, sessionID, continueLast, initialPrompt, true)
		}
		return runWithWorkspaceSupervisor(cmd, target)
	},
}

func runWorkspaceTUI(ctx context.Context, ws workspace.Workspace, sessionID string, continueLast, printExit bool) error {
	return runWorkspaceTUIWithPrompt(ctx, ws, sessionID, continueLast, "", printExit)
}

func runWorkspaceTUIWithPrompt(ctx context.Context, ws workspace.Workspace, sessionID string, continueLast bool, initialPrompt string, printExit bool) error {
	applySoftMemoryLimit()
	com := common.DefaultCommon(ws)
	model := ui.New(com, sessionID, continueLast, initialPrompt)
	inputFilter := ui.NewFilter()
	var environment termbuf.Environ = os.Environ()
	program := tuiloop.NewProgram(
		model,
		tuiloop.WithEnvironment(environment),
		tuiloop.WithContext(ctx),
		tuiloop.WithFilter(inputFilter.Filter),
		tuiloop.WithInputCoalescer(inputFilter.Coalesce),
	)
	go ws.Subscribe(program)
	if _, err := program.Run(); err != nil {
		slog.Error("TUI run error", "error", err)
		return errors.New("Crux crashed. Copy the stack trace above and report it at https://github.com/example-git/crux/issues/new?template=bug.yml")
	}
	if printExit {
		printSessionResume(model)
	}
	return nil
}

func shouldOpenDefaultRemoteMenu(cmd *cobra.Command, args []string) bool {
	if len(args) != 0 {
		return false
	}
	for _, name := range []string{"cwd", "data-dir", "session", "continue", "yolo", "channels", "initial-prompt"} {
		if flag := cmd.Flags().Lookup(name); flag != nil && flag.Changed {
			return false
		}
	}
	return true
}

func shouldOpenServerMenu(cmd *cobra.Command, args []string) bool {
	if connectionName == "" || len(args) != 0 {
		return false
	}
	for _, name := range []string{"cwd", "data-dir", "session", "continue", "yolo", "channels", "initial-prompt"} {
		if flag := cmd.Flags().Lookup(name); flag != nil && flag.Changed {
			return false
		}
	}
	return true
}

var heartbit = termstyle.NewStyle().Foreground(blacksite.Dolly).SetString(`
    ▄▄▄▄▄▄▄▄    ▄▄▄▄▄▄▄▄
  ███████████  ███████████
████████████████████████████
████████████████████████████
██████████▀██████▀██████████
██████████ ██████ ██████████
▀▀██████▄████▄▄████▄██████▀▀
  ████████████████████████
    ████████████████████
       ▀▀██████████▀▀
           ▀▀▀▀▀▀
`)

// printSessionResume prints the session title and resume hint to stdout after
// the TUI exits, so the user can resume the session with `crux -s <id>`.
// Nothing is printed when there is no active session.
func printSessionResume(model *ui.UI) {
	out := spectrum.NewWriter(os.Stderr, os.Environ())

	t := styles.ThemeForProvider("")
	cruxLogo := logo.Render(t.Logo.GradCanvas, version.Version, true, logo.Opts{
		FieldColor:   t.Logo.FieldColor,
		TitleColorA:  t.Logo.TitleColorA,
		TitleColorB:  t.Logo.TitleColorB,
		VersionColor: t.Logo.VersionColor,
	})

	sess := model.CurrentSession()
	hasSession := sess != nil && sess.ID != ""

	tw, _, _ := outpost.GetSize(os.Stdout.Fd())
	style := termstyle.NewStyle().Padding(1, 3)
	contentWidth := tw - style.GetHorizontalFrameSize()

	info := cruxLogo + "\n" + termstyle.NewStyle().Width(contentWidth).Render(randomExitMessage())

	if hasSession {
		title := strings.ReplaceAll(sess.Title, "\n", " ")

		labelWidth := termstyle.Width("Session  ")
		titleWidth := contentWidth - labelWidth
		if titleWidth > 0 {
			title = ansi.Truncate(title, titleWidth, "…")
		}

		hash := session.ShortID(sess.ID)
		sessionLine, continueLine := sessionResumeLines(t, title, hash)
		info += "\n\n" + sessionLine + "\n" + continueLine
	}

	body := style.Width(tw).Render(info)

	fmt.Fprintln(out, body)
}

// copied from cobra:
const defaultVersionTemplate = `{{with .DisplayName}}{{printf "%s " .}}{{end}}{{printf "version %s" .Version}}
`

func sessionResumeLines(t styles.Styles, title, hash string) (string, string) {
	sessionLine := termstyle.NewStyle().Foreground(t.Logo.TitleColorA).Render("Session  ") + title
	continueLine := termstyle.NewStyle().Foreground(t.Logo.TitleColorB).Render("Continue ") + "crux -s " + hash
	return sessionLine, continueLine
}

var exitMessages = []string{
	"Quit while it's broken.", "Nice try, fed.", "Nothing is fixed.", "The glow is visible.",
	"Good enough. Sadly.", "Agent detected.", "Abandon hope.", "Definitely a normal user.",
	"Close it. Run.", "Not today, officer.", "Still broken tomorrow.", "Unmarked process detected.",
	"CI knows.", "The walls have logs.", "Tests are optional now.", "This session feels federal.",
	"Ship the regret.", "Least obvious honeypot.", "Leave before it spreads.", "Someone's glowing.",
	"That's probably worse.", "Three-letter energy detected.", "Future you is doomed.", "Very organic traffic.",
	"Commit the damage.", "Hello, totally-not-agent.", "Walk away slowly.", "That account glows.",
	"Nobody saw that.", "The van has Wi-Fi.", "Call it stable.", "Nice telemetry, fed.",
	"Production will decide.", "Glow harder.", "Ignore the warnings.", "Suspiciously curious.",
	"Looks broken enough.", "Federal-looking process.", "Time to give up.", "Nothing to see here.",
	"Another bug survives.", "Glowpost rejected.", "Let it rot.", "Badge-shaped packet detected.",
	"Close the evidence.", "Definitely not monitored.", "Pretend it's done.", "Normal civilian behavior.",
	"Nothing learned.", "The logs are listening.", "Mistakes were compiled.", "Agent Smith joined.",
	"Deploy your mistakes.", "Fed check failed.", "Sure. That's finished.", "Extremely subtle, officer.",
	"Technically, it runs.", "Glowie handshake refused.", "Probably not important.", "Nice wiretap aesthetic.",
	"Tomorrow's problem.", "Surveillance vibes immaculate.", "Leave it cursed.", "The honeypot yearns.",
	"Stop making it worse.", "Glow level critical.", "Damage complete.", "Unmarked sedan behavior.",
	"Regressions secured.", "Totally normal inquiry.", "Errors preserved.", "The fedora is glowing.",
	"Bugs remain employed.", "Federal aura detected.", "Failure successfully saved.", "Nice try, Langley.",
	"Exit before discovery.", "This smells classified.", "Tests can suffer.", "Agent presence suspected.",
	"Back away from Git.", "Glow detected in logs.", "Save the catastrophe.", "Very convincing civilian.",
	"Close the crime scene.", "Nothing actionable here.", "Commit and disappear.", "The van moved closer.",
	"Nobody check prod.", "Glow signature confirmed.", "Hope is deprecated.", "Suspiciously specific question.",
	"Confidence was a mistake.", "Government-issued curiosity.", "Reliability is aspirational.", "Definitely not a sting.",
	"Correctness seems excessive.", "Fedposting session closed.", "Maintenance can wait.", "Glow elsewhere.",
	"Technical debt wins.", "Three-letter lurker detected.", "The bug stays.", "Officer, this is software.",
	"The hack stays too.", "Nice clipboard.", "Nothing good follows.", "Agency vibes.",
	"That's enough damage.", "Unusual amount of questions.", "Stop touching it.", "This terminal glows.",
	"Please stop improving it.", "Totally not evidence.", "Stable-ish.", "No comment, fed.",
	"Mostly executable.", "Glow denied.", "Failure is deterministic.", "The packet wore sunglasses.",
	"Works by coincidence.", "Nice burner account.", "Runs. Unfortunately.", "Subtle as a subpoena.",
	"Compiles. Suspicious.", "The process is glowing.", "No errors yet.", "Federal enthusiasm detected.",
	"Prod won't like this.", "The wire is showing.", "Someone else can debug it.", "Agent-shaped latency.",
	"Future you can suffer.", "Glow traffic blocked.", "Let tomorrow hurt.", "Nice try, bureau.",
	"Merge the consequences.", "The honeypot is lonely.", "Ship the uncertainty.", "Nothing to report.",
	"Commit your shame.", "Definitely not entrapment.", "Archive the failure.", "Glow account muted.",
	"Log off defeated.", "The sedan remains parked.", "Close it before testing.", "Fed vibes confirmed.",
	"The TODOs won.", "Officer mode disabled.", "The backlog grows.", "Glowposting complete.",
	"The warnings remain.", "Suspicion successfully raised.", "The race condition remains.", "Agent telemetry lost.",
	"The memory leak remains.", "Federal process terminated.", "The workaround is permanent.", "Nice try, alphabet crew.",
	"Temporary forever.", "The glow persists.", "Another elegant disaster.", "No warrant, no stack trace.",
	"Everything is fragile.", "Civilian mode enabled.", "Nothing is trustworthy.", "The terminal saw nothing.",
	"Probably undefined behavior.", "Definitely not monitored.", "QA will love this.", "Glow level: embarrassing.",
	"Ops will remember this.", "The van remembers too.", "Users will discover it.", "Nice metadata collection.",
	"Monitoring will complain.", "Monitoring feels personal.", "Logs know the truth.", "The logs glow back.",
	"Git remembers everything.", "So does the agency.", "Blame will find you.", "The bureau already blamed you.",
	"The diff is evidence.", "Exhibit A committed.", "Rollback is a feature.", "Plausible deniability restored.",
	"Failure awaits deployment.", "Glow awaiting deployment.", "Time to stop caring.", "Agent session expired.",
	"Close terminal. Deny everything.", "Fedposting concluded.", "Enough software for today.", "Enough surveillance for today.",
	"Some bugs deserve freedom.", "Some packets glow.", "It was broken before.", "That's my statement.",
	"Leave worse enough alone.", "Ask your handler.", "Maybe reboot reality.", "Reboot the surveillance van.",
	"Delete nothing. Fear everything.", "Assume the logs are glowing.", "No fix. Only exit.", "No comment. Only exit.",
	"One less process running.", "One less listening process.", "Entropy wins again.", "The glow remains.",
	"Software remains a mistake.", "Nice try, government.", "Computers were a mistake.", "Especially networked ones.",
	"Nothing matters. Commit anyway.", "Nothing to see, officer.", "Exit code: resignation.", "Exit code: plausible deniability.",
	"Mission barely accomplished.", "Operation definitely-normal complete.", "Success remains unverified.", "Identity remains unverified.",
	"Done is a strong word.", "Civilian is a strong word.", "Fixed is a strong word.", "Anonymous is a strong word.",
	"Stable is propaganda.", "Organic traffic is propaganda.", "Works is subjective.", "Glow is objective.",
	"Quality is pending.", "Clearance pending.", "Confidence unavailable.", "Handler unavailable.",
	"Hope timed out.", "Wiretap timed out.", "Patience exhausted.", "Cover blown.",
	"Standards lowered.", "Profile updated.", "Expectations successfully reduced.", "Dossier probably updated.",
	"Failure postponed.", "Questioning postponed.", "Disaster deferred.", "Investigation allegedly deferred.",
	"Catastrophe cached.", "Glow cached.", "Regret persisted.", "Metadata persisted.",
}

var glowFedRE = regexp.MustCompile(`(?i)\b(?:glow\w*|fed\w*)\b`)

var nuclearGreenStyle = termstyle.NewStyle().
	Bold(true).
	Foreground(termstyle.Color("#39FF14"))

func styleExitMessage(msg string) string {
	return glowFedRE.ReplaceAllStringFunc(msg, func(match string) string {
		return nuclearGreenStyle.Render(match)
	})
}

// randomExitMessage returns a random exit message.
func randomExitMessage() string {
	return styleExitMessage(exitMessages[rand.IntN(len(exitMessages))])
}

func Execute() {
	// FIXME: config.Load uses slog internally during provider resolution,
	// but the file-based logger isn't set up until after config is loaded
	// (because the log path depends on the data directory from config).
	// This creates a window where slog calls in config.Load leak to
	// stderr. We discard early logs here as a workaround. The proper
	// fix is to remove slog calls from config.Load and have it return
	// warnings/diagnostics instead of logging them as a side effect.
	slog.SetDefault(slog.New(slog.DiscardHandler))

	// NOTE: very hacky: we create a colorprofile writer with STDOUT, then make
	// it forward to a bytes.Buffer, write the colored heartbit to it, and then
	// finally prepend it in the version template.
	// Unfortunately cobra doesn't give us a way to set a function to handle
	// printing the version, and PreRunE runs after the version is already
	// handled, so that doesn't work either.
	// This is the only way I could find that works relatively well.
	if outpost.IsTerminal(os.Stdout.Fd()) {
		var b bytes.Buffer
		w := spectrum.NewWriter(os.Stdout, os.Environ())
		w.Forward = &b
		_, _ = w.WriteString(heartbit.String())
		rootCmd.SetVersionTemplate(b.String() + "\n" + defaultVersionTemplate)
	}
	if err := clihelp.Execute(
		context.Background(),
		rootCmd,
		clihelp.WithVersion(version.Version),
		clihelp.WithNotifySignal(os.Interrupt),
	); err != nil {
		os.Exit(1)
	}
}

// supportsProgressBar tries to determine whether the current terminal supports
// progress bars by looking into environment variables.
func supportsProgressBar() bool {
	if !outpost.IsTerminal(os.Stderr.Fd()) {
		return false
	}
	return common.SupportsProgressBar(termbuf.Environ(os.Environ()), "")
}

// useClientServer returns true when the client/server architecture is
// enabled via the CRUX_CLIENT_SERVER environment variable.
func useClientServer() bool {
	if connectionName != "" {
		return true
	}
	v, _ := strconv.ParseBool(os.Getenv("CRUX_CLIENT_SERVER"))
	return v
}

// setupWorkspaceWithProgressBar wraps setupWorkspace with an optional
// terminal progress bar shown during initialization.
func setupWorkspaceWithProgressBar(cmd *cobra.Command) (workspace.Workspace, func(), error) {
	showProgress := supportsProgressBar()
	if showProgress {
		_, _ = fmt.Fprintf(os.Stderr, ansi.SetIndeterminateProgressBar)
	}

	ws, cleanup, err := setupWorkspace(cmd)

	if showProgress {
		_, _ = fmt.Fprintf(os.Stderr, ansi.ResetProgressBar)
	}

	return ws, cleanup, err
}

// setupWorkspace returns a Workspace and cleanup function. When
// CRUX_CLIENT_SERVER=1, it connects to a server process and returns a
// ClientWorkspace. Otherwise it creates an in-process app.App and
// returns an AppWorkspace.
func setupWorkspace(cmd *cobra.Command) (workspace.Workspace, func(), error) {
	if useClientServer() {
		return setupClientServerWorkspace(cmd)
	}
	return setupLocalWorkspace(cmd)
}

// setupLocalWorkspace creates an in-process app.App and wraps it in an
// AppWorkspace.
func setupLocalWorkspace(cmd *cobra.Command) (workspace.Workspace, func(), error) {
	debug, _ := cmd.Flags().GetBool("debug")
	yolo, _ := cmd.Flags().GetBool("yolo")
	channels, _ := cmd.Flags().GetStringSlice("channels")
	dataDir, _ := cmd.Flags().GetString("data-dir")
	ctx := cmd.Context()

	cwd, err := ResolveCwd(cmd)
	if err != nil {
		return nil, nil, err
	}

	store, err := config.Init(cwd, dataDir, debug)
	if err != nil {
		return nil, nil, err
	}

	cfg := store.Config()
	store.SetRuntimeOverrides(yolo, channels)

	if err := os.MkdirAll(cfg.Options.DataDirectory, 0o700); err != nil {
		return nil, nil, fmt.Errorf("failed to create data directory: %q %w", cfg.Options.DataDirectory, err)
	}

	gitIgnorePath := filepath.Join(cfg.Options.DataDirectory, ".gitignore")
	if _, err := os.Stat(gitIgnorePath); os.IsNotExist(err) {
		if err := os.WriteFile(gitIgnorePath, []byte("*\n"), 0o644); err != nil {
			return nil, nil, fmt.Errorf("failed to create .gitignore file: %q %w", gitIgnorePath, err)
		}
	}

	if err := projects.Register(cwd, cfg.Options.DataDirectory); err != nil {
		slog.Warn("Failed to register project", "error", err)
	}

	conn, err := db.Connect(ctx, cfg.Options.DataDirectory)
	if err != nil {
		return nil, nil, err
	}

	logFile := filepath.Join(cfg.Options.DataDirectory, "logs", "crux.log")
	cruxlog.Setup(logFile, debug)

	// Discover skills once before app.New. Local mode hosts a single
	// workspace per process, so WithGlobalMirror keeps the package
	// globals (which the TUI reads via skills.GetLatestStates) in sync
	// with the manager.
	discoveryCfg := localSkillsDiscoveryConfig(store)
	allSkills, activeSkills, skillStates := skills.DiscoverFromConfig(discoveryCfg)
	skillsMgr := skills.NewManager(
		allSkills, activeSkills, skillStates,
		skills.WithGlobalMirror(),
		skills.WithResolvedPaths(discoveryCfg.ResolvePaths()),
		skills.WithWorkingDir(discoveryCfg.WorkingDir),
	)

	ctx, closeTraffic, err := cruxlog.SetupTraffic(ctx, cfg.Options.DataDirectory, cfg.Options.NetworkTracing)
	if err != nil {
		_ = db.ReleaseConnection(conn)
		return nil, nil, fmt.Errorf("initialize network tracing: %w", err)
	}
	appInstance, err := app.New(ctx, conn, store, skillsMgr)
	if err != nil {
		_ = db.ReleaseConnection(conn)
		closeTraffic()
		slog.Error("Failed to create app instance", "error", err)
		return nil, nil, err
	}

	ws := workspace.NewAppWorkspace(appInstance, store)
	cleanup := func() {
		appInstance.Shutdown()
		closeTraffic()
	}
	return ws, cleanup, nil
}

// localSkillsDiscoveryConfig adapts a *config.ConfigStore to the inputs
// skills.DiscoverFromConfig expects.
func localSkillsDiscoveryConfig(store *config.ConfigStore) skills.DiscoveryConfig {
	opts := store.Config().Options
	var paths, disabled []string
	if opts != nil {
		paths = opts.SkillsPaths
		disabled = opts.DisabledSkills
	}
	var resolver func(string) (string, error)
	if r := store.Resolver(); r != nil {
		resolver = r.ResolveValue
	}
	return skills.DiscoveryConfig{
		SkillsPaths:    paths,
		DisabledSkills: disabled,
		WorkingDir:     store.WorkingDir(),
		Resolver:       resolver,
	}
}

// setupClientServerWorkspace connects to a server process and wraps the
// result in a ClientWorkspace.
func setupClientServerWorkspace(cmd *cobra.Command) (workspace.Workspace, func(), error) {
	c, protoWs, _, err := connectToServer(cmd)
	if err != nil {
		return nil, nil, err
	}

	clientWs := workspace.NewClientWorkspace(c, *protoWs)
	if savedName := connectionName; savedName != "" {
		clientWs.SetEndpointInfo(workspace.EndpointInfo{
			Mode:           workspace.EndpointRemote,
			ConnectionName: savedName,
			Address:        clientHost,
			WorkspaceID:    protoWs.ID,
		})
	} else {
		clientWs.SetEndpointInfo(workspace.EndpointInfo{
			Mode:        workspace.EndpointLocalDaemon,
			Address:     clientHost,
			WorkspaceID: protoWs.ID,
		})
	}

	if protoWs.Config.IsConfigured() {
		if err := clientWs.InitCoderAgent(cmd.Context()); err != nil {
			slog.Error("Failed to initialize coder agent", "error", err)
		}
	}

	// Clean up via Shutdown rather than connectToServer's closure: it stops
	// the subscription's reconnect/recovery loop first, so our own exit
	// cannot be mistaken for a lost workspace and re-created mid-quit.
	return clientWs, clientWs.Shutdown, nil
}

func runServerMenu(cmd *cobra.Command) error {
	cwd, err := ResolveCwd(cmd)
	if err != nil {
		return err
	}
	saved, exists, err := connection.Get(cmd.Context(), connectionName)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("saved connection not found: %s", connectionName)
	}
	hostURL, err := server.ParseHostURL(saved.Address)
	if err != nil {
		return fmt.Errorf("invalid saved connection address: %w", err)
	}
	if err := ensureServer(cmd, hostURL); err != nil {
		return err
	}
	menuClient, err := client.NewAuthenticatedClient(cwd, saved)
	if err != nil {
		return err
	}
	defer func() { _ = menuClient.RetireClient(context.Background()) }()

	var menuError error
	for {
		model := menushell.New(cmd.Context(), serverMenuClient{menuClient})
		model.SetConnection(saved.Name, saved.Address)
		model.SetError(menuError)
		menuError = nil
		var environment termbuf.Environ = os.Environ()
		program := tuiloop.NewProgram(model, tuiloop.WithEnvironment(environment), tuiloop.WithContext(cmd.Context()))
		if _, err := program.Run(); err != nil {
			return fmt.Errorf("run server workspace menu: %w", err)
		}
		selection := model.Selection()
		if selection.WorkspaceID == "" && selection.Path == "" {
			return nil
		}
		if err := runSelectedRemoteWorkspace(cmd, saved, cwd, selection); err != nil {
			menuError = err
		}
	}
}

func runSelectedRemoteWorkspace(cmd *cobra.Command, saved connection.Connection, localCwd string, selection dialog.ServerMenuSelection) error {
	remotePath := selection.Path
	if remotePath == "" {
		remotePath = localCwd
	}
	workspaceClient, err := client.NewAuthenticatedClient(remotePath, saved)
	if err != nil {
		return err
	}
	retire := true
	defer func() {
		if retire {
			_ = workspaceClient.RetireClient(context.Background())
		}
	}()

	var remoteWorkspace *proto.Workspace
	debug, _ := cmd.Flags().GetBool("debug")
	if _, err := workspaceClient.NegotiateRemoteRuntime(cmd.Context()); err != nil {
		return err
	}
	request := proto.Workspace{Path: selection.Path, Debug: debug, Version: version.Version, AuthorityMode: "client"}
	revision := uint64(1)
	if selection.WorkspaceID != "" {
		remoteWorkspace, err = workspaceClient.OpenWorkspace(cmd.Context(), selection.WorkspaceID)
		if err != nil {
			return err
		}
		request.Path = remoteWorkspace.Path
		request.DataDir = remoteWorkspace.RequestedDataDir
		request.Channels = remoteWorkspace.Channels
		request.YOLO = remoteWorkspace.YOLO
		if remoteWorkspace.Authority == nil {
			return errors.New("remote workspace has no accepted authority")
		}
		request.AuthorityMode = remoteWorkspace.Authority.Mode
		if request.AuthorityMode == "client" {
			revision = remoteWorkspace.Authority.Revision + 1
		}
	}
	if request.AuthorityMode == "client" {
		request.Runtime, err = collectRemoteProviderStateForClient(cmd.Context(), workspaceClient, debug, revision, request.Path)
		if err != nil {
			return err
		}
		if remoteWorkspace != nil {
			if _, err := workspaceClient.ReplaceRemoteRuntime(cmd.Context(), remoteWorkspace.ID, remoteWorkspace.Authority.Revision, *request.Runtime); err != nil {
				return err
			}
		}
	}
	remoteWorkspace, err = workspaceClient.CreateWorkspace(cmd.Context(), request)
	if err != nil {
		return err
	}
	clientWorkspace := workspace.NewClientWorkspace(workspaceClient, *remoteWorkspace)
	retire = false
	if remoteWorkspace.Config != nil && remoteWorkspace.Config.IsConfigured() {
		if err := clientWorkspace.InitCoderAgent(cmd.Context()); err != nil {
			slog.Error("Failed to initialize coder agent", "error", err)
		}
	}
	defer clientWorkspace.Shutdown()
	return runWorkspaceTUI(cmd.Context(), clientWorkspace, "", false, false)
}

func collectRemoteProviderState(ctx context.Context, debug bool, revision uint64) (*config.RemoteRuntimeProposal, error) {
	return collectRemoteProviderStateForClient(ctx, nil, debug, revision)
}

func collectRemoteProviderStateForClient(ctx context.Context, c *client.Client, debug bool, revision uint64, remotePaths ...string) (*config.RemoteRuntimeProposal, error) {
	return collectRemoteProviderStatePrepared(ctx, c, debug, revision, nil, remotePaths...)
}

func collectRemoteProviderStatePrepared(ctx context.Context, c *client.Client, debug bool, revision uint64, prepare func(*config.ConfigStore) error, remotePaths ...string) (*config.RemoteRuntimeProposal, error) {
	return client.CollectRemoteRuntime(ctx, c, debug, revision, prepare, remotePaths...)
}

// connectToServer ensures the server is running, creates a client and
// workspace, and returns a cleanup function that deletes the workspace.
func connectToServer(cmd *cobra.Command) (*client.Client, *proto.Workspace, func(), error) {
	host := clientHost
	var savedConnection *connection.Connection
	if connectionName != "" {
		if cmd.Flags().Changed("host") {
			return nil, nil, nil, errors.New("--connection and --host cannot be used together")
		}
		saved, exists, err := connection.Get(cmd.Context(), connectionName)
		if err != nil {
			return nil, nil, nil, err
		}
		if !exists {
			return nil, nil, nil, fmt.Errorf("saved connection not found: %s", connectionName)
		}
		host = saved.Address
		savedConnection = &saved
	}
	hostURL, err := server.ParseHostURL(host)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid host URL: %v", err)
	}
	if hostURL.Scheme == "tcp" && !server.IsLoopbackHost(hostURL) && savedConnection == nil {
		return nil, nil, nil, errors.New("remote TCP servers require a saved authenticated connection")
	}

	if err := ensureServer(cmd, hostURL); err != nil {
		return nil, nil, nil, err
	}

	debug, _ := cmd.Flags().GetBool("debug")
	yolo, _ := cmd.Flags().GetBool("yolo")
	channels, _ := cmd.Flags().GetStringSlice("channels")
	dataDir, _ := cmd.Flags().GetString("data-dir")

	localCwd, workspaceCwd, err := resolveConnectionCwds(cmd, savedConnection != nil)
	if err != nil {
		return nil, nil, nil, err
	}

	var c *client.Client
	if savedConnection != nil {
		c, err = client.NewAuthenticatedClient(localCwd, *savedConnection)
	} else {
		c, err = client.NewClient(localCwd, hostURL.Scheme, hostURL.Host)
	}
	if err != nil {
		return nil, nil, nil, err
	}

	wsReq := proto.Workspace{
		Path:     workspaceCwd,
		DataDir:  dataDir,
		Debug:    debug,
		YOLO:     yolo,
		Channels: channels,
		Version:  version.Version,
	}
	if _, err := c.NegotiateRemoteRuntime(cmd.Context()); err != nil {
		return nil, nil, nil, err
	}
	wsReq.AuthorityMode = "client"
	wsReq.Runtime, err = collectRemoteProviderStatePrepared(cmd.Context(), c, debug, 1, prepareRunModelOverrides(cmd), wsReq.Path)
	if err != nil {
		return nil, nil, nil, err
	}
	if savedConnection == nil {
		wsReq.Env = os.Environ()
	}

	replaceServer := func() error {
		if savedConnection != nil {
			return errors.New("remote server is shutting down")
		}
		return replaceExitingServer(cmd, hostURL)
	}
	ws, err := createWorkspaceOnLiveServer(cmd.Context(), c, wsReq, replaceServer)
	if err != nil {
		return nil, nil, nil, err
	}

	if ws.Config != nil {
		logDir := ws.Config.Options.DataDirectory
		if local := c.LocalRuntimeStore(); local != nil {
			logDir = local.Config().Options.DataDirectory
		}
		logFile := filepath.Join(logDir, "logs", "crux.log")
		cruxlog.Setup(logFile, debug)
	}

	// Retiring the client releases every claim it holds, so it covers
	// workspaces this process created but never learned the ID of.
	cleanup := func() {
		if err := c.RetireClient(context.Background()); err != nil {
			_ = c.DeleteWorkspace(context.Background(), ws.ID)
		}
	}
	return c, ws, cleanup, nil
}

// maxStaleServerRetries bounds how many times workspace creation may be
// retried against a replacement server. Only one client can lose the race
// against a given server's shutdown, so a single retry is normally enough;
// the bound just keeps a pathological loop finite.
const maxStaleServerRetries = 3

// createWorkspaceOnLiveServer creates the workspace, retrying against a
// replacement when the server it reached has already committed to shutting
// itself down for being idle.
//
// That race is unavoidable: the server decides to exit while no client is
// talking to it, and a client can arrive between that decision and the
// socket going away. The decision is final on the server's side, so the
// only correct response is to bring up a fresh server and ask again
// instead of failing the command.
func createWorkspaceOnLiveServer(
	ctx context.Context, c *client.Client, req proto.Workspace, replace func() error,
) (*proto.Workspace, error) {
	for attempt := range maxStaleServerRetries {
		ws, err := c.CreateWorkspace(ctx, req)
		if err == nil {
			return ws, nil
		}
		if !errors.Is(err, client.ErrServerShuttingDown) || attempt == maxStaleServerRetries-1 {
			return nil, fmt.Errorf("failed to create workspace: %v", err)
		}
		slog.Warn("Server is shutting down; retrying against a replacement",
			"attempt", attempt+1, "error", err)
		if err := replace(); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("failed to create workspace: server kept shutting down")
}

// replaceExitingServer waits out the socket of a server that has committed
// to exiting, then brings up a fresh one.
func replaceExitingServer(cmd *cobra.Command, hostURL *url.URL) error {
	if hostURL.Scheme == "unix" {
		if err := awaitSocketGone(cmd.Context(), hostURL); err != nil {
			return err
		}
	}
	if err := spawnAndWaitReady(cmd, hostURL); err != nil {
		return fmt.Errorf("failed to initialize Crux server: %v", err)
	}
	return nil
}

// ensureServer auto-starts a detached server if the socket file does not
// exist. When the socket exists, it verifies that the running server
// version matches the client; on mismatch it shuts down the old server
// and starts a fresh one.
func ensureServer(cmd *cobra.Command, hostURL *url.URL) error {
	// Initialize the persistent log here so stale-socket diagnostics
	// emitted before connectToServer runs are captured in the per-host
	// server log file. cruxlog.Setup uses sync.Once internally, so the
	// later call from connectToServer becomes a no-op.
	debug, _ := cmd.Flags().GetBool("debug")
	logFile := filepath.Join(config.GlobalCacheDir(), "server-"+safeHostName(hostURL), "crux.log")
	cruxlog.Setup(logFile, debug)

	switch hostURL.Scheme {
	case "unix", "npipe":
		needsStart := false
		_, statErr := os.Stat(hostURL.Host)
		switch {
		case statErr == nil:
			// Probe the socket explicitly before the version-check
			// path. A stale unix socket file (the previous server
			// exited without cleaning up) would otherwise make
			// restartIfStale spin on a non-responsive endpoint; here
			// we detect it with a short DialTimeout and remove the
			// orphaned file so the normal spawn path can run.
			if hostURL.Scheme == "unix" {
				conn, dialErr := net.DialTimeout( //nolint:noctx
					hostURL.Scheme, hostURL.Host, 200*time.Millisecond,
				)
				if dialErr == nil {
					conn.Close()
				} else if server.IsStaleSocketErr(dialErr) {
					slog.Warn("Stale socket detected, removing",
						"path", hostURL.Host, "error", dialErr)
					if err := os.Remove(hostURL.Host); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return fmt.Errorf("failed to remove stale server socket %q: %v", hostURL.Host, err)
					}
					needsStart = true
					break
				}
			}
			restarted, err := restartIfStale(cmd, hostURL)
			if err != nil {
				slog.Warn("Failed to check server version", "error", err)
			}
			needsStart = restarted || err != nil
		case errors.Is(statErr, fs.ErrNotExist):
			needsStart = true
		default:
			slog.Warn("Unexpected error stat'ing server socket, attempting cleanup",
				"path", hostURL.Host, "error", statErr)
			if err := os.Remove(hostURL.Host); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("failed to remove stale server socket %q: %v", hostURL.Host, err)
			}
			needsStart = true
		}

		if needsStart {
			if err := spawnAndWaitReady(cmd, hostURL); err != nil {
				return fmt.Errorf("failed to initialize Crux server: %v", err)
			}
			return nil
		}

		if err := waitForServerReady(cmd.Context(), hostURL); err != nil {
			return fmt.Errorf("failed to initialize Crux server: %v", err)
		}
	}

	return nil
}

// spawnAndWaitReady serializes the spawn-and-wait-for-readiness sequence
// across concurrent clients via an exclusive flock on
// $XDG_CACHE_HOME/crux/server-<safeHost>/start.lock.
//
// After acquiring the lock it re-probes readiness so that a client that
// blocked while another client was spawning can skip its own spawn and
// just use the now-running server. The lock is held only for the
// duration of "spawn + readiness probe" and released before the caller
// resumes its normal lifetime.
func spawnAndWaitReady(cmd *cobra.Command, hostURL *url.URL) error {
	chDir, err := perHostServerDir(hostURL)
	if err != nil {
		return err
	}
	release, err := lock.File(cmd.Context(), filepath.Join(chDir, "start.lock"))
	if err != nil {
		// If the lock itself is unavailable, fall back to the
		// unsynchronized path rather than blocking the user.
		slog.Warn("Failed to acquire spawn lock, proceeding without single-flight", "error", err)
		if err := startDetachedServer(cmd, hostURL); err != nil {
			return err
		}
		return waitForServerReady(cmd.Context(), hostURL)
	}
	defer release()

	// Another client may have just finished spawning while we were
	// waiting on the lock; if the server is already responsive, skip
	// the spawn entirely.
	probeCtx, cancel := context.WithTimeout(cmd.Context(), 200*time.Millisecond)
	probeErr := quickHealthProbe(probeCtx, hostURL)
	cancel()
	if probeErr == nil {
		return nil
	}

	if err := startDetachedServer(cmd, hostURL); err != nil {
		return err
	}
	return waitForServerReady(cmd.Context(), hostURL)
}

// quickHealthProbe issues a single readiness request with the caller's
// context and returns nil iff the server is responsive right now.
func quickHealthProbe(ctx context.Context, hostURL *url.URL) error {
	httpClient, reqURL, err := readinessHTTPClient(hostURL)
	if err != nil {
		return err
	}
	return probeHealth(ctx, httpClient, reqURL, hostURL)
}

// perHostServerDir returns (and creates) the cache directory used for
// per-host server state (logs, start.lock, etc.). The path is derived
// from the parsed host URL rather than the global flag so the same key
// is computed regardless of where the host came from.
func perHostServerDir(hostURL *url.URL) (string, error) {
	chDir := filepath.Join(config.GlobalCacheDir(), "server-"+safeHostName(hostURL))
	if err := os.MkdirAll(chDir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create server working directory: %v", err)
	}
	return chDir, nil
}

// safeHostName returns a filesystem-safe identifier for hostURL,
// suitable for use as a directory name. It mirrors the input shape of
// the --host flag so client and server compute the same key.
func safeHostName(hostURL *url.URL) string {
	return safeNameRegexp.ReplaceAllString(
		hostURL.Scheme+"://"+hostURL.Host+hostURL.Path, "_",
	)
}

// serverReadyTimeout returns the total budget for the readiness probe.
// Overridable via CRUX_SERVER_READY_TIMEOUT (parsed as a Go duration).
func serverReadyTimeout() time.Duration {
	const def = 10 * time.Second
	v := os.Getenv("CRUX_SERVER_READY_TIMEOUT")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return def
	}
	return d
}

// waitForServerReady polls GET /v1/health until the server responds with
// any 2xx status or the total timeout elapses. Each attempt uses a short
// per-attempt timeout so a hung listener doesn't burn the whole budget.
//
// The HTTP transport is built to mirror how *client.Client dials so the
// same unix socket / npipe / tcp setups all work uniformly here.
func waitForServerReady(ctx context.Context, hostURL *url.URL) error {
	httpClient, reqURL, err := readinessHTTPClient(hostURL)
	if err != nil {
		return err
	}

	const perAttempt = 100 * time.Millisecond
	deadline := time.Now().Add(serverReadyTimeout())

	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("timed out waiting for server readiness")
		}

		attemptCtx, cancel := context.WithTimeout(ctx, perAttempt)
		err := probeHealth(attemptCtx, httpClient, reqURL, hostURL)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(perAttempt):
		}
	}
}

// readinessHTTPClient builds an *http.Client whose transport dials the
// server using the same scheme-aware logic as *client.Client (unix
// socket, named pipe, or tcp).
func readinessHTTPClient(hostURL *url.URL) (*http.Client, string, error) {
	c, err := client.NewClient("", hostURL.Scheme, hostURL.Host)
	if err != nil {
		return nil, "", err
	}

	tr := cruxlog.CloneDefaultHTTPTransport()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return c.Dial(ctx, network, addr)
	}
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		tr.DisableCompression = true
	}

	httpClient := &http.Client{Transport: cruxlog.WrapHTTPTransport(tr)}

	// For unix sockets / named pipes we still need a syntactically valid
	// HTTP URL; the actual address is resolved by the dialer.
	host := hostURL.Host
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		host = client.DummyHost
	}
	reqURL := (&url.URL{Scheme: "http", Host: host, Path: "/v1/health"}).String()
	return httpClient, reqURL, nil
}

// probeHealth issues a single GET to the readiness endpoint and treats
// any 2xx response as success.
func probeHealth(ctx context.Context, h *http.Client, reqURL string, hostURL *url.URL) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return err
	}
	if hostURL.Scheme == "unix" || hostURL.Scheme == "npipe" {
		req.Host = client.DummyHost
	}
	rsp, err := h.Do(req)
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	_, _ = io.Copy(io.Discard, rsp.Body)
	if rsp.StatusCode < 200 || rsp.StatusCode >= 300 {
		return fmt.Errorf("server health check failed: %s", rsp.Status)
	}
	return nil
}

// restartIfStale checks whether the running server matches the current
// client version. When they differ it asks the server to stand down and,
// if it agrees, removes the stale socket so the caller can start a fresh
// server.
//
// The request is conditional and the server has the last word: it refuses
// while it is hosting anything, because BuildID derives from the
// executable's mtime, so any rebuild (including every `go run`) makes a
// second session look like an upgrade and would otherwise kill the first
// session's workspaces. Servers too old to understand the conditional
// command are left running for the same reason — the request they do
// understand is unconditional. They shut themselves down when they go
// idle, and the next client then finds no socket and spawns a current one.
//
// It returns restarted=true only when the server accepted the shutdown and
// the caller must spawn a replacement.
func restartIfStale(cmd *cobra.Command, hostURL *url.URL) (restarted bool, err error) {
	c, err := client.NewClient("", hostURL.Scheme, hostURL.Host)
	if err != nil {
		return false, err
	}
	vi, err := c.VersionInfo(cmd.Context())
	if err != nil {
		return false, err
	}
	if vi.Version == version.Version && vi.BuildID == version.BuildID {
		return false, nil
	}
	versionFields := []any{
		"server_version", vi.Version,
		"client_version", version.Version,
		"server_build_id", vi.BuildID,
		"client_build_id", version.BuildID,
	}
	// Every refusal — in use, too old to be asked, or unreachable — leads to
	// the same safe outcome: keep using the running server. The wrapped
	// error says which it was.
	if err := c.ShutdownServerIfIdle(cmd.Context()); err != nil {
		if !errors.Is(err, client.ErrUnsupported) {
			slog.Warn("Server version differs but it will not stand down; reusing it",
				append(versionFields, "error", err)...)
			return false, nil
		}
		// The server predates shutdown_if_idle. Fall back to the
		// unconditional command, but only after verifying it is idle.
		if !shutdownLegacyStaleServer(cmd.Context(), c, versionFields) {
			return false, nil
		}
	}
	slog.Info("Stale server accepted shutdown, restarting", versionFields...)
	if err := awaitSocketGone(cmd.Context(), hostURL); err != nil {
		return true, err
	}
	return true, nil
}

// shutdownLegacyStaleServer handles a stale server too old to understand the
// idle-checked shutdown. That server's only "shutdown" command is
// unconditional and would take live sessions down, so it is used only after
// listing workspaces confirms the server is idle. It reports whether the
// server accepted the shutdown; every other outcome (unreachable, busy, or a
// refused shutdown) is logged and reported as false so the caller reuses the
// running server.
func shutdownLegacyStaleServer(ctx context.Context, c *client.Client, versionFields []any) bool {
	workspaces, err := c.ListWorkspaces(ctx)
	if err != nil {
		slog.Warn("Server version differs but it will not stand down; reusing it",
			append(versionFields, "list_error", err)...)
		return false
	}
	if len(workspaces) > 0 {
		slog.Warn("Server version differs and has active workspaces; reusing it",
			append(versionFields, "workspaces", len(workspaces))...)
		return false
	}
	if err := c.ShutdownServer(ctx); err != nil {
		slog.Warn("Server version differs but it will not stand down; reusing it",
			append(versionFields, "error", err)...)
		return false
	}
	return true
}

// awaitSocketGone gives a server that has committed to exiting a moment to
// release its socket, then force-removes whatever is left: the old process
// has latched its decision and will not serve requests again.
func awaitSocketGone(ctx context.Context, hostURL *url.URL) error {
	for range 20 {
		if _, err := os.Stat(hostURL.Host); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	_ = os.Remove(hostURL.Host)
	return nil
}

var safeNameRegexp = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

func startDetachedServer(cmd *cobra.Command, hostURL *url.URL) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to get executable path: %v", err)
	}

	chDir, err := perHostServerDir(hostURL)
	if err != nil {
		return err
	}

	cmdArgs := []string{"server"}
	if clientHost != server.DefaultHost() {
		cmdArgs = append(cmdArgs, "--host", clientHost)
	}

	// Use context.Background() so the parent's context cancellation does not
	// kill the spawned server. detachProcess (Setsid on !windows,
	// DETACHED_PROCESS on windows) is what truly detaches the child from
	// this process's lifetime.
	c := exec.CommandContext(context.Background(), exe, cmdArgs...)
	stdoutPath := filepath.Join(chDir, "stdout.log")
	stderrPath := filepath.Join(chDir, "stderr.log")
	detachProcess(c)

	stdout, err := os.Create(stdoutPath)
	if err != nil {
		return fmt.Errorf("failed to create stdout log file: %v", err)
	}
	defer stdout.Close()
	c.Stdout = stdout

	stderr, err := os.Create(stderrPath)
	if err != nil {
		return fmt.Errorf("failed to create stderr log file: %v", err)
	}
	defer stderr.Close()
	c.Stderr = stderr

	if err := c.Start(); err != nil {
		return fmt.Errorf("failed to start Crux server: %v", err)
	}

	if err := c.Process.Release(); err != nil {
		return fmt.Errorf("failed to detach Crux server process: %v", err)
	}

	return nil
}

func MaybePrependStdin(prompt string) (string, error) {
	if outpost.IsTerminal(os.Stdin.Fd()) {
		return prompt, nil
	}
	fi, err := os.Stdin.Stat()
	if err != nil {
		return prompt, err
	}
	// Check if stdin is a named pipe ( | ) or regular file ( < ).
	if fi.Mode()&os.ModeNamedPipe == 0 && !fi.Mode().IsRegular() {
		return prompt, nil
	}
	bts, err := io.ReadAll(os.Stdin)
	if err != nil {
		return prompt, err
	}
	return string(bts) + "\n\n" + prompt, nil
}

// resolveWorkspaceSessionID resolves a session ID that may be a full
// UUID, full hash, or hash prefix. Works against the Workspace
// interface so both local and client/server paths get hash prefix
// support.
func resolveWorkspaceSessionID(ctx context.Context, ws workspace.Workspace, id string) (session.Session, error) {
	if sess, err := ws.GetSession(ctx, id); err == nil {
		return sess, nil
	}

	sessions, err := ws.ListSessions(ctx)
	if err != nil {
		return session.Session{}, err
	}

	var matches []session.Session
	for _, s := range sessions {
		hash := session.HashID(s.ID)
		if hash == id || strings.HasPrefix(hash, id) {
			matches = append(matches, s)
		}
	}

	switch len(matches) {
	case 0:
		return session.Session{}, fmt.Errorf("session not found: %s", id)
	case 1:
		return matches[0], nil
	default:
		return session.Session{}, fmt.Errorf("session ID %q is ambiguous (%d matches)", id, len(matches))
	}
}

func resolveConnectionCwds(cmd *cobra.Command, remote bool) (string, string, error) {
	if !remote {
		cwd, err := ResolveCwd(cmd)
		return cwd, cwd, err
	}
	localCwd, err := os.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("failed to get current working directory: %v", err)
	}
	workspaceCwd, _ := cmd.Flags().GetString("cwd")
	if workspaceCwd == "" {
		workspaceCwd = localCwd
	}
	return localCwd, workspaceCwd, nil
}

func ResolveCwd(cmd *cobra.Command) (string, error) {
	cwd, _ := cmd.Flags().GetString("cwd")
	if cwd != "" {
		err := os.Chdir(cwd)
		if err != nil {
			return "", fmt.Errorf("failed to change directory: %v", err)
		}
		return cwd, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get current working directory: %v", err)
	}
	return cwd, nil
}

func createDotCruxDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create data directory: %q %w", dir, err)
	}

	gitIgnorePath := filepath.Join(dir, ".gitignore")
	content, err := os.ReadFile(gitIgnorePath)

	// create or update if old version
	if os.IsNotExist(err) || string(content) == oldGitIgnore {
		if err := os.WriteFile(gitIgnorePath, []byte(defaultGitIgnore), 0o644); err != nil {
			return fmt.Errorf("failed to create .gitignore file: %q %w", gitIgnorePath, err)
		}
	}

	return nil
}

//go:embed gitignore/old
var oldGitIgnore string

//go:embed gitignore/default
var defaultGitIgnore string
