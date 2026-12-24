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
	"strings"
	"time"
)

func inboxCmdSend(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonMuxFlags(fs, &g)
	bindTargetMuxFlag(fs, &g)

	from := fs.String("from", "", "sender harness/agent name (e.g. claude, codex, dodo, human)")
	stdin := fs.Bool("stdin", false, "read message from stdin")
	bodyFile := fs.String("body-file", "", "read message from a UTF-8 text file")
	to := fs.String("to", "", "recipient (* for broadcast, or agent name like claude/codex)")
	kind := fs.String("kind", "message", "message kind (message|hook|permission|error|done|alert)")
	title := fs.String("title", "", "optional concise headline")
	attach := fs.String("file", "", "optional related file path")
	replyToRaw := fs.String("reply-to", "", "optional parent message ID to reply to (e.g. msg_a7f3c91e4b2d)")
	supersedesRaw := fs.String("supersedes", "", "optional older message ID replaced by this message (collapses old message in list/unread)")
	wsFlag := fs.Int("workspace", 0, "workspace ID (defaults to $DODO_WORKSPACE_ID or active workspace)")
	wsShort := fs.Int("w", 0, "workspace ID")
	fileOverride := fs.String("inbox-file", "", "override JSONL inbox file path (offline mode)")
	waitReply := fs.Bool("wait-reply", false, "after sending, block until a reply (--reply-to this message) arrives")
	waitTimeout := fs.Duration("timeout", 0, "with --wait-reply: give up after this duration (exit 124); 0 waits forever")

	pos, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if *waitTimeout < 0 {
		return 1, errors.New("invalid --timeout: must be >= 0")
	}
	if *waitTimeout > 0 && !*waitReply {
		return 1, errors.New("--timeout requires --wait-reply")
	}
	if g.Target != "" && *to != "" {
		return 1, errors.New("use either -t or --to")
	}
	if g.Target != "" && !inbox.IsPaneAddress(g.Target) {
		return 1, errors.New("inbox -t requires a pane ref or UID")
	}
	if g.Target != "" {
		*to = g.Target
	}
	if *to == "" {
		*to = "*"
	}
	if !inbox.ValidIdentity(*to) && *to != "*" {
		return 1, fmt.Errorf("invalid recipient %q", *to)
	}
	if *from != "" && !inbox.ValidIdentity(*from) {
		return 1, fmt.Errorf("invalid sender %q", *from)
	}
	if (*stdin && *bodyFile != "") || ((*stdin || *bodyFile != "") && len(pos) > 0) {
		return 1, errors.New("choose one of text, -, --stdin or --body-file")
	}
	body := strings.Join(pos, " ")
	var input io.Reader
	if *bodyFile != "" {
		f, e := os.Open(*bodyFile)
		if e != nil {
			return 1, e
		}
		defer f.Close()
		input = f
	} else if *stdin || (len(pos) == 1 && body == "-") || (len(pos) == 0 && env.Stdin != nil && !isTerminalReader(env.Stdin)) {
		if env.Stdin == nil {
			return 1, errors.New("stdin unavailable")
		}
		input = env.Stdin
	}
	if input != nil {
		b, e := io.ReadAll(io.LimitReader(input, 4097))
		if e != nil {
			return 1, e
		}
		body = string(b)
	}
	if err := inbox.ValidateContent(*title, body); err != nil {
		return 1, err
	}
	body = strings.TrimSpace(body)
	if input == nil && env.Stderr != nil && strings.Count(body, "`")%2 == 1 {
		fmt.Fprintln(env.Stderr, "Warning: unmatched backtick in message body; prefer `--stdin <<'EOF'` or `--body-file` to avoid shell quoting/expansion issues.")
	}
	if *attach != "" {
		if inbox.HasUnsafeText(*attach) {
			return 1, errors.New("invalid control character in file path")
		}
		info, e := os.Stat(*attach)
		if e != nil {
			return 1, e
		}
		if !info.Mode().IsRegular() {
			return 1, errors.New("--file requires a regular file")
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
	senderPane := firstString(os.Getenv("DODO_PANE_UID"), os.Getenv("DODO_PANE_REF"))
	sender := strings.TrimSpace(*from)
	if sender == "" && senderPane == "" {
		sender = firstString(os.Getenv("DODO_WORKER_ID"), "cli")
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
	var supersedes uint64
	var supersedesRef string
	if strings.TrimSpace(*supersedesRaw) != "" {
		code, num, serr := inbox.ParseMessageRef(*supersedesRaw)
		if serr != nil {
			return 1, serr
		}
		supersedesRef = code
		supersedes = num
	}
	wsExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "w" || f.Name == "workspace" {
			wsExplicit = true
		}
	})
	var wsID int
	if wsExplicit {
		if *wsFlag < 0 || *wsShort < 0 {
			return 1, errors.New("invalid workspace ID")
		}
		wsID = *wsFlag
		if wsID == 0 {
			wsID = *wsShort
		}
	} else if !inbox.IsPaneAddress(*to) {
		wsID = resolveWorkspaceIDFlag(0, 0)
	}

	req := daemon.MuxInboxRequest{
		Action:        "send",
		SenderPane:    senderPane,
		Target:        g.Target,
		WorkspaceID:   wsID,
		From:          sender,
		To:            *to,
		Kind:          *kind,
		Title:         *title,
		Body:          body,
		FilePath:      *attach,
		ReplyTo:       replyTo,
		ReplyToRef:    replyToRef,
		Supersedes:    supersedes,
		SupersedesRef: supersedesRef,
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
		path := resolveOfflineInboxPath(g.ConfigPath, g.Dir, *fileOverride)
		st, err := inbox.Open(path, inbox.DefaultMaxMessages)
		if err != nil {
			return 1, err
		}
		if sender == "" {
			sender = firstString(os.Getenv("DODO_WORKER_ID"), senderPane, "cli")
		}
		t := strings.TrimSpace(*title)
		if t == "" {
			t = body
			if nl := strings.IndexByte(t, '\n'); nl >= 0 {
				t = t[:nl]
			}
		}
		saved, err := st.Post(inbox.Message{
			WorkspaceID:    wsID,
			PaneRef:        strings.TrimSpace(os.Getenv("DODO_PANE_REF")),
			ReplyTo:        replyTo,
			ReplyToCode:    replyToRef,
			Supersedes:     supersedes,
			SupersedesCode: supersedesRef,
			From:           sender,
			To:             *to,
			Kind:           *kind,
			Title:          t,
			Body:           body,
			FilePath:       *attach,
		})
		if err != nil {
			return 1, err
		}
		dto := inboxMsgToDTO(saved)
		resp = daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Message:  &dto,
			Affected: 1,
		}
	}

	if resp.Warning != "" && env.Stderr != nil {
		fmt.Fprintln(env.Stderr, "Warning: "+resp.Warning)
	}
	if *waitReply {
		if resp.Message == nil {
			return 1, errors.New("--wait-reply: daemon did not return the posted message")
		}
		sentMsg := dtoToInboxMsg(*resp.Message)
		reply, err := waitInboxReply(g, *fileOverride, sentMsg, *waitTimeout)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return 124, fmt.Errorf("no reply to %s within %s", sentMsg.DisplayID(), *waitTimeout)
			}
			return 1, err
		}
		if g.JSON {
			enc := json.NewEncoder(env.Stdout)
			enc.SetIndent("", "  ")
			return 0, enc.Encode(map[string]any{"ok": true, "sent": resp.Message, "reply": inboxMsgToDTO(reply), "warning": resp.Warning})
		}
		reply.Sanitize()
		fmt.Fprintf(env.Stdout, "Reply %s from %s to %s: %s\n", reply.DisplayID(), reply.From, sentMsg.DisplayID(), reply.Summary())
		if reply.Body != "" && reply.Body != reply.Title {
			fmt.Fprintf(env.Stdout, "\n%s\n", reply.Body)
		}
		return 0, nil
	}
	if g.JSON {
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return 0, enc.Encode(resp)
	}
	if resp.Message != nil {
		sentMsg := dtoToInboxMsg(*resp.Message)
		sentMsg.Sanitize()
		fmt.Fprintf(env.Stdout, "Posted inbox %s (%s -> %s): %s\n",
			sentMsg.DisplayID(), sentMsg.From, sentMsg.To, sentMsg.Summary())
	}
	return 0, nil
}

func inboxMsgToDTO(m inbox.Message) daemon.MuxInboxMessage {
	return daemon.MuxInboxMessage{
		ID: m.ID, Code: m.Code, Timestamp: m.Timestamp, WorkspaceID: m.WorkspaceID, Workspace: m.Workspace,
		PaneID: m.PaneID, PaneRef: m.PaneRef, PaneTag: m.PaneTag, ReplyTo: m.ReplyTo, ReplyToCode: m.ReplyToCode,
		Supersedes: m.Supersedes, SupersedesCode: m.SupersedesCode, SupersededBy: m.SupersededBy, SupersededByCode: m.SupersededByCode,
		From: m.From, To: m.To, Kind: m.Kind, Event: m.Event, Title: m.Title, Body: m.Body, FilePath: m.FilePath,
		RecipientName: m.RecipientName, RecipientRef: m.RecipientRef, InjectedBy: m.InjectedBy, InjectCount: m.InjectCount,
		Expired: m.Expired, ExpiredReason: m.ExpiredReason, RepliedBy: m.RepliedBy, ReadBy: m.ReadBy,
	}
}

func inboxMsgsToDTO(msgs []inbox.Message) []daemon.MuxInboxMessage {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]daemon.MuxInboxMessage, len(msgs))
	for i, m := range msgs {
		out[i] = inboxMsgToDTO(m)
	}
	return out
}

func dtoToInboxMsg(m daemon.MuxInboxMessage) inbox.Message {
	return inbox.Message{
		ID: m.ID, Code: m.Code, Timestamp: m.Timestamp, WorkspaceID: m.WorkspaceID, Workspace: m.Workspace,
		PaneID: m.PaneID, PaneRef: m.PaneRef, PaneTag: m.PaneTag, ReplyTo: m.ReplyTo, ReplyToCode: m.ReplyToCode,
		Supersedes: m.Supersedes, SupersedesCode: m.SupersedesCode, SupersededBy: m.SupersededBy, SupersededByCode: m.SupersededByCode,
		From: m.From, To: m.To, Kind: m.Kind, Event: m.Event, Title: m.Title, Body: m.Body, FilePath: m.FilePath,
		RecipientName: m.RecipientName, RecipientRef: m.RecipientRef, InjectedBy: m.InjectedBy, InjectCount: m.InjectCount,
		Expired: m.Expired, ExpiredReason: m.ExpiredReason, RepliedBy: m.RepliedBy, ReadBy: m.ReadBy,
	}
}

func dtosToInboxMsgs(msgs []daemon.MuxInboxMessage) []inbox.Message {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]inbox.Message, len(msgs))
	for i, m := range msgs {
		out[i] = dtoToInboxMsg(m)
	}
	return out
}

// inboxListJSON is the stable JSON contract of `inbox list/unread`: every
// field is always present, and `messages` is [] (never omitted) when empty.
type inboxListJSON struct {
	OK        bool                     `json:"ok"`
	Path      string                   `json:"path,omitempty"`
	Messages  []daemon.MuxInboxMessage `json:"messages"`
	Total     int                      `json:"total"`
	Unread    int                      `json:"unread"`
	Truncated bool                     `json:"truncated"`
}

func newInboxListJSON(resp daemon.MuxInboxResponse) inboxListJSON {
	msgs := resp.Messages
	if msgs == nil {
		msgs = []daemon.MuxInboxMessage{}
	}
	return inboxListJSON{OK: resp.OK, Path: resp.Path, Messages: msgs, Total: resp.Total, Unread: resp.Unread, Truncated: resp.Truncated}
}

// inboxReplyPollInterval is how often --wait-reply polls for a reply.
var inboxReplyPollInterval = 500 * time.Millisecond

// waitInboxReply polls the inbox (daemon or offline JSONL) until a message
// replying to sent appears, the timeout elapses, or polling fails.
func waitInboxReply(g muxGlobalOpts, fileOverride string, sent inbox.Message, timeout time.Duration) (inbox.Message, error) {
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	sentCode := strings.ToLower(sent.DisplayID())
	match := func(msgs []inbox.Message) (inbox.Message, bool) {
		for _, m := range msgs {
			if m.ID > sent.ID && (strings.EqualFold(m.ReplyToCode, sentCode) || (m.ReplyToCode == "" && m.ReplyTo == sent.ID)) {
				return m, true
			}
		}
		return inbox.Message{}, false
	}
	for {
		var msgs []inbox.Message
		handled := false
		if fileOverride == "" {
			r, ok, err := callMuxInbox(g, daemon.MuxInboxRequest{Action: "list", AllWorkspaces: true, SinceID: sent.ID, IncludeSuperseded: true})
			if ok {
				if err != nil {
					return inbox.Message{}, err
				}
				msgs, handled = dtosToInboxMsgs(r.Messages), true
			}
		}
		if !handled {
			st, err := inbox.Open(resolveOfflineInboxPath(g.ConfigPath, g.Dir, fileOverride), inbox.DefaultMaxMessages)
			if err != nil {
				return inbox.Message{}, err
			}
			msgs = st.List(inbox.Filter{SinceID: sent.ID, IncludeSuperseded: true})
		}
		if m, ok := match(msgs); ok {
			return m, nil
		}
		select {
		case <-ctx.Done():
			return inbox.Message{}, ctx.Err()
		case <-time.After(inboxReplyPollInterval):
		}
	}
}
