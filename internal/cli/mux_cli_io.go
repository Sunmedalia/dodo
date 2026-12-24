package cli

import (
	"context"
	"dodo/internal/daemon"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func muxCmdCapture(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux capture", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var scrollback, lastLines int
	var ansiOut, rawOut, joinWrapped, lastCmd, fullDiff bool
	var sinceHash string
	var sinceSeq uint64
	fs.IntVar(&scrollback, "S", 0, "include N scrollback lines above viewport (negative values like -200 accepted)")
	fs.IntVar(&scrollback, "scrollback", 0, "include N scrollback lines above viewport")
	fs.IntVar(&lastLines, "n", 0, "return only the last N lines")
	fs.IntVar(&lastLines, "last", 0, "return only the last N lines")
	fs.BoolVar(&ansiOut, "e", false, "preserve ANSI SGR colors and attributes")
	fs.BoolVar(&ansiOut, "ansi", false, "preserve ANSI SGR colors and attributes")
	fs.BoolVar(&rawOut, "raw", false, "preserve trailing spaces and empty rows")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped physical lines")
	fs.BoolVar(&joinWrapped, "join-wrapped", false, "join soft-wrapped physical lines")
	fs.BoolVar(&lastCmd, "last-cmd", false, "capture only the last OSC 133 command output")
	fs.BoolVar(&fullDiff, "full", false, "include full unified diff hunks for diff panes")
	fs.StringVar(&sinceHash, "since-hash", "", "return empty text if screen hash is unchanged")
	fs.Uint64Var(&sinceSeq, "since-seq", 0, "return empty text if pane output sequence is unchanged")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if scrollback < 0 {
		scrollback = -scrollback
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxCaptureResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{
		Target:          effectivePaneTarget(g.Target, rd),
		ScrollbackLines: scrollback,
		LastLines:       lastLines,
		ANSI:            ansiOut,
		Raw:             rawOut,
		JoinWrapped:     joinWrapped,
		LastCommand:     lastCmd,
		Full:            fullDiff,
		SinceHash:       sinceHash,
		SinceSeq:        sinceSeq,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Text != "" {
		fmt.Fprintln(env.Stdout, resp.Text)
	}
	return 0, nil
}

func muxCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux send", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var (
		literal, paste, enter, readStdin                  bool
		delayStr, waitMatch, waitExternalState, stableStr string
		waitIdle, waitPerm, waitExit, captureAfter        bool
		joinWrapped, lastCmd                              bool
		timeoutStr                                        string
		scrollback, lastLines                             int
	)
	fs.BoolVar(&literal, "l", false, "send text literally without key-name parsing")
	fs.BoolVar(&literal, "literal", false, "send text literally without key-name parsing")
	fs.BoolVar(&paste, "paste", false, "send via bracketed paste")
	fs.BoolVar(&enter, "enter", false, "press Enter after sending")
	fs.BoolVar(&enter, "E", false, "press Enter after sending")
	fs.BoolVar(&readStdin, "stdin", false, "read text to send from stdin")
	fs.StringVar(&delayStr, "delay", "", "submit delay before Enter (e.g. 60ms)")
	fs.StringVar(&waitMatch, "wait-match", "", "wait for screen text matching regex after send")
	fs.BoolVar(&waitIdle, "wait-idle", false, "wait for shell/agent idle after send")
	fs.BoolVar(&waitPerm, "wait-permission", false, "wake immediately if agent requests permission")
	fs.StringVar(&waitExternalState, "wait-external-state", "", "wait for hooked external agent state after send (idle|completed|turn-end|ready|running|permission|error)")
	fs.StringVar(&stableStr, "stable", "", "wait for screen hash to stay unchanged for duration (e.g. 500ms)")
	fs.BoolVar(&waitExit, "wait-exit", false, "wait for terminal process to exit after send")
	fs.StringVar(&timeoutStr, "timeout", "30s", "timeout when waiting (e.g. 30s)")
	fs.BoolVar(&captureAfter, "capture", false, "capture and output screen after send/wait")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped lines during wait/capture")
	fs.BoolVar(&joinWrapped, "join-wrapped", false, "join soft-wrapped lines during wait/capture")
	fs.BoolVar(&lastCmd, "last-cmd", false, "capture only last OSC 133 command output")
	fs.IntVar(&scrollback, "S", 0, "scrollback lines when --capture is set")
	fs.IntVar(&scrollback, "scrollback", 0, "scrollback lines when --capture is set")
	fs.IntVar(&lastLines, "n", 0, "last N lines when --capture is set")
	fs.IntVar(&lastLines, "last", 0, "last N lines when --capture is set")
	sendArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if scrollback < 0 {
		scrollback = -scrollback
	}
	delay, err := parseFlexibleDuration(delayStr, 0)
	if err != nil {
		return 1, err
	}
	stableDur, err := parseFlexibleDuration(stableStr, 0)
	if err != nil {
		return 1, err
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 30*time.Second)
	if err != nil {
		return 1, err
	}

	if readStdin {
		raw, err := io.ReadAll(env.Stdin)
		if err != nil {
			return 1, err
		}
		sendArgs = append([]string{string(raw)}, sendArgs...)
		if !paste {
			literal = true
		}
	}
	if len(sendArgs) == 0 && !enter {
		return 1, errors.New("send requires text/key arguments, --stdin, or --enter")
	}

	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	rpcTimeout := timeout + 5*time.Second
	if rpcTimeout < 10*time.Second {
		rpcTimeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	var resp daemon.MuxSendResponse
	err = env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxSend, daemon.MuxSendRequest{
		Target:            effectivePaneTarget(g.Target, rd),
		Args:              sendArgs,
		Literal:           literal,
		Paste:             paste,
		Enter:             enter,
		DelayMs:           int(delay / time.Millisecond),
		WaitMatch:         waitMatch,
		WaitIdle:          waitIdle,
		WaitPermission:    waitPerm,
		WaitExternalState: waitExternalState,
		StableMs:          int(stableDur / time.Millisecond),
		WaitExit:          waitExit,
		TimeoutMs:         int(timeout / time.Millisecond),
		Capture:           captureAfter,
		ScrollbackLines:   scrollback,
		LastLines:         lastLines,
		JoinWrapped:       joinWrapped,
		LastCommand:       lastCmd,
	}, &resp)
	if err != nil {
		return handleWaitControlError(err, g.JSON, captureAfter, env)
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if captureAfter && resp.Capture != nil && resp.Capture.Text != "" {
		fmt.Fprintln(env.Stdout, resp.Capture.Text)
	}
	return 0, nil
}

func handleWaitControlError(err error, asJSON, capture bool, env muxCLIEnv) (int, error) {
	var ce *daemon.ControlError
	if errors.As(err, &ce) && ce.Code == daemon.CodeControlTimeout {
		if len(ce.Payload) > 0 {
			var wResp daemon.MuxWaitResponse
			if json.Unmarshal(ce.Payload, &wResp) == nil {
				if asJSON {
					_ = writeJSON(env.Stdout, wResp)
					return muxExitTimeout, nil
				}
				if capture && wResp.Capture != nil && wResp.Capture.Text != "" {
					fmt.Fprintln(env.Stdout, wResp.Capture.Text)
				}
			}
		}
		return muxExitTimeout, err
	}
	return 1, err
}

func muxCmdWait(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux wait", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var (
		matchRe, stableStr, stallStr, extState, intervalStr, timeoutStr string
		idle, perm, blocked, waitErr, exitCond, extReady, captureAfter  bool
		joinWrapped, lastCmd                                            bool
		scrollback, lastLines                                           int
	)
	fs.StringVar(&matchRe, "m", "", "wait until screen text matches regex")
	fs.StringVar(&matchRe, "match", "", "wait until screen text matches regex")
	fs.BoolVar(&idle, "idle", false, "wait until shell/agent is idle")
	fs.BoolVar(&perm, "permission", false, "wait until agent requests permission approval")
	fs.BoolVar(&blocked, "blocked", false, "wait until agent/terminal is blocked on approval (native, hook, or screen)")
	fs.StringVar(&stallStr, "stall", "", "return stalled (exit 11) if busy with no output/activity for duration (e.g. 120s)")
	fs.BoolVar(&waitErr, "error", false, "wait until agent reports an error or process exits non-zero")
	fs.StringVar(&extState, "external-state", "", "wait until hooked external agent reaches state (idle|completed|turn-end|ready|running|permission|error; immediate if already matched)")
	fs.BoolVar(&extReady, "external-agent-ready", false, "wait until hooked external agent is attached and ready (idle or completed)")
	fs.StringVar(&stableStr, "stable", "", "wait until screen hash is stable for duration (e.g. 500ms)")
	fs.BoolVar(&exitCond, "exit", false, "wait until terminal process exits")
	fs.StringVar(&intervalStr, "interval", "100ms", "fallback check interval (default 100ms; event-driven)")
	fs.StringVar(&timeoutStr, "timeout", "30s", "wait timeout (default 30s)")
	fs.BoolVar(&captureAfter, "capture", false, "capture and output screen when wait finishes")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped lines while matching/capturing")
	fs.BoolVar(&joinWrapped, "join-wrapped", false, "join soft-wrapped lines while matching/capturing")
	fs.BoolVar(&lastCmd, "last-cmd", false, "inspect/capture only last OSC 133 command output")
	fs.IntVar(&scrollback, "S", 0, "scrollback lines to inspect/capture")
	fs.IntVar(&scrollback, "scrollback", 0, "scrollback lines to inspect/capture")
	fs.IntVar(&lastLines, "n", 0, "last N lines to inspect/capture")
	fs.IntVar(&lastLines, "last", 0, "last N lines to inspect/capture")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if scrollback < 0 {
		scrollback = -scrollback
	}
	stableDur, err := parseFlexibleDuration(stableStr, 0)
	if err != nil {
		return 1, err
	}
	stallDur, err := parseFlexibleDuration(stallStr, 0)
	if err != nil {
		return 1, err
	}
	interval, err := parseFlexibleDuration(intervalStr, 100*time.Millisecond)
	if err != nil {
		return 1, err
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 30*time.Second)
	if err != nil {
		return 1, err
	}
	if matchRe == "" && !idle && !perm && !blocked && !waitErr && strings.TrimSpace(extState) == "" && !extReady && stableDur <= 0 && stallDur <= 0 && !exitCond {
		return 1, errors.New("wait requires at least one of --match, --idle, --permission, --blocked, --stall, --error, --external-state, --external-agent-ready, --stable, or --exit")
	}

	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
	defer cancel()

	var resp daemon.MuxWaitResponse
	err = env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxWait, daemon.MuxWaitRequest{
		Target:             effectivePaneTarget(g.Target, rd),
		Match:              matchRe,
		Idle:               idle,
		Permission:         perm,
		Blocked:            blocked,
		StallMs:            int(stallDur / time.Millisecond),
		Error:              waitErr,
		ExternalState:      strings.TrimSpace(extState),
		ExternalAgentReady: extReady,
		StableMs:           int(stableDur / time.Millisecond),
		Exit:               exitCond,
		IntervalMs:         int(interval / time.Millisecond),
		TimeoutMs:          int(timeout / time.Millisecond),
		Capture:            captureAfter,
		ScrollbackLines:    scrollback,
		LastLines:          lastLines,
		JoinWrapped:        joinWrapped,
		LastCommand:        lastCmd,
	}, &resp)
	if err != nil {
		return handleWaitControlError(err, g.JSON, captureAfter, env)
	}
	exitCode := 0
	if blocked || stallDur > 0 || waitErr {
		exitCode = muxExitCodeForState(resp.State)
	}
	if g.JSON {
		return exitCode, writeJSON(env.Stdout, resp)
	}
	if captureAfter && resp.Capture != nil && resp.Capture.Text != "" {
		fmt.Fprintln(env.Stdout, resp.Capture.Text)
	}
	return exitCode, nil
}

func muxCmdExec(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux exec", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var timeoutStr string
	var create, inPane bool
	fs.StringVar(&timeoutStr, "timeout", "60s", "command timeout (default 60s)")
	fs.BoolVar(&create, "create", false, "create a terminal pane if target does not exist (with --in-pane)")
	fs.BoolVar(&inPane, "in-pane", false, "execute inside a real terminal pane PTY (preserves shell env/cwd)")
	fs.BoolVar(&inPane, "pty", false, "execute inside a real terminal pane PTY (alias for --in-pane)")
	// Split args on explicit "--" separator so callers can pass arbitrary flags
	// to the target command while still rejecting accidental trailing mux flags
	// such as `dodo mux exec "echo hi" --json`.
	flagScanArgs := args
	var explicitAfterDash []string
	hasDashDash := false
	for i, a := range args {
		if a == "--" {
			flagScanArgs = args[:i]
			explicitAfterDash = args[i+1:]
			hasDashDash = true
			break
		}
	}
	if err := fs.Parse(flagScanArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	rawBeforeDash := fs.Args()
	var rawArgs []string
	rawArgs = append(rawArgs, rawBeforeDash...)
	if hasDashDash {
		if len(rawBeforeDash) > 0 {
			rawArgs = append(rawArgs, "--")
		}
		rawArgs = append(rawArgs, explicitAfterDash...)
	}
	if len(rawArgs) == 0 || strings.TrimSpace(rawArgs[0]) == "" {
		return 1, errors.New("exec requires a command (e.g. dodo mux exec 'git status')")
	}
	for _, tok := range rawBeforeDash {
		if len(tok) > 1 && tok[0] == '-' {
			name := strings.TrimLeft(tok, "-")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
			}
			if name == "h" || name == "help" || fs.Lookup(name) != nil {
				return 1, fmt.Errorf("flag %q must appear before the command (or use '--' before command args), e.g.: dodo mux exec %s <command>", tok, tok)
			}
		}
	}
	cmd := strings.TrimSpace(strings.Join(rawArgs, " "))
	if cmd == "" {
		return 1, errors.New("exec requires a command (e.g. dodo mux exec 'git status')")
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 60*time.Second)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	target := strings.TrimSpace(g.Target)
	if inPane && target == "" && !create {
		create = true
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
	defer cancel()

	var resp daemon.MuxExecResponse
	err = env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxExec, daemon.MuxExecRequest{
		Target:    target,
		Command:   cmd,
		TimeoutMs: int(timeout / time.Millisecond),
		Create:    create,
		InPane:    inPane,
	}, &resp)
	if err != nil {
		var ce *daemon.ControlError
		if errors.As(err, &ce) && ce.Code == daemon.CodeControlTimeout {
			return muxExitTimeout, err
		}
		return 1, err
	}
	if g.JSON {
		if err := writeJSON(env.Stdout, resp); err != nil {
			return 1, err
		}
		return resp.ExitCode, nil
	}
	if resp.Output != "" {
		fmt.Fprintln(env.Stdout, resp.Output)
	}
	return resp.ExitCode, nil
}

func muxCmdEvents(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux events", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var typesCSV, timeoutStr string
	var sinceSeq uint64
	var replay, noFollow bool
	var limit int
	fs.StringVar(&typesCSV, "types", "", "comma-separated event types filter (e.g. pane.exited,agent.permission)")
	fs.StringVar(&timeoutStr, "timeout", "", "optional stream duration before exiting with code 124 (e.g. 30s)")
	fs.Uint64Var(&sinceSeq, "since-seq", 0, "replay buffered daemon events with seq > N before streaming live events (0 replays all buffered events)")
	fs.BoolVar(&replay, "replay", false, "replay buffered daemon events from the start of the ring buffer")
	fs.BoolVar(&noFollow, "no-follow", false, "print matching buffered events and exit immediately without waiting for new events")
	fs.IntVar(&limit, "limit", 0, "stop cleanly after emitting N matching events")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if limit < 0 {
		return 1, fmt.Errorf("invalid --limit %d: must be >= 0", limit)
	}
	sinceSeqExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "since-seq" {
			sinceSeqExplicit = true
		}
	})
	var types []string
	for _, t := range strings.Split(typesCSV, ",") {
		if t = strings.TrimSpace(t); t != "" {
			types = append(types, t)
		}
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	sigCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx := sigCtx
	if strings.TrimSpace(timeoutStr) != "" {
		dur, err := parseFlexibleDuration(timeoutStr, 0)
		if err != nil {
			return 1, err
		}
		if dur > 0 {
			var tCancel context.CancelFunc
			ctx, tCancel = context.WithTimeout(sigCtx, dur)
			defer tCancel()
		}
	}
	err = env.client().Subscribe(ctx, rd.SocketPath, daemon.MuxSubscribeRequest{
		Kind:          "events",
		Target:        strings.TrimSpace(g.Target),
		Types:         types,
		Replay:        replay || sinceSeqExplicit,
		SinceSeq:      sinceSeq,
		NoFollow:      noFollow,
		Limit:         limit,
		CallerPaneUID: strings.TrimSpace(os.Getenv("DODO_PANE_UID")),
		CallerPaneRef: strings.TrimSpace(os.Getenv("DODO_PANE_REF")),
	}, func(raw json.RawMessage) error {
		if g.JSON {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		ts := time.UnixMilli(ev.TimestampMs).Format("15:04:05.000")
		var parts []string
		if ev.Seq > 0 {
			parts = append(parts, fmt.Sprintf("#%d", ev.Seq))
		}
		if ev.PaneRef != "" {
			parts = append(parts, "pane="+ev.PaneRef)
		} else {
			if ev.WorkspaceRef != "" {
				parts = append(parts, "ws="+ev.WorkspaceRef)
			} else if ev.WorkspaceID > 0 {
				parts = append(parts, fmt.Sprintf("ws=w%d", ev.WorkspaceID))
			}
			if ev.PaneID > 0 {
				parts = append(parts, fmt.Sprintf("pane=p%d", ev.PaneID))
			}
		}
		if ev.ExitCode != nil {
			parts = append(parts, fmt.Sprintf("exit=%d", *ev.ExitCode))
		}
		if ev.Detail != "" {
			parts = append(parts, ev.Detail)
		}
		_, werr := fmt.Fprintf(env.Stdout, "%s  %-22s  %s\n", ts, ev.Type, strings.Join(parts, " "))
		return werr
	})
	if err != nil {
		if (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) && sigCtx.Err() == nil {
			return muxExitTimeout, nil
		}
		return 1, err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
		return muxExitTimeout, nil
	}
	return 0, nil
}

func muxCmdFollow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux follow", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ansiOut, noSnapshot bool
	var scrollback int
	var timeoutStr string
	fs.BoolVar(&ansiOut, "e", false, "preserve ANSI colors and attributes")
	fs.BoolVar(&ansiOut, "ansi", false, "preserve ANSI colors and attributes")
	fs.BoolVar(&noSnapshot, "no-snapshot", false, "only emit new output arriving after attach")
	fs.IntVar(&scrollback, "S", 200, "scrollback lines to track for delta detection")
	fs.IntVar(&scrollback, "scrollback", 200, "scrollback lines to track for delta detection")
	fs.StringVar(&timeoutStr, "timeout", "", "optional follow duration before exiting")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	sigCtx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx := sigCtx
	if strings.TrimSpace(timeoutStr) != "" {
		dur, err := parseFlexibleDuration(timeoutStr, 0)
		if err != nil {
			return 1, err
		}
		if dur > 0 {
			var tCancel context.CancelFunc
			ctx, tCancel = context.WithTimeout(sigCtx, dur)
			defer tCancel()
		}
	}
	err = env.client().Subscribe(ctx, rd.SocketPath, daemon.MuxSubscribeRequest{
		Kind:            "follow",
		Target:          effectivePaneTarget(target, rd),
		ANSI:            ansiOut,
		ScrollbackLines: scrollback,
		IncludeSnapshot: !noSnapshot,
	}, func(raw json.RawMessage) error {
		if g.JSON {
			_, werr := fmt.Fprintf(env.Stdout, "%s\n", string(raw))
			return werr
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil {
			return nil
		}
		if ev.Text != "" {
			_, werr := fmt.Fprintln(env.Stdout, ev.Text)
			return werr
		}
		return nil
	})
	if err != nil {
		if (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) && sigCtx.Err() == nil {
			return muxExitTimeout, nil
		}
		return 1, err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
		return muxExitTimeout, nil
	}
	return 0, nil
}

func muxCmdPrompt(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux prompt", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var wait, capture, joinWrapped bool
	var timeoutStr, stallStr string
	var scrollback, lastLines int
	fs.BoolVar(&wait, "wait", false, "wait for turn completion, blocking approval (exit 10), stall (exit 11), error (exit 12), or timeout (exit 124)")
	fs.StringVar(&timeoutStr, "timeout", "10m", "wait timeout when --wait is set (default 10m)")
	fs.StringVar(&stallStr, "stall", "", "mark stalled (exit 11) if busy with no activity for duration (e.g. 120s)")
	fs.BoolVar(&capture, "capture", false, "include captured reply/screen output")
	fs.BoolVar(&joinWrapped, "J", false, "join soft-wrapped lines when capturing")
	fs.IntVar(&scrollback, "S", 0, "scrollback lines to capture")
	fs.IntVar(&lastLines, "n", 0, "last N lines to capture")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	promptText := strings.TrimSpace(strings.Join(posArgs, " "))
	if promptText == "" {
		return 1, errors.New("prompt text is required")
	}
	timeoutDur, err := parseFlexibleDuration(timeoutStr, 10*time.Minute)
	if err != nil {
		return 1, err
	}
	stallDur, err := parseFlexibleDuration(stallStr, 0)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	rpcTimeout := 15 * time.Second
	if wait {
		rpcTimeout = timeoutDur + 10*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	var resp daemon.MuxPromptResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxPrompt, daemon.MuxPromptRequest{
		Target:          effectivePaneTarget(g.Target, rd),
		Prompt:          promptText,
		Wait:            wait,
		TimeoutMs:       int(timeoutDur / time.Millisecond),
		StallMs:         int(stallDur / time.Millisecond),
		Capture:         capture,
		ScrollbackLines: scrollback,
		LastLines:       lastLines,
		JoinWrapped:     joinWrapped,
	}, &resp); err != nil {
		return 1, err
	}
	exitCode := muxExitCodeForState(resp.State)
	if g.JSON {
		return exitCode, writeJSON(env.Stdout, resp)
	}
	switch resp.State {
	case "blocked":
		src := "unknown"
		summary := ""
		if resp.BlockInfo != nil {
			if resp.BlockInfo.Source != "" {
				src = resp.BlockInfo.Source
			}
			summary = resp.BlockInfo.Summary
		}
		if summary != "" {
			fmt.Fprintf(env.Stdout, "blocked (%s) on %s: %s\n", src, resp.PaneRef, summary)
		} else {
			fmt.Fprintf(env.Stdout, "blocked (%s) on %s\n", src, resp.PaneRef)
		}
	case "stalled":
		silentMs := int64(0)
		if resp.StallInfo != nil {
			silentMs = resp.StallInfo.SilentMs
		}
		fmt.Fprintf(env.Stdout, "stalled on %s (no activity for %dms)\n", resp.PaneRef, silentMs)
	case "error":
		fmt.Fprintf(env.Stdout, "error on %s: %s\n", resp.PaneRef, resp.ErrorMessage)
	case "timeout":
		fmt.Fprintf(env.Stdout, "timeout on %s after %dms\n", resp.PaneRef, resp.ElapsedMs)
	case "sent":
		fmt.Fprintf(env.Stdout, "sent to %s\n", resp.PaneRef)
	default:
		if (capture || wait) && resp.Reply != "" {
			fmt.Fprintln(env.Stdout, resp.Reply)
		} else {
			fmt.Fprintf(env.Stdout, "%s on %s (%dms)\n", resp.State, resp.PaneRef, resp.ElapsedMs)
		}
	}
	return exitCode, nil
}
