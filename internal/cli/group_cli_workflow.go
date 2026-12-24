package cli

import (
	group "dodo/internal/group/proto"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

func groupCmdContinue(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("continue", g)
	round := fs.String("round", "", "")
	hops := fs.Int("hops", group.DefaultMaxHops, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group continue <group> [--round seq|code] [--hops 3]")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.continue", RoundRef: *round, Group: pos[0], ExtraHops: *hops}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "Resumed group (%d pending dispatch(es))\n", len(resp.Dispatches))
	return 0, nil
}

func groupCmdStop(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("stop", g)
	round := fs.String("round", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group stop <group> [@alias] [--round seq|code]")
	}
	alias := ""
	if len(pos) > 1 {
		alias = pos[1]
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.stop", RoundRef: *round, Group: pos[0], Alias: alias}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "Cancelled %d dispatch(es)\n", resp.Cancelled)
	return 0, nil
}

func groupCmdCompact(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("compact", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group compact <group> [@alias]")
	}
	alias := ""
	if len(pos) > 1 {
		alias = pos[1]
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.compact", Group: pos[0], Alias: alias}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.CompactedMembers > 0 {
		fmt.Fprintf(env.Stdout, "Compacted %d member session(s).\n", resp.CompactedMembers)
	} else {
		fmt.Fprintln(env.Stdout, "No eligible spawned member sessions ready to compact.")
	}
	return 0, nil
}

func groupCmdClear(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("clear", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group clear <group>")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.clear", Group: pos[0]}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.ResetMembers > 0 {
		fmt.Fprintf(env.Stdout, "Cleared group history (reset %d member session(s)).\n", resp.ResetMembers)
	} else {
		fmt.Fprintln(env.Stdout, "Cleared group history.")
	}
	return 0, nil
}

func groupCmdRound(g muxGlobalOpts, op string, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet(op, g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	n := 1
	if op == "summarize" {
		n = 2
	}
	if len(pos) < n || len(pos) > n+1 {
		return 1, errors.New("usage: dodo group round <group> [seq|code] or summarize <group> @alias [seq|code]")
	}
	req := group.Request{Op: "group." + op, Group: pos[0]}
	if n == 2 {
		req.Alias = pos[1]
	}
	if len(pos) > n {
		req.RoundRef = pos[n]
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, req, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if r := resp.Round; r != nil {
		fmt.Fprintln(env.Stdout, r.Status())
		if r.LoopGuard.Paused {
			fmt.Fprintln(env.Stdout, "Handoffs paused ·", r.LoopGuard.PauseReason)
		}
		for _, m := range r.Messages {
			fmt.Fprintf(env.Stdout, "#%d @%s  %s\n", m.GroupSeq, m.SenderAlias, m.Body)
		}
		for _, d := range r.Dispatches {
			fmt.Fprintf(env.Stdout, "@%s  %s  %s\n", d.MemberAlias, d.Status, d.ErrorText)
		}
	} else if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Requested summary for round #%d\n", resp.Message.RoundSeq)
	}
	return 0, nil
}

func groupCmdDecisions(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("decisions", g)
	round := fs.String("round", "", "")
	limit := fs.Int("limit", group.DefaultDecisionsLimit, "")
	showAll := fs.Bool("all", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) != 1 {
		return 1, errors.New("usage: dodo group decisions <group> [--round seq|code] [--limit 20] [--all] [--json]")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:                "group.decisions",
		Group:             pos[0],
		RoundRef:          *round,
		Limit:             *limit,
		IncludeSuperseded: *showAll,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(env.Stdout, "No decisions recorded yet.")
		return 0, nil
	}
	for _, m := range resp.Messages {
		ts := m.CreatedAt.Local().Format("2006-01-02 15:04:05")
		fmt.Fprintf(env.Stdout, "%s #%d (round #%d) %s [%s] %s\n", ts, m.GroupSeq, m.RoundSeq, m.Code, m.SenderAlias, m.Body)
	}
	return 0, nil
}

func groupCmdDecision(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("decision", g)
	round := fs.String("round", "", "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	var supersedeRefs []string
	fs.Func("supersede", "", func(raw string) error {
		parts := strings.Split(raw, ",")
		for _, part := range parts {
			ref := strings.TrimSpace(part)
			if ref == "" {
				return errors.New("--supersede requires a non-empty decision ref")
			}
			supersedeRefs = append(supersedeRefs, ref)
		}
		return nil
	})
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New(`usage: dodo group decision <group> "<text>" [--round seq|code] [--supersede ref[,ref...]] [--json]`)
	}
	body, err := readGroupMessageBody(pos[1:], *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:            "group.decision",
		Group:         pos[0],
		RoundRef:      *round,
		Body:          body,
		SupersedeRefs: supersedeRefs,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Message != nil {
		if len(resp.SupersededCodes) > 0 {
			fmt.Fprintf(env.Stdout, "Recorded decision %s (#%d, round #%d); supersedes %s\n", resp.Message.Code, resp.Message.GroupSeq, resp.Message.RoundSeq, strings.Join(resp.SupersededCodes, ", "))
		} else {
			fmt.Fprintf(env.Stdout, "Recorded decision %s (#%d, round #%d)\n", resp.Message.Code, resp.Message.GroupSeq, resp.Message.RoundSeq)
		}
	}
	return 0, nil
}

func groupCmdSummaries(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("summaries", g)
	limit := fs.Int("limit", 10, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) != 1 {
		return 1, errors.New("usage: dodo group summaries <group> [--limit 10] [--json]")
	}
	if *limit < 0 {
		return 1, errors.New("--limit must be non-negative")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:    "group.round_summaries",
		Group: pos[0],
		Limit: *limit,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.RoundSummaries) == 0 {
		fmt.Fprintln(env.Stdout, "No round summaries recorded yet.")
		return 0, nil
	}
	for _, s := range resp.RoundSummaries {
		ts := s.UpdatedAt.Local().Format("2006-01-02 15:04:05")
		fmt.Fprintf(env.Stdout, "%s round #%d [%s]\n%s\n", ts, s.RoundSeq, s.Source, s.SummaryText)
	}
	return 0, nil
}

func splitCSVAliases(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if a := strings.TrimSpace(part); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func printGroupBatchJSON(w io.Writer, resp group.Response) (int, error) {
	code, err := printGroupJSON(w, resp)
	if !resp.OK {
		return 1, err
	}
	return code, err
}

func groupCmdCritique(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("critique", g)
	targetsFlag := fs.String("targets", "", "")
	noAnon := fs.Bool("no-anonymous", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return 1, errors.New("usage: dodo group critique <group> [round] [--targets @a,@b] [--no-anonymous] [--json]")
	}
	roundRef := ""
	if len(pos) == 2 {
		roundRef = pos[1]
	}
	anon := !*noAnon
	var targets []string
	if strings.TrimSpace(*targetsFlag) != "" {
		targets = splitCSVAliases(*targetsFlag)
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:        "group.critique",
		Group:     pos[0],
		RoundRef:  roundRef,
		Targets:   targets,
		Anonymous: &anon,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	mode := "anonymous"
	if !anon {
		mode = "attributed"
	}
	if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Requested %s critique for round #%d (%d dispatch(es))\n", mode, resp.Message.RoundSeq, len(resp.Dispatches))
	}
	return 0, nil
}

func groupCmdCouncil(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("council", g)
	reviewersFlag := fs.String("reviewers", "", "")
	chairFlag := fs.String("chair", "", "")
	noAnon := fs.Bool("no-anonymous", false, "")
	wait := fs.Bool("wait", false, "")
	timeout := fs.Duration("timeout", 10*time.Minute, "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 || strings.TrimSpace(*reviewersFlag) == "" || strings.TrimSpace(*chairFlag) == "" {
		return 1, errors.New(`usage: dodo group council <group> --reviewers @a,@b --chair @c [--no-anonymous] [--wait] [--timeout 10m] "<prompt>" [--json]`)
	}
	body, err := readGroupMessageBody(pos[1:], *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	anon := !*noAnon
	rpcTimeout := 30 * time.Second
	if *wait && *timeout > 0 {
		rpcTimeout = *timeout + 10*time.Second
	}
	resp, err := callGroupRPCWithEnv(*opts, rpcTimeout, group.Request{
		Op:        "group.council",
		Group:     pos[0],
		Reviewers: splitCSVAliases(*reviewersFlag),
		Chair:     strings.TrimSpace(*chairFlag),
		Body:      body,
		Anonymous: &anon,
		Wait:      *wait,
		TimeoutMs: int(timeout.Milliseconds()),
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
		mode := "anonymous"
		if !anon {
			mode = "attributed"
		}
		stage := group.CouncilStageInitial
		if resp.Council != nil && resp.Council.Stage != "" {
			stage = resp.Council.Stage
		}
		fmt.Fprintf(env.Stdout, "Council round #%d (%s) stage=%s (%d dispatch(es))\n", resp.Message.RoundSeq, mode, stage, len(resp.Dispatches))
	}
	if resp.Council != nil && resp.Council.Aborted && resp.Council.AbortReason != "" {
		fmt.Fprintln(env.Stderr, resp.Council.AbortReason)
	}
	for _, m := range resp.Messages {
		if m.SenderType == group.SenderAgent {
			fmt.Fprintf(env.Stdout, "[@%s · %s] %s\n", m.SenderAlias, m.CaptureSource, m.Body)
		}
	}
	if resp.TimedOut {
		fmt.Fprintln(env.Stderr, "Timed out waiting for council; pipeline may still be running.")
		return 124, nil
	}
	if *wait && !resp.OK {
		return 1, nil
	}
	return 0, nil
}

func groupCmdGoal(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("goal", g)
	maxWaves := fs.Int("max-waves", group.DefaultGoalMaxWaves, "")
	maxDispatches := fs.Int("max-dispatches", group.DefaultGoalMaxDispatches, "")
	roundRef := fs.String("round", "", "")
	timeout := fs.Duration("timeout", time.Duration(group.DefaultGoalRoundTimeoutSec)*time.Second, "")
	wait := fs.Bool("wait", false, "")
	useStdin := fs.Bool("stdin", false, "")
	bodyFile := fs.String("body-file", "", "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if *maxWaves < 1 || *maxWaves > group.MaxAllowedReportBackWaves {
		return 1, fmt.Errorf("--max-waves must be between 1 and %d", group.MaxAllowedReportBackWaves)
	}
	if *maxDispatches < 1 || *maxDispatches > 128 {
		return 1, errors.New("--max-dispatches must be between 1 and 128")
	}
	if *timeout <= 0 {
		return 1, errors.New("--timeout must be positive (e.g. 30m)")
	}
	if len(pos) == 0 {
		return 1, errors.New(`usage: dodo group goal <group> @lead [--max-waves 6] [--max-dispatches 32] [--timeout 30m] [--wait] "<objective>"`)
	}
	grp := pos[0]
	if strings.TrimSpace(*roundRef) != "" && len(pos) == 1 && !*useStdin && strings.TrimSpace(*bodyFile) == "" {
		resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
			Op:       "group.goal",
			Group:    grp,
			RoundRef: strings.TrimSpace(*roundRef),
		}, env)
		if err != nil {
			return 1, err
		}
		if opts.JSON {
			return printGroupJSON(env.Stdout, resp)
		}
		if resp.Goal == nil {
			fmt.Fprintln(env.Stdout, "No goal found for this round.")
			return 0, nil
		}
		fmt.Fprintf(env.Stdout, "Goal #%d [%s] coordinator=@%s wave=%d/%d: %s\n", resp.Goal.RoundSeq, resp.Goal.Status, resp.Goal.CoordinatorAlias, resp.Goal.CurrentWave, resp.Goal.MaxWaves, resp.Goal.Objective)
		return 0, nil
	}
	if len(pos) < 2 {
		return 1, errors.New(`usage: dodo group goal <group> @lead [--max-waves 6] [--max-dispatches 32] [--timeout 30m] [--wait] "<objective>"`)
	}
	coord := group.NormalizeAlias(pos[1])
	if coord == "" {
		return 1, errors.New("goal requires a @coordinator member alias")
	}
	body, err := readGroupMessageBody(pos[2:], *useStdin, *bodyFile, env.Stdin)
	if err != nil {
		return 1, err
	}
	if strings.TrimSpace(body) == "" {
		return 1, errors.New("goal objective cannot be empty")
	}
	md := *maxDispatches
	rtSec := max(1, int(timeout.Seconds()))
	rpcTimeout := 30 * time.Second
	if *wait && *timeout > 0 {
		rpcTimeout = *timeout + 10*time.Second
	}
	resp, err := callGroupRPCWithEnv(*opts, rpcTimeout, group.Request{
		Op:              "group.goal",
		Group:           grp,
		GoalCoordinator: coord,
		Body:            body,
		MaxWaves:        *maxWaves,
		PolicyPatch: &group.PolicyPatch{
			MaxDispatchesPerRound: &md,
			RoundTimeoutSec:       &rtSec,
		},
		Wait:      *wait,
		TimeoutMs: int(timeout.Milliseconds()),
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
	if resp.Goal != nil {
		fmt.Fprintf(env.Stdout, "Goal #%d [%s] coordinator=@%s wave=%d/%d (%d dispatch(es))\n",
			resp.Goal.RoundSeq, resp.Goal.Status, resp.Goal.CoordinatorAlias, resp.Goal.CurrentWave, resp.Goal.MaxWaves, len(resp.Dispatches))
	}
	if resp.TimedOut {
		fmt.Fprintln(env.Stderr, "Timed out waiting for goal; round may still be running.")
		return 124, nil
	}
	if *wait && !resp.OK {
		return 1, nil
	}
	return 0, nil
}
