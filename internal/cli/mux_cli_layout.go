package cli

import (
	"context"
	"dodo/internal/daemon"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"
)

func muxCmdSplit(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux split", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var horiz, vert, detach, before bool
	var axis, kind, cwd, title, cmdFlag, agent string
	fs.StringVar(&agent, "agent", "", "launch a hooked CLI agent (e.g. pi)")
	var ratio float64
	fs.BoolVar(&horiz, "x", false, "split horizontally (left/right)")
	fs.BoolVar(&horiz, "horizontal", false, "split horizontally (left/right)")
	fs.BoolVar(&vert, "v", false, "split vertically (top/bottom)")
	fs.BoolVar(&vert, "vertical", false, "split vertically (top/bottom)")
	fs.StringVar(&axis, "axis", "", "split axis: horizontal|vertical")
	fs.StringVar(&kind, "k", "terminal", "pane kind: terminal|files|diff")
	fs.StringVar(&kind, "kind", "terminal", "pane kind: terminal|files|diff")
	fs.StringVar(&cwd, "c", "", "working directory for new terminal pane")
	fs.StringVar(&cwd, "cwd", "", "working directory for new terminal pane")
	fs.StringVar(&title, "title", "", "custom pane title")
	fs.StringVar(&cmdFlag, "cmd", "", "initial command to run in the new terminal pane")
	fs.Float64Var(&ratio, "ratio", 0.50, "split ratio (0.15..0.85)")
	fs.BoolVar(&before, "b", false, "place new pane before (left/top of) target pane")
	fs.BoolVar(&before, "before", false, "place new pane before (left/top of) target pane")
	fs.BoolVar(&detach, "d", false, "do not focus the newly created pane")
	fs.BoolVar(&detach, "detach", false, "do not focus the newly created pane")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if axis == "" {
		if vert {
			axis = "vertical"
		} else if horiz {
			axis = "horizontal"
		} else {
			axis = "horizontal"
		}
	}
	posCmd := strings.TrimSpace(strings.Join(posArgs, " "))
	if strings.TrimSpace(cmdFlag) != "" && posCmd != "" {
		return 1, errors.New("split accepts either --cmd or positional command args, not both")
	}
	cmd := strings.TrimSpace(cmdFlag)
	if cmd == "" {
		cmd = posCmd
	}
	focus := !detach

	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxSplitResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Agent:  agent,
		Target: effectivePaneTarget(g.Target, rd),
		Axis:   axis,
		Kind:   kind,
		Dir:    cwd,
		Cmd:    cmd,
		Title:  title,
		Ratio:  ratio,
		Before: before,
		Focus:  &focus,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneRef := resp.Pane.Ref
	if paneRef == "" {
		paneRef = fmt.Sprintf("p%d", resp.Pane.PaneID)
	}
	fmt.Fprintf(env.Stdout, "%s\n", paneRef)
	return 0, nil
}

func muxCmdNewWorkspace(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux new-workspace", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var title, worktree, agentID, kind string
	var noSetup, waitSetup bool
	fs.StringVar(&title, "n", "", "workspace title")
	fs.StringVar(&title, "title", "", "workspace title")
	fs.StringVar(&worktree, "w", "", "create isolated Git worktree with branch slug")
	fs.StringVar(&worktree, "worktree", "", "create isolated Git worktree with branch slug")
	fs.StringVar(&agentID, "agent", "", "launch a hooked CLI agent in initial terminal (e.g. claude, codex, gemini, pi)")
	fs.StringVar(&kind, "kind", "", "initial pane kind (default: terminal)")
	fs.BoolVar(&noSetup, "no-setup", false, "skip configured worktree copyFiles and setup commands")
	fs.BoolVar(&waitSetup, "wait-setup", false, "wait for worktree setup commands to complete before returning")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if title == "" && len(posArgs) > 0 {
		title = posArgs[0]
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	timeout := 10 * time.Second
	if worktree != "" {
		timeout = 35 * time.Second
		if waitSetup {
			timeout = 6 * time.Minute
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var resp daemon.MuxNewWorkspaceResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxNewWorkspace, daemon.MuxNewWorkspaceRequest{
		Title:     title,
		Worktree:  worktree,
		AgentID:   agentID,
		Kind:      kind,
		NoSetup:   noSetup,
		WaitSetup: waitSetup,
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
	if resp.Workspace.SetupMessage != "" {
		fmt.Fprintf(env.Stdout, "workspace %s (%s) · %s\n", wsRef, resp.Workspace.Title, resp.Workspace.SetupMessage)
	} else {
		fmt.Fprintf(env.Stdout, "workspace %s (%s)\n", wsRef, resp.Workspace.Title)
	}
	return 0, nil
}

func muxCmdFocus(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux focus", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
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
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxFocus, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdZoom(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux zoom", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var on, off bool
	fs.BoolVar(&on, "on", false, "zoom pane on")
	fs.BoolVar(&off, "off", false, "unzoom workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	mode := "toggle"
	if on {
		mode = "on"
	} else if off {
		mode = "off"
	}
	target := g.Target
	if target == "" && len(posArgs) > 0 {
		target = posArgs[0]
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxZoomResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxZoom, daemon.MuxZoomRequest{
		Target: effectivePaneTarget(target, rd),
		Mode:   mode,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Zoomed {
		if resp.WorkspaceID > 0 {
			fmt.Fprintf(env.Stdout, "zoomed w%d:p%d\n", resp.WorkspaceID, resp.ZoomedPaneID)
		} else {
			fmt.Fprintf(env.Stdout, "zoomed p%d\n", resp.ZoomedPaneID)
		}
	} else {
		fmt.Fprintln(env.Stdout, "unzoomed")
	}
	return 0, nil
}

func muxCmdResize(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux resize", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var left, right, up, down, zoomToggle bool
	var dir string
	var step float64
	fs.BoolVar(&left, "L", false, "resize left")
	fs.BoolVar(&right, "R", false, "resize right")
	fs.BoolVar(&up, "U", false, "resize up")
	fs.BoolVar(&down, "D", false, "resize down")
	fs.BoolVar(&zoomToggle, "Z", false, "toggle pane zoom (tmux resize-pane -Z compatibility)")
	fs.StringVar(&dir, "direction", "", "direction: left|right|up|down")
	fs.Float64Var(&step, "step", 0.05, "ratio step (default 0.05)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if zoomToggle {
		rd, err := resolveMuxDaemonWithEnv(g, env)
		if err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var resp daemon.MuxZoomResponse
		if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxZoom, daemon.MuxZoomRequest{
			Target: effectivePaneTarget(g.Target, rd),
			Mode:   "toggle",
		}, &resp); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, resp)
		}
		return 0, nil
	}
	if dir == "" {
		switch {
		case left:
			dir = "left"
		case right:
			dir = "right"
		case up:
			dir = "up"
		case down:
			dir = "down"
		case len(posArgs) > 0:
			dir = posArgs[0]
		}
	}
	if dir == "" {
		return 1, errors.New("resize requires a direction (-L, -R, -U, -D, or left|right|up|down)")
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxResize, daemon.MuxResizeRequest{
		Target: effectivePaneTarget(g.Target, rd),
		Dir:    dir,
		Step:   step,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux layout", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, tab string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("layout requires a preset: main-left | columns | rows | grid")
	}
	preset := strings.ToLower(strings.TrimSpace(posArgs[0]))
	// Accept common tmux layout names seamlessly.
	switch preset {
	case "main-vertical":
		preset = "main-left"
	case "even-horizontal":
		preset = "columns"
	case "even-vertical":
		preset = "rows"
	case "tiled":
		preset = "grid"
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxLayout, daemon.MuxLayoutRequest{
		Workspace: ws,
		Tab:       tab,
		Preset:    preset,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdKillPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux kill-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var force bool
	fs.BoolVar(&force, "f", false, "force close busy terminal or external agent pane")
	fs.BoolVar(&force, "force", false, "force close busy terminal or external agent pane")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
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
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxKillPane, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
		Force:  force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}

func muxCmdKillWorkspace(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux kill-workspace", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var force, removeWT, noTeardown bool
	fs.BoolVar(&force, "f", false, "force close workspace with busy agents/terminals")
	fs.BoolVar(&force, "force", false, "force close workspace with busy agents/terminals")
	fs.BoolVar(&removeWT, "remove-worktree", false, "also safely remove git worktree directory after closing")
	fs.BoolVar(&noTeardown, "no-teardown", false, "skip configured worktree teardown commands")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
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
	timeout := 15 * time.Second
	if removeWT && !noTeardown {
		timeout = 75 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxKillWorkspace, daemon.MuxTargetRequest{
		Target:         target,
		Force:          force,
		RemoveWorktree: removeWT,
		NoTeardown:     noTeardown,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	}
	return 0, nil
}
