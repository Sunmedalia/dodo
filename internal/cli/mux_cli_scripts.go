package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"dodo/internal/daemon"
)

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
