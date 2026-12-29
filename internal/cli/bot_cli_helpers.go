package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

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
