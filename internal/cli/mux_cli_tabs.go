package cli

import (
	"context"
	"dodo/internal/daemon"
	"errors"
	"flag"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

func muxCmdNewTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux new-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, kind, title, agent string
	fs.StringVar(&agent, "agent", "", "launch a hooked CLI agent (e.g. pi)")
	var detach bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&kind, "k", "", "initial pane kind: agent|terminal|files|diff")
	fs.StringVar(&kind, "kind", "", "initial pane kind: agent|terminal|files|diff")
	fs.StringVar(&title, "title", "", "tab title")
	fs.StringVar(&title, "n", "", "tab title")
	fs.BoolVar(&detach, "d", false, "do not focus the newly created tab")
	fs.BoolVar(&detach, "detach", false, "do not focus the newly created tab")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if title == "" && len(posArgs) > 0 {
		title = posArgs[0]
	}
	focus := !detach
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if kind == "" {
		kind = "agent"
		if agent != "" {
			kind = "terminal"
		}
	}
	var resp daemon.MuxNewTabResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxNewTab, daemon.MuxNewTabRequest{
		Agent:     agent,
		Workspace: ws,
		Kind:      kind,
		Title:     title,
		Focus:     &focus,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	tabRef := resp.Tab.Ref
	if tabRef == "" {
		tabRef = fmt.Sprintf("t%d", resp.Tab.ID)
	}
	paneRef := resp.Pane.Ref
	if paneRef == "" {
		paneRef = fmt.Sprintf("p%d", resp.Pane.PaneID)
	}
	fmt.Fprintf(env.Stdout, "%s (%s)\n", tabRef, paneRef)
	return 0, nil
}

func muxCmdListTabs(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux list-tabs", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxListTabsResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxListTabs, daemon.MuxListTabsRequest{
		Workspace: ws,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "TAB\tUID\tINDEX\tTITLE\tPANES\tHIDDEN\tACTIVE_PANE")
	for _, tb := range resp.Tabs {
		idStr := tb.Ref
		if idStr == "" {
			idStr = fmt.Sprintf("w%d:t%d", tb.WorkspaceID, tb.ID)
		}
		if tb.Active {
			idStr += "*"
		}
		tbUID := tb.UID
		if tbUID == "" {
			tbUID = "-"
		}
		activePaneRef := tb.ActivePaneRef
		if activePaneRef == "" {
			if tb.ActivePaneID > 0 {
				activePaneRef = fmt.Sprintf("w%d:t%d:p%d", tb.WorkspaceID, tb.ID, tb.ActivePaneID)
			} else {
				activePaneRef = "-"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%d\t%d\t%s\n", idStr, tbUID, tb.Index, tb.Title, tb.PaneCount, tb.HiddenCount, activePaneRef)
	}
	return 0, tw.Flush()
}

func muxCmdSwitchTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux switch-tab", flag.ContinueOnError)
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
		return 1, errors.New("switch-tab requires a tab spec (t<N>, w<N>:t<N>, tb_<hex>, title, next, or prev)")
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxSwitchTab, daemon.MuxSwitchTabRequest{
		Workspace: ws,
		Tab:       posArgs[0],
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenameTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var ws, tab string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab (defaults to active tab)")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if tab == "" && len(posArgs) >= 2 && looksLikeTabSpec(posArgs[0]) {
		tab = posArgs[0]
		posArgs = posArgs[1:]
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxRenameTab, daemon.MuxRenameRequest{
		Workspace: ws,
		Tab:       tab,
		Title:     title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdKillTab(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux kill-tab", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ws, tab string
	var force bool
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	fs.StringVar(&tab, "tab", "", "target tab (defaults to active tab)")
	fs.BoolVar(&force, "f", false, "force close tab with busy agents/terminals")
	fs.BoolVar(&force, "force", false, "force close tab with busy agents/terminals")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if tab != "" && g.Target != "" && tab != g.Target {
		return 1, errors.New("use either -t/--target or --tab")
	}
	if tab == "" {
		// -t accepts a tab ref (w1:t2 / t2) or tab UID directly; any other
		// target (pane ref, pane UID, term, agent, w1:term, ...) is resolved
		// by the daemon to the tab containing that pane.
		tab = paneRefToTabRef(g.Target)
	}
	if tab == "" && len(posArgs) > 0 {
		tab = posArgs[0]
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if g.Target != "" && tab == strings.TrimSpace(g.Target) && !isTabTarget(tab) {
		resolved, err := resolvePaneTabRefWithEnv(ctx, rd.SocketPath, ws, tab, env)
		if err != nil {
			return 1, err
		}
		tab = resolved
	}
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxKillTab, daemon.MuxKillTabRequest{
		Workspace: ws,
		Tab:       tab,
		Force:     force,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenameWorkspace(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-workspace", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	var ws string
	fs.StringVar(&ws, "w", "", "target workspace")
	fs.StringVar(&ws, "workspace", "", "target workspace")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if ws == "" {
		ws = g.Target
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxRenameWorkspace, daemon.MuxRenameRequest{
		Workspace: ws,
		Title:     title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func muxCmdRenamePane(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux rename-pane", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if g.Target == "" && len(posArgs) >= 2 && looksLikePaneTargetSpec(posArgs[0]) {
		g.Target = posArgs[0]
		posArgs = posArgs[1:]
	}
	title := strings.Join(posArgs, " ")
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var resp daemon.MuxOKResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxRenamePane, daemon.MuxRenameRequest{
		Target: effectivePaneTarget(g.Target, rd),
		Title:  title,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	return 0, nil
}

func isPositivePrefixedDigits(s string, prefix byte) bool {
	if len(s) < 2 {
		return false
	}
	if s[0] != prefix && s[0] != prefix-('a'-'A') {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(s[1:])
	return err == nil && n > 0
}

func looksLikeTabSpec(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if low == "active" || low == "next" || low == "prev" || low == "previous" {
		return true
	}
	if daemon.ValidEntityUID(s, daemon.UIDPrefixTab) {
		return true
	}
	if ref, ok := daemon.ParseScopedRef(s); ok && ref.Kind == daemon.ScopedRefTab {
		return true
	}
	return isPositivePrefixedDigits(s, 't')
}

func looksLikePaneTargetSpec(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "uid:") {
		return daemon.ValidEntityUID(strings.TrimSpace(s[4:]), daemon.UIDPrefixPane)
	}
	if strings.HasPrefix(low, "ref:") {
		ref, ok := daemon.ParseScopedRef(strings.TrimSpace(s[4:]))
		return ok && ref.Kind == daemon.ScopedRefPane
	}
	if daemon.ValidEntityUID(s, daemon.UIDPrefixPane) {
		return true
	}
	if ref, ok := daemon.ParseScopedRef(s); ok && ref.Kind == daemon.ScopedRefPane {
		return true
	}
	if colon := strings.IndexByte(s, ':'); colon > 0 && colon < len(s)-1 {
		wsPart := strings.TrimSpace(s[:colon])
		if wsPart == "" || strings.ContainsAny(wsPart, " \t") {
			return false
		}
		rest := strings.TrimSpace(s[colon+1:])
		if daemon.ValidEntityUID(rest, daemon.UIDPrefixPane) || isPositivePrefixedDigits(rest, 'p') {
			return true
		}
		if subColon := strings.IndexByte(rest, ':'); subColon > 0 && subColon < len(rest)-1 {
			tPart := strings.TrimSpace(rest[:subColon])
			pPart := strings.TrimSpace(rest[subColon+1:])
			tOK := daemon.ValidEntityUID(tPart, daemon.UIDPrefixTab) || isPositivePrefixedDigits(tPart, 't')
			pOK := daemon.ValidEntityUID(pPart, daemon.UIDPrefixPane) || isPositivePrefixedDigits(pPart, 'p')
			if tOK && pOK {
				return true
			}
		}
	}
	return false
}

var paneRefTabPrefix = regexp.MustCompile(`^(w[0-9]+:t[0-9]+):p[0-9]+$`)

// paneRefToTabRef maps a scoped pane ref (w1:t2:p3) to its tab ref (w1:t2);
// any other target is returned unchanged.
func paneRefToTabRef(target string) string {
	t := strings.TrimSpace(target)
	if m := paneRefTabPrefix.FindStringSubmatch(strings.ToLower(t)); m != nil {
		return m[1]
	}
	return t
}

var tabTargetRef = regexp.MustCompile(`^(w[0-9]+:)?t[0-9]+$`)

// isTabTarget reports whether target already names a tab (scoped/unscoped tab
// ref or tab UID) rather than a pane target that must be resolved.
func isTabTarget(target string) bool {
	t := strings.ToLower(strings.TrimSpace(target))
	return strings.HasPrefix(t, "tb_") || tabTargetRef.MatchString(t)
}

// resolvePaneTabRef asks the daemon to resolve any pane target (pane ref,
// pane UID, term, agent, w1:term, ...) with the same rules as other mux
// subcommands, and returns the ref of the tab containing it.
func resolvePaneTabRef(ctx context.Context, sock, wsFilter, target string) (string, error) {
	return resolvePaneTabRefWithEnv(ctx, sock, wsFilter, target, defaultMuxCLIEnv())
}

func resolvePaneTabRefWithEnv(ctx context.Context, sock, wsFilter, target string, env muxCLIEnv) (string, error) {
	t := strings.TrimSpace(target)
	if wsFilter != "" && !strings.Contains(t, ":") && !strings.HasPrefix(strings.ToLower(t), "pn_") {
		t = wsFilter + ":" + t
	}
	var cap daemon.MuxCaptureResponse
	if err := env.client().Control(ctx, sock, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{Target: t, LastLines: 1}, &cap); err != nil {
		return "", fmt.Errorf("resolve -t %s: %w", target, err)
	}
	if cap.TabRef == "" {
		return "", fmt.Errorf("resolve -t %s: daemon returned no tab", target)
	}
	return cap.TabRef, nil
}
