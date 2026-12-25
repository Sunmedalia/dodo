package grouporch

import (
	"context"
	"encoding/json"
	"strings"

	"dodo/internal/core/agentctrl"
	"dodo/internal/group"
)

type groupTool struct {
	svc             *Service
	name, desc, uid string
	readOnly        bool
}

func isActiveGoalCoordForMsg(eng *group.Engine, groupID, msgCode, memberID string) bool {
	if eng == nil || groupID == "" || msgCode == "" || memberID == "" {
		return false
	}
	msg, err := eng.Store().GetMessageByRef(groupID, msgCode)
	if err != nil {
		return false
	}
	goal, gerr := eng.Store().ActiveGroupGoal(groupID, msg.RoundSeq)
	return gerr == nil && goal != nil && goal.CoordinatorMemberID == memberID
}

// GroupTools returns the host-provided native agent tools for participating in
// multi-agent group rooms from paneUID.
func (s *Service) GroupTools(paneUID string) []agentctrl.AgentHostTool {
	return []agentctrl.AgentHostTool{
		groupTool{svc: s, name: "GroupPost", desc: "Post a message or reply to an Agent Group you belong to (optionally mentioning @alias).", uid: paneUID, readOnly: false},
		groupTool{svc: s, name: "GroupPass", desc: "Thoughtfully pass (stay silent) on an active Agent Group dispatch instead of replying.", uid: paneUID, readOnly: false},
		groupTool{svc: s, name: "GroupClaim", desc: "Atomically claim a single-responder (/any) Agent Group dispatch before starting work.", uid: paneUID, readOnly: false},
		groupTool{svc: s, name: "GroupRead", desc: "Read recent or incremental messages from an Agent Group.", uid: paneUID, readOnly: true},
		groupTool{svc: s, name: "GroupSetHistory", desc: "Group admins only. Enable or disable a member's chat history for future tasks and group reads.", uid: paneUID},
		groupTool{svc: s, name: "GroupMembers", desc: "List members, aliases, roles, and live status in an Agent Group.", uid: paneUID, readOnly: true},
	}
}

func (t groupTool) Name() string        { return t.name }
func (t groupTool) Kind() string        { return "other" }
func (t groupTool) ReadOnly() bool      { return t.readOnly }
func (t groupTool) Description() string { return t.desc }

func (t groupTool) Schema() json.RawMessage {
	switch t.name {
	case "GroupPost":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional when replying to active dispatch)"},"dispatch":{"type":"string","description":"Use the exact dispatch ID (gdsp_...) to reply. Omit for a standalone note (or for a Group Admin dispatching separate sub-tasks)."},"reply_to":{"type":"string","description":"Optional parent message code (gmsg_...) or seq"},"body":{"type":"string","description":"Markdown reply. Ordinary mentions are references unless autoAgentMentions is enabled or you are a Group Admin."},"handoff_to":{"type":"array","items":{"type":"string"},"description":"Explicitly request a response from named peers (or [\"all\"] when broadcast is enabled / as Group Admin). Pass [] to suppress auto-dispatch."},"report_back":{"type":"boolean","description":"Wait for delegated peers to finish and wake you to review (defaults to group policy). Pass false for fire-and-forget."}},"required":["body"],"additionalProperties":false}`)
	case "GroupPass":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional when dispatch is given)"},"dispatch":{"type":"string","description":"Exact active dispatch ID (gdsp_...) to pass on."},"reason":{"type":"string","description":"Optional brief reason for staying silent (e.g. already answered or outside role)."}},"required":["dispatch"],"additionalProperties":false}`)
	case "GroupClaim":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name (optional when dispatch is given)"},"dispatch":{"type":"string","description":"Exact active dispatch ID (gdsp_...) for a single-responder (/any) request."}},"required":["dispatch"],"additionalProperties":false}`)
	case "GroupRead":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name"},"since_seq":{"type":"integer","description":"Return messages with groupSeq > since_seq"},"limit":{"type":"integer","description":"Max messages to return (default 30)"}},"required":["group"],"additionalProperties":false}`)
	case "GroupSetHistory":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string"},"alias":{"type":"string"},"enabled":{"type":"boolean"}},"required":["group","alias","enabled"],"additionalProperties":false}`)
	case "GroupMembers":
		return json.RawMessage(`{"type":"object","properties":{"group":{"type":"string","description":"Group ID or name"}},"required":["group"],"additionalProperties":false}`)
	default:
		return json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	}
}

func (t groupTool) Execute(_ context.Context, _ *agentctrl.HostToolContext, raw json.RawMessage) agentctrl.HostToolOutput {
	fail := func(msg string) agentctrl.HostToolOutput { return agentctrl.HostToolOutput{IsError: true, Text: msg} }
	eng, disp, err := t.svc.Engine()
	if err != nil {
		return fail(err.Error())
	}
	var in struct {
		Alias      string    `json:"alias"`
		Enabled    *bool     `json:"enabled"`
		HandoffTo  *[]string `json:"handoff_to"`
		ReportBack *bool     `json:"report_back"`
		Group      string    `json:"group"`
		Dispatch   string    `json:"dispatch"`
		ReplyTo    string    `json:"reply_to"`
		Body       string    `json:"body"`
		Reason     string    `json:"reason"`
		SinceSeq   int64     `json:"since_seq"`
		Limit      int       `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fail(err.Error())
	}

	if t.name == "GroupSetHistory" {
		grp := strings.TrimSpace(in.Group)
		alias := strings.TrimSpace(in.Alias)
		if in.Enabled == nil || grp == "" || alias == "" {
			return fail("group, alias and enabled are required")
		}
		mem, err := t.svc.setHistoryByAdmin(eng.Store(), t.uid, grp, alias, *in.Enabled)
		if err != nil {
			return fail(err.Error())
		}
		b, _ := json.Marshal(map[string]any{"alias": mem.Alias, "enabled": !mem.SkipHistory})
		return agentctrl.HostToolOutput{Text: string(b)}
	}
	if t.name != "GroupPost" && t.name != "GroupPass" && t.name != "GroupClaim" {
		g, err := eng.Store().GetGroup(in.Group)
		if err != nil {
			return fail(err.Error())
		}
		members, err := eng.Store().FindMembersByPaneUID(t.uid)
		if err != nil {
			return fail(err.Error())
		}
		joined := false
		for _, mem := range members {
			if mem.GroupID == g.ID {
				if mem.SkipHistory && t.name == "GroupRead" {
					return fail("group history is disabled for this member")
				}
				joined = true
				break
			}
		}
		if !joined {
			return fail(group.ErrUnauthorized.Error())
		}
		if blind, berr := eng.Store().HasBlindActiveDispatchForPane(g.ID, t.uid); berr != nil {
			return fail(berr.Error())
		} else if blind {
			return fail("group read tools are disabled during blind independent review or anonymous critique; rely on the provided context envelope")
		}
	}
	switch t.name {
	case "GroupMembers":
		g, err := eng.Store().GetGroup(in.Group)
		if err != nil {
			return fail(err.Error())
		}
		members, err := eng.Store().ListMembers(g.ID)
		if err != nil {
			return fail(err.Error())
		}
		members = t.svc.enrichMembers(g.ID, members)
		for i := range members {
			members[i].ID = ""
			members[i].PaneUID = ""
			members[i].WorkspaceUID = ""
		}
		b, _ := json.Marshal(members)
		return agentctrl.HostToolOutput{Text: string(b)}

	case "GroupRead":
		g, err := eng.Store().GetGroup(in.Group)
		if err != nil {
			return fail(err.Error())
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 30
		}
		msgs, err := eng.Store().ListMessages(g.ID, in.SinceSeq, limit)
		if err != nil {
			return fail(err.Error())
		}
		for i := range msgs {
			msgs[i].SenderPaneUID = ""
		}
		b, _ := json.Marshal(msgs)
		return agentctrl.HostToolOutput{Text: string(b)}

	case "GroupPass":
		dispatchID := strings.TrimSpace(in.Dispatch)
		if dispatchID == "" {
			return fail("dispatch is required (use exact gdsp_... ID)")
		}
		res, err := eng.SettlePass(group.PassInput{
			GroupRef:      strings.TrimSpace(in.Group),
			DispatchID:    dispatchID,
			PaneUID:       t.uid,
			Reason:        in.Reason,
			CaptureSource: group.CaptureNativeTool,
		})
		if err != nil {
			return fail(err.Error())
		}
		if disp != nil && res.Settled && res.Dispatch.ID != "" {
			disp.replyReceived(res.Dispatch.ID)
		}
		out := map[string]any{
			"ok":         true,
			"settled":    res.Settled,
			"status":     res.Dispatch.Status,
			"all_passed": res.AllPassed,
		}
		if res.Dispatch.ErrorText != "" {
			out["reason"] = res.Dispatch.ErrorText
		}
		b, _ := json.Marshal(out)
		return agentctrl.HostToolOutput{Text: string(b)}

	case "GroupClaim":
		dispatchID := strings.TrimSpace(in.Dispatch)
		if dispatchID == "" {
			return fail("dispatch is required (use exact gdsp_... ID)")
		}
		res, err := eng.ClaimDispatch(group.ClaimInput{
			GroupRef:   strings.TrimSpace(in.Group),
			DispatchID: dispatchID,
			PaneUID:    t.uid,
		})
		if err != nil {
			return fail(err.Error())
		}
		out := map[string]any{
			"ok":                true,
			"claimed":           res.Claimed,
			"winner_alias":      res.WinnerAlias,
			"cancelled_aliases": res.CancelledAliases,
		}
		b, _ := json.Marshal(out)
		return agentctrl.HostToolOutput{Text: string(b)}

	case "GroupPost":
		groupRef := strings.TrimSpace(in.Group)
		memberships, _ := eng.Store().FindMembersByPaneUID(t.uid)
		var matched *group.Member
		if groupRef != "" {
			if g, gerr := eng.Store().GetGroup(groupRef); gerr == nil {
				for i := range memberships {
					if memberships[i].GroupID == g.ID {
						matched = &memberships[i]
						break
					}
				}
			}
		} else if len(memberships) == 1 {
			matched = &memberships[0]
			groupRef = matched.GroupID
		} else if d, ok, _ := eng.Store().FindActiveDispatchForPane(t.uid); ok {
			groupRef = d.GroupID
			for i := range memberships {
				if memberships[i].ID == d.MemberID {
					matched = &memberships[i]
					break
				}
			}
		}
		if matched == nil {
			return fail("this agent pane is not a member of the specified group")
		}
		replyTo := strings.TrimSpace(in.ReplyTo)
		if strings.TrimSpace(in.Dispatch) == "" {
			if blind, berr := eng.Store().HasBlindActiveDispatchForPane(matched.GroupID, t.uid); berr != nil {
				return fail(berr.Error())
			} else if blind {
				return fail("standalone group posts are disabled during blind independent review or anonymous critique; reply using your active dispatch ID")
			}
			if replyTo == "" {
				if d, ok, _ := eng.Store().FindActiveDispatchForPaneInGroup(matched.GroupID, t.uid); ok && (matched.Admin || isActiveGoalCoordForMsg(eng, matched.GroupID, d.TriggerMsgCode, matched.ID)) {
					replyTo = d.TriggerMsgCode
				}
			}
		}
		var handoff []string
		handoffExplicit := in.HandoffTo != nil
		if in.HandoffTo != nil {
			handoff = *in.HandoffTo
		}
		res, err := eng.SettleReplyDetailed(group.SettleInput{
			GroupRef:        groupRef,
			DispatchID:      strings.TrimSpace(in.Dispatch),
			MemberID:        matched.ID,
			MemberAlias:     matched.Alias,
			PaneUID:         t.uid,
			ReplyToRef:      replyTo,
			Body:            in.Body,
			CaptureSource:   group.CaptureNativeTool,
			HandoffTo:       handoff,
			HandoffExplicit: handoffExplicit,
			ReportBack:      in.ReportBack,
		})
		if err != nil {
			return fail(err.Error())
		}
		if disp != nil && res.Dispatch.ID != "" {
			disp.replyReceived(res.Dispatch.ID)
		}
		dispatchedTo := make([]string, 0, len(res.Dispatches))
		projectedDisps := make([]map[string]any, 0, len(res.Dispatches))
		for _, d := range res.Dispatches {
			dispatchedTo = append(dispatchedTo, d.MemberAlias)
			projectedDisps = append(projectedDisps, map[string]any{
				"id":          d.ID,
				"memberAlias": d.MemberAlias,
				"status":      d.Status,
				"hopDepth":    d.HopDepth,
			})
		}
		out := map[string]any{
			"ok":             res.Settled,
			"message":        res.Message,
			"code":           res.Message.Code,
			"settled":        res.Settled,
			"dispatch_count": len(res.Dispatches),
			"dispatched_to":  dispatchedTo,
			"loop_paused":    res.LoopPaused,
		}
		if len(projectedDisps) > 0 {
			out["dispatches"] = projectedDisps
		}
		if res.PauseReason != "" {
			out["pause_reason"] = res.PauseReason
		}
		if res.Warning != "" {
			out["warning"] = res.Warning
		}
		if res.BatchID != "" {
			out["batch_id"] = res.BatchID
			out["wave"] = res.Wave
		}
		b, _ := json.Marshal(out)
		return agentctrl.HostToolOutput{Text: string(b)}
	}
	return fail("unknown group tool " + t.name)
}
