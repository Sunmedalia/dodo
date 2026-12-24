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
	fs.StringVar(&kind, "k", "terminal", "pane kind: terminal|agent|files|diff")
	fs.StringVar(&kind, "kind", "terminal", "pane kind: terminal|agent|files|diff")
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
	fs.StringVar(&agentID, "agent", "", "agent ID for initial agent pane")
	fs.StringVar(&kind, "kind", "", "optional extra pane kind (e.g. terminal)")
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
	fs.BoolVar(&force, "f", false, "force close running agent pane")
	fs.BoolVar(&force, "force", false, "force close running agent pane")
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

func muxCmdHide(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	return muxSimpleTargetAction(g, args, env, "mux hide", daemon.ActionMuxHide)
}

func muxCmdShow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	return muxSimpleTargetAction(g, args, env, "mux show", daemon.ActionMuxShow)
}

func muxSimpleTargetAction(g muxGlobalOpts, args []string, env muxCLIEnv, name, action string) (int, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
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
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, action, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdToggle(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux toggle", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("toggle requires a pane kind (terminal|diff|files|agent)")
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxToggle, daemon.MuxToggleRequest{
		Workspace: ws,
		Kind:      posArgs[0],
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneRef := resp.PaneRef
	if paneRef == "" {
		if resp.WorkspaceID > 0 {
			paneRef = fmt.Sprintf("w%d:p%d", resp.WorkspaceID, resp.PaneID)
		} else {
			paneRef = fmt.Sprintf("p%d", resp.PaneID)
		}
	}
	fmt.Fprintf(env.Stdout, "%s %s\n", resp.Message, paneRef)
	return 0, nil
}

func muxCmdRespawnPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux respawn-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var force bool
	fs.BoolVar(&force, "f", false, "force respawn busy terminal pane")
	fs.BoolVar(&force, "force", false, "force respawn busy terminal pane")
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxRespawnPane, daemon.MuxTargetRequest{
		Target: effectivePaneTarget(target, rd),
		Force:  force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdSwapPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux swap-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var src string
	fs.StringVar(&src, "s", "", "source pane (defaults to active pane)")
	fs.StringVar(&src, "source", "", "source pane (defaults to active pane)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	dst := g.Target
	if len(posArgs) >= 2 && src == "" && dst == "" {
		src, dst = posArgs[0], posArgs[1]
	} else if len(posArgs) >= 1 && dst == "" {
		dst = posArgs[0]
	}
	if strings.TrimSpace(dst) == "" {
		return 1, errors.New("swap-pane requires a target pane (e.g. dodo mux swap-pane w1:t1:p2 or swap-pane w1:t1:p1 w1:t1:p2)")
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxSwapPane, daemon.MuxSwapPaneRequest{
		Source: effectivePaneTarget(src, rd),
		Target: dst,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdBalanceLayout(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux balance", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxBalanceLayout, daemon.MuxTargetRequest{Target: g.Target}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	wsRef := resp.WorkspaceRef
	if wsRef == "" {
		wsRef = fmt.Sprintf("w%d", resp.WorkspaceID)
	}
	fmt.Fprintf(env.Stdout, "balanced layout in workspace %s\n", wsRef)
	return 0, nil
}

func muxCmdBreakPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux break-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var title string
	fs.StringVar(&title, "title", "", "optional new tab title")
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxBreakPaneResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxBreakPane, daemon.MuxBreakPaneRequest{
		Target: effectivePaneTarget(target, rd),
		Title:  title,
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
	tabRef := resp.Tab.Ref
	if tabRef == "" {
		tabRef = fmt.Sprintf("t%d", resp.Tab.ID)
	}
	fmt.Fprintf(env.Stdout, "broke pane %s into tab %s (%s)\n", paneRef, tabRef, resp.Tab.Title)
	return 0, nil
}

func muxCmdJoinPane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux join-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var src, axis string
	var ratio float64
	var before bool
	fs.StringVar(&src, "s", "", "source pane target")
	fs.StringVar(&src, "source", "", "source pane target")
	fs.StringVar(&axis, "axis", "horizontal", "split axis (horizontal|vertical)")
	fs.Float64Var(&ratio, "ratio", 0.5, "split ratio (0.15..0.85)")
	fs.BoolVar(&before, "before", false, "insert before destination pane")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	dst := g.Target
	if src == "" && len(posArgs) > 0 {
		src = posArgs[0]
	}
	if dst == "" && len(posArgs) > 1 {
		dst = posArgs[1]
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxJoinPane, daemon.MuxJoinPaneRequest{
		Source: src,
		Target: dst,
		Axis:   axis,
		Ratio:  ratio,
		Before: before,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	paneRef := resp.PaneRef
	if paneRef == "" {
		if resp.WorkspaceID > 0 {
			paneRef = fmt.Sprintf("w%d:p%d", resp.WorkspaceID, resp.PaneID)
		} else {
			paneRef = fmt.Sprintf("p%d", resp.PaneID)
		}
	}
	fmt.Fprintf(env.Stdout, "joined pane %s\n", paneRef)
	return 0, nil
}

func muxCmdSyncInput(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux sync-panes", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var on, off bool
	fs.BoolVar(&on, "on", false, "enable synchronize-panes")
	fs.BoolVar(&off, "off", false, "disable synchronize-panes")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	mode := "toggle"
	if on {
		mode = "on"
	} else if off {
		mode = "off"
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxSyncInputResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxSyncInput, daemon.MuxSyncInputRequest{
		Target: g.Target,
		Mode:   mode,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	state := "off"
	if resp.SyncInput {
		state = "on"
	}
	fmt.Fprintf(env.Stdout, "synchronize-panes %s (w%d:t%d)\n", state, resp.WorkspaceID, resp.TabID)
	return 0, nil
}
