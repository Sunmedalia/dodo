package cli

import (
	"context"
	"dodo/internal/config"
	"dodo/internal/daemon"
	group "dodo/internal/group/proto"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

func runGroupCLI(args []string) (int, error) {
	return runGroupCLIWithGlobals(muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args, defaultMuxCLIEnv())
}

func runGroupCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	globals, args = peelGroupGlobals(globals, args)
	if len(args) == 0 {
		return groupCmdList(globals, nil, env)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	subArgs := args[1:]
	switch sub {
	case "help", "-h", "--help":
		printGroupHelp(env.Stdout)
		return 0, nil
	case "presets":
		return groupCmdPresets(globals, subArgs, env)
	case "create", "new":
		return groupCmdCreate(globals, subArgs, env)
	case "list", "ls":
		return groupCmdList(globals, subArgs, env)
	case "archive":
		return groupCmdSetArchived(globals, true, subArgs, env)
	case "unarchive":
		return groupCmdSetArchived(globals, false, subArgs, env)
	case "show", "get", "info":
		return groupCmdShow(globals, subArgs, env)
	case "delete", "rm", "del":
		return groupCmdDelete(globals, subArgs, env)
	case "topic":
		return groupCmdTopic(globals, subArgs, env)
	case "policy":
		return groupCmdPolicy(globals, subArgs, env)
	case "candidates", "agents", "discover":
		return groupCmdCandidates(globals, subArgs, env)
	case "add", "join":
		return groupCmdAdd(globals, subArgs, env)
	case "edit", "update-member":
		return groupCmdEditMember(globals, subArgs, env)
	case "member":
		return groupCmdMember(globals, subArgs, env)
	case "remove", "leave", "kick":
		return groupCmdRemove(globals, subArgs, env)
	case "wake", "reopen":
		return groupCmdWake(globals, subArgs, env)
	case "hide":
		return groupCmdHide(globals, subArgs, env)
	case "send", "post":
		return groupCmdSend(globals, subArgs, env)
	case "reply", "respond":
		return groupCmdReply(globals, subArgs, env)
	case "pass", "skip":
		return groupCmdPass(globals, subArgs, env)
	case "claim":
		return groupCmdClaim(globals, subArgs, env)
	case "round", "summarize":
		return groupCmdRound(globals, sub, subArgs, env)
	case "critique":
		return groupCmdCritique(globals, subArgs, env)
	case "council":
		return groupCmdCouncil(globals, subArgs, env)
	case "goal":
		return groupCmdGoal(globals, subArgs, env)
	case "decisions":
		return groupCmdDecisions(globals, subArgs, env)
	case "decision":
		return groupCmdDecision(globals, subArgs, env)
	case "summaries", "round-summaries":
		return groupCmdSummaries(globals, subArgs, env)
	case "history", "log", "messages":
		return groupCmdHistory(globals, subArgs, env)
	case "search", "find":
		return groupCmdSearch(globals, subArgs, env)
	case "continue", "resume":
		return groupCmdContinue(globals, subArgs, env)
	case "stop", "cancel":
		return groupCmdStop(globals, subArgs, env)
	case "compact":
		return groupCmdCompact(globals, subArgs, env)
	case "clear":
		return groupCmdClear(globals, subArgs, env)
	case "export":
		return groupCmdExport(globals, subArgs, env)
	case "watch", "tail", "follow":
		return groupCmdWatch(globals, subArgs, env)
	default:
		return 1, fmt.Errorf("unknown group subcommand %q (run 'dodo group help')", sub)
	}
}

func peelGroupGlobals(g muxGlobalOpts, args []string) (muxGlobalOpts, []string) {
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case a == "--json":
			g.JSON = true
		case a == "--socket" && i+1 < len(args):
			i++
			g.SocketPath = args[i]
		case strings.HasPrefix(a, "--socket="):
			g.SocketPath = strings.TrimPrefix(a, "--socket=")
		case a == "--daemon" && i+1 < len(args):
			i++
			g.DaemonID = args[i]
		case strings.HasPrefix(a, "--daemon="):
			g.DaemonID = strings.TrimPrefix(a, "--daemon=")
		case a == "--dir" && i+1 < len(args):
			i++
			g.Dir = args[i]
		case strings.HasPrefix(a, "--dir="):
			g.Dir = strings.TrimPrefix(a, "--dir=")
		case a == "--config" && i+1 < len(args):
			i++
			g.ConfigPath = args[i]
		case strings.HasPrefix(a, "--config="):
			g.ConfigPath = strings.TrimPrefix(a, "--config=")
		default:
			rest = append(rest, args[i:]...)
			return g, rest
		}
	}
	return g, rest
}

func printGroupHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Agent Group CLI — multi-agent @mention chat rooms

Usage:
  dodo group [global-flags] <command> [options] [args...]
  dodo mux group [global-flags] <command> [options] [args...]

Commands:
  presets                    List built-in and configured group presets
  create <name>              Create a group (--preset <id>, --topic, --max-hops 3, --mode parallel|sequential|independent)
  list                       List groups (--all | --archived)
  archive <group>            Cancel active dispatches and archive a group
  unarchive <group>          Restore an archived group
  show <group>               Show group details, members, policy, and active dispatches
  delete <group>             Delete a group (--yes)
  topic <group> "<topic>"    Update a group's topic
  policy <group>             Update routing & Loop Guard (--max-hops, --agent-mentions, --require-mention, --mode, --timeout)
  candidates [--group <g>]   Discover running agent panes, built-in dodo, and installed CLIs
  add <group>                Add member (--agent <id> | --pane <ref|uid>) [--as <alias>] [--role] [--admin] [--history on|off] [--worktree shared|new] [--model <id>] [--effort <level>] [--privilege-mode <mode>] [--visible]
  edit <group> <alias>       Edit member config ([--as <new>] [--role <text>] [--admin on|off] [--history on|off] [--model <id|default>] [--effort <level|default>] [--privilege-mode <mode>] [--worktree shared|worktree] [--restart])
  remove <group> <alias>     Remove member (--close-pane for spawned members)
  wake <group> [@alias...]   Wake offline group members (--visible to open tabs)
  hide <group> [@alias...]   Hide visible member panes in background
  send <group> "<msg>"       Send message with @mentions (--discuss sequential, --any/--first first-reply-wins, --handoff aliases|all, --no-report-back, --reply-to, --stdin, --body-file, --wait, --timeout 5m)
  reply "<msg>"              Reply from member pane (--dispatch ID required, --handoff alias, --no-report-back, --group, --reply-to, --stdin)
  pass                       Thoughtfully skip an active dispatch (--dispatch ID required, --reason "...", --group)
  claim                      Atomically claim a single-responder (/any) dispatch (--dispatch ID required, --group)
  round <group> [seq|code]   Show one discussion and all dispatch outcomes (default latest)
  summarize <group> @alias [seq|code]   Ask one member to summarize a finished round
  critique <group> [round] [--targets @a,@b] [--no-anonymous] [--json]   Run blind Stage 2 cross-critique
  council <group> --reviewers @a,@b --chair @c [--no-anonymous] [--wait] [--timeout 10m] "<prompt>"   Run 3-stage council
  goal <group> @lead [--max-waves 6] [--max-dispatches 32] [--timeout 30m] [--wait] "<objective>"    Start a goal coordination round
  decisions <group>          List active pinned decisions (--round seq|code, --limit 20, --all)
  decision <group> "<text>"  Record a human decision without waking agents (--round seq|code, --supersede ref[,ref...])
  summaries <group>          List persisted round summaries (--limit 10, --json)
  history <group>            Print messages (--since <seq>, --before <seq>, --limit 50)
  search <group> <query>     Search messages by text, @alias, or code (--limit 30, --json)
  continue <group>           Resume a paused round (--round seq|code, --hops 3)
  stop <group> [@alias] [--round seq|code]      Cancel active dispatches
  compact <group> [@alias]   Compact spawned member sessions
  clear <group>              Clear messages and reset Loop Guard
  export <group>             Export group conversation as Markdown (--out <file>)
  watch <group>              Stream live group.* events

Spawned group agents (including built-in dodo) default to full (bypass where supported, for trusted projects only).
Use --privilege-mode default to keep agent/CLI permissions. Codex also accepts workspace-write and read-only.

Round policy flags for create and policy:
  --max-dispatches N         Total invocations per discussion (default 12)
  --max-parallel N           Simultaneous invocations per group (default 3)
  --round-timeout N          Wall-clock deadline in seconds (default 600)
  --auto-mentions on|off     Dispatch ordinary mentions in explicit replies (default off)
  --agent-broadcast on|off   Allow an agent to hand off to all peers (default off)
  --agent-pass on|off        Allow agents to thoughtfully pass / stay silent (default on)
  --report-back on|off       Wake delegating agent after child dispatches finish (default on)
  --max-report-back-waves N  Max report-back waves per round, 0-20 (default 3)
  --auto-round-summary on|off    Auto-generate L1 rolling summaries on round settlement (default off)
  --round-summary-keep-raw N     Recent rounds kept raw before injecting summaries, 1-20 (default 2)
  --auto-compact on|off          Auto-compact idle spawned members at round boundaries (default off)
  --compact-threshold F          Native context watermark ratio for auto-compact, 0.30-0.95 (default 0.70)
  --compact-every-rounds N       Settled rounds between auto-compacts, 2-100 (default 8)

Global Flags:
  --socket <path>            Explicit Dodo daemon Unix socket path
  --daemon <id>              Target Dodo daemon ID
  --dir <path>               Project directory to match a running Dodo daemon
  --json                     Emit machine-readable JSON output
`)
}

func callGroupRPC(g muxGlobalOpts, timeout time.Duration, req group.Request) (group.Response, error) {
	return callGroupRPCWithEnv(g, timeout, req, defaultMuxCLIEnv())
}

func callGroupRPCWithEnv(g muxGlobalOpts, timeout time.Duration, req group.Request, env muxCLIEnv) (group.Response, error) {
	req.CallerPaneUID = strings.TrimSpace(env.getenv("DODO_PANE_UID"))
	req.CallerPaneRef = strings.TrimSpace(env.getenv("DODO_PANE_REF"))
	if g.ConfigPath == "" {
		g.ConfigPath = config.ResolveGlobalConfigPath("")
	}
	d, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return group.Response{}, err
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var resp group.Response
	if err := env.client().Control(ctx, d.SocketPath, daemon.ActionMuxGroup, req, &resp); err != nil {
		return group.Response{}, err
	}
	return resp, nil
}

func newGroupFlagSet(name string, g muxGlobalOpts) (*flag.FlagSet, *muxGlobalOpts) {
	fs := flag.NewFlagSet("group "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	opts := g
	fs.StringVar(&opts.SocketPath, "socket", g.SocketPath, "")
	fs.StringVar(&opts.DaemonID, "daemon", g.DaemonID, "")
	fs.StringVar(&opts.Dir, "dir", g.Dir, "")
	fs.StringVar(&opts.ConfigPath, "config", g.ConfigPath, "")
	fs.BoolVar(&opts.JSON, "json", g.JSON, "")
	return fs, &opts
}

func printGroupJSON(w io.Writer, v any) (int, error) {
	if err := writeJSON(w, v); err != nil {
		return 1, err
	}
	return 0, nil
}

func readGroupMessageBody(pos []string, useStdin bool, bodyFile string, stdin io.Reader) (string, error) {
	if strings.TrimSpace(bodyFile) != "" {
		data, err := os.ReadFile(strings.TrimSpace(bodyFile))
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	if useStdin || (len(pos) == 1 && pos[0] == "-") {
		if stdin == nil {
			return "", errors.New("stdin unavailable")
		}
		data, err := io.ReadAll(io.LimitReader(stdin, group.MaxMessageBytes+1))
		if err != nil {
			return "", err
		}
		return string(data), nil
	}
	if len(pos) > 0 {
		return strings.Join(pos, " "), nil
	}
	if stdin != nil && !isTerminalReader(stdin) {
		data, err := io.ReadAll(io.LimitReader(stdin, group.MaxMessageBytes+1))
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(string(data)) != "" {
			return string(data), nil
		}
	}
	return "", errors.New("message text is required (pass argument, --stdin, or --body-file)")
}

func parseOnOffBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1", "yes", "enable", "enabled":
		return true, nil
	case "off", "false", "0", "no", "disable", "disabled":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean value %q (use on|off)", raw)
	}
}

func bindRoundPolicy(fs *flag.FlagSet, patch *group.PolicyPatch) {
	for name, field := range map[string]**int{"max-dispatches": &patch.MaxDispatchesPerRound, "max-parallel": &patch.MaxParallelAgents, "round-timeout": &patch.RoundTimeoutSec} {
		fs.Func(name, "positive integer", func(raw string) error {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return errors.New("expected a positive integer")
			}
			*field = &n
			return nil
		})
	}
	for name, field := range map[string]**bool{
		"auto-mentions":      &patch.AutoAgentMentions,
		"agent-broadcast":    &patch.AllowAgentBroadcast,
		"agent-pass":         &patch.AllowAgentPass,
		"report-back":        &patch.ReportBackOnHandoff,
		"auto-round-summary": &patch.AutoRoundSummary,
		"auto-compact":       &patch.AutoCompactMembers,
	} {
		fs.Func(name, "on or off", func(raw string) error {
			v, err := parseOnOffBool(raw)
			if err == nil {
				*field = &v
			}
			return err
		})
	}
	fs.Func("max-report-back-waves", "integer 0..20", func(raw string) error {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > group.MaxAllowedReportBackWaves {
			return fmt.Errorf("expected an integer between 0 and %d", group.MaxAllowedReportBackWaves)
		}
		patch.MaxReportBackWaves = &n
		return nil
	})
	fs.Func("round-summary-keep-raw", "integer 1..20", func(raw string) error {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 20 {
			return errors.New("expected an integer between 1 and 20")
		}
		patch.RoundSummaryKeepRawRounds = &n
		return nil
	})
	fs.Func("compact-threshold", "float 0.30..0.95", func(raw string) error {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < group.MinMemberCompactThreshold || v > group.MaxMemberCompactThreshold {
			return fmt.Errorf("expected a float between %.2f and %.2f", group.MinMemberCompactThreshold, group.MaxMemberCompactThreshold)
		}
		patch.MemberCompactThreshold = &v
		return nil
	})
	fs.Func("compact-every-rounds", "integer 2..100", func(raw string) error {
		n, err := strconv.Atoi(raw)
		if err != nil || n < group.MinMemberCompactRounds || n > group.MaxMemberCompactRounds {
			return fmt.Errorf("expected an integer between %d and %d", group.MinMemberCompactRounds, group.MaxMemberCompactRounds)
		}
		patch.MemberCompactEveryRounds = &n
		return nil
	})
}

func printRoundPolicy(w io.Writer, p group.GroupPolicy) {
	fmt.Fprintf(w, "Round: maxDispatches=%d maxParallel=%d deadline=%ds autoMentions=%v agentBroadcast=%v agentPass=%v reportBack=%v maxReportBackWaves=%d\n", p.MaxDispatchesPerRound, p.MaxParallelAgents, p.RoundTimeoutSec, p.AutoAgentMentions, p.AllowAgentBroadcast, p.AllowAgentPass, p.ReportBackOnHandoff, p.MaxReportBackWaves)
	fmt.Fprintf(w, "Memory: autoRoundSummary=%v keepRawRounds=%d autoCompact=%v compactThreshold=%.2f compactEveryRounds=%d\n", p.AutoRoundSummary, p.RoundSummaryKeepRawRounds, p.AutoCompactMembers, p.MemberCompactThreshold, p.MemberCompactEveryRounds)
}

func validateGroupMode(mode string) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case group.DispatchModeParallel, group.DispatchModeSequential, group.DispatchModeIndependent:
		return nil
	}
	return errors.New("expected --mode parallel, independent or sequential")
}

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
