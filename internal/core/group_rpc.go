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

type groupRPCHandler func(m *WorkspaceManager, ctx context.Context, eng *group.Engine, disp *groupDispatcher, req group.Request) (group.Response, error)

var groupRPCHandlers = map[string]groupRPCHandler{
	"group.presets":         (*WorkspaceManager).groupRPCPresets,
	"group.create":          (*WorkspaceManager).groupRPCCreate,
	"group.list":            (*WorkspaceManager).groupRPCList,
	"group.archive":         (*WorkspaceManager).groupRPCArchive,
	"group.unarchive":       (*WorkspaceManager).groupRPCUnarchive,
	"group.show":            (*WorkspaceManager).groupRPCShow,
	"group.delete":          (*WorkspaceManager).groupRPCDelete,
	"group.topic":           (*WorkspaceManager).groupRPCTopic,
	"group.policy":          (*WorkspaceManager).groupRPCPolicy,
	"group.candidates":      (*WorkspaceManager).groupRPCCandidates,
	"group.add_member":      (*WorkspaceManager).groupRPCAddMember,
	"group.update_member":   (*WorkspaceManager).groupRPCUpdateMember,
	"group.remove_member":   (*WorkspaceManager).groupRPCRemoveMember,
	"group.reopen_member":   (*WorkspaceManager).groupRPCReopenMember,
	"group.wake":            (*WorkspaceManager).groupRPCWake,
	"group.hide":            (*WorkspaceManager).groupRPCHide,
	"group.send":            (*WorkspaceManager).groupRPCSend,
	"group.reply":           (*WorkspaceManager).groupRPCReply,
	"group.pass":            (*WorkspaceManager).groupRPCPass,
	"group.claim":           (*WorkspaceManager).groupRPCClaim,
	"group.round":           (*WorkspaceManager).groupRPCRound,
	"group.summarize":       (*WorkspaceManager).groupRPCSummarize,
	"group.critique":        (*WorkspaceManager).groupRPCCritique,
	"group.council":         (*WorkspaceManager).groupRPCCouncil,
	"group.goal":            (*WorkspaceManager).groupRPCGoal,
	"group.history":         (*WorkspaceManager).groupRPCHistory,
	"group.search":          (*WorkspaceManager).groupRPCSearch,
	"group.decisions":       (*WorkspaceManager).groupRPCDecisions,
	"group.round_summaries": (*WorkspaceManager).groupRPCRoundSummaries,
	"group.decision":        (*WorkspaceManager).groupRPCDecision,
	"group.continue":        (*WorkspaceManager).groupRPCContinue,
	"group.stop":            (*WorkspaceManager).groupRPCStop,
	"group.clear":           (*WorkspaceManager).groupRPCClear,
	"group.compact":         (*WorkspaceManager).groupRPCCompact,
	"group.export":          (*WorkspaceManager).groupRPCExport,
}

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

// verifiedCallerPaneUID resolves a Unix-socket peer PID back to a managed
// pane UID by walking the ancestor chain across native-agent command PIDs and
// terminal shell PIDs (with a session-ID fallback for reparented children).
// Returns "" for in-process callers (peerPID <= 0 or peerPID == os.Getpid()) and external shells.
func (m *WorkspaceManager) verifiedCallerPaneUID(peerPID int) string {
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

func (m *WorkspaceManager) authorizeGroupRPC(store *group.Store, op string, req group.Request) error {
	switch op {
	case "group.presets", "group.create", "group.list", "group.archive", "group.unarchive",
		"group.delete", "group.topic", "group.policy", "group.candidates",
		"group.add_member", "group.remove_member", "group.reopen_member", "group.wake", "group.hide",
		"group.summarize", "group.critique", "group.council", "group.goal", "group.continue",
		"group.decision", "group.stop", "group.clear", "group.export":
		_, operator, err := m.groupCaller(store, req)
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
		memberships, callerUID, operator, err := m.groupCallerInfo(store, req)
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

func (m *WorkspaceManager) muxGroup(ctx context.Context, req group.Request) (group.Response, error) {
	return m.muxGroupWithPeerPID(ctx, 0, req)
}

func (m *WorkspaceManager) muxGroupWithPeerPID(ctx context.Context, peerPID int, req group.Request) (group.Response, error) {
	if verified := m.verifiedCallerPaneUID(peerPID); verified != "" {
		req.CallerPaneUID = verified
		req.CallerPaneRef = ""
	}
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Response{}, err
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if err := m.authorizeGroupRPC(eng.Store(), op, req); err != nil {
		return group.Response{}, err
	}
	h, ok := groupRPCHandlers[op]
	if !ok {
		return group.Response{}, invalidControl(fmt.Sprintf("unknown group op %q", req.Op))
	}
	return h(m, ctx, eng, disp, req)
}

func (m *WorkspaceManager) groupRPCPresets(_ context.Context, _ *group.Engine, _ *groupDispatcher, _ group.Request) (group.Response, error) {
	return group.Response{OK: true, Presets: m.ListGroupPresets()}, nil
}

func (m *WorkspaceManager) groupRPCCreate(ctx context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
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
}

func (m *WorkspaceManager) groupRPCList(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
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

func (m *WorkspaceManager) groupRPCArchive(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := m.ArchiveGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (m *WorkspaceManager) groupRPCUnarchive(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := m.UnarchiveGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (m *WorkspaceManager) groupRPCShow(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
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
}

func (m *WorkspaceManager) groupRPCDelete(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := m.DeleteGroup(req.Group)
	if err != nil {
		return group.Response{}, err
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (m *WorkspaceManager) groupRPCTopic(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	g, err := eng.Store().UpdateGroupTopic(req.Group, req.Topic)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	m.publishGroupEvent("group.updated", g.ID, "", "topic", g.Topic)
	return group.Response{OK: true, Group: &g}, nil
}

func (m *WorkspaceManager) groupRPCPolicy(_ context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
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
