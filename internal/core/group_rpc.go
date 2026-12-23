package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

func (m *WorkspaceManager) StopGroupDispatches(groupRef, alias string) ([]group.Dispatch, error) {
	return m.StopRoundDispatches(groupRef, "", alias)
}

func (m *WorkspaceManager) StopRoundDispatches(groupRef, roundRef, alias string) ([]group.Dispatch, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	r, err := eng.Stop(groupRef, roundRef, alias, false)
	if err != nil {
		return nil, err
	}
	return disp.stopOwned(r), nil
}

// A pane that belongs to another group or can no longer be resolved must
// never silently acquire the operator's routing privileges. MCP bridge callers
// are strictly unprivileged and fail closed when no member pane identity is present.
func (m *WorkspaceManager) groupCallerInfo(store *group.Store, req group.Request) ([]group.Member, string, bool, error) {
	ref := strings.TrimSpace(req.CallerPaneUID)
	if ref == "" {
		ref = strings.TrimSpace(req.CallerPaneRef)
	}
	if req.CallerIsMCP {
		if ref == "" {
			return nil, "", false, nil
		}
		uid := ref
		m.mu.RLock()
		if _, p, err := m.resolveTargetLocked(ref); err == nil && p != nil {
			uid = p.UID
		}
		m.mu.RUnlock()
		members, err := store.FindMembersByPaneUID(uid)
		return members, uid, false, err
	}
	if ref == "" {
		return nil, "", true, nil
	}
	uid, operator := ref, false
	m.mu.RLock()
	if _, p, err := m.resolveTargetLocked(ref); err == nil && p != nil {
		uid = p.UID
		operator = p.Kind == PaneTerminal && p.ExternalAgentStatus() == nil && p.DetectedAgentStatus() == nil
	}
	m.mu.RUnlock()
	members, err := store.FindMembersByPaneUID(uid)
	return members, uid, operator && len(members) == 0, err
}

func (m *WorkspaceManager) groupCaller(store *group.Store, req group.Request) ([]group.Member, bool, error) {
	members, _, operator, err := m.groupCallerInfo(store, req)
	return members, operator, err
}

// registerAgentCmdPID records a direct child command PID spawned by a native
// PaneAgent so Unix-socket peer-PID checks can attribute RPCs back to the pane
// even if DODO_PANE_UID/DODO_PANE_REF are unset.
func (m *WorkspaceManager) registerAgentCmdPID(pid int, paneUID string) func() {
	if m == nil || pid <= 0 || strings.TrimSpace(paneUID) == "" {
		return nil
	}
	m.agentCmdPIDMu.Lock()
	if m.agentCmdPIDs == nil {
		m.agentCmdPIDs = make(map[int]string)
	}
	m.agentCmdPIDs[pid] = paneUID
	m.agentCmdPIDMu.Unlock()
	return func() {
		m.agentCmdPIDMu.Lock()
		if m.agentCmdPIDs[pid] == paneUID {
			delete(m.agentCmdPIDs, pid)
		}
		m.agentCmdPIDMu.Unlock()
	}
}

func (m *WorkspaceManager) agentCmdPaneUID(pid int) string {
	if m == nil || pid <= 0 {
		return ""
	}
	m.agentCmdPIDMu.Lock()
	uid := m.agentCmdPIDs[pid]
	m.agentCmdPIDMu.Unlock()
	return uid
}

// verifiedCallerPaneUID resolves the Unix-socket peer PID back to a managed
// pane UID by walking the ancestor chain across native-agent command PIDs and
// terminal shell PIDs (with a session-ID fallback for reparented children).
// Returns "" for in-process callers (peerPID == os.Getpid()) and external shells.
func (m *WorkspaceManager) verifiedCallerPaneUID(ctx context.Context) string {
	peerPID := daemon.ControlPeerPID(ctx)
	if m == nil || peerPID <= 0 || peerPID == os.Getpid() {
		return ""
	}
	termShellPIDs := make(map[int]string)
	addPaneTerms := func(p *Pane) {
		if p == nil || p.Kind != PaneTerminal || p.UID == "" {
			return
		}
		for _, t := range p.Terms {
			if t == nil || t.IsExited() {
				continue
			}
			if sess := t.ActiveSession(); sess != nil {
				if sp := sess.ShellPID(); sp > 0 {
					termShellPIDs[sp] = p.UID
				}
			}
		}
	}
	m.mu.RLock()
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			addPaneTerms(p)
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			addPaneTerms(ws.Floating.Pane)
		}
	}
	m.mu.RUnlock()

	cur := peerPID
	selfPID := os.Getpid()
	for hop := 0; hop < 32 && cur > 1 && cur != selfPID; hop++ {
		if uid := m.agentCmdPaneUID(cur); uid != "" {
			return uid
		}
		if uid := termShellPIDs[cur]; uid != "" {
			return uid
		}
		next := terminal.ParentPID(cur)
		if next <= 0 || next == cur {
			break
		}
		cur = next
	}
	if sid := terminal.ProcessSessionID(peerPID); sid > 0 {
		if uid := termShellPIDs[sid]; uid != "" {
			return uid
		}
	}
	return ""
}

func (m *WorkspaceManager) muxGroup(ctx context.Context, req group.Request) (group.Response, error) {
	if verified := m.verifiedCallerPaneUID(ctx); verified != "" {
		req.CallerPaneUID = verified
		req.CallerPaneRef = ""
	}
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Response{}, err
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))

	switch op {
	case "group.presets", "group.create", "group.list", "group.archive", "group.unarchive",
		"group.delete", "group.topic", "group.policy", "group.candidates",
		"group.add_member", "group.remove_member", "group.reopen_member", "group.wake", "group.hide",
		"group.summarize", "group.critique", "group.council", "group.goal", "group.continue",
		"group.decision", "group.stop", "group.clear", "group.export":
		_, operator, err := m.groupCaller(eng.Store(), req)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if !operator {
			if req.CallerIsMCP {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			return group.Response{}, invalidControl("only the operator may " + strings.TrimPrefix(op, "group."))
		}

	case "group.show", "group.history", "group.round", "group.decisions", "group.round_summaries", "group.search":
		memberships, callerUID, operator, err := m.groupCallerInfo(eng.Store(), req)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if !operator {
			if len(memberships) == 0 {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			g, err := eng.Store().GetGroup(req.Group)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			joined := false
			for _, mem := range memberships {
				if mem.GroupID == g.ID {
					if mem.SkipHistory && op != "group.show" {
						return group.Response{}, invalidControl("group history is disabled for this member")
					}
					joined = true
					break
				}
			}
			if !joined {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			if blind, berr := eng.Store().HasBlindActiveDispatchForPane(g.ID, callerUID); berr != nil {
				return group.Response{}, mapGroupErr(berr)
			} else if blind {
				return group.Response{}, invalidControl("group read tools are disabled during blind independent review or anonymous critique; rely on the provided context envelope")
			}
		}
	}
	switch op {
	case "group.presets":
		return group.Response{OK: true, Presets: m.ListGroupPresets()}, nil

	case "group.create":
		if strings.TrimSpace(req.Preset) != "" {
			res, err := m.CreateGroupFromPreset(ctx, req.Name, req.Topic, req.Preset, req.WorkspaceID, req.Policy, req.PolicyPatch)
			if err != nil {
				return group.Response{}, invalidControl(err.Error())
			}
			return group.Response{
				OK:           true,
				Group:        &res.Group,
				Members:      res.Added,
				PresetResult: &res,
			}, nil
		}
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
		groups, err := eng.Store().ListGroupsWithOptions(req.IncludeArchived || req.ArchivedOnly)
		if err != nil {
			return group.Response{}, invalidControl(err.Error())
		}
		if req.ArchivedOnly {
			filtered := make([]group.Group, 0, len(groups))
			for _, g := range groups {
				if g.Archived {
					filtered = append(filtered, g)
				}
			}
			groups = filtered
		}
		return group.Response{OK: true, Groups: groups}, nil

	case "group.archive":
		g, err := m.ArchiveGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &g}, nil

	case "group.unarchive":
		g, err := m.UnarchiveGroup(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &g}, nil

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
		_, callerUID, operator, _ := m.groupCallerInfo(eng.Store(), req)
		if !operator {
			for i := range members {
				members[i].ID = ""
				members[i].PaneUID = ""
				members[i].WorkspaceUID = ""
			}
			filtered := make([]group.Dispatch, 0, len(active))
			for _, d := range active {
				if d.PaneUID == callerUID {
					d.MemberID = ""
					d.PaneUID = ""
					filtered = append(filtered, d)
				}
			}
			active = filtered
			g.LoopGuard.Pending = nil
		}
		return group.Response{OK: true, Group: &g, Members: members, Dispatches: active}, nil

	case "group.delete":
		g, err := m.DeleteGroup(req.Group)
		if err != nil {
			return group.Response{}, err
		}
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
			ReasoningEffort:  req.ReasoningEffort,
			PrivilegeMode:    req.PrivilegeMode,
			Admin:            req.Admin != nil && *req.Admin,
			SkipHistory:      req.SkipHistory != nil && *req.SkipHistory,
			AutoSuffixAlias:  req.AutoSuffixAlias,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.update_member":
		upd := group.UpdateMemberRequest{
			Group:    req.Group,
			Member:   req.Alias,
			NewAlias: req.NewAlias,
			Restart:  req.Restart,
		}
		if req.ClearRole {
			empty := ""
			upd.Role = &empty
		} else if req.Role != "" {
			r := req.Role
			upd.Role = &r
		}
		if req.ClearModel {
			empty := ""
			upd.ProviderOverride = &empty
			upd.ModelOverride = &empty
		} else if req.ProviderOverride != "" || req.ModelOverride != "" {
			if req.ProviderOverride != "" {
				p := req.ProviderOverride
				upd.ProviderOverride = &p
			}
			if req.ModelOverride != "" {
				mdl := req.ModelOverride
				upd.ModelOverride = &mdl
			}
		}
		if req.PrivilegeMode != "" {
			upd.PrivilegeMode = &req.PrivilegeMode
		}
		if req.ClearEffort {
			empty := ""
			upd.ReasoningEffort = &empty
		} else if req.ReasoningEffort != "" {
			eff := req.ReasoningEffort
			upd.ReasoningEffort = &eff
		}
		if req.WorktreeMode != "" {
			wt := req.WorktreeMode
			upd.WorktreeMode = &wt
		}
		upd.SkipHistory = req.SkipHistory
		if req.Admin != nil {
			adm := *req.Admin
			upd.Admin = &adm
		}
		_, uid, operator, err := m.groupCallerInfo(eng.Store(), req)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if !operator {
			historyOnly := group.UpdateMemberRequest{Group: req.Group, Member: req.Alias, SkipHistory: req.SkipHistory}
			if upd != historyOnly || upd.SkipHistory == nil || req.CallerIsMCP {
				return group.Response{}, invalidControl("only the operator may edit other member settings")
			}
			mem, err := m.setHistoryByAdmin(eng.Store(), uid, upd.Group, upd.Member, !*upd.SkipHistory)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			return group.Response{OK: true, Member: &mem}, nil
		}
		mem, err := m.UpdateGroupMember(ctx, upd)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.remove_member":
		mem, err := m.RemoveGroupMember(req.Group, req.Alias, req.ClosePane)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.reopen_member":
		mem, err := m.ReopenGroupMember(ctx, req.Group, req.Alias, req.ManagedHidden)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil

	case "group.wake":
		targets := append([]string(nil), req.Targets...)
		if strings.TrimSpace(req.Alias) != "" {
			targets = append(targets, strings.TrimSpace(req.Alias))
		}
		res, err := m.WakeGroupMembers(ctx, req.Group, targets, req.ManagedHidden)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{
			OK:         len(res.Failed) == 0,
			Members:    res.Woken,
			WakeResult: &res,
		}, nil

	case "group.hide":
		targets := append([]string(nil), req.Targets...)
		if strings.TrimSpace(req.Alias) != "" {
			targets = append(targets, strings.TrimSpace(req.Alias))
		}
		res, err := m.HideGroupSessions(req.Group, targets)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{
			OK:         len(res.Failed) == 0,
			HideResult: &res,
		}, nil

	case "group.send":
		if req.CallerIsMCP {
			return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
		}
		senderType := group.SenderHuman
		senderAlias := m.EffectiveUserName()
		senderAgentID := ""
		senderPaneUID := ""
		var callerMember *group.Member
		memberships, callerUID, operator, err := m.groupCallerInfo(eng.Store(), req)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if !operator {
			g, err := eng.Store().GetGroup(req.Group)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			for i := range memberships {
				if memberships[i].GroupID == g.ID {
					mem := memberships[i]
					callerMember = &mem
					senderType, senderAlias = group.SenderAgent, mem.Alias
					senderAgentID, senderPaneUID = mem.AgentID, mem.PaneUID
					break
				}
			}
			if senderType != group.SenderAgent {
				return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
			}
			if blind, berr := eng.Store().HasBlindActiveDispatchForPane(g.ID, callerUID); berr != nil {
				return group.Response{}, mapGroupErr(berr)
			} else if blind {
				return group.Response{}, invalidControl("group send is disabled during blind independent review or anonymous critique; reply to your active dispatch instead")
			}
			if callerMember != nil && strings.TrimSpace(req.ReplyTo) == "" {
				if activeDisp, ok, _ := eng.Store().FindActiveDispatchForPaneInGroup(g.ID, senderPaneUID); ok && (callerMember.Admin || isActiveGoalCoordForMsg(eng, g.ID, activeDisp.TriggerMsgCode, callerMember.ID)) {
					req.ReplyTo = activeDisp.TriggerMsgCode
				}
			}
			if req.Wait {
				pol := g.Policy.Normalize()
				if strings.TrimSpace(req.ReplyTo) != "" {
					if r, rerr := eng.Store().Round(g.ID, req.ReplyTo); rerr == nil && r.Mode != "" {
						pol.DispatchMode = r.Mode
					}
				}
				limit := pol.MaxParallelAgents
				if pol.DispatchMode == group.DispatchModeSequential {
					limit = 1
				}
				if limit <= 1 {
					if active, aerr := eng.Store().ActiveDispatches(g.ID); aerr == nil {
						for _, d := range active {
							if d.PaneUID == senderPaneUID && (d.Status == group.DispatchWorking || d.Status == group.DispatchDelivering || d.Status == group.DispatchPermission) {
								return group.Response{}, invalidControl("cannot use --wait while holding the only concurrency slot in this group; omit --wait or raise maxParallelAgents")
							}
						}
					}
				}
			}
		} else if strings.TrimSpace(req.Alias) != "" &&
			group.NormalizeAlias(req.Alias) != "human" &&
			!strings.EqualFold(config.SanitizeUserName(req.Alias), m.EffectiveUserName()) {
			return group.Response{}, invalidControl(group.ErrUnauthorized.Error())
		}

		res, err := eng.PostMessage(group.PostInput{
			GroupRef:        req.Group,
			SenderType:      senderType,
			Discuss:         req.Discuss,
			Any:             req.Any,
			SenderAlias:     senderAlias,
			SenderAgentID:   senderAgentID,
			SenderPaneUID:   senderPaneUID,
			ReplyToRef:      req.ReplyTo,
			Body:            req.Body,
			HandoffTo:       req.HandoffTo,
			HandoffExplicit: req.HandoffExplicit || len(req.HandoffTo) > 0,
			ReportBack:      req.ReportBack,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		warning := ""
		if !operator && callerMember != nil && !callerMember.Admin && len(res.Dispatches) == 0 && !res.LoopPaused && len(res.Message.Mentions) > 0 {
			goal, _ := eng.Store().ActiveGroupGoal(res.Group.ID, res.Message.RoundSeq)
			isCoord := goal != nil && goal.CoordinatorMemberID == callerMember.ID
			if !isCoord {
				warning = fmt.Sprintf("sent as note with 0 dispatches; non-admin group send does not wake peers (use GroupPost(handoff_to) / group reply --handoff during an active dispatch, or ask operator for /admin @%s)", callerMember.Alias)
			}
		}
		pauseReason := ""
		if res.LoopPaused {
			pauseReason = res.Group.LoopGuard.PauseReason
		}
		resp := group.Response{
			OK:              true,
			Group:           &res.Group,
			Message:         &res.Message,
			NoticeMessage:   res.NoticeMessage,
			Dispatches:      res.Dispatches,
			LoopPaused:      res.LoopPaused,
			PauseReason:     pauseReason,
			Warning:         warning,
			UnknownMentions: res.UnknownMentions,
			BatchID:         res.BatchID,
			Wave:            res.Wave,
		}
		if req.Wait && len(res.Dispatches) > 0 {
			timeout := time.Duration(req.TimeoutMs) * time.Millisecond
			if timeout <= 0 {
				timeout = time.Duration(res.Group.Policy.Normalize().ReplyTimeoutSec) * time.Second
			}
			deadline := time.Now().Add(timeout)
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			for {
				allDone := true
				resp.Dispatches = nil
				for _, d := range res.Dispatches {
					latest, err := eng.Store().GetDispatch(d.ID)
					if err != nil {
						return group.Response{}, mapGroupErr(err)
					}
					resp.Dispatches = append(resp.Dispatches, latest)
					allDone = allDone && group.IsTerminalDispatchStatus(latest.Status)
				}
				if allDone {
					break
				}
				if !time.Now().Before(deadline) {
					resp.TimedOut = true
					resp.OK = false
					break
				}
				select {
				case <-ctx.Done():
					return resp, ctx.Err()
				case <-timer.C:
				case <-ticker.C:
				}
			}
			repliedCount, failedOrCancelled := 0, 0
			for _, d := range resp.Dispatches {
				switch d.Status {
				case group.DispatchReplied:
					repliedCount++
				case group.DispatchSkipped:
					// Thoughtful opt-out is not an error.
				case group.DispatchFailed, group.DispatchTimeout, group.DispatchCancelled:
					failedOrCancelled++
				}
				if d.ReplyMsgSeq == 0 {
					continue
				}
				msg, err := eng.Store().GetMessageByRef(d.GroupID, fmt.Sprint(d.ReplyMsgSeq))
				if err != nil {
					return group.Response{}, mapGroupErr(err)
				}
				resp.Messages = append(resp.Messages, msg)
			}
			if res.Message.Intent == group.IntentAny {
				if repliedCount == 0 && failedOrCancelled > 0 {
					resp.OK = false
				}
			} else if failedOrCancelled > 0 {
				resp.OK = false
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
			GroupRef:        req.Group,
			DispatchID:      req.DispatchID,
			PaneUID:         resolvedUID,
			MemberAlias:     req.Alias,
			ReplyToRef:      req.ReplyTo,
			Body:            req.Body,
			CaptureSource:   group.CaptureCLIReply,
			HandoffTo:       req.HandoffTo,
			HandoffExplicit: req.HandoffExplicit,
			ReportBack:      req.ReportBack,
		}
		if resolvedUID == "" || strings.TrimSpace(req.DispatchID) == "" {
			return group.Response{}, invalidControl("reply requires a member pane and an explicit dispatch ID")
		}
		res, err := eng.SettleReplyDetailed(settleIn)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if disp != nil && res.Dispatch.ID != "" && (res.Settled || group.IsTerminalDispatchStatus(res.Dispatch.Status)) {
			disp.replyReceived(res.Dispatch.ID)
		}
		return group.Response{
			OK:            true,
			Message:       &res.Message,
			Dispatch:      &res.Dispatch,
			Dispatches:    res.Dispatches,
			LoopPaused:    res.LoopPaused,
			PauseReason:   res.PauseReason,
			NoticeMessage: res.NoticeMessage,
			Warning:       res.Warning,
			Settled:       res.Settled,
			BatchID:       res.BatchID,
			Wave:          res.Wave,
		}, nil

	case "group.pass":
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
		if resolvedUID == "" || strings.TrimSpace(req.DispatchID) == "" {
			return group.Response{}, invalidControl("pass requires a member pane and an explicit dispatch ID")
		}
		reason := req.Reason
		if strings.TrimSpace(reason) == "" {
			reason = req.Body
		}
		res, err := eng.SettlePass(group.PassInput{
			GroupRef:      req.Group,
			DispatchID:    req.DispatchID,
			PaneUID:       resolvedUID,
			MemberAlias:   req.Alias,
			Reason:        reason,
			CaptureSource: group.CaptureCLIReply,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if disp != nil && res.Dispatch.ID != "" && (res.Settled || group.IsTerminalDispatchStatus(res.Dispatch.Status)) {
			disp.replyReceived(res.Dispatch.ID)
		}
		return group.Response{
			OK:            true,
			Dispatch:      &res.Dispatch,
			Settled:       res.Settled,
			AllPassed:     res.AllPassed,
			NoticeMessage: res.NoticeMessage,
		}, nil

	case "group.claim":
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
		if resolvedUID == "" || strings.TrimSpace(req.DispatchID) == "" {
			return group.Response{}, invalidControl("claim requires a member pane and an explicit dispatch ID")
		}
		res, err := eng.ClaimDispatch(group.ClaimInput{
			GroupRef:    req.Group,
			DispatchID:  req.DispatchID,
			PaneUID:     resolvedUID,
			MemberAlias: req.Alias,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		if disp != nil && !res.Claimed && res.Dispatch.ID != "" && group.IsTerminalDispatchStatus(res.Dispatch.Status) {
			disp.replyReceived(res.Dispatch.ID)
		}
		return group.Response{
			OK:          true,
			Claimed:     res.Claimed,
			WinnerAlias: res.WinnerAlias,
			Dispatch:    &res.Dispatch,
			Dispatches:  res.Cancelled,
		}, nil

	case "group.round":
		round, err := eng.Store().Round(req.Group, req.RoundRef)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Round: &round}, nil
	case "group.summarize":
		res, err := eng.Summarize(req.Group, req.RoundRef, req.Alias)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Message: &res.Message, Dispatches: res.Dispatches}, nil
	case "group.critique":
		anonymous := true
		if req.Anonymous != nil {
			anonymous = *req.Anonymous
		}
		res, err := eng.Critique(req.Group, req.RoundRef, req.Targets, anonymous)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &res.Group, Message: &res.Message, Dispatches: res.Dispatches}, nil
	case "group.council":
		anonymous := true
		if req.Anonymous != nil {
			anonymous = *req.Anonymous
		}
		res, err := m.StartCouncil(ctx, CouncilRequest{
			GroupRef:  req.Group,
			Reviewers: req.Reviewers,
			Chair:     req.Chair,
			Prompt:    req.Body,
			Anonymous: anonymous,
			Wait:      req.Wait,
			Timeout:   time.Duration(req.TimeoutMs) * time.Millisecond,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{
			OK:         res.OK,
			Group:      &res.Group,
			Message:    &res.Message,
			Dispatches: res.Dispatches,
			Messages:   res.Messages,
			TimedOut:   res.TimedOut,
			Council:    &res.Status,
		}, nil
	case "group.goal":
		if strings.TrimSpace(req.Body) == "" && strings.TrimSpace(req.RoundRef) != "" {
			goal, err := eng.Store().GetGroupGoal(req.Group, req.RoundRef)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			return group.Response{OK: true, Goal: goal}, nil
		}
		var maxDispatches, roundTimeout int
		if req.PolicyPatch != nil {
			if req.PolicyPatch.MaxDispatchesPerRound != nil {
				maxDispatches = *req.PolicyPatch.MaxDispatchesPerRound
			}
			if req.PolicyPatch.RoundTimeoutSec != nil {
				roundTimeout = *req.PolicyPatch.RoundTimeoutSec
			}
		} else if req.Policy != nil {
			maxDispatches = req.Policy.MaxDispatchesPerRound
			roundTimeout = req.Policy.RoundTimeoutSec
		}
		res, err := eng.StartGroupGoal(group.GroupGoalInput{
			GroupRef:              req.Group,
			SenderAlias:           m.EffectiveUserName(),
			Coordinator:           req.GoalCoordinator,
			Objective:             req.Body,
			MaxWaves:              req.MaxWaves,
			MaxDispatchesPerRound: maxDispatches,
			RoundTimeoutSec:       roundTimeout,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		resp := group.Response{
			OK:         true,
			Group:      &res.Group,
			Goal:       &res.Goal,
			Message:    &res.Message,
			Dispatches: res.Dispatches,
		}
		if req.Wait {
			timeout := time.Duration(req.TimeoutMs) * time.Millisecond
			if timeout <= 0 {
				timeout = time.Duration(res.Group.Policy.Normalize().RoundTimeoutSec) * time.Second
			}
			deadline := time.Now().Add(timeout)
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			ticker := time.NewTicker(150 * time.Millisecond)
			defer ticker.Stop()
			for {
				latestGoal, gerr := eng.Store().GetGroupGoal(res.Group.ID, res.Message.Code)
				if gerr == nil && latestGoal != nil {
					resp.Goal = latestGoal
					if latestGoal.Status != group.GroupGoalActive {
						break
					}
				}
				if r, rerr := eng.Store().Round(res.Group.ID, res.Message.Code); rerr == nil && r.Active == 0 {
					activeGoal, _ := eng.Store().ActiveGroupGoal(res.Group.ID, res.Message.RoundSeq)
					if activeGoal == nil {
						break
					}
				}
				if !time.Now().Before(deadline) {
					resp.TimedOut = true
					resp.OK = false
					break
				}
				select {
				case <-ctx.Done():
					return group.Response{}, ctx.Err()
				case <-timer.C:
					resp.TimedOut = true
					resp.OK = false
				case <-ticker.C:
				}
				if resp.TimedOut {
					break
				}
			}
		}
		return resp, nil
	case "group.history":
		if req.SinceSeq < 0 || req.BeforeSeq < 0 {
			return group.Response{}, invalidControl("sinceSeq and beforeSeq must be non-negative")
		}
		if req.Limit < 0 {
			return group.Response{}, invalidControl("limit must be non-negative")
		}
		if req.SinceSeq > 0 && req.BeforeSeq > 0 {
			return group.Response{}, invalidControl("sinceSeq and beforeSeq are mutually exclusive")
		}
		if req.BeforeSeq > 0 || req.SinceSeq <= 0 {
			msgs, hasMore, err := eng.Store().ListMessagesBefore(req.Group, req.BeforeSeq, req.Limit)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			return group.Response{OK: true, Messages: msgs, HasMore: hasMore}, nil
		}
		msgs, hasMore, err := eng.Store().ListMessagesSince(req.Group, req.SinceSeq, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs, HasMore: hasMore}, nil

	case "group.search":
		msgs, err := eng.Store().SearchMessages(req.Group, req.Query, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs}, nil

	case "group.decisions":
		var roundSeq int64
		if strings.TrimSpace(req.RoundRef) != "" {
			r, err := eng.Store().Round(req.Group, req.RoundRef)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			roundSeq = r.Root
		}
		msgs, err := eng.Store().ListDecisionsWithOptions(req.Group, roundSeq, req.Limit, req.IncludeSuperseded)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Messages: msgs}, nil

	case "group.round_summaries":
		if req.Limit < 0 {
			return group.Response{}, invalidControl("limit must be non-negative")
		}
		summaries, err := eng.Store().ListRecentRoundSummaries(req.Group, 0, req.Limit)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, RoundSummaries: summaries}, nil

	case "group.decision":
		if len(req.SupersedeRefs) > 0 {
			if _, err := eng.Store().ValidateDecisionRefs(req.Group, req.SupersedeRefs); err != nil {
				return group.Response{}, mapGroupErr(err)
			}
		}
		replyTo := ""
		if strings.TrimSpace(req.RoundRef) != "" {
			r, err := eng.Store().Round(req.Group, req.RoundRef)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
			replyTo = r.Messages[0].Code
		} else if r, err := eng.Store().Round(req.Group, ""); err == nil {
			replyTo = r.Messages[0].Code
		} else if !errors.Is(err, group.ErrMessageNotFound) {
			return group.Response{}, mapGroupErr(err)
		}
		res, err := eng.PostMessage(group.PostInput{
			GroupRef:    req.Group,
			SenderType:  group.SenderHuman,
			SenderAlias: m.EffectiveUserName(),
			ReplyToRef:  replyTo,
			Intent:      "decision",
			Body:        req.Body,
		})
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		var superseded []string
		if len(req.SupersedeRefs) > 0 {
			superseded, err = eng.Store().RecordDecisionSupersedes(res.Group.ID, res.Message.Code, req.SupersedeRefs)
			if err != nil {
				return group.Response{}, mapGroupErr(err)
			}
		}
		return group.Response{
			OK:              true,
			Group:           &res.Group,
			Message:         &res.Message,
			SupersededCodes: superseded,
		}, nil

	case "group.continue":
		res, err := eng.ContinueRound(req.Group, req.RoundRef, req.ExtraHops)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Group: &res.Group, Message: &res.Message, Dispatches: res.Dispatches}, nil

	case "group.stop":
		cancelled, err := m.StopRoundDispatches(req.Group, req.RoundRef, req.Alias)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Dispatches: cancelled, Cancelled: len(cancelled)}, nil

	case "group.clear":
		resetCount, err := m.ClearGroup(ctx, req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, ResetMembers: resetCount}, nil

	case "group.compact":
		compacted, err := m.CompactGroupMembers(ctx, req.Group, req.Alias)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, CompactedMembers: compacted}, nil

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

func (m *WorkspaceManager) setHistoryByAdmin(store *group.Store, uid, ref, alias string, enabled bool) (group.Member, error) {
	mem, err := store.SetMemberHistoryByAdmin(ref, uid, alias, enabled)
	if err != nil {
		return group.Member{}, err
	}
	m.clearGroupMemberSessionDigest(mem.ID)
	m.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "updated", mem.AgentID)
	mem.ID, mem.PaneUID, mem.WorkspaceUID = "", "", ""
	return mem, nil
}

// DeleteGroup stops active dispatches, deletes the group, and publishes group.deleted.
func (m *WorkspaceManager) DeleteGroup(ref string) (group.Group, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	if _, err := m.StopGroupDispatches(ref, ""); err != nil {
		return group.Group{}, mapGroupErr(err)
	}
	members, err := eng.Store().ListMembers(ref)
	if err != nil {
		return group.Group{}, mapGroupErr(err)
	}
	g, err := eng.Store().DeleteGroup(ref)
	if err != nil {
		return group.Group{}, mapGroupErr(err)
	}
	disp.clearGroupSessions(g.ID)
	disp.clearGroupAutoCompact(g.ID)
	for _, mem := range members {
		disp.bindTerminal(mem.ID, groupTerminalBinding{})
	}
	m.mu.Lock()
	for _, ws := range m.workspaces {
		var hiddenIDs, visibleIDs []int
		for _, p := range ws.Panes {
			if p == nil || p.OwnerGroupID != g.ID {
				continue
			}
			if p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0 {
				hiddenIDs = append(hiddenIDs, p.ID)
			} else {
				visibleIDs = append(visibleIDs, p.ID)
			}
		}
		for _, id := range hiddenIDs {
			if p := ws.Panes[id]; p != nil && m.closePaneLocked(ws, id) != nil {
				p.OwnerGroupID = ""
			}
		}
		for _, id := range visibleIDs {
			p := ws.Panes[id]
			if p == nil {
				continue
			}
			// Keep the workspace usable even if its only remaining pane belongs to this group.
			if len(ws.Panes) == 1 {
				m.newWorkspaceTabLocked(ws, PaneTerminal)
			}
			if m.closePaneLocked(ws, id) != nil {
				p.OwnerGroupID = ""
			}
		}
	}
	m.mu.Unlock()
	m.emitChange()
	m.publishGroupEvent("group.deleted", g.ID, "", g.Name, "")
	return g, nil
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
