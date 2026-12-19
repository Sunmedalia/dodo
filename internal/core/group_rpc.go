package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/group"
)

// StopGroupDispatches cancels active dispatches in groupRef (optionally filtered
// by alias), stops dispatcher watchers, and cancels in-flight native agent turns.
func (m *WorkspaceManager) StopGroupDispatches(groupRef, alias string) ([]group.Dispatch, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	cancelled, err := eng.CancelDispatches(groupRef, alias)
	if err != nil {
		return nil, err
	}
	var nativeToCancel []*AgentController
	for _, d := range cancelled {
		if disp != nil {
			disp.cancelDispatch(d.ID)
		}
		if d.PaneUID != "" {
			m.mu.RLock()
			if _, p, rerr := m.resolveTargetLocked(d.PaneUID); rerr == nil && p != nil && p.Kind == PaneAgent && p.Agent != nil {
				nativeToCancel = append(nativeToCancel, p.Agent)
			}
			m.mu.RUnlock()
		}
	}
	for _, ag := range nativeToCancel {
		ag.Cancel()
	}
	return cancelled, nil
}

func (m *WorkspaceManager) muxGroup(ctx context.Context, req group.Request) (group.Response, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Response{}, err
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))

	switch op {
	case "group.create":
		pol := group.DefaultPolicy()
		if req.Policy != nil {
			pol = req.Policy.Normalize()
		}
		if req.PolicyPatch != nil {
			pol = req.PolicyPatch.Apply(pol)
		}
		wsID := req.WorkspaceID
		if wsID == 0 {
			m.mu.RLock()
			if ws := m.activeWorkspaceLocked(); ws != nil {
				wsID = ws.ID
			}
			m.mu.RUnlock()
		}
		g, err := eng.Store().CreateGroup(req.Name, req.Topic, wsID, pol)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		m.publishGroupEvent("group.created", g.ID, "", g.Name, g.Topic)
		return group.Response{OK: true, Group: &g}, nil

	case "group.list":
		groups, err := eng.Store().ListGroups()
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		return group.Response{OK: true, Groups: groups}, nil

	case "group.show":
		g, err := eng.Store().GetGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		members, err := eng.Store().ListMembers(g.ID)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		members = m.enrichMembers(g.ID, members)
		active, _ := eng.Store().ActiveDispatches(g.ID)
		return group.Response{OK: true, Group: &g, Members: members, Dispatches: active}, nil

	case "group.delete":
		if cancelled, cerr := eng.CancelDispatches(req.Group, ""); cerr == nil && disp != nil {
			for _, d := range cancelled {
				disp.cancelDispatch(d.ID)
			}
		}
		g, err := eng.Store().DeleteGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		m.publishGroupEvent("group.deleted", g.ID, "", g.Name, "")
		return group.Response{OK: true, Group: &g}, nil

	case "group.topic":
		g, err := eng.Store().UpdateGroupTopic(req.Group, req.Topic)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		m.publishGroupEvent("group.updated", g.ID, "", "topic", g.Topic)
		return group.Response{OK: true, Group: &g}, nil

	case "group.policy":
		g, err := eng.Store().GetGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		pol := g.Policy
		if req.Policy != nil {
			pol = req.Policy.Normalize()
		}
		if req.PolicyPatch != nil {
			pol = req.PolicyPatch.Apply(pol)
		}
		updated, err := eng.Store().UpdateGroupPolicy(g.ID, pol)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		m.publishGroupEvent("group.updated", updated.ID, "", "policy", "")
		return group.Response{OK: true, Group: &updated}, nil

	case "group.candidates":
		cands, err := m.ListGroupCandidates(req.Group)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		return group.Response{OK: true, Candidates: cands}, nil

	case "group.add_member":
		mem, err := m.AddGroupMember(ctx, group.AddMemberRequest{
			Group:            req.Group,
			AgentID:          req.AgentID,
			Pane:             req.Pane,
			Alias:            req.Alias,
			Role:             req.Role,
			Source:           req.Source,
			WorktreeMode:     req.WorktreeMode,
			ManagedHidden:    req.ManagedHidden,
			ProviderOverride: req.ProviderOverride,
			ModelOverride:    req.ModelOverride,
			AutoSuffixAlias:  req.AutoSuffixAlias,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.update_member":
		mem, err := eng.Store().UpdateMember(req.Group, req.Alias, func(mm *group.Member) error {
			if strings.TrimSpace(req.NewAlias) != "" {
				mm.Alias = req.NewAlias
			}
			if req.Role != "" {
				mm.Role = strings.TrimSpace(req.Role)
			}
			return nil
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		mem = m.enrichMembers(mem.GroupID, []group.Member{mem})[0]
		m.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "updated", mem.Role)
		return group.Response{OK: true, Member: &mem}, nil

	case "group.remove_member":
		mem, err := m.RemoveGroupMember(req.Group, req.Alias, req.ClosePane)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.send":
		senderType := group.SenderHuman
		senderAlias := "human"
		senderAgentID := ""
		senderPaneUID := ""
		callerRef := strings.TrimSpace(req.CallerPaneUID)
		if callerRef == "" {
			callerRef = strings.TrimSpace(req.CallerPaneRef)
		}
		if callerRef != "" {
			// Resolve pane identity server-side to prevent agents spoofing human or peers.
			resolvedUID := callerRef
			m.mu.RLock()
			if _, p, rerr := m.resolveTargetLocked(callerRef); rerr == nil && p != nil {
				resolvedUID = p.UID
			}
			m.mu.RUnlock()
			g, gerr := eng.Store().GetGroup(req.Group)
			if gerr != nil {
				return group.Response{}, mapGroupErr(gerr)
			}
			memberships, _ := eng.Store().FindMembersByPaneUID(resolvedUID)
			for _, mem := range memberships {
				if mem.GroupID == g.ID {
					senderType = group.SenderAgent
					senderAlias = mem.Alias
					senderAgentID = mem.AgentID
					senderPaneUID = resolvedUID
					break
				}
			}
			if senderType == group.SenderHuman {
				// Non-member pane calling send: still forbid impersonating peers.
				if strings.TrimSpace(req.Alias) != "" && group.NormalizeAlias(req.Alias) != "human" {
					return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
				}
			}
		}

		res, err := eng.PostMessage(group.PostInput{
			GroupRef:      req.Group,
			SenderType:    senderType,
			SenderAlias:   senderAlias,
			SenderAgentID: senderAgentID,
			SenderPaneUID: senderPaneUID,
			ReplyToRef:    req.ReplyTo,
			Body:          req.Body,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		resp := group.Response{
			OK:              true,
			Group:           &res.Group,
			Message:         &res.Message,
			NoticeMessage:   res.NoticeMessage,
			Dispatches:      res.Dispatches,
			LoopPaused:      res.LoopPaused,
			UnknownMentions: res.UnknownMentions,
		}
		if req.Wait && len(res.Dispatches) > 0 {
			timeout := time.Duration(req.TimeoutMs) * time.Millisecond
			if timeout <= 0 {
				timeout = time.Duration(res.Group.Policy.Normalize().ReplyTimeoutSec) * time.Second
			}
			deadline := time.Now().Add(timeout)
			ids := make(map[string]bool, len(res.Dispatches))
			for _, d := range res.Dispatches {
				ids[d.ID] = true
			}
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			for time.Now().Before(deadline) {
				allDone := true
				var cur []group.Dispatch
				for _, d := range res.Dispatches {
					latest, lerr := eng.Store().GetDispatch(d.ID)
					if lerr != nil {
						continue
					}
					cur = append(cur, latest)
					if !group.IsTerminalDispatchStatus(latest.Status) {
						allDone = false
					}
				}
				resp.Dispatches = cur
				if allDone {
					break
				}
				select {
				case <-ctx.Done():
					return resp, ctx.Err()
				case <-ticker.C:
				}
			}
			if msgs, merr := eng.Store().ListMessages(res.Group.ID, res.Message.GroupSeq, 50); merr == nil {
				resp.Messages = msgs
			}
		}
		return resp, nil

	case "group.reply":
		callerRef := strings.TrimSpace(req.CallerPaneUID)
		if callerRef == "" {
			callerRef = strings.TrimSpace(req.CallerPaneRef)
		}
		resolvedUID := ""
		if callerRef != "" {
			resolvedUID = callerRef
			m.mu.RLock()
			if _, p, rerr := m.resolveTargetLocked(callerRef); rerr == nil && p != nil {
				resolvedUID = p.UID
			}
			m.mu.RUnlock()
		}
		settleIn := group.SettleInput{
			GroupRef:      req.Group,
			DispatchID:    req.DispatchID,
			PaneUID:       resolvedUID,
			MemberAlias:   req.Alias,
			ReplyToRef:    req.ReplyTo,
			Body:          req.Body,
			CaptureSource: group.CaptureCLIReply,
		}
		// Enforce caller pane identity when provided by Dodo pane environment.
		if resolvedUID != "" {
			if req.DispatchID != "" {
				d, derr := eng.Store().GetDispatch(req.DispatchID)
				if derr != nil {
					return group.Response{}, mapGroupErr(derr)
				}
				if d.PaneUID != "" && d.PaneUID != resolvedUID {
					return group.Response{}, invalidControl("cannot reply to another member's dispatch")
				}
				settleIn.MemberID = d.MemberID
				settleIn.MemberAlias = d.MemberAlias
				settleIn.GroupRef = d.GroupID
			} else if memberships, _ := eng.Store().FindMembersByPaneUID(resolvedUID); len(memberships) > 0 {
				var matched *group.Member
				if strings.TrimSpace(req.Group) != "" {
					if g, gerr := eng.Store().GetGroup(req.Group); gerr == nil {
						for i := range memberships {
							if memberships[i].GroupID == g.ID {
								matched = &memberships[i]
								break
							}
						}
					}
				} else {
					matched = &memberships[0]
				}
				if matched != nil {
					settleIn.GroupRef = matched.GroupID
					settleIn.MemberID = matched.ID
					settleIn.MemberAlias = matched.Alias
				}
			}
		}

		msg, d, settled, err := eng.SettleReply(settleIn)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if disp != nil && d.ID != "" {
			disp.cancelDispatch(d.ID)
		}
		return group.Response{OK: true, Message: &msg, Dispatch: &d, Settled: settled}, nil

	case "group.history":
		msgs, err := eng.Store().ListMessages(req.Group, req.SinceSeq, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs}, nil

	case "group.continue":
		res, err := eng.ContinueLoop(req.Group, req.ExtraHops)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &res.Group, Message: &res.Message, Dispatches: res.Dispatches}, nil

	case "group.stop":
		cancelled, err := m.StopGroupDispatches(req.Group, req.Alias)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Dispatches: cancelled, Cancelled: len(cancelled)}, nil

	case "group.clear":
		if err := eng.Store().ClearMessages(req.Group); err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		m.publishGroupEvent("group.updated", req.Group, "", "cleared", "")
		return group.Response{OK: true}, nil

	case "group.export":
		md, err := eng.Store().ExportMarkdown(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Markdown: md}, nil

	default:
		return group.Response{}, invalidControl(fmt.Sprintf("unknown group op %q", req.Op))
	}
}

func mapGroupErr(err error) error {
	if errors.Is(err, group.ErrGroupNotFound) ||
		errors.Is(err, group.ErrMemberNotFound) ||
		errors.Is(err, group.ErrMessageNotFound) ||
		errors.Is(err, group.ErrDispatchNotFound) {
		return notFoundControl(err.Error())
	}
	return invalidControl(err.Error())
}
