package core

import (
	"context"

	"dodo/internal/core/ports"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

// GroupService exposes all multi-agent group room use cases behind a single
// cohesive application service so UI adapters never bypass core into group.Store.
type GroupService struct {
	mgr           *WorkspaceManager
	procInspector ports.ProcessInspector
	cmdRunner     ports.CommandRunner
}

// Groups returns the GroupService bound to this WorkspaceManager.
func (m *WorkspaceManager) Groups() *GroupService {
	if m == nil {
		return nil
	}
	return &GroupService{
		mgr:           m,
		procInspector: m.procInspector,
		cmdRunner:     m.cmdRunner,
	}
}

func (s *GroupService) engine() (*group.Engine, error) {
	return s.mgr.GroupEngine()
}

// Group executes a group request for an in-process caller (peerPID = 0).
func (s *GroupService) Group(ctx context.Context, req group.Request) (group.Response, error) {
	return s.mgr.muxGroup(ctx, req)
}

// GroupWithPeerPID implements muxrpc.GroupControlService using the transport peer PID.
func (s *GroupService) GroupWithPeerPID(ctx context.Context, peerPID int, req group.Request) (group.Response, error) {
	return s.mgr.muxGroupWithPeerPID(ctx, peerPID, req)
}

func (s *GroupService) EnsureDefaultGroup() (group.Group, error) {
	return s.mgr.EnsureDefaultGroup()
}

func (s *GroupService) ListGroups() ([]group.Group, error) {
	return s.mgr.ListGroups()
}

func (s *GroupService) ListGroupsWithOptions(includeArchived bool) ([]group.Group, error) {
	return s.mgr.ListGroupsWithOptions(includeArchived)
}

func (s *GroupService) ListLoadedGroups(includeArchived bool) ([]group.Group, bool, error) {
	return s.mgr.ListLoadedGroups(includeArchived)
}

func (s *GroupService) GetGroup(ref string) (group.Group, error) {
	eng, err := s.engine()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().GetGroup(ref)
}

func (s *GroupService) CreateGroup(name, topic string, workspaceID int, policy group.GroupPolicy) (group.Group, error) {
	eng, err := s.engine()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().CreateGroup(name, topic, workspaceID, policy)
}

func (s *GroupService) ListGroupPresets() []group.PresetInfo {
	return s.mgr.ListGroupPresets()
}

func (s *GroupService) CreateGroupFromPreset(
	ctx context.Context,
	name, topic, presetID string,
	wsID int,
	overridePolicy *group.GroupPolicy,
	patch *group.PolicyPatch,
) (group.PresetCreateResult, error) {
	return s.mgr.CreateGroupFromPreset(ctx, name, topic, presetID, wsID, overridePolicy, patch)
}

func (s *GroupService) UpdateGroupTopic(ref, topic string) (group.Group, error) {
	eng, err := s.engine()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().UpdateGroupTopic(ref, topic)
}

func (s *GroupService) UpdateGroupPolicy(ref string, policy group.GroupPolicy) (group.Group, error) {
	eng, err := s.engine()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().UpdateGroupPolicy(ref, policy)
}

func (s *GroupService) ArchiveGroup(ref string) (group.Group, error) {
	return s.mgr.ArchiveGroup(ref)
}

func (s *GroupService) UnarchiveGroup(ref string) (group.Group, error) {
	return s.mgr.UnarchiveGroup(ref)
}

func (s *GroupService) DeleteGroup(ref string) (group.Group, error) {
	return s.mgr.DeleteGroup(ref)
}

func (s *GroupService) ClearGroup(ctx context.Context, ref string) (int, error) {
	return s.mgr.ClearGroup(ctx, ref)
}

func (s *GroupService) CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error) {
	return s.mgr.CompactGroupMembers(ctx, groupRef, alias)
}

func (s *GroupService) ListMembers(groupRef string) ([]group.Member, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListMembers(groupRef)
}

func (s *GroupService) GroupMembers(ref string) ([]group.Member, error) {
	return s.mgr.GroupMembers(ref)
}

func (s *GroupService) ListGroupCandidates(groupRef string) ([]group.AgentCandidate, error) {
	return s.mgr.ListGroupCandidates(groupRef)
}

func (s *GroupService) AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error) {
	return s.mgr.AddGroupMember(ctx, req)
}

func (s *GroupService) UpdateGroupMember(ctx context.Context, req group.UpdateMemberRequest) (group.Member, error) {
	return s.mgr.UpdateGroupMember(ctx, req)
}

func (s *GroupService) RemoveGroupMember(groupRef, alias string, closePane bool) (group.Member, error) {
	return s.mgr.RemoveGroupMember(groupRef, alias, closePane)
}

func (s *GroupService) RemoveGroupMemberByID(groupRef, id string, closePane bool) (group.Member, error) {
	return s.mgr.RemoveGroupMemberByID(groupRef, id, closePane)
}

func (s *GroupService) ReopenGroupMember(ctx context.Context, groupRef, memberRef string, forceHidden *bool) (group.Member, error) {
	return s.mgr.ReopenGroupMember(ctx, groupRef, memberRef, forceHidden)
}

func (s *GroupService) WakeGroupMembers(ctx context.Context, groupRef string, aliases []string, forceHidden *bool) (group.WakeResult, error) {
	return s.mgr.WakeGroupMembers(ctx, groupRef, aliases, forceHidden)
}

func (s *GroupService) HideGroupSessions(groupRef string, aliases []string) (group.HideResult, error) {
	return s.mgr.HideGroupSessions(groupRef, aliases)
}

func (s *GroupService) HideGroupSession(paneID int, groupID string) error {
	return s.mgr.HideGroupSession(paneID, groupID)
}

func (s *GroupService) MemberModels(agent string) ([]string, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().MemberModels(agent)
}

func (s *GroupService) Round(groupRef, ref string) (group.Round, error) {
	eng, err := s.engine()
	if err != nil {
		return group.Round{}, err
	}
	return eng.Store().Round(groupRef, ref)
}

func (s *GroupService) ListRecentRounds(groupRef string, limit int) ([]group.RoundSummary, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListRecentRounds(groupRef, limit)
}

func (s *GroupService) ListMessagesBefore(groupRef string, beforeSeq int64, limit int) ([]group.Message, bool, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, false, err
	}
	return eng.Store().ListMessagesBefore(groupRef, beforeSeq, limit)
}

func (s *GroupService) ListMessagesFrom(groupRef string, fromSeq int64, limit int) ([]group.Message, bool, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, false, err
	}
	return eng.Store().ListMessagesFrom(groupRef, fromSeq, limit)
}

func (s *GroupService) SearchMessages(groupRef, query string, limit int) ([]group.Message, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().SearchMessages(groupRef, query, limit)
}

func (s *GroupService) ActiveDispatches(groupRef string) ([]group.Dispatch, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ActiveDispatches(groupRef)
}

func (s *GroupService) DispatchesForMessages(groupID string, first, last int64) ([]group.Dispatch, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().DispatchesForMessages(groupID, first, last)
}

func (s *GroupService) StoreVersion() (uint64, error) {
	eng, err := s.engine()
	if err != nil {
		return 0, err
	}
	return eng.Store().Version(), nil
}

func (s *GroupService) ListDecisions(groupRef string, roundSeq int64, limit int) ([]group.Message, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListDecisions(groupRef, roundSeq, limit)
}

func (s *GroupService) CountDecisions(groupRef string) (int, error) {
	eng, err := s.engine()
	if err != nil {
		return 0, err
	}
	return eng.Store().CountDecisions(groupRef)
}

func (s *GroupService) ValidateDecisionRefs(groupRef string, refs []string) ([]group.Message, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ValidateDecisionRefs(groupRef, refs)
}

func (s *GroupService) RecordDecisionSupersedes(groupRef, decisionCode string, targetRefs []string) ([]string, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().RecordDecisionSupersedes(groupRef, decisionCode, targetRefs)
}

func (s *GroupService) ExportMarkdown(groupRef string) (string, error) {
	eng, err := s.engine()
	if err != nil {
		return "", err
	}
	return eng.Store().ExportMarkdown(groupRef)
}

func (s *GroupService) PostMessage(in group.PostInput) (group.PostResult, error) {
	eng, err := s.engine()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.PostMessage(in)
}

func (s *GroupService) StartGroupGoal(in group.GroupGoalInput) (group.GroupGoalResult, error) {
	eng, err := s.engine()
	if err != nil {
		return group.GroupGoalResult{}, err
	}
	return eng.StartGroupGoal(in)
}

func (s *GroupService) StartCouncil(ctx context.Context, req CouncilRequest) (CouncilResult, error) {
	return s.mgr.StartCouncil(ctx, req)
}

func (s *GroupService) StartGroupTask(ctx context.Context, id, root string, q o.Request) (o.Response, error) {
	return s.mgr.StartGroupTask(ctx, id, root, q)
}

func (s *GroupService) Retry(dispatchID string) (group.PostResult, error) {
	eng, err := s.engine()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.Retry(dispatchID)
}

func (s *GroupService) Summarize(groupRef, ref, alias string) (group.PostResult, error) {
	eng, err := s.engine()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.Summarize(groupRef, ref, alias)
}

func (s *GroupService) Critique(groupRef, roundRef string, targets []string, anonymous bool) (group.PostResult, error) {
	eng, err := s.engine()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.Critique(groupRef, roundRef, targets, anonymous)
}

func (s *GroupService) ContinueRound(groupRef, ref string, extraHops int) (group.PostResult, error) {
	eng, err := s.engine()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.ContinueRound(groupRef, ref, extraHops)
}

func (s *GroupService) StopGroupDispatches(groupRef, alias string) ([]group.Dispatch, error) {
	return s.mgr.StopGroupDispatches(groupRef, alias)
}

func (s *GroupService) StopRoundDispatches(groupRef, roundRef, alias string) ([]group.Dispatch, error) {
	return s.mgr.StopRoundDispatches(groupRef, roundRef, alias)
}

func (s *GroupService) HasActiveGroupDispatches() bool {
	return s.mgr.HasActiveGroupDispatches()
}

func (s *GroupService) GroupDispatchLiveState(dispatch group.Dispatch) GroupDispatchLive {
	return s.mgr.GroupDispatchLiveState(dispatch)
}

func (s *GroupService) GroupReplyPreview(dispatch group.Dispatch) string {
	return s.mgr.GroupReplyPreview(dispatch)
}

func (s *GroupService) BindGroupPane(paneID int, groupID, title string) bool {
	return s.mgr.BindGroupPane(paneID, groupID, title)
}

func (s *GroupService) GroupPaneID(paneID int) string {
	return s.mgr.GroupPaneID(paneID)
}

func (s *GroupService) GroupSessionOwnerID(paneID int) string {
	return s.mgr.GroupSessionOwnerID(paneID)
}
