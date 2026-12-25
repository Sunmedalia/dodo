package core

import (
	"context"
	"errors"
	"sync"

	"dodo/internal/core/ports"
	"dodo/internal/group"
)

var errGroupServiceUnavailable = errors.New("group service unavailable")

// GroupService owns all multi-agent group room state, orchestration, discovery,
// council, lifecycle, member management, task feedback, and RPC handling behind
// a single cohesive application service.
type GroupService struct {
	mgr           *WorkspaceManager
	procInspector ports.ProcessInspector
	cmdRunner     ports.CommandRunner

	state         groupState
	agentCmdPIDMu sync.Mutex
	agentCmdPIDs  map[int]string
}

// Groups returns the GroupService owned by this WorkspaceManager.
func (m *WorkspaceManager) Groups() *GroupService {
	if m == nil {
		return nil
	}
	if m.groupSvc == nil {
		return &GroupService{
			mgr:           m,
			procInspector: m.procInspector,
			cmdRunner:     m.cmdRunner,
		}
	}
	return m.groupSvc
}

func (s *GroupService) engine() (*group.Engine, error) {
	if s == nil {
		return nil, errGroupServiceUnavailable
	}
	eng, _, err := s.groupEngine()
	return eng, err
}

// Group executes a group request for an in-process caller (peerPID = 0).
func (s *GroupService) Group(ctx context.Context, req group.Request) (group.Response, error) {
	return s.muxGroup(ctx, req)
}

// GroupWithPeerPID implements muxrpc.GroupControlService using the transport peer PID.
func (s *GroupService) GroupWithPeerPID(ctx context.Context, peerPID int, req group.Request) (group.Response, error) {
	return s.muxGroupWithPeerPID(ctx, peerPID, req)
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

func (s *GroupService) ListMembers(groupRef string) ([]group.Member, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListMembers(groupRef)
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

// --- Thin public compatibility entrypoints on WorkspaceManager ---

// GroupEngine exposes the lazily initialized group engine (primarily for CLI/TUI tests).
func (m *WorkspaceManager) GroupEngine() (*group.Engine, error) {
	return m.Groups().engine()
}

// EnsureDefaultGroup ensures at least one group exists (creating #general) and returns it.
func (m *WorkspaceManager) EnsureDefaultGroup() (group.Group, error) {
	return m.Groups().EnsureDefaultGroup()
}

// GroupMembers resolves live member state for all clients.
func (m *WorkspaceManager) GroupMembers(ref string) ([]group.Member, error) {
	return m.Groups().GroupMembers(ref)
}

// ListGroupCandidates returns all agents discoverable for joining groupRef.
func (m *WorkspaceManager) ListGroupCandidates(groupRef string) ([]group.AgentCandidate, error) {
	return m.Groups().ListGroupCandidates(groupRef)
}

// AddGroupMember adds an agent to a group either by attaching an existing pane or spawning one.
func (m *WorkspaceManager) AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error) {
	return m.Groups().AddGroupMember(ctx, req)
}

// ArchiveGroup marks groupRef archived and cancels active dispatches.
func (m *WorkspaceManager) ArchiveGroup(ref string) (group.Group, error) {
	return m.Groups().ArchiveGroup(ref)
}
