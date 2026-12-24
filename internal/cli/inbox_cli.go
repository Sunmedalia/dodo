package cli

import (
	"context"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func runInboxCLI(args []string) (int, error) {
	return runInboxCLIWithGlobals(muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args, defaultMuxCLIEnv())
}

func runInboxCLIWithGlobals(globals muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	globals, args = peelInboxGlobals(globals, args)
	if len(args) == 0 {
		return inboxCmdList(globals, nil, env, false, false)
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
	case "unread":
		return inboxCmdList(globals, append(subArgs, "--unread"), env, false, true)
	case "count", "status":
		return inboxCmdList(globals, subArgs, env, true, true)
	case "list", "ls", "read":
		return inboxCmdList(globals, subArgs, env, false, false)
	case "get", "show":
		return inboxCmdGet(globals, subArgs, env)
	case "send", "post", "push":
		return inboxCmdSend(globals, subArgs, env)
	case "ack", "mark-read":
		return inboxCmdMark(globals, subArgs, env, false)
	case "unack", "mark-unread":
		return inboxCmdMark(globals, subArgs, env, true)
	case "delete", "del", "rm":
		return inboxCmdDelete(globals, subArgs, env)
	case "watch", "tail", "follow":
		return inboxCmdWatch(globals, subArgs, env)
	case "clear":
		return inboxCmdClear(globals, subArgs, env)
	case "delivery", "delivery-status":
		return inboxCmdDelivery(globals, subArgs, env)
	case "pending-retries", "retries":
		return inboxCmdPendingRetries(globals, subArgs, env)
	case "retry-schedule", "retry":
		return inboxCmdRetrySchedule(globals, subArgs, env)
	case "complete":
		return inboxCmdComplete(globals, subArgs, env)
	case "path":
		return inboxCmdPath(globals, subArgs, env)
	default:
		if strings.HasPrefix(sub, "-") {
			return inboxCmdList(globals, args, env, false, false)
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
		"list", "ls", "read", "count", "unread", "status",
		"get", "show",
		"send", "post", "push",
		"ack", "mark-read",
		"unack", "mark-unread",
		"delete", "del", "rm",
		"watch", "tail", "follow",
		"delivery", "delivery-status",
		"pending-retries", "retries",
		"retry-schedule", "retry",
		"complete",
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
		"workspace", "w", "title", "body-file", "file", "reply-to", "supersedes", "up-to", "timeout", "events",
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
  unread             List unread messages (excludes broadcasts for named recipients unless --include-broadcasts)
  count, status      Count unread messages (excludes broadcasts for named recipients unless --include-broadcasts)
  ack, unack         Require --reader NAME and IDs, --up-to ID or --all. Use -w ID for workspace.
  delete (rm)        Delete IDs atomically, or use --skip-invalid for partial success
  watch              Stream live events [--to NAME] [--direct] [--from NAME] [--kind KIND] [-w ID]
                     [--events message,delivered,acked|all] [--once] [--timeout DUR] (exit 124 on timeout)

Filters and input:
  list [--all | -w ID] [--to NAME] [--direct | --include-broadcasts] [--include-superseded]
       [--reader NAME] [--unread] [--from NAME] [--kind KIND] [--since ID] [--limit N] [--json]
  * marks unread. Blank means read. Dates are UTC. Default limit 30 (also for unread; "total" has the full count).
  --json always includes messages ([] when empty), total, unread and truncated; unread uses the same filters.
  send [--from NAME] [--to NAME | -t PANE] [--title TITLE] [--file PATH] [--reply-to ID] [--supersedes ID]
       [TEXT | - | --stdin | --body-file PATH] (title 160 bytes, body 4096 bytes)
       [--wait-reply [--timeout DUR]]  block until a --reply-to answer arrives (exit 124 on timeout)
  Send warns when the recipient has no agent hook (no auto-delivery; it must poll 'dodo inbox unread').
  Unacked direct mail is re-injected at turn start every 5m, at most 3 times ([injected n/3] in list).
  Sender labels are not authenticated. Use --reader human only for the operator.
  One JSONL file per project. -w scopes records within it.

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
	return callMuxInboxWithEnv(g, req, defaultMuxCLIEnv())
}

func callMuxInboxWithEnv(g muxGlobalOpts, req daemon.MuxInboxRequest, env muxCLIEnv) (daemon.MuxInboxResponse, bool, error) {
	explicitDaemon := strings.TrimSpace(g.SocketPath) != "" || strings.TrimSpace(g.DaemonID) != ""
	d, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		if explicitDaemon {
			return daemon.MuxInboxResponse{}, true, err
		}
		return daemon.MuxInboxResponse{}, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Old daemons silently ignore workspace and recipient limits on bulk
	// mutations. Use distinct actions so unsupported requests fail closed.
	if req.Action == "ack" || req.Action == "unack" {
		req.Action = "scoped-" + req.Action
	}
	var resp daemon.MuxInboxResponse
	if err := env.client().Control(ctx, d.SocketPath, daemon.ActionMuxInbox, req, &resp); err != nil {
		var ce *daemon.ControlError
		if strings.HasPrefix(req.Action, "scoped-") && strings.Contains(err.Error(), "unknown inbox action") {
			return daemon.MuxInboxResponse{}, true, errors.New("restart this project's Dodo daemon to enable recipient-scoped ack/unack")
		}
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

func inboxCmdList(g muxGlobalOpts, args []string, env muxCLIEnv, countOnly, defaultDirectForAgent bool) (int, error) {
	fs := flag.NewFlagSet("inbox list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	unread := fs.Bool("unread", false, "only show unread messages")
	to := fs.String("to", "", "filter messages addressed to recipient (plus broadcasts unless --direct or unread/count)")
	direct := fs.Bool("direct", false, "with --to, only match direct messages (exclude broadcasts)")
	includeBroadcasts := fs.Bool("include-broadcasts", false, "include broadcast (*) messages in unread/count for a specific recipient")
	includeSuperseded := fs.Bool("include-superseded", false, "include older messages replaced via --supersedes")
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
	if countOnly {
		*unread = true
	}
	if *direct && *includeBroadcasts {
		return 1, errors.New("cannot combine --direct with --include-broadcasts")
	}
	if *direct && *to == "" {
		return 1, errors.New("--direct requires --to")
	}
	if *reader == "" && *to != "" && *to != "*" {
		*reader = *to
	}
	if *unread && *reader != "" && inbox.NormalizeRecipient(*reader) != "human" && *to == "" {
		*to = *reader
	}
	if defaultDirectForAgent && !*includeBroadcasts && !*direct && *to != "" && *to != "*" && inbox.NormalizeRecipient(*to) != "human" {
		*direct = true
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
		Action:            "list",
		Target:            firstString(g.Target, os.Getenv("DODO_PANE_REF"), os.Getenv("DODO_PANE_UID")),
		WorkspaceID:       wsID,
		AllWorkspaces:     *allWS,
		From:              *from,
		To:                *to,
		DirectOnly:        *direct,
		IncludeSuperseded: *includeSuperseded,
		Kind:              *kind,
		Reader:            *reader,
		UnreadOnly:        *unread,
		SinceID:           sinceID,
		SinceRef:          sinceRef,
		Limit:             *limit,
	}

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
			WorkspaceID:       wsID,
			SinceID:           effSinceID,
			From:              *from,
			Kind:              *kind,
			IncludeSuperseded: *includeSuperseded,
			Limit:             *limit,
		}
		if *direct && *to != "" {
			f.DirectTo = *to
		} else if *to != "" {
			f.To = *to
		}
		rdr := strings.TrimSpace(*reader)
		if rdr == "" {
			if *to != "" && *to != "*" {
				rdr = *to
			} else {
				rdr = "human"
			}
		}
		if *unread {
			f.UnreadFor = rdr
		}
		msgs, total, truncated := st.ListWithMeta(f)
		// `unread` uses exactly the same scope as the listing (minus --limit),
		// so it always agrees with `inbox count`.
		uf := f
		uf.Limit, uf.UnreadFor, uf.IncludeSuperseded = 0, rdr, false
		if uf.To == "" && uf.DirectTo == "" && inbox.NormalizeRecipient(rdr) != "human" {
			uf.To = rdr
		}
		_, unreadTotal, _ := st.ListWithMeta(uf)
		resp = daemon.MuxInboxResponse{
			OK:        true,
			Path:      path,
			Messages:  inboxMsgsToDTO(msgs),
			Total:     total,
			Truncated: truncated,
			Unread:    unreadTotal,
		}
	}

	if countOnly {
		if g.JSON {
			return 0, json.NewEncoder(env.Stdout).Encode(map[string]any{"unread": resp.Total})
		}
		fmt.Fprintln(env.Stdout, resp.Total)
		return 0, nil
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(newInboxListJSON(resp))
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
	if resp.Truncated && resp.Total > len(resp.Messages) {
		fmt.Fprintf(env.Stdout, "(showing %d of %d messages; use --limit to see more)\n", len(resp.Messages), resp.Total)
	}
	paneAliases := []string{
		inbox.NormalizeRecipient(g.Target),
		inbox.NormalizeRecipient(os.Getenv("DODO_PANE_UID")),
		inbox.NormalizeRecipient(os.Getenv("DODO_PANE_REF")),
	}
	matchesSelfPane := func(m inbox.Message) bool {
		if !inbox.IsPaneAddress(m.To) || m.RecipientName != "" {
			return false
		}
		for _, a := range paneAliases {
			if a != "" && m.IsDirectTo(a) {
				return true
			}
		}
		return false
	}
	for _, raw := range resp.Messages {
		m := dtoToInboxMsg(raw)
		m.Sanitize()
		mark := " "
		if (inbox.NormalizeRecipient(checkReader) == "human" || m.MatchesRecipient(checkReader)) && !m.IsReadBy(checkReader) {
			mark = "*"
		} else if matchesSelfPane(m) && !m.IsReadBy(m.To) {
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
		if sd := m.SupersedesDisplayID(); sd != "" {
			replyTag += " [replaces " + sd + "]"
		}
		if sbd := m.SupersededByDisplayID(); sbd != "" {
			replyTag += " [superseded by " + sbd + "]"
		}
		if n := m.MaxInjections(); n > 0 {
			replyTag += fmt.Sprintf(" [injected %d/%d]", n, inbox.DefaultMaxInjections)
		}
		if m.Expired {
			mark = " "
			replyTag += " [expired: " + firstString(m.ExpiredReason, "recipient gone") + "]"
		}
		fmt.Fprintf(env.Stdout, "%s %-16s %s  [%-16s%s] (%s)%s  %s\n",
			mark, m.DisplayID(), m.Timestamp.UTC().Format(time.RFC3339), route, paneLbl, m.Kind, replyTag, m.Summary())
		if m.FilePath != "" {
			fmt.Fprintf(env.Stdout, "        File: %s\n", m.FilePath)
		}
		if m.Body != "" && m.Body != m.Title {
			fmt.Fprintf(env.Stdout, "        %s\n", strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n        "))
		}
	}
	return 0, nil
}
