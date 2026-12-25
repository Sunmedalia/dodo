package grouporch

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/core/events"
	"dodo/internal/group"
)

var errServiceUnavailable = errors.New("group service unavailable")

type engineState struct {
	mu         sync.Mutex
	engine     *group.Engine
	dispatcher *Dispatcher
	closed     bool
}

type taskFeedbackState struct {
	mu             sync.Mutex
	feedbackKick   chan struct{}
	pendingCreated map[string]int
}

// Service owns all multi-agent group room state, orchestration, discovery,
// council, lifecycle, member management, task feedback, and RPC handling behind
// narrow host ports.
type Service struct {
	ws     WorkspaceHost
	panes  PaneHost
	termIO TerminalIOHost
	rt     RuntimeHost

	state         engineState
	feedback      taskFeedbackState
	agentCmdPIDMu sync.Mutex
	agentCmdPIDs  map[int]string
}

// New constructs a Service backed by the narrow host ports in opts.
// Engine initialization remains lazy so projects that never use groups incur
// zero SQLite or goroutine overhead.
func New(opts Options) *Service {
	return &Service{
		ws:     opts.Workspace,
		panes:  opts.Panes,
		termIO: opts.TerminalIO,
		rt:     opts.Runtime,
		feedback: taskFeedbackState{
			feedbackKick: make(chan struct{}, 1),
		},
	}
}

// DBPath returns the SQLite database path derived from the host's inbox path.
func (s *Service) DBPath() string {
	if s == nil || s.ws == nil {
		return ""
	}
	path := s.ws.InboxPath()
	if path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Dir(path)), "groups", strings.TrimSuffix(filepath.Base(path), ".jsonl")+".db")
}

// Engine lazily opens the group SQLite store, recovers interrupted dispatches,
// and starts the background dispatcher.
func (s *Service) Engine() (*group.Engine, *Dispatcher, error) {
	if s == nil || s.ws == nil {
		return nil, nil, errServiceUnavailable
	}
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if s.ws.IsClosed() || s.state.closed {
		return nil, nil, errors.New("workspace closed")
	}
	if s.state.engine != nil {
		return s.state.engine, s.state.dispatcher, nil
	}
	store, err := group.Open(s.DBPath())
	if err != nil {
		return nil, nil, err
	}
	alive := func(int) bool { return false }
	if s.rt != nil {
		alive = s.rt.ProcessAlive
	}
	if err := store.RecoverWithLiveness(alive); err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	disp := newDispatcher(s)
	eng := group.NewEngine(store, disp)
	disp.engine = eng
	disp.start()
	s.state.engine = eng
	s.state.dispatcher = disp
	return eng, disp, nil
}

func (s *Service) engineOnly() (*group.Engine, error) {
	if s == nil {
		return nil, errServiceUnavailable
	}
	eng, _, err := s.Engine()
	return eng, err
}

// SetEngineForTest replaces the active group engine (and optionally updates
// the dispatcher's engine pointer) for controlled integration tests.
func (s *Service) SetEngineForTest(eng *group.Engine, updateDispatcher bool) {
	if s == nil {
		return
	}
	s.state.mu.Lock()
	s.state.engine = eng
	if updateDispatcher && s.state.dispatcher != nil {
		s.state.dispatcher.engine = eng
	}
	s.state.mu.Unlock()
}

// Dispatcher returns the active Dispatcher if the engine has been initialized.
func (s *Service) Dispatcher() *Dispatcher {
	if s == nil {
		return nil
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	return d
}

// Close shuts down the dispatcher and closes the group SQLite store.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.state.mu.Lock()
	s.state.closed = true
	disp := s.state.dispatcher
	eng := s.state.engine
	s.state.dispatcher = nil
	s.state.engine = nil
	s.state.mu.Unlock()
	if disp != nil {
		disp.stop()
	}
	if eng != nil {
		_ = eng.Store().Close()
	}
}

func (s *Service) publishGroupEvent(evType, groupID, alias, detail, text string) {
	if s == nil || s.rt == nil {
		return
	}
	s.rt.PublishEvent(events.Event{
		Type:       evType,
		GroupID:    groupID,
		GroupAlias: alias,
		Detail:     detail,
		Text:       text,
	})
	s.rt.EmitChange()
}

// BindGroupPane safely updates a PaneGroup's bound group ID and display title.
func (s *Service) BindGroupPane(paneID int, groupID, title string) bool {
	if s == nil || s.panes == nil || paneID <= 0 {
		return false
	}
	return s.panes.BindGroupPane(paneID, groupID, title)
}

// GroupPaneID safely reads a PaneGroup's bound group ID.
func (s *Service) GroupPaneID(paneID int) string {
	if s == nil || s.panes == nil || paneID <= 0 {
		return ""
	}
	return s.panes.GroupPaneID(paneID)
}

// GroupSessionOwnerID safely reads the owning group ID of a spawned group
// member pane (terminal or native agent).
func (s *Service) GroupSessionOwnerID(paneID int) string {
	if s == nil || s.panes == nil || paneID <= 0 {
		return ""
	}
	return s.panes.GroupSessionOwnerID(paneID)
}

// EnsureDefaultGroup ensures at least one group exists (creating #general) and returns it.
func (s *Service) EnsureDefaultGroup() (group.Group, error) {
	eng, _, err := s.Engine()
	if err != nil {
		return group.Group{}, err
	}
	wsID := 0
	if s.ws != nil {
		wsID = s.ws.ActiveWorkspaceID()
	}
	return eng.Store().EnsureDefaultGroup(wsID)
}

// ListGroups returns all non-archived groups.
func (s *Service) ListGroups() ([]group.Group, error) {
	eng, _, err := s.Engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListGroups()
}

// ListGroupsWithOptions returns groups, optionally including archived groups.
func (s *Service) ListGroupsWithOptions(includeArchived bool) ([]group.Group, error) {
	eng, _, err := s.Engine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListGroupsWithOptions(includeArchived)
}

// ListLoadedGroups lists groups only if the group engine is already initialized,
// avoiding lazy SQLite creation when groups have not been used in this session.
func (s *Service) ListLoadedGroups(includeArchived bool) ([]group.Group, bool, error) {
	if s == nil {
		return nil, false, nil
	}
	s.state.mu.Lock()
	eng := s.state.engine
	s.state.mu.Unlock()
	if eng == nil {
		return nil, false, nil
	}
	groups, err := eng.Store().ListGroupsWithOptions(includeArchived)
	return groups, true, err
}

// ArchiveGroup marks groupRef archived first (blocking new dispatches) and then
// cancels any active dispatches for that group.
func (s *Service) ArchiveGroup(groupRef string) (group.Group, error) {
	eng, _, err := s.Engine()
	if err != nil {
		return group.Group{}, err
	}
	g, err := eng.Store().SetGroupArchived(groupRef, true)
	if err != nil {
		return group.Group{}, err
	}
	_, stopErr := s.StopGroupDispatches(g.ID, "")
	s.publishGroupEvent("group.updated", g.ID, "", "archived", g.Name)
	return g, stopErr
}

// UnarchiveGroup restores an archived group to the active list.
func (s *Service) UnarchiveGroup(groupRef string) (group.Group, error) {
	eng, _, err := s.Engine()
	if err != nil {
		return group.Group{}, err
	}
	g, err := eng.Store().SetGroupArchived(groupRef, false)
	if err != nil {
		return group.Group{}, err
	}
	s.publishGroupEvent("group.updated", g.ID, "", "unarchived", g.Name)
	return g, nil
}

// StopGroupDispatches cancels active dispatches in groupRef (optionally for alias).
func (s *Service) StopGroupDispatches(groupRef, alias string) ([]group.Dispatch, error) {
	return s.StopRoundDispatches(groupRef, "", alias)
}

// StopRoundDispatches cancels active dispatches in a group round (optionally for alias).
func (s *Service) StopRoundDispatches(groupRef, roundRef, alias string) ([]group.Dispatch, error) {
	eng, disp, err := s.Engine()
	if err != nil {
		return nil, err
	}
	r, err := eng.Stop(groupRef, roundRef, alias, false)
	if err != nil {
		return nil, err
	}
	return disp.stopOwned(r), nil
}

// DeleteGroup stops active dispatches, deletes the group, closes group-owned
// panes, and publishes group.deleted.
func (s *Service) DeleteGroup(ref string) (group.Group, error) {
	eng, disp, err := s.Engine()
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
	disp.ClearGroupSessions(g.ID)
	disp.clearGroupAutoCompact(g.ID)
	for _, mem := range members {
		disp.BindTerminal(mem.ID, TerminalBinding{})
	}
	if s.panes != nil {
		s.panes.CloseGroupOwnedPanes(g.ID)
	}
	if s.rt != nil {
		s.rt.EmitChange()
	}
	s.publishGroupEvent("group.deleted", g.ID, "", g.Name, "")
	return g, nil
}

// HasActiveGroupDispatches reports whether any group dispatch turn or council
// pipeline is currently active (O(1), no DB access).
func (s *Service) HasActiveGroupDispatches() bool {
	if s == nil {
		return false
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	if d == nil {
		return false
	}
	d.mu.Lock()
	active := len(d.activeCancels) > 0 || len(d.councils) > 0
	d.mu.Unlock()
	return active
}

// --- Direct group store & engine query/command facade methods ---

func (s *Service) GetGroup(ref string) (group.Group, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().GetGroup(ref)
}

func (s *Service) CreateGroup(name, topic string, workspaceID int, policy group.GroupPolicy) (group.Group, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().CreateGroup(name, topic, workspaceID, policy)
}

func (s *Service) UpdateGroupTopic(ref, topic string) (group.Group, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().UpdateGroupTopic(ref, topic)
}

func (s *Service) UpdateGroupPolicy(ref string, policy group.GroupPolicy) (group.Group, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.Group{}, err
	}
	return eng.Store().UpdateGroupPolicy(ref, policy)
}

func (s *Service) ListMembers(groupRef string) ([]group.Member, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListMembers(groupRef)
}

func (s *Service) MemberModels(agent string) ([]string, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().MemberModels(agent)
}

func (s *Service) Round(groupRef, ref string) (group.Round, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.Round{}, err
	}
	return eng.Store().Round(groupRef, ref)
}

func (s *Service) ListRecentRounds(groupRef string, limit int) ([]group.RoundSummary, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListRecentRounds(groupRef, limit)
}

func (s *Service) ListMessagesBefore(groupRef string, beforeSeq int64, limit int) ([]group.Message, bool, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, false, err
	}
	return eng.Store().ListMessagesBefore(groupRef, beforeSeq, limit)
}

func (s *Service) ListMessagesFrom(groupRef string, fromSeq int64, limit int) ([]group.Message, bool, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, false, err
	}
	return eng.Store().ListMessagesFrom(groupRef, fromSeq, limit)
}

func (s *Service) SearchMessages(groupRef, query string, limit int) ([]group.Message, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().SearchMessages(groupRef, query, limit)
}

func (s *Service) ActiveDispatches(groupRef string) ([]group.Dispatch, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().ActiveDispatches(groupRef)
}

func (s *Service) DispatchesForMessages(groupID string, first, last int64) ([]group.Dispatch, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().DispatchesForMessages(groupID, first, last)
}

func (s *Service) StoreVersion() (uint64, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return 0, err
	}
	return eng.Store().Version(), nil
}

func (s *Service) ListDecisions(groupRef string, roundSeq int64, limit int) ([]group.Message, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListDecisions(groupRef, roundSeq, limit)
}

func (s *Service) CountDecisions(groupRef string) (int, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return 0, err
	}
	return eng.Store().CountDecisions(groupRef)
}

func (s *Service) ValidateDecisionRefs(groupRef string, refs []string) ([]group.Message, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().ValidateDecisionRefs(groupRef, refs)
}

func (s *Service) RecordDecisionSupersedes(groupRef, decisionCode string, targetRefs []string) ([]string, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return nil, err
	}
	return eng.Store().RecordDecisionSupersedes(groupRef, decisionCode, targetRefs)
}

func (s *Service) ExportMarkdown(groupRef string) (string, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return "", err
	}
	return eng.Store().ExportMarkdown(groupRef)
}

func (s *Service) PostMessage(in group.PostInput) (group.PostResult, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.PostMessage(in)
}

func (s *Service) StartGroupGoal(in group.GroupGoalInput) (group.GroupGoalResult, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.GroupGoalResult{}, err
	}
	return eng.StartGroupGoal(in)
}

func (s *Service) Retry(dispatchID string) (group.PostResult, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.Retry(dispatchID)
}

func (s *Service) Summarize(groupRef, ref, alias string) (group.PostResult, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.Summarize(groupRef, ref, alias)
}

func (s *Service) Critique(groupRef, roundRef string, targets []string, anonymous bool) (group.PostResult, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.Critique(groupRef, roundRef, targets, anonymous)
}

func (s *Service) ContinueRound(groupRef, ref string, extraHops int) (group.PostResult, error) {
	eng, err := s.engineOnly()
	if err != nil {
		return group.PostResult{}, err
	}
	return eng.ContinueRound(groupRef, ref, extraHops)
}
