package tui

import (
	"time"

	"dodo/internal/config"
	"github.com/gdamore/tcell/v3"
)

// Domain controller structs owned by App. Moving cohesive workflows together
// with their domain-specific UI state and narrow ports off *App prevents
// tui.App from acting as a God Object while keeping shared shell services
// (theme, rendering, event loop, notifications, focus/sidebar coordination)
// centralized on App.

type workbenchPorts struct {
	wsQuery         WorkspaceQueryPort
	wsList          WorkspaceListPort
	paneQuery       PaneQueryPort
	viewSnap        ViewSnapshotPort
	wsDescriptors   WorkspaceDescriptorPort
	paneDescriptors PaneDescriptorPort
	layout          LayoutCommandPort
	paneVisibility  PaneVisibilityPort
	paneSplit       PaneSplitPort
	tabLayout       TabLayoutPort
	popup           PopupPort
	sessions        SessionPort
	diagnostics     DiagnosticsPort
	wsOps           WorkspaceOpsPort
	wsLifecycle     WorkspaceLifecyclePort
	tabOps          TabOpsPort
	wsScripts       WorkspaceScriptPort
	nav             NavigationPort
	branchSync      BranchSyncPort
	hostLife        HostLifecyclePort
}

type gitController struct {
	a               *App
	branches        GitBranchPort
	staging         GitStagingPort
	history         GitHistoryPort
	prs             GitPRPort
	issues          GitIssuePort
	worktree        GitWorktreePort
	prStates        map[string]*prState
	issueStates     map[string]*issueState
	historyStates   map[string]*gitHistoryState
	prSeq           uint64
	branchPickerSeq uint64
	gitPushing      map[string]bool
}

func (c *gitController) cachedRootCount() int {
	if c == nil {
		return 0
	}
	return len(c.prStates) + len(c.issueStates) + len(c.historyStates)
}

func (c *gitController) pruneStaleRoots(liveRoots map[string]struct{}) {
	if c == nil {
		return
	}
	for root := range c.prStates {
		if _, ok := liveRoots[root]; !ok {
			delete(c.prStates, root)
		}
	}
	for root := range c.issueStates {
		if _, ok := liveRoots[root]; !ok {
			delete(c.issueStates, root)
		}
	}
	for root := range c.historyStates {
		if _, ok := liveRoots[root]; !ok {
			delete(c.historyStates, root)
		}
	}
}

type settingsController struct {
	a                        *App
	catalog                  CatalogPort
	runtimeCfg               RuntimeConfigPort
	views                    map[int]*configPaneView
	harnessDetectFn          func(config.HarnessDetectOptions) []config.ExternalHarnessStatus
	cfgWatcher               *config.ConfigWatcher
	configWatchErr           string
	configWatchErrPath       string
	lastWatchedWorkspaceRoot string
}

func (c *settingsController) cachedViewCount() int {
	if c == nil {
		return 0
	}
	return len(c.views)
}

func (c *settingsController) pruneStalePanes(live map[int]struct{}) {
	if c == nil {
		return
	}
	for id, v := range c.views {
		if _, ok := live[id]; !ok {
			if v != nil && v.themePreviewActive {
				c.cancelConfigPaneThemePreview(id)
			}
			delete(c.views, id)
		}
	}
}

type groupController struct {
	a            *App
	query        GroupQueryPort
	members      GroupMemberPort
	messaging    GroupMessagingPort
	dispatches   GroupDispatchPort
	views        map[int]*groupPaneView
	waking       map[string]bool
	railDividers []groupRailDividerHit
	showArchived bool
}

func (c *groupController) cachedViewCount() int {
	if c == nil {
		return 0
	}
	return len(c.views)
}

func (c *groupController) pruneStalePanes(live map[int]struct{}) {
	if c == nil {
		return
	}
	for id := range c.views {
		if _, ok := live[id]; !ok {
			delete(c.views, id)
			if c.a != nil && c.a.dragGroupRailPaneID == id {
				c.a.dragGroupRailPaneID = 0
				c.a.dragClientID = 0
			}
		}
	}
}

type modalController struct {
	a             *App
	stack         []*Modal
	inAction      bool
	resumeSeq     uint64
	launchChecked bool
	launchRoot    string
	launchTools   []launchTool
	launchProbe   uint64
	hookedChecked bool
	hookedProbe   uint64
	hookedRoot    string
	hookedCfgRev  uint64
	hookedAt      time.Time
	hookedTools   []launchTool
}

type agentController struct {
	a     *App
	orch  OrchestrationPort
	views map[int]*agentPaneView
}

func (c *agentController) cachedViewCount() int {
	if c == nil {
		return 0
	}
	return len(c.views)
}

func (c *agentController) pruneStalePanes(live map[int]struct{}) {
	if c == nil {
		return
	}
	for id, av := range c.views {
		if _, ok := live[id]; !ok {
			av.clearAttachments()
			delete(c.views, id)
		}
	}
}

type diffController struct {
	a     *App
	views map[int]*diffPaneView
}

func (c *diffController) cachedViewCount() int {
	if c == nil {
		return 0
	}
	return len(c.views)
}

func (c *diffController) pruneStalePanes(live map[int]struct{}) {
	if c == nil {
		return
	}
	for id := range c.views {
		if _, ok := live[id]; !ok {
			delete(c.views, id)
		}
	}
}

type termController struct {
	a             *App
	ctrl          TerminalControlPort
	views         map[int]*termPaneView
	focusedTab    TerminalTabPort
	focusedSess   any
	lockedPending []*tcell.EventKey
	readyTabs     readyTabQueue
}

func (c *termController) cachedViewCount() int {
	if c == nil {
		return 0
	}
	return len(c.views)
}

func (c *termController) pruneStalePanes(live map[int]struct{}) {
	if c == nil {
		return
	}
	for id := range c.views {
		if _, ok := live[id]; !ok {
			delete(c.views, id)
		}
	}
}

type filesController struct {
	a     *App
	views map[int]*filesPaneView
}

func (c *filesController) cachedViewCount() int {
	if c == nil {
		return 0
	}
	return len(c.views)
}

func (c *filesController) pruneStalePanes(live map[int]struct{}) {
	if c == nil {
		return
	}
	for id := range c.views {
		if _, ok := live[id]; !ok {
			delete(c.views, id)
		}
	}
}

type inboxController struct {
	a            *App
	port         InboxPort
	views        map[int]*inboxPaneView
	lastNoticeID uint64
	lastVer      uint64
	lastPoll     time.Time
}

func (c *inboxController) cachedViewCount() int {
	if c == nil {
		return 0
	}
	return len(c.views)
}

func (c *inboxController) pruneStalePanes(live map[int]struct{}) {
	if c == nil {
		return
	}
	for id := range c.views {
		if _, ok := live[id]; !ok {
			delete(c.views, id)
		}
	}
}

type composerController struct {
	a       *App
	history *composerHistoryStore
	paste   pasteState
}

type projectsController struct {
	a          *App
	crossTodos CrossProjectTodoPort
	panel      projectPanel
}

func (a *App) totalCachedControllerEntries() int {
	return a.agentCtrl.cachedViewCount() +
		a.termUI.cachedViewCount() +
		a.diffCtrl.cachedViewCount() +
		a.filesCtrl.cachedViewCount() +
		a.settingsCtrl.cachedViewCount() +
		a.inboxCtrl.cachedViewCount() +
		a.groupCtrl.cachedViewCount() +
		a.gitCtrl.cachedRootCount()
}

func (a *App) pruneControllerState(livePanes map[int]struct{}, liveRoots map[string]struct{}) {
	a.agentCtrl.pruneStalePanes(livePanes)
	a.termUI.pruneStalePanes(livePanes)
	a.diffCtrl.pruneStalePanes(livePanes)
	a.filesCtrl.pruneStalePanes(livePanes)
	a.settingsCtrl.pruneStalePanes(livePanes)
	a.inboxCtrl.pruneStalePanes(livePanes)
	a.groupCtrl.pruneStalePanes(livePanes)
	a.gitCtrl.pruneStaleRoots(liveRoots)
}

func initControllers(a *App, opts AppOptions, cfg config.Config) {
	a.gitCtrl = &gitController{
		a:        a,
		branches: opts.GitBranches,
		staging:  opts.GitStaging,
		history:  opts.GitHistory,
		prs:      opts.GitPRs,
		issues:   opts.GitIssues,
		worktree: opts.GitWorktree,
	}
	a.settingsCtrl = &settingsController{
		a:          a,
		catalog:    opts.Catalog,
		runtimeCfg: opts.RuntimeConfig,
		views:      map[int]*configPaneView{},
	}
	a.groupCtrl = &groupController{
		a:          a,
		query:      opts.GroupQuery,
		members:    opts.GroupMembers,
		messaging:  opts.GroupMessaging,
		dispatches: opts.GroupDispatches,
		views:      map[int]*groupPaneView{},
	}
	a.modalCtrl = &modalController{a: a}
	a.agentCtrl = &agentController{
		a:     a,
		orch:  opts.Orchestration,
		views: map[int]*agentPaneView{},
	}
	a.diffCtrl = &diffController{
		a:     a,
		views: map[int]*diffPaneView{},
	}
	a.termUI = &termController{
		a:     a,
		ctrl:  opts.TerminalControl,
		views: map[int]*termPaneView{},
	}
	a.filesCtrl = &filesController{
		a:     a,
		views: map[int]*filesPaneView{},
	}
	a.inboxCtrl = &inboxController{
		a:     a,
		port:  opts.Inbox,
		views: map[int]*inboxPaneView{},
	}
	a.composerCtrl = &composerController{
		a:       a,
		history: loadComposerHistoryStore(cfg.FilePath),
	}
	a.projectsCtrl = &projectsController{
		a:          a,
		crossTodos: opts.CrossProjectTodos,
	}
}
