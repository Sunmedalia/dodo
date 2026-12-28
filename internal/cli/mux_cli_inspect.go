package cli

import (
	"context"
	"dodo/internal/daemon"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

func muxCmdList(g muxGlobalOpts, args []string, env muxCLIEnv, view string) (int, error) {
	fs := flag.NewFlagSet("mux "+view, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var wsFilter, kindFilter string
	var listDaemonsOnly bool
	fs.StringVar(&wsFilter, "w", "", "filter by workspace (e.g. w1, title, or branch)")
	fs.StringVar(&wsFilter, "workspace", "", "filter by workspace (e.g. w1, title, or branch)")
	fs.StringVar(&kindFilter, "kind", "", "filter by pane kind (terminal|files|diff|group|inbox|config)")
	fs.BoolVar(&listDaemonsOnly, "daemons", false, "list running daemons instead of panes")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if listDaemonsOnly {
		list, err := env.client().List(g.ConfigPath)
		if err != nil {
			return 1, err
		}
		if g.JSON {
			return 0, writeJSON(env.Stdout, list)
		}
		if len(list) == 0 {
			fmt.Fprintln(env.Stdout, "No running Dodo daemons.")
			return 0, nil
		}
		return 0, formatMuxDaemonsOutput(env.Stdout, list)
	}

	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxListResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxList, daemon.MuxListRequest{
		Workspace: wsFilter,
		Kind:      kindFilter,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, formatMuxListOutput(env.Stdout, resp, view)
}

func formatMuxDaemonsOutput(w io.Writer, list []daemon.Info) error {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPID\tSTATE\tCLIENTS\tTERMS\tAGENTS\tROOT")
	for _, info := range list {
		st := "headless"
		if info.Attached {
			st = "attached"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%d\t%s\n", info.ID, info.PID, st, info.AttachedClients, info.Terminals, info.ActiveAgents, info.Root)
	}
	return tw.Flush()
}

func formatMuxListOutput(w io.Writer, resp daemon.MuxListResponse, view string) error {
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	switch view {
	case "workspaces":
		fmt.Fprintln(tw, "REF\tUID\tTITLE\tBRANCH\tPANES\tSETUP\tACTIVE\tROOT")
		for _, ws := range resp.Workspaces {
			act := ""
			if ws.Active {
				act = "*"
			}
			branch := ws.Branch
			if branch == "" {
				branch = "-"
			}
			root := ws.WorkRoot
			if root == "" {
				root = resp.Root
			}
			wsRef := ws.Ref
			if wsRef == "" {
				wsRef = fmt.Sprintf("w%d", ws.ID)
			}
			wsUID := ws.UID
			if wsUID == "" {
				wsUID = "-"
			}
			setup := ws.SetupState
			if setup == "" {
				setup = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n", wsRef, wsUID, ws.Title, branch, len(ws.Panes), setup, act, root)
		}
		return tw.Flush()

	case "panes":
		fmt.Fprintln(tw, "PANE\tWS\tKIND\tTITLE\tSIZE\tSTATE\tPROC/AGENT\tCWD")
		for _, ws := range resp.Workspaces {
			for _, p := range ws.Panes {
				printPaneRow(tw, ws, p)
			}
		}
		return tw.Flush()

	default: // "tree"
		fmt.Fprintf(w, "Daemon %s  Root: %s  (%d workspace(s), %d pane(s))\n", resp.DaemonID, resp.Root, len(resp.Workspaces), resp.TotalPanes)
		fmt.Fprintln(tw, "PANE\tWS\tKIND\tTITLE\tSIZE\tSTATE\tPROC/AGENT\tCWD")
		for _, ws := range resp.Workspaces {
			for _, p := range ws.Panes {
				printPaneRow(tw, ws, p)
			}
		}
		return tw.Flush()
	}
}

func printPaneRow(tw *tabwriter.Writer, ws daemon.MuxWorkspaceInfo, p daemon.MuxPaneInfo) {
	idStr := p.Ref
	if idStr == "" {
		if p.WorkspaceID > 0 && p.TabID > 0 && p.PaneID > 0 {
			idStr = fmt.Sprintf("w%d:t%d:p%d", p.WorkspaceID, p.TabID, p.PaneID)
		} else {
			idStr = fmt.Sprintf("p%d", p.PaneID)
		}
	}
	if p.Focused {
		idStr += "*"
	}
	if p.Zoomed {
		idStr += "Z"
	}
	if p.Collapsed {
		idStr += "H" // hidden: alive but out of the layout
	}
	wsRef := ws.Ref
	if wsRef == "" {
		wsRef = fmt.Sprintf("w%d", ws.ID)
	}
	wsLabel := fmt.Sprintf("%s:%s", wsRef, ws.Title)
	if len(ws.Tabs) > 1 && p.TabID > 0 {
		wsLabel = fmt.Sprintf("%s:%s[t%d]", wsRef, ws.Title, p.TabID)
	}
	size := fmt.Sprintf("%dx%d", p.Width, p.Height)
	state := "-"
	proc := "-"
	switch p.Kind {
	case "terminal":
		if p.Exited {
			state = fmt.Sprintf("exited(%d)", p.ExitCode)
		} else if p.Blocked {
			if p.BlockSource != "" {
				state = fmt.Sprintf("blocked(%s)", p.BlockSource)
			} else {
				state = "blocked"
			}
		} else if p.ExternalAgent != "" && p.ExternalAgentState != "" {
			state = p.ExternalAgentState
		} else if p.DetectedAgent != nil && p.DetectedAgent.ID != "" {
			if p.DetectedAgent.Running {
				state = "running"
			} else {
				state = "idle"
			}
		} else if p.Idle != nil && *p.Idle {
			state = "idle"
		} else {
			state = "busy"
		}
		if p.AltScreen {
			state += "+alt"
		}
		if p.DetectedAgent != nil {
			proc = p.DetectedAgent.Name
		} else if p.ExternalAgent != "" {
			proc = p.ExternalAgent
		} else if p.Foreground != "" {
			proc = p.Foreground
		}
	case "agent":
		if p.AgentTurnActive {
			state = "running"
		} else if p.PendingPermissions > 0 {
			state = fmt.Sprintf("perm(%d)", p.PendingPermissions)
		} else if p.AgentState != "" {
			state = p.AgentState
		} else {
			state = "idle"
		}
		if p.AgentID != "" {
			proc = p.AgentID
		}
	}
	fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", idStr, wsLabel, p.Kind, p.Title, size, state, proc, p.CWD)
}

func muxCmdPorts(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux ports", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var allDaemons bool
	fs.StringVar(&ws, "w", "", "filter by workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "filter by workspace (e.g. w1 or title)")
	fs.BoolVar(&allDaemons, "all", false, "aggregate listening ports across all running daemons")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}

	var allPorts []daemon.MuxPortInfo
	var singleResp daemon.MuxPortsResponse

	if allDaemons {
		list, err := env.client().List(g.ConfigPath)
		if err != nil {
			return 1, err
		}
		for _, info := range list {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			var resp daemon.MuxPortsResponse
			err := env.client().Control(ctx, info.SocketPath, daemon.ActionMuxPorts, daemon.MuxPortsRequest{Workspace: ws}, &resp)
			cancel()
			if err != nil {
				continue
			}
			allPorts = append(allPorts, resp.Ports...)
		}
		singleResp = daemon.MuxPortsResponse{Ports: allPorts}
	} else {
		rd, err := resolveMuxDaemonWithEnv(g, env)
		if err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxPorts, daemon.MuxPortsRequest{Workspace: ws}, &singleResp); err != nil {
			return 1, err
		}
		allPorts = singleResp.Ports
	}

	if g.JSON {
		return 0, writeJSON(env.Stdout, singleResp)
	}
	if len(allPorts) == 0 {
		fmt.Fprintln(env.Stdout, "No listening TCP ports detected in managed terminal panes.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "PORT\tPROTO\tADDRESS\tPID\tPROCESS\tWS\tPANE\tURL")
	for _, pt := range allPorts {
		wsLbl := pt.WorkspaceRef
		if pt.WorkspaceTitle != "" {
			wsLbl += ":" + pt.WorkspaceTitle
		}
		url := pt.URL
		if url == "" {
			url = "-"
		}
		proc := pt.Process
		if proc == "" {
			proc = "-"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", pt.Port, pt.Proto, pt.Address, pt.PID, proc, wsLbl, pt.PaneRef, url)
	}
	return 0, tw.Flush()
}

func muxCmdPS(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux ps", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	var allDaemons, noPorts, noCache bool
	fs.StringVar(&ws, "w", "", "filter by workspace (e.g. w1 or title)")
	fs.StringVar(&ws, "workspace", "", "filter by workspace (e.g. w1 or title)")
	fs.BoolVar(&allDaemons, "all", false, "aggregate worktrees across all running daemons")
	fs.BoolVar(&noPorts, "no-ports", false, "skip listening port scanning")
	fs.BoolVar(&noCache, "no-cache", false, "bypass 2s overview cache")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}

	incPorts := !noPorts
	var workspaces []daemon.MuxWorkspacePSInfo
	var singleResp daemon.MuxPSResponse

	if allDaemons {
		list, err := env.client().List(g.ConfigPath)
		if err != nil {
			return 1, err
		}
		for _, info := range list {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			var resp daemon.MuxPSResponse
			err := env.client().Control(ctx, info.SocketPath, daemon.ActionMuxPS, daemon.MuxPSRequest{
				Workspace:    ws,
				IncludePorts: &incPorts,
				NoCache:      noCache,
			}, &resp)
			cancel()
			if err != nil {
				continue
			}
			workspaces = append(workspaces, resp.Workspaces...)
		}
		singleResp = daemon.MuxPSResponse{Workspaces: workspaces}
	} else {
		rd, err := resolveMuxDaemonWithEnv(g, env)
		if err != nil {
			return 1, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxPS, daemon.MuxPSRequest{
			Workspace:    ws,
			IncludePorts: &incPorts,
			NoCache:      noCache,
		}, &singleResp); err != nil {
			return 1, err
		}
		workspaces = singleResp.Workspaces
	}

	if g.JSON {
		return 0, writeJSON(env.Stdout, singleResp)
	}
	if len(workspaces) == 0 {
		fmt.Fprintln(env.Stdout, "No active workspaces.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	if allDaemons {
		fmt.Fprintln(tw, "DAEMON\tREF\tTITLE\tBRANCH\tGIT\tAGENT\tDIFF\tPORTS\tDETAIL")
	} else {
		fmt.Fprintln(tw, "REF\tTITLE\tBRANCH\tGIT\tAGENT\tDIFF\tPORTS\tDETAIL")
	}
	for _, w := range workspaces {
		ref := w.Ref
		if w.Active {
			ref += "*"
		}
		branch := w.Branch
		if branch == "" {
			branch = "-"
		}
		var gitParts []string
		if w.Dirty {
			gitParts = append(gitParts, fmt.Sprintf("±%d", w.DirtyFiles))
		} else {
			gitParts = append(gitParts, "clean")
		}
		if w.Ahead > 0 {
			gitParts = append(gitParts, fmt.Sprintf("↑%d", w.Ahead))
		}
		if w.Behind > 0 {
			gitParts = append(gitParts, fmt.Sprintf("↓%d", w.Behind))
		}
		if w.MergeConflicts {
			gitParts = append(gitParts, "!conflict")
		}
		gitCol := strings.Join(gitParts, " ")

		agCol := w.AgentState
		if w.AgentState == "blocked" && w.BlockSource != "" {
			agCol = fmt.Sprintf("blocked(%s)", w.BlockSource)
		} else if w.AgentState == "running" && w.RunningAgents > 0 {
			agCol = fmt.Sprintf("running(%d)", w.RunningAgents)
		}

		diffCol := "-"
		if w.PendingReviews > 0 {
			diffCol = fmt.Sprintf("Δ%d", w.PendingReviews)
		}

		portCol := "-"
		if len(w.Ports) > 0 {
			ps := make([]string, 0, len(w.Ports))
			for _, pt := range w.Ports {
				ps = append(ps, fmt.Sprintf(":%d", pt.Port))
			}
			portCol = strings.Join(ps, ",")
		}

		detail := w.BlockSummary
		if detail == "" && w.SetupState != "" && w.SetupState != "ok" {
			detail = "setup:" + w.SetupState
		}
		if detail == "" {
			detail = w.Root
		}
		if allDaemons {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", w.DaemonID, ref, w.Title, branch, gitCol, agCol, diffCol, portCol, detail)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", ref, w.Title, branch, gitCol, agCol, diffCol, portCol, detail)
		}
	}
	return 0, tw.Flush()
}
