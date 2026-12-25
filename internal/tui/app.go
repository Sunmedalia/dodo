package tui

import (
	"context"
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
	WorkspaceList             WorkspaceListPort
	PaneQuery                 PaneQueryPort
	ViewSnapshot              ViewSnapshotPort
	Layout                    LayoutCommandPort
	PaneVisibility            PaneVisibilityPort
	PaneSplit                 PaneSplitPort
	TabLayout                 TabLayoutPort
	Popup                     PopupPort
	Sessions                  SessionPort
	Diagnostics               DiagnosticsPort
	WorkspaceOps              WorkspaceOpsPort
	WorkspaceLifecycle        WorkspaceLifecyclePort
	TabOps                    TabOpsPort
	WorkspaceScripts          WorkspaceScriptPort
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

type App struct {
	gitCtrl              *gitController
	settingsCtrl         *settingsController
	groupCtrl            *groupController
	modalCtrl            *modalController
	agentCtrl            *agentController
	diffCtrl             *diffController
	termUI               *termController
	filesCtrl            *filesController
	inboxCtrl            *inboxController
	composerCtrl         *composerController
	projectsCtrl         *projectsController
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
	wsList               WorkspaceListPort
	paneQuery            PaneQueryPort
	viewSnap             ViewSnapshotPort
	layout               LayoutCommandPort
	paneVisibility       PaneVisibilityPort
	paneSplit            PaneSplitPort
	tabLayout            TabLayoutPort
	popup                PopupPort
	sessions             SessionPort
	diagnostics          DiagnosticsPort
	wsOps                WorkspaceOpsPort
	wsLifecycle          WorkspaceLifecyclePort
	tabOps               TabOpsPort
	wsScripts            WorkspaceScriptPort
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
		wsList:               opts.WorkspaceList,
		paneQuery:            opts.PaneQuery,
		viewSnap:             opts.ViewSnapshot,
		layout:               opts.Layout,
		paneVisibility:       opts.PaneVisibility,
		paneSplit:            opts.PaneSplit,
		tabLayout:            opts.TabLayout,
		popup:                opts.Popup,
		sessions:             opts.Sessions,
		diagnostics:          opts.Diagnostics,
		wsOps:                opts.WorkspaceOps,
		wsLifecycle:          opts.WorkspaceLifecycle,
		tabOps:               opts.TabOps,
		wsScripts:            opts.WorkspaceScripts,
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
	initControllers(a)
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
		a.modalCtrl.openRestoreReportModal(opts.StartupRestoreReport, opts.StartupDisposalOptions, opts.StartupToast)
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
