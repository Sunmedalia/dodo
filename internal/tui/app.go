package tui

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/tui/attach"
	"dodo/internal/tui/tty"
	"dodo/internal/workspace"
	"github.com/gdamore/tcell/v3"
)

const (
	sidebarDefaultWidth    = 24
	sidebarMinWidth        = 14
	sidebarMaxWidth        = 44
	sidebarHideThreshold   = 4
	defaultMouseFlags      = tcell.MouseButtonEvents | tcell.MouseDragEvents
	keyFrameMinInterval    = 4 * time.Millisecond
	inputFrameMinInterval  = time.Second / 60
	notifyFrameMinInterval = time.Second / 30
	maxEventBatchDrain     = 64
)

// Avoid waiting a full background output frame for interactive shell echo.
func terminalFrameInterval(lastInput time.Time) time.Duration {
	if time.Since(lastInput) < 40*time.Millisecond {
		return keyFrameMinInterval
	}
	return inputFrameMinInterval
}

func sidebarMaxForScreen(screenW int) int {
	byCanvas := screenW - 24 // at least 24 cols for canvas
	byRatio := (screenW * 2) / 5
	lim := min(sidebarMaxWidth, byCanvas, byRatio)
	if lim < sidebarMinWidth {
		return max(8, min(sidebarMinWidth, screenW/3))
	}
	return lim
}

// FocusTarget is a strongly-typed focus enum replacing the old 20+ string focus model.
type FocusTarget uint8

const (
	FocusAgentInput FocusTarget = iota
	FocusAgentLog
	FocusTerminal
	FocusDiff
	FocusFiles
	FocusConfig
	FocusInbox
	FocusSidebar
	FocusGroupInput
	FocusGroupLog
)

func (f FocusTarget) Label() string {
	switch f {
	case FocusAgentInput:
		return "Agent"
	case FocusAgentLog:
		return "Agent (Scroll)"
	case FocusTerminal:
		return "Terminal"
	case FocusDiff:
		return "Diff Review"
	case FocusFiles:
		return "Files (RO)"
	case FocusConfig:
		return "Settings"
	case FocusInbox:
		return "Inbox"
	case FocusSidebar:
		return "Workspaces"
	case FocusGroupInput:
		return "Group"
	case FocusGroupLog:
		return "Group (Scroll)"
	default:
		return "Agent"
	}
}

type clickActionKind uint8

const (
	clickActionFunc clickActionKind = iota
	clickActionToggleTranscriptBlock
	clickActionCopyCodeBlock
	clickActionScrollTranscriptBottom
	clickActionSwitchWorkspaceTab
	clickActionCloseWorkspaceTab
)

type clickTarget struct {
	rect  core.Rect
	fn    func()
	kind  clickActionKind
	id    string
	extra string
	arg1  int
	arg2  int
	view  *agentPaneView
	agent *core.AgentController
}

func (c clickTarget) run(a *App) {
	switch c.kind {
	case clickActionToggleTranscriptBlock:
		if c.view != nil && c.agent != nil {
			c.view.toggleWithJump(c.agent, c.id, false)
		}
	case clickActionCopyCodeBlock:
		lbl := "code block"
		if c.extra != "" {
			lbl = c.extra + " code block"
		}
		a.copyToClipboard(c.id, lbl)
	case clickActionScrollTranscriptBottom:
		if c.view != nil {
			c.view.scrollLines = 0
			c.view.selected = ""
		}
	case clickActionSwitchWorkspaceTab:
		a.switchWorkspaceTab(c.arg1, c.arg2)
	case clickActionCloseWorkspaceTab:
		a.closeWorkspaceTab(c.arg1, c.arg2)
	default:
		if c.fn != nil {
			c.fn()
		}
	}
}

type scrollbarTarget struct {
	rect     core.Rect
	total    int
	visible  int
	offset   int // 0 = top, maxOffset = max(0, total-visible)
	onScroll func(topOffset int)
}

type scrollbarDragState struct {
	target     scrollbarTarget
	grabOffset int // pointer offset from top of thumb
	clientID   uint64
}

type tabDragHit struct {
	rect   core.Rect
	wsID   int
	tabID  int
	index  int // 0-based tab index
	label  string
	active bool
}

type tabDragState struct {
	wsID      int
	tabID     int
	label     string
	origIndex int
	reordered bool
	startX    int
	startY    int
	curX      int
	curY      int
	dragging  bool
	drop      paneDropTarget
	clientID  uint64
}

type paneHeaderHit struct {
	rect   core.Rect
	wsID   int
	tabID  int
	paneID int
	label  string
}

type paneDragState struct {
	wsID         int
	tabID        int
	paneID       int
	label        string
	startX       int
	startY       int
	curX         int
	curY         int
	targetPaneID int
	drop         paneDropTarget
	dragging     bool
	clientID     uint64
}

// AppOptions configures a new TUI workbench instance.
type AppOptions struct {
	Manager                   *core.WorkspaceManager
	Groups                    GroupPort
	GroupQuery                GroupQueryPort
	GroupMembers              GroupMemberPort
	GroupMessaging            GroupMessagingPort
	GroupDispatches           GroupDispatchPort
	Git                       GitPort
	GitBranches               GitBranchPort
	GitStaging                GitStagingPort
	GitHistory                GitHistoryPort
	GitPRs                    GitPRPort
	GitIssues                 GitIssuePort
	GitWorktree               GitWorktreePort
	Inbox                     InboxPort
	Orchestration             OrchestrationPort
	CrossProjectTodos         CrossProjectTodoPort
	Catalog                   CatalogPort
	WorkspaceQuery            WorkspaceQueryPort
	Layout                    LayoutCommandPort
	Sessions                  SessionPort
	Diagnostics               DiagnosticsPort
	WorkspaceOps              WorkspaceOpsPort
	TerminalControl           TerminalControlPort
	Navigation                NavigationPort
	BranchSync                BranchSyncPort
	RuntimeConfig             RuntimeConfigPort
	HostLifecycle             HostLifecyclePort
	Config                    config.Config
	Screen                    tcell.Screen
	ColorTTY                  *tty.ColorTty
	Daemon                    *daemon.Server
	Attach                    *attach.Host
	DaemonHost                DaemonHostPort
	Headless                  bool
	Version                   string
	SessionAutoSave           bool
	PauseAutoSaveUntilRestore bool
	StartupToast              string
	StartupRestoreReport      *core.RestoreReport
	StartupDisposalOptions    []string
	RestoreSidebarOpen        *bool
	RestoreSidebarWidth       int
	OnQuit                    func()
}

// sidebarTabKey scopes sidebar tab expansion by (workspaceID, tabID) because
// tab IDs are monotonic per workspace rather than globally unique.
type sidebarTabKey struct {
	wsID  int
	tabID int
}

// App is the clean presentation & input-routing shell for dodo.
// themeState holds resolved theme palette, styles, terminal colors, and clipboard backend.
type themeState struct {
	palette         Palette
	styles          Styles
	themeCache      map[string]builtThemeCacheEntry
	cfgRevision     uint64
	terminalColors  tty.DefaultColors
	terminalScheme  tty.ColorScheme
	noColor         bool
	lowColor        bool
	themePreviewing bool
	ascii           bool
	clip            clipboard.Clipboard
	clipWriteFn     func(string) bool
	localMux        clipboard.Multiplexer
	localTerm       string
}

// sidebarState holds layout focus, sidebar expansion/scroll, key prefix, and persistence stores.
type sidebarState struct {
	focus               FocusTarget
	windowFocused       bool
	focusedTermTab      *core.TerminalTab
	focusedTermSess     *terminal.Session
	sidebarOpen         bool
	sidebarManual       bool
	sidebarWidth        int // 0 = auto default; >0 = user-resized width within [min, max]
	sidebarIdx          int
	sidebarScroll       int
	sidebarFollowCursor bool
	sidebarListRect     core.Rect
	sidebarTotalRows    int
	zen                 bool
	recentViews         [4]int
	launcher            launcherState
	sidebarMode         sidebarMode
	groupList           sidebarGroupList
	showArchivedGroups  bool
	sidebarAnchor       sidebarSelection
	sidebarExpanded     map[int]bool           // workspaces explicitly expanded in sidebar
	sidebarTabExpanded  map[sidebarTabKey]bool // multi-tab workspace tabs explicitly expanded to show panes
	prefix              string                 // armed chord prefix (e.g. "ctrl+space")
	bindings            map[string]string
	termLocked          bool // Zellij-style passthrough lock for FocusTerminal
	lockedPending       []*tcell.EventKey
	paste               pasteState
	keyRouter           *keyRouter
	mru                 *mruStore
	compHistory         *composerHistoryStore
}

// viewState holds per-pane/workspace view caches and external harness detection hook.
type viewState struct {
	agentViews      map[int]*agentPaneView
	termViews       map[int]*termPaneView
	diffViews       map[int]*diffPaneView
	filesViews      map[int]*filesPaneView
	configViews     map[int]*configPaneView
	inboxViews      map[int]*inboxPaneView
	groupViews      map[int]*groupPaneView
	prStates        map[string]*prState         // gh pull request cache keyed by workspace root
	issueStates     map[string]*issueState      // gh issue cache keyed by workspace root
	historyStates   map[string]*gitHistoryState // git commit/branch/stash cache keyed by workspace root
	prSeq           uint64                      // monotonic gh/git request id; rejects stale results
	harnessDetectFn func(config.HarnessDetectOptions) []config.ExternalHarnessStatus
}

// modalState holds active modal overlay stack and git push flight state.
type modalState struct {
	modal         *Modal
	modalStack    []*Modal
	formModal     *FormModal
	gitPushing    map[string]bool
	inModalAction bool
}

// frameState holds per-frame layout snapshots, rectangles, and click hitboxes.
type frameState struct {
	inDrawFrame        bool
	frameStatusesValid bool
	frameStatuses      []core.WorkspaceStatus
	frameStatsValid    bool
	frameStats         core.GlobalStats
	topBarRect         core.Rect
	tabStripEndX       int
	sidebarRect        core.Rect
	sidebarDivider     core.Rect
	canvasRect         core.Rect
	bottomBarRect      core.Rect
	dividers           []core.Divider
	groupRailDividers  []groupRailDividerHit
	clicks             []clickTarget
	rightClicks        []clickTarget
	doubleClicks       []clickTarget
	scrollbars         []scrollbarTarget
	tabHits            []tabDragHit
	paneHeaders        []paneHeaderHit
	popupClicks        []clickTarget
	inPopupRender      bool
	activeTiledFrame   core.Rect
	tiledPaneCount     int
	tabPaneStatus      paneBarStatus
	paneRects          map[int]core.Rect
	paneContentRects   map[int]core.Rect
}

// dragState holds active pointer drag, PTY mouse forwarding, and text selection state.
type dragState struct {
	dragSidebar         bool
	dragDivider         *core.LayoutNode
	dragGroupRailPaneID int
	dragGroupRailBounds core.Rect
	dragAxis            core.SplitAxis
	dragBounds          core.Rect
	dragClientID        uint64
	dragScrollbar       *scrollbarDragState
	dragTab             *tabDragState
	dragPane            *paneDragState
	ptyMousePaneID      int
	ptyMouseClientID    uint64
	sel                 textSelection
	lastMouseBtns       tcell.ButtonMask
	lastChromeAt        time.Time
	lastChromeX         int
	lastChromeY         int
	lastPaneHeaderID    int
}

// toastState holds transient notifications, inbox polling cursors, and clipboard sequencing.
type toastState struct {
	paneReturn        notificationReturn
	toast             string
	toastLevel        ToastLevel
	toastAt           time.Time
	toastUntil        time.Time
	toastHistory      []toastEntry
	animFrame         int
	lastInboxNoticeID uint64
	lastInboxVer      uint64
	lastInboxPoll     time.Time
	clipSeq           atomic.Uint64
	clipWriteMu       sync.Mutex
	branchPickerSeq   uint64
	resumeSeq         uint64
}

// attentionState holds per-pane attention rings, desktop notify override, and config watcher state.
type attentionState struct {
	attention                paneAttentionTracker
	attnFocusedScratch       map[int]bool
	attnVisibleScratch       map[int]bool
	notifyWriter             io.Writer // optional override for deterministic tests
	cfgWatcher               *config.ConfigWatcher
	configWatchErr           string
	configWatchErrPath       string
	lastWatchedWorkspaceRoot string
}

// loopState holds event-loop channels, background task tracking, and multi-client attachment state.
type loopState struct {
	notifyCh               chan struct{}
	termNotifyCh           chan struct{}
	moreTermOutput         bool
	termDataCh             chan struct{}
	readyTabs              readyTabQueue
	clipReadyCh            chan struct{}
	pendingClipMu          sync.Mutex
	pendingClipText        string
	hasPendingClip         bool
	postCh                 chan func()
	quitCh                 chan struct{}
	quitOnce               sync.Once
	quitFlag               atomic.Bool
	clearSnapshotOnExit    atomic.Bool
	preserveSnapshotOnExit atomic.Bool
	loopRunning            atomic.Bool
	detachReq              bool
	projects               projectPanel

	bgMu     sync.Mutex
	bgClosed bool
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	mirror             *mirrorScreen
	nextClientID       uint64
	activeClientID     uint64
	lastActiveClientID uint64
	attachedCount      int
	screenMu           sync.Mutex

	userNamePrompted bool
	groupWaking      map[string]bool

	viewOverride bool
	viewWSID     int
	viewTabID    int
	curView      core.ViewSnapshot
}

type App struct {
	launchChecked        bool
	launchRoot           string
	launchTools          []launchTool
	hookedChecked        bool
	hookedProbe          uint64
	launchProbe          uint64
	hookedRoot           string
	hookedCfgRev         uint64
	hookedAt             time.Time
	hookedTools          []launchTool
	mgr                  *core.WorkspaceManager
	groups               GroupPort
	groupQuery           GroupQueryPort
	groupMembers         GroupMemberPort
	groupMessaging       GroupMessagingPort
	groupDispatches      GroupDispatchPort
	git                  GitPort
	gitBranches          GitBranchPort
	gitStaging           GitStagingPort
	gitHistory           GitHistoryPort
	gitPRs               GitPRPort
	gitIssues            GitIssuePort
	gitWorktree          GitWorktreePort
	inbox                InboxPort
	orch                 OrchestrationPort
	crossTodos           CrossProjectTodoPort
	catalog              CatalogPort
	wsQuery              WorkspaceQueryPort
	layout               LayoutCommandPort
	sessions             SessionPort
	diagnostics          DiagnosticsPort
	wsOps                WorkspaceOpsPort
	termCtrl             TerminalControlPort
	nav                  NavigationPort
	branchSync           BranchSyncPort
	runtimeCfg           RuntimeConfigPort
	hostLife             HostLifecyclePort
	paneControllers      map[core.PaneKind]PaneController
	cfg                  config.Config
	screen               renderSurface
	rawScreen            tcell.Screen // non-nil only in standalone mode
	imeAnchor            imeAnchor    // hidden-cursor IME anchor for the current frame
	colorSource          terminalColorSource
	daemon               *daemon.Server
	attach               *attach.Host
	host                 DaemonHostPort
	headless             bool
	version              string
	sessionAutoSave      bool
	pauseSessionAutoSave bool
	sessionSaver         *core.SessionAutoSaver
	lastSessionExitErr   atomic.Pointer[core.SessionExitError]
	uiStateMu            sync.RWMutex
	savedSideOpen        bool
	savedSideWidth       int

	themeState
	sidebarState
	viewState
	modalState
	frameState
	dragState
	toastState
	attentionState
	loopState
}

// New creates a TUI App bound to opts.Manager.
func New(opts AppOptions) *App {
	cfg := opts.Config
	if cfg.Shell == "" {
		cfg = config.Default()
	}
	caps := terminal.DetectCurrentIconCapabilities()
	ascii := config.ResolveActivityIcons(cfg.ActivityIcons, caps) == "ascii"

	sidebarOpen := true
	if opts.RestoreSidebarOpen != nil {
		sidebarOpen = *opts.RestoreSidebarOpen
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	a := &App{
		mgr:                  opts.Manager,
		groups:               opts.Groups,
		groupQuery:           opts.GroupQuery,
		groupMembers:         opts.GroupMembers,
		groupMessaging:       opts.GroupMessaging,
		groupDispatches:      opts.GroupDispatches,
		git:                  opts.Git,
		gitBranches:          opts.GitBranches,
		gitStaging:           opts.GitStaging,
		gitHistory:           opts.GitHistory,
		gitPRs:               opts.GitPRs,
		gitIssues:            opts.GitIssues,
		gitWorktree:          opts.GitWorktree,
		inbox:                opts.Inbox,
		orch:                 opts.Orchestration,
		crossTodos:           opts.CrossProjectTodos,
		catalog:              opts.Catalog,
		wsQuery:              opts.WorkspaceQuery,
		layout:               opts.Layout,
		sessions:             opts.Sessions,
		diagnostics:          opts.Diagnostics,
		wsOps:                opts.WorkspaceOps,
		termCtrl:             opts.TerminalControl,
		nav:                  opts.Navigation,
		branchSync:           opts.BranchSync,
		runtimeCfg:           opts.RuntimeConfig,
		hostLife:             opts.HostLifecycle,
		paneControllers:      defaultPaneControllers(),
		cfg:                  cfg,
		screen:               newStandaloneScreen(opts.Screen),
		rawScreen:            opts.Screen,
		daemon:               opts.Daemon,
		attach:               opts.Attach,
		host:                 opts.DaemonHost,
		headless:             opts.Headless,
		version:              opts.Version,
		sessionAutoSave:      opts.SessionAutoSave,
		pauseSessionAutoSave: opts.PauseAutoSaveUntilRestore,
		savedSideOpen:        sidebarOpen,
		savedSideWidth:       opts.RestoreSidebarWidth,
		themeState: themeState{
			ascii: ascii,
			clip:  clipboard.Clipboard{},
		},
		sidebarState: sidebarState{
			focus:               FocusAgentInput,
			windowFocused:       true,
			sidebarOpen:         sidebarOpen,
			sidebarWidth:        opts.RestoreSidebarWidth,
			sidebarFollowCursor: true,
			sidebarExpanded:     map[int]bool{},
			sidebarTabExpanded:  map[sidebarTabKey]bool{},
			mru:                 loadMRUStore(cfg.FilePath),
			compHistory:         loadComposerHistoryStore(cfg.FilePath),
		},
		viewState: viewState{
			agentViews:  map[int]*agentPaneView{},
			termViews:   map[int]*termPaneView{},
			diffViews:   map[int]*diffPaneView{},
			filesViews:  map[int]*filesPaneView{},
			configViews: map[int]*configPaneView{},
			inboxViews:  map[int]*inboxPaneView{},
			groupViews:  map[int]*groupPaneView{},
		},
		loopState: loopState{
			notifyCh:     make(chan struct{}, 1),
			termNotifyCh: make(chan struct{}, 1),
			termDataCh:   make(chan struct{}, 1),
			clipReadyCh:  make(chan struct{}, 1),
			postCh:       make(chan func(), 64),
			quitCh:       make(chan struct{}),
			bgCtx:        bgCtx,
			bgCancel:     bgCancel,
		},
	}
	if a.daemon != nil && a.workspaceQueryPort() != nil {
		root := a.workspaceQueryPort().Root()
		a.projects.names = map[string]string{root: workspace.ProjectName(root)}
	}
	if opts.ColorTTY != nil {
		a.colorSource = opts.ColorTTY
	} else if opts.Screen != nil {
		if tty, ok := opts.Screen.Tty(); ok {
			if cs, ok := tty.(terminalColorSource); ok {
				a.colorSource = cs
			}
		}
	}
	if a.colorSource != nil {
		a.colorSource.SetOnChange(a.Notify)
	}
	a.terminalColors, a.terminalScheme, a.noColor, a.lowColor = a.readTerminalEnvironment()
	a.palette, a.styles = buildThemeWithOptions(cfg.Theme, a.themeBuildOpts())
	a.syncTerminalThemeColors()
	invalidKeys := a.rebuildKeybindings()
	if len(cfg.LoadWarnings) > 0 {
		a.ToastWithLevel(ToastWarn, "Config warning: "+cfg.LoadWarnings[0], 6*time.Second)
	} else if len(invalidKeys) > 0 {
		a.ToastWithLevel(ToastWarn, "Ignored invalid keybinding: "+invalidKeys[0], 6*time.Second)
	} else if opts.StartupToast != "" {
		a.ToastWithLevel(ToastInfo, opts.StartupToast, 6*time.Second)
	}
	if !opts.Headless && shouldPromptStartupRestoreModal(opts.StartupRestoreReport, opts.StartupDisposalOptions) {
		a.openRestoreReportModal(opts.StartupRestoreReport, opts.StartupDisposalOptions, opts.StartupToast)
	}
	wireManagerPorts(a, opts.Manager)
	if a.hostLifePort() != nil {
		a.hostLifePort().SetUIStateProvider(a.uiStateSnapshot)
		a.lastWatchedWorkspaceRoot = a.activeWorkspaceRoot()
		if ip := a.inboxPort(); ip != nil {
			if latestID, _ := ip.LatestNotice(); latestID > 0 {
				a.lastInboxNoticeID = latestID
			}
		}
		a.hostLifePort().SetClipboardHandler(a.enqueueTerminalClipboard)
		if !opts.Headless {
			a.hostLifePort().SetLastPaneExitedHandler(a.RequestQuit)
		}
		if cfg.SidebarShowPanes {
			a.expandAllSidebarNodes()
		}
	}
	if a.daemon != nil && a.attach == nil {
		a.attach = attach.NewHost(a.daemon)
	}
	if opts.Daemon != nil && opts.Manager != nil {
		if a.host == nil {
			a.host = core.NewDaemonHost(core.DaemonHostOptions{
				Manager:                   opts.Manager,
				Server:                    opts.Daemon,
				Config:                    cfg,
				SessionAutoSave:           opts.SessionAutoSave,
				PauseAutoSaveUntilRestore: opts.PauseAutoSaveUntilRestore,
				UI:                        a.daemonUIHooks(),
			})
		} else {
			a.host.SetUIHooks(a.daemonUIHooks())
		}
		a.InstallDaemonHandlers()
	}
	return a
}

func (a *App) signalTerminalDataReady(tab *core.TerminalTab) {
	a.readyTabs.add(tab)
	select {
	case a.termDataCh <- struct{}{}:
	default:
	}
}

func (a *App) enqueueTerminalClipboard(text string) {
	if text == "" {
		return
	}
	a.pendingClipMu.Lock()
	a.pendingClipText = text
	a.hasPendingClip = true
	a.pendingClipMu.Unlock()
	select {
	case a.clipReadyCh <- struct{}{}:
	default:
	}
}
