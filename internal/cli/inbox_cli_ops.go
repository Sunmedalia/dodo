package cli

import (
	"context"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

func inboxCmdMark(g muxGlobalOpts, args []string, env muxCLIEnv, unread bool) (int, error) {
	action := "ack"
	if unread {
		action = "unack"
	}
	fs := flag.NewFlagSet("inbox "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)

	reader := fs.String("reader", "", "required harness, numbered instance or addressed recipient")
	ws := fs.Int("workspace", 0, "workspace ID (0 for all workspaces)")
	short := fs.Int("w", 0, "workspace ID (0 for all workspaces)")
	allWS := fs.Bool("all-workspaces", false, "apply across all workspaces (overrides $DODO_WORKSPACE_ID)")
	upToRaw := fs.String("up-to", "", "change visible messages up to and including this message ID (e.g. msg_a7f3c91e4b2d or numeric)")
	all := fs.Bool("all", false, "change all visible messages for reader")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	upToExplicit := false
	wsExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "up-to" {
			upToExplicit = true
		}
		if f.Name == "w" || f.Name == "workspace" {
			wsExplicit = true
		}
	})
	var upToID uint64
	var upToRef string
	if upToExplicit {
		raw := strings.TrimSpace(*upToRaw)
		if (raw == "" || raw == "0") && !*all {
			return 1, errors.New("invalid --up-to 0: message IDs must be >= 1 (use --all to mark all read)")
		}
		if raw != "" && raw != "0" {
			code, num, rerr := inbox.ParseMessageRef(raw)
			if rerr != nil {
				return 1, fmt.Errorf("invalid --up-to %q: %w", raw, rerr)
			}
			upToRef = code
			upToID = num
		}
	}
	var ids []uint64
	var refs []string
	for _, p := range pos {
		code, n, parseErr := inbox.ParseMessageRef(p)
		if parseErr != nil {
			return 1, parseErr
		}
		if code != "" {
			refs = append(refs, code)
		} else {
			ids = append(ids, n)
		}
	}
	if !*all && upToID == 0 && upToRef == "" && len(ids) == 0 && len(refs) == 0 {
		return 1, fmt.Errorf("inbox %s requires IDs, --up-to or --all", action)
	}

	senderPane := firstString(os.Getenv("DODO_PANE_UID"), os.Getenv("DODO_PANE_REF"))
	effReader := strings.TrimSpace(*reader)
	if effReader == "" {
		if senderPane == "" {
			effReader = strings.TrimSpace(os.Getenv("DODO_WORKER_ID"))
		}
		if effReader == "" && senderPane == "" {
			return 1, errors.New("ack/unack requires an explicit valid --reader (or run inside a Dodo pane)")
		}
	}
	if effReader != "" && !inbox.ValidIdentity(effReader) {
		return 1, errors.New("ack/unack requires an explicit valid --reader")
	}
	if *ws < 0 || *short < 0 {
		return 1, errors.New("invalid workspace ID")
	}
	if *allWS && (*ws > 0 || *short > 0) {
		return 1, errors.New("cannot combine --all-workspaces with -w/--workspace")
	}
	if (*all && (upToExplicit || len(pos) > 0)) || (upToExplicit && len(pos) > 0) {
		return 1, errors.New("choose only one of IDs, --up-to or --all")
	}
	var wsID int
	switch {
	case *allWS:
		wsID = 0
	case wsExplicit:
		wsID = *ws
		if wsID == 0 {
			wsID = *short
		}
	case len(ids) > 0 || len(refs) > 0:
		// Explicit message IDs already identify their target records; do not
		// silently drop cross-workspace IDs via inherited $DODO_WORKSPACE_ID.
		wsID = 0
	default:
		wsID = resolveWorkspaceIDFlag(0, 0)
	}
	req := daemon.MuxInboxRequest{
		Action: action, AllMessages: *all, WorkspaceID: wsID,
		SenderPane:  senderPane,
		Reader:      effReader,
		UpToID:      upToID,
		UpToRef:     upToRef,
		IDs:         ids,
		MessageRefs: refs,
	}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInboxWithEnv(g, req, env); handled {
			if err != nil {
				return 1, err
			}
			resp = r
			if resp.Identity != "" {
				effReader = resp.Identity
			}
		}
	}
	if !resp.OK {
		if effReader == "" {
			effReader = firstString(os.Getenv("DODO_WORKER_ID"), senderPane)
		}
		if !inbox.ValidIdentity(effReader) {
			return 1, errors.New("ack/unack requires an explicit valid --reader")
		}
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		effUpToID := upToID
		if effUpToID == 0 && upToRef != "" {
			rid, rerr := st.ResolveID(upToRef)
			if rerr != nil {
				return 1, rerr
			}
			effUpToID = rid
		}
		allIDs := append([]uint64(nil), ids...)
		if len(refs) > 0 {
			resolved, rerr := st.ResolveIDs(refs)
			if rerr != nil {
				return 1, rerr
			}
			allIDs = append(allIDs, resolved...)
		}
		n, err := st.SetRead(inbox.ReadChange{Reader: effReader, IDs: allIDs, UpTo: effUpToID, WorkspaceID: wsID, Unread: unread, RequireKnown: true})
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Identity: effReader,
			Affected: n,
			Unread:   st.UnreadCount(effReader, wsID),
		}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if unread {
		fmt.Fprintf(env.Stdout, "Marked %d message(s) unread for %s (%d unread)\n", resp.Affected, effReader, resp.Unread)
		return 0, nil
	}
	fmt.Fprintf(env.Stdout, "Marked %d message(s) read for %s (%d remaining unread)\n", resp.Affected, effReader, resp.Unread)
	return 0, nil
}

func inboxCmdGet(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox get", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo inbox get <message-id> (e.g. msg_a7f3c91e4b2d or 1)")
	}
	code, id, err := inbox.ParseMessageRef(pos[0])
	if err != nil {
		return 1, err
	}
	req := daemon.MuxInboxRequest{Action: "get", MessageID: id, MessageRef: code}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInboxWithEnv(g, req, env); handled {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		var msg inbox.Message
		if code != "" {
			msg, err = st.GetByRef(code)
			if err != nil {
				return 1, err
			}
		} else {
			var ok bool
			msg, ok = st.Get(id)
			if !ok {
				return 1, fmt.Errorf("inbox message %s not found", pos[0])
			}
		}
		dto := inboxMsgToDTO(msg)
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Message: &dto}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if resp.Message == nil {
		return 1, fmt.Errorf("inbox message %s not found", pos[0])
	}
	m := dtoToInboxMsg(*resp.Message)
	m.Sanitize()
	fmt.Fprintf(env.Stdout, "%s  %s  [%s -> %s] (%s)\n", m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), m.From, m.To, m.Kind)
	if rd := m.ReplyDisplayID(); rd != "" {
		fmt.Fprintf(env.Stdout, "Reply-To: %s\n", rd)
	}
	if sd := m.SupersedesDisplayID(); sd != "" {
		fmt.Fprintf(env.Stdout, "Supersedes: %s\n", sd)
	}
	if sbd := m.SupersededByDisplayID(); sbd != "" {
		fmt.Fprintf(env.Stdout, "Superseded-By: %s\n", sbd)
	}
	if m.FilePath != "" {
		fmt.Fprintf(env.Stdout, "File: %s\n", m.FilePath)
	}
	if m.Title != "" {
		fmt.Fprintf(env.Stdout, "Title: %s\n", m.Title)
	}
	if m.Body != "" && m.Body != m.Title {
		fmt.Fprintf(env.Stdout, "\n%s\n", m.Body)
	}
	return 0, nil
}

func inboxCmdDelete(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox delete", flag.ContinueOnError)
	skip := fs.Bool("skip-invalid", false, "skip invalid or missing message IDs")
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo inbox delete <message-id...> (e.g. msg_a7f3c91e4b2d)")
	}
	req := daemon.MuxInboxRequest{Action: "delete", MessageRefs: pos, SkipInvalid: *skip}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInboxWithEnv(g, req, env); handled {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		var n int
		var skipped []string
		if *skip {
			n, skipped, err = st.DeleteAvailable(pos)
		} else {
			ids, e := st.ResolveIDs(pos)
			if e != nil {
				return 1, e
			}
			n, err = st.Delete(ids)
		}
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Affected: n, Skipped: skipped}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if len(resp.Skipped) > 0 {
		fmt.Fprintf(env.Stdout, "Skipped %q\n", resp.Skipped)
	}
	fmt.Fprintf(env.Stdout, "Deleted %d inbox message(s)\n", resp.Affected)
	return 0, nil
}

func resolveWorkspaceIDFlag(wsFlag, wsShort int) int {
	if wsFlag > 0 {
		return wsFlag
	}
	if wsShort > 0 {
		return wsShort
	}
	if raw := strings.TrimSpace(os.Getenv("DODO_WORKSPACE_ID")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

func inboxCmdClear(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox clear", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)
	allWS := fs.Bool("all", false, "clear messages across all workspaces")
	wsFlag := fs.Int("workspace", 0, "workspace ID to clear (defaults to $DODO_WORKSPACE_ID or active workspace)")
	wsShort := fs.Int("w", 0, "workspace ID to clear")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	if pos, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	} else if len(pos) > 0 {
		return 1, fmt.Errorf("unexpected argument %q for inbox clear", pos[0])
	}
	wsID := resolveWorkspaceIDFlag(*wsFlag, *wsShort)
	req := daemon.MuxInboxRequest{
		Action:        "clear",
		Target:        firstString(g.Target, os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")),
		WorkspaceID:   wsID,
		AllWorkspaces: *allWS,
	}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInboxWithEnv(g, req, env); ok {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		if !*allWS && wsID <= 0 {
			return 1, errors.New("cannot determine current workspace to clear; specify --workspace <id> or pass --all to clear all workspaces")
		}
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		clearWS := wsID
		if *allWS {
			clearWS = 0
		}
		n, err := st.Clear(clearWS)
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Affected: n}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	fmt.Fprintf(env.Stdout, "Cleared %d inbox message(s)\n", resp.Affected)
	return 0, nil
}

func inboxCmdPath(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox path", flag.ContinueOnError)
	fs.Int("w", 0, "all workspaces share the project inbox file")
	fs.Int("workspace", 0, "all workspaces share the project inbox file")
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	path := ""
	if r, ok, err := callMuxInboxWithEnv(g, daemon.MuxInboxRequest{Action: "path"}, env); ok && err == nil && r.Path != "" {
		path = r.Path
	}
	if path == "" {
		path = resolveOfflineInboxPath(g.ConfigPath, g.Dir, "")
	}
	if g.JSON {
		return 0, json.NewEncoder(env.Stdout).Encode(map[string]any{"ok": true, "path": path})
	}
	fmt.Fprintln(env.Stdout, path)
	return 0, nil
}

func inboxCmdWatch(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox watch", flag.ContinueOnError)
	pane := fs.Bool("for-pane", false, "also match this Dodo pane and its named instance")
	to := fs.String("to", "", "recipient including broadcasts")
	from := fs.String("from", "", "sender")
	kind := fs.String("kind", "", "message kind")
	direct := fs.Bool("direct", false, "direct messages only")
	ws := fs.Int("workspace", 0, "workspace ID")
	short := fs.Int("w", 0, "workspace ID")
	timeout := fs.Duration("timeout", 0, "stop watching after this duration (exit 124 if nothing matched); 0 = forever")
	once := fs.Bool("once", false, "exit after the first matching event")
	events := fs.String("events", "message", "comma-separated event kinds: message,delivered,acked (or all)")
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	if *timeout < 0 {
		return 1, errors.New("invalid --timeout: must be >= 0")
	}
	evTypes, err := parseInboxWatchEvents(*events)
	if err != nil {
		return 1, err
	}
	if *direct && *to == "" {
		return 1, errors.New("--direct requires --to")
	}
	wsID := resolveWorkspaceIDFlag(*ws, *short)
	d, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	uid, ref, instance := "", "", ""
	if *pane {
		uid = inbox.NormalizeRecipient(os.Getenv("DODO_PANE_UID"))
		ref = inbox.NormalizeRecipient(os.Getenv("DODO_PANE_REF"))
		if uid == "" && ref == "" {
			return 1, errors.New("--for-pane requires Dodo pane environment")
		}
		if r, _, e := callMuxInboxWithEnv(g, daemon.MuxInboxRequest{Action: "identity", Target: firstString(uid, ref)}, env); e == nil {
			instance = r.Identity
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if *timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}
	subReq := daemon.MuxSubscribeRequest{
		Kind:  "events",
		Types: evTypes,
	}
	wanted := make(map[string]bool, len(evTypes))
	for _, t := range evTypes {
		wanted[t] = true
	}
	matchedAny := false
	errStopWatch := errors.New("inbox watch: done")
	err = env.client().Subscribe(ctx, d.SocketPath, subReq, func(raw json.RawMessage) error {
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) != nil || !wanted[ev.Type] {
			return nil
		}
		var msg inbox.Message
		var ok bool
		if ev.Type == "inbox.message" {
			msg, ok = matchWatchEvent(ev, wsID, *pane, uid, ref, instance, *to, *from, *kind, *direct)
		} else {
			msg, ok = matchLifecycleEvent(ev, wsID, *pane, uid, ref, instance, *to, *from, *kind)
		}
		if !ok {
			return nil
		}
		matchedAny = true
		if g.JSON {
			fmt.Fprintln(env.Stdout, string(raw))
			if *once {
				return errStopWatch
			}
			return nil
		}
		if ev.Type != "inbox.message" {
			label := strings.TrimPrefix(ev.Type, "inbox.")
			if msg.Code != "" {
				fmt.Fprintf(env.Stdout, "%s  %s %s by %s  %s\n", time.UnixMilli(ev.TimestampMs).UTC().Format(time.RFC3339), label, msg.Code, msg.RecipientName, msg.Title)
			} else {
				fmt.Fprintf(env.Stdout, "%s  %s by %s  %s\n", time.UnixMilli(ev.TimestampMs).UTC().Format(time.RFC3339), label, msg.RecipientName, msg.Title)
			}
			if *once {
				return errStopWatch
			}
			return nil
		}
		ev.PaneRef, ev.Detail, ev.Text = msg.PaneRef, msg.Event, msg.Title
		if f, ok := env.Stdout.(*os.File); ok && isTerminalReader(f) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
			color := "36"
			switch msg.Kind {
			case "permission", "blocked", "alert":
				color = "33"
			case "error", "worker_failed":
				color = "31"
			case "done", "worker_done":
				color = "32"
			}
			ev.Detail = "\x1b[" + color + "m" + ev.Detail + "\x1b[0m"
		}
		ts := time.UnixMilli(ev.TimestampMs).UTC().Format(time.RFC3339)
		loc := ev.PaneRef
		if loc == "" && ev.PaneID > 0 {
			if ev.WorkspaceID > 0 {
				loc = fmt.Sprintf("w%d:p%d", ev.WorkspaceID, ev.PaneID)
			} else {
				loc = fmt.Sprintf("p%d", ev.PaneID)
			}
		}
		if loc == "" {
			loc = ev.WorkspaceRef
			if loc == "" && ev.WorkspaceID > 0 {
				loc = fmt.Sprintf("w%d", ev.WorkspaceID)
			}
		}
		if loc != "" {
			fmt.Fprintf(env.Stdout, "%s  [%s] %s  %s\n", ts, loc, ev.Detail, ev.Text)
		} else {
			fmt.Fprintf(env.Stdout, "%s  %s  %s\n", ts, ev.Detail, ev.Text)
		}
		if *once {
			return errStopWatch
		}
		return nil
	})
	if errors.Is(err, errStopWatch) {
		return 0, nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// Real --timeout expiry (Subscribe returns nil or DeadlineExceeded).
		if matchedAny {
			return 0, nil
		}
		return 124, nil
	}
	if err != nil {
		return 1, err
	}
	if *timeout > 0 || *once {
		// The daemon closed the stream (restart/shutdown) before the timeout
		// or the first match: that is an error, not a timeout.
		return 1, errors.New("inbox watch: daemon closed the event stream")
	}
	return 0, nil
}

func parseInboxWatchEvents(spec string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, part := range strings.Split(spec, ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "", "message", "messages":
			add("inbox.message")
		case "delivered", "delivery":
			add("inbox.delivered")
		case "acked", "ack":
			add("inbox.acked")
		case "all":
			add("inbox.message")
			add("inbox.delivered")
			add("inbox.acked")
		default:
			return nil, fmt.Errorf("invalid --events %q (expected message, delivered, acked or all)", part)
		}
	}
	return out, nil
}

// matchLifecycleEvent filters inbox.delivered / inbox.acked events. For these,
// --to (and --for-pane) select the reader that received or acknowledged mail;
// they are never treated as broadcasts. Returned fields are sanitized.
func matchLifecycleEvent(ev daemon.MuxEvent, wsID int, pane bool, uid, ref, instance, to, from, kind string) (inbox.Message, bool) {
	if wsID > 0 && ev.WorkspaceID > 0 && ev.WorkspaceID != wsID {
		return inbox.Message{}, false
	}
	msg := inbox.Message{Code: ev.InboxID, From: ev.InboxFrom, To: ev.InboxTo, Kind: ev.InboxKind, RecipientName: ev.InboxRecipient, RecipientRef: ev.InboxRef, Title: ev.Text}
	msg.Sanitize()
	who := inbox.NormalizeRecipient(msg.RecipientName)
	// Pane-keyed state (unnamed panes) is reported under the pane UID; also
	// accept the pane's scoped ref.
	isWho := func(name string) bool {
		name = inbox.NormalizeRecipient(name)
		if name == "" {
			return false
		}
		if name == who {
			return true
		}
		return inbox.IsPaneAddress(who) && (name == inbox.NormalizeRecipient(msg.To) || name == inbox.NormalizeRecipient(msg.RecipientRef))
	}
	if to != "" && !isWho(to) {
		return inbox.Message{}, false
	}
	if pane {
		mine := isWho(instance) || isWho(uid) || isWho(ref)
		if !mine {
			return inbox.Message{}, false
		}
	}
	if from != "" && inbox.NormalizeRecipient(msg.From) != inbox.NormalizeRecipient(from) {
		return inbox.Message{}, false
	}
	if kind != "" && !strings.EqualFold(msg.Kind, kind) {
		return inbox.Message{}, false
	}
	return msg, true
}

func matchWatchEvent(ev daemon.MuxEvent, wsID int, pane bool, uid, ref, instance, to, from, kind string, direct bool) (inbox.Message, bool) {
	if wsID > 0 && ev.WorkspaceID > 0 && ev.WorkspaceID != wsID {
		return inbox.Message{}, false
	}
	msg := inbox.Message{From: ev.InboxFrom, To: ev.InboxTo, Kind: ev.InboxKind, RecipientName: ev.InboxRecipient, RecipientRef: ev.InboxRef, Title: ev.Text, Event: ev.Detail, PaneRef: ev.PaneRef}
	if msg.Kind == "" {
		if i := strings.LastIndex(ev.Detail, ":"); i >= 0 {
			msg.Kind = ev.Detail[i+1:]
			msg.From, msg.To, _ = strings.Cut(ev.Detail[:i], "->")
		}
	}
	msg.Sanitize()
	match := to == "" || msg.MatchesRecipient(to)
	if pane && !msg.IsBroadcast() {
		match = (instance != "" && msg.IsDirectTo(instance)) || (to != "" && msg.IsDirectTo(to))
		if inbox.IsPaneAddress(msg.To) {
			toNorm := inbox.NormalizeRecipient(msg.To)
			refNorm := inbox.NormalizeRecipient(msg.RecipientRef)
			match = (uid != "" && toNorm == uid) || (ref != "" && (toNorm == ref || refNorm == ref))
		}
	}
	if !match || (direct && msg.IsBroadcast()) || (from != "" && inbox.NormalizeRecipient(msg.From) != inbox.NormalizeRecipient(from)) || (kind != "" && !strings.EqualFold(msg.Kind, kind)) {
		return inbox.Message{}, false
	}
	return msg, true
}
