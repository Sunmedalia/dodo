package cli

import (
	group "dodo/internal/group/proto"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"
)

func groupCmdPresets(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("presets", g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.presets"}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Presets) == 0 {
		fmt.Fprintln(env.Stdout, "No group presets available.")
		return 0, nil
	}
	for _, p := range resp.Presets {
		src := p.Source
		if src == "" {
			src = "builtin"
		}
		fmt.Fprintf(env.Stdout, "%-18s [%s]  %d member(s)", p.ID, src, len(p.Members))
		if p.Description != "" {
			fmt.Fprintf(env.Stdout, "  %s", p.Description)
		}
		fmt.Fprintln(env.Stdout)
		if p.Policy != nil && p.Policy.DispatchMode != nil {
			fmt.Fprintf(env.Stdout, "  mode=%s", *p.Policy.DispatchMode)
			if p.Policy.MaxAgentHops != nil {
				fmt.Fprintf(env.Stdout, " maxHops=%d", *p.Policy.MaxAgentHops)
			}
			if p.Policy.MaxParallelAgents != nil {
				fmt.Fprintf(env.Stdout, " maxParallel=%d", *p.Policy.MaxParallelAgents)
			}
			fmt.Fprintln(env.Stdout)
		}
		for _, m := range p.Members {
			label := m.Alias
			if label == "" {
				label = m.Agent
			}
			fmt.Fprintf(env.Stdout, "  - @%s (%s)", label, m.Agent)
			if m.Model != "" {
				if m.Provider != "" {
					fmt.Fprintf(env.Stdout, " %s/%s", m.Provider, m.Model)
				} else {
					fmt.Fprintf(env.Stdout, " %s", m.Model)
				}
			}
			if m.Effort != "" {
				fmt.Fprintf(env.Stdout, " effort=%s", m.Effort)
			}
			if m.Role != "" {
				fmt.Fprintf(env.Stdout, " role=%q", m.Role)
			}
			if m.Admin {
				fmt.Fprint(env.Stdout, " [admin]")
			}
			fmt.Fprintln(env.Stdout)
		}
	}
	return 0, nil
}

func groupCmdCreate(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("create", g)
	var limits group.PolicyPatch
	bindRoundPolicy(fs, &limits)
	preset := fs.String("preset", "", "")
	topic := fs.String("topic", "", "")
	maxHops := fs.Int("max-hops", group.DefaultMaxHops, "")
	mode := fs.String("mode", group.DispatchModeParallel, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group create <name> [--preset <id>] [--topic ...] [--max-hops 3] [--mode parallel|sequential|independent]")
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["mode"] {
		if err := validateGroupMode(*mode); err != nil {
			return 1, err
		}
	}

	req := group.Request{
		Op:     "group.create",
		Name:   pos[0],
		Topic:  *topic,
		Preset: strings.TrimSpace(*preset),
	}
	timeout := 30 * time.Second
	if req.Preset != "" {
		timeout = 2 * time.Minute
		patch := limits
		if visited["max-hops"] {
			h := *maxHops
			patch.MaxAgentHops = &h
		}
		if visited["mode"] {
			m := strings.ToLower(strings.TrimSpace(*mode))
			patch.DispatchMode = &m
		}
		req.PolicyPatch = &patch
	} else {
		pol := group.DefaultPolicy()
		if visited["max-hops"] {
			pol.MaxAgentHops = *maxHops
		}
		if visited["mode"] {
			pol.DispatchMode = *mode
		}
		pol = limits.Apply(pol)
		req.Policy = &pol
	}
	resp, err := callGroupRPCWithEnv(*opts, timeout, req, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Group != nil {
		fmt.Fprintf(env.Stdout, "Created group #%s (%s)\n", resp.Group.Name, resp.Group.ID)
	}
	if pr := resp.PresetResult; pr != nil {
		fmt.Fprintf(env.Stdout, "Preset %s: added %d, skipped %d\n", pr.PresetID, len(pr.Added), len(pr.Skipped))
		for _, r := range pr.Results {
			if r.Status == "added" {
				fmt.Fprintf(env.Stdout, "  + @%s (%s) pane=%s\n", r.Alias, r.AgentID, r.PaneRef)
			} else {
				fmt.Fprintf(env.Stdout, "  ! @%s (%s) skipped: %s\n", r.Alias, r.AgentID, r.Error)
			}
		}
	}
	return 0, nil
}

func groupCmdList(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("list", g)
	showAll := fs.Bool("all", false, "")
	archivedOnly := fs.Bool("archived", false, "")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	if *showAll && *archivedOnly {
		return 1, errors.New("use either --all or --archived, not both")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:              "group.list",
		IncludeArchived: *showAll,
		ArchivedOnly:    *archivedOnly,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Groups) == 0 {
		if *archivedOnly {
			fmt.Fprintln(env.Stdout, "No archived groups.")
		} else {
			fmt.Fprintln(env.Stdout, "No groups yet. Create one with: dodo group create general")
		}
		return 0, nil
	}
	for _, grp := range resp.Groups {
		state := ""
		if grp.Archived {
			state += " [archived]"
		}
		if grp.LoopGuard.Paused {
			state += " [loop-paused]"
		}
		fmt.Fprintf(env.Stdout, "#%-20s %s  members=%d msgs=%d%s\n", grp.Name, grp.ID, grp.MemberCount, grp.MsgCount, state)
	}
	return 0, nil
}

func groupCmdSetArchived(g muxGlobalOpts, archived bool, args []string, env muxCLIEnv) (int, error) {
	opName := "archive"
	verb := "Archived"
	if !archived {
		opName = "unarchive"
		verb = "Unarchived"
	}
	fs, opts := newGroupFlagSet(opName, g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, fmt.Errorf("usage: dodo group %s <group>", opName)
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group." + opName, Group: pos[0]}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Group != nil {
		fmt.Fprintf(env.Stdout, "%s group #%s (%s)\n", verb, resp.Group.Name, resp.Group.ID)
	}
	return 0, nil
}

func groupCmdShow(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("show", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group show <group>")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.show", Group: pos[0]}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	grp := resp.Group
	if grp == nil {
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "#%s (%s)\n", grp.Name, grp.ID)
	if grp.Topic != "" {
		fmt.Fprintf(env.Stdout, "Topic: %s\n", grp.Topic)
	}
	fmt.Fprintf(env.Stdout, "Policy: requireMention=%v allowAgentMentions=%v maxHops=%d mode=%s timeout=%ds\n",
		grp.Policy.RequireMention, grp.Policy.AllowAgentMentions, grp.Policy.MaxAgentHops, grp.Policy.DispatchMode, grp.Policy.ReplyTimeoutSec)
	printRoundPolicy(env.Stdout, grp.Policy)
	if grp.LoopGuard.Paused {
		for _, p := range grp.LoopGuard.Pending {
			fmt.Fprintf(env.Stdout, "Round #%d paused · request #%d · %s\n", p.RoundSeq, p.TriggerMsgSeq, p.Reason)
		}
	}
	fmt.Fprintf(env.Stdout, "Members (%d):\n", len(resp.Members))
	for _, m := range resp.Members {
		fmt.Fprintf(env.Stdout, "  @%-16s %-10s %-8s %-10s %s%s%s\n", m.Alias, m.AgentID, m.Source, m.Status, m.PaneRef, groupPrivilegeLabel(m), groupMemberFlags(m))
	}
	if len(resp.Dispatches) > 0 {
		fmt.Fprintf(env.Stdout, "Active dispatches (%d):\n", len(resp.Dispatches))
		for _, d := range resp.Dispatches {
			fmt.Fprintf(env.Stdout, "  %s  @%-12s %-10s trigger=%s\n", d.ID, d.MemberAlias, d.Status, d.TriggerMsgCode)
		}
	}
	return 0, nil
}

func groupCmdDelete(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("delete", g)
	yes := fs.Bool("yes", false, "")
	yesShort := fs.Bool("y", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group delete <group> --yes")
	}
	if !(*yes || *yesShort) {
		return 1, errors.New("refusing to delete group without --yes")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.delete", Group: pos[0]}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Group != nil {
		fmt.Fprintf(env.Stdout, "Deleted group #%s (%s)\n", resp.Group.Name, resp.Group.ID)
	}
	return 0, nil
}

func groupCmdTopic(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("topic", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New(`usage: dodo group topic <group> "<topic>"`)
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.topic", Group: pos[0], Topic: strings.Join(pos[1:], " ")}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	fmt.Fprintf(env.Stdout, "Updated topic for #%s\n", resp.Group.Name)
	return 0, nil
}

func groupCmdPolicy(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("policy", g)
	maxHops := fs.Int("max-hops", -1, "")
	agentMentions := fs.String("agent-mentions", "", "")
	reqMention := fs.String("require-mention", "", "")
	mode := fs.String("mode", "", "")
	timeoutSec := fs.Int("timeout", 0, "")
	patch := &group.PolicyPatch{}
	bindRoundPolicy(fs, patch)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo group policy <group> [--max-hops N] [--agent-mentions on|off] [--require-mention on|off] [--mode parallel|sequential|independent] [--timeout <sec>]")
	}
	if *maxHops >= 0 {
		patch.MaxAgentHops = maxHops
	}
	if *agentMentions != "" {
		v, err := parseOnOffBool(*agentMentions)
		if err != nil {
			return 1, err
		}
		patch.AllowAgentMentions = &v
	}
	if *reqMention != "" {
		v, err := parseOnOffBool(*reqMention)
		if err != nil {
			return 1, err
		}
		patch.RequireMention = &v
	}
	if *mode != "" {
		if err := validateGroupMode(*mode); err != nil {
			return 1, err
		}
		m := strings.ToLower(strings.TrimSpace(*mode))
		patch.DispatchMode = &m
	}
	if *timeoutSec > 0 {
		patch.ReplyTimeoutSec = timeoutSec
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.policy", Group: pos[0], PolicyPatch: patch}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	p := resp.Group.Policy
	fmt.Fprintf(env.Stdout, "Policy for #%s: requireMention=%v allowAgentMentions=%v maxHops=%d mode=%s timeout=%ds\n",
		resp.Group.Name, p.RequireMention, p.AllowAgentMentions, p.MaxAgentHops, p.DispatchMode, p.ReplyTimeoutSec)
	printRoundPolicy(env.Stdout, p)
	return 0, nil
}
