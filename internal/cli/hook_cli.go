package cli

import (
	"bufio"
	"bytes"
	"context"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func runHookCLI(args []string) (int, error) {
	return runHookCLIWithEnv(args, defaultMuxCLIEnv())
}

func runHookCLIWithEnv(args []string, env muxCLIEnv) (int, error) {
	return runHookCLIWithGlobals(muxGlobalOpts{ConfigPath: config.Path()}, args, env)
}

func runHookCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	if len(args) == 0 {
		printHookHelp(env.Stdout)
		return 0, nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "help", "-h", "--help":
		printHookHelp(env.Stdout)
		return 0, nil
	case "emit", "send", "report":
		return hookCmdEmit(globals, args[1:], env)
	case "config", "snippet", "print":
		return hookCmdConfig(args[1:], env)
	case "install":
		return hookCmdInstall(args[1:], env)
	case "uninstall", "remove":
		return hookCmdUninstall(args[1:], env)
	case "status":
		return hookCmdStatus(globals, args[1:], env)
	case "test", "verify", "check":
		return hookCmdTest(globals, args[1:], env)
	default:
		if strings.HasPrefix(sub, "-") {
			return hookCmdEmit(globals, args, env)
		}
		return 1, fmt.Errorf("unknown hook subcommand %q (run 'dodo hook help')", sub)
	}
}

func printHookHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Hook CLI — bridge external AI CLI agents into the Dodo workbench

Usage:
  dodo hook <command> [options] [args...]
  dodo mux hook <command> [options] [args...]

Commands:
  emit [flags] [payload]     Receive a hook event (from stdin JSON or flags) and forward to Dodo
  config <agent>             Print ready-to-paste hook configuration (claude|gemini|codex|cursor|agy|pi|opencode|generic)
  install <agent>            Install or repair Dodo hooks in an agent's settings (claude|gemini|codex|cursor|agy|pi|opencode)
  uninstall <agent>          Remove Dodo hooks from an agent's settings with preview & confirmation
  status                     Detect installed harnesses, hook health, and daemon reachability
  test <agent>               Verify installed hook config, binary path, and end-to-end daemon delivery

Emit Flags:
  --agent <name>             External agent ID (claude, codex, gemini, cursor, opencode, etc.)
  --event <event>            Event name (PreToolUse, PostToolUse, PermissionRequest, Stop, etc.)
  --tool <name>              Optional tool name (Bash, Edit, Write, Read, etc.)
  --message <text>           Optional status message or notification detail
  --file <path>              Optional edited file path (triggers Diff Review refresh)
  -t, --target <pane>        Target pane (defaults to $DODO_PANE_REF / $DODO_PANE_UID or active/CWD-matched terminal)
  --cwd <dir>                Working directory of the external agent
  --socket <path>            Explicit Dodo daemon Unix socket path
  --daemon <id>              Target Dodo daemon ID
  --dir <path>               Project directory to match a running Dodo daemon
  --strict                   Return non-zero error if no Dodo daemon is running (default: silent no-op)
  --json                     Emit machine-readable JSON response
  --stream                   Process stdin JSON Lines in order, one JSON response per event

Install / Uninstall / Test Flags:
  --project                  Use project-local config (e.g. .claude/settings.local.json)
  --config-file <path>       Override target settings file path
  --binary <cmd>             Command/path to invoke dodo (default: auto-resolved dodo binary)
  --dry-run                  Preview changes without modifying disk
  -y, --yes                  Skip interactive confirmation prompt during uninstall

Examples:
  dodo hook install claude
  dodo hook test claude
  dodo hook install gemini --project
  dodo hook uninstall claude
  dodo hook uninstall claude --yes
  dodo hook config codex
  dodo hook status
`)
}

func hookCmdEmit(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("hook emit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	agentName := fs.String("agent", "", "external agent id")
	eventName := fs.String("event", "", "hook event name")
	toolName := fs.String("tool", "", "tool name")
	message := fs.String("message", "", "status message")
	filePath := fs.String("file", "", "edited file path")
	sessionID := fs.String("session", "", "external session id")
	cwd := fs.String("cwd", "", "working directory")
	target := fs.String("target", g.Target, "target pane")
	targetShort := fs.String("t", "", "target pane")
	sockPath := fs.String("socket", g.SocketPath, "daemon socket path")
	daemonID := fs.String("daemon", g.DaemonID, "daemon id")
	dirFlag := fs.String("dir", g.Dir, "project directory")
	cfgPath := fs.String("config", g.ConfigPath, "dodo config path")
	stream := fs.Bool("stream", false, "process JSON Lines")
	jsonOut := fs.Bool("json", g.JSON, "json output")
	strict := fs.Bool("strict", false, "fail if no dodo daemon is running")
	forceInbox := fs.Bool("inbox", false, "always deliver this hook event to the shared inbox")
	noInbox := fs.Bool("no-inbox", false, "suppress delivering this hook event to the shared inbox")

	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}

	explicitTarget := firstString(*targetShort, *target)
	resolvedTarget := explicitTarget
	targetFromEnv := false
	if resolvedTarget == "" {
		if envTarget := firstString(os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")); envTarget != "" {
			resolvedTarget = envTarget
			targetFromEnv = true
		}
	}

	req := daemon.MuxHookRequest{
		Target:        resolvedTarget,
		TargetFromEnv: targetFromEnv,
		Agent:         strings.TrimSpace(*agentName),
		Event:         strings.TrimSpace(*eventName),
		Tool:          strings.TrimSpace(*toolName),
		Message:       strings.TrimSpace(*message),
		FilePath:      strings.TrimSpace(*filePath),
		SessionID:     strings.TrimSpace(*sessionID),
		CWD:           strings.TrimSpace(*cwd),
		FromHook:      os.Getenv("DODO_HOOK_ACTIVE") == "1",
	}
	if *forceInbox {
		v := true
		req.DeliverInbox = &v
	} else if *noInbox {
		v := false
		req.DeliverInbox = &v
	}

	opts := muxGlobalOpts{
		ConfigPath: *cfgPath,
		DaemonID:   *daemonID,
		SocketPath: *sockPath,
		Dir:        *dirFlag,
	}
	if *stream {
		if len(pos) != 0 || env.Stdin == nil {
			return 1, errors.New("--stream requires stdin JSON Lines without positional arguments")
		}
		return streamHookEvents(env, req, opts, *strict)
	}
	var rawPayload []byte
	for _, p := range pos {
		trimmed := strings.TrimSpace(p)
		if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			rawPayload = []byte(trimmed)
			break
		}
		if req.Event == "" {
			req.Event = trimmed
		} else if req.Message == "" {
			req.Message = trimmed
		}
	}
	if len(rawPayload) == 0 && env.Stdin != nil && !isTerminalReader(env.Stdin) {
		if b, readErr := io.ReadAll(io.LimitReader(env.Stdin, 512*1024)); readErr == nil {
			trimmed := strings.TrimSpace(string(b))
			if strings.HasPrefix(trimmed, "{") {
				rawPayload = []byte(trimmed)
			}
		}
	}
	return emitHookEvent(env, req, opts, rawPayload, *strict, *jsonOut)
}

// A fresh copy of the request and routing options per line prevents fields
// (especially cwd, file paths and policy decisions) leaking across events.
func streamHookEvents(env muxCLIEnv, base daemon.MuxHookRequest, opts muxGlobalOpts, strict bool) (int, error) {
	scan := bufio.NewScanner(env.Stdin)
	scan.Buffer(nil, 512*1024+1)
	stdout := env.Stdout
	var response bytes.Buffer
	env.Stdout = &response
	enc := json.NewEncoder(stdout)
	for scan.Scan() {
		raw := bytes.TrimSpace(scan.Bytes())
		response.Reset()
		if !bytes.HasPrefix(raw, []byte("{")) || !json.Valid(raw) {
			return 1, errors.New("invalid hook JSON object")
		}
		// A denial returns exit code 2 in single-event mode. Forward its
		// JSON like any other response without ending the stream.
		if _, err := emitHookEvent(env, base, opts, raw, strict, true); err != nil {
			return 1, err
		}
		if response.Len() == 0 {
			response.WriteString("{}")
		}
		if err := enc.Encode(json.RawMessage(response.Bytes())); err != nil {
			return 1, err
		}
	}
	if err := scan.Err(); err != nil {
		return 1, err
	}
	return 0, nil
}

func emitHookEvent(env muxCLIEnv, req daemon.MuxHookRequest, opts muxGlobalOpts, rawPayload []byte, strict, jsonOut bool) (int, error) {
	if len(rawPayload) > 0 {
		mergeHookPayload(&req, rawPayload)
	}
	if req.CWD == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			req.CWD = wd
		}
	}
	if req.Event == "" {
		if strict {
			return 1, errors.New("hook event is required (via --event or JSON payload)")
		}
		if strings.EqualFold(req.Agent, "agy") && !jsonOut {
			fmt.Fprintln(env.Stdout, "{}")
		}
		return 0, nil
	}

	hasExplicitTarget := (req.Target != "" && !req.TargetFromEnv) || firstString(opts.SocketPath, opts.DaemonID, opts.Dir) != ""
	hasDodoEnv := req.TargetFromEnv ||
		strings.TrimSpace(os.Getenv("DODO_DAEMON_SOCK")) != "" ||
		strings.TrimSpace(os.Getenv("DODO_DAEMON_ID")) != "" ||
		strings.TrimSpace(os.Getenv("DODO_WORKSPACE_ID")) != "" ||
		strings.TrimSpace(os.Getenv("DODO_WORKSPACE_REF")) != ""
	if !hasExplicitTarget && !hasDodoEnv {
		if !isSharedDaemonHookAgent(req.Agent) {
			if strict {
				return 1, errors.New("hook emit ignored: not running inside a Dodo pane (pass --target/--socket/--daemon/--dir or run inside Dodo)")
			}
			return 0, nil
		}
		// Shared-daemon harnesses (e.g. AGY) may run inside a Dodo pane without
		// inheriting DODO_* env vars if their backend started outside Dodo; require
		// the daemon to match a live pane actually running this agent.
		req.RequireAgentMatch = true
	}

	// Explicitly advertise whether this CLI invocation will actually output
	// `additionalContext` to the caller so the daemon never prematurely
	// acknowledges unread direct messages for non-injecting clients.
	acceptCtx := jsonOut || hookCLISupportsAdditionalContext(req.Agent)
	req.AcceptContext = &acceptCtx

	if opts.ConfigPath == "" {
		opts.ConfigPath = config.Path()
	}
	if opts.Dir == "" && opts.SocketPath == "" && opts.DaemonID == "" && os.Getenv("DODO_DAEMON_SOCK") == "" && req.CWD != "" {
		opts.Dir = req.CWD
	}

	d, err := resolveHookDaemonWithEnv(opts, req.CWD, env)
	if err != nil {
		if strict {
			return 1, err
		}
		if strings.EqualFold(req.Agent, "agy") && !jsonOut {
			fmt.Fprintln(env.Stdout, "{}")
		}
		return 0, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var resp daemon.MuxHookResponse
	if err := env.client().Control(ctx, d.SocketPath, daemon.ActionMuxHook, req, &resp); err != nil {
		if strict {
			return 1, err
		}
		if strings.EqualFold(req.Agent, "agy") && !jsonOut {
			fmt.Fprintln(env.Stdout, "{}")
		}
		return 0, nil
	}

	switch strings.ToLower(strings.TrimSpace(resp.Decision)) {
	case "deny":
		reason := strings.TrimSpace(resp.Reason)
		if reason == "" {
			reason = "blocked by dodo hook"
		}
		if strings.EqualFold(req.Agent, "claude") {
			// Claude Code parses hookSpecificOutput JSON on stdout ONLY when
			// exit code is 0 (exit code 2 ignores stdout and only reads stderr).
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "deny",
					"permissionDecisionReason": reason,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "agy") {
			// Antigravity expects exit 0 + protojson {"decision":"deny","reason":...} on stdout.
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "deny",
				"reason":   reason,
			})
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "codex") {
			// Codex hooks.json treats exit code 2 + stderr as a hard block signal,
			// and also understands {"decision":"block","reason":...} on stdout.
			if env.Stderr != nil {
				fmt.Fprintln(env.Stderr, reason)
			}
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "block",
				"reason":   reason,
			})
			return 2, nil
		}
		_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
			"decision": "deny",
			"reason":   reason,
		})
		return 2, nil
	case "ask":
		if strings.EqualFold(req.Agent, "claude") {
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "ask",
					"permissionDecisionReason": resp.Reason,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
		if strings.EqualFold(req.Agent, "agy") {
			_ = json.NewEncoder(env.Stdout).Encode(map[string]any{
				"decision": "ask",
				"reason":   resp.Reason,
			})
			return 0, nil
		}
	}

	if strings.TrimSpace(resp.AdditionalContext) != "" && !jsonOut {
		switch strings.ToLower(strings.TrimSpace(req.Agent)) {
		case "claude", "codex":
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "UserPromptSubmit",
					"additionalContext": resp.AdditionalContext,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		case "gemini":
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "BeforeAgent",
					"additionalContext": resp.AdditionalContext,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		case "agy":
			// Antigravity PreInvocation strict protojson schema uses injectSteps.
			out := map[string]any{
				"injectSteps": []any{
					map[string]any{
						"systemMessage": map[string]any{
							"systemMessage": resp.AdditionalContext,
						},
					},
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
	}

	if strings.TrimSpace(resp.Feedback) != "" && !jsonOut && strings.EqualFold(req.Agent, "claude") {
		normEv := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(req.Event), "-", "_"))
		if normEv == "posttooluse" || normEv == "post_tool_use" || normEv == "postedit" || normEv == "post_edit" {
			out := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":     "PostToolUse",
					"additionalContext": resp.Feedback,
				},
			}
			_ = json.NewEncoder(env.Stdout).Encode(out)
			return 0, nil
		}
	}

	if jsonOut {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(resp)
		return 0, nil
	}
	if strings.EqualFold(req.Agent, "agy") {
		// Antigravity hooks expect a valid JSON object on stdout.
		fmt.Fprintln(env.Stdout, "{}")
	}
	return 0, nil
}

// resolveHookDaemon finds the target Dodo daemon for a hook invocation.
// Beyond standard resolveMuxDaemon matching (DODO_DAEMON_SOCK / daemon root),
// external terminals running in a Git worktree or secondary workspace opened
// inside a live Dodo daemon fall back to matching against each daemon's open
// workspaces via ActionMuxList.
func resolveHookDaemon(opts muxGlobalOpts, cwd string) (resolvedDaemon, error) {
	return resolveHookDaemonWithEnv(opts, cwd, defaultMuxCLIEnv())
}

func resolveHookDaemonWithEnv(opts muxGlobalOpts, cwd string, env muxCLIEnv) (resolvedDaemon, error) {
	d, err := resolveMuxDaemonWithEnv(opts, env)
	if err == nil {
		return d, nil
	}
	if strings.TrimSpace(opts.SocketPath) != "" || strings.TrimSpace(opts.DaemonID) != "" {
		return d, err
	}
	targetDir := strings.TrimSpace(cwd)
	if targetDir == "" {
		targetDir = strings.TrimSpace(opts.Dir)
	}
	if targetDir == "" {
		return d, err
	}
	targetCanon := daemon.CanonicalPath(targetDir)
	if targetCanon == "" {
		return d, err
	}
	list, listErr := env.client().List(opts.ConfigPath)
	if listErr != nil || len(list) == 0 {
		return d, err
	}
	var best resolvedDaemon
	bestScore := -1
	for _, info := range list {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		var muxList daemon.MuxListResponse
		rpcErr := env.client().Control(ctx, info.SocketPath, daemon.ActionMuxList, nil, &muxList)
		cancel()
		if rpcErr != nil {
			continue
		}
		for _, ws := range muxList.Workspaces {
			wsRoot := daemon.CanonicalPath(ws.WorkRoot)
			if wsRoot == "" || !daemon.IsPathWithin(wsRoot, targetCanon) {
				continue
			}
			score := len(wsRoot)
			if wsRoot == targetCanon {
				score += 1000
			}
			if score > bestScore {
				bestScore = score
				best = resolvedDaemon{
					SocketPath: info.SocketPath,
					DaemonID:   info.ID,
					Root:       ws.WorkRoot,
				}
			}
		}
	}
	if bestScore >= 0 {
		return best, nil
	}
	return d, err
}
