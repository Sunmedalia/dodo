package core

import (
	"context"
	"errors"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/core/grouporch"
	"dodo/internal/core/muxrpc"
	"dodo/internal/core/orchsvc"
	"dodo/internal/core/ports"
	"dodo/internal/group"
)

var errGroupServiceUnavailable = errors.New("group service unavailable")

// Re-export group orchestration types and pure helpers from internal/core/grouporch
// for 100% API compatibility across internal/core, internal/tui, and cmd/dodo.
type (
	CouncilRequest    = grouporch.CouncilRequest
	CouncilResult     = grouporch.CouncilResult
	GroupDispatchLive = grouporch.GroupDispatchLive
)

// ExtractPTYReplyDelta extracts and cleans the newly appended assistant output
// between beforeText and afterText.
func ExtractPTYReplyDelta(beforeText, afterText, triggerLine string) string {
	return grouporch.ExtractPTYReplyDelta(beforeText, afterText, triggerLine)
}

// GroupLaunchOptions describes per-session settings for a newly spawned agent.
func GroupLaunchOptions(agent string) (model bool, efforts []string) {
	return grouporch.GroupLaunchOptions(agent)
}

// GroupEffortSupported reports whether level is a valid reasoning effort for agent.
func GroupEffortSupported(agent, level string) bool {
	return grouporch.GroupEffortSupported(agent, level)
}

// GroupService embeds *grouporch.Service and adapts WorkspaceManager to
// grouporch's narrow WorkspaceHost, PaneHost, TerminalIOHost, and RuntimeHost
// ports while preserving 100% compatibility for internal/core callers.
type GroupService struct {
	*grouporch.Service

	mgr           *WorkspaceManager
	procInspector ports.ProcessInspector
	cmdRunner     ports.CommandRunner
	initOnce      sync.Once
}

func (s *GroupService) init() *grouporch.Service {
	if s == nil {
		return nil
	}
	s.initOnce.Do(func() {
		if s.Service == nil && s.mgr != nil {
			s.Service = grouporch.New(grouporch.Options{
				Workspace:  &managerGroupWorkspaceHost{m: s.mgr, cmdRunner: s.cmdRunner},
				Panes:      &managerGroupPaneHost{m: s.mgr},
				TerminalIO: &managerGroupTerminalIOHost{m: s.mgr},
				Runtime:    &managerGroupRuntimeHost{m: s.mgr, procInspector: s.procInspector},
			})
		}
	})
	return s.Service
}

// Groups returns the GroupService owned by this WorkspaceManager.
func (m *WorkspaceManager) Groups() *GroupService {
	if m == nil {
		return nil
	}
	if m.groupSvc == nil {
		s := &GroupService{
			mgr:           m,
			procInspector: m.procInspector,
			cmdRunner:     m.cmdRunner,
		}
		s.init()
		return s
	}
	m.groupSvc.init()
	return m.groupSvc
}

func mapGroupDomainErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *appport.AppError
	if errors.As(err, &ae) && ae != nil {
		return muxrpc.MapDomainError(err)
	}
	return err
}

// Group executes a group request for an in-process caller (peerPID = 0).
func (s *GroupService) Group(ctx context.Context, req group.Request) (group.Response, error) {
	svc := s.init()
	if svc == nil {
		return group.Response{}, errGroupServiceUnavailable
	}
	out, err := svc.Group(ctx, req)
	return out, mapGroupDomainErr(err)
}

// GroupWithPeerPID implements muxrpc.GroupControlService using the transport peer PID.
func (s *GroupService) GroupWithPeerPID(ctx context.Context, peerPID int, req group.Request) (group.Response, error) {
	svc := s.init()
	if svc == nil {
		return group.Response{}, errGroupServiceUnavailable
	}
	out, err := svc.GroupWithPeerPID(ctx, peerPID, req)
	return out, mapGroupDomainErr(err)
}

// DeleteGroup stops active dispatches, deletes the group, and publishes group.deleted.
func (s *GroupService) DeleteGroup(ref string) (group.Group, error) {
	svc := s.init()
	if svc == nil {
		return group.Group{}, errGroupServiceUnavailable
	}
	out, err := svc.DeleteGroup(ref)
	return out, mapGroupDomainErr(err)
}

// --- Unexported core-internal compatibility hooks ---

func (s *GroupService) engine() (*group.Engine, error) {
	svc := s.init()
	if svc == nil {
		return nil, errGroupServiceUnavailable
	}
	eng, _, err := svc.Engine()
	return eng, err
}

func (s *GroupService) groupEngine() (*group.Engine, *grouporch.Dispatcher, error) {
	svc := s.init()
	if svc == nil {
		return nil, nil, errGroupServiceUnavailable
	}
	return svc.Engine()
}

func (s *GroupService) closeGroups() {
	if s == nil {
		return
	}
	if svc := s.init(); svc != nil {
		svc.Close()
	}
}

func (s *GroupService) notifyGroupPaneClosed(paneUID string) {
	if svc := s.init(); svc != nil {
		svc.NotifyPaneClosed(paneUID)
	}
}

func (s *GroupService) verifiedCallerPaneUID(peerPID int) string {
	if svc := s.init(); svc != nil {
		return svc.VerifiedCallerPaneUID(peerPID)
	}
	return ""
}

func (s *GroupService) groupCallerInfo(store *group.Store, req group.Request) ([]group.Member, string, bool, error) {
	svc := s.init()
	if svc == nil {
		return nil, "", false, errGroupServiceUnavailable
	}
	return svc.GroupCallerInfo(store, req)
}

func (s *GroupService) takePendingGroupContext(uid string, req muxrpc.HookRequest) string {
	if svc := s.init(); svc != nil {
		return svc.TakePendingGroupContext(uid, grouporch.HookRequest{
			Message:   req.Message,
			SessionID: req.SessionID,
			Payload:   req.Payload,
		})
	}
	return ""
}

func (s *GroupService) clearGroupPaneSessionDigest(paneUID string) {
	if svc := s.init(); svc != nil {
		svc.ClearPaneSessionDigest(paneUID)
	}
}

func (s *GroupService) notifyGroupHookStop(uid, message string, payload map[string]any) {
	if svc := s.init(); svc != nil {
		svc.NotifyGroupHookStop(uid, message, payload)
	}
}

func (s *GroupService) signalGroupFeedback() {
	if svc := s.init(); svc != nil {
		svc.SignalGroupFeedback()
	}
}

func (s *GroupService) serveGroupFeedback(ctx context.Context, eng *orchsvc.Engine) {
	if svc := s.init(); svc != nil {
		svc.ServeGroupFeedback(ctx, eng)
	}
}

func (s *GroupService) bindRestoredGroupSessions(panes []*Pane) error {
	svc := s.init()
	if svc == nil || len(panes) == 0 {
		return nil
	}
	items := make([]grouporch.RestoredPane, 0, len(panes))
	for _, p := range panes {
		if p == nil {
			continue
		}
		items = append(items, grouporch.RestoredPane{
			UID:   p.UID,
			Kind:  paneKindToGroupOrch(p.Kind),
			Agent: p.Agent,
		})
	}
	return svc.BindRestoredGroupSessions(items)
}

func (s *GroupService) groupTools(paneUID string) []AgentHostTool {
	if svc := s.init(); svc != nil {
		return svc.GroupTools(paneUID)
	}
	return nil
}

func (s *GroupService) registerAgentCmdPID(pid int, paneUID string) func() {
	if svc := s.init(); svc != nil {
		return svc.RegisterAgentCmdPID(pid, paneUID)
	}
	return nil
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
