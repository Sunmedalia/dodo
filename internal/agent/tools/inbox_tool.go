package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"dodo/internal/inbox"
)

// InboxRequest describes one operation invoked by the built-in Inbox tool.
type InboxRequest struct {
	Action        string   `json:"action"` // "list" | "get" | "send" | "ack" | "unack" | "delete"
	To            string   `json:"to,omitempty"`
	UnreadOnly    bool     `json:"unread_only,omitempty"`
	AllWorkspaces bool     `json:"all_workspaces,omitempty"`
	SinceID       uint64   `json:"since_id,omitempty"`
	MessageID     uint64   `json:"message_id,omitempty"`
	ReplyTo       uint64   `json:"reply_to,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	Title         string   `json:"title,omitempty"`
	Message       string   `json:"message,omitempty"`
	IDs           []uint64 `json:"ids,omitempty"`
	UpToID        uint64   `json:"up_to_id,omitempty"`
}

func parseFlexMsgID(raw json.RawMessage) (uint64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, nil
	}
	var num uint64
	if err := json.Unmarshal(raw, &num); err == nil {
		return num, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, nil
		}
		return inbox.ParseMessageID(s)
	}
	return 0, fmt.Errorf("invalid message id %s", trimmed)
}

func (r *InboxRequest) UnmarshalJSON(data []byte) error {
	var raw struct {
		Action        string            `json:"action"`
		To            string            `json:"to"`
		UnreadOnly    bool              `json:"unread_only"`
		AllWorkspaces bool              `json:"all_workspaces"`
		SinceID       json.RawMessage   `json:"since_id"`
		MessageID     json.RawMessage   `json:"message_id"`
		ReplyTo       json.RawMessage   `json:"reply_to"`
		Limit         int               `json:"limit"`
		Kind          string            `json:"kind"`
		Title         string            `json:"title"`
		Message       string            `json:"message"`
		IDs           []json.RawMessage `json:"ids"`
		UpToID        json.RawMessage   `json:"up_to_id"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.Action = raw.Action
	r.To = raw.To
	r.UnreadOnly = raw.UnreadOnly
	r.AllWorkspaces = raw.AllWorkspaces
	r.Limit = raw.Limit
	r.Kind = raw.Kind
	r.Title = raw.Title
	r.Message = raw.Message

	var err error
	if r.SinceID, err = parseFlexMsgID(raw.SinceID); err != nil {
		return fmt.Errorf("since_id: %w", err)
	}
	if r.MessageID, err = parseFlexMsgID(raw.MessageID); err != nil {
		return fmt.Errorf("message_id: %w", err)
	}
	if r.ReplyTo, err = parseFlexMsgID(raw.ReplyTo); err != nil {
		return fmt.Errorf("reply_to: %w", err)
	}
	if r.UpToID, err = parseFlexMsgID(raw.UpToID); err != nil {
		return fmt.Errorf("up_to_id: %w", err)
	}
	if len(raw.IDs) > 0 {
		r.IDs = make([]uint64, 0, len(raw.IDs))
		for _, item := range raw.IDs {
			id, idErr := parseFlexMsgID(item)
			if idErr != nil {
				return fmt.Errorf("ids: %w", idErr)
			}
			r.IDs = append(r.IDs, id)
		}
	}
	return nil
}

// InboxTool allows the built-in dodo agent to read hook notifications and
// exchange asynchronous messages with peer harnesses via Dodo's shared inbox.
type InboxTool struct{}

func (InboxTool) Name() string   { return "Inbox" }
func (InboxTool) Kind() string   { return "other" }
func (InboxTool) ReadOnly() bool { return true }
func (InboxTool) Description() string {
	return "Read or post messages in Dodo's shared multi-harness inbox (hook alerts and messages from Claude Code, Codex, Gemini CLI, Cursor, or human)."
}

func (InboxTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["list", "get", "send", "ack", "unack", "delete"],
      "description": "Operation to perform: list messages, get a single message by ID, send a message, ack (mark read), unack (mark unread), or delete."
    },
    "to": {
      "type": "string",
      "description": "Recipient harness name or pane tag (e.g. 'claude', 'codex', 'gemini', 'dodo', 'human', '1a', '%2', or '*' for broadcast)."
    },
    "unread_only": {
      "type": "boolean",
      "description": "For action='list', return only messages unread by this agent."
    },
    "all_workspaces": {
      "type": "boolean",
      "description": "For action='list', include messages across all workspaces."
    },
    "since_id": {
      "description": "For action='list', return only messages with id > since_id (accepts integer or 'M001')."
    },
    "message_id": {
      "description": "For action='get' or 'delete', target message ID (accepts integer or 'M001')."
    },
    "reply_to": {
      "description": "For action='send', optional parent message ID being replied to (accepts integer or 'M001')."
    },
    "limit": {
      "type": "integer",
      "description": "For action='list', maximum number of recent messages to return (default 20)."
    },
    "kind": {
      "type": "string",
      "enum": ["message", "hook", "permission", "error", "done", "alert"],
      "description": "For action='send', optional message kind (default 'message')."
    },
    "title": {
      "type": "string",
      "description": "For action='send', optional short headline."
    },
    "message": {
      "type": "string",
      "description": "For action='send', message body to deliver to the shared inbox."
    },
    "ids": {
      "type": "array",
      "description": "For action='ack'/'unack'/'delete', specific message IDs (accepts integers or strings like 'M001')."
    },
    "up_to_id": {
      "description": "For action='ack', mark all messages with id <= up_to_id as read (0 = all)."
    }
  },
  "required": ["action"]
}`)
}

func (InboxTool) Execute(ctx context.Context, ec *ExecContext, rawInput json.RawMessage) ToolOutput {
	var req InboxRequest
	if err := json.Unmarshal(rawInput, &req); err != nil {
		return ToolOutput{Text: "invalid Inbox input: " + err.Error(), IsError: true}
	}
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	if req.Action == "" {
		req.Action = "list"
	}
	if req.Action != "list" && req.Action != "get" && ec != nil {
		mode := strings.ToLower(strings.TrimSpace(ec.Mode))
		if mode == "plan" || mode == "ask" || mode == "review" || (ec.Host != nil && ec.Host.ReadOnly()) {
			return ToolOutput{
				Metadata: map[string]any{"permissionDenied": true},
				IsError:  true,
				Title:    "Inbox " + req.Action,
				Text:     fmt.Sprintf("Inbox action %q is disabled in %s mode (read-only). Only action \"list\" and \"get\" are permitted.", req.Action, mode),
			}
		}
	}
	if ec != nil && ec.InboxHandler != nil {
		out, err := ec.InboxHandler(ctx, req)
		if err != nil {
			return ToolOutput{Text: err.Error(), IsError: true, Title: "Inbox " + req.Action}
		}
		return ToolOutput{Text: out, Title: "Inbox " + req.Action}
	}

	// Standalone fallback: read/write $DODO_INBOX_FILE or default workspace JSONL inbox.
	inboxPath := strings.TrimSpace(os.Getenv("DODO_INBOX_FILE"))
	if inboxPath == "" && ec != nil && ec.Host != nil {
		inboxPath = inbox.DefaultPath("", ec.Host.WorkspaceRoot())
	}
	st, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		return ToolOutput{Text: "open inbox failed: " + err.Error(), IsError: true}
	}
	agentName := "dodo"
	if ec != nil && strings.TrimSpace(ec.AgentName) != "" {
		agentName = ec.AgentName
	}
	out, err := ExecuteInboxRequest(st, agentName, 0, "", 0, req)
	if err != nil {
		return ToolOutput{Text: err.Error(), IsError: true, Title: "Inbox " + req.Action}
	}
	return ToolOutput{Text: out, Title: "Inbox " + req.Action}
}

// ExecuteInboxRequest executes an InboxRequest against st and returns a concise
// human- and LLM-friendly text summary.
func ExecuteInboxRequest(st *inbox.Store, agentName string, wsID int, wsTitle string, paneID int, req InboxRequest) (string, error) {
	return ExecuteInboxRequestWithAliases(st, agentName, nil, wsID, wsTitle, paneID, req)
}

// ExecuteInboxRequestWithAliases executes an InboxRequest while also matching
// messages addressed to any of the caller's pane/tag aliases (e.g. "1a", "1:1a", "%1").
func ExecuteInboxRequestWithAliases(st *inbox.Store, agentName string, aliases []string, wsID int, wsTitle string, paneID int, req InboxRequest) (string, error) {
	if st == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	reader := inbox.NormalizeRecipient(agentName)
	if reader == "" {
		reader = "dodo"
	}
	switch req.Action {
	case "list":
		limit := req.Limit
		if limit < 0 {
			return "", fmt.Errorf("invalid limit %d: must be >= 0", limit)
		}
		if limit == 0 {
			limit = 20
		}
		listWS := wsID
		if req.AllWorkspaces {
			listWS = 0
		}
		f := inbox.Filter{
			WorkspaceID: listWS,
			SinceID:     req.SinceID,
			To:          req.To,
			Kind:        req.Kind,
			Limit:       limit,
		}
		if f.To == "" {
			if len(aliases) > 0 {
				toAny := make([]string, 0, 1+len(aliases))
				toAny = append(toAny, reader)
				for _, a := range aliases {
					if a = strings.TrimSpace(a); a != "" {
						toAny = append(toAny, a)
					}
				}
				f.ToAny = toAny
			} else {
				f.To = reader
			}
		}
		if req.UnreadOnly {
			f.UnreadFor = reader
		}
		msgs := st.List(f)
		if len(msgs) == 0 {
			return "(no matching inbox messages)", nil
		}
		var sb strings.Builder
		for _, m := range msgs {
			mark := " "
			if !m.IsReadBy(reader) {
				mark = "*"
			}
			route := m.From
			if !m.IsBroadcast() {
				route += " -> @" + m.To
			}
			paneTag := ""
			if m.PaneTag != "" {
				paneTag = " [" + m.PaneTag + "]"
			}
			replyTag := ""
			if m.ReplyTo > 0 {
				replyTag = " ->" + inbox.FormatMessageID(m.ReplyTo)
			}
			fmt.Fprintf(&sb, "%s %s [%s] (%s) %s%s%s: %s\n",
				mark, m.DisplayID(), m.Timestamp.Local().Format("15:04:05"), m.Kind, route, paneTag, replyTag, m.Summary())
			if m.Body != "" && m.Body != m.Title {
				fmt.Fprintf(&sb, "    %s\n", strings.TrimSpace(m.Body))
			}
		}
		return strings.TrimRight(sb.String(), "\n"), nil

	case "get":
		id := req.MessageID
		if id == 0 && len(req.IDs) > 0 {
			id = req.IDs[0]
		}
		if id == 0 {
			return "", fmt.Errorf("Inbox get requires message_id")
		}
		m, ok := st.Get(id)
		if !ok {
			return "", fmt.Errorf("inbox message %s not found", inbox.FormatMessageID(id))
		}
		return fmt.Sprintf("%s [%s] (%s) %s -> %s: %s\n%s",
			m.DisplayID(), m.Timestamp.Local().Format("15:04:05"), m.Kind, m.From, m.To, m.Title, m.Body), nil

	case "send":
		body := strings.TrimSpace(req.Message)
		title := strings.TrimSpace(req.Title)
		if body == "" && title == "" {
			return "", fmt.Errorf("Inbox send requires message or title")
		}
		if title == "" {
			title = body
			if nl := strings.IndexByte(title, '\n'); nl >= 0 {
				title = title[:nl]
			}
		}
		kind, err := inbox.ValidateKind(req.Kind)
		if err != nil {
			return "", err
		}
		saved, err := st.Post(inbox.Message{
			WorkspaceID: wsID,
			Workspace:   wsTitle,
			PaneID:      paneID,
			ReplyTo:     req.ReplyTo,
			From:        reader,
			To:          req.To,
			Kind:        kind,
			Title:       title,
			Body:        body,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Posted inbox %s (%s -> %s): %s", saved.DisplayID(), saved.From, saved.To, saved.Summary()), nil

	case "ack":
		n, err := st.Ack(reader, req.UpToID, req.IDs)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) read for %s (%d remaining unread)", n, reader, st.UnreadCount(reader, wsID)), nil

	case "unack":
		ids := req.IDs
		if len(ids) == 0 && req.MessageID > 0 {
			ids = []uint64{req.MessageID}
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox unack requires ids or message_id")
		}
		n, err := st.Unack(reader, ids)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) unread for %s (%d unread)", n, reader, st.UnreadCount(reader, wsID)), nil

	case "delete":
		ids := req.IDs
		if len(ids) == 0 && req.MessageID > 0 {
			ids = []uint64{req.MessageID}
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox delete requires ids or message_id")
		}
		n, err := st.Delete(ids)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %d inbox message(s)", n), nil

	default:
		return "", fmt.Errorf("unknown Inbox action %q (expected list|get|send|ack|unack|delete)", req.Action)
	}
}
