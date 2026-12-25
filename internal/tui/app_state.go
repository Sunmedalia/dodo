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
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
)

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
	agent AgentPanePort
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

// sidebarTabKey scopes sidebar tab expansion by (workspaceID, tabID) because
// tab IDs are monotonic per workspace rather than globally unique.
type sidebarTabKey struct {
	wsID  int
	tabID int
}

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
	focusedTermTab      TerminalTabPort
	focusedTermSess     any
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
	harnessDetectFn func(config.HarnessDetectOptions) []config.ExternalHarnessStatus
}

// modalState holds active modal overlay stack state.
type modalState struct {
	modal         *Modal
	modalStack    []*Modal
	formModal     *FormModal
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
