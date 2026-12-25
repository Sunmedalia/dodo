package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/agent/contract"
)

// InboxRequest describes one operation invoked by the built-in Inbox tool.
type InboxRequest = contract.InboxRequest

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
