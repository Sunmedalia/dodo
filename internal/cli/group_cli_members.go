package cli

import (
	"dodo/internal/config"
	group "dodo/internal/group/proto"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"
)

func groupCmdMember(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("usage: dodo group member edit <group> <alias> [flags]")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	switch sub {
	case "edit", "update":
		return groupCmdEditMember(g, args[1:], env)
	default:
		return 1, fmt.Errorf("unknown group member subcommand %q (supported: edit)", sub)
	}
}

func groupPrivilegeLabel(m group.Member) string {
	if m.PrivilegeMode == "" {
		return ""
	}
	label := " privilegeMode=" + m.PrivilegeMode
	if m.LaunchWarning != "" {
		label += " warning=" + m.LaunchWarning
	}
	return label
}

func groupMemberFlags(m group.Member) string {
	var label string
	if m.Admin {
		label = " [admin]"
	}
	if m.SkipHistory {
		return label + " history=off"
	}
	return label + " history=on"
}

func groupCmdEditMember(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("edit", g)
	newAlias := fs.String("as", "", "")
	role := fs.String("role", "", "")
	history := fs.String("history", "on", "send chat history (on|off)")
	admin := fs.String("admin", "", "on|off")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	privilege := fs.String("privilege-mode", "", "Spawned agents: full (bypass where supported) or default. Codex also accepts workspace-write and read-only")
	worktree := fs.String("worktree", "", "")
	restart := fs.Bool("restart", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New("usage: dodo group edit <group> <alias> [--as <new>] [--role <text>] [--admin on|off] [--history on|off] [--model <id|default>] [--effort <level|default>] [--privilege-mode <mode>] [--worktree shared|worktree] [--restart]")
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	req := group.Request{
		Op:       "group.update_member",
		Group:    pos[0],
		Alias:    pos[1],
		NewAlias: strings.TrimSpace(*newAlias),
		Restart:  *restart,
	}
	if visited["history"] {
		enabled, err := parseOnOffBool(*history)
		if err != nil {
			return 1, err
		}
		skip := !enabled
		req.SkipHistory = &skip
	}
	if visited["admin"] {
		v, err := parseOnOffBool(*admin)
		if err != nil {
			return 1, err
		}
		req.Admin = &v
	}
	if visited["privilege-mode"] {
		pm := strings.TrimSpace(*privilege)
		if pm == "" {
			return 1, errors.New("privilege-mode must be full, workspace-write, read-only, or default")
		}
		req.PrivilegeMode = pm
	}
	if visited["role"] {
		if strings.TrimSpace(*role) == "" {
			req.ClearRole = true
		} else {
			req.Role = strings.TrimSpace(*role)
		}
	}
	if visited["model"] {
		m := strings.TrimSpace(*model)
		if m == "" || strings.EqualFold(m, "default") {
			req.ClearModel = true
		} else {
			req.ModelOverride = m
		}
	}
	if visited["effort"] {
		ef := strings.TrimSpace(*effort)
		if ef == "" || strings.EqualFold(ef, "default") {
			req.ClearEffort = true
		} else {
			req.ReasoningEffort = ef
		}
	}
	if visited["worktree"] {
		req.WorktreeMode = strings.TrimSpace(*worktree)
	}
	timeout := 30 * time.Second
	if *restart {
		timeout = 60 * time.Second
	}
	resp, err := callGroupRPCWithEnv(*opts, timeout, req, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Member != nil {
		m := resp.Member
		modelLabel := m.ModelOverride
		if m.ProviderOverride != "" && m.ModelOverride != "" {
			modelLabel = m.ProviderOverride + "/" + m.ModelOverride
		}
		if modelLabel == "" {
			modelLabel = "default"
		}
		effLabel := m.ReasoningEffort
		if effLabel == "" {
			effLabel = "default"
		}
		fmt.Fprintf(env.Stdout, "Updated @%s (%s) model=%s effort=%s worktree=%s status=%s%s%s\n",
			m.Alias, m.AgentID, modelLabel, effLabel, m.WorktreeMode, m.Status, groupPrivilegeLabel(*m), groupMemberFlags(*m))
	}
	return 0, nil
}

func groupCmdCandidates(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("candidates", g)
	grp := fs.String("group", "", "")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{Op: "group.candidates", Group: *grp}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if len(resp.Candidates) == 0 {
		fmt.Fprintln(env.Stdout, "No agent candidates found.")
		return 0, nil
	}
	for _, c := range resp.Candidates {
		hookTag := ""
		if c.Hooked {
			hookTag = "hooked"
		} else if c.SupportsHook {
			hookTag = "unhooked"
		}
		if c.Unavailable != "" {
			fmt.Fprintf(env.Stdout, "%s  %s  unavailable  %s\n", c.Kind, c.AgentID, c.Unavailable)
			continue
		}
		target := c.PaneRef
		if target == "" {
			target = c.BinaryPath
		}
		fmt.Fprintf(env.Stdout, "%-14s %-12s %-18s %-10s %s\n", c.Kind, c.AgentID, c.DisplayName, hookTag, target)
	}
	return 0, nil
}

func groupCmdAdd(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("add", g)
	agentID := fs.String("agent", "", "")
	pane := fs.String("pane", "", "")
	alias := fs.String("as", "", "")
	role := fs.String("role", "", "")
	history := fs.String("history", "on", "send chat history (on|off)")
	admin := fs.Bool("admin", false, "grant group admin (direct task dispatch & @all)")
	worktree := fs.String("worktree", group.WorktreeShared, "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	privilege := fs.String("privilege-mode", "", "Spawned agents: full (bypass where supported) or default. Codex also accepts workspace-write and read-only")
	visible := fs.Bool("visible", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) == 0 || (*agentID == "" && *pane == "") {
		return 1, errors.New("usage: dodo group add <group> (--agent <id> | --pane <ref|uid>) [--as <alias>] [--role ...] [--admin] [--history on|off] [--worktree shared|new] [--model <id>] [--effort <level>] [--privilege-mode <mode>] [--visible]")
	}
	var provOverride string
	modelOverride := strings.TrimSpace(*model)
	if *model != "" && strings.EqualFold(*agentID, config.NativeAgentID) {
		p, m, _ := strings.Cut(*model, "/")
		provOverride, modelOverride = strings.TrimSpace(p), strings.TrimSpace(m)
		if provOverride == "" || modelOverride == "" {
			return 1, errors.New("--model requires provider/model")
		}
	}
	hidden := !*visible
	source := group.SourceSpawned
	if strings.TrimSpace(*pane) != "" {
		source = group.SourceAttached
	}
	enabled, err := parseOnOffBool(*history)
	if err != nil {
		return 1, err
	}
	skip := !enabled
	var adminPtr *bool
	if *admin {
		v := true
		adminPtr = &v
	}
	resp, err := callGroupRPCWithEnv(*opts, 60*time.Second, group.Request{
		Op:               "group.add_member",
		Group:            pos[0],
		AgentID:          *agentID,
		Pane:             *pane,
		Alias:            *alias,
		Role:             *role,
		Admin:            adminPtr,
		SkipHistory:      &skip,
		Source:           source,
		WorktreeMode:     *worktree,
		ManagedHidden:    &hidden,
		ProviderOverride: provOverride,
		ModelOverride:    modelOverride,
		ReasoningEffort:  *effort,
		PrivilegeMode:    *privilege,
		AutoSuffixAlias:  *alias == "",
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Member != nil {
		fmt.Fprintf(env.Stdout, "Added @%s (%s, %s) pane=%s%s%s\n", resp.Member.Alias, resp.Member.AgentID, resp.Member.Source, resp.Member.PaneRef, groupPrivilegeLabel(*resp.Member), groupMemberFlags(*resp.Member))
	}
	return 0, nil
}

func groupCmdRemove(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("remove", g)
	closePane := fs.Bool("close-pane", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 2 {
		return 1, errors.New("usage: dodo group remove <group> <alias> [--close-pane]")
	}
	resp, err := callGroupRPCWithEnv(*opts, 0, group.Request{
		Op:        "group.remove_member",
		Group:     pos[0],
		Alias:     pos[1],
		ClosePane: *closePane,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupJSON(env.Stdout, resp)
	}
	if resp.Member != nil {
		fmt.Fprintf(env.Stdout, "Removed @%s\n", resp.Member.Alias)
	}
	return 0, nil
}

func groupCmdWake(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("wake", g)
	visible := fs.Bool("visible", false, "")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 1 {
		return 1, errors.New("usage: dodo group wake <group> [@alias...] [--visible] [--json]")
	}
	hidden := !*visible
	resp, err := callGroupRPCWithEnv(*opts, 60*time.Second, group.Request{
		Op:            "group.wake",
		Group:         pos[0],
		Targets:       pos[1:],
		ManagedHidden: &hidden,
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupBatchJSON(env.Stdout, resp)
	}
	if resp.WakeResult == nil {
		fmt.Fprintf(env.Stdout, "Woke %d member(s)\n", len(resp.Members))
		return 0, nil
	}
	wr := resp.WakeResult
	fmt.Fprintf(env.Stdout, "Woke %d member(s)", len(wr.Woken))
	if wr.ResumedCount > 0 {
		fmt.Fprintf(env.Stdout, " (%d resumed)", wr.ResumedCount)
	}
	if wr.AlreadyOnline > 0 {
		fmt.Fprintf(env.Stdout, ", %d already online", wr.AlreadyOnline)
	}
	if wr.AlreadyWaking > 0 {
		fmt.Fprintf(env.Stdout, ", %d already waking", wr.AlreadyWaking)
	}
	if len(wr.Failed) > 0 {
		fmt.Fprintf(env.Stdout, ", %d failed", len(wr.Failed))
	}
	fmt.Fprintln(env.Stdout)
	for _, f := range wr.Failed {
		fmt.Fprintf(env.Stderr, "  @%s: %s\n", f.Alias, f.Error)
	}
	if len(wr.Failed) > 0 {
		return 1, nil
	}
	return 0, nil
}

func groupCmdHide(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs, opts := newGroupFlagSet("hide", g)
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(pos) < 1 {
		return 1, errors.New("usage: dodo group hide <group> [@alias...] [--json]")
	}
	resp, err := callGroupRPCWithEnv(*opts, 30*time.Second, group.Request{
		Op:      "group.hide",
		Group:   pos[0],
		Targets: pos[1:],
	}, env)
	if err != nil {
		return 1, err
	}
	if opts.JSON {
		return printGroupBatchJSON(env.Stdout, resp)
	}
	if resp.HideResult == nil {
		fmt.Fprintln(env.Stdout, "Done")
		return 0, nil
	}
	hr := resp.HideResult
	fmt.Fprintf(env.Stdout, "Hidden %d member pane(s)", len(hr.Hidden))
	if hr.AlreadyHidden > 0 {
		fmt.Fprintf(env.Stdout, ", %d already hidden", hr.AlreadyHidden)
	}
	if hr.Offline > 0 {
		fmt.Fprintf(env.Stdout, ", %d offline", hr.Offline)
	}
	if len(hr.Failed) > 0 {
		fmt.Fprintf(env.Stdout, ", %d failed", len(hr.Failed))
	}
	fmt.Fprintln(env.Stdout)
	for _, f := range hr.Failed {
		fmt.Fprintf(env.Stderr, "  @%s: %s\n", f.Alias, f.Error)
	}
	if len(hr.Failed) > 0 {
		return 1, nil
	}
	return 0, nil
}
