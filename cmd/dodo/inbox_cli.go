package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func runInboxCLI(args []string) (int, error) {
	return runInboxCLIWithGlobals(muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args, defaultMuxCLIEnv())
}

func runInboxCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	globals, args = peelInboxGlobals(globals, args)
	if len(args) == 0 {
		return inboxCmdList(globals, nil, env)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	subArgs := args[1:]
	if !isInboxSubcommand(sub) && strings.HasPrefix(args[0], "-") {
		// Flags may also be written before the subcommand (e.g.
		// `dodo inbox --inbox-file f send ...`). Locate the subcommand and hand
		// the remaining flags to its own flag set instead of silently treating
		// the whole line as `list`.
		if idx := inboxSubcommandIndex(args); idx > 0 {
			sub = strings.ToLower(strings.TrimSpace(args[idx]))
			subArgs = append(append([]string{}, args[:idx]...), args[idx+1:]...)
		}
	}
	switch sub {
	case "help", "-h", "--help":
		printInboxHelp(env.Stdout)
		return 0, nil
	case "list", "ls", "read":
		return inboxCmdList(globals, subArgs, env)
	case "get", "show":
		return inboxCmdGet(globals, subArgs, env)
	case "send", "post", "push":
		return inboxCmdSend(globals, subArgs, env)
	case "ack", "mark-read":
		return inboxCmdAck(globals, subArgs, env)
	case "unack", "mark-unread":
		return inboxCmdUnack(globals, subArgs, env)
	case "delete", "del", "rm":
		return inboxCmdDelete(globals, subArgs, env)
	case "watch", "tail", "follow":
		return inboxCmdWatch(globals, subArgs, env)
	case "clear":
		return inboxCmdClear(globals, subArgs, env)
	case "path":
		return inboxCmdPath(globals, subArgs, env)
	default:
		if strings.HasPrefix(sub, "-") {
			return inboxCmdList(globals, args, env)
		}
		return 1, fmt.Errorf("unknown inbox subcommand %q (run 'dodo inbox help')", sub)
	}
}

// peelInboxGlobals strips leading global flags so `dodo inbox --socket S path`
// behaves exactly like `dodo inbox path --socket S`, matching `dodo mux`.
// Tokens that are not globals (e.g. --inbox-file, -h) stop the peel so the
// subcommand's own flag set can handle them.
func peelInboxGlobals(g muxGlobalOpts, args []string) (muxGlobalOpts, []string) {
	changed := false
	i := 0
	finalize := func(rest []string) (muxGlobalOpts, []string) {
		if changed && strings.TrimSpace(g.ConfigPath) != "" {
			if abs, err := filepath.Abs(g.ConfigPath); err == nil {
				g.ConfigPath = abs
			}
		}
		return g, rest
	}
	for i < len(args) {
		a := args[i]
		needValue := func() (string, bool) {
			if i+1 >= len(args) {
				return "", false
			}
			return args[i+1], true
		}
		switch {
		case a == "--json":
			g.JSON = true
			changed = true
			i++
		case a == "--config" || a == "-config":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.ConfigPath = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--config="):
			g.ConfigPath = strings.TrimPrefix(a, "--config=")
			changed = true
			i++
		case a == "--daemon":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.DaemonID = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--daemon="):
			g.DaemonID = strings.TrimPrefix(a, "--daemon=")
			changed = true
			i++
		case a == "--socket":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.SocketPath = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--socket="):
			g.SocketPath = strings.TrimPrefix(a, "--socket=")
			changed = true
			i++
		case a == "--dir":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.Dir = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--dir="):
			g.Dir = strings.TrimPrefix(a, "--dir=")
			changed = true
			i++
		case a == "-t" || a == "--target":
			v, ok := needValue()
			if !ok {
				return finalize(args[i:])
			}
			g.Target = v
			changed = true
			i += 2
		case strings.HasPrefix(a, "--target="):
			g.Target = strings.TrimPrefix(a, "--target=")
			changed = true
			i++
		default:
			return finalize(args[i:])
		}
	}
	return finalize(nil)
}

func isInboxSubcommandWord(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "help",
		"list", "ls", "read",
		"get", "show",
		"send", "post", "push",
		"ack", "mark-read",
		"unack", "mark-unread",
		"delete", "del", "rm",
		"watch", "tail", "follow",
		"clear", "path":
		return true
	}
	return false
}

func isInboxSubcommand(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "-h", "--help":
		return true
	}
	return isInboxSubcommandWord(s)
}

func inboxFlagTakesValue(flagTok string) bool {
	switch strings.TrimLeft(flagTok, "-") {
	case "inbox-file", "from", "to", "kind", "reader", "since", "limit",
		"workspace", "w", "title", "file", "reply-to", "up-to", "timeout",
		"config", "daemon", "socket", "dir", "t", "target":
		return true
	}
	return false
}

func inboxSubcommandIndex(args []string) int {
	for i := 0; i < len(args); {
		a := args[i]
		if a == "--" {
			return -1
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			if strings.Contains(a, "=") || !inboxFlagTakesValue(a) {
				i++
			} else {
				i += 2
			}
			continue
		}
		if isInboxSubcommandWord(a) {
			return i
		}
		return -1
	}
	return -1
}

func printInboxHelp(w io.Writer) {
	fmt.Fprint(w, `Dodo Inbox CLI — shared multi-harness mailbox for hooks & agent collaboration

Usage:
  dodo inbox <command> [options] [args...]
  dodo mux inbox <command> [options] [args...]

Commands:
  list (ls, read)    List messages in the shared inbox (online via daemon, or offline JSONL fallback)
  get (show)         Fetch a single message by ID (e.g. msg_a7f3c91e4b2d or legacy 1)
  send (post)        Post a message to the shared inbox (broadcast "*" or direct "@claude", "@codex", etc.)
  ack                Mark messages as read for a reader (--reader human|claude|codex|dodo, accepts msg_... or 1)
  unack              Mark specific message ID(s) unread for a reader
  delete (rm)        Delete specific message(s) by ID (e.g. msg_a7f3c91e4b2d)
  watch              Stream incoming inbox.message events live from the Dodo daemon
  clear              Clear inbox messages (current workspace or --all)
  path               Print the persistent JSONL inbox file path ($DODO_INBOX_FILE)

Examples:
  dodo inbox list --unread
  dodo inbox list --to codex --unread --json
  dodo inbox send --from claude --to codex "Auth refactor ready for review"
  dodo inbox ack --reader codex --all
  dodo inbox watch --json
  dodo inbox path
`)
}

func resolveOfflineInboxPath(cfgPath, dirFlag, fileOverride string) string {
	if p := strings.TrimSpace(fileOverride); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv("DODO_INBOX_FILE")); p != "" {
		return p
	}
	root := strings.TrimSpace(dirFlag)
	if root == "" {
		root, _ = os.Getwd()
	}
	cfgDir := ""
	if strings.TrimSpace(cfgPath) != "" {
		cfgDir = filepath.Dir(cfgPath)
	}
	return inbox.DefaultPath(cfgDir, root)
}

// callMuxInbox tries to forward req to a running Dodo daemon.
// It returns (resp, handled, err):
//   - handled == true, err == nil: daemon succeeded and populated resp.
//   - handled == true, err != nil: daemon returned an RPC error (or an explicit
//     --socket/--daemon target failed), so callers MUST surface err rather than
//     silently falling back to offline mode.
//   - handled == false: no live daemon was reachable, so offline JSONL fallback
//     is appropriate.
func callMuxInbox(g muxGlobalOpts, req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, bool, error) {
	explicitDaemon := strings.TrimSpace(g.SocketPath) != "" || strings.TrimSpace(g.DaemonID) != ""
	d, err := resolveMuxDaemon(g)
	if err != nil {
		if explicitDaemon {
			return daemon.MuxInboxResponse{}, true, err
		}
		return daemon.MuxInboxResponse{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var resp daemon.MuxInboxResponse
	if err := daemon.Control(ctx, d.SocketPath, daemon.ActionMuxInbox, req, &resp); err != nil {
		var ce *daemon.ControlError
		if errors.As(err, &ce) || explicitDaemon {
			return daemon.MuxInboxResponse{}, true, err
		}
		var opErr *net.OpError
		if errors.As(err, &opErr) {
			// Stale/unreachable default socket: allow clean offline JSONL fallback.
			return daemon.MuxInboxResponse{}, false, err
		}
		return daemon.MuxInboxResponse{}, true, err
	}
	return resp, true, nil
}

func parseInboxFlags(fs *flag.FlagSet, args []string, out io.Writer) ([]string, bool, error) {
	pos, err := parseInterspersedFlags(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		if out != nil {
			fmt.Fprintf(out, "Usage: dodo %s [options]\n", fs.Name())
			fs.SetOutput(out)
			fs.PrintDefaults()
		}
		return nil, true, nil
	}
	return pos, false, err
}

func inboxCmdList(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	unread := fs.Bool("unread", false, "only show unread messages")
	to := fs.String("to", "", "filter messages addressed to recipient (plus broadcasts)")
	direct := fs.Bool("direct", false, "with --to, only match direct messages (exclude broadcasts)")
	from := fs.String("from", "", "filter by sender")
	kind := fs.String("kind", "", "filter by kind (hook|message|permission|error|done|alert)")
	reader := fs.String("reader", "", "reader identity for unread status (default: --to or human)")
	sinceRaw := fs.String("since", "", "only return messages after this message ID (e.g. msg_a7f3c91e4b2d or numeric sequence)")
	limit := fs.Int("limit", 30, "maximum number of messages to show")
	wsFlag := fs.Int("workspace", 0, "workspace ID to filter (defaults to $DODO_WORKSPACE_ID or target workspace)")
	wsShort := fs.Int("w", 0, "workspace ID to filter")
	allWS := fs.Bool("all", false, "include messages from all workspaces")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	var sinceID uint64
	var sinceRef string
	if raw := strings.TrimSpace(*sinceRaw); raw != "" && raw != "0" {
		code, num, rerr := inbox.ParseMessageRef(raw)
		if rerr != nil {
			return 1, fmt.Errorf("invalid --since %q: %w", raw, rerr)
		}
		sinceRef = code
		sinceID = num
	}
	limitExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "limit" {
			limitExplicit = true
		}
	})
	if *limit < 0 || (limitExplicit && *limit <= 0) {
		return 1, fmt.Errorf("invalid --limit %d: must be >= 1", *limit)
	}
	wsID := resolveWorkspaceIDFlag(*wsFlag, *wsShort)
	if *allWS {
		wsID = 0
	}

	req := daemon.MuxInboxRequest{
		Action:        "list",
		Target:        firstString(g.Target, os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")),
		WorkspaceID:   wsID,
		AllWorkspaces: *allWS,
		From:          *from,
		To:            *to,
		DirectOnly:    *direct,
		Kind:          *kind,
		Reader:        *reader,
		UnreadOnly:    *unread,
		SinceID:       sinceID,
		SinceRef:      sinceRef,
		Limit:         *limit,
	}

	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
			if err != nil {
				return 1, err
			}
			resp = r
		}
	}
	if !resp.OK {
		// Offline JSONL fallback so any harness can inspect the inbox even without a daemon.
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		effSinceID := sinceID
		if effSinceID == 0 && sinceRef != "" {
			rid, rerr := st.ResolveID(sinceRef)
			if rerr != nil {
				return 1, rerr
			}
			effSinceID = rid
		}
		f := inbox.Filter{
			WorkspaceID: wsID,
			SinceID:     effSinceID,
			From:        *from,
			Kind:        *kind,
			Limit:       *limit,
		}
		if *direct && *to != "" {
			f.DirectTo = *to
		} else if *to != "" {
			f.To = *to
		}
		rdr := strings.TrimSpace(*reader)
		if *unread {
			if rdr == "" {
				if *to != "" && *to != "*" {
					rdr = *to
				} else {
					rdr = "human"
				}
			}
			f.UnreadFor = rdr
		}
		if rdr == "" {
			rdr = "human"
		}
		msgs, total, truncated := st.ListWithMeta(f)
		resp = daemon.MuxInboxResponse{
			OK:        true,
			Path:      path,
			Messages:  msgs,
			Total:     total,
			Truncated: truncated,
			Unread:    st.UnreadCount(rdr, wsID),
		}
	}

	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if len(resp.Messages) == 0 {
		fmt.Fprintln(env.Stdout, "(inbox empty)")
		return 0, nil
	}
	checkReader := strings.TrimSpace(*reader)
	if checkReader == "" {
		if *to != "" && *to != "*" {
			checkReader = *to
		} else {
			checkReader = "human"
		}
	}
	for _, m := range resp.Messages {
		mark := " "
		if !m.IsReadBy(checkReader) {
			mark = "*"
		}
		route := m.From
		if !m.IsBroadcast() {
			route += " -> @" + m.To
		}
		paneLbl := ""
		if m.PaneRef != "" {
			paneLbl = " [" + m.PaneRef + "]"
		} else if m.PaneTag != "" {
			paneLbl = " [" + m.PaneTag + "]"
		} else if m.PaneID > 0 {
			paneLbl = fmt.Sprintf(" [p%d]", m.PaneID)
		}
		replyTag := ""
		if rd := m.ReplyDisplayID(); rd != "" {
			replyTag = " ->" + rd
		}
		fmt.Fprintf(env.Stdout, "%s %-16s %s  [%-16s%s] (%s)%s  %s\n",
			mark, m.DisplayID(), m.Timestamp.Local().Format("15:04:05"), route, paneLbl, m.Kind, replyTag, m.Summary())
		if m.Body != "" && m.Body != m.Title {
			fmt.Fprintf(env.Stdout, "        %s\n", strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n        "))
		}
	}
	if resp.Truncated && resp.Total > len(resp.Messages) {
		fmt.Fprintf(env.Stdout, "(showing %d of %d messages; use --limit to see more)\n", len(resp.Messages), resp.Total)
	}
	return 0, nil
}

func inboxCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	from := fs.String("from", "", "sender harness/agent name (e.g. claude, codex, dodo, human)")
	to := fs.String("to", "*", "recipient (* for broadcast, or agent name like claude/codex)")
	kind := fs.String("kind", "message", "message kind (message|hook|permission|error|done|alert)")
	title := fs.String("title", "", "optional concise headline")
	attach := fs.String("file", "", "optional related file path")
	replyToRaw := fs.String("reply-to", "", "optional parent message ID to reply to (e.g. msg_a7f3c91e4b2d)")
	wsFlag := fs.Int("workspace", 0, "workspace ID (defaults to $DODO_WORKSPACE_ID or active workspace)")
	wsShort := fs.Int("w", 0, "workspace ID")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	body := strings.TrimSpace(strings.Join(pos, " "))
	if body == "" && env.Stdin != nil && !isTerminalReader(env.Stdin) {
		if b, readErr := io.ReadAll(io.LimitReader(env.Stdin, 64*1024)); readErr == nil {
			body = strings.TrimSpace(string(b))
		}
	}
	if body == "" && strings.TrimSpace(*title) == "" {
		return 1, errors.New("usage: dodo inbox send [--from <agent>] [--to <target|*>] <message>")
	}
	validKind, kerr := inbox.ValidateKind(*kind)
	if kerr != nil {
		return 1, kerr
	}
	*kind = validKind
	sender := strings.TrimSpace(*from)
	if sender == "" {
		sender = "cli"
	}
	var replyTo uint64
	var replyToRef string
	if strings.TrimSpace(*replyToRaw) != "" {
		code, num, rerr := inbox.ParseMessageRef(*replyToRaw)
		if rerr != nil {
			return 1, rerr
		}
		replyToRef = code
		replyTo = num
	}
	wsID := resolveWorkspaceIDFlag(*wsFlag, *wsShort)

	req := daemon.MuxInboxRequest{
		Action:      "send",
		Target:      firstString(g.Target, os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")),
		WorkspaceID: wsID,
		From:        sender,
		To:          *to,
		Kind:        *kind,
		Title:       *title,
		Body:        body,
		FilePath:    *attach,
		ReplyTo:     replyTo,
		ReplyToRef:  replyToRef,
	}

	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, ok, err := callMuxInbox(g, req); ok {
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
		t := strings.TrimSpace(*title)
		if t == "" {
			t = body
			if nl := strings.IndexByte(t, '\n'); nl >= 0 {
				t = t[:nl]
			}
		}
		saved, err := st.Post(inbox.Message{
			WorkspaceID: wsID,
			ReplyTo:     replyTo,
			ReplyToCode: replyToRef,
			From:        sender,
			To:          *to,
			Kind:        *kind,
			Title:       t,
			Body:        body,
			FilePath:    *attach,
		})
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Message:  &saved,
			Affected: 1,
		}
	}

	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if resp.Message != nil {
		fmt.Fprintf(env.Stdout, "Posted inbox %s (%s -> %s): %s\n",
			resp.Message.DisplayID(), resp.Message.From, resp.Message.To, resp.Message.Summary())
	}
	return 0, nil
}

func inboxCmdAck(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox ack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)

	reader := fs.String("reader", "human", "reader identity (human|claude|codex|gemini|dodo)")
	upToRaw := fs.String("up-to", "", "mark all messages up to and including this message ID as read (e.g. msg_a7f3c91e4b2d or numeric)")
	all := fs.Bool("all", false, "mark all messages as read for reader")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	upToExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "up-to" {
			upToExplicit = true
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
		*all = true
	}

	req := daemon.MuxInboxRequest{
		Action:      "ack",
		Reader:      *reader,
		UpToID:      upToID,
		UpToRef:     upToRef,
		IDs:         ids,
		MessageRefs: refs,
	}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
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
		n, err := st.Ack(*reader, effUpToID, allIDs)
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Affected: n,
			Unread:   st.UnreadCount(*reader, 0),
		}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	fmt.Fprintf(env.Stdout, "Marked %d message(s) read for %s (%d remaining unread)\n", resp.Affected, *reader, resp.Unread)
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
		if r, handled, err := callMuxInbox(g, req); handled {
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
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Message: &msg}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	m := resp.Message
	if m == nil {
		return 1, fmt.Errorf("inbox message %s not found", pos[0])
	}
	fmt.Fprintf(env.Stdout, "%s  %s  [%s -> %s] (%s)\n", m.DisplayID(), m.Timestamp.Local().Format("2006-01-02 15:04:05"), m.From, m.To, m.Kind)
	if rd := m.ReplyDisplayID(); rd != "" {
		fmt.Fprintf(env.Stdout, "Reply-To: %s\n", rd)
	}
	if m.Title != "" {
		fmt.Fprintf(env.Stdout, "Title: %s\n", m.Title)
	}
	if m.Body != "" && m.Body != m.Title {
		fmt.Fprintf(env.Stdout, "\n%s\n", m.Body)
	}
	return 0, nil
}

func inboxCmdUnack(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox unack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	reader := fs.String("reader", "human", "reader identity (human|claude|codex|gemini|dodo)")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(pos) == 0 {
		return 1, errors.New("usage: dodo inbox unack [--reader <name>] <message-id...>")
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
	req := daemon.MuxInboxRequest{Action: "unack", Reader: *reader, IDs: ids, MessageRefs: refs}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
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
		allIDs := append([]uint64(nil), ids...)
		if len(refs) > 0 {
			resolved, rerr := st.ResolveIDs(refs)
			if rerr != nil {
				return 1, rerr
			}
			allIDs = append(allIDs, resolved...)
		}
		n, err := st.Unack(*reader, allIDs)
		if err != nil {
			return 1, err
		}
		resp = daemon.MuxInboxResponse{OK: true, Path: path, Affected: n, Unread: st.UnreadCount(*reader, 0)}
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	fmt.Fprintf(env.Stdout, "Marked %d message(s) unread for %s (%d unread)\n", resp.Affected, *reader, resp.Unread)
	return 0, nil
}

func inboxCmdDelete(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox delete", flag.ContinueOnError)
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
	req := daemon.MuxInboxRequest{Action: "delete", IDs: ids, MessageRefs: refs}
	var resp daemon.MuxInboxResponse
	if *fileOverride == "" {
		if r, handled, err := callMuxInbox(g, req); handled {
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
		allIDs := append([]uint64(nil), ids...)
		if len(refs) > 0 {
			resolved, rerr := st.ResolveIDs(refs)
			if rerr != nil {
				return 1, rerr
			}
			allIDs = append(allIDs, resolved...)
		}
		n, err := st.Delete(allIDs)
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
		if r, ok, err := callMuxInbox(g, req); ok {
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
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	path := ""
	if r, ok, err := callMuxInbox(g, daemon.MuxInboxRequest{Action: "path"}); ok && err == nil && r.Path != "" {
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
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	if _, helped, err := parseInboxFlags(fs, args, env.Stdout); err != nil {
		return 1, err
	} else if helped {
		return 0, nil
	}
	d, err := resolveMuxDaemon(g)
	if err != nil {
		return 1, err
	}
	ctx := context.Background()
	subReq := daemon.MuxSubscribeRequest{
		Kind:  "events",
		Types: []string{"inbox.message"},
	}
	err = daemon.Subscribe(ctx, d.SocketPath, subReq, func(raw json.RawMessage) error {
		if g.JSON {
			fmt.Fprintln(env.Stdout, string(raw))
			return nil
		}
		var ev daemon.MuxEvent
		if json.Unmarshal(raw, &ev) == nil {
			ts := time.UnixMilli(ev.TimestampMs).Local().Format("15:04:05")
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
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	return 0, nil
}
