package cli

import (
	"context"
	"dodo/internal/appport"
	"dodo/internal/daemon"
	"dodo/internal/terminal/shellinit"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	muxExitBlocked = 10
	muxExitStalled = 11
	muxExitError   = 12
	muxExitTimeout = 124
)

func muxExitCodeForState(state string) int {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "blocked":
		return muxExitBlocked
	case "stalled":
		return muxExitStalled
	case "error":
		return muxExitError
	case "timeout":
		return muxExitTimeout
	default:
		return 0
	}
}

type muxGlobalOpts struct {
	ConfigPath string
	DaemonID   string
	SocketPath string
	Dir        string
	Remote     string
	RemoteBin  string
	Target     string
	JSON       bool
}

type muxCLIEnv struct {
	Stdout           io.Writer
	Stderr           io.Writer
	Stdin            io.Reader
	Client           DaemonClient
	AppClientFactory func(endpoint string) appport.WorkbenchClient
	Hooks            RuntimeHooks
	Build            BuildInfo
	Getenv           func(string) string
	Getwd            func() (string, error)
}

func defaultMuxCLIEnv() muxCLIEnv {
	return muxCLIEnv{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Stdin:  os.Stdin,
	}
}

func runMuxCLI(args []string) (int, error) {
	return runMuxCLIWithEnv(args, defaultMuxCLIEnv())
}

func runMuxCLIWithEnv(args []string, env muxCLIEnv) (int, error) {
	env = env.normalized()
	globals, rest, err := extractMuxGlobals(args)
	if err != nil {
		return 1, err
	}
	if len(rest) == 0 {
		printMuxHelp(env.Stdout)
		return 0, nil
	}
	sub := strings.ToLower(strings.TrimSpace(rest[0]))
	subArgs := rest[1:]

	code, err := dispatchMuxSubcommand(globals, sub, subArgs, env)
	if errors.Is(err, flag.ErrHelp) {
		return 0, nil
	}
	return code, err
}

type muxSubcommandFunc func(globals muxGlobalOpts, subArgs []string, env muxCLIEnv) (int, error)

func buildMuxSubcommandRegistry() map[string]muxSubcommandFunc {
	reg := make(map[string]muxSubcommandFunc, 80)
	add := func(fn muxSubcommandFunc, names ...string) {
		for _, n := range names {
			reg[n] = fn
		}
	}
	add(func(_ muxGlobalOpts, _ []string, env muxCLIEnv) (int, error) {
		printMuxHelp(env.Stdout)
		return 0, nil
	}, "help", "-h", "--help")
	add(muxCmdStart, "start", "new-session", "new")
	add(muxCmdStop, "stop", "kill-daemon")
	add(muxCmdRestart, "restart", "upgrade-restart")
	add(muxCmdAttach, "attach", "a")
	add(func(g muxGlobalOpts, a []string, e muxCLIEnv) (int, error) { return muxCmdList(g, a, e, "tree") }, "ls", "list")
	add(func(g muxGlobalOpts, a []string, e muxCLIEnv) (int, error) { return muxCmdList(g, a, e, "panes") }, "list-panes", "lsp", "panes")
	add(func(g muxGlobalOpts, a []string, e muxCLIEnv) (int, error) { return muxCmdList(g, a, e, "workspaces") }, "list-workspaces", "lsw", "windows", "ws")
	add(muxCmdCapture, "capture", "capture-pane", "cap")
	add(muxCmdSend, "send", "send-keys")
	add(muxCmdWait, "wait")
	add(muxCmdExec, "exec", "run")
	add(muxCmdEvents, "events")
	add(muxCmdFollow, "follow", "watch", "tail")
	add(muxCmdShellInit, "shell-init")
	add(muxCmdSplit, "split", "split-window", "sp")
	add(muxCmdNewWorkspace, "new-workspace", "new-window", "neww")
	add(muxCmdFocus, "focus", "select-pane", "selectp")
	add(muxCmdZoom, "zoom")
	add(muxCmdResize, "resize", "resize-pane", "resizep")
	add(muxCmdLayout, "layout", "select-layout")
	add(muxCmdBalanceLayout, "balance", "balance-layout")
	add(muxCmdBreakPane, "break-pane", "breakp")
	add(muxCmdJoinPane, "join-pane", "joinp")
	add(muxCmdSyncInput, "sync-panes", "sync-input", "synchronize-panes")
	add(muxCmdPopup, "popup", "display-popup")
	add(muxCmdScripts, "scripts", "list-scripts")
	add(muxCmdRunScript, "run-script", "script")
	add(muxCmdPrompt, "prompt")
	add(muxCmdPorts, "ports")
	add(muxCmdPS, "ps", "overview", "status")
	add(muxCmdDiagnostics, "diagnostics", "diag", "doctor")
	add(muxCmdReview, "review")
	add(func(g muxGlobalOpts, subArgs []string, env muxCLIEnv) (int, error) {
		if g.JSON {
			subArgs = append([]string{"--json"}, subArgs...)
		}
		if g.Dir != "" {
			subArgs = append([]string{"--dir", g.Dir}, subArgs...)
		}
		return runSearchSessionsCLIWithEnv(subArgs, env)
	}, "search-sessions", "search")
	add(muxCmdHide, "hide")
	add(muxCmdShow, "show", "restore")
	add(muxCmdToggle, "toggle")
	add(muxCmdNewTab, "new-tab")
	add(muxCmdListTabs, "list-tabs", "lst", "tabs")
	add(muxCmdSwitchTab, "switch-tab", "select-tab")
	add(muxCmdRenameTab, "rename-tab")
	add(muxCmdKillTab, "kill-tab")
	add(muxCmdRenameWorkspace, "rename-workspace", "rename-window")
	add(muxCmdRenamePane, "rename-pane")
	add(muxCmdRespawnPane, "respawn-pane", "respawnp")
	add(muxCmdSwapPane, "swap-pane", "swapp")
	add(muxCmdKillPane, "kill-pane", "killp")
	add(muxCmdKillWorkspace, "kill-workspace", "kill-window", "killw")
	add(muxCmdPermissions, "permissions", "perms")
	add(muxCmdApprove, "approve", "perm")
	add(muxCmdAgent, "agent")
	add(muxCmdOpen, "open")
	add(muxCmdDumpLayout, "dump-layout")
	add(muxCmdApplyLayout, "apply", "apply-layout")
	add(muxCmdSaveSession, "save-session")
	add(muxCmdRestoreSession, "restore-session")
	add(muxCmdRestoreReport, "restore-report", "restore-status")
	add(muxCmdRetryRestore, "retry-restore")
	add(muxCmdSessionDispose, "session-dispose")
	add(muxCmdBatch, "batch")
	add(runHookCLIWithGlobals, "hook")
	add(runInboxCLIWithGlobals, "inbox")
	add(runGroupCLIWithGlobals, "group")
	return reg
}

var muxSubcommandRegistry = buildMuxSubcommandRegistry()

func dispatchMuxSubcommand(globals muxGlobalOpts, sub string, subArgs []string, env muxCLIEnv) (int, error) {
	fn, ok := muxSubcommandRegistry[sub]
	if !ok {
		return 1, fmt.Errorf("unknown mux subcommand %q (run 'dodo mux help')", sub)
	}
	return fn(globals, subArgs, env)
}

func printMuxHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Mux CLI — tmux-compatible terminal & agent multiplexer control

Usage:
  dodo mux [global-flags] <command> [options] [args...]
  dodo mx  [global-flags] <command> [options] [args...]

Global Flags:
  --daemon <id>       Target a specific running Dodo daemon ID (or prefix)
  --socket <path>     Target an explicit daemon Unix socket path
  --dir <path>        Target the daemon matching a project directory
  --config <path>     Configuration file path
  --json              Emit machine-readable JSON output

Session & Inspection:
  start [dir]         Start (or reuse) a headless background Dodo daemon
  stop [dir]          Stop the target daemon (-f/--force, --idle)
  attach [dir]        Attach interactive TUI to the target daemon
  ls                  List all workspaces, tabs, and panes (with live CWD/proc/agent/idle)
  list-panes (lsp)    List panes in flat tabular format
  list-workspaces     List workspaces (lsw)
  list-tabs (lst)     List tabs in a workspace (-w <ws>)
  shell-init <shell>  Print OSC 133 + OSC 7 shell integration script (zsh|bash|fish)

Screen Perception, Streaming & Automation:
  capture (cap)       Capture terminal VT screen (or structured agent transcript / diff / file)
                        -t <target>  -S <scrollback>  -n <last-lines>  -e/--ansi
                        -J/--join-wrapped  --last-cmd  --full  --raw
                        --since-hash <hash>  --since-seq <n>  --json
  send (send-keys)    Send smart keys or bracketed-paste text to a pane
                        -t <target>  -l/--literal  --paste  --enter  --delay <dur>
                        --stdin  --wait-match <re>  --wait-idle  --wait-permission
                        --wait-external-state <st>  --stable <dur>  --wait-exit
                        --timeout <dur>  --capture  -J/--join-wrapped  --last-cmd
  wait                Event-driven wait for match, shell/agent idle, external agent state, permission, stability, or exit
                        -t <target>  --match <re>  --idle  --permission  --blocked
                        --external-state <idle|completed|turn-end|ready|running|permission|error>
                        --external-agent-ready  --stable <dur>  --exit  --interval <dur>
                        --timeout <dur>  --capture   (exit 124 on timeout)
  exec (run)          Run a command and return clean output + exact exit code
                        -t <target>  --timeout <dur>  --in-pane/--pty  --create  <command...>
  events              Stream or replay workbench events (NDJSON with --json; -t, --types, --since-seq, --replay, --no-follow, --limit, --timeout; exit 124 on timeout)
  follow (watch)      Stream live output deltas from a pane (-t, -e/--ansi, --no-snapshot, --timeout; exit 124 on timeout)

AI Agent & Workbench Control:
  permissions (perms) List pending Agent permission requests (-t <target>, --json)
  approve (perm)      Approve or reject a pending permission (-t, --id, --allow|--always|--deny|--cancel)
  agent <op> [val]    Control Agent pane: cancel | mode | model | switch | queue | clear | compact | rewind
  open <path[:line]>  Open a file in the Files preview pane (-t <target>)

Layout, Tabs, Hide-Keepalive & Workspace Control:
  split (sp)          Split a pane (-x/--horizontal|-v/--vertical, -k terminal|agent|files|diff, -c dir, --title, --agent ID | --cmd, --ratio, -b, -d, [cmd])
  new-workspace       Create a workspace (-n title, -w/--worktree slug, --kind)
  new-tab             Create a tab in a workspace (-w, -k, --agent ID, --title, -d)
  switch-tab          Switch active tab (-w, <tN|wN:tN|tb_<hex>|title|next|prev>)
  rename-tab          Rename a tab (-w, --tab, <title>)
  kill-tab            Close a tab (-t/--tab TAB|PANE, -w, -f/--force)
  hide / show         Hide (keep-alive) or restore a pane ([target] / -t <target>)
  toggle <kind>       Toggle keep-alive companion pane (terminal|diff|files|agent)
  focus (select-pane) Focus a pane or workspace ([target] / -t <target>)
  zoom                Toggle/set pane zoom (-t <target>, --on|--off|--toggle)
  resize              Resize pane (-L|-R|-U|-D, --step 0.05, -Z for zoom)
  layout              Apply preset layout (main-left|columns|rows|grid, -w, --tab)
  swap-pane           Swap two panes ([-s src] <dst>)
  rename-workspace    Rename a workspace (-w, <title>)
  rename-pane         Set custom title on a terminal pane (-t, <title>)
  respawn-pane        Restart shell in a terminal pane (-t, -f/--force)
  kill-pane (killp)   Close a pane ([target] / -t <target>, -f/--force for busy panes)
  kill-workspace      Close a workspace ([target] / -t <target>, -f/--force, --remove-worktree, --no-teardown)
  prompt <text>       Send a prompt to an Agent or CLI-agent terminal (--wait distinguishes completed/blocked/stalled/error)
  ports               List listening TCP ports owned by terminal panes (-w, --all, --json)
  ps                  Cross-worktree overview: Git status, Agent/blocked state, Diffs & ports (--all, --no-ports, --json)
  search-sessions     Full-text search across saved Agent session transcripts (--all, --role, --regex, --since, --json)
  scripts             List project shortcut commands from .dodo/config.jsonc, package.json & Makefile
  run-script <name>   Run a named project script (-w, --restart, --popup, --in-pane, --wait)
  dump-layout         Export workspace layout as declarative JSON (-w)
  apply <file|->      Apply a declarative layout JSON (-w, --new-workspace)
  batch [file]        Execute batch JSONL control RPCs over one connection (--stop-on-error)
  hook <cmd>          Bridge external CLI agents (emit|config|install|uninstall|status)
  inbox <cmd>         Shared multi-harness mailbox (list|send|ack|watch|clear|path)

Target Formats (-t):
  "" / active / .     Active pane (or $DODO_PANE_REF / $DODO_PANE_UID inside a Dodo terminal/agent)
  w1:t1:p2            Canonical scoped pane ref (also w1:t1 for tab, w1 for workspace)
  pn_<hex>            Opaque persistent pane UID (also tb_<hex>, ws_<hex>)
  last|next|prev      Previous focused pane or next/prev visible pane
  left|right|up|down  Neighbor pane in direction
  term|agent|diff|files  Matching pane kind (active tab -> hidden -> other tabs -> other workspaces)
  ws:pane             Workspace (wN, ws_<hex>, title, or branch) + pane (pN, tN:pN, kind, or title)
  agent:X / title:X / cwd:X / state:busy|idle|perm|hidden / uid:X / ref:X  Predicate selectors

Examples:
  dodo mux start .
  dodo mux new-workspace --worktree fix-auth --wait-setup
  dodo mux scripts && dodo mux run-script test --wait
  dodo mux new-tab --agent pi
  dodo mux split -x --agent codex
  dodo mux split -v -k terminal -c ./internal --title tests
  dodo mux send -t w1:t1:p2 "go test ./..." Enter --wait-idle --capture
  dodo mux exec --in-pane -t tests "pwd"
  dodo mux capture -t tests --last-cmd -J --json
  dodo mux events --json
  dodo mux permissions --json && dodo mux approve --allow
  dodo mux dump-layout > layout.json && dodo mux apply --new-workspace layout.json
`)
}

func muxCmdStart(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux start", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	noSession := fs.Bool("no-session", false, "start without restoring workspace session")
	restoreSession := fs.Bool("restore-session", false, "automatically restore the saved workbench snapshot on startup")
	var uiFlag string
	fs.StringVar(&uiFlag, "ui", "", "interactive UI version: v2 (default; env fallback DODO_UI)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	uiSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "ui" {
			uiSet = true
		}
	})
	_, uiErr := ResolveUIVersion(uiFlag, uiSet, env.getenv)
	if uiErr != nil {
		return 2, uiErr
	}
	if !daemon.Supported() {
		return 1, daemon.ErrUnsupported
	}
	dirArg := g.Dir
	if len(posArgs) > 0 {
		dirArg = posArgs[0]
	}
	targetDir, targetFile, err := daemon.ResolveTarget(dirArg)
	if err != nil {
		return 1, err
	}
	runtimeDir, err := daemon.RuntimeDir(g.ConfigPath)
	if err != nil {
		return 1, err
	}

	type startResult struct {
		DaemonID   string `json:"daemonId"`
		Root       string `json:"root"`
		SocketPath string `json:"socketPath"`
		Reused     bool   `json:"reused"`
	}
	var out startResult

	err = env.client().WithRegistryLock(runtimeDir, func() error {
		list, listErr := env.client().ListInDir(runtimeDir)
		if listErr != nil {
			return listErr
		}
		if match, ok := daemon.FindBestMatch(list, targetDir); ok && daemon.CanonicalPath(match.Root) == daemon.CanonicalPath(targetDir) {
			out = startResult{
				DaemonID:   match.ID,
				Root:       match.Root,
				SocketPath: match.SocketPath,
				Reused:     true,
			}
			return nil
		}
		id, idErr := daemon.GenerateID()
		if idErr != nil {
			return idErr
		}
		sockPath := daemon.DaemonEndpoint(runtimeDir, g.ConfigPath, id)
		metaPath := filepath.Join(runtimeDir, id+".json")
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return exeErr
		}
		spawnArgs := []string{
			"--daemon-serve",
			"--daemon-headless",
			"--daemon-no-tui",
			"--daemon-id", id,
			"--daemon-sock", sockPath,
			"--daemon-meta", metaPath,
			"--config", g.ConfigPath,
		}
		if *noSession {
			spawnArgs = append(spawnArgs, "--no-session")
		} else if *restoreSession {
			spawnArgs = append(spawnArgs, "--daemon-restore-session")
		}
		if targetFile != "" {
			spawnArgs = append(spawnArgs, targetFile)
		} else {
			spawnArgs = append(spawnArgs, targetDir)
		}
		if err := env.client().SpawnAndWait(exe, spawnArgs, 8*time.Second); err != nil {
			return err
		}
		out = startResult{
			DaemonID:   id,
			Root:       targetDir,
			SocketPath: sockPath,
			Reused:     false,
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	if out.Reused {
		repairStartupHooks(targetDir)
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, out)
	}
	verb := "Started"
	if out.Reused {
		verb = "Reusing"
	}
	fmt.Fprintf(env.Stdout, "%s Dodo daemon %s (%s)\n", verb, out.DaemonID, out.Root)
	return 0, nil
}

func muxCmdAttach(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux attach", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var structured bool
	var clientModeFlag string
	var uiFlag string
	fs.BoolVar(&structured, "structured", false, "attach using the independent RPC workbench client")
	fs.StringVar(&clientModeFlag, "client-mode", "", "interactive client UI mode: legacy or structured")
	fs.StringVar(&uiFlag, "ui", "", "interactive UI version: v2 (default; env fallback DODO_UI)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	clientModeSet := false
	uiSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "client-mode":
			clientModeSet = true
		case "ui":
			uiSet = true
		}
	})
	if clientModeSet {
		resolved, modeErr := ResolveClientMode(clientModeFlag, true, env.getenv)
		if modeErr != nil {
			return 2, modeErr
		}
		if structured && resolved == ClientModeLegacy {
			return 2, errors.New("--structured cannot be combined with --client-mode=legacy")
		}
	}
	uiVersion, uiErr := ResolveUIVersion(uiFlag, uiSet, env.getenv)
	if uiErr != nil {
		return 2, uiErr
	}
	if err := checkInteractiveLaunchWithGetenv(env.getenv); err != nil {
		return 1, err
	}
	if len(posArgs) > 0 && g.Dir == "" {
		g.Dir = posArgs[0]
	}
	if strings.TrimSpace(g.ConfigPath) != "" {
		if abs, absErr := filepath.Abs(g.ConfigPath); absErr == nil {
			g.ConfigPath = abs
		}
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	targetDir := rd.Root
	if targetDir == "" {
		targetDir, _, _ = daemon.ResolveTarget(g.Dir)
	}
	clientMode := ClientModeStructured
	if !structured {
		var cfgClientMode string
		if !clientModeSet && strings.TrimSpace(env.getenv("DODO_CLIENT_MODE")) == "" {
			wsRoot := targetDir
			if g.Remote != "" {
				wsRoot = ""
			}
			var cfgErr error
			cfgClientMode, cfgErr = resolveConfiguredClientMode(g.ConfigPath, wsRoot)
			if cfgErr != nil {
				return 2, cfgErr
			}
		}
		var modeErr error
		clientMode, modeErr = ResolveClientModeWithConfig(clientModeFlag, clientModeSet, env.getenv, cfgClientMode)
		if modeErr != nil {
			return 2, modeErr
		}
	}
	hooks := env.runtimeHooks()
	if hooks.AttachMux == nil {
		return 1, errors.New("interactive attach runtime is not available")
	}
	return hooks.AttachMux(AttachMuxRequest{
		ConfigPath: g.ConfigPath,
		SocketPath: rd.SocketPath,
		TargetDir:  targetDir,
		Remote:     g.Remote,
		Structured: clientMode == ClientModeStructured,
		UIVersion:  uiVersion,
		Stderr:     env.Stderr,
	})
}

func muxCmdStop(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux stop", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var force, idleOnly, keepSession bool
	fs.BoolVar(&force, "f", false, "force shutdown even with active terminals/agents")
	fs.BoolVar(&force, "force", false, "force shutdown even with active terminals/agents")
	fs.BoolVar(&idleOnly, "idle", false, "only shut down if daemon has no active clients, agents, or terminals")
	fs.BoolVar(&keepSession, "keep-session", false, "preserve saved workbench session snapshot after stopping")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) > 0 && g.Dir == "" {
		g.Dir = posArgs[0]
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	stopOpts := daemon.ShutdownOptions{
		Force:       force,
		IdleOnly:    idleOnly && !force,
		KeepSession: keepSession,
		Timeout:     5 * time.Second,
	}
	var targetInfo *daemon.Info
	if runtimeDir, rerr := daemon.RuntimeDir(g.ConfigPath); rerr == nil {
		if list, lerr := env.client().ListInDir(runtimeDir); lerr == nil {
			for i := range list {
				if list[i].SocketPath == rd.SocketPath || (rd.DaemonID != "" && list[i].ID == rd.DaemonID) {
					targetInfo = &list[i]
					break
				}
			}
		}
	}
	if targetInfo == nil {
		info := daemon.Info{
			ID:         rd.DaemonID,
			SocketPath: rd.SocketPath,
			Root:       rd.Root,
		}
		if resp, perr := env.client().Ping(rd.SocketPath, 2*time.Second); perr == nil {
			if info.ID == "" {
				info.ID = resp.ID
			}
			info.PID = resp.PID
			if info.Root == "" {
				info.Root = resp.Root
			}
			info.SafeShutdown = resp.SafeShutdown
			info.IdleShutdown = resp.IdleShutdown
			info.SessionProtected = resp.SessionProtected
		}
		targetInfo = &info
	}
	if rd.Root == "" {
		rd.Root = targetInfo.Root
	}
	if rd.DaemonID == "" {
		rd.DaemonID = targetInfo.ID
	}
	if targetInfo.PID > 0 {
		err = env.client().StopWithOptions(*targetInfo, stopOpts)
	} else {
		err = env.client().ShutdownWithOptions(rd.SocketPath, stopOpts)
	}
	if err != nil {
		return 1, err
	}
	if !keepSession && !targetInfo.SessionProtected {
		env.client().ClearSessionSnapshot(g.ConfigPath, rd.Root)
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "daemonId": rd.DaemonID, "root": rd.Root})
	}
	label := rd.DaemonID
	if label == "" {
		label = rd.SocketPath
	}
	fmt.Fprintf(env.Stdout, "Stopped Dodo daemon %s\n", label)
	return 0, nil
}

func muxCmdShellInit(_ muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux shell-init", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	shell := "zsh"
	if len(posArgs) > 0 {
		shell = posArgs[0]
	}
	script, err := shellinit.Script(shell)
	if err != nil {
		return 1, err
	}
	fmt.Fprint(env.Stdout, script)
	return 0, nil
}

func muxCmdOpen(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux open", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("open requires a file path (e.g. dodo mux open main.go:42)")
	}
	pathSpec := posArgs[0]
	line := 0
	if idx := strings.LastIndexByte(pathSpec, ':'); idx > 0 {
		if n, err := strconv.Atoi(pathSpec[idx+1:]); err == nil && n > 0 {
			line = n
			pathSpec = pathSpec[:idx]
		}
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOpenResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxOpen, daemon.MuxOpenRequest{
		Target: strings.TrimSpace(g.Target),
		Path:   pathSpec,
		Line:   line,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneLbl := fmt.Sprintf("p%d", resp.PaneID)
	if resp.WorkspaceID > 0 {
		paneLbl = fmt.Sprintf("w%d:p%d", resp.WorkspaceID, resp.PaneID)
	}
	fmt.Fprintf(env.Stdout, "opened %s in %s\n", resp.Path, paneLbl)
	return 0, nil
}
