package cli

import (
	"context"
	"dodo/internal/daemon"
	group "dodo/internal/group/proto"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
)

func groupCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("send", g)
	discuss := fs.Bool("discuss", false, "ask mentioned agents to respond in order")
	anyMode := fs.Bool("any", false, "parallel single-responder race (first claim or reply wins)")
	firstMode := fs.Bool("first", false, "alias for --any")
	handoff := fs.String("handoff", "", "comma-separated peer aliases (or 'all' for group admins)")
	noReportBack := fs.Bool("no-report-back", false, "fire-and-forget dispatch without waking sender to review")
	replyTo := fs.String("reply-to", "", "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	wait := fs.Bool("wait", false, "")
	timeout := fs.Duration("timeout", 5*time.Minute, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New(`usage: dodo group send <group> [--discuss | --any | --reply-to <code|seq>] [--handoff aliases|all] [--stdin | --body-file <path>] [--wait --timeout 5m] "<msg>"`)
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	var targets []string
	if strings.TrimSpace(*handoff) != "" {
		targets = splitCSVAliases(*handoff)
	}
	grp := pos[0]
	body, err := readGroupMessageBody(pos[1:], *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	rpcTimeout := 30 * time.Second
	if *wait && *timeout > 0 {
		rpcTimeout = *timeout + 10*time.Second
	}
	var reportBack *bool
	if *noReportBack {
		f := false
		reportBack = &f
	}
	resp, err := callGroupRPCWithEnv(*opts, rpcTimeout, group.Request{
		Op:              "group.send",
		Discuss:         *discuss,
		Any:             *anyMode || *firstMode,
		Group:           grp,
		ReplyTo:         *replyTo,
		Body:            body,
		HandoffTo:       targets,
		HandoffExplicit: visited["handoff"],
		ReportBack:      reportBack,
		Wait:            *wait,
		TimeoutMs:       int(timeout.Milliseconds()),
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		code, err := printGroupJSON(env.Stdout, resp)
		if err == nil && resp.TimedOut {
			return 124, nil
		}
		if err == nil && *wait && !resp.OK {
			return 1, nil
		}
		return code, err
	}
	if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Sent %s (%d dispatch(es))\n", resp.Message.Code, len(resp.Dispatches))
	}
	if resp.LoopPaused && resp.NoticeMessage != nil {
		fmt.Fprintf(env.Stderr, "%s\n", resp.NoticeMessage.Body)
	}
	if resp.Warning != "" {
		fmt.Fprintf(env.Stderr, "Warning: %s\n", resp.Warning)
	}
	for _, m := range resp.Messages {
		fmt.Fprintf(env.Stdout, "[@%s · %s] %s\n", m.SenderAlias, m.CaptureSource, m.Body)
	}
	if *wait {
		for _, d := range resp.Dispatches {
			switch {
			case d.Status == group.DispatchSkipped:
				fmt.Fprintf(env.Stdout, "@%s passed  %s\n", d.MemberAlias, d.ErrorText)
			case d.Status == group.DispatchCancelled && (strings.HasPrefix(d.ErrorText, "answered by @") || strings.HasPrefix(d.ErrorText, "claimed by @") || strings.HasPrefix(d.ErrorText, "already handled by @")):
				fmt.Fprintf(env.Stdout, "@%s %s  %s\n", d.MemberAlias, d.Status, d.ErrorText)
			case group.IsTerminalDispatchStatus(d.Status) && d.Status != group.DispatchReplied:
				fmt.Fprintf(env.Stderr, "@%s %s  %s\n", d.MemberAlias, d.Status, d.ErrorText)
			}
		}
	}
	if resp.TimedOut {
		fmt.Fprintln(env.Stderr, "Timed out waiting for replies; pending dispatches may still run.")
		return 124, nil
	}
	if *wait && !resp.OK {
		return 1, nil
	}
	return 0, nil
}

func groupCmdReply(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("reply", g)
	grp := fs.String("group", strings.TrimSpace(os.Getenv("DODO_GROUP_ID")), "")
	dispID := fs.String("dispatch", "", "")
	handoff := fs.String("handoff", "", "")
	noReportBack := fs.Bool("no-report-back", false, "fire-and-forget handoff without waking sender to review")
	replyTo := fs.String("reply-to", "", "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	body, err := readGroupMessageBody(pos, *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	var targets []string
	if *handoff != "" {
		targets = splitCSVAliases(*handoff)
	}
	var reportBack *bool
	if *noReportBack {
		f := false
		reportBack = &f
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		HandoffTo:       targets,
		HandoffExplicit: visited["handoff"],
		ReportBack:      reportBack,
		Op:              "group.reply",
		Group:           *grp,
		DispatchID:      *dispID,
		ReplyTo:         *replyTo,
		Body:            body,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Settled && resp.Message != nil {
		if len(resp.Dispatches) > 0 {
			aliases := make([]string, 0, len(resp.Dispatches))
			for _, d := range resp.Dispatches {
				aliases = append(aliases, "@"+d.MemberAlias)
			}
			fmt.Fprintf(env.Stdout, "Replied %s (dispatched to %s)\n", resp.Message.Code, strings.Join(aliases, ", "))
		} else {
			fmt.Fprintf(env.Stdout, "Replied %s\n", resp.Message.Code)
		}
	} else {
		fmt.Fprintln(env.Stdout, "Dispatch was already settled.")
	}
	if resp.LoopPaused && resp.NoticeMessage != nil {
		fmt.Fprintf(env.Stderr, "%s\n", resp.NoticeMessage.Body)
	}
	if resp.Warning != "" {
		fmt.Fprintf(env.Stderr, "Warning: %s\n", resp.Warning)
	}
	return 0, nil
}

func groupCmdPass(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("pass", g)
	grp := fs.String("group", strings.TrimSpace(os.Getenv("DODO_GROUP_ID")), "")
	dispID := fs.String("dispatch", "", "")
	reason := fs.String("reason", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if strings.TrimSpace(*dispID) == "" {
		return 1, errors.New("usage: dodo group pass --dispatch <gdsp_...> [--group <g>] [--reason \"...\"]")
	}
	r := strings.TrimSpace(*reason)
	if r == "" && len(pos) > 0 {
		r = strings.TrimSpace(strings.Join(pos, " "))
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:         "group.pass",
		Group:      *grp,
		DispatchID: *dispID,
		Reason:     r,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Settled {
		if resp.Dispatch != nil && resp.Dispatch.ErrorText != "" {
			fmt.Fprintf(env.Stdout, "Passed (%s): %s\n", resp.Dispatch.ID, resp.Dispatch.ErrorText)
		} else if resp.Dispatch != nil {
			fmt.Fprintf(env.Stdout, "Passed (%s)\n", resp.Dispatch.ID)
		} else {
			fmt.Fprintln(env.Stdout, "Passed.")
		}
		if resp.AllPassed && resp.NoticeMessage != nil {
			fmt.Fprintln(env.Stdout, resp.NoticeMessage.Body)
		}
	} else {
		fmt.Fprintln(env.Stdout, "Dispatch was already settled.")
	}
	return 0, nil
}

func groupCmdClaim(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("claim", g)
	grp := fs.String("group", strings.TrimSpace(os.Getenv("DODO_GROUP_ID")), "")
	dispID := fs.String("dispatch", "", "")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if strings.TrimSpace(*dispID) == "" {
		return 1, errors.New("usage: dodo group claim --dispatch <gdsp_...> [--group <g>]")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:         "group.claim",
		Group:      *grp,
		DispatchID: *dispID,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Claimed {
		if len(resp.Dispatches) > 0 {
			aliases := make([]string, 0, len(resp.Dispatches))
			for _, d := range resp.Dispatches {
				aliases = append(aliases, "@"+d.MemberAlias)
			}
			fmt.Fprintf(env.Stdout, "Claimed (%s); cancelled %s\n", *dispID, strings.Join(aliases, ", "))
		} else {
			fmt.Fprintf(env.Stdout, "Claimed (%s)\n", *dispID)
		}
	} else {
		fmt.Fprintf(env.Stdout, "Not claimed: already claimed by @%s\n", resp.WinnerAlias)
	}
	return 0, nil
}

func groupCmdHistory(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("history", g)
	since := fs.Int64("since", 0, "")
	before := fs.Int64("before", 0, "")
	limit := fs.Int("limit", 50, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group history <group> [--since <seq>] [--before <seq>] [--limit 50]")
	}
	if *since < 0 || *before < 0 {
		return 1, errors.New("--since and --before must be non-negative")
	}
	if *limit < 0 {
		return 1, errors.New("--limit must be non-negative")
	}
	if *since > 0 && *before > 0 {
		return 1, errors.New("use either --since or --before, not both")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:        "group.history",
		Group:     pos[0],
		SinceSeq:  *since,
		BeforeSeq: *before,
		Limit:     *limit,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	for _, m := range resp.Messages {
		ts := m.CreatedAt.Local().Format("15:04:05")
		fmt.Fprintf(env.Stdout, "%s #%d %s [%s] %s\n", ts, m.GroupSeq, m.Code, m.SenderAlias, m.Body)
	}
	return 0, nil
}

func groupCmdSearch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("search", g)
	limit := fs.Int("limit", group.DefaultSearchLimit, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New("usage: dodo group search <group> <query> [--limit 30] [--json]")
	}
	if *limit < 0 {
		return 1, errors.New("--limit must be non-negative")
	}
	query := strings.Join(pos[1:], " ")
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:    "group.search",
		Group: pos[0],
		Query: query,
		Limit: *limit,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(env.Stdout, "No matching messages.")
		return 0, nil
	}
	for _, m := range resp.Messages {
		ts := m.CreatedAt.Local().Format("2006-01-02 15:04:05")
		fmt.Fprintf(env.Stdout, "%s #%d (round #%d) %s [%s] %s\n", ts, m.GroupSeq, m.RoundSeq, m.Code, m.SenderAlias, m.Body)
	}
	return 0, nil
}

func groupCmdExport(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("export", g)
	outPath := fs.String("out", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group export <group> [--out <file>]")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.export", Group: pos[0]}, env)
	if err != nil {
		return 1, err
	}
	if strings.TrimSpace(*outPath) != "" {
		if err := os.WriteFile(strings.TrimSpace(*outPath), []byte(resp.Markdown), 0644); err != nil {
			return 1, err
		}
		if opts.JSON {
			return printGroupJSON(env.Stdout, map[string]any{"ok": true, "path": *outPath})
		}
		fmt.Fprintf(env.Stdout, "Exported to %s\n", *outPath)
		return 0, nil
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprint(env.Stdout, resp.Markdown)
	return 0, nil
}

func groupCmdWatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("watch", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group watch <group>")
	}
	showResp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.show", Group: pos[0]}, env)
	if err != nil {
		return 1, err
	}
	targetID := ""
	if showResp.Group != nil {
		targetID = showResp.Group.ID
	}
	d, err := resolveMuxDaemonWithEnv(*opts, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	subReq := daemon.MuxSubscribeRequest{
		Types:         []string{"group.message", "group.dispatch", "group.member", "group.loop_paused", "group.updated"},
		CallerPaneUID: strings.TrimSpace(os.Getenv("DODO_PANE_UID")),
		CallerPaneRef: strings.TrimSpace(os.Getenv("DODO_PANE_REF")),
	}
	err = env.client().Subscribe(ctx, d.SocketPath, subReq, func(raw json.RawMessage) error {
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil
		}
		if targetID != "" && ev.GroupID != targetID {
			return nil
		}
		if opts.JSON {
			fmt.Fprintln(env.Stdout, string(raw))
		} else {
			fmt.Fprintf(env.Stdout, "%s  %s  @%s  %s  %s\n",
				time.UnixMilli(ev.TimestampMs).Local().Format("15:04:05"), ev.Type, ev.GroupAlias, ev.Detail, ev.Text)
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return 1, err
	}
	return 0, nil
}
