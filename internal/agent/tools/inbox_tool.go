package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// InboxRequest describes one operation invoked by the built-in Inbox tool.
type InboxRequest struct {
	Action            string   `json:"action"` // "list" | "get" | "send" | "ack" | "unack" | "delete"
	To                string   `json:"to,omitempty"`
	UnreadOnly        bool     `json:"unread_only,omitempty"`
	IncludeBroadcasts bool     `json:"include_broadcasts,omitempty"`
	IncludeSuperseded bool     `json:"include_superseded,omitempty"`
	AllWorkspaces     bool     `json:"all_workspaces,omitempty"`
	SinceID           uint64   `json:"since_id,omitempty"`
	SinceRef          string   `json:"since_ref,omitempty"`
	MessageID         uint64   `json:"message_id,omitempty"`
	MessageRef        string   `json:"message_ref,omitempty"`
	ReplyTo           uint64   `json:"reply_to,omitempty"`
	ReplyToRef        string   `json:"reply_to_ref,omitempty"`
	Supersedes        uint64   `json:"supersedes,omitempty"`
	SupersedesRef     string   `json:"supersedes_ref,omitempty"`
	Limit             int      `json:"limit,omitempty"`
	Kind              string   `json:"kind,omitempty"`
	Title             string   `json:"title,omitempty"`
	Message           string   `json:"message,omitempty"`
	IDs               []uint64 `json:"ids,omitempty"`
	IDRefs            []string `json:"id_refs,omitempty"`
	UpToID            uint64   `json:"up_to_id,omitempty"`
	UpToRef           string   `json:"up_to_ref,omitempty"`
}

func parseFlexMsgRef(raw json.RawMessage, allowZero bool) (ref string, num uint64, err error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", 0, nil
	}
	var n uint64
	if err := json.Unmarshal(raw, &n); err == nil {
		return "", n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" || (allowZero && s == "0") {
			return "", 0, nil
		}
		code, parsedNum, perr := parseInboxMessageRef(s)
		if perr != nil {
			return "", 0, perr
		}
		if code != "" {
			return code, 0, nil
		}
		return "", parsedNum, nil
	}
	return "", 0, fmt.Errorf("invalid message id %s", trimmed)
}

func parseInboxMessageRef(raw string) (code string, numeric uint64, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, errors.New("empty message id")
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "msg_") {
		suffix := low[4:]
		if len(suffix) >= 4 && isLowerHex(suffix) {
			return "msg_" + suffix, 0, nil
		}
		return "", 0, fmt.Errorf("invalid message id %q (expected e.g. msg_a7f3c91e4b2d or numeric id >= 1)", raw)
	}
	if strings.HasPrefix(low, "msg-") {
		suffix := low[4:]
		if len(suffix) >= 6 && isLowerHex(suffix) {
			return "msg_" + suffix, 0, nil
		}
	}
	low = strings.TrimPrefix(low, "#")
	switch {
	case strings.HasPrefix(low, "msg-"):
		low = strings.TrimPrefix(low, "msg-")
	case strings.HasPrefix(low, "msg"):
		low = strings.TrimPrefix(low, "msg")
	case strings.HasPrefix(low, "m-"):
		low = strings.TrimPrefix(low, "m-")
	case strings.HasPrefix(low, "m"):
		low = strings.TrimPrefix(low, "m")
	}
	n, perr := strconv.ParseUint(low, 10, 64)
	if perr != nil || n == 0 {
		return "", 0, fmt.Errorf("invalid message id %q (expected e.g. msg_a7f3c91e4b2d or numeric id >= 1)", raw)
	}
	return "", n, nil
}

func isLowerHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (r *InboxRequest) UnmarshalJSON(data []byte) error {
	var raw struct {
		Action            string            `json:"action"`
		To                string            `json:"to"`
		UnreadOnly        bool              `json:"unread_only"`
		IncludeBroadcasts bool              `json:"include_broadcasts"`
		IncludeSuperseded bool              `json:"include_superseded"`
		AllWorkspaces     bool              `json:"all_workspaces"`
		SinceID           json.RawMessage   `json:"since_id"`
		SinceRef          string            `json:"since_ref"`
		MessageID         json.RawMessage   `json:"message_id"`
		MessageRef        string            `json:"message_ref"`
		ReplyTo           json.RawMessage   `json:"reply_to"`
		ReplyToRef        string            `json:"reply_to_ref"`
		Supersedes        json.RawMessage   `json:"supersedes"`
		SupersedesRef     string            `json:"supersedes_ref"`
		Limit             int               `json:"limit"`
		Kind              string            `json:"kind"`
		Title             string            `json:"title"`
		Message           string            `json:"message"`
		IDs               []json.RawMessage `json:"ids"`
		IDRefs            []string          `json:"id_refs"`
		UpToID            json.RawMessage   `json:"up_to_id"`
		UpToRef           string            `json:"up_to_ref"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.Action = raw.Action
	r.To = raw.To
	r.UnreadOnly = raw.UnreadOnly
	r.IncludeBroadcasts = raw.IncludeBroadcasts
	r.IncludeSuperseded = raw.IncludeSuperseded
	r.AllWorkspaces = raw.AllWorkspaces
	r.Limit = raw.Limit
	r.Kind = raw.Kind
	r.Title = raw.Title
	r.Message = raw.Message

	var err error
	if r.SinceRef, r.SinceID, err = parseFlexMsgRef(raw.SinceID, true); err != nil {
		return fmt.Errorf("since_id: %w", err)
	}
	if r.SinceRef == "" && r.SinceID == 0 && strings.TrimSpace(raw.SinceRef) != "" {
		r.SinceRef = strings.TrimSpace(raw.SinceRef)
	}
	if r.MessageRef, r.MessageID, err = parseFlexMsgRef(raw.MessageID, false); err != nil {
		return fmt.Errorf("message_id: %w", err)
	}
	if r.MessageRef == "" && r.MessageID == 0 && strings.TrimSpace(raw.MessageRef) != "" {
		r.MessageRef = strings.TrimSpace(raw.MessageRef)
	}
	if r.ReplyToRef, r.ReplyTo, err = parseFlexMsgRef(raw.ReplyTo, false); err != nil {
		return fmt.Errorf("reply_to: %w", err)
	}
	if r.ReplyToRef == "" && r.ReplyTo == 0 && strings.TrimSpace(raw.ReplyToRef) != "" {
		r.ReplyToRef = strings.TrimSpace(raw.ReplyToRef)
	}
	if r.SupersedesRef, r.Supersedes, err = parseFlexMsgRef(raw.Supersedes, false); err != nil {
		return fmt.Errorf("supersedes: %w", err)
	}
	if r.SupersedesRef == "" && r.Supersedes == 0 && strings.TrimSpace(raw.SupersedesRef) != "" {
		r.SupersedesRef = strings.TrimSpace(raw.SupersedesRef)
	}
	if r.UpToRef, r.UpToID, err = parseFlexMsgRef(raw.UpToID, true); err != nil {
		return fmt.Errorf("up_to_id: %w", err)
	}
	if r.UpToRef == "" && r.UpToID == 0 && strings.TrimSpace(raw.UpToRef) != "" {
		r.UpToRef = strings.TrimSpace(raw.UpToRef)
	}
	if len(raw.IDs) > 0 {
		for _, item := range raw.IDs {
			ref, id, idErr := parseFlexMsgRef(item, false)
			if idErr != nil {
				return fmt.Errorf("ids: %w", idErr)
			}
			if ref != "" {
				r.IDRefs = append(r.IDRefs, ref)
			} else {
				r.IDs = append(r.IDs, id)
			}
		}
	}
	for _, ref := range raw.IDRefs {
		if s := strings.TrimSpace(ref); s != "" {
			r.IDRefs = append(r.IDRefs, s)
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
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","get","send","ack","unack","delete"],"description":"Inbox operation"},"to":{"type":"string","description":"Recipient harness/pane ref or '*' broadcast (list: '*' includes peer messages)"},"unread_only":{"type":"boolean","description":"list: only unread messages"},"include_broadcasts":{"type":"boolean","description":"list: include '*' with unread_only"},"include_superseded":{"type":"boolean","description":"list: include superseded messages"},"all_workspaces":{"type":"boolean","description":"list: all workspaces"},"since_id":{"type":"string","description":"list: messages after this ID"},"message_id":{"type":"string","description":"get/ack/unack/delete: message ID"},"reply_to":{"type":"string","description":"send: parent message ID"},"supersedes":{"type":"string","description":"send: replaced message ID"},"limit":{"type":"integer","description":"list: max results (default 20)"},"kind":{"type":"string","enum":["message","hook","permission","error","done","alert","status","question","reply","dispatch","handoff","blocked","merge_ready","worker_done","worker_failed"],"description":"send: message kind"},"title":{"type":"string","description":"send: short headline"},"message":{"type":"string","description":"send: body text"},"ids":{"type":"array","items":{"type":"string"},"description":"ack/unack/delete: message IDs"},"up_to_id":{"type":"string","description":"ack: mark read up to ID ('0' for all)"}},"required":["action"]}`)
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
			if mode == "review" {
				mode = "ask"
			}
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
		shaped, spill := ShapeOutput(out, ec.ScratchDir, "inbox-"+req.Action, 16*1024)
		return ToolOutput{Text: shaped, SpillPath: spill, Title: "Inbox " + req.Action}
	}
	return ToolOutput{
		Text:    "shared inbox is unavailable (requires an attached host inbox handler)",
		IsError: true,
		Title:   "Inbox " + req.Action,
	}
}
