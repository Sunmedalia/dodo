package cli

import (
	"context"
	"dodo/internal/appport"
	"dodo/internal/daemon"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"
)

func muxCmdPermissions(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux permissions", flag.ContinueOnError)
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
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	perms, err := env.appClient(rd.SocketPath).Approvals.ListPermissions(ctx, strings.TrimSpace(g.Target))
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, map[string]any{"permissions": perms})
	}
	if len(perms) == 0 {
		fmt.Fprintln(env.Stdout, "No pending permission requests.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPANE\tAGENT\tTOOL\tTITLE\tDETAIL")
	for _, p := range perms {
		paneLbl := fmt.Sprintf("p%d", p.PaneID)
		if p.WorkspaceID > 0 {
			paneLbl = fmt.Sprintf("w%d:p%d", p.WorkspaceID, p.PaneID)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, paneLbl, p.AgentName, p.ToolName, p.Title, p.Detail)
	}
	return 0, tw.Flush()
}

func muxCmdApprove(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux approve", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var permID string
	var allow, always, deny, cancelFlag bool
	fs.StringVar(&permID, "id", "", "specific permission ID (defaults to oldest pending)")
	fs.BoolVar(&allow, "allow", false, "allow once")
	fs.BoolVar(&always, "always", false, "allow always (when permitted)")
	fs.BoolVar(&deny, "deny", false, "reject permission request")
	fs.BoolVar(&deny, "reject", false, "reject permission request")
	fs.BoolVar(&cancelFlag, "cancel", false, "cancel permission request")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if permID == "" && len(posArgs) > 0 {
		permID = posArgs[0]
	}
	chosen := 0
	for _, b := range []bool{allow, always, deny, cancelFlag} {
		if b {
			chosen++
		}
	}
	if chosen > 1 {
		return 1, errors.New("approve accepts only one of --allow, --always, --deny, or --cancel")
	}
	decision := ""
	switch {
	case always:
		decision = "allow_always"
	case deny:
		decision = "reject"
	case cancelFlag:
		decision = "cancel"
	case allow:
		decision = "allow_once"
	default:
		return 1, errors.New("approve requires one of --allow, --always, --deny, or --cancel")
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	res, err := env.appClient(rd.SocketPath).Approvals.ResolvePermission(ctx, appport.ApprovalDecision{
		Target:       strings.TrimSpace(g.Target),
		PermissionID: permID,
		Decision:     decision,
	})
	if err != nil && !appport.IsCode(err, appport.CodeAlreadyResolved) {
		return 1, err
	}
	wire := daemon.MuxApproveResponse{
		OK:              res.Applied,
		WorkspaceID:     res.WorkspaceID,
		PaneID:          res.PaneID,
		PermissionID:    res.PermissionID,
		InstanceID:      res.InstanceID,
		Decision:        res.Decision,
		ResolvedBy:      res.ResolvedBy,
		AlreadyResolved: res.AlreadyResolved,
		Reason:          res.Reason,
	}
	if g.JSON {
		if err := writeJSON(env.Stdout, wire); err != nil {
			return 1, err
		}
		if wire.AlreadyResolved || !wire.OK {
			return 1, nil
		}
		return 0, nil
	}
	if wire.AlreadyResolved {
		return 1, fmt.Errorf("permission %s already resolved (%s by %s)", wire.PermissionID, wire.Decision, wire.ResolvedBy)
	}
	if !wire.OK {
		return 1, fmt.Errorf("permission %s was not applied (%s)", wire.PermissionID, wire.Reason)
	}
	paneLbl := fmt.Sprintf("p%d", wire.PaneID)
	if wire.WorkspaceID > 0 {
		paneLbl = fmt.Sprintf("w%d:p%d", wire.WorkspaceID, wire.PaneID)
	}
	fmt.Fprintf(env.Stdout, "%s %s on %s\n", wire.Decision, wire.PermissionID, paneLbl)
	return 0, nil
}

func muxCmdAgent(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux agent", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var providerID string
	var followUp bool
	fs.StringVar(&providerID, "provider", "", "provider ID (for `agent model`)")
	fs.BoolVar(&followUp, "follow", false, "queue as follow-up after current turn (for `agent queue`)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("agent requires an operation: snapshot|capabilities|sessions|rewinds|cancel|mode|model|switch|queue|clear|compact|rewind|resume")
	}
	op := strings.ToLower(strings.TrimSpace(posArgs[0]))
	val := strings.TrimSpace(strings.Join(posArgs[1:], " "))
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	target := strings.TrimSpace(g.Target)
	ac := env.appClient(rd.SocketPath).Agent

	switch op {
	case "snapshot":
		snap, err := ac.AgentSnapshot(ctx, target)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, snap)
		}
		fmt.Fprintf(env.Stdout, "agent=%s model=%s mode=%s state=%s items=%d perms=%d\n",
			snap.AgentID, snap.Model, snap.Mode, snap.State, len(snap.Items), len(snap.Permissions))
		return 0, nil
	case "capabilities", "caps":
		caps, err := ac.AgentCapabilities(ctx, target)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, caps)
		}
		fmt.Fprintf(env.Stdout, "%s (%s) resume=%v approval=%v rewind=%v compact=%v goal=%v loop=%v\n",
			caps.Name, caps.Kind, caps.SupportsResume, caps.SupportsApproval, caps.SupportsRewind, caps.SupportsCompact, caps.SupportsGoal, caps.SupportsLoop)
		return 0, nil
	case "sessions":
		sessions, err := ac.ListAgentSessions(ctx, target)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"sessions": sessions})
		}
		for _, s := range sessions {
			fmt.Fprintf(env.Stdout, "%s\t%s\t%s\t%d msgs\n", s.ID, s.Model, s.Title, s.MessageCount)
		}
		return 0, nil
	case "rewinds":
		pts, err := ac.ListRewindPoints(ctx, target)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"rewindPoints": pts})
		}
		for _, pt := range pts {
			fmt.Fprintf(env.Stdout, "%s\t%d files\t%s\n", pt.ID, pt.FilesCount, pt.Prompt)
		}
		return 0, nil
	case "cancel":
		if err := ac.CancelAgent(ctx, target); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "message": "cancelled"})
		}
		fmt.Fprintln(env.Stdout, "cancelled")
		return 0, nil
	case "mode":
		if err := ac.SetAgentMode(ctx, target, val); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "mode": val})
		}
		fmt.Fprintln(env.Stdout, val)
		return 0, nil
	case "model":
		if err := ac.SetAgentModel(ctx, target, providerID, val); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "model": val})
		}
		fmt.Fprintln(env.Stdout, val)
		return 0, nil
	case "queue":
		if err := ac.QueuePrompt(ctx, target, val, followUp); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "message": "queued"})
		}
		fmt.Fprintln(env.Stdout, "queued")
		return 0, nil
	case "clear":
		if err := ac.ClearAgent(ctx, target); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "message": "cleared"})
		}
		fmt.Fprintln(env.Stdout, "cleared")
		return 0, nil
	case "compact":
		msg, err := ac.CompactAgent(ctx, target, val)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "message": msg})
		}
		fmt.Fprintln(env.Stdout, msg)
		return 0, nil
	case "rewind":
		msg, err := ac.RewindAgent(ctx, target, val)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "message": msg})
		}
		fmt.Fprintln(env.Stdout, msg)
		return 0, nil
	case "resume":
		if err := ac.ResumeAgentSession(ctx, target, val); err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, map[string]any{"ok": true, "message": "resumed"})
		}
		fmt.Fprintln(env.Stdout, "resumed")
		return 0, nil
	}

	var resp daemon.MuxAgentResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxAgent, daemon.MuxAgentRequest{
		Target:     target,
		Op:         op,
		Value:      val,
		ProviderID: providerID,
		FollowUp:   followUp,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if resp.Message != "" {
		fmt.Fprintln(env.Stdout, resp.Message)
	} else if resp.Mode != "" {
		fmt.Fprintln(env.Stdout, resp.Mode)
	} else if resp.Model != "" {
		fmt.Fprintln(env.Stdout, resp.Model)
	} else if resp.AgentID != "" {
		fmt.Fprintln(env.Stdout, resp.AgentID)
	}
	return 0, nil
}

func muxCmdScripts(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux scripts", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var noDiscover bool
	fs.StringVar(&ws, "w", "", "target workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "target workspace (e.g. w1 or title)")
	fs.BoolVar(&noDiscover, "no-discover", false, "show only scripts explicitly declared in config")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	inc := !noDiscover
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxScriptsResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxScripts, daemon.MuxScriptsRequest{
		Workspace:         ws,
		IncludeDiscovered: &inc,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if len(resp.Scripts) == 0 {
		fmt.Fprintf(env.Stdout, "No project scripts found in %s (%s).\n", resp.WorkspaceRef, resp.WorkspaceRoot)
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tMODE\tSOURCE\tTRUSTED\tCOMMAND")
	for _, sc := range resp.Scripts {
		tr := "yes"
		if !sc.Trusted {
			tr = "no"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", sc.Name, sc.Mode, sc.Source, tr, sc.Cmd)
	}
	return 0, tw.Flush()
}

func muxCmdRunScript(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux run-script", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, timeoutStr string
	var restart, popup, inPane, wait, noDiscover, allowUntrusted bool
	fs.StringVar(&ws, "w", "", "target workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "target workspace (e.g. w1 or title)")
	fs.BoolVar(&restart, "restart", false, "restart an already-running service script pane")
	fs.BoolVar(&popup, "popup", false, "run script in a floating popup terminal")
	fs.BoolVar(&inPane, "in-pane", false, "run inside a managed terminal pane (even with --wait)")
	fs.BoolVar(&wait, "wait", false, "wait for script completion and print output/exit code")
	fs.StringVar(&timeoutStr, "timeout", "", "timeout duration when --wait is set (e.g. 5m)")
	fs.BoolVar(&noDiscover, "no-discover", false, "only resolve scripts explicitly declared in config")
	fs.BoolVar(&allowUntrusted, "allow-untrusted", false, "allow running a discovered script in an untrusted workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("script name is required (use 'dodo mux scripts' to list available scripts)")
	}
	name := strings.TrimSpace(posArgs[0])
	timeoutDur, err := parseFlexibleDuration(timeoutStr, 5*time.Minute)
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	allowDisc := !noDiscover
	rpcTimeout := 15 * time.Second
	if wait {
		rpcTimeout = timeoutDur + 10*time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	var resp daemon.MuxRunScriptResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxRunScript, daemon.MuxRunScriptRequest{
		Workspace:         ws,
		Name:              name,
		Restart:           restart,
		Popup:             popup,
		InPane:            inPane,
		Wait:              wait,
		TimeoutMs:         int(timeoutDur.Milliseconds()),
		AllowDiscovered:   &allowDisc,
		AllowUntrustedRun: allowUntrusted,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		if err := writeJSON(env.Stdout, resp); err != nil {
			return 1, err
		}
		if resp.ExitCode != nil && *resp.ExitCode != 0 {
			return *resp.ExitCode, nil
		}
		return 0, nil
	}
	if wait {
		if resp.Output != "" {
			fmt.Fprint(env.Stdout, resp.Output)
			if !strings.HasSuffix(resp.Output, "\n") {
				fmt.Fprintln(env.Stdout)
			}
		}
		if resp.ExitCode != nil && *resp.ExitCode != 0 {
			return *resp.ExitCode, nil
		}
		return 0, nil
	}
	if resp.Popup {
		fmt.Fprintf(env.Stdout, "script %s started in popup (%s)\n", resp.Script.Name, resp.WorkspaceRef)
		return 0, nil
	}
	action := "started"
	if resp.Reused {
		action = "focused/reused"
		if restart {
			action = "restarted"
		}
	}
	fmt.Fprintf(env.Stdout, "script %s %s in %s (%s)\n", resp.Script.Name, action, resp.PaneRef, resp.Script.Cmd)
	return 0, nil
}
