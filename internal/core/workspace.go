package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/core/muxrpc"
	"dodo/internal/core/ports"
	"dodo/internal/core/session"
	gitservice "dodo/internal/git"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// Pane is one leaf view inside a workspace tab's BSP layout.
type Pane struct {
	ID           int
	UID          string // opaque persistent pane UID, e.g. "pn_9f2a8c1b"
	Kind         PaneKind
	GroupID      string // optional active group ID for PaneGroup
	OwnerGroupID string // group ID that spawned this member pane (used for persistent Hide button)
	CustomTitle  string // optional user-assigned pane title (empty = auto)
	Agent        *AgentController
	Files        *FilesController
	tab          *WorkspaceTab

	// Terminal pane state (1..N tabs).
	Terms     []*TerminalTab
	ActiveTab int
	NextTabID int

	// Live external CLI agent telemetry reported via `dodo hook` / `dodo mux hook`.
	// Accessed concurrently by daemon RPC/PTY callbacks and the TUI render loop.
	externalAgent atomic.Pointer[ExternalAgentStatus]

	// Consecutive tool failure count for the current turn (guarded by WorkspaceManager.mu).
	toolFailureStreak int

	// Live foreground process / CLI agent detection from background PTY inspection.
	detectedAgent atomic.Pointer[DetectedTerminalAgent]

	// Cached last layout rect for mouse hits and mux capture/resize.
	Rect     Rect
	BodyRect Rect
}

// ExternalAgentStatus returns a thread-safe snapshot of the pane's external CLI
// agent telemetry (or nil when none is active).
func (p *Pane) ExternalAgentStatus() *ExternalAgentStatus {
	if p == nil {
		return nil
	}
	return p.externalAgent.Load()
}

// SetExternalAgent atomically replaces the pane's external CLI agent status.
// Callers must pass an immutable *ExternalAgentStatus (or nil to clear).
func (p *Pane) SetExternalAgent(st *ExternalAgentStatus) {
	if p == nil {
		return
	}
	p.externalAgent.Store(st)
}

// CompareAndSetExternalAgent atomically replaces the pane's external CLI agent
// status only if it still equals expected, preventing background polling from
// clobbering concurrent hook updates.
func (p *Pane) CompareAndSetExternalAgent(expected, next *ExternalAgentStatus) bool {
	if p == nil {
		return false
	}
	return p.externalAgent.CompareAndSwap(expected, next)
}

// DetectedAgentStatus returns a thread-safe snapshot of the pane's detected
// foreground CLI agent / command state (or nil when idle at shell prompt).
func (p *Pane) DetectedAgentStatus() *DetectedTerminalAgent {
	if p == nil {
		return nil
	}
	return p.detectedAgent.Load()
}

// SetDetectedAgent atomically replaces the pane's detected terminal agent state.
func (p *Pane) SetDetectedAgent(st *DetectedTerminalAgent) {
	if p == nil {
		return
	}
	p.detectedAgent.Store(st)
}

// WorkspaceTab owns one split layout and remembers its focus and zoom.
type WorkspaceTab struct {
	ID           int
	UID          string // opaque persistent tab UID, e.g. "tb_3d7e10a4"
	Title        string // user-assigned name; empty means auto
	Layout       *LayoutNode
	ActivePaneID int
	ZoomedPaneID int
	SyncInput    bool // broadcast terminal input across all visible terminal panes in this tab
	// Hidden panes keep their resources alive while out of the layout.
	Hidden []*HiddenPane
}

func (p *Pane) ActiveTerminal() *TerminalTab {
	if p == nil || len(p.Terms) == 0 {
		return nil
	}
	idx := p.ActiveTab
	if idx < 0 || idx >= len(p.Terms) {
		idx = 0
	}
	return p.Terms[idx]
}

// Workspace represents one isolated development workspace (either sharing the main
// repository root or running in its own Git Worktree & branch).
type Workspace struct {
	ID         int
	UID        string // opaque persistent workspace UID, e.g. "ws_a1b2c3d4"
	Title      string
	Root       string
	IsWorktree bool
	Branch     string
	BaseRef    string
	Panes      map[int]*Pane

	*WorkspaceTab // active tab
	tabs          []*WorkspaceTab
	nextTabID     int
	Floating      *FloatingPane

	// Thread-safe worktree copy/setup lifecycle telemetry.
	setupStatus atomic.Pointer[WorktreeSetupStatus]

	Review *ReviewController
	Files  *FilesController
}

// ScopeRef returns the canonical workspace handle (e.g. "w1").
func (ws *Workspace) ScopeRef() string {
	if ws == nil {
		return ""
	}
	return WorkspaceRef(ws.ID)
}

// ScopeRef returns the canonical tab handle within wsID (e.g. "w1:t2").
func (tab *WorkspaceTab) ScopeRef(wsID int) string {
	if tab == nil {
		return ""
	}
	return TabRef(wsID, tab.ID)
}

// ScopeRef returns the canonical pane handle within wsID (e.g. "w1:t2:p5").
func (p *Pane) ScopeRef(wsID int) string {
	if p == nil || p.tab == nil {
		return ""
	}
	return PaneRef(wsID, p.tab.ID, p.ID)
}

// SetupStatus returns a thread-safe snapshot of the workspace's worktree
// copy/setup lifecycle state, or nil if none has run.
func (ws *Workspace) SetupStatus() *WorktreeSetupStatus {
	if ws == nil {
		return nil
	}
	return ws.setupStatus.Load()
}

// SetSetupStatus atomically updates the workspace's worktree setup status.
func (ws *Workspace) SetSetupStatus(st *WorktreeSetupStatus) {
	if ws == nil {
		return
	}
	ws.setupStatus.Store(st)
}

func (ws *Workspace) DisplayTitle() string {
	if ws == nil {
		return "main"
	}
	if t := strings.TrimSpace(ws.Title); t != "" {
		return t
	}
	if ws.IsWorktree && strings.TrimSpace(ws.Branch) != "" {
		return strings.TrimPrefix(ws.Branch, "dodo/")
	}
	base := filepath.Base(strings.TrimSpace(ws.Root))
	if base != "" && base != "." && base != "/" {
		return base
	}
	return fmt.Sprintf("ws-%d", ws.ID)
}

func (ws *Workspace) ActivePane() *Pane {
	if ws == nil {
		return nil
	}
	if p := ws.Panes[ws.ActivePaneID]; p != nil {
		return p
	}
	for _, id := range ws.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil {
			ws.ActivePaneID = id
			return p
		}
	}
	return nil
}

func (ws *Workspace) FindPaneByKind(kind PaneKind) *Pane {
	if ws == nil {
		return nil
	}
	for _, id := range ws.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil && p.Kind == kind {
			return p
		}
	}
	return nil
}

// FindPaneByKindAny searches active tab visible panes, then active tab hidden
// panes, then all other tabs (visible then hidden) in this workspace.
func (ws *Workspace) FindPaneByKindAny(kind PaneKind) *Pane {
	if ws == nil {
		return nil
	}
	if p := ws.FindPaneByKind(kind); p != nil {
		return p
	}
	if ws.WorkspaceTab != nil {
		if idx := ws.WorkspaceTab.hiddenIndexByKind(kind); idx >= 0 {
			if p := ws.Panes[ws.WorkspaceTab.Hidden[idx].PaneID]; p != nil {
				return p
			}
		}
	}
	for _, tab := range ws.tabs {
		if tab == ws.WorkspaceTab {
			continue
		}
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return p
			}
		}
	}
	return nil
}

func (ws *Workspace) PrimaryAgent() *AgentController {
	if p := ws.FindPaneByKind(PaneAgent); p != nil {
		return p.Agent
	}
	return nil
}

// WorkspaceStatus summarizes live activity for the left Workspace Rail.
type WorkspaceStatus struct {
	WorkspaceID  int
	Title        string
	Branch       string
	IsWorktree   bool
	Active       bool
	RunningCount int
	PermCount    int
	ReviewFiles  int
	PaneCount    int
	TabCount     int
	HasError     bool
	Tabs         []WorkspaceTabStatus
}

// GlobalStats aggregates live telemetry for the TopBar and daemon StateSnapshot.
type GlobalStats struct {
	Workspaces         int
	TotalPanes         int
	RunningAgents      int
	ActiveAgents       int
	Terminals          int
	PendingPermissions int
	PendingReviews     int
	UnreadInbox        int
}

// WorkbenchObserver aggregates optional callbacks emitted by WorkspaceManager.
// Embed NopWorkbenchObserver to override only the events you care about.
type WorkbenchObserver interface {
	OnChange()
	OnTermOutput()
	OnClipboard(text string)
	OnTermNotify(title, body string)
	OnTermProgress(p terminal.ProgressInfo)
	OnLastPaneExited()
}

// NopWorkbenchObserver provides default no-op implementations of WorkbenchObserver.
type NopWorkbenchObserver struct{}

func (NopWorkbenchObserver) OnChange()                            {}
func (NopWorkbenchObserver) OnTermOutput()                        {}
func (NopWorkbenchObserver) OnClipboard(string)                   {}
func (NopWorkbenchObserver) OnTermNotify(string, string)          {}
func (NopWorkbenchObserver) OnTermProgress(terminal.ProgressInfo) {}
func (NopWorkbenchObserver) OnLastPaneExited()                    {}

// TerminalStarter creates integrated PTY sessions for workbench terminal panes.
type TerminalStarter interface {
	StartTerminalWithOptions(ctx context.Context, opts terminal.StartOptions) (*terminal.Session, error)
}

// ManagerOptions configures a WorkspaceManager.
type ManagerOptions struct {
	Root                  string
	Config                config.Config
	Backend               workspace.Backend
	TerminalStarter       TerminalStarter         // optional PTY session starter (defaults to backend.(TerminalStarter) or terminal.StartWithOptions)
	AgentBackend          AgentBackend            // pluggable default native agent backend
	ExternalAgentBackends map[string]AgentBackend // optional external CLI adapters keyed by agent ID (claude, codex, gemini, ...)
	Version               string
	BuildID               string
	DaemonID              string
	DaemonSock            string
	InboxPath             string // optional override for shared inbox JSONL persistence
	SessionRepo           session.Repository
	Clock                 ports.Clock
	CommandRunner         ports.CommandRunner
	ProcessInspector      ports.ProcessInspector
	Observer              WorkbenchObserver
	OnChange              func()
	OnClipboard           func(string)
	OnTermOutput          func() // optional lightweight terminal repaint hook (does not rewrite daemon metadata)
	OnTermClipboard       func(text string)
	OnTermNotify          func(title, body string)
	OnTermProgress        func(p terminal.ProgressInfo)
	SkipTermPTY           bool // for lightweight unit tests that don't spawn a shell
}

// termDrainState groups PTY output drain channels and inspector goroutine state.
type termDrainState struct {
	uiAttached      atomic.Bool
	drainOnce       sync.Once
	drainStopOnce   sync.Once
	drainStarted    atomic.Bool
	drainClosed     atomic.Bool
	drainCh         chan struct{}
	drainStop       chan struct{}
	drainDone       chan struct{}
	dirtyDrainMu    sync.Mutex
	dirtyDrainTabs  map[*TerminalTab]struct{}
	dirtyDrainScan  atomic.Bool
	termDrainOnce   sync.Once
	termDrainCh     chan struct{}
	termDrainStop   chan struct{}
	termDrainDone   chan struct{}
	termInspectStop chan struct{}
	termInspectDone chan struct{}
}

// termEventState groups bounded high/low-priority terminal event queues.
type termEventState struct {
	termEventOnce         sync.Once
	termEventStopOnce     sync.Once
	termEventStarted      atomic.Bool
	termEventClosed       atomic.Bool
	termHighEventCh       chan func()
	termEventCh           chan func()
	termHighEventsDropped atomic.Uint64
	termLowEventsDropped  atomic.Uint64
	termEventStop         chan struct{}
	termEventDone         chan struct{}
}

// bgLifecycle tracks background workspace goroutines for clean shutdown.
type bgLifecycle struct {
	bgMu     sync.Mutex
	bgClosed bool
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
}

// callbackHub holds synchronized UI callback registrations.
type callbackHub struct {
	cbMu              sync.RWMutex
	onClipboard       func(string)
	onTermDataReady   func(*TerminalTab)
	onLastPaneExited  func()
	onSessionRestored func()
	onSessionPaused   func()
}

// WorkspaceManager is the single source of truth for all workspaces, panes,
// agents, terminals, diff reviews, and file previews.
type WorkspaceManager struct {
	orch            orchestrationState
	groups          groupState
	mu              sync.RWMutex
	root            string
	cfg             config.Config
	backend         workspace.Backend
	termStarter     TerminalStarter
	agentBackend    AgentBackend
	externalAgents  map[string]AgentBackend
	clock           ports.Clock
	cmdRunner       ports.CommandRunner
	procInspector   ports.ProcessInspector
	version         string
	buildID         string
	daemonID        string
	daemonSock      string
	onChange        func()
	onTermOutput    func()
	onTermClipboard func(string)
	onTermNotify    func(title, body string)
	onTermProgress  func(terminal.ProgressInfo)
	skipTermPTY     bool

	termDrainState
	termEventState

	workspaces     []*Workspace
	visibleViews   []TabViewRef
	switching      map[string]bool // checkout roots with a branch switch running
	activeWSID     int
	lastPaneID     int
	nextWSID       int
	nextPaneID     int
	events         *events.Bus
	rpcRouterOnce  sync.Once
	rpcRouter      *muxrpc.Router
	inbox          *inbox.Store
	inboxSvc       *InboxService
	sessionSvc     *SessionService
	injectCooldown time.Duration // defaults to inbox.DefaultInjectCooldown when <= 0

	agentCmdPIDMu sync.Mutex
	agentCmdPIDs  map[int]string

	bgLifecycle
	callbackHub

	closed               atomic.Bool
	structuralRev        atomic.Uint64
	eventSeqGapCount     atomic.Uint64
	eventDaemonChangeCnt atomic.Uint64
	psCache              psCacheState
	customTermTheme      bool
	customTermColors     TerminalThemeColors
}

func NewWorkspaceManager(opts ManagerOptions) *WorkspaceManager {
	root := opts.Root
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	cfg := opts.Config
	if cfg.Shell == "" {
		cfg = config.Default()
	}
	backend := opts.Backend
	if backend == nil {
		backend = workspace.NewLocalBackendWithResolver(toolpath.NewResolver(cfg.ToolResolverConfig(opts.SkipTermPTY)))
	}
	sessRepo := opts.SessionRepo
	if sessRepo == nil {
		sessRepo = session.FileRepository{}
	}
	clk := opts.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	cmdRunner := opts.CommandRunner
	if cmdRunner == nil {
		cmdRunner = ports.ExecCommandRunner{}
	}
	procInspector := opts.ProcessInspector
	if procInspector == nil {
		procInspector = ports.OSProcessInspector{}
	}
	onChange := opts.OnChange
	onClipboard := opts.OnClipboard
	onTermOutput := opts.OnTermOutput
	onTermNotify := opts.OnTermNotify
	onTermProgress := opts.OnTermProgress
	var onLastPaneExited func()
	if opts.Observer != nil {
		obs := opts.Observer
		if onChange == nil {
			onChange = obs.OnChange
		}
		if onClipboard == nil {
			onClipboard = obs.OnClipboard
		}
		if onTermOutput == nil {
			onTermOutput = obs.OnTermOutput
		}
		if onTermNotify == nil {
			onTermNotify = obs.OnTermNotify
		}
		if onTermProgress == nil {
			onTermProgress = obs.OnTermProgress
		}
		onLastPaneExited = obs.OnLastPaneExited
	}
	inboxPath := strings.TrimSpace(opts.InboxPath)
	if inboxPath == "" && !opts.SkipTermPTY {
		cfgDir := ""
		if cfg.FilePath != "" {
			cfgDir = filepath.Dir(cfg.FilePath)
		}
		inboxPath = inbox.DefaultPath(cfgDir, root)
	}
	inboxStore, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		inboxStore, _ = inbox.Open("", inbox.DefaultMaxMessages)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	m := &WorkspaceManager{
		root:            root,
		cfg:             cfg,
		backend:         backend,
		termStarter:     opts.TerminalStarter,
		agentBackend:    opts.AgentBackend,
		externalAgents:  cloneAgentBackendMap(opts.ExternalAgentBackends),
		clock:           clk,
		cmdRunner:       cmdRunner,
		procInspector:   procInspector,
		version:         strings.TrimSpace(opts.Version),
		buildID:         strings.TrimSpace(opts.BuildID),
		daemonID:        opts.DaemonID,
		daemonSock:      opts.DaemonSock,
		onChange:        onChange,
		onTermOutput:    onTermOutput,
		onTermClipboard: opts.OnTermClipboard,
		onTermNotify:    onTermNotify,
		onTermProgress:  onTermProgress,
		skipTermPTY:     opts.SkipTermPTY,
		callbackHub: callbackHub{
			onClipboard:      onClipboard,
			onLastPaneExited: onLastPaneExited,
		},
		termDrainState: termDrainState{
			drainCh:         make(chan struct{}, 1),
			drainStop:       make(chan struct{}),
			drainDone:       make(chan struct{}),
			dirtyDrainTabs:  make(map[*TerminalTab]struct{}),
			termDrainCh:     make(chan struct{}, 1),
			termDrainStop:   make(chan struct{}),
			termDrainDone:   make(chan struct{}),
			termInspectStop: make(chan struct{}),
			termInspectDone: make(chan struct{}),
		},
		termEventState: termEventState{
			termHighEventCh: make(chan func(), 256),
			termEventCh:     make(chan func(), 256),
			termEventStop:   make(chan struct{}),
			termEventDone:   make(chan struct{}),
		},
		nextWSID:   1,
		nextPaneID: 1,
		events:     events.NewBus(events.WithClock(clk.Now)),
		inbox:      inboxStore,
		bgLifecycle: bgLifecycle{
			bgCtx:    bgCtx,
			bgCancel: bgCancel,
		},
	}
	m.structuralRev.Store(1)
	m.sessionSvc = NewSessionService(SessionServiceOptions{
		Workbench: managerSessionWorkbench{m: m},
		Repo:      sessRepo,
		Clock:     clk,
	})
	m.inboxSvc = NewInboxService(InboxServiceOptions{
		Store:         inboxStore,
		Locator:       managerInboxLocator{m: m},
		Orchestration: managerInboxOrch{m: m},
		Publisher:     managerInboxPublisher{m: m},
		OnChange:      m.emitChange,
	})
	// Initialize workspace #1 on main repo root with a primary Agent pane.
	// The local workbench only needs the branch label here. A full status
	// walks untracked files and can block first paint in a large checkout.
	branch, _ := gitservice.ReadHeadBranch(root)
	if opts.Backend != nil {
		if st, err := backend.GitReadStatus(context.Background(), root); err == nil && st.Branch != "" {
			branch = st.Branch
		}
	}
	ws, _ := m.newWorkspaceLocked("main", root, false, branch, "", PaneAgent)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	if !opts.SkipTermPTY {
		m.startTerminalInspector()
	} else {
		close(m.termInspectDone)
	}
	return m
}

// StructuralRevision increments on structural workbench/agent state changes
// (tabs, workspaces, turns, permissions, tool completion), but NOT on high-
// frequency streaming token deltas.
func (m *WorkspaceManager) StructuralRevision() uint64 {
	if m == nil {
		return 0
	}
	return m.structuralRev.Load()
}

func (m *WorkspaceManager) emitChange() {
	m.structuralRev.Add(1)
	m.nudgeBackgroundDrainIfStarted()
	if m.onChange != nil {
		m.onChange()
	}
}

// emitStreamPaint requests a lightweight UI redraw for streaming agent deltas
// without bumping StructuralRevision (avoiding per-token session autosave or
// daemon GlobalStats churn).
func (m *WorkspaceManager) emitStreamPaint() {
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *WorkspaceManager) spawnBG(fn func(context.Context)) {
	if fn == nil {
		return
	}
	m.bgMu.Lock()
	if m.bgClosed {
		m.bgMu.Unlock()
		return
	}
	ctx := m.bgCtx
	m.bgWG.Add(1)
	m.bgMu.Unlock()
	go func() {
		defer m.bgWG.Done()
		fn(ctx)
	}()
}

// SetClipboardHandler registers a callback invoked when a child PTY emits an
// OSC 52 clipboard write. Callbacks must not acquire m.mu or TerminalTab.VTMu.
func (m *WorkspaceManager) SetClipboardHandler(fn func(string)) {
	m.cbMu.Lock()
	m.onClipboard = fn
	m.cbMu.Unlock()
}

func (m *WorkspaceManager) emitClipboard(text string) {
	if text == "" {
		return
	}
	m.cbMu.RLock()
	fn := m.onClipboard
	m.cbMu.RUnlock()
	if fn != nil {
		fn(text)
	}
}

// SetLastPaneExitedHandler registers a callback invoked when the sole remaining
// terminal pane in the workbench exits cleanly, allowing an interactive TUI
// host to quit instead of leaving an exited shell frame behind. Callbacks must
// not acquire m.mu or TerminalTab.VTMu.
func (m *WorkspaceManager) SetLastPaneExitedHandler(fn func()) {
	m.cbMu.Lock()
	m.onLastPaneExited = fn
	m.cbMu.Unlock()
}

func (m *WorkspaceManager) emitLastPaneExited() bool {
	if m.closed.Load() {
		return false
	}
	m.cbMu.RLock()
	fn := m.onLastPaneExited
	m.cbMu.RUnlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

// SetTerminalDataReadyHandler installs an external event-loop wake callback
// (used by tui.App) so coalesced terminal PTY output is drained cooperatively
// via DrainAllTerminals on the UI loop. Passing nil restores the built-in
// headless background drainer.
func (m *WorkspaceManager) SetTerminalDataReadyHandler(fn func()) {
	if fn == nil {
		m.SetReadyTabHandler(nil)
		return
	}
	m.SetReadyTabHandler(func(*TerminalTab) { fn() })
}

// SetReadyTabHandler identifies the producer so the UI need not scan all
// workspaces on every PTY write. A nil tab requests a catch-up scan.
func (m *WorkspaceManager) SetReadyTabHandler(fn func(*TerminalTab)) {
	m.cbMu.Lock()
	m.onTermDataReady = fn
	m.cbMu.Unlock()
	if !m.hasPendingTerminalOutput() {
		return
	}
	if fn != nil {
		fn(nil)
		return
	}
	if !m.closed.Load() {
		m.ensureHeadlessDrainer()
		select {
		case m.termDrainCh <- struct{}{}:
		default:
		}
	}
}
