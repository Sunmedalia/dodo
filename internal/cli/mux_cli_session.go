package cli

import (
	"bufio"
	"context"
	"dodo/internal/appport"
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

func muxCmdDumpLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux dump-layout", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if ws == "" && len(posArgs) > 0 {
		ws = posArgs[0]
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var spec daemon.MuxLayoutSpec
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxDumpLayout, daemon.MuxTargetRequest{
		Target: ws,
	}, &spec); err != nil {
		return 1, err
	}
	return 0, writeJSON(env.Stdout, spec)
}

func muxCmdApplyLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux apply", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var newWS, force bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.BoolVar(&newWS, "new-workspace", false, "create a new workspace instead of replacing current workspace tabs")
	fs.BoolVar(&force, "f", false, "force replace busy agents/terminals in target workspace")
	fs.BoolVar(&force, "force", false, "force replace busy agents/terminals in target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("apply requires a layout JSON file path (or '-' for stdin)")
	}
	var raw []byte
	if posArgs[0] == "-" {
		raw, err = io.ReadAll(env.Stdin)
	} else {
		raw, err = os.ReadFile(posArgs[0])
	}
	if err != nil {
		return 1, err
	}
	var spec daemon.MuxLayoutSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return 1, fmt.Errorf("invalid layout JSON: %w", err)
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	var resp daemon.MuxApplyLayoutResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxApplyLayout, daemon.MuxApplyLayoutRequest{
		Workspace:    ws,
		NewWorkspace: newWS,
		Force:        force,
		Spec:         spec,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	wsRef := resp.Workspace.Ref
	if wsRef == "" {
		wsRef = fmt.Sprintf("w%d", resp.Workspace.ID)
	}
	fmt.Fprintf(env.Stdout, "applied layout to workspace %s (%s, %d tab(s), %d pane(s))\n",
		wsRef, resp.Workspace.Title, len(resp.Workspace.Tabs), len(resp.Workspace.Panes))
	return 0, nil
}

func muxCmdBatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux batch", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var stopOnError bool
	var timeoutStr string
	fs.BoolVar(&stopOnError, "stop-on-error", false, "stop executing remaining batch items after first error")
	fs.StringVar(&timeoutStr, "timeout", "60s", "batch RPC timeout (default 60s)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	timeout, err := parseFlexibleDuration(timeoutStr, 60*time.Second)
	if err != nil {
		return 1, err
	}
	var r io.Reader = env.Stdin
	if len(posArgs) > 0 && posArgs[0] != "-" {
		f, err := os.Open(posArgs[0])
		if err != nil {
			return 1, err
		}
		defer f.Close()
		r = f
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return 1, err
	}
	items, err := parseMuxBatchItems(data)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout+5*time.Second)
	defer cancel()
	var resp daemon.MuxBatchResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxBatch, daemon.MuxBatchRequest{
		Items:       items,
		StopOnError: stopOnError,
	}, &resp); err != nil {
		return 1, err
	}
	if err := writeJSON(env.Stdout, resp); err != nil {
		return 1, err
	}
	if !resp.OK {
		return 1, nil
	}
	return 0, nil
}

func parseMuxBatchItems(data []byte) ([]daemon.MuxBatchItem, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, errors.New("batch input is empty")
	}
	// Accept either a JSON array of items or newline-delimited JSON objects (JSONL).
	if strings.HasPrefix(trimmed, "[") {
		var items []daemon.MuxBatchItem
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, fmt.Errorf("invalid batch JSON array: %w", err)
		}
		return items, nil
	}
	var items []daemon.MuxBatchItem
	sc := bufio.NewScanner(strings.NewReader(trimmed))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		var item daemon.MuxBatchItem
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("invalid batch JSONL line %d: %w", lineNo, err)
		}
		if strings.TrimSpace(item.Action) == "" {
			return nil, fmt.Errorf("batch line %d missing action", lineNo)
		}
		items = append(items, item)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func muxCmdSaveSession(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux save-session", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var outPath string
	fs.StringVar(&outPath, "out", "", "optional custom snapshot output path")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp daemon.MuxSessionSnapshotResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxSaveSession, daemon.MuxSessionSnapshotRequest{
		Path: outPath,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "saved session snapshot (%d workspace(s), %d tab(s), %d pane(s), %d hidden) -> %s\n",
		resp.Workspaces, resp.Tabs, resp.Panes, resp.HiddenPanes, resp.Path)
	return 0, nil
}

func muxCmdRestoreSession(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux restore-session", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var inPath string
	var force bool
	fs.StringVar(&inPath, "file", "", "optional custom snapshot file path")
	fs.BoolVar(&force, "force", false, "force restore even if panes are busy")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var resp daemon.MuxSessionSnapshotResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxRestoreSession, daemon.MuxSessionSnapshotRequest{
		Path:  inPath,
		Force: force,
	}, &resp); err != nil {
		var ce *daemon.ControlError
		if errors.As(err, &ce) && len(ce.Payload) > 0 {
			if json.Unmarshal(ce.Payload, &resp) == nil {
				if g.JSON {
					_ = writeJSON(env.Stdout, resp)
					return 1, nil
				}
				for _, opt := range resp.DisposalOptions {
					fmt.Fprintf(env.Stderr, "disposal option: %s\n", opt)
				}
			}
		}
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "restored session (%d workspace(s), %d tab(s), %d pane(s), %d hidden, %d agent(s) resumed)\n",
		resp.Workspaces, resp.Tabs, resp.Panes, resp.HiddenPanes, resp.Resumed)
	if resp.Report != nil {
		printMuxRestoreReport(env.Stdout, resp.Report)
	}
	for _, w := range resp.Warnings {
		fmt.Fprintf(env.Stderr, "warning: %s\n", w)
	}
	return 0, nil
}

func printMuxRestoreReport(w io.Writer, rep *daemon.MuxRestoreReport) {
	if rep == nil || w == nil {
		return
	}
	fmt.Fprintf(w, "restore report: succeeded=%d skipped=%d failed=%d needs_verify_workers=%d\n",
		rep.Succeeded, rep.Skipped, rep.Failed, rep.NeedsVerifyWorkers)
	if rep.MigratedFrom > 0 {
		fmt.Fprintf(w, "migrated from v%d (backup: %s)\n", rep.MigratedFrom, rep.MigrationBackup)
	}
	for _, it := range rep.Items {
		line := fmt.Sprintf("  [%s/%s] %s", it.Category, it.Status, it.Label)
		if it.Detail != "" {
			line += " — " + it.Detail
		}
		if it.Retryable {
			line += " (retryable)"
		}
		fmt.Fprintln(w, line)
	}
}

func printAppPortRestoreReport(w io.Writer, r *appport.RestoreReport) {
	if r == nil || w == nil {
		return
	}
	fmt.Fprintf(w, "restore report: succeeded=%d skipped=%d failed=%d needs_verify_workers=%d\n",
		r.Succeeded, r.Skipped, r.Failed, r.NeedsVerifyWorkers)
	if r.MigratedFrom > 0 {
		fmt.Fprintf(w, "migrated from schema v%d (backup: %s)\n", r.MigratedFrom, r.MigrationBackup)
	}
	for _, it := range r.Items {
		line := fmt.Sprintf("  [%s] %s %s", it.Status, it.Category, it.Label)
		if it.Detail != "" {
			line += " — " + it.Detail
		}
		if it.Retryable {
			line += " (retryable)"
		}
		fmt.Fprintln(w, line)
	}
}

func muxCmdRestoreReport(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux restore-report", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := env.appClient(rd.SocketPath).Restore.RestoreReport(ctx)
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Path != "" {
		fmt.Fprintf(env.Stdout, "snapshot: %s (auto-save paused: %v)\n", resp.Path, resp.PauseAutoSave)
	}
	if resp.SnapshotErrorKind != "" {
		fmt.Fprintf(env.Stdout, "snapshot error kind: %s\n", resp.SnapshotErrorKind)
	}
	if resp.Report != nil {
		printAppPortRestoreReport(env.Stdout, resp.Report)
	}
	for i, opt := range resp.DisposalOptions {
		fmt.Fprintf(env.Stdout, "disposal option %d: %s\n", i+1, opt)
	}
	return 0, nil
}

func muxCmdRetryRestore(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux retry-restore", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := env.appClient(rd.SocketPath).Restore.RetryFailedRestore(ctx)
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	printAppPortRestoreReport(env.Stdout, resp.Report)
	return 0, nil
}

func muxCmdSessionDispose(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux session-dispose", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var action string
	fs.StringVar(&action, "action", "", "disposal action: keep|resume_autosave|backup_and_clear")
	rest, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if strings.TrimSpace(action) == "" && len(rest) > 0 {
		action = rest[0]
	}
	if strings.TrimSpace(action) == "" {
		return 1, errors.New("mux session-dispose requires --action keep|resume_autosave|backup_and_clear")
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := env.appClient(rd.SocketPath).Restore.DisposeSession(ctx, action)
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	fmt.Fprintln(env.Stdout, resp.Message)
	return 0, nil
}

func muxCmdRestart(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux restart", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var force bool
	var uiFlag string
	fs.BoolVar(&force, "force", false, "force stop active daemon after saving session snapshot (bypasses unsaved-buffer check)")
	fs.StringVar(&uiFlag, "ui", "", "interactive UI version: v2 (default; env fallback DODO_UI)")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	uiSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "ui" {
			uiSet = true
		}
	})
	uiVersion, uiErr := ResolveUIVersion(uiFlag, uiSet, env.getenv)
	if uiErr != nil {
		return 2, uiErr
	}
	if !daemon.Supported() {
		return 1, daemon.ErrUnsupported
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	// 1. Persist full workbench snapshot before stopping old daemon (bounded timeout).
	saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
	var saveResp daemon.MuxSessionSnapshotResponse
	err = env.client().Control(saveCtx, rd.SocketPath, daemon.ActionMuxSaveSession, daemon.MuxSessionSnapshotRequest{}, &saveResp)
	saveCancel()
	if err != nil {
		return 1, fmt.Errorf("save session before restart: %w", err)
	}
	if !saveResp.OK {
		return 1, fmt.Errorf("daemon did not confirm snapshot save before restart")
	}
	// 2. Stop existing daemon cleanly (synthesizing Info when resolved via --socket/env).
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
	root := rd.Root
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
		}
		targetInfo = &info
	}
	if root == "" {
		root = targetInfo.Root
	}
	if err := env.client().StopWithOptions(*targetInfo, daemon.ShutdownOptions{
		Force:       force,
		KeepSession: true,
		Timeout:     5 * time.Second,
	}); err != nil {
		return 1, fmt.Errorf("stop existing daemon %s: %w", targetInfo.ID, err)
	}
	// 3. Spawn replacement daemon with current binary (auto-restores saved snapshot).
	startGlobals := g
	startGlobals.DaemonID = ""
	startGlobals.SocketPath = ""
	if root != "" {
		startGlobals.Dir = root
	}
	startArgs := []string{"--restore-session"}
	if uiSet {
		startArgs = append(startArgs, "--ui="+uiVersion)
	}
	return muxCmdStart(startGlobals, startArgs, env)
}

func muxCmdPopup(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux popup", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var cwd, title string
	var widthPct, heightPct int
	var toggle, closePopup, keepOpen bool
	fs.StringVar(&cwd, "cwd", "", "working directory for popup process")
	fs.StringVar(&cwd, "c", "", "working directory for popup process (shorthand)")
	fs.StringVar(&title, "title", "", "popup window title")
	fs.IntVar(&widthPct, "width", 84, "popup width percentage (25..98)")
	fs.IntVar(&heightPct, "height", 78, "popup height percentage (25..95)")
	fs.BoolVar(&toggle, "toggle", false, "toggle existing popup visibility")
	fs.BoolVar(&closePopup, "close", false, "close and destroy popup")
	fs.BoolVar(&keepOpen, "keep-open", false, "keep popup open after command exits")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	cmdStr := strings.Join(posArgs, " ")
	var closeOnExit *bool
	if keepOpen {
		v := false
		closeOnExit = &v
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp daemon.MuxPopupResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxPopup, daemon.MuxPopupRequest{
		Target:      g.Target,
		Cmd:         cmdStr,
		Dir:         cwd,
		Title:       title,
		WidthPct:    widthPct,
		HeightPct:   heightPct,
		CloseOnExit: closeOnExit,
		Toggle:      toggle,
		Close:       closePopup,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if !resp.Visible {
		fmt.Fprintf(env.Stdout, "popup closed/hidden in workspace w%d\n", resp.WorkspaceID)
	} else if resp.Pane != nil {
		ref := resp.Pane.Ref
		if ref == "" {
			ref = fmt.Sprintf("p%d", resp.Pane.PaneID)
		}
		fmt.Fprintf(env.Stdout, "popup %s open in workspace w%d (%s)\n", ref, resp.WorkspaceID, resp.Pane.Title)
	}
	return 0, nil
}
