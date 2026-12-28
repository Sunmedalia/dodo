package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/appport"
)

func registerCollabTools(ops WorkbenchOps) []botTool {
	return []botTool{
		{
			Name:        "dodo_group_list",
			Description: "List multi-agent group chat rooms.",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{"includeArchived":{"type":"boolean"}}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					IncludeArchived bool `json:"includeArchived"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.ListGroups(ctx, in.IncludeArchived)
			},
		},
		{
			Name:        "dodo_group_show",
			Description: "Show a group room's members, active dispatches, and recent timeline messages.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group"],
				"properties":{
					"group":{"type":"string","description":"Group ID or name"},
					"limit":{"type":"integer","description":"Recent messages limit (default 30)"}
				}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Group string `json:"group"`
					Limit int    `json:"limit"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if in.Limit <= 0 {
					in.Limit = 30
				}
				return ops.GetGroup(ctx, in.Group, in.Limit)
			},
		},
		{
			Name:        "dodo_group_create",
			Description: "Create a new multi-agent group chat room (optionally from a preset).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["name"],
				"properties":{
					"name":{"type":"string"},
					"topic":{"type":"string"},
					"preset":{"type":"string"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.GroupCreateRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Name) == "" {
					return nil, fmt.Errorf("group name is required")
				}
				return ops.CreateGroup(ctx, in)
			},
		},
		{
			Name:        "dodo_group_candidates",
			Description: "List running agent panes and installed external CLI agents eligible to join a group.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group"],
				"properties":{"group":{"type":"string"}}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Group string `json:"group"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.ListGroupCandidates(ctx, in.Group)
			},
		},
		{
			Name:        "dodo_group_add_member",
			Description: "Spawn or attach an external CLI agent member into a group room.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group"],
				"properties":{
					"group":{"type":"string"},
					"agentId":{"type":"string","description":"External CLI agent ID to spawn (e.g. claude, codex, gemini, opencode, pi, agy)"},
					"pane":{"type":"string","description":"Existing running agent pane ref/UID to attach"},
					"alias":{"type":"string"},
					"role":{"type":"string"},
					"worktreeMode":{"type":"string","enum":["shared","isolated"]},
					"admin":{"type":"boolean"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.GroupAddMemberRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.AddGroupMember(ctx, in)
			},
		},
		{
			Name:        "dodo_group_remove_member",
			Description: "Remove a member from a group room.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group","alias"],
				"properties":{
					"group":{"type":"string"},
					"alias":{"type":"string"},
					"closePane":{"type":"boolean"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.GroupRemoveMemberRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.RemoveGroupMember(ctx, in)
			},
		},
		{
			Name:        "dodo_group_send",
			Description: "Send a message to a group room (use @alias or @all to dispatch members).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group","body"],
				"properties":{
					"group":{"type":"string"},
					"body":{"type":"string"},
					"replyTo":{"type":"string"},
					"discuss":{"type":"boolean","description":"Blind independent discussion mode"},
					"any":{"type":"boolean","description":"First-responder race mode"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.GroupPostRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.PostGroupMessage(ctx, in)
			},
		},
		{
			Name:        "dodo_group_critique",
			Description: "Trigger a peer critique round in a group.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group"],
				"properties":{
					"group":{"type":"string"},
					"targetRef":{"type":"string","description":"Message code/seq to critique (default latest)"},
					"aliases":{"type":"array","items":{"type":"string"},"description":"Reviewer aliases"},
					"focus":{"type":"string","description":"Optional critique focus"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Group     string   `json:"group"`
					TargetRef string   `json:"targetRef"`
					Aliases   []string `json:"aliases"`
					Focus     string   `json:"focus"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.GroupCritique(ctx, in.Group, in.TargetRef, in.Aliases, in.Focus)
			},
		},
		{
			Name:        "dodo_group_council",
			Description: "Run a multi-agent council round in a group (blind independent responses + optional summarizer).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group","topic"],
				"properties":{
					"group":{"type":"string"},
					"topic":{"type":"string"},
					"reviewers":{"type":"array","items":{"type":"string"}},
					"summarizer":{"type":"string"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Group      string   `json:"group"`
					Topic      string   `json:"topic"`
					Reviewers  []string `json:"reviewers"`
					Summarizer string   `json:"summarizer"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.GroupCouncil(ctx, in.Group, in.Topic, in.Reviewers, in.Summarizer)
			},
		},
		{
			Name:        "dodo_group_summarize",
			Description: "Ask a group member to summarize a discussion round.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group"],
				"properties":{
					"group":{"type":"string"},
					"roundRef":{"type":"string"},
					"alias":{"type":"string"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Group    string `json:"group"`
					RoundRef string `json:"roundRef"`
					Alias    string `json:"alias"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.GroupSummarize(ctx, in.Group, in.RoundRef, in.Alias)
			},
		},
		{
			Name:        "dodo_group_decision",
			Description: "Pin a shared decision in a group room.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group","body"],
				"properties":{
					"group":{"type":"string"},
					"body":{"type":"string"},
					"replyTo":{"type":"string"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Group   string `json:"group"`
					Body    string `json:"body"`
					ReplyTo string `json:"replyTo"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.GroupDecision(ctx, in.Group, in.Body, in.ReplyTo)
			},
		},
		{
			Name:        "dodo_group_stop",
			Description: "Cancel active dispatches in a group room.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["group"],
				"properties":{"group":{"type":"string"}}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Group string `json:"group"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				n, err := ops.StopGroup(ctx, in.Group)
				if err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "cancelled": n}, nil
			},
		},
		{
			Name:        "dodo_inbox_list",
			Description: "List messages in Dodo's shared multi-harness inbox.",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"allWorkspaces":{"type":"boolean"},
					"unreadOnly":{"type":"boolean"},
					"to":{"type":"string"},
					"from":{"type":"string"},
					"limit":{"type":"integer"}
				}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.InboxListRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if in.Limit <= 0 {
					in.Limit = 25
				}
				return ops.ListInbox(ctx, in)
			},
		},
		{
			Name:        "dodo_inbox_send",
			Description: "Post a message or handoff to Dodo's shared inbox.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["body"],
				"properties":{
					"to":{"type":"string","description":"Target pane/agent/all"},
					"kind":{"type":"string","description":"message | question | handoff | review | notice"},
					"title":{"type":"string"},
					"body":{"type":"string"},
					"replyToRef":{"type":"string"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.InboxSendRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.From) == "" {
					in.From = "dodo-bot"
				}
				if strings.TrimSpace(in.Kind) == "" {
					in.Kind = "message"
				}
				return ops.SendInbox(ctx, in)
			},
		},
		{
			Name:        "dodo_inbox_ack",
			Description: "Acknowledge (mark read) inbox messages by ID/ref or up to an ID.",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"messageRefs":{"type":"array","items":{"type":"string"}},
					"upToRef":{"type":"string"},
					"allMessages":{"type":"boolean"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in appport.InboxAckRequest
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.AckInbox(ctx, in)
			},
		},
	}
}
