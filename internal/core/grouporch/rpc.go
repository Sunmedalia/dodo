package grouporch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

type groupRPCHandler func(s *Service, ctx context.Context, eng *group.Engine, disp *Dispatcher, req group.Request) (group.Response, error)

var groupRPCHandlers = map[string]groupRPCHandler{
	"group.presets":         (*Service).groupRPCPresets,
	"group.create":          (*Service).groupRPCCreate,
	"group.list":            (*Service).groupRPCList,
	"group.archive":         (*Service).groupRPCArchive,
	"group.unarchive":       (*Service).groupRPCUnarchive,
	"group.show":            (*Service).groupRPCShow,
	"group.delete":          (*Service).groupRPCDelete,
	"group.topic":           (*Service).groupRPCTopic,
	"group.policy":          (*Service).groupRPCPolicy,
	"group.candidates":      (*Service).groupRPCCandidates,
	"group.add_member":      (*Service).groupRPCAddMember,
	"group.update_member":   (*Service).groupRPCUpdateMember,
	"group.remove_member":   (*Service).groupRPCRemoveMember,
	"group.reopen_member":   (*Service).groupRPCReopenMember,
	"group.wake":            (*Service).groupRPCWake,
	"group.hide":            (*Service).groupRPCHide,
	"group.send":            (*Service).groupRPCSend,
	"group.reply":           (*Service).groupRPCReply,
	"group.pass":            (*Service).groupRPCPass,
	"group.claim":           (*Service).groupRPCClaim,
	"group.round":           (*Service).groupRPCRound,
	"group.summarize":       (*Service).groupRPCSummarize,
	"group.critique":        (*Service).groupRPCCritique,
	"group.council":         (*Service).groupRPCCouncil,
	"group.goal":            (*Service).groupRPCGoal,
	"group.history":         (*Service).groupRPCHistory,
	"group.search":          (*Service).groupRPCSearch,
	"group.decisions":       (*Service).groupRPCDecisions,
	"group.round_summaries": (*Service).groupRPCRoundSummaries,
	"group.decision":        (*Service).groupRPCDecision,
	"group.continue":        (*Service).groupRPCContinue,
	"group.stop":            (*Service).groupRPCStop,
	"group.clear":           (*Service).groupRPCClear,
	"group.compact":         (*Service).groupRPCCompact,
	"group.export":          (*Service).groupRPCExport,
	"group.retry":           (*Service).groupRPCRetry,
	"group.dispatches":      (*Service).groupRPCDispatches,
	"group.live_state":      (*Service).groupRPCLiveState,
	"group.recent_rounds":   (*Service).groupRPCRecentRounds,
	"group.start_task":      (*Service).groupRPCStartTask,
	"group.member_models":   (*Service).groupRPCMemberModels,
	"group.bind_pane":       (*Service).groupRPCBindPane,
}

func invalidControl(msg string) error {
	return appport.NewError(appport.CodeInvalidArgument, msg)
}

func mapGroupErr(err error) error {
	if errors.Is(err, group.ErrGroupNotFound) ||
		errors.Is(err, group.ErrMemberNotFound) ||
		errors.Is(err, group.ErrMessageNotFound) ||
		errors.Is(err, group.ErrDispatchNotFound) {
		return appport.WrapError(appport.CodeNotFound, err.Error(), err)
	}
	return appport.WrapError(appport.CodeInvalidArgument, err.Error(), err)
}

// GroupCallerInfo resolves caller group memberships, normalized pane UID, and
// whether the caller holds operator privileges. A pane that belongs to another
// group or can no longer be resolved never acquires operator routing privileges.
// MCP bridge callers are strictly unprivileged and fail closed without a member pane identity.
func (s *Service) GroupCallerInfo(store *group.Store, req group.Request) ([]group.Member, string, bool, error) {
	ref := strings.TrimSpace(req.CallerPaneUID)
	if ref == "" {
		ref = strings.TrimSpace(req.CallerPaneRef)
	}
	if req.CallerIsMCP {
		if ref == "" {
			return nil, "", false, nil
		}
		uid := ref
		if s != nil && s.panes != nil {
			if info, ok := s.panes.ResolvePane(ref); ok {
				uid = info.UID
			}
		}
		members, err := store.FindMembersByPaneUID(uid)
		return members, uid, false, err
	}
	if ref == "" {
		return nil, "", true, nil
	}
	uid, operator := ref, false
	if s != nil && s.panes != nil {
		if info, ok := s.panes.ResolvePane(ref); ok {
			uid = info.UID
			operator = info.Kind == PaneKindTerminal && info.External == nil && info.Detected == nil
		}
	}
	members, err := store.FindMembersByPaneUID(uid)
	return members, uid, operator && len(members) == 0, err
}

func (s *Service) groupCaller(store *group.Store, req group.Request) ([]group.Member, bool, error) {
	members, _, operator, err := s.GroupCallerInfo(store, req)
	return members, operator, err
}

// RegisterAgentCmdPID records a direct child command PID spawned by a native
// PaneAgent so Unix-socket peer-PID checks can attribute RPCs back to the pane
// even if DODO_PANE_UID/DODO_PANE_REF are unset.
func (s *Service) RegisterAgentCmdPID(pid int, paneUID string) func() {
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

func (s *Service) agentCmdPaneUID(pid int) string {
	if s == nil || pid <= 0 {
		return ""
	}
	s.agentCmdPIDMu.Lock()
	uid := s.agentCmdPIDs[pid]
	s.agentCmdPIDMu.Unlock()
	return uid
}

// VerifiedCallerPaneUID resolves a Unix-socket peer PID back to a managed
// pane UID by walking the ancestor chain across native-agent command PIDs and
// terminal shell PIDs (with a session-ID fallback for reparented children).
// Returns "" for in-process callers (peerPID <= 0 or peerPID == os.Getpid()) and external shells.
func (s *Service) VerifiedCallerPaneUID(peerPID int) string {
	if s == nil || peerPID <= 0 || peerPID == os.Getpid() {
		return ""
	}
	var termShellPIDs map[int]string
	if s.termIO != nil {
		termShellPIDs = s.termIO.TerminalShellPIDs()
	}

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

func (s *Service) authorizeGroupRPC(store *group.Store, op string, req group.Request) error {
	switch op {
	case "group.presets", "group.create", "group.list", "group.archive", "group.unarchive",
		"group.delete", "group.topic", "group.policy", "group.candidates",
		"group.add_member", "group.remove_member", "group.reopen_member", "group.wake", "group.hide",
		"group.summarize", "group.critique", "group.council", "group.goal", "group.continue",
		"group.decision", "group.stop", "group.clear", "group.compact", "group.export",
		"group.retry", "group.start_task", "group.member_models", "group.bind_pane":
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

	case "group.dispatches", "group.live_state":
		memberships, callerUID, operator, err := s.GroupCallerInfo(store, req)
		if err != nil {
			return mapGroupErr(err)
		}
		if !operator {
			if len(memberships) == 0 || strings.TrimSpace(req.Group) == "" {
				return invalidControl(group.ErrUnauthorized.Error())
			}
			g, err := store.GetGroup(req.Group)
			if err != nil {
				return mapGroupErr(err)
			}
			joined := false
			for _, mem := range memberships {
				if mem.GroupID == g.ID {
					if mem.SkipHistory {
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

	case "group.show", "group.history", "group.round", "group.decisions", "group.round_summaries", "group.search", "group.recent_rounds":
		memberships, callerUID, operator, err := s.GroupCallerInfo(store, req)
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

// Group executes a group RPC request for an in-process caller (peerPID = 0).
func (s *Service) Group(ctx context.Context, req group.Request) (group.Response, error) {
	return s.GroupWithPeerPID(ctx, 0, req)
}

// GroupWithPeerPID executes a group RPC request, overriding caller identity with
// Unix-socket peer credentials when peerPID maps to a managed pane.
func (s *Service) GroupWithPeerPID(ctx context.Context, peerPID int, req group.Request) (group.Response, error) {
	if verified := s.VerifiedCallerPaneUID(peerPID); verified != "" {
		req.CallerPaneUID = verified
		req.CallerPaneRef = ""
	}
	eng, disp, err := s.Engine()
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

func (s *Service) groupRPCPresets(_ context.Context, _ *group.Engine, _ *Dispatcher, _ group.Request) (group.Response, error) {
	return group.Response{OK: true, Presets: s.ListGroupPresets()}, nil
}

func (s *Service) groupRPCCreate(ctx context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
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
	wsID := req.WorkspaceID
	if wsID == 0 && s.ws != nil {
		wsID = s.ws.ActiveWorkspaceID()
	}
	g, err := eng.Store().CreateGroup(req.Name, req.Topic, wsID, pol)
	if err != nil {
		return group.Response{}, invalidControl(err.Error())
	}
	s.publishGroupEvent("group.created", g.ID, "", g.Name, g.Topic)
	return group.Response{OK: true, Group: &g}, nil
}

func (s *Service) groupRPCList(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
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

func (s *Service) groupRPCArchive(_ context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	g, err := s.ArchiveGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (s *Service) groupRPCUnarchive(_ context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	g, err := s.UnarchiveGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (s *Service) groupRPCShow(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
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
	_, callerUID, operator, _ := s.GroupCallerInfo(eng.Store(), req)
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

func (s *Service) groupRPCDelete(_ context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	g, err := s.DeleteGroup(req.Group)
	if err != nil {
		return group.Response{}, err
	}
	return group.Response{OK: true, Group: &g}, nil
}

func (s *Service) groupRPCTopic(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	g, err := eng.Store().UpdateGroupTopic(req.Group, req.Topic)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	s.publishGroupEvent("group.updated", g.ID, "", "topic", g.Topic)
	return group.Response{OK: true, Group: &g}, nil
}

func (s *Service) groupRPCPolicy(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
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

func (s *Service) setHistoryByAdmin(store *group.Store, uid, ref, alias string, enabled bool) (group.Member, error) {
	mem, err := store.SetMemberHistoryByAdmin(ref, uid, alias, enabled)
	if err != nil {
		return group.Member{}, err
	}
	s.ClearMemberSessionDigest(mem.ID)
	s.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "updated", mem.AgentID)
	mem.ID, mem.PaneUID, mem.WorkspaceUID = "", "", ""
	return mem, nil
}
