package tui

import (
	"context"
	"errors"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/group"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
	"dodo/internal/server"
	"dodo/internal/toolpath"
)

// GroupQueryPort is the narrow read/query port for group rooms, messages,
// rounds, decisions, presets, and pane bindings.
type GroupQueryPort interface {
	ListGroups() ([]group.Group, error)
	ListGroupsWithOptions(includeArchived bool) ([]group.Group, error)
	ListLoadedGroups(includeArchived bool) ([]group.Group, bool, error)
	GetGroup(ref string) (group.Group, error)
	ListGroupPresets() []group.PresetInfo
	Round(groupRef, ref string) (group.Round, error)
	ListRecentRounds(groupRef string, limit int) ([]group.RoundSummary, error)
	ListMessagesBefore(groupRef string, beforeSeq int64, limit int) ([]group.Message, bool, error)
	ListMessagesFrom(groupRef string, fromSeq int64, limit int) ([]group.Message, bool, error)
	SearchMessages(groupRef, query string, limit int) ([]group.Message, error)
	StoreVersion() (uint64, error)
	ListDecisions(groupRef string, roundSeq int64, limit int) ([]group.Message, error)
	CountDecisions(groupRef string) (int, error)
	ExportMarkdown(groupRef string) (string, error)
	BindGroupPane(paneID int, groupID, title string) bool
	GroupPaneID(paneID int) string
	GroupSessionOwnerID(paneID int) string
}

// GroupMemberPort is the narrow member-management port for adding, editing,
// removing, waking, hiding, reopening, and compacting group members.
type GroupMemberPort interface {
	ListMembers(groupRef string) ([]group.Member, error)
	GroupMembers(ref string) ([]group.Member, error)
	ListGroupCandidates(groupRef string) ([]group.AgentCandidate, error)
	AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error)
	UpdateGroupMember(ctx context.Context, req group.UpdateMemberRequest) (group.Member, error)
	RemoveGroupMember(groupRef, alias string, closePane bool) (group.Member, error)
	RemoveGroupMemberByID(groupRef, id string, closePane bool) (group.Member, error)
	ReopenGroupMember(ctx context.Context, groupRef, memberRef string, forceHidden *bool) (group.Member, error)
	WakeGroupMembers(ctx context.Context, groupRef string, aliases []string, forceHidden *bool) (group.WakeResult, error)
	HideGroupSessions(groupRef string, aliases []string) (group.HideResult, error)
	HideGroupSession(paneID int, groupID string) error
	MemberModels(agent string) ([]string, error)
	CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error)
}

// GroupMessagingPort is the narrow port for group room lifecycle and posting
// messages, goals, councils, tasks, and decisions.
type GroupMessagingPort interface {
	EnsureDefaultGroup() (group.Group, error)
	CreateGroup(name, topic string, workspaceID int, policy group.GroupPolicy) (group.Group, error)
	CreateGroupFromPreset(ctx context.Context, name, topic, presetID string, wsID int, overridePolicy *group.GroupPolicy, patch *group.PolicyPatch) (group.PresetCreateResult, error)
	UpdateGroupTopic(ref, topic string) (group.Group, error)
	UpdateGroupPolicy(ref string, policy group.GroupPolicy) (group.Group, error)
	ArchiveGroup(ref string) (group.Group, error)
	UnarchiveGroup(ref string) (group.Group, error)
	DeleteGroup(ref string) (group.Group, error)
	ClearGroup(ctx context.Context, ref string) (int, error)
	ValidateDecisionRefs(groupRef string, refs []string) ([]group.Message, error)
	RecordDecisionSupersedes(groupRef, decisionCode string, targetRefs []string) ([]string, error)
	PostMessage(in group.PostInput) (group.PostResult, error)
	StartGroupGoal(in group.GroupGoalInput) (group.GroupGoalResult, error)
	StartCouncil(ctx context.Context, req core.CouncilRequest) (core.CouncilResult, error)
	StartGroupTask(ctx context.Context, id, root string, q o.Request) (o.Response, error)
}

// GroupDispatchPort is the narrow port for monitoring and controlling active
// group dispatches and round actions.
type GroupDispatchPort interface {
	ActiveDispatches(groupRef string) ([]group.Dispatch, error)
	DispatchesForMessages(groupID string, first, last int64) ([]group.Dispatch, error)
	Retry(dispatchID string) (group.PostResult, error)
	Summarize(groupRef, ref, alias string) (group.PostResult, error)
	Critique(groupRef, roundRef string, targets []string, anonymous bool) (group.PostResult, error)
	ContinueRound(groupRef, ref string, extraHops int) (group.PostResult, error)
	StopGroupDispatches(groupRef, alias string) ([]group.Dispatch, error)
	StopRoundDispatches(groupRef, roundRef, alias string) ([]group.Dispatch, error)
	HasActiveGroupDispatches() bool
	GroupDispatchLiveState(dispatch group.Dispatch) core.GroupDispatchLive
	GroupReplyPreview(dispatch group.Dispatch) string
}

// GroupPort composes all use-case group room ports. Callers and tests that only
// need a single group workflow should depend on the corresponding narrow port.
type GroupPort interface {
	GroupQueryPort
	GroupMemberPort
	GroupMessagingPort
	GroupDispatchPort
}

// GitBranchPort is the narrow port for branch & merge operations.
type GitBranchPort interface {
	Branches(ctx context.Context, root string) ([]gitservice.Branch, error)
	CreateBranch(ctx context.Context, root, name, from string, switchTo, track bool) error
	RenameBranch(ctx context.Context, root, oldName, newName string) error
	DeleteBranch(ctx context.Context, root, name string) error
	MergeBranch(ctx context.Context, root, ref string) error
	AbortMerge(ctx context.Context, root string) error
	MergeInProgress(ctx context.Context, root string) bool
}

// GitStagingPort is the narrow port for diff hunk/file staging, discard,
// commit, and remote sync operations.
type GitStagingPort interface {
	FileHunks(ctx context.Context, root, path string, staged bool) ([]gitservice.Hunk, error)
	StageFile(ctx context.Context, root string, f gitservice.File) error
	UnstageFile(ctx context.Context, root string, f gitservice.File) error
	StageAll(ctx context.Context, root string) error
	UnstageAll(ctx context.Context, root string) error
	StageHunk(ctx context.Context, root string, h gitservice.Hunk) error
	UnstageHunk(ctx context.Context, root string, h gitservice.Hunk) error
	DiscardFile(ctx context.Context, root string, f gitservice.File) error
	Commit(ctx context.Context, root, message string, amend bool) error
	Fetch(ctx context.Context, root string) (string, error)
	Pull(ctx context.Context, root string) (string, error)
	Push(ctx context.Context, root string, setUpstream bool) (string, error)
}

// GitHistoryPort is the narrow port for commit log, revision comparison, and stashes.
type GitHistoryPort interface {
	Log(ctx context.Context, root, path string, limit int) ([]gitservice.Revision, error)
	CommitFiles(ctx context.Context, root, hash string) ([]gitservice.CommitFile, error)
	CompareRevision(ctx context.Context, root, hash string, file gitservice.CommitFile) (gitservice.Comparison, error)
	ListStashes(ctx context.Context, root string) ([]gitservice.StashEntry, error)
	StashPush(ctx context.Context, root, message string) error
	StashPop(ctx context.Context, root, ref string) error
	StashApply(ctx context.Context, root, ref string) error
	StashDrop(ctx context.Context, root, ref string) error
}

// GitPRPort is the narrow port for GitHub pull request operations.
type GitPRPort interface {
	ListPullRequestsWithOptions(ctx context.Context, root string, opts gitservice.PRListOptions) ([]gitservice.PRSummary, error)
	ViewPullRequest(ctx context.Context, root string, number int) (*gitservice.PullRequest, error)
	PullRequestDiff(ctx context.Context, root string, number int) (string, error)
	CreatePullRequest(ctx context.Context, root string, opts gitservice.CreatePROptions) (string, error)
	CheckoutPullRequest(ctx context.Context, root string, number int) error
	MergePullRequest(ctx context.Context, root string, number int, method gitservice.PRMergeMethod, deleteBranch bool) error
	CommentPullRequest(ctx context.Context, root string, number int, body string) error
	ReviewPullRequest(ctx context.Context, root string, number int, action gitservice.PRReviewAction, body string) error
	ClosePullRequest(ctx context.Context, root string, number int) error
	ReopenPullRequest(ctx context.Context, root string, number int) error
	OpenPullRequest(ctx context.Context, root string, number int) error
}

// GitIssuePort is the narrow port for GitHub issue operations.
type GitIssuePort interface {
	ListIssues(ctx context.Context, root string, opts gitservice.IssueListOptions) ([]gitservice.IssueSummary, error)
	ViewIssue(ctx context.Context, root string, number int) (*gitservice.Issue, error)
	CreateIssue(ctx context.Context, root string, opts gitservice.CreateIssueOptions) (string, error)
	CommentIssue(ctx context.Context, root string, number int, body string) error
	CloseIssue(ctx context.Context, root string, number int) error
	ReopenIssue(ctx context.Context, root string, number int) error
	OpenIssue(ctx context.Context, root string, number int) error
}

// GitWorktreePort is the narrow port for safe worktree change snapshotting and removal.
type GitWorktreePort interface {
	SnapshotWorktreeChanges(ctx context.Context, root string) (gitservice.WorktreeSnapshot, error)
	RemoveWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error
}

// GitPort composes all use-case Git, Diff, PR, Issue, and Worktree ports.
type GitPort interface {
	GitBranchPort
	GitStagingPort
	GitHistoryPort
	GitPRPort
	GitIssuePort
	GitWorktreePort
}

// InboxPort is the consumer-owned ISP port for shared inbox operations.
type InboxPort interface {
	Post(msg inbox.Message) inbox.Message
	List(f inbox.Filter) []inbox.Message
	Get(id uint64) (inbox.Message, bool)
	Ack(reader string, upToID uint64, ids []uint64) int
	Unack(reader string, ids []uint64) int
	Delete(ids []uint64) int
	Clear(workspaceID int) int
	UnreadCount(reader string, workspaceID int) int
	LatestNotice() (uint64, *inbox.Message)
	Version() uint64
	DeliveryStatus(msgRef string) (core.InboxDeliveryRecord, bool)
	PendingScheduleRetries() []core.InboxDeliveryRecord
	RetryScheduleNotification(ctx context.Context, msgRef string) (core.InboxDeliveryRecord, error)
}

// ProjectTodoSnapshot captures one project's orchestration run snapshot for
// the unified cross-project todo hub, isolating offline projects cleanly.
type ProjectTodoSnapshot struct {
	ProjectRoot  string
	ProjectName  string
	Online       bool
	LastSyncedAt time.Time
	SyncError    string
	Runs         []*o.Run
}

// CrossProjectTodoPort fetches orchestration snapshots across registered projects.
type CrossProjectTodoPort interface {
	FetchProjectTodos(ctx context.Context) []ProjectTodoSnapshot
}

// OrchestrationPort is the consumer-owned ISP port for orchestration workflows.
type OrchestrationPort interface {
	Orchestrate(ctx context.Context, req o.Request) (o.Response, error)
}

// CatalogPort is the consumer-owned ISP port for MCP, skills, remote models, and tool discovery.
type CatalogPort interface {
	DiscoverWorkspaceMCP(ctx context.Context, wsRoot string, trusted bool) []config.DiscoveredMCPServer
	DiscoverSkills(ctx context.Context, opts skills.DiscoverOptions) *skills.Catalog
	FetchModels(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]contract.RemoteModel, error)
	ResolveModelInfo(modelID string, providerCfg config.LLMProviderConfig) contract.ModelInfo
	ToolResolver() *toolpath.Resolver
}

// WorkspaceListPort is the narrow readonly query port for workspace inventory,
// active workspace/tab selection, and branch metadata.
type WorkspaceListPort interface {
	Root() string
	WorkspaceStatuses() []core.WorkspaceStatus
	WorkspaceTabs() (int, []core.WorkspaceTabStatus)
	WorkspaceTabsFor(wsID, activeTabID int) (int, []core.WorkspaceTabStatus)
	ActiveWorkspaceTabID() (int, int)
	WorkspaceBranch(ws *core.Workspace) string
	ActiveWorkspace() *core.Workspace
	Workspaces() []*core.Workspace
	WorkspaceActivity(workspaceID int) bool
	WorkspaceIDAtSlot(slot int) int
	BranchSummary(wsID int) core.BranchDisplaySummary
	CanCloseWorkspaceTab(wsID, tabID int) bool
	TabActivity(wsID, tabID int) bool
}

// PaneQueryPort is the narrow readonly query port for pane lookup, titles,
// visibility states, references, and display summaries.
type PaneQueryPort interface {
	WorkspacePane(ws *core.Workspace, id int) *core.Pane
	WorkerPaneID(uid string) int
	PaneRefByID(paneID int) string
	PaneCustomTitle(paneID int) string
	PaneReferences() map[int]*core.Pane
	WorkspacePaneReferences(ws *core.Workspace) map[int]*core.Pane
	CanClosePane(paneID int) bool
	CanHidePane(paneID int) bool
	PaneBusy(paneID int) bool
	LivePaneIDs() map[int]struct{}
	PaneDisplayTitle(paneID int) string
	PaneStateFor(wsID, tabID int, kind core.PaneKind) core.PaneVisibility
	HiddenPanesFor(wsID, tabID int) []core.HiddenPane
	PaneSummary(paneID int) (core.PaneDisplaySummary, bool)
}

// ViewSnapshotPort is the narrow readonly query port for atomic view snapshots,
// global stats, structural revision counters, and active view coordinates.
type ViewSnapshotPort interface {
	ViewSnapshotFor(wsID, tabID int) core.ViewSnapshot
	GlobalStats() core.GlobalStats
	StructuralRevision() uint64
	ActiveViewContext() (wsID, tabID int)
}

// WorkspaceQueryPort composes the narrow readonly workspace/pane/view query
// ports for backward compatibility. Callers that only need one slice should
// depend on WorkspaceListPort, PaneQueryPort, or ViewSnapshotPort.
type WorkspaceQueryPort interface {
	WorkspaceListPort
	PaneQueryPort
	ViewSnapshotPort
}

// PaneVisibilityPort is the narrow command port for hiding, restoring, closing,
// focusing, toggling, and zooming panes.
type PaneVisibilityPort interface {
	HidePane(paneID int) error
	HideActivePaneIn(wsID, tabID int) error
	RestorePane(paneID int) bool
	RestorePaneInTab(paneID int) bool
	ClosePane(paneID int) error
	FocusPane(paneID int) bool
	FocusPaneInTab(paneID int) bool
	FocusPaneByIDIn(paneID int, mutateGlobal, zoom bool) (*core.Workspace, int, *core.Pane)
	FocusKindIn(wsID, tabID int, kind core.PaneKind, compact ...bool) *core.Pane
	TogglePaneIn(wsID, tabID int, kind core.PaneKind, compact ...bool) *core.Pane
	TogglePaneVisibilityIn(wsID, tabID int, kind core.PaneKind, compact ...bool) *core.Pane
	ToggleZoomIn(wsID, tabID int) bool
}

// PaneSplitPort is the narrow command port for spatial navigation, resizing,
// splitting, layout presets, balancing, and swapping panes.
type PaneSplitPort interface {
	NavigateIn(wsID, tabID int, dir core.NavDir, canvas core.Rect) bool
	ResizeActiveIn(wsID, tabID int, dir core.NavDir, delta float64) bool
	SetDividerRatio(node *core.LayoutNode, ratio float64) bool
	SplitActiveIn(wsID, tabID int, axis core.SplitAxis, kind core.PaneKind) (*core.Pane, error)
	ApplyLayoutPresetIn(wsID, tabID int, preset core.LayoutPreset) error
	BalanceLayoutIn(wsID, tabID int) bool
	SwapActivePaneCycleIn(wsID, tabID int, delta int) bool
	SwapPanes(paneAID, paneBID int) error
}

// TabLayoutPort is the narrow command port for breaking, joining, moving, and
// merging panes across tabs and toggling synchronized input.
type TabLayoutPort interface {
	BreakPaneIn(paneID int, tabTitle string, activateGlobal bool) (*core.WorkspaceTab, error)
	JoinPaneIn(srcPaneID, dstPaneID int, axis core.SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error)
	MovePaneToRootSplitIn(srcPaneID, dstWSID, dstTabID int, axis core.SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error)
	MergeTabIntoPaneIn(wsID, srcTabID, dstTabID, dstPaneID int, axis core.SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error)
	ToggleSyncInputIn(wsID, tabID int) bool
}

// PopupPort is the narrow command port for opening, hiding, and closing
// floating popup panes.
type PopupPort interface {
	OpenOrTogglePopup(opts core.PopupOptions) (*core.FloatingPane, error)
	HidePopup(wsID int) bool
	ClosePopup(wsID int) bool
}

// LayoutCommandPort composes the narrow pane-visibility, split, tab-layout,
// and popup command ports for backward compatibility.
type LayoutCommandPort interface {
	PaneVisibilityPort
	PaneSplitPort
	TabLayoutPort
	PopupPort
}

// SessionPort abstracts manual session snapshot save/load/restore, reporting,
// retry, and disposal actions triggered from TUI.
type SessionPort interface {
	Save(path string, ui *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error)
	Load(path string) (daemon.WorkbenchSnapshot, error)
	LoadWithMigration(path string, skipBackup bool) (daemon.WorkbenchSnapshot, core.SnapshotLoadMetadata, error)
	Restore(ctx context.Context, snap daemon.WorkbenchSnapshot) (*core.WorkbenchRestoreResult, error)
	LastRestoreReport() *core.RestoreReport
	LastDisposalOptions() []string
	LastRestoreState() (report *core.RestoreReport, disposals []string, pauseAutoSave bool, errKind string)
	RetryFailedRestore(ctx context.Context) (core.RestoreReport, error)
	Dispose(action string) (backupPath string, pauseAutoSave bool, err error)
	RecordRestoreReport(r *core.RestoreReport)
}

// DiagnosticsPort abstracts redacted local health diagnostics queries from TUI.
type DiagnosticsPort interface {
	Summary(ctx context.Context, opts server.DiagnosticsOptions) server.DiagnosticsSummary
}

// DaemonHostPort abstracts the server headless daemon host lifecycle used by tui.App.
type DaemonHostPort interface {
	SetUIHooks(ui server.DaemonUIHooks)
	InstallHandlers()
	UpdateState(attachedClients int)
	RequestShutdown(keepSession bool)
	SetClearSnapshotOnExit()
	SetPreserveSnapshotOnExit()
	StartSessionAutoSave() *core.SessionAutoSaver
	SessionAutoSaver() *core.SessionAutoSaver
	MarkSessionDirty()
	HandleStructuralNotify(lastStructuralRev *uint64) bool
	FinishSessionAutoSave() error
	LastSessionExitError() *core.SessionExitError
	StartConfigWatcher(workspaceRoot string) *config.ConfigWatcher
	ReloadConfig(workspaceRoot string, announce bool)
}

// Compile-time assertions confirming core services satisfy TUI consumer ports.
var (
	_ GroupQueryPort     = (*core.GroupService)(nil)
	_ GroupMemberPort    = (*core.GroupService)(nil)
	_ GroupMessagingPort = (*core.GroupService)(nil)
	_ GroupDispatchPort  = (*core.GroupService)(nil)
	_ GroupPort          = (*core.GroupService)(nil)
	_ GitBranchPort      = (*core.GitWorkbenchService)(nil)
	_ GitStagingPort     = (*core.GitWorkbenchService)(nil)
	_ GitHistoryPort     = (*core.GitWorkbenchService)(nil)
	_ GitPRPort          = (*core.GitWorkbenchService)(nil)
	_ GitIssuePort       = (*core.GitWorkbenchService)(nil)
	_ GitWorktreePort    = (*core.GitWorkbenchService)(nil)
	_ GitPort            = (*core.GitWorkbenchService)(nil)
	_ InboxPort          = (*core.InboxService)(nil)
	_ OrchestrationPort  = (*core.OrchestrationService)(nil)
	_ CatalogPort        = (*core.CatalogService)(nil)
	_ WorkspaceListPort  = (*core.WorkspaceQueryService)(nil)
	_ PaneQueryPort      = (*core.WorkspaceQueryService)(nil)
	_ ViewSnapshotPort   = (*core.WorkspaceQueryService)(nil)
	_ WorkspaceQueryPort = (*core.WorkspaceQueryService)(nil)
	_ PaneVisibilityPort = (*core.LayoutCommandService)(nil)
	_ PaneSplitPort      = (*core.LayoutCommandService)(nil)
	_ TabLayoutPort      = (*core.LayoutCommandService)(nil)
	_ PopupPort          = (*core.LayoutCommandService)(nil)
	_ LayoutCommandPort  = (*core.LayoutCommandService)(nil)
	_ SessionPort        = (*core.SessionService)(nil)
	_ DiagnosticsPort    = (*server.DiagnosticsService)(nil)
	_ DaemonHostPort     = (*server.DaemonHost)(nil)
)

func (a *App) groupPort() GroupPort {
	if a.groups != nil {
		return a.groups
	}
	return compatGroups(a.mgr)
}

func (a *App) groupQueryPort() GroupQueryPort {
	if a.groupCtrl != nil && a.groupCtrl.query != nil {
		return a.groupCtrl.query
	}
	return a.groupPort()
}

func (a *App) groupMemberPort() GroupMemberPort {
	if a.groupCtrl != nil && a.groupCtrl.members != nil {
		return a.groupCtrl.members
	}
	return a.groupPort()
}

func (a *App) groupMessagingPort() GroupMessagingPort {
	if a.groupCtrl != nil && a.groupCtrl.messaging != nil {
		return a.groupCtrl.messaging
	}
	return a.groupPort()
}

func (a *App) groupDispatchPort() GroupDispatchPort {
	if a.groupCtrl != nil && a.groupCtrl.dispatches != nil {
		return a.groupCtrl.dispatches
	}
	return a.groupPort()
}

func (a *App) gitPort() GitPort {
	if a.git != nil {
		return a.git
	}
	return compatGit(a.mgr)
}

func (a *App) gitBranchPort() GitBranchPort {
	if a.gitCtrl != nil && a.gitCtrl.branches != nil {
		return a.gitCtrl.branches
	}
	return a.gitPort()
}

func (a *App) gitStagingPort() GitStagingPort {
	if a.gitCtrl != nil && a.gitCtrl.staging != nil {
		return a.gitCtrl.staging
	}
	return a.gitPort()
}

func (a *App) gitHistoryPort() GitHistoryPort {
	if a.gitCtrl != nil && a.gitCtrl.history != nil {
		return a.gitCtrl.history
	}
	return a.gitPort()
}

func (a *App) gitPRPort() GitPRPort {
	if a.gitCtrl != nil && a.gitCtrl.prs != nil {
		return a.gitCtrl.prs
	}
	return a.gitPort()
}

func (a *App) gitIssuePort() GitIssuePort {
	if a.gitCtrl != nil && a.gitCtrl.issues != nil {
		return a.gitCtrl.issues
	}
	return a.gitPort()
}

func (a *App) gitWorktreePort() GitWorktreePort {
	if a.gitCtrl != nil && a.gitCtrl.worktree != nil {
		return a.gitCtrl.worktree
	}
	return a.gitPort()
}

func (a *App) inboxPort() InboxPort {
	if a.inboxCtrl != nil && a.inboxCtrl.port != nil {
		return a.inboxCtrl.port
	}
	return compatInbox(a.mgr)
}

func (a *App) orchPort() OrchestrationPort {
	if a.agentCtrl != nil && a.agentCtrl.orch != nil {
		return a.agentCtrl.orch
	}
	return compatOrch(a.mgr)
}

func (a *App) catalogPort() CatalogPort {
	if a.settingsCtrl != nil && a.settingsCtrl.catalog != nil {
		return a.settingsCtrl.catalog
	}
	return compatCatalog(a.mgr)
}

func (a *App) workspaceQueryPort() WorkspaceQueryPort {
	if a.ports.wsQuery != nil {
		return a.ports.wsQuery
	}
	return compatQueries(a.mgr)
}

func wsListPort(a *App) WorkspaceListPort {
	if a.ports.wsList != nil {
		return a.ports.wsList
	}
	return a.workspaceQueryPort()
}

func paneQueryPort(a *App) PaneQueryPort {
	if a.ports.paneQuery != nil {
		return a.ports.paneQuery
	}
	return a.workspaceQueryPort()
}

func viewSnapPort(a *App) ViewSnapshotPort {
	if a.ports.viewSnap != nil {
		return a.ports.viewSnap
	}
	return a.workspaceQueryPort()
}

func (a *App) layoutPort() LayoutCommandPort {
	if a.ports.layout != nil {
		return a.ports.layout
	}
	return compatLayouts(a.mgr)
}

func paneVisibilityPort(a *App) PaneVisibilityPort {
	if a.ports.paneVisibility != nil {
		return a.ports.paneVisibility
	}
	return a.layoutPort()
}

func paneSplitPort(a *App) PaneSplitPort {
	if a.ports.paneSplit != nil {
		return a.ports.paneSplit
	}
	return a.layoutPort()
}

func tabLayoutPort(a *App) TabLayoutPort {
	if a.ports.tabLayout != nil {
		return a.ports.tabLayout
	}
	return a.layoutPort()
}

func popupPort(a *App) PopupPort {
	if a.ports.popup != nil {
		return a.ports.popup
	}
	return a.layoutPort()
}

func (a *App) sessionPort() SessionPort {
	if a.ports.sessions != nil {
		return a.ports.sessions
	}
	return compatSessions(a.mgr)
}

func (a *App) diagnosticsPort() DiagnosticsPort {
	if a.ports.diagnostics != nil {
		return a.ports.diagnostics
	}
	return compatDiagnostics(a.mgr)
}

var errGroupUnavailable = errors.New("group service unavailable")

func requireGroupMessagingPort(gp GroupMessagingPort) (GroupMessagingPort, error) {
	if gp == nil {
		return nil, errGroupUnavailable
	}
	return gp, nil
}

func requireGroupQueryPort(gp GroupQueryPort) (GroupQueryPort, error) {
	if gp == nil {
		return nil, errGroupUnavailable
	}
	return gp, nil
}

func requireGroupMemberPort(mp GroupMemberPort) (GroupMemberPort, error) {
	if mp == nil {
		return nil, errGroupUnavailable
	}
	return mp, nil
}

func mustStoreVersion(gp GroupQueryPort) uint64 {
	if gp == nil {
		return 0
	}
	v, err := gp.StoreVersion()
	if err != nil {
		return 0
	}
	return v
}

// workspaceBranchSummary resolves immutable workspace metadata (ID, Title, Root,
// Branch, IsWorktree) through WorkspaceListPort without unsafely reading fields
// on concrete *core.Workspace pointers.
func workspaceBranchSummary(a *App, ws *core.Workspace) core.BranchDisplaySummary {
	if a != nil {
		if q := wsListPort(a); q != nil {
			vs := a.currentView()
			if ws == nil || vs.WS == ws {
				if sum := q.BranchSummary(vs.WSID); sum.WorkspaceID > 0 || sum.Root != "" {
					return sum
				}
			}
			if ws != nil {
				for _, st := range q.WorkspaceStatuses() {
					if viewSnapPort(a).ViewSnapshotFor(st.WorkspaceID, 0).WS == ws {
						if sum := q.BranchSummary(st.WorkspaceID); sum.WorkspaceID > 0 || sum.Root != "" {
							return sum
						}
					}
				}
			}
		}
	}
	if ws == nil {
		return core.BranchDisplaySummary{}
	}
	desc := a.wsDescPort().DescribeWorkspaceRef(ws)
	return core.BranchDisplaySummary{
		WorkspaceID: desc.ID,
		Title:       desc.Title,
		Root:        desc.Root,
		Branch:      desc.Branch,
		IsWorktree:  desc.IsWorktree,
	}
}

func workspaceRootOf(a *App, ws *core.Workspace) string {
	return workspaceBranchSummary(a, ws).Root
}
