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
		botID      string
		listBots   bool
		modeFlag   string
		restartBot bool
		yes        bool
		readOnly   bool
		clearHist  bool
		showStatus bool
		cancelTurn bool
		workspace  string
		timeoutStr string
	)
	fs.StringVar(&botID, "bot", "", "target Bot ID (empty selects the default Bot)")
	fs.BoolVar(&listBots, "list", false, "list configured Bots and their session status")
	fs.StringVar(&modeFlag, "mode", "", "permission mode: bypass, confirm, or read-only")
	fs.BoolVar(&restartBot, "restart", false, "restart the target Bot session")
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

	botID = strings.TrimSpace(botID)
	var explicitMode string
	if strings.TrimSpace(modeFlag) != "" {
		switch strings.ToLower(strings.TrimSpace(modeFlag)) {
		case appport.BotPermBypass:
			explicitMode = appport.BotPermBypass
		case appport.BotPermConfirm:
			explicitMode = appport.BotPermConfirm
		case "readonly", appport.BotPermReadOnly:
			explicitMode = appport.BotPermReadOnly
		default:
			return 1, fmt.Errorf("invalid --mode %q (expected bypass, confirm, or read-only)", modeFlag)
		}
	}

	prompt := strings.TrimSpace(strings.Join(posArgs, " "))
	if !listBots && !showStatus && !cancelTurn && !clearHist && !restartBot && explicitMode == "" && prompt == "" {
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

	if listBots {
		res, err := wb.Bot.BotList(ctx)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, res)
		}
		if len(res.Bots) == 0 {
			fmt.Fprintln(env.Stdout, "No Bots configured.")
			return 0, nil
		}
		for _, b := range res.Bots {
			defMark := " "
			if b.Default || (res.DefaultBotID != "" && strings.EqualFold(b.ID, res.DefaultBotID)) {
				defMark = "*"
			}
			target := b.Kind
			if strings.EqualFold(b.Driver, "harness") && b.Harness != "" {
				target = b.Harness
			} else if b.Model != "" {
				target = b.Model
			}
			if target == "" {
				target = "(default)"
			}
			state := "ready"
			if !b.Enabled {
				state = "disabled"
			} else if b.LastError != "" {
				state = "error"
			} else if b.Busy {
				state = "busy"
			}
			mode := appport.NormalizeBotPermissionMode(b.PermissionMode)
			fmt.Fprintf(env.Stdout, "%s %-14s %-18s %-8s %-14s %-9s %-8s",
				defMark, b.ID, fallbackStr(b.Name, b.ID), fallbackStr(b.Driver, "llm"), target, mode, state)
			if b.SelfPaneRef != "" {
				fmt.Fprintf(env.Stdout, " pane=%s", b.SelfPaneRef)
			} else if b.SelfPaneUID != "" {
				fmt.Fprintf(env.Stdout, " pane=%s", b.SelfPaneUID)
			}
			if b.BackingPaneRef != "" {
				fmt.Fprintf(env.Stdout, " pty=%s", b.BackingPaneRef)
			} else if b.BackingPaneUID != "" {
				fmt.Fprintf(env.Stdout, " pty=%s", b.BackingPaneUID)
			}
			fmt.Fprintln(env.Stdout)
		}
		return 0, nil
	}

	if showStatus {
		snap, err := wb.Bot.BotSnapshot(ctx, botID)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, snap)
		}
		mode := appport.NormalizeBotPermissionMode(snap.PermissionMode)
		fmt.Fprintf(env.Stdout, "BotID:      %s\n", fallbackStr(snap.BotID, fallbackStr(botID, "default")))
		if snap.Name != "" {
			fmt.Fprintf(env.Stdout, "Name:       %s\n", snap.Name)
		}
		fmt.Fprintf(env.Stdout, "Enabled:    %v\n", snap.Enabled)
		fmt.Fprintf(env.Stdout, "Configured: %v\n", snap.Configured)
		fmt.Fprintf(env.Stdout, "Driver:     %s\n", fallbackStr(snap.Driver, "llm"))
		if strings.EqualFold(snap.Driver, "harness") {
			fmt.Fprintf(env.Stdout, "Harness:    %s\n", fallbackStr(snap.Harness, "(not configured)"))
		} else {
			fmt.Fprintf(env.Stdout, "Protocol:   %s\n", fallbackStr(snap.Kind, "openai-chat"))
		}
		fmt.Fprintf(env.Stdout, "Model:      %s\n", fallbackStr(snap.Model, "(default)"))
		fmt.Fprintf(env.Stdout, "Mode:       %s\n", mode)
		fmt.Fprintf(env.Stdout, "Busy:       %v\n", snap.Busy)
		if snap.SelfPaneRef != "" || snap.SelfPaneUID != "" {
			fmt.Fprintf(env.Stdout, "SelfPane:   %s\n", fallbackStr(snap.SelfPaneRef, snap.SelfPaneUID))
		}
		if snap.BackingPaneRef != "" || snap.BackingPaneUID != "" {
			fmt.Fprintf(env.Stdout, "BackingPTY: %s\n", fallbackStr(snap.BackingPaneRef, snap.BackingPaneUID))
		}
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
		res, err := wb.Bot.BotCancel(ctx, botID)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, res)
		}
		fmt.Fprintln(env.Stdout, "Cancelled Dodo Bot turn.")
		return 0, nil
	}

	if restartBot {
		res, err := wb.Bot.BotRestart(ctx, botID)
		if err != nil {
			return 1, err
		}
		if prompt == "" && explicitMode == "" && !clearHist {
			if g.JSON {
				return 0, writeJSON(env.Stdout, res)
			}
			fmt.Fprintln(env.Stdout, "Restarted Dodo Bot session.")
			return 0, nil
		}
	}

	if clearHist {
		res, err := wb.Bot.BotClear(ctx, botID)
		if err != nil {
			return 1, err
		}
		if prompt == "" && explicitMode == "" {
			if g.JSON {
				return 0, writeJSON(env.Stdout, res)
			}
			fmt.Fprintln(env.Stdout, "Cleared Dodo Bot conversation history.")
			return 0, nil
		}
	}

	if prompt == "" && explicitMode != "" {
		modeToSet := explicitMode
		if readOnly {
			modeToSet = appport.BotPermReadOnly
		}
		res, err := wb.Bot.BotSetMode(ctx, appport.BotSetModeRequest{
			BotID:          botID,
			PermissionMode: modeToSet,
			Persist:        true,
		})
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, res)
		}
		fmt.Fprintf(env.Stdout, "Set Bot %q permission mode to %s.\n", fallbackStr(botID, "default"), modeToSet)
		return 0, nil
	}

	permMode := ""
	switch {
	case readOnly:
		permMode = appport.BotPermReadOnly
	case explicitMode != "":
		permMode = explicitMode
	case yes:
		permMode = appport.BotPermBypass
	}

	evCh, unsub, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
		Types: []string{"bot.delta", "bot.tool", "bot.confirm", "bot.done", "bot.error", "bot.updated"},
	})
	if err != nil {
		return 1, err
	}
	defer unsub()

	sendRes, err := wb.Bot.BotSend(ctx, appport.BotSendRequest{
		BotID:          botID,
		Prompt:         prompt,
		PermissionMode: permMode,
		ReadOnly:       readOnly,
		AutoApprove:    yes,
		Workspace:      workspace,
	})
	if err != nil {
		return 1, err
	}
	targetBotID := botID
	if sendRes.Snapshot != nil && strings.TrimSpace(sendRes.Snapshot.BotID) != "" {
		targetBotID = strings.TrimSpace(sendRes.Snapshot.BotID)
	}
	matchesBot := func(evBotID string) bool {
		evID := strings.TrimSpace(evBotID)
		if evID == "" || targetBotID == "" {
			return true
		}
		return strings.EqualFold(evID, targetBotID)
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
		turnErr          string
		streamed         strings.Builder
		wroteStdout      bool
		ended            bool
		completed        bool
		resynced         bool
		handledConfirmID string
	)

	cancelActiveTurn := func() {
		cancelCtx, cCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = wb.Bot.BotCancel(cancelCtx, targetBotID)
		cCancel()
	}

	reconcileReplyText := func(full string) error {
		cur := streamed.String()
		if full == cur {
			return nil
		}
		if strings.HasPrefix(full, cur) {
			suffix := full[len(cur):]
			if suffix != "" {
				streamed.WriteString(suffix)
				if !g.JSON {
					_, _ = io.WriteString(env.Stdout, suffix)
					wroteStdout = true
				}
			}
			return nil
		}
		if g.JSON {
			streamed.Reset()
			streamed.WriteString(full)
			return nil
		}
		if !wroteStdout {
			streamed.Reset()
			streamed.WriteString(full)
			if full != "" {
				_, _ = io.WriteString(env.Stdout, full)
				wroteStdout = true
			}
			return nil
		}
		return errors.New("streamed output diverged from final bot snapshot after disconnect")
	}

	findTurnAssist := func(snap appport.BotSnapshot) (appport.BotMessage, bool) {
		for i := len(snap.Messages) - 1; i >= 0; i-- {
			m := snap.Messages[i]
			if m.Role != "assistant" {
				continue
			}
			if turnID == "" || m.ID == turnID {
				return m, true
			}
		}
		return appport.BotMessage{}, false
	}

	handleConfirm := func(confirmID, summary, detail string) (interrupted bool, exitCode int, err error) {
		if confirmID != "" && confirmID == handledConfirmID {
			return false, 0, nil
		}
		allow := yes
		if !allow {
			if g.JSON {
				fmt.Fprintln(env.Stderr, "[bot] destructive confirmation denied automatically in --json mode (pass --yes to auto-approve)")
			} else {
				if summary == "" || detail == "" {
					if snap, sErr := wb.Bot.BotSnapshot(ctx, targetBotID); sErr == nil {
						// Skip prompting if another client already resolved this confirmation.
						if snap.PendingConfirm == nil || (confirmID != "" && snap.PendingConfirm.ID != confirmID) {
							return false, 0, nil
						}
						if snap.PendingConfirm.Summary != "" {
							summary = snap.PendingConfirm.Summary
						}
						if detail == "" {
							detail = snap.PendingConfirm.Detail
						}
					}
				}
				fmt.Fprintf(env.Stderr, "\nConfirm destructive Dodo action: %s\n", summary)
				if detail != "" {
					fmt.Fprintf(env.Stderr, "  args: %s\n", detail)
				}
				fmt.Fprint(env.Stderr, "Allow? [y/N]: ")
				line, rErr := readBotConfirmLineCtx(ctx, stdinReader)
				if errors.Is(rErr, context.Canceled) || errors.Is(rErr, context.DeadlineExceeded) {
					cancelActiveTurn()
					if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
						code, fErr := finishBotCLI(g.JSON, env.Stdout, wb, targetBotID, turnID, "dodo bot timed out", streamed.String(), wroteStdout, muxExitTimeout)
						return true, code, fErr
					}
					code, fErr := finishBotCLI(g.JSON, env.Stdout, wb, targetBotID, turnID, "dodo bot cancelled", streamed.String(), wroteStdout, 130)
					return true, code, fErr
				}
				if errors.Is(rErr, io.EOF) && strings.TrimSpace(line) == "" {
					fmt.Fprintln(env.Stderr, "\n[bot] stdin EOF; denied destructive action (pass --yes to auto-approve)")
				}
				ans := strings.ToLower(strings.TrimSpace(line))
				allow = ans == "y" || ans == "yes"
			}
		}
		handledConfirmID = confirmID
		if _, cErr := wb.Bot.BotConfirm(ctx, appport.BotConfirmRequest{
			BotID:     targetBotID,
			ConfirmID: confirmID,
			Allow:     allow,
		}); cErr != nil && !g.JSON {
			fmt.Fprintf(env.Stderr, "[bot] confirmation error: %v\n", cErr)
		}
		return false, 0, nil
	}

	reconcileSnapshot := func(reason string, streamClosed bool) (interrupted bool, exitCode int, err error) {
		snapCtx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
		snap, sErr := wb.Bot.BotSnapshot(snapCtx, targetBotID)
		sCancel()
		if sErr != nil {
			turnErr = fmt.Sprintf("event stream disconnected (%s): %v", reason, sErr)
			ended = true
			return false, 0, nil
		}
		last, hasTurn := findTurnAssist(snap)
		if turnID != "" && !hasTurn {
			// Original turn was cleared or superseded by another client; never
			// confirm or cancel an unrelated active turn.
			turnErr = fmt.Sprintf("bot turn %s was cleared or superseded (%s)", turnID, reason)
			ended = true
			return false, 0, nil
		}
		if hasTurn && last.Finished {
			if recErr := reconcileReplyText(last.Text); recErr != nil {
				turnErr = recErr.Error()
			} else if snap.LastError != "" {
				turnErr = snap.LastError
			}
			completed = true
			ended = true
			return false, 0, nil
		}
		isOwnActiveTurn := (hasTurn && !last.Finished) || (turnID == "" && snap.Busy)
		if !streamClosed && !strings.HasPrefix(reason, "stream_error:") {
			// Recoverable event-buffer overflow on a live subscription: handle any
			// dropped pending confirmation belonging to our active turn, pause raw
			// delta writes until bot.done, and keep consuming events cleanly.
			resynced = true
			if isOwnActiveTurn && snap.PendingConfirm != nil {
				if inter, code, hErr := handleConfirm(snap.PendingConfirm.ID, snap.PendingConfirm.Summary, snap.PendingConfirm.Detail); inter {
					return true, code, hErr
				}
			}
			return false, 0, nil
		}
		if isOwnActiveTurn && snap.Busy {
			cancelActiveTurn()
		}
		if snap.LastError != "" {
			turnErr = snap.LastError
		} else {
			turnErr = fmt.Sprintf("event stream disconnected before bot turn completed (%s)", reason)
		}
		ended = true
		return false, 0, nil
	}

	for !ended {
		select {
		case <-ctx.Done():
			cancelActiveTurn()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
				return finishBotCLI(g.JSON, env.Stdout, wb, targetBotID, turnID, "dodo bot timed out", streamed.String(), wroteStdout, muxExitTimeout)
			}
			return finishBotCLI(g.JSON, env.Stdout, wb, targetBotID, turnID, "dodo bot cancelled", streamed.String(), wroteStdout, 130)
		case ev, ok := <-evCh:
			if !ok {
				if !completed {
					if inter, code, hErr := reconcileSnapshot("stream closed", true); inter {
						return code, hErr
					}
				}
				ended = true
				break
			}
			if ev.NeedsResync() {
				reason := strings.TrimSpace(ev.ResyncReason)
				if reason == "" {
					reason = "resync required"
				}
				if inter, code, hErr := reconcileSnapshot(reason, false); inter {
					return code, hErr
				}
				if ended || ev.Type == appport.EventTypeResyncRequired {
					break
				}
			}
			switch ev.Type {
			case "bot.delta":
				if !matchesBot(ev.BotID) || !matchesTurn(ev.Detail) {
					continue
				}
				if ev.Text != "" && !resynced {
					streamed.WriteString(ev.Text)
					if !g.JSON {
						_, _ = io.WriteString(env.Stdout, ev.Text)
						wroteStdout = true
					}
				}
			case "bot.tool":
				if !matchesBot(ev.BotID) {
					continue
				}
				if !g.JSON && ev.Detail != "" {
					fmt.Fprintf(env.Stderr, "[bot] %s\n", ev.Detail)
				}
			case "bot.confirm":
				if !matchesBot(ev.BotID) {
					continue
				}
				if turnID != "" {
					// Confirm IDs produced by bot.Session are scoped as "<turnID>:cf_<n>".
					// Reject any confirmation scoped to another turn without extra RPCs.
					if prefix, _, hasScope := strings.Cut(ev.Detail, ":cf_"); hasScope {
						if prefix != turnID {
							continue
						}
					} else {
						var (
							snap appport.BotSnapshot
							sErr error
						)
						for attempt := 0; attempt < 2; attempt++ {
							snapCtx, sCancel := context.WithTimeout(ctx, 3*time.Second)
							snap, sErr = wb.Bot.BotSnapshot(snapCtx, targetBotID)
							sCancel()
							if sErr == nil || ctx.Err() != nil || attempt == 1 {
								break
							}
							select {
							case <-time.After(200 * time.Millisecond):
							case <-ctx.Done():
								sErr = ctx.Err()
							}
						}
						if ctx.Err() != nil {
							cancelActiveTurn()
							if errors.Is(ctx.Err(), context.DeadlineExceeded) && sigCtx.Err() == nil {
								return finishBotCLI(g.JSON, env.Stdout, wb, targetBotID, turnID, "dodo bot timed out", streamed.String(), wroteStdout, muxExitTimeout)
							}
							return finishBotCLI(g.JSON, env.Stdout, wb, targetBotID, turnID, "dodo bot cancelled", streamed.String(), wroteStdout, 130)
						}
						if sErr != nil {
							turnErr = fmt.Sprintf("failed to verify confirmation ownership: %v", sErr)
							ended = true
							break
						}
						last, hasTurn := findTurnAssist(snap)
						if !hasTurn || last.Finished || snap.PendingConfirm == nil || (ev.Detail != "" && snap.PendingConfirm.ID != ev.Detail) {
							continue
						}
					}
				}
				if inter, code, hErr := handleConfirm(ev.Detail, ev.Text, ""); inter {
					return code, hErr
				}
			case "bot.done":
				if !matchesBot(ev.BotID) || !matchesTurn(ev.Detail) {
					continue
				}
				if resynced {
					snapCtx, sCancel := context.WithTimeout(context.Background(), 3*time.Second)
					snap, sErr := wb.Bot.BotSnapshot(snapCtx, targetBotID)
					sCancel()
					if sErr != nil {
						turnErr = fmt.Sprintf("failed to reconcile bot reply after stream resync: %v", sErr)
					} else if last, ok := findTurnAssist(snap); !ok || !last.Finished {
						turnErr = "failed to reconcile bot reply after stream resync: completed assistant message unavailable"
					} else if recErr := reconcileReplyText(last.Text); recErr != nil {
						turnErr = recErr.Error()
					}
				}
				completed = true
				ended = true
			case "bot.error":
				if !matchesBot(ev.BotID) || !matchesTurn(ev.Detail) {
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

	return finishBotCLI(g.JSON, env.Stdout, wb, targetBotID, turnID, turnErr, streamed.String(), wroteStdout, 1)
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

func finishBotCLI(asJSON bool, stdout io.Writer, wb appport.WorkbenchClient, botID, turnID, turnErr, streamed string, wroteStdout bool, errCode int) (int, error) {
	if asJSON {
		snapCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		snap, _ := wb.Bot.BotSnapshot(snapCtx, botID)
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
      --bot <id>      Target a configured Bot profile ID (default selects the default Bot)
      --list          List configured Bots and their status
      --mode <m>      Permission mode: bypass (default), confirm, or read-only
      --restart       Restart the target Bot session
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
  dodo bot --list
  dodo bot --bot claude-ops "create worktree fix-auth and launch codex in a terminal"
  dodo bot --mode confirm "close workspace w2"
  dodo bot --read-only "summarize git status and listening ports across workspaces"
  dodo bot --bot claude-ops --restart
  dodo bot --clear
`)
}
