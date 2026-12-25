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
