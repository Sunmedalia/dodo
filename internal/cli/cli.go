package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

// CheckInteractiveLaunch refuses starting an interactive Dodo UI inside an
// existing Dodo terminal pane.
func CheckInteractiveLaunch() error {
	return checkInteractiveLaunchWithGetenv(os.Getenv)
}

func checkInteractiveLaunchWithGetenv(getenv func(string) string) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	if strings.TrimSpace(getenv("DODO_PANE_REF")) != "" || strings.TrimSpace(getenv("DODO_PANE_UID")) != "" {
		return errors.New("cannot start a nested Dodo UI inside a Dodo pane. Use dodo mux split or open Dodo in an external terminal")
	}
	return nil
}

func checkInteractiveLaunch() error { return CheckInteractiveLaunch() }

// ResolveClientMode resolves and validates the interactive client UI mode
// ("legacy" or "structured") from the --client-mode flag and DODO_CLIENT_MODE
// environment variable fallback (default "legacy").
func ResolveClientMode(flagVal string, flagSet bool, getenv func(string) string) (string, error) {
	return ResolveClientModeWithConfig(flagVal, flagSet, getenv, "")
}

// ResolveClientModeWithConfig resolves and validates the interactive client UI
// mode ("legacy" or "structured") using strict precedence:
// --client-mode flag > DODO_CLIENT_MODE env > config clientMode > default ("legacy").
func ResolveClientModeWithConfig(flagVal string, flagSet bool, getenv func(string) string, configVal string) (string, error) {
	source := "--client-mode"
	raw := flagVal
	if !flagSet {
		if getenv != nil {
			raw = getenv("DODO_CLIENT_MODE")
		} else {
			raw = os.Getenv("DODO_CLIENT_MODE")
		}
		if strings.TrimSpace(raw) != "" {
			source = "DODO_CLIENT_MODE"
		} else if strings.TrimSpace(configVal) != "" {
			raw = configVal
			source = "config clientMode"
		} else {
			return ClientModeLegacy, nil
		}
	}
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case ClientModeLegacy, ClientModeStructured:
		return norm, nil
	default:
		return "", fmt.Errorf("invalid %s value %q (must be %q or %q)", source, raw, ClientModeLegacy, ClientModeStructured)
	}
}

func resolveConfiguredClientMode(cfgPath, wsRoot string) (string, error) {
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsRoot,
		SkipEnvLayer:  true,
	})
	if err != nil {
		if errors.Is(err, config.ErrInvalidClientMode) {
			return "", err
		}
		// Do not block attaching to an already-running daemon on unrelated transient config edit errors.
		return "", nil
	}
	return cfg.ClientMode, nil
}

// RepairStartupHooks refreshes external agent hook binaries for root.
func RepairStartupHooks(root string) {
	if err := config.RepairExternalHookBinaries(root); err != nil {
		fmt.Fprintln(os.Stderr, "dodo: hook repair failed:", err)
	}
}

func repairStartupHooks(root string) { RepairStartupHooks(root) }

// ResolveRootArg turns an optional file/dir CLI argument into an absolute
// workspace root directory path.
func ResolveRootArg(arg string) (string, error) {
	return resolveRootArgWithGetwd(arg, os.Getwd)
}

func resolveRootArgWithGetwd(arg string, getwd func() (string, error)) (string, error) {
	if strings.TrimSpace(arg) == "" {
		if getwd != nil {
			return getwd()
		}
		return os.Getwd()
	}
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err == nil && !st.IsDir() {
		return filepath.Dir(abs), nil
	}
	return abs, nil
}

func resolveRootArg(arg string) (string, error) { return ResolveRootArg(arg) }

// ClearDaemonSessionSnapshot removes the saved session snapshot file matching
// cfgPath and project root (ignoring missing files).
func ClearDaemonSessionSnapshot(cfgPath, root string) {
	if strings.TrimSpace(root) == "" {
		return
	}
	cfgDir := ""
	if strings.TrimSpace(cfgPath) != "" {
		cfgDir = filepath.Dir(cfgPath)
	}
	snapPath := daemon.DefaultSessionSnapshotPath(cfgDir, root)
	if snapPath != "" {
		_ = os.Remove(snapPath)
	}
}

// ProjectSocketOptions configures how ProjectSocketWithOptions locates or spawns
// a background project daemon.
type ProjectSocketOptions struct {
	NoSession bool
	ResumeID  string
	Exact     bool
	NoTUI     bool
	Build     BuildInfo
}

// ProjectSocket returns the daemon socket serving targetDir (reusing a matching
// daemon or spawning a new one under the registry lock). When exact is true,
// nested child directories never silently match a parent project daemon.
func ProjectSocket(cfgPath, targetDir string, noSession bool, resumeID string, exact bool, build BuildInfo) (string, bool, string, error) {
	return ProjectSocketWithOptions(cfgPath, targetDir, ProjectSocketOptions{
		NoSession: noSession,
		ResumeID:  resumeID,
		Exact:     exact,
		Build:     build,
	})
}

// ProjectSocketWithOptions returns the daemon socket serving targetDir, reusing
// an existing matching daemon if running or spawning a new one under the registry
// lock. When opts.NoTUI is true, a newly spawned daemon runs with --daemon-no-tui
// so zero legacy tui.App code is instantiated in the backend server.
func ProjectSocketWithOptions(cfgPath, targetDir string, opts ProjectSocketOptions) (string, bool, string, error) {
	return projectSocketWithRegistry(defaultDaemonClient{}, cfgPath, targetDir, opts)
}

func projectSocketWithRegistry(reg DaemonRegistry, cfgPath, targetDir string, opts ProjectSocketOptions) (string, bool, string, error) {
	if reg == nil {
		reg = defaultDaemonClient{}
	}
	build := normalizeBuildInfo(opts.Build)
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return "", false, "", err
	}
	var sockPath string
	var existing bool
	var upgradeHint string
	err = reg.WithRegistryLock(runtimeDir, func() error {
		if opts.Exact {
			// Re-resolve under the registry lock, including paths from old history.
			targetDir = daemon.CanonicalPath(targetDir)
			if st, err := os.Stat(targetDir); err != nil || !st.IsDir() {
				return fmt.Errorf("invalid project directory %q", targetDir)
			}
			p, found, err := reg.ProjectForRoot(cfgPath, targetDir)
			if err != nil {
				return err
			}
			if found {
				if !p.Switchable() {
					return fmt.Errorf("project unavailable or requires daemon upgrade: %s", targetDir)
				}
				if p.Running() {
					sockPath = p.Socket
					existing = true
					return nil
				}
			}
		} else {
			list, err := reg.ListInDir(runtimeDir)
			if err != nil {
				return err
			}
			if match, ok := daemon.FindBestMatch(list, targetDir); ok {
				sockPath = match.SocketPath
				existing = true
				if mismatch, hint := daemon.CheckVersionUpgrade(match.Version, match.BuildID, match.BinaryHash, build.Version, build.BuildID, daemon.CurrentBinaryHash()); mismatch && hint != "" {
					upgradeHint = hint
				}
				return nil
			}
		}
		id, idErr := daemon.GenerateID()
		if idErr != nil {
			return idErr
		}
		sockPath = daemon.DaemonEndpoint(runtimeDir, cfgPath, id)
		metaPath := filepath.Join(runtimeDir, id+".json")
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return exeErr
		}
		spawnArgs := []string{
			"--daemon-serve",
			"--daemon-id", id,
			"--daemon-sock", sockPath,
			"--daemon-meta", metaPath,
			"--config", cfgPath,
		}
		if opts.NoTUI {
			spawnArgs = append(spawnArgs, "--daemon-no-tui")
		}
		if opts.NoSession {
			spawnArgs = append(spawnArgs, "--no-session")
		}
		if opts.ResumeID != "" {
			spawnArgs = append(spawnArgs, "--resume", opts.ResumeID)
		}
		spawnArgs = append(spawnArgs, targetDir)
		return reg.SpawnAndWait(exe, spawnArgs, 8*time.Second)
	})
	return sockPath, existing, upgradeHint, err
}

func projectSocket(cfgPath, targetDir string, noSession bool, resumeID string, exact bool) (string, bool, string, error) {
	return ProjectSocket(cfgPath, targetDir, noSession, resumeID, exact, defaultBuildInfo())
}

// Run parses CLI arguments and dispatches either a pure CLI subcommand or one
// of the runtime callbacks supplied via hooks without mutating package globals.
func Run(args []string, build BuildInfo, hooks RuntimeHooks) (int, error) {
	return New(Options{Build: build, Hooks: hooks}).Run(args)
}

func runRootFlags(args []string, env muxCLIEnv) (int, error) {
	build := env.buildInfo()
	hooks := env.runtimeHooks()

	fs := flag.NewFlagSet("dodo", flag.ContinueOnError)
	stderr := env.stderr()
	fs.SetOutput(stderr)

	cfgFlag := fs.String("config", config.ResolveGlobalConfigPath(""), "configuration file")
	clientModeFlag := fs.String("client-mode", "", "interactive client UI mode: legacy or structured (precedence: --client-mode > DODO_CLIENT_MODE > config clientMode > legacy)")
	uiFlag := fs.String("ui", "", "interactive UI version: v1 (legacy) or v2 (next-gen workbench; env fallback DODO_UI)")
	doctor := fs.Bool("doctor", false, "check toolchain and built-in dodo agent")
	noDaemon := fs.Bool("no-daemon", false, "run directly in foreground without background daemon")
	standaloneFlag := fs.Bool("standalone", false, "alias for --no-daemon: run directly in foreground without background daemon")
	noSession := fs.Bool("no-session", false, "skip automatic session restoration on startup")
	resumeFlag := fs.String("resume", "", "resume a saved Native Agent session on startup (session ID or 'latest')")
	listDaemons := fs.Bool("list-daemons", false, "list running background project daemons")
	killDaemon := fs.Bool("kill-daemon", false, "stop the background daemon matching the current or given directory")
	killAllDaemons := fs.Bool("kill-all-daemons", false, "stop all running background daemons")
	force := fs.Bool("force", false, "force stop background daemon(s)")
	remoteFlag := fs.String("remote", "", "attach to a remote dodo daemon over SSH (e.g. user@host or user@host:2222)")
	remoteBinFlag := fs.String("remote-bin", "", "remote dodo executable path when using --remote (default \"dodo\")")
	showVersion := fs.Bool("version", false, "print version")

	// Built-in dodo agent headless CLI flags.
	agentRun := fs.String("agent-run", "", "run the built-in dodo agent headlessly on a single prompt ("+agentRunExitCodeHelp+")")
	agentMode := fs.String("agent-mode", "", "override dodo mode for --agent-run (auto|plan|ask|bypass)")
	agentProvider := fs.String("agent-provider", "", "override dodo LLM provider ID for --agent-run")
	agentModel := fs.String("agent-model", "", "override dodo model ID for --agent-run")
	agentAutoApprove := fs.Bool("agent-auto-approve", false, "auto-approve tool permissions in --agent-run mode")
	agentTrustWorkspaceMCP := fs.Bool("agent-trust-workspace-mcp", false, "trust and launch workspace .dodo/mcp.json / .mcp.json servers during --agent-run")
	agentJSON := fs.Bool("agent-json", false, "emit NDJSON harness events to stdout during --agent-run")
	agentMaxSteps := fs.Int("agent-max-steps", -1, "optional per-turn model/tool step cap for --agent-run (-1 = use config, 0 = unlimited)")
	agentMaxCost := fs.Float64("agent-max-cost", -1, "optional estimated USD budget for --agent-run (-1 = use config, 0 = unlimited)")
	agentTimeout := fs.Duration("agent-timeout", 0, "optional wall-clock timeout for --agent-run, e.g. 30m (0 = none)")
	agentGoal := fs.Bool("agent-goal", false, "run --agent-run prompt in autonomous Goal mode")
	agentGoalVerify := fs.String("agent-goal-verify", "", "optional deterministic verification command for --agent-goal")
	agentGoalMaxIters := fs.Int("agent-goal-max-iters", 0, "optional max iterations for --agent-goal (0 = config default)")
	agentGoalAudit := fs.Bool("agent-goal-audit", false, "enable independent verification subagent audit for --agent-goal")
	agentLoop := fs.Bool("agent-loop", false, "run --agent-run prompt in Loop mode (continuous or periodic)")
	agentLoopInterval := fs.Duration("agent-loop-interval", 0, "interval between iterations for --agent-loop (0 = continuous)")
	agentLoopMax := fs.Int("agent-loop-max", 0, "max iterations for --agent-loop (0 = default)")
	agentLoopUntil := fs.String("agent-loop-until", "", "stop --agent-loop when command exits 0")
	agentLoopUntilMatch := fs.String("agent-loop-until-match", "", "stop --agent-loop when reply matches regex")
	agentLoopFresh := fs.Bool("agent-loop-fresh", false, "reset conversation context between --agent-loop iterations with carry-over digest")

	// Internal daemon launcher flags.
	daemonServe := fs.Bool("daemon-serve", false, "")
	daemonHeadless := fs.Bool("daemon-headless", false, "")
	daemonNoTUI := fs.Bool("daemon-no-tui", false, "")
	daemonRestoreSession := fs.Bool("daemon-restore-session", false, "")
	daemonID := fs.String("daemon-id", "", "")
	daemonSock := fs.String("daemon-sock", "", "")
	daemonMeta := fs.String("daemon-meta", "", "")
	daemonReadyFD := fs.Int("daemon-ready-fd", -1, "")

	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: dodo [options] [directory]")
		fmt.Fprintln(stderr, "       dodo --remote <user@host[:port]> [remote-dir]")
		fmt.Fprintln(stderr, "       dodo mux [--remote <host>] <command> [args...]")
		fmt.Fprintln(stderr, "       dodo search-sessions <query> [--all] [--role user|assistant|tool] [--regex] [--json]")
		fmt.Fprintln(stderr, "       dodo hook <emit|config|install|uninstall|status|test> [args...]")
		fmt.Fprintln(stderr, "       dodo run|task|worker|gate|workflow --help")
		fmt.Fprintln(stderr, "       dodo inbox <list|send|ack|watch|clear|path> [args...]")
		fmt.Fprintln(stderr, "       dodo group <create|list|show|add|remove|send|reply|history|continue|stop|watch> [args...]")
		fmt.Fprintln(stderr, "       dodo mcp <group|print-config> [args...]")
		fmt.Fprintln(stderr, "       dodo config <path|schema|validate|effective|reload|secret|mcp-secret|secret-backend> [args...]")
		fmt.Fprintln(stderr, "")
		fs.VisitAll(func(f *flag.Flag) {
			if strings.HasPrefix(f.Name, "daemon-") {
				return
			}
			s := fmt.Sprintf("  -%s", f.Name)
			name, usage := flag.UnquoteUsage(f)
			if name != "" {
				s += " " + name
			}
			if len(s) <= 4 {
				s += "\t"
			} else {
				s += "\n    \t"
			}
			s += usage
			if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
				s += fmt.Sprintf(" (default %q)", f.DefValue)
			}
			fmt.Fprintln(stderr, s)
		})
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		// FlagSet has already printed the diagnostic and usage.
		return 2, nil
	}

	if *showVersion {
		if build.BuildID != "" && build.BuildID != "dev" {
			fmt.Fprintf(env.stdout(), "dodo %s (%s)\n", build.Version, build.BuildID)
		} else {
			fmt.Fprintln(env.stdout(), "dodo", build.Version)
		}
		return 0, nil
	}

	configSet := false
	clientModeSet := false
	uiSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "config":
			configSet = true
		case "client-mode":
			clientModeSet = true
		case "ui":
			uiSet = true
		}
	})

	cfgPath := *cfgFlag
	if !configSet {
		if envCfg := strings.TrimSpace(env.getenv("DODO_CONFIG")); envCfg != "" {
			cfgPath = envCfg
		}
	}
	if abs, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = abs
	}

	if *daemonServe {
		if hooks.RunDaemonServer == nil {
			return 1, errors.New("daemon server runtime is not available")
		}
		err := hooks.RunDaemonServer(DaemonServeOptions{
			ConfigPath:     cfgPath,
			Headless:       *daemonHeadless,
			NoTUI:          *daemonNoTUI,
			NoSession:      *noSession,
			RestoreSession: *daemonRestoreSession,
			ResumeID:       strings.TrimSpace(*resumeFlag),
			DaemonID:       *daemonID,
			SocketPath:     *daemonSock,
			MetaPath:       *daemonMeta,
			ReadyFD:        *daemonReadyFD,
			TargetArg:      fs.Arg(0),
		})
		if err != nil {
			return 1, err
		}
		return 0, nil
	}

	if clientModeSet {
		if _, err := ResolveClientMode(*clientModeFlag, true, env.getenv); err != nil {
			return 2, err
		}
	}
	if uiSet {
		if _, err := ResolveUIVersion(*uiFlag, true, env.getenv); err != nil {
			return 2, err
		}
	}

	if *listDaemons {
		if err := cmdListDaemons(env, cfgPath); err != nil {
			return 1, err
		}
		return 0, nil
	}
	if *killAllDaemons {
		if err := cmdKillAllDaemons(env, cfgPath, *force); err != nil {
			return 1, err
		}
		return 0, nil
	}
	if *killDaemon {
		if err := cmdKillDaemon(env, cfgPath, fs.Arg(0), *force); err != nil {
			return 1, err
		}
		return 0, nil
	}

	posArg := fs.Arg(0)
	standalone := *noDaemon || *standaloneFlag
	isInteractive := strings.TrimSpace(*remoteFlag) != "" || (!*doctor && strings.TrimSpace(*agentRun) == "")
	clientMode := ClientModeLegacy
	uiVersion := ""
	if isInteractive {
		var uiErr error
		uiVersion, uiErr = ResolveUIVersion(*uiFlag, uiSet, env.getenv)
		if uiErr != nil {
			return 2, uiErr
		}
		var cfgClientMode string
		if !clientModeSet && strings.TrimSpace(env.getenv("DODO_CLIENT_MODE")) == "" {
			wsRoot := ""
			if strings.TrimSpace(*remoteFlag) == "" {
				wsRoot, _ = resolveRootArgWithGetwd(posArg, env.getwd)
			}
			var cfgErr error
			cfgClientMode, cfgErr = resolveConfiguredClientMode(cfgPath, wsRoot)
			if cfgErr != nil {
				return 2, cfgErr
			}
		}
		var err error
		clientMode, err = ResolveClientModeWithConfig(*clientModeFlag, clientModeSet, env.getenv, cfgClientMode)
		if err != nil {
			return 2, err
		}
		if standalone && clientMode == ClientModeStructured && uiVersion != UIVersionV2 {
			return 2, errors.New("--client-mode=structured cannot be combined with --no-daemon (pass --client-mode=legacy for standalone foreground mode)")
		}
		if err := checkInteractiveLaunchWithGetenv(env.getenv); err != nil {
			return 1, err
		}
	}
	if strings.TrimSpace(*remoteFlag) != "" {
		spec, err := daemon.ParseSSHRemote(*remoteFlag)
		if err != nil {
			return 1, err
		}
		if strings.TrimSpace(posArg) != "" {
			spec.Dir = strings.TrimSpace(posArg)
		}
		if strings.TrimSpace(*remoteBinFlag) != "" {
			spec.RemoteBin = strings.TrimSpace(*remoteBinFlag)
		}
		spec.AutoStart = true
		if hooks.AttachRemote == nil {
			return 1, errors.New("remote attach runtime is not available")
		}
		return hooks.AttachRemote(AttachRemoteRequest{
			Endpoint:   daemon.FormatSSHRemoteEndpoint(spec),
			Host:       spec.Host,
			RemoteDir:  spec.Dir,
			ClientMode: clientMode,
			UIVersion:  uiVersion,
		})
	}
	if !*doctor && strings.TrimSpace(*agentRun) == "" && !standalone && daemon.Supported() {
		if hooks.AttachLocal == nil {
			return 1, errors.New("interactive attach runtime is not available")
		}
		// Do not block attaching to an already-running daemon on a transient config edit error;
		// the daemon validates and displays reload banners cleanly on its own.
		return hooks.AttachLocal(AttachLocalRequest{
			ConfigPath: cfgPath,
			TargetArg:  posArg,
			NoSession:  *noSession,
			ResumeID:   strings.TrimSpace(*resumeFlag),
			ClientMode: clientMode,
			UIVersion:  uiVersion,
		})
	}

	wsRoot, _ := ResolveRootArg(posArg)
	var cliOverrides *config.CLIOverrides
	if strings.TrimSpace(*agentMode) != "" ||
		strings.TrimSpace(*agentProvider) != "" ||
		strings.TrimSpace(*agentModel) != "" ||
		*agentMaxSteps >= 0 ||
		*agentMaxCost >= 0 {
		ov := &config.CLIOverrides{
			Mode:       strings.TrimSpace(*agentMode),
			ProviderID: strings.TrimSpace(*agentProvider),
			Model:      strings.TrimSpace(*agentModel),
		}
		if *agentMaxSteps >= 0 {
			ms := *agentMaxSteps
			ov.MaxSteps = &ms
		}
		if *agentMaxCost >= 0 {
			mc := *agentMaxCost
			ov.MaxCostUSD = &mc
		}
		cliOverrides = ov
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsRoot,
		CLIOverrides:  cliOverrides,
	})
	if err != nil {
		return 1, err
	}
	if *doctor {
		fmt.Fprint(env.stdout(), config.DoctorWithOptions(cfg, config.DoctorOptions{
			WorkspaceRoot: wsRoot,
			Trusted:       config.IsLocalFolderTrusted(cfg.TrustedFolders, wsRoot),
		}))
		appendLiveDoctorDiagnostics(env.stdout(), cfgPath, wsRoot, env)
		return 0, nil
	}
	if strings.TrimSpace(*agentRun) != "" {
		return runNativeAgentCLI(cfg, agentCLIOptions{
			Prompt:            *agentRun,
			Mode:              *agentMode,
			ProviderID:        *agentProvider,
			Model:             *agentModel,
			AutoApprove:       *agentAutoApprove,
			TrustWorkspaceMCP: *agentTrustWorkspaceMCP,
			JSONOutput:        *agentJSON,
			Workspace:         posArg,
			MaxSteps:          *agentMaxSteps,
			MaxCostUSD:        *agentMaxCost,
			Timeout:           *agentTimeout,
			Goal:              *agentGoal,
			GoalVerify:        *agentGoalVerify,
			GoalMaxIters:      *agentGoalMaxIters,
			GoalAudit:         *agentGoalAudit,
			Loop:              *agentLoop,
			LoopInterval:      *agentLoopInterval,
			LoopMax:           *agentLoopMax,
			LoopUntil:         *agentLoopUntil,
			LoopUntilMatch:    *agentLoopUntilMatch,
			LoopFresh:         *agentLoopFresh,
		})
	}
	if standalone || !daemon.Supported() {
		if uiVersion == UIVersionV2 {
			if hooks.RunStandaloneV2 == nil {
				return 1, errors.New("standalone v2 UI runtime is not available")
			}
			return 0, hooks.RunStandaloneV2(cfg, posArg, strings.TrimSpace(*resumeFlag))
		}
		if hooks.RunStandalone == nil {
			return 1, errors.New("standalone UI runtime is not available")
		}
		return 0, hooks.RunStandalone(cfg, posArg, strings.TrimSpace(*resumeFlag))
	}
	if hooks.AttachLocal == nil {
		return 1, errors.New("interactive attach runtime is not available")
	}
	return hooks.AttachLocal(AttachLocalRequest{
		ConfigPath: cfgPath,
		TargetArg:  posArg,
		NoSession:  *noSession,
		ResumeID:   strings.TrimSpace(*resumeFlag),
		ClientMode: clientMode,
		UIVersion:  uiVersion,
	})
}

func cmdListDaemons(env muxCLIEnv, cfgPath string) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := env.client().ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(env.stdout(), "No running dodo daemons.")
		return nil
	}
	tw := tabwriter.NewWriter(env.stdout(), 0, 2, 2, ' ', ' ')
	fmt.Fprintln(tw, "ID\tPID\tSTATE\tCLIENTS\tAGENTS\tTERMS\tROOT")
	for _, d := range list {
		state := "detached"
		if d.Attached {
			state = "attached"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%d\t%s\n", d.ID, d.PID, state, d.AttachedClients, d.ActiveAgents, d.Terminals, d.Root)
	}
	return tw.Flush()
}

func cmdKillDaemon(env muxCLIEnv, cfgPath, targetArg string, force bool) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	targetDir, _, err := daemon.ResolveTarget(targetArg)
	if err != nil {
		return err
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := env.client().ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	match, ok := daemon.FindBestMatch(list, targetDir)
	if !ok {
		return fmt.Errorf("no running daemon matches %s", targetDir)
	}
	if err := env.client().StopWithOptions(match, daemon.ShutdownOptions{Force: force, Timeout: 8 * time.Second}); err != nil {
		return err
	}
	if !match.SessionProtected {
		env.client().ClearSessionSnapshot(cfgPath, match.Root)
	}
	fmt.Fprintf(env.stdout(), "Stopped Dodo daemon %s (%s)\n", match.ID, match.Root)
	return nil
}

func cmdKillAllDaemons(env muxCLIEnv, cfgPath string, force bool) error {
	if !daemon.Supported() {
		return daemon.ErrUnsupported
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return err
	}
	list, err := env.client().ListInDir(runtimeDir)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(env.stdout(), "No running dodo daemons.")
		return nil
	}
	for _, d := range list {
		if err := env.client().StopWithOptions(d, daemon.ShutdownOptions{Force: force, Timeout: 8 * time.Second}); err != nil {
			return err
		}
		if !d.SessionProtected {
			env.client().ClearSessionSnapshot(cfgPath, d.Root)
		}
		fmt.Fprintf(env.stdout(), "Stopped Dodo daemon %s (%s)\n", d.ID, d.Root)
	}
	return nil
}
