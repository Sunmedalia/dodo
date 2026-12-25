package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"dodo/internal/group"
	"dodo/internal/terminal"
)

type groupRPCHandler func(s *GroupService, ctx context.Context, eng *group.Engine, disp *groupDispatcher, req group.Request) (group.Response, error)

var groupRPCHandlers = map[string]groupRPCHandler{
	"group.presets":         (*GroupService).groupRPCPresets,
	"group.create":          (*GroupService).groupRPCCreate,
	"group.list":            (*GroupService).groupRPCList,
	"group.archive":         (*GroupService).groupRPCArchive,
	"group.unarchive":       (*GroupService).groupRPCUnarchive,
	"group.show":            (*GroupService).groupRPCShow,
	"group.delete":          (*GroupService).groupRPCDelete,
	"group.topic":           (*GroupService).groupRPCTopic,
	"group.policy":          (*GroupService).groupRPCPolicy,
	"group.candidates":      (*GroupService).groupRPCCandidates,
	"group.add_member":      (*GroupService).groupRPCAddMember,
	"group.update_member":   (*GroupService).groupRPCUpdateMember,
	"group.remove_member":   (*GroupService).groupRPCRemoveMember,
	"group.reopen_member":   (*GroupService).groupRPCReopenMember,
	"group.wake":            (*GroupService).groupRPCWake,
	"group.hide":            (*GroupService).groupRPCHide,
	"group.send":            (*GroupService).groupRPCSend,
	"group.reply":           (*GroupService).groupRPCReply,
	"group.pass":            (*GroupService).groupRPCPass,
	"group.claim":           (*GroupService).groupRPCClaim,
	"group.round":           (*GroupService).groupRPCRound,
	"group.summarize":       (*GroupService).groupRPCSummarize,
	"group.critique":        (*GroupService).groupRPCCritique,
	"group.council":         (*GroupService).groupRPCCouncil,
	"group.goal":            (*GroupService).groupRPCGoal,
	"group.history":         (*GroupService).groupRPCHistory,
	"group.search":          (*GroupService).groupRPCSearch,
	"group.decisions":       (*GroupService).groupRPCDecisions,
	"group.round_summaries": (*GroupService).groupRPCRoundSummaries,
	"group.decision":        (*GroupService).groupRPCDecision,
	"group.continue":        (*GroupService).groupRPCContinue,
	"group.stop":            (*GroupService).groupRPCStop,
	"group.clear":           (*GroupService).groupRPCClear,
	"group.compact":         (*GroupService).groupRPCCompact,
	"group.export":          (*GroupService).groupRPCExport,
}

func (s *GroupService) StopGroupDispatches(groupRef, alias string) ([]group.Dispatch, error) {
	return s.StopRoundDispatches(groupRef, "", alias)
}

func (s *GroupService) StopRoundDispatches(groupRef, roundRef, alias string) ([]group.Dispatch, error) {
	eng, disp, err := s.groupEngine()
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
func (s *GroupService) groupCallerInfo(store *group.Store, req group.Request) ([]group.Member, string, bool, error) {
	m := s.mgr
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
		if _, p, err := m.mux().resolveTargetLocked(ref); err == nil && p != nil {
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
	if _, p, err := m.mux().resolveTargetLocked(ref); err == nil && p != nil {
		uid = p.UID
		operator = p.Kind == PaneTerminal && p.ExternalAgentStatus() == nil && p.DetectedAgentStatus() == nil
	}
	m.mu.RUnlock()
	members, err := store.FindMembersByPaneUID(uid)
	return members, uid, operator && len(members) == 0, err
}

func (s *GroupService) groupCaller(store *group.Store, req group.Request) ([]group.Member, bool, error) {
	members, _, operator, err := s.groupCallerInfo(store, req)
	return members, operator, err
}

// registerAgentCmdPID records a direct child command PID spawned by a native
// PaneAgent so Unix-socket peer-PID checks can attribute RPCs back to the pane
// even if DODO_PANE_UID/DODO_PANE_REF are unset.
func (s *GroupService) registerAgentCmdPID(pid int, paneUID string) func() {
	if s == nil || pid <= 0 || strings.TrimSpace(paneUID) == "" {
		return nil
	}
	s.agentCmdPIDMu.Lock()
	if s.agentCmdPIDs == nil {
		s.agentCmdPIDs = make(map[int]string)
	}
	s.agentCmdPIDs[pid] = paneUID
	s.agentCmdPIDMu.Unlock()
	return func() {
		s.agentCmdPIDMu.Lock()
		if s.agentCmdPIDs[pid] == paneUID {
			delete(s.agentCmdPIDs, pid)
		}
		s.agentCmdPIDMu.Unlock()
	}
}

func (s *GroupService) agentCmdPaneUID(pid int) string {
	if s == nil || pid <= 0 {
		return ""
	}
	s.agentCmdPIDMu.Lock()
	uid := s.agentCmdPIDs[pid]
	s.agentCmdPIDMu.Unlock()
	return uid
}

// verifiedCallerPaneUID resolves a Unix-socket peer PID back to a managed
// pane UID by walking the ancestor chain across native-agent command PIDs and
// terminal shell PIDs (with a session-ID fallback for reparented children).
// Returns "" for in-process callers (peerPID <= 0 or peerPID == os.Getpid()) and external shells.
func (s *GroupService) verifiedCallerPaneUID(peerPID int) string {
	if s == nil || s.mgr == nil || peerPID <= 0 || peerPID == os.Getpid() {
		return ""
	}
	m := s.mgr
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
		if uid := s.agentCmdPaneUID(cur); uid != "" {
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

func (s *GroupService) authorizeGroupRPC(store *group.Store, op string, req group.Request) error {
	switch op {
	case "group.presets", "group.create", "group.list", "group.archive", "group.unarchive",
		"group.delete", "group.topic", "group.policy", "group.candidates",
		"group.add_member", "group.remove_member", "group.reopen_member", "group.wake", "group.hide",
		"group.summarize", "group.critique", "group.council", "group.goal", "group.continue",
		"group.decision", "group.stop", "group.clear", "group.export":
		_, operator, err := s.groupCaller(store, req)
		if err != nil {
			return mapGroupErr(err)
		}
		if !operator {
			if req.CallerIsMCP {
				return invalidControl(group.ErrUnauthorized.Error())
			}
			return invalidControl("only the operator may " + strings.TrimPrefix(op, "group."))
		}

	case "group.show", "group.history", "group.round", "group.decisions", "group.round_summaries", "group.search":
		memberships, callerUID, operator, err := s.groupCallerInfo(store, req)
		if err != nil {
			return mapGroupErr(err)
		}
		if !operator {
			if len(memberships) == 0 {
				return invalidControl(group.ErrUnauthorized.Error())
			}
			g, err := store.GetGroup(req.Group)
			if err != nil {
				return mapGroupErr(err)
			}
			joined := false
			for _, mem := range memberships {
				if mem.GroupID == g.ID {
					if mem.SkipHistory && op != "group.show" {
						return invalidControl("group history is disabled for this member")
					}
					joined = true
					break
				}
			}
			if !joined {
				return invalidControl(group.ErrUnauthorized.Error())
			}
			if blind, berr := store.HasBlindActiveDispatchForPane(g.ID, callerUID); berr != nil {
				return mapGroupErr(berr)
			} else if blind {
				return invalidControl("group read tools are disabled during blind independent review or anonymous critique; rely on the provided context envelope")
			}
		}
	}
	return nil
}

func (s *GroupService) muxGroup(ctx context.Context, req group.Request) (group.Response, error) {
	return s.muxGroupWithPeerPID(ctx, 0, req)
}

func (s *GroupService) muxGroupWithPeerPID(ctx context.Context, peerPID int, req group.Request) (group.Response, error) {
	if verified := s.verifiedCallerPaneUID(peerPID); verified != "" {
		req.CallerPaneUID = verified
		req.CallerPaneRef = ""
	}
	eng, disp, err := s.groupEngine()
	if err != nil {
		return group.Response{}, err
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if err := s.authorizeGroupRPC(eng.Store(), op, req); err != nil {
		return group.Response{}, err
	}
	h, ok := groupRPCHandlers[op]
	if !ok {
		return group.Response{}, invalidControl(fmt.Sprintf("unknown group op %q", req.Op))
	}
	return h(s, ctx, eng, disp, req)
}

func (s *GroupService) groupRPCPresets(_ context.Context, _ *group.Engine, _ *groupDispatcher, _ group.Request) (group.Response, error) {
	return group.Response{OK: true, Presets: s.ListGroupPresets()}, nil
}

func (s *GroupService) groupRPCCreate(ctx context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	if strings.TrimSpace(req.Preset) != "" {
		res, err := s.CreateGroupFromPreset(ctx, req.Name, req.Topic, req.Preset, req.WorkspaceID, req.Policy, req.PolicyPatch)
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
	m := s.mgr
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
	s.publishGroupEvent("group.created", g.ID, "", g.Name, g.Topic)
	return group.Response{OK: true, Group: &g}, nil
}

func (s *GroupService) groupRPCList(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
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
}

func (s *GroupService) groupRPCArchive(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := s.ArchiveGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (s *GroupService) groupRPCUnarchive(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := s.UnarchiveGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (s *GroupService) groupRPCShow(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := eng.Store().GetGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Response{}, invalidControl(err.Error())
	}
	members = s.enrichMembers(g.ID, members)
	active, _ := eng.Store().ActiveDispatches(g.ID)
	_, callerUID, operator, _ := s.groupCallerInfo(eng.Store(), req)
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
}

func (s *GroupService) groupRPCDelete(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := s.DeleteGroup(req.Group)
	if err != nil {
		return group.Response{}, err
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (s *GroupService) groupRPCTopic(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := eng.Store().UpdateGroupTopic(req.Group, req.Topic)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	s.publishGroupEvent("group.updated", g.ID, "", "topic", g.Topic)
	return group.Response{OK: true, Group: &g}, nil
}

func (s *GroupService) groupRPCPolicy(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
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
	s.publishGroupEvent("group.updated", updated.ID, "", "policy", "")
	return group.Response{OK: true, Group: &updated}, nil
}

func (s *GroupService) setHistoryByAdmin(store *group.Store, uid, ref, alias string, enabled bool) (group.Member, error) {
	mem, err := store.SetMemberHistoryByAdmin(ref, uid, alias, enabled)
	if err != nil {
		return group.Member{}, err
	}
	s.clearGroupMemberSessionDigest(mem.ID)
	s.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "updated", mem.AgentID)
	mem.ID, mem.PaneUID, mem.WorkspaceUID = "", "", ""
	return mem, nil
}

// DeleteGroup stops active dispatches, deletes the group, and publishes group.deleted.
func (s *GroupService) DeleteGroup(ref string) (group.Group, error) {
	eng, disp, err := s.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	if _, err := s.StopGroupDispatches(ref, ""); err != nil {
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
	m := s.mgr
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
	s.publishGroupEvent("group.deleted", g.ID, "", g.Name, "")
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
