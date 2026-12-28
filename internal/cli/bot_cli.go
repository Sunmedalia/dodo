package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/daemon"
)

func runBotCLIWithEnv(args []string, env muxCLIEnv) (int, error) {
	env = env.normalized()
	g := muxGlobalOpts{
		ConfigPath: config.ResolveGlobalConfigPath(""),
	}
	fs := flag.NewFlagSet("dodo bot", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)

	var (
		yes        bool
		readOnly   bool
		clearHist  bool
		showStatus bool
		cancelTurn bool
		workspace  string
		timeoutStr string
	)
	fs.BoolVar(&yes, "y", false, "auto-approve destructive Dodo operations")
	fs.BoolVar(&yes, "yes", false, "auto-approve destructive Dodo operations")
	fs.BoolVar(&readOnly, "read-only", false, "restrict Bot to read-only inspection tools")
	fs.BoolVar(&clearHist, "clear", false, "clear the Bot conversation history before sending (or alone)")
	fs.BoolVar(&showStatus, "status", false, "print Bot configuration and session status")
	fs.BoolVar(&cancelTurn, "cancel", false, "cancel any currently running Bot turn")
	fs.StringVar(&workspace, "w", "", "optional workspace focus hint")
	fs.StringVar(&workspace, "workspace", "", "optional workspace focus hint")
	fs.StringVar(&timeoutStr, "timeout", "5m", "maximum duration to wait for the Bot turn")

	fs.Usage = func() {
		printBotCLIUsage(env.Stderr)
	}

	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if len(posArgs) == 1 && (posArgs[0] == "help" || posArgs[0] == "-h" || posArgs[0] == "--help") {
		printBotCLIUsage(env.Stdout)
		return 0, nil
	}

	prompt := strings.TrimSpace(strings.Join(posArgs, " "))
	if !showStatus && !cancelTurn && !clearHist && prompt == "" {
		printBotCLIUsage(env.Stderr)
		return 1, errors.New("instruction is required (e.g. dodo bot \"list all workspaces\")")
	}

	timeoutDur, err := parseFlexibleDuration(timeoutStr, 5*time.Minute)
	if err != nil {
		return 1, err
	}

	rd, err := resolveOrStartBotDaemon(g, env)
	if err != nil {
		return 1, err
	}
	wb := env.appClient(rd.SocketPath)

	sigCtx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	ctx := sigCtx
	if timeoutDur > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(sigCtx, timeoutDur)
		defer cancel()
	}

	if showStatus {
		snap, err := wb.Bot.BotSnapshot(ctx)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, snap)
		}
		fmt.Fprintf(env.Stdout, "Enabled:    %v\n", snap.Enabled)
		fmt.Fprintf(env.Stdout, "Configured: %v\n", snap.Configured)
		fmt.Fprintf(env.Stdout, "Protocol:   %s\n", fallbackStr(snap.Kind, "openai-chat"))
		fmt.Fprintf(env.Stdout, "Model:      %s\n", fallbackStr(snap.Model, "(not configured)"))
		fmt.Fprintf(env.Stdout, "Busy:       %v\n", snap.Busy)
		fmt.Fprintf(env.Stdout, "Messages:   %d\n", len(snap.Messages))
		if snap.PendingConfirm != nil {
			fmt.Fprintf(env.Stdout, "Pending:    %s (%s)\n", snap.PendingConfirm.ToolName, snap.PendingConfirm.Summary)
		}
		if snap.LastError != "" {
			fmt.Fprintf(env.Stdout, "LastError:  %s\n", snap.LastError)
		}
		return 0, nil
	}

	if cancelTurn {
		res, err := wb.Bot.BotCancel(ctx)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, res)
		}
		fmt.Fprintln(env.Stdout, "Cancelled Dodo Bot turn.")
		return 0, nil
	}

	if clearHist {
		res, err := wb.Bot.BotClear(ctx)
		if err != nil {
			return 1, err
		}
		if prompt == "" {
			if g.JSON {
				return 0, writeJSON(env.Stdout, res)
			}
			fmt.Fprintln(env.Stdout, "Cleared Dodo Bot conversation history.")
			return 0, nil
		}
	}

	evCh, unsub, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
		Types: []string{"bot.delta", "bot.tool", "bot.confirm", "bot.done", "bot.error", "bot.updated"},
	})
	if err != nil {
		return 1, err
	}
	defer unsub()

	sendRes, err := wb.Bot.BotSend(ctx, appport.BotSendRequest{
		Prompt:      prompt,
		ReadOnly:    readOnly,
		AutoApprove: yes,
		Workspace:   workspace,
	})
	if err != nil {
		return 1, err
	}
	turnID := ""
	if sendRes.Snapshot != nil && len(sendRes.Snapshot.Messages) > 0 {
		last := sendRes.Snapshot.Messages[len(sendRes.Snapshot.Messages)-1]
		if last.Role == "assistant" {
			turnID = last.ID
		}
	}
	matchesTurn := func(detail string) bool {
		if turnID == "" {
			return true
		}
		if strings.HasPrefix(detail, "bm_") {
			return detail == turnID
		}
		return true
	}

	stdinReader := bufio.NewReader(env.Stdin)
	var (
		turnErr     string
		streamed    strings.Builder
		wroteStdout bool
		ended       bool
		completed   bool
	)

	reconcileDisconnect := func(reason string) {
		snapCtx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		snap, sErr := wb.Bot.BotSnapshot(snapCtx)
		sCancel()
		if sErr != nil {
			turnErr = fmt.Sprintf("event stream disconnected (%s): %v", reason, sErr)
			return
		}
		if len(snap.Messages) > 0 {
			last := snap.Messages[len(snap.Messages)-1]
			if last.Role == "assistant" && (turnID == "" || last.ID == turnID) && last.Finished {
				if streamed.Len() == 0 && last.Text != "" {
					streamed.WriteString(last.Text)
					if !g.JSON {
						_, _ = io.WriteString(env.Stdout, last.Text)
						wroteStdout = true
					}
				}
				if snap.LastError != "" {
					turnErr = snap.LastError
				}
				completed = true
				return
			}
		}
		if snap.LastError != "" {
			turnErr = snap.LastError
			return
		}
		turnErr = fmt.Sprintf("event stream disconnected before bot turn completed (%s)", reason)
	}

	for !ended {
		select {
		case <-ctx.Done():
			cancelCtx, cCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = wb.Bot.BotCancel(cancelCtx)
			cCancel()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
				return finishBotCLI(g.JSON, env.Stdout, wb, turnID, "dodo bot timed out", streamed.String(), wroteStdout, muxExitTimeout)
			}
			return finishBotCLI(g.JSON, env.Stdout, wb, turnID, "dodo bot cancelled", streamed.String(), wroteStdout, 130)
		case ev, ok := <-evCh:
			if !ok {
				if !completed {
					reconcileDisconnect("stream closed")
				}
				ended = true
				break
			}
			if ev.NeedsResync() {
				reason := strings.TrimSpace(ev.ResyncReason)
				if reason == "" {
					reason = "resync required"
				}
				reconcileDisconnect(reason)
				if completed || turnErr != "" {
					ended = true
				}
				break
			}
			switch ev.Type {
			case "bot.delta":
				if !matchesTurn(ev.Detail) {
					continue
				}
				if ev.Text != "" {
					streamed.WriteString(ev.Text)
					if !g.JSON {
						_, _ = io.WriteString(env.Stdout, ev.Text)
						wroteStdout = true
					}
				}
			case "bot.tool":
				if !g.JSON && ev.Detail != "" {
					fmt.Fprintf(env.Stderr, "[bot] %s\n", ev.Detail)
				}
			case "bot.confirm":
				allow := yes
				if !allow {
					if g.JSON {
						fmt.Fprintln(env.Stderr, "[bot] destructive confirmation denied automatically in --json mode (pass --yes to auto-approve)")
					} else {
						summary := ev.Text
						detail := ""
						if snap, sErr := wb.Bot.BotSnapshot(ctx); sErr == nil && snap.PendingConfirm != nil {
							if snap.PendingConfirm.Summary != "" {
								summary = snap.PendingConfirm.Summary
							}
							detail = snap.PendingConfirm.Detail
						}
						fmt.Fprintf(env.Stderr, "\nConfirm destructive Dodo action: %s\n", summary)
						if detail != "" {
							fmt.Fprintf(env.Stderr, "  args: %s\n", detail)
						}
						fmt.Fprint(env.Stderr, "Allow? [y/N]: ")
						line, rErr := readBotConfirmLineCtx(ctx, stdinReader)
						if errors.Is(rErr, context.Canceled) || errors.Is(rErr, context.DeadlineExceeded) {
							cancelCtx, cCancel := context.WithTimeout(context.Background(), 2*time.Second)
							_, _ = wb.Bot.BotCancel(cancelCtx)
							cCancel()
							if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
								return finishBotCLI(g.JSON, env.Stdout, wb, turnID, "dodo bot timed out", streamed.String(), wroteStdout, muxExitTimeout)
							}
							return finishBotCLI(g.JSON, env.Stdout, wb, turnID, "dodo bot cancelled", streamed.String(), wroteStdout, 130)
						}
						if errors.Is(rErr, io.EOF) && strings.TrimSpace(line) == "" {
							fmt.Fprintln(env.Stderr, "\n[bot] stdin EOF; denied destructive action (pass --yes to auto-approve)")
						}
						ans := strings.ToLower(strings.TrimSpace(line))
						allow = ans == "y" || ans == "yes"
					}
				}
				if _, cErr := wb.Bot.BotConfirm(ctx, appport.BotConfirmRequest{
					ConfirmID: ev.Detail,
					Allow:     allow,
				}); cErr != nil && !g.JSON {
					fmt.Fprintf(env.Stderr, "[bot] confirmation error: %v\n", cErr)
				}
			case "bot.done":
				if !matchesTurn(ev.Detail) {
					continue
				}
				completed = true
				ended = true
			case "bot.error":
				if !matchesTurn(ev.Detail) {
					continue
				}
				turnErr = strings.TrimSpace(ev.Text)
				if turnErr == "" {
					turnErr = "bot turn failed"
				}
				completed = true
				ended = true
			}
		}
	}

	return finishBotCLI(g.JSON, env.Stdout, wb, turnID, turnErr, streamed.String(), wroteStdout, 1)
}

func readBotConfirmLineCtx(ctx context.Context, r *bufio.Reader) (string, error) {
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- res{line: line, err: err}
	}()
	select {
	case out := <-ch:
		return out.line, out.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func finishBotCLI(asJSON bool, stdout io.Writer, wb appport.WorkbenchClient, turnID, turnErr, streamed string, wroteStdout bool, errCode int) (int, error) {
	if asJSON {
		snapCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		snap, _ := wb.Bot.BotSnapshot(snapCtx)
		cancel()
		var lastMsg *appport.BotMessage
		if len(snap.Messages) > 0 {
			for i := len(snap.Messages) - 1; i >= 0; i-- {
				if turnID == "" || snap.Messages[i].ID == turnID {
					m := snap.Messages[i]
					lastMsg = &m
					break
				}
			}
		}
		out := map[string]any{
			"ok":          turnErr == "",
			"error":       turnErr,
			"reply":       streamed,
			"lastMessage": lastMsg,
			"snapshot":    snap,
		}
		_ = writeJSON(stdout, out)
		if turnErr != "" {
			return errCode, nil
		}
		return 0, nil
	}

	if wroteStdout && !strings.HasSuffix(streamed, "\n") {
		fmt.Fprintln(stdout)
	}
	if turnErr != "" {
		return errCode, errors.New(turnErr)
	}
	return 0, nil
}

func resolveOrStartBotDaemon(g muxGlobalOpts, env muxCLIEnv) (resolvedDaemon, error) {
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err == nil {
		return rd, nil
	}
	// If user specified an explicit remote/socket/daemon, do not auto-start a different local daemon.
	if strings.TrimSpace(g.Remote) != "" || strings.TrimSpace(g.SocketPath) != "" || strings.TrimSpace(g.DaemonID) != "" {
		return resolvedDaemon{}, err
	}
	if !daemon.Supported() {
		return resolvedDaemon{}, err
	}
	targetDir := strings.TrimSpace(g.Dir)
	if targetDir == "" {
		if cwd, cwErr := env.getwd(); cwErr == nil {
			targetDir = cwd
		}
	}
	if targetDir == "" {
		return resolvedDaemon{}, err
	}
	sock, _, _, startErr := projectSocketWithRegistry(env.client(), g.ConfigPath, targetDir, ProjectSocketOptions{
		NoTUI: true,
		Build: env.buildInfo(),
	})
	if startErr != nil {
		return resolvedDaemon{}, err
	}
	return resolvedDaemon{
		SocketPath: sock,
		Root:       targetDir,
	}, nil
}

func printBotCLIUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: dodo bot [flags] "<instruction>"

Control the Dodo workbench (workspaces, tabs, panes, external CLI agents,
orchestration runs, groups, inbox, and read-only diagnostics) using natural
language. Dodo Bot never edits project source files or runs arbitrary code.

Flags:
  -y, --yes           Auto-approve destructive Dodo operations
      --read-only     Restrict Bot to read-only inspection tools
      --clear         Clear Bot conversation history before sending (or alone)
      --status        Show Bot configuration and session status
      --cancel        Cancel any currently running Bot turn
  -w, --workspace     Optional workspace focus hint
      --timeout <d>   Maximum turn duration (default 5m)
      --dir <path>    Target project directory
      --daemon <id>   Target daemon ID
      --socket <path> Target daemon socket path
      --config <path> Configuration file path
      --json          Emit structured JSON output

Examples:
  dodo bot "list all workspaces and running external agents"
  dodo bot "create worktree fix-auth and launch codex in a terminal"
  dodo bot --read-only "summarize git status and listening ports across workspaces"
  dodo bot --yes "close workspace w2 and remove its worktree"
  dodo bot --clear
`)
}
