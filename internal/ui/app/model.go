package app

import (
	"context"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
)

type overlayKind uint8

const (
	overlayNone overlayKind = iota
	overlayPalette
	overlayHelp
	overlayWorkspaces
	overlayNewTab
	overlayPrompt
	overlayQuit
	overlayMenu
	overlayConfirm
	overlayForm
	overlayQuickOpen
	overlayJumpPane
	overlayJoinPane
	overlayHiddenPanes
	overlayAgentSwitcher
	overlayOps
	overlayThemePicker
	overlayBranchPicker
)

func (o overlayKind) String() string {
	switch o {
	case overlayPalette:
		return "palette"
	case overlayHelp:
		return "help"
	case overlayWorkspaces:
		return "workspaces"
	case overlayNewTab:
		return "new_tab"
	case overlayPrompt:
		return "prompt"
	case overlayQuit:
		return "quit"
	case overlayMenu:
		return "menu"
	case overlayConfirm:
		return "confirm"
	case overlayForm:
		return "form"
	case overlayQuickOpen:
		return "quick_open"
	case overlayJumpPane:
		return "jump_pane"
	case overlayJoinPane:
		return "join_pane"
	case overlayHiddenPanes:
		return "hidden_panes"
	case overlayAgentSwitcher:
		return "agent_switcher"
	case overlayOps:
		return "ops"
	case overlayThemePicker:
		return "theme_picker"
	case overlayBranchPicker:
		return "branch_picker"
	default:
		return ""
	}
}

// WorkbenchModel is the single-goroutine MVU root model for the next-gen Dodo
// multi-pane BSP workbench shell. All state is exclusively owned by the UI loop
// with zero mutexes in Update() or View().
type WorkbenchModel struct {
	opts            Options
	paneFactory     pane.Factory
	store           *store.ClientStore
	themeName       string
	terminalIsLight bool
	theme           theme.Theme
	themeState      themeRuntimeState

	width       int
	height      int
	prefixArmed bool
	termLocked  bool
	keys        *keybindingMap

	windowFocused        bool
	unreadDone           map[string]string
	prevPaneAttention    map[string]paneAttentionSnapshot
	lastDesktopNotify    map[string]time.Time
	attentionInitialized bool
	attention            attentionState
	lastProgressState    uint8
	lastProgressValue    int
	mruFiles             []string
	prefs                appRuntimePrefsState

	splitView           *kit.SplitView
	activeTabBar        *kit.TabBar
	toasts              *kit.ToastStack
	hits                *render.HitMap
	panes               map[string]pane.Model
	paneSizes           map[string][2]int
	paneRects           map[string]layout.Rect
	agentRevisions      map[string]uint64
	pendingFocusUID     string
	pendingOpenFile     *pendingOpenFile
	pendingDiffAction   string
	pendingInitialFile  string
	mouseCapturePaneUID string

	// Cached layout geometry from most recent View() pass.
	topBarRect      layout.Rect
	topRuleY        int
	botRuleY        int
	sidebarRect     layout.Rect
	sidebarListRect layout.Rect
	sidebarEdgeRect layout.Rect
	mainRect        layout.Rect
	statusBarRect   layout.Rect
	floatingBoxRect layout.Rect
	floatingRect    layout.Rect
	sidebarRows     []sidebarRow

	// Sidebar tree & keyboard navigation state.
	sidebarMode        sidebarModeKind
	sidebarFocused     bool
	sidebarShowPanes   bool
	sidebarIdx         int
	sidebarScroll      int
	sidebarExpanded    map[int]bool
	sidebarTabExpanded map[[2]int]bool

	// Hover, press-edge & double-click interaction state.
	primaryDown                bool
	hoverHitID                 string
	hoverX                     int
	hoverY                     int
	hasHover                   bool
	lastClickID                string
	lastClickAt                time.Time
	ignoreBackdropUntilRelease bool

	// Interactive drag, selection & layout sync state.
	draggingSidebar, hoverSidebarEdge          bool
	dragTab                                    tabDragState
	paneDrag                                   paneDragState
	tabDrop                                    dropTarget
	sel                                        shellSelectionState
	dragDividerSnapshot                        *kit.SplitDivider
	lastSentSplitDivID                         string
	lastSentSplitRatio                         float64
	syncedLayoutWorkspaceID, syncedLayoutTabID int
	syncedLayoutLeafIDs                        []int
	syncedSnapshotVer                          uint64
	presetIndex                                int

	// Modal & overlay widgets.
	overlay                                                                 overlayKind
	palette                                                                 *kit.FuzzyPicker
	wsPicker                                                                *kit.FuzzyPicker
	newTabPicker                                                            *kit.FuzzyPicker
	newTabTargetWSRef                                                       string
	helpModal                                                               *kit.Modal
	helpScroll                                                              int
	promptModal                                                             *kit.Modal
	promptInput                                                             inputbuf.TextInput
	promptKind                                                              promptActionKind
	promptLabel, promptTargetWSRef, promptTargetTabRef, promptTargetPaneUID string
	quitModal                                                               *kit.Modal
	quitSelection                                                           int
	contextMenu                                                             *kit.ContextMenu
	confirmModal                                                            *kit.ConfirmModal
	formModal                                                               *kit.FormModal
	quickOpenPicker                                                         *kit.FuzzyPicker
	jumpPanePicker                                                          *kit.FuzzyPicker
	joinPanePicker                                                          *kit.FuzzyPicker
	hiddenPanePicker                                                        *kit.FuzzyPicker
	agentSwitcher                                                           *kit.FuzzyPicker
	branchPicker                                                            branchPickerState
	ops                                                                     opsState

	nowFn func() time.Time
}

// New constructs a WorkbenchModel configured with opts.
func New(opts Options) *WorkbenchModel {
	factory := opts.PaneFactory
	if factory == nil {
		factory = DefaultPaneFactory()
	}
	themeName := normalizeThemeName(opts.ThemeName)
	sv := kit.NewSplitView(nil)
	sv.DrawPaneFrames = false
	sv.SharedHeaderVerticalDividers = true
	sv.ASCII = opts.ASCII

	m := &WorkbenchModel{
		opts:               opts,
		paneFactory:        factory,
		store:              store.NewClientStore(),
		themeName:          themeName,
		keys:               newKeybindingMap(opts.Keybindings),
		windowFocused:      true,
		sidebarShowPanes:   true,
		unreadDone:         make(map[string]string),
		prevPaneAttention:  make(map[string]paneAttentionSnapshot),
		lastDesktopNotify:  make(map[string]time.Time),
		splitView:          sv,
		activeTabBar:       kit.NewTabBar("topbar:tabs"),
		toasts:             kit.NewToastStack("workbench:toasts"),
		hits:               render.NewHitMap(),
		panes:              make(map[string]pane.Model),
		paneSizes:          make(map[string][2]int),
		paneRects:          make(map[string]layout.Rect),
		agentRevisions:     make(map[string]uint64),
		sidebarExpanded:    make(map[int]bool),
		sidebarTabExpanded: make(map[[2]int]bool),
		contextMenu:        kit.NewContextMenu("workbench:menu"),
		topRuleY:           -1,
		botRuleY:           -1,
		pendingInitialFile: strings.TrimSpace(opts.InitialFile),
		nowFn:              time.Now,
	}
	m.prefs.reviewDefaultMode = strings.ToLower(strings.TrimSpace(opts.ReviewDefaultViewMode))
	if opts.SidebarOpen != nil {
		m.store.SidebarOpen = *opts.SidebarOpen
	}
	if opts.SidebarWidth > 0 {
		m.store.SetSidebarWidth(opts.SidebarWidth)
	}
	if opts.SidebarOpen == nil && opts.SidebarWidth <= 0 {
		m.loadSidebarState()
	}
	m.initThemeState()
	m.initOverlays()
	m.initBranchPicker()
	return m
}

func (m *WorkbenchModel) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// Store exposes the single-owner ClientStore.
func (m *WorkbenchModel) Store() *store.ClientStore { return m.store }

// Theme returns the currently active resolved Theme.
func (m *WorkbenchModel) Theme() theme.Theme { return m.theme }

// ThemeName returns the configured theme mode ("dark", "light", "high-contrast", "auto").
func (m *WorkbenchModel) ThemeName() string { return m.themeName }

// PrefixArmed reports whether tmux-style Ctrl+B prefix mode is currently armed.
func (m *WorkbenchModel) PrefixArmed() bool { return m.prefixArmed }

// ActiveOverlay returns the name of the active modal overlay, or "" if none is open.
func (m *WorkbenchModel) ActiveOverlay() string { return m.overlay.String() }

// PaneModel returns the cached pane.Model for uid, if instantiated.
func (m *WorkbenchModel) PaneModel(uid string) pane.Model { return m.panes[uid] }

// Init implements runtime.Model by fetching the initial workspace snapshot and live chrome metadata.
func (m *WorkbenchModel) Init() runtime.Cmd {
	cmds := []runtime.Cmd{
		store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()),
		m.loadShellConfigCmd(), m.refreshInboxUnreadCmd(), m.loadSidebarGroupsCmd(),
		m.refreshProjectsCmd(), m.refreshLaunchToolsCmd(), m.checkStartupRestoreCmd(),
		m.loadOpsScriptsSilentCmd(), m.loadActiveWorkspaceGitStatusCmd(),
	}
	if m.keys != nil && len(m.keys.warnings) > 0 {
		cmds = append(cmds, m.pushToast(kit.ToastWarning, "Keybindings", strings.Join(m.keys.warnings, "; ")))
	}
	if msg := strings.TrimSpace(m.opts.StartupToast); msg != "" {
		cmds = append(cmds, m.pushToast(kit.ToastInfo, "Session", msg))
	}
	return runtime.Batch(cmds...)
}

// Subs implements runtime.Model by deriving on-demand daemon event and visible
// pane subscriptions from the ClientStore.
func (m *WorkbenchModel) Subs() runtime.SubSet {
	visible := m.store.VisiblePanes()
	subs := store.BuildSubsWithOptions(m.opts.Client, visible, m.paneSizes, store.StreamOptions{
		InitialSeq:     m.store.LastEventSeq,
		DaemonID:       m.store.DaemonID,
		ClientID:       m.opts.ClientID,
		AgentRevisions: m.agentRevisions,
		NextRefreshSeq: m.store.NextRefreshSeq,
	})
	if m.ops.pauseEventSub {
		delete(subs, store.SubKeyEvents)
	}
	if m.opts.ListProjects != nil {
		subs["ui:projects"] = m.projectsSubFunc()
	}
	if m.overlay == overlayOps && m.ops.kind == opsTasks {
		subs["ui:tasks_tick"] = func(ctx context.Context, send func(runtime.Msg)) {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-ticker.C:
					send(opsTasksTickMsg{Now: now})
				}
			}
		}
	}
	if m.needsAnimationTick(visible) {
		subs["ui:tick"] = func(ctx context.Context, send func(runtime.Msg)) {
			ticker := time.NewTicker(120 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-ticker.C:
					send(runtime.FrameTickMsg{Now: now})
				}
			}
		}
	}
	return subs
}

// Update implements runtime.Model on the single UI goroutine.
func (m *WorkbenchModel) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	if msg == nil {
		return m, nil
	}
	if cmd, handled := m.handleOpsMsg(msg); handled {
		return m, cmd
	}

	switch ev := msg.(type) {
	case runtime.ResizeMsg:
		m.clearShellSelection()
		if ev.Width > 0 {
			m.width = ev.Width
		}
		if ev.Height > 0 {
			m.height = ev.Height
		}
		if m.width > 0 && m.height >= 3 {
			return m, m.syncPaneGeometries(true)
		}
		return m, m.broadcastToVisiblePanes(ev)

	case runtime.ColorSchemeMsg:
		if ev.HasColors {
			m.setTerminalEnv(ev.Colors, ev.Scheme, m.themeState.noColor, m.themeState.lowColor)
		} else {
			m.setTerminalLight(!ev.Dark)
		}
		return m, nil

	case runtime.FocusMsg:
		m.windowFocused = ev.Focused
		var extraCmds []runtime.Cmd
		if !ev.Focused {
			m.primaryDown = false
			m.prefixArmed = false
			m.keys.reset()
			m.restoreThemePreview()
			if dragCmd := m.finishActiveDrags(); dragCmd != nil {
				extraCmds = append(extraCmds, dragCmd)
			}
		} else {
			if m.store.FocusedPaneUID != "" && !m.sidebarFocused && m.overlay == overlayNone {
				m.clearUnreadDone(m.store.FocusedPaneUID)
			}
			// Re-sync workspace branch and ahead/behind counts on terminal focus gain.
			if m.store.HasSnapshot {
				extraCmds = append(extraCmds, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
			}
			if gitCmd := m.loadActiveWorkspaceGitStatusCmd(); gitCmd != nil {
				extraCmds = append(extraCmds, gitCmd)
			}
		}
		extraCmds = append(extraCmds, m.broadcastToVisiblePanes(ev))
		return m, runtime.Batch(extraCmds...)

	case runtime.FrameTickMsg:
		m.attention.spinIdx++
		m.toasts.Prune(ev.Now)
		_ = m.activeRecentDone()
		return m, runtime.Batch(m.maybeRefreshProjectsOnTick(ev.Now), m.broadcastToVisiblePanes(ev))

	case projectsPolledMsg:
		m.attention.otherProjects = ev.projects
		return m, nil

	case toastExpireMsg:
		m.toasts.Prune(ev.Now)
		return m, nil

	case runtime.ErrMsg:
		if ev.Err != nil {
			return m, m.pushToast(kit.ToastError, "Error", ev.Err.Error())
		}
		return m, nil

	case runtime.QuitMsg:
		m.clearTerminalProgressOnFocusChange()
		return m, nil

	case shutdownResultMsg:
		m.ops.pauseEventSub = false
		if ev.Err != nil {
			m.closeOverlay()
			return m, m.pushToast(kit.ToastError, "Shutdown", ev.Err.Error())
		}
		return m, runtime.Quit("shutdown")

	case themePersistResultMsg:
		if ev.Err != nil {
			return m, m.pushToast(kit.ToastWarning, "Theme", "Saved locally only: "+ev.Err.Error())
		}
		return m, nil

	case shellConfigLoadedMsg:
		if ev.err == nil {
			return m, m.applyShellConfigSnapshot(ev.snap)
		}
		return m, nil

	case shellConfigReloadedMsg:
		if ev.err != nil {
			return m, m.pushToast(kit.ToastError, "Config", "Reload failed: "+ev.err.Error())
		}
		return m, runtime.Batch(
			m.applyShellConfigSnapshot(ev.snap),
			m.pushToast(kit.ToastSuccess, "Config", "Reloaded configuration"),
		)

	case gitBranchesLoadedMsg:
		m.handleGitBranchesLoaded(ev)
		return m, nil

	case gitBranchActionDoneMsg:
		if ev.err != nil {
			return m, m.pushToast(kit.ToastError, "Git Branch", ev.err.Error())
		}
		msgText := strings.TrimSpace(ev.res.Message)
		if msgText == "" {
			if ev.op == "create" {
				msgText = "Created branch " + ev.branch
			} else {
				msgText = "Switched to " + ev.branch
			}
		}
		return m, runtime.Batch(
			m.pushToast(kit.ToastSuccess, "Git Branch", msgText),
			store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()),
			m.loadActiveWorkspaceGitStatusCmd(),
		)

	case quickOpenFilesMsg:
		m.handleQuickOpenFiles(ev)
		return m, nil

	case worktreeChangesSnapMsg:
		m.applyWorktreeSnapshotToConfirm(ev)
		return m, nil

	case worktreeRemovedMsg:
		return m, m.handleWorktreeRemovedMsg(ev)

	case worktreeActionMsg:
		if ev.err != nil {
			return m, m.pushToast(kit.ToastError, "Worktree", ev.err.Error())
		}
		return m, runtime.Batch(
			m.pushToast(kit.ToastSuccess, "Worktree", "Created worktree "+ev.title),
			store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()),
		)

	case store.WorkspaceSnapshotMsg:
		return m, m.handleWorkspaceSnapshot(ev)

	case store.EventEnvelopeMsg:
		return m, m.handleEventEnvelope(ev)

	case store.TerminalFrameMsg:
		return m, m.handleTerminalFrame(ev)

	case store.AgentStreamMsg:
		return m, m.handleAgentStream(ev)

	case store.ReconnectStateMsg:
		m.store.ApplyReconnectState(ev)
		return m, nil

	case store.ActionResultMsg:
		return m, m.handleActionResult(ev)

	case runtime.KeyMsg:
		return m, m.handleKey(ev)

	case runtime.PasteMsg:
		return m, m.handlePaste(ev)

	case runtime.PasteOverflowMsg:
		return m, m.handlePasteOverflow(ev)

	case resumeEventSubMsg:
		m.ops.pauseEventSub = false
		return m, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq())

	case runtime.MouseMsg:
		return m, m.handleMouse(ev)

	case pane.FocusActionMsg:
		return m, m.dispatchFocusAction(ev)

	case paneCmdMsg:
		return m, m.forwardToPaneUID(ev.paneUID, ev.inner)

	case files.OpenFileMsg:
		if ev.PaneUID != "" {
			return m, m.forwardToPaneUID(ev.PaneUID, ev)
		}
		return m, m.openFileInFilesPane(ev.Path, ev.Line)

	default:
		return m, m.forwardToFocusedPane(msg)
	}
}

func (m *WorkbenchModel) handleWorkspaceSnapshot(msg store.WorkspaceSnapshotMsg) runtime.Cmd {
	prevFocused := m.store.FocusedPaneUID
	prevWSID := m.store.FocusedWorkspaceID
	applied := m.store.ApplyWorkspaceSnapshotMsg(msg)
	if msg.Err != nil {
		return m.pushToast(kit.ToastError, "Sync", msg.Err.Error())
	}
	if !applied {
		return nil
	}
	if m.pendingFocusUID != "" {
		if m.store.FocusPane(m.pendingFocusUID) {
			m.pendingFocusUID = ""
		} else if p := m.findPaneByTarget(m.pendingFocusUID); p != nil {
			if m.store.FocusPane(p.UID) {
				m.pendingFocusUID = ""
			}
		}
	}
	if m.store.FocusedPaneUID != prevFocused {
		m.restoreThemePreview()
		m.clearTerminalProgressOnFocusChange()
	}
	m.reconcileLiveAgentOverlays(msg.Seq)
	m.pruneClosedPanes()
	wsChanged := false
	if ws := m.store.ActiveWorkspace(); ws != nil {
		m.recordRecentWorkspace(ws.ID)
		wsChanged = ws.ID != prevWSID || m.ops.gitStatusWSID != ws.ID
	}
	m.syncAttentionAndNotify()
	m.syncSplitTreeFromStore()
	if m.overlay == overlayWorkspaces {
		m.populateWorkspacePicker()
	}
	geoCmd := m.syncPaneGeometries(false)
	bcastCmd := m.broadcastToVisiblePanes(msg)
	openCmd := m.flushPendingOpenFile()
	diffCmd := m.flushPendingDiffAction()
	grpCmd := m.flushPendingGroupSelect()
	cfgCmd := m.flushPendingConfigSection()
	agCmd := m.flushPendingAgentAction()
	var gitStatusCmd, scriptsCmd runtime.Cmd
	if wsChanged {
		gitStatusCmd = m.loadActiveWorkspaceGitStatusCmd()
		scriptsCmd = m.loadOpsScriptsSilentCmd()
	}
	var initFileCmd runtime.Cmd
	if m.pendingInitialFile != "" && len(m.store.Snapshot.Workspaces) > 0 {
		target := m.pendingInitialFile
		m.pendingInitialFile = ""
		initFileCmd = m.openFileInFilesPane(target, 0)
	}
	return runtime.Batch(geoCmd, bcastCmd, openCmd, diffCmd, grpCmd, cfgCmd, agCmd, gitStatusCmd, scriptsCmd, initFileCmd)
}

func (m *WorkbenchModel) handleEventEnvelope(msg store.EventEnvelopeMsg) runtime.Cmd {
	needsRefresh := m.store.ApplyEvent(msg.Event)
	var cmds []runtime.Cmd
	if msg.Event.Type == "pane.bell" && msg.Event.PaneUID != "" {
		isFocused := msg.Event.PaneUID == m.store.FocusedPaneUID && m.windowFocused && !m.sidebarFocused && m.overlay == overlayNone
		title := "Dodo · Bell"
		body := "Terminal bell"
		if p := m.lookupPaneInfo(msg.Event.PaneUID); p != nil {
			lbl := displayPaneTitle(*p, m.panes[p.UID])
			title = "Dodo · " + lbl
			body = lbl + " rang terminal bell"
		}
		m.sendDesktopNotificationFor(notifyBell, "bell:"+msg.Event.PaneUID, title, body, isFocused, !isFocused)
	}
	if strings.HasPrefix(msg.Event.Type, "external_agent.") {
		m.handleExternalAgentEvent(msg.Event)
	}
	if strings.HasPrefix(msg.Event.Type, "git.") {
		if gcmd := m.loadActiveWorkspaceGitStatusCmd(); gcmd != nil {
			cmds = append(cmds, gcmd)
		}
	}
	if msg.Event.PaneUID != "" {
		if cmd := m.forwardToPaneUID(msg.Event.PaneUID, msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if msg.Event.PaneUID == "" ||
		strings.HasPrefix(msg.Event.Type, "inbox.") ||
		strings.HasPrefix(msg.Event.Type, "config.") ||
		strings.HasPrefix(msg.Event.Type, "group.") ||
		strings.HasPrefix(msg.Event.Type, "task.") {
		if cmd := m.handleGlobalDomainEvent(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if needsRefresh {
		cmds = append(cmds, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) handleTerminalFrame(msg store.TerminalFrameMsg) runtime.Cmd {
	var cmds []runtime.Cmd
	if msg.Frame.ClipboardOSC52 != "" {
		if cmd := m.copyText(msg.Frame.ClipboardOSC52); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if msg.Frame.NotifyBody != "" || msg.Frame.NotifyTitle != "" {
		title := msg.Frame.NotifyTitle
		if title == "" {
			title = "Terminal"
		}
		m.sendDesktopNotification("term:"+msg.PaneUID, title, msg.Frame.NotifyBody)
		if cmd := m.pushToast(kit.ToastInfo, title, msg.Frame.NotifyBody); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	m.forwardTerminalProgress(msg.PaneUID, msg.Frame.ProgressState, msg.Frame.ProgressValue)
	forwarded := msg
	forwarded.Frame.ClipboardOSC52 = ""
	// Keep NotifyTitle/NotifyBody on forwarded frame so terminal.Model updates
	// its unfocused notify badge (m.hasNotify), while suppressing duplicate
	// ctx.Notify toast emission inside forwardToPaneUIDNoNotify.
	if cmd := m.forwardToPaneUIDNoNotify(msg.PaneUID, forwarded); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) handleAgentStream(msg store.AgentStreamMsg) runtime.Cmd {
	stale := false
	if msg.PaneUID != "" {
		if msg.Event.ResyncRequired || msg.Event.Kind == "resync_required" {
			m.agentRevisions[msg.PaneUID] = 0
		} else {
			rev := msg.Event.Revision
			if msg.Event.Snapshot != nil && msg.Event.Snapshot.Revision > rev {
				rev = msg.Event.Snapshot.Revision
			}
			if rev > 0 && rev < m.agentRevisions[msg.PaneUID] {
				stale = true
			} else if rev > m.agentRevisions[msg.PaneUID] {
				m.agentRevisions[msg.PaneUID] = rev
			}
		}
	}
	if !stale {
		m.syncAgentStreamIntoStore(msg)
	}
	return m.forwardToPaneUID(msg.PaneUID, msg)
}

func (m *WorkbenchModel) handleActionResult(msg store.ActionResultMsg) runtime.Cmd {
	if msg.Err != nil {
		toastCmd := m.pushToast(kit.ToastError, msg.Action, msg.Err.Error())
		if msg.Action == "set_split_ratio" || msg.Action == "move_tab" {
			return runtime.Batch(toastCmd, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
		}
		return toastCmd
	}
	var cmds []runtime.Cmd
	if msg.Notice != "" && msg.Action != "set_split_ratio" && msg.Action != "focus_pane" && msg.Action != "resize_pane" {
		cmds = append(cmds, m.pushToast(kit.ToastSuccess, "", msg.Notice))
	}
	switch msg.Action {
	case "zoom_pane":
		if msg.Zoomed != nil {
			if *msg.Zoomed {
				if msg.PaneUID != "" {
					m.store.SetLocalZoom(msg.PaneUID)
				}
			} else {
				m.store.SetLocalZoom("")
				if !m.isMultiClient() {
					m.clearActiveTabServerZoom()
				}
			}
		}
	case "toggle_popup":
		if msg.Popup != nil {
			m.applyOptimisticPopup(msg.Popup)
			if msg.Popup.Visible && msg.PaneUID != "" {
				m.pendingFocusUID = msg.PaneUID
				m.store.FocusPane(msg.PaneUID)
				m.sidebarFocused = false
			}
			if geoCmd := m.syncPaneGeometries(false); geoCmd != nil {
				cmds = append(cmds, geoCmd)
			}
		}
	case "close_popup":
		m.applyOptimisticPopup(&appport.PopupResult{OK: true, Visible: false})
	case "split_pane":
		if m.store.EffectiveZoomPaneUID() != "" {
			m.store.SetLocalZoom("")
			m.clearActiveTabServerZoom()
		}
		if msg.PaneUID != "" {
			m.pendingFocusUID = msg.PaneUID
		}
	case "new_tab", "new_workspace":
		if msg.PaneUID != "" {
			m.pendingFocusUID = msg.PaneUID
		}
	}
	if actionRequiresRefresh(msg.Action) && !m.isDragActive() {
		cmds = append(cmds, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
	}
	return runtime.Batch(cmds...)
}

func actionRequiresRefresh(action string) bool {
	switch action {
	case "split_pane", "close_pane", "resize_pane", "set_split_ratio",
		"zoom_pane", "swap_pane", "apply_preset", "balance_layout",
		"hide_pane", "show_pane", "rename_pane", "respawn_pane",
		"new_workspace", "switch_workspace", "kill_workspace", "rename_workspace",
		"new_tab", "switch_tab", "close_tab", "rename_tab", "move_tab",
		"break_pane", "join_pane", "move_pane_root", "merge_tab",
		"toggle_popup", "close_popup", "toggle_sync_input":
		return true
	}
	return false
}

func (m *WorkbenchModel) applyOptimisticPopup(res *appport.PopupResult) {
	if res == nil {
		return
	}
	ws := m.store.ActiveWorkspace()
	if ws == nil {
		return
	}
	for i := range m.store.Snapshot.Workspaces {
		if m.store.Snapshot.Workspaces[i].ID == ws.ID {
			if !res.Visible {
				if m.store.Snapshot.Workspaces[i].Floating != nil {
					m.store.Snapshot.Workspaces[i].Floating.Visible = false
				}
			} else if res.Floating != nil {
				cp := *res.Floating
				cp.Visible = true
				m.store.Snapshot.Workspaces[i].Floating = &cp
			}
			break
		}
	}
}

func (m *WorkbenchModel) clearActiveTabServerZoom() {
	ws := m.store.ActiveWorkspace()
	tab := m.store.ActiveTab()
	if ws == nil {
		return
	}
	for i := range m.store.Snapshot.Workspaces {
		w := &m.store.Snapshot.Workspaces[i]
		if w.ID != ws.ID {
			continue
		}
		w.ZoomedPaneID = 0
		if tab != nil {
			for j := range w.Tabs {
				if w.Tabs[j].ID == tab.ID {
					w.Tabs[j].ZoomedPaneID = 0
					break
				}
			}
		}
		break
	}
}
