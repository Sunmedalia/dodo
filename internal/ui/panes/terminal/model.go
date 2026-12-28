package terminal

import (
	"fmt"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

var _ pane.Model = (*Model)(nil)

type viewMode uint8

const (
	modeLive viewMode = iota
	modeCopy
	modeSearch
	modeHint
)

type clickActionKind uint8

const (
	clickTabSelect clickActionKind = iota + 1
	clickTabNew
	clickTabClose
	clickRestart
	clickJumpBottom
	clickHidePane
)

type clickTarget struct {
	rect  layout.Rect
	kind  clickActionKind
	index int
}

type termResizeDoneMsg struct {
	cols int
	rows int
	err  error
}

type termScrollbackPageMsg struct {
	page appport.TerminalScrollbackPage
	err  error
}

type termTabsLoadedMsg struct {
	tabs []appport.TerminalTabInfo
	err  error
}

type termActionDoneMsg struct {
	action      string
	refreshTabs bool
	err         error
}

type termFocusDoneMsg struct {
	focused bool
	err     error
}

type termIOErrMsg struct {
	action string
	err    error
}

// Model implements pane.Model for a 60fps interactive terminal emulator backed
// strictly by appport.TerminalIOPort and appport.TerminalStreamPort.
type Model struct {
	paneUID     string
	workspaceID int
	termIO      appport.TerminalIOPort
	stream      appport.TerminalStreamPort

	// Styled 60fps dirty-row viewport + on-demand scrollback cache.
	buf *rowBuffer

	// Live terminal metadata from TerminalFrame & PaneInfo.
	feedSeq       uint64
	cursorX       int
	cursorY       int
	modes         appport.TerminalModes
	frameTitle    string
	paneTitle     string
	foreground    string
	exited        bool
	exitCode      int
	exitErr       string
	progressState uint8
	progressValue int
	externalAgent string
	externalState string
	externalTool  string
	pendingPerms  int
	hasNotify     bool
	ackedAlerts   map[int]bool
	wsRoot        string

	// Multi-tab sub-bar state.
	tabs             []appport.TerminalTabInfo
	activeTabIdx     int
	activeTabID      int
	switchingToTabID int
	tabsQueried      bool

	// Geometry & coalesced resize RPC state.
	paneW          int
	paneH          int
	lastSentCols   int
	lastSentRows   int
	lastFailedCols int
	lastFailedRows int
	resizeInFlight bool
	inFlightCols   int
	inFlightRows   int
	pendingCols    int
	pendingRows    int

	// Focus tracking for DEC ?1004 focus events and FIFO terminal input queue.
	windowFocused  bool
	focusSentValid bool
	lastSentFocus  bool
	input          termInputQueue

	// Scrollback & local mouse selection state.
	scrollOffset        int
	scrollFetchInFlight bool
	scrollFetchWanted   bool
	lastMouseBtns       tcell.ButtonMask
	lastMouseX          int
	lastMouseY          int
	forwardedMouseHeld  bool
	dragActive          bool
	dragMoved           bool
	dragMode            selMode
	dragAnchorRow       int
	dragAnchorCol       int
	dragCurRow          int
	dragCurCol          int
	lastClickAt         time.Time
	lastClickX          int
	lastClickY          int
	clickCount          int
	searchFetchNextOff  int
	searchFetchEnd      int

	// Rendered layout rects for self-contained hit testing on MouseMsg.
	bodyRect     layout.Rect
	clickTargets []clickTarget

	// Vi-style Copy Mode, regex search, and Quick Hints state.
	mode           viewMode
	copyRow        int
	copyCol        int
	copySel        selMode
	copyAnchorRow  int
	copyAnchorCol  int
	pendingG       bool
	searchQuery    string
	searchBackward bool
	searchRegexErr string
	searchMatches  []searchMatch
	searchMatchIdx int
	hints          []quickHint
	hintInput      string
}

// New constructs a 60fps interactive terminal pane backed strictly by narrow
// appport interfaces.
func New(paneUID string, workspaceID int, termIO appport.TerminalIOPort, stream appport.TerminalStreamPort) *Model {
	return &Model{
		paneUID:        paneUID,
		workspaceID:    workspaceID,
		termIO:         termIO,
		stream:         stream,
		buf:            newRowBuffer(),
		windowFocused:  true,
		searchMatchIdx: -1,
	}
}

// Kind implements pane.Model.
func (m *Model) Kind() string { return "terminal" }

// PaneUID implements pane.Model.
func (m *Model) PaneUID() string { return m.paneUID }

// Title implements pane.Model.
func (m *Model) Title() string {
	cwd := ""
	if m.buf != nil {
		cwd = m.buf.cwd
	}
	base := cleanTermDisplayTitle(m.frameTitle, cwd)
	if base == "" && m.activeTabIdx >= 0 && m.activeTabIdx < len(m.tabs) {
		base = cleanTermDisplayTitle(m.tabs[m.activeTabIdx].Title, cwd)
	}
	if base == "" {
		base = cleanTermDisplayTitle(m.paneTitle, cwd)
	}
	if base == "" {
		base = cleanProcessTitle(m.foreground)
	}
	if base == "" {
		base = "Term"
	}
	if len(m.tabs) > 1 {
		idx := m.activeTabIdx
		if idx < 0 || idx >= len(m.tabs) {
			idx = 0
		}
		return fmt.Sprintf("%s (%d/%d)", base, idx+1, len(m.tabs))
	}
	return base
}

// Badge implements pane.Model, surfacing mode badges ([COPY], [HINTS]), exit
// status, scrollback depth, and compact OSC 9;4 progress indicators in the pane header.
func (m *Model) Badge() string {
	switch m.mode {
	case modeCopy:
		switch m.copySel {
		case selChar:
			return "[COPY VISUAL]"
		case selLine:
			return "[COPY V-LINE]"
		case selBlock:
			return "[COPY V-BLOCK]"
		default:
			return "[COPY]"
		}
	case modeSearch:
		return "[COPY SEARCH]"
	case modeHint:
		return "[HINTS]"
	}
	if m.exited {
		if m.exitErr != "" {
			return "[ERROR]"
		}
		return fmt.Sprintf("[EXITED %d]", m.exitCode)
	}
	prog := formatProgressBadge(m.progressState, m.progressValue)
	if m.hasNotify && len(m.tabs) <= 1 {
		if prog != "" {
			prog += " [notify]"
		} else {
			prog = "notify"
		}
	}
	if m.scrollOffset > 0 {
		if prog != "" {
			return fmt.Sprintf("%s [-%d]", prog, m.scrollOffset)
		}
		return fmt.Sprintf("[SCROLL -%d]", m.scrollOffset)
	}
	return prog
}

// AcceptsRawKeys implements pane.Model. Returns true in live interactive mode
// as well as Copy/Search/Hints modes so Vi keys, search input, and hint tags
// are never stolen by shell shortcuts; returns false when exited in live mode.
func (m *Model) AcceptsRawKeys() bool {
	if m.mode != modeLive {
		return true
	}
	return !m.exited
}

// FooterHints implements pane.Model.
func (m *Model) FooterHints() []pane.Hint {
	switch m.mode {
	case modeCopy:
		return []pane.Hint{
			{Key: "hjkl", Label: "Move"},
			{Key: "v/V", Label: "Select"},
			{Key: "y", Label: "Yank"},
			{Key: "/", Label: "Search"},
			{Key: "n/N", Label: "Match"},
			{Key: "Esc", Label: "Exit"},
		}
	case modeSearch:
		return []pane.Hint{
			{Key: "Enter", Label: "Jump"},
			{Key: "Esc", Label: "Back"},
		}
	case modeHint:
		return []pane.Hint{
			{Key: "a-z", Label: "Select"},
			{Key: "Esc", Label: "Cancel"},
		}
	}
	if m.exited {
		return []pane.Hint{
			{Key: "Enter/r", Label: "Restart"},
			{Key: "Esc/q", Label: "Close"},
			{Key: "^B [", Label: "Copy"},
		}
	}
	return []pane.Hint{
		{Key: "^B [", Label: "Copy"},
		{Key: "^B y", Label: "Hints"},
		{Key: "^B T", Label: "Term Tab"},
	}
}

// SyncPaneInfo synchronizes pane metadata and terminal sub-tabs from a
// WorkspaceSnapshot PaneInfo record.
func (m *Model) SyncPaneInfo(info appport.PaneInfo) {
	if info.UID != "" && info.UID != m.paneUID {
		return
	}
	if info.Title != "" {
		m.paneTitle = info.Title
	}
	if info.Foreground != "" {
		m.foreground = info.Foreground
	}
	if info.CWD != "" {
		m.buf.cwd = info.CWD
	}
	m.externalAgent = info.ExternalAgent
	m.externalState = info.ExternalState
	m.externalTool = info.ExternalTool
	m.pendingPerms = info.PendingPermissions
	if info.Exited && !m.buf.hasLiveData {
		m.exited = true
		m.exitCode = info.ExitCode
		m.exitErr = info.ExitErr
	}
	if len(info.TermTabs) > 0 {
		m.setTabs(info.TermTabs, info.ActiveTermTab)
		for _, t := range info.TermTabs {
			if !t.UnreadAlert && m.ackedAlerts != nil {
				delete(m.ackedAlerts, t.ID)
			}
		}
		if len(info.TermTabs) == 1 {
			t := info.TermTabs[0]
			if t.UnreadAlert && !m.ackedAlerts[t.ID] {
				m.hasNotify = true
			} else if !t.UnreadAlert {
				m.hasNotify = false
			}
		}
	}
}

func (m *Model) setTabs(tabs []appport.TerminalTabInfo, fallbackActive int) {
	cp := make([]appport.TerminalTabInfo, len(tabs))
	copy(cp, tabs)
	m.tabs = cp
	active := -1
	for i, t := range cp {
		if t.Active {
			active = i
			m.activeTabID = t.ID
			break
		}
	}
	if active < 0 {
		if fallbackActive >= 0 && fallbackActive < len(cp) {
			active = fallbackActive
		} else {
			active = 0
		}
		if len(cp) > 0 {
			m.activeTabID = cp[active].ID
		}
	}
	m.activeTabIdx = active
}

// Update implements pane.Model, processing 60fps TerminalFrames, input, mouse,
// paste, focus actions, scrollback pages, tab updates, and resize/focus sync.
func (m *Model) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	if ctx.Title != "" && m.paneTitle == "" {
		m.paneTitle = ctx.Title
	}
	if ctx.Width > 0 && ctx.Height > 0 {
		m.paneW = ctx.Width
		m.paneH = ctx.Height
	}
	if ctx.Focused && m.windowFocused {
		m.ackActiveAlert()
	}

	var cmds []runtime.Cmd
	addCmd := func(c runtime.Cmd) {
		if c != nil {
			cmds = append(cmds, c)
		}
	}

	switch ev := msg.(type) {
	case store.TerminalFrameMsg:
		addCmd(m.handleTerminalFrame(ev, ctx))

	case store.WorkspaceSnapshotMsg:
		if ev.Err == nil {
			for _, ws := range ev.Snapshot.Workspaces {
				if ws.ID == m.workspaceID && ws.Root != "" {
					m.wsRoot = ws.Root
					break
				}
			}
			for _, p := range ev.Snapshot.Panes {
				if p.UID == m.paneUID {
					m.SyncPaneInfo(p)
					break
				}
			}
		}

	case appport.PaneInfo:
		m.SyncPaneInfo(ev)

	case *appport.PaneInfo:
		if ev != nil {
			m.SyncPaneInfo(*ev)
		}

	case runtime.ResizeMsg:
		if ev.Width > 0 && ev.Height > 0 && (ctx.Width <= 0 || ctx.Height <= 0) {
			m.paneW = ev.Width
			m.paneH = ev.Height
		}

	case runtime.FocusMsg:
		m.windowFocused = ev.Focused

	case runtime.KeyMsg:
		addCmd(m.handleKey(ev.EventKey, ctx))

	case runtime.PasteMsg:
		addCmd(m.handlePaste(ev.Text, ctx))

	case runtime.MouseMsg:
		addCmd(m.handleMouse(ev.EventMouse, ctx))

	case pane.FocusActionMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			addCmd(m.handleFocusAction(ev.Action, ctx))
		}

	case termResizeDoneMsg:
		m.resizeInFlight = false
		if ev.err == nil {
			m.lastSentCols = ev.cols
			m.lastSentRows = ev.rows
			m.lastFailedCols = 0
			m.lastFailedRows = 0
		} else {
			m.lastFailedCols = ev.cols
			m.lastFailedRows = ev.rows
		}
		if m.pendingCols > 0 && m.pendingRows > 0 &&
			(m.pendingCols != m.lastSentCols || m.pendingRows != m.lastSentRows) &&
			(m.pendingCols != m.lastFailedCols || m.pendingRows != m.lastFailedRows) {
			cols, rows := m.pendingCols, m.pendingRows
			m.pendingCols, m.pendingRows = 0, 0
			addCmd(m.dispatchResizeCmd(cols, rows))
		}

	case termScrollbackPageMsg:
		m.scrollFetchInFlight = false
		if ev.err == nil {
			m.buf.applyScrollbackPage(ev.page, ctx.Theme)
			if m.scrollOffset > m.buf.sbLen {
				m.scrollOffset = m.buf.sbLen
			}
			if m.mode == modeCopy || m.mode == modeSearch {
				m.clampCopyCursor()
				if m.searchQuery != "" {
					m.recomputeSearchMatches(len(m.searchMatches) == 0)
				}
				addCmd(m.continueScrollbackSearchFetch())
			}
			if m.scrollFetchWanted {
				m.scrollFetchWanted = false
				addCmd(m.maybeFetchScrollbackCmd())
			}
		} else {
			m.scrollFetchWanted = false
		}

	case termTabsLoadedMsg:
		if ev.err == nil && len(ev.tabs) > 0 {
			m.setTabs(ev.tabs, m.activeTabIdx)
		}

	case termActionDoneMsg:
		if ev.action == "switch_term_tab" {
			m.switchingToTabID = 0
		}
		if ev.err != nil {
			// Never send queued keystrokes to the previous tab after a failed switch.
			m.input.clearPending()
			m.switchingToTabID = 0
			addCmd(m.listTabsCmd())
			if ev.action == "restart_term_tab" {
				m.exited = true
			}
			if ctx.Notify != nil {
				ctx.Notify("error", ev.err.Error())
			}
		} else if ev.refreshTabs {
			addCmd(m.listTabsCmd())
		}

		addCmd(m.advanceInputQueue())

	case termInputDoneMsg:
		addCmd(m.handleInputDone(ev, ctx))

	case termIOErrMsg:
		if ev.err != nil && ctx.Notify != nil {
			ctx.Notify("error", ev.err.Error())
		}

	case termFocusDoneMsg:
		// Best-effort DEC ?1004 notification; no UI state change required.
	}

	// Keep PTY geometry and DEC ?1004 focus state synchronized with latest ctx.
	addCmd(m.syncResizeCmd(ctx))
	addCmd(m.syncFocusCmd(ctx))

	return runtime.Batch(cmds...)
}

func (m *Model) handleTerminalFrame(msg store.TerminalFrameMsg, ctx pane.Context) runtime.Cmd {
	uid := msg.PaneUID
	if uid == "" {
		uid = msg.Frame.PaneUID
	}
	if uid != "" && uid != m.paneUID {
		return nil
	}

	frame := msg.Frame
	var resyncCmds []runtime.Cmd
	if frame.ResyncRequired {
		// Preserve current terminal modes, cursor, and live rows; mark scrollback
		// stale, allow a previously failed resize to retry, and request a fresh sync.
		m.buf.sbStale = true
		m.forwardedMouseHeld = false
		m.lastFailedCols = 0
		m.lastFailedRows = 0
		if m.scrollOffset > 0 || m.mode == modeCopy || m.mode == modeSearch {
			resyncCmds = append(resyncCmds, m.maybeFetchScrollbackCmd())
		}
		if m.stream != nil {
			resyncCmds = append(resyncCmds, m.listTabsCmd())
		}
		if !frame.Full {
			return runtime.Batch(resyncCmds...)
		}
	}

	// Suppress stale in-flight frames from the previous sub-tab while switching.
	if m.switchingToTabID != 0 {
		if frame.TabID != 0 && frame.TabID != m.switchingToTabID {
			return nil
		}
		if frame.TabID == m.switchingToTabID {
			m.switchingToTabID = 0
		}
	}

	// Enforce monotonic FeedSeq for non-full incremental frames on the same tab.
	if !frame.Full && frame.FeedSeq > 0 && m.feedSeq > 0 && frame.FeedSeq < m.feedSeq &&
		(frame.TabID == 0 || m.activeTabID == 0 || frame.TabID == m.activeTabID) {
		return nil
	}

	prevTabID := m.activeTabID
	prevAlt := m.modes.AltScreen

	sbChanged := m.buf.applyFrame(frame, ctx.Theme)
	if frame.FeedSeq > 0 || frame.Full {
		m.feedSeq = frame.FeedSeq
	}
	m.cursorX = frame.CursorX
	m.cursorY = frame.CursorY
	m.modes = frame.Modes
	m.exited = frame.Exited
	if frame.Exited {
		m.input.discardExitedInput()
	}
	m.exitCode = frame.ExitCode
	m.exitErr = extractFrameErrorNotice(frame)
	if !frame.Exited {
		m.exitErr = ""
	}
	if m.modes.MouseMode == 0 || m.exited || (frame.TabID != 0 && prevTabID != 0 && frame.TabID != prevTabID) {
		m.forwardedMouseHeld = false
	}
	if frame.Title != "" {
		m.frameTitle = frame.Title
	}
	m.progressState = frame.ProgressState
	m.progressValue = clampInt(frame.ProgressValue, 0, 100)

	if frame.Modes.AltScreen != prevAlt || (frame.TabID != 0 && prevTabID != 0 && frame.TabID != prevTabID) {
		m.buf.clearScrollback()
		m.scrollOffset = 0
		m.dragActive = false
	}
	if frame.Modes.AltScreen {
		m.scrollOffset = 0
	} else if m.scrollOffset > m.buf.sbLen {
		m.scrollOffset = m.buf.sbLen
	}

	// Sideband signals: OSC 52 clipboard and OSC 9/99/777 notifications.
	if frame.ClipboardOSC52 != "" && ctx.CopyText != nil {
		ctx.CopyText(frame.ClipboardOSC52)
	}
	if frame.NotifyTitle != "" || frame.NotifyBody != "" {
		if !ctx.Focused {
			m.hasNotify = true
			if m.ackedAlerts != nil && m.activeTabID != 0 {
				delete(m.ackedAlerts, m.activeTabID)
			}
		}
		if ctx.Notify != nil {
			note := frame.NotifyTitle
			if frame.NotifyBody != "" {
				if note != "" {
					note += ": " + frame.NotifyBody
				} else {
					note = frame.NotifyBody
				}
			}
			ctx.Notify("info", note)
		}
	}

	cmds := resyncCmds
	if frame.TabID != 0 && frame.TabID != m.activeTabID {
		m.activeTabID = frame.TabID
		for i := range m.tabs {
			if m.tabs[i].ID == frame.TabID {
				m.activeTabIdx = i
			}
			m.tabs[i].Active = m.tabs[i].ID == frame.TabID
		}
		if m.stream != nil && len(m.tabs) > 1 {
			cmds = append(cmds, m.listTabsCmd())
		}
	}
	if !m.tabsQueried && len(m.tabs) == 0 && m.stream != nil {
		m.tabsQueried = true
		cmds = append(cmds, m.listTabsCmd())
	}
	if sbChanged && (m.scrollOffset > 0 || m.mode == modeCopy || m.mode == modeSearch) {
		cmds = append(cmds, m.maybeFetchScrollbackCmd())
	}
	return runtime.Batch(cmds...)
}

func (m *Model) handleFocusAction(action string, ctx pane.Context) runtime.Cmd {
	switch action {
	case "literal_ctrl_b":
		if m.exited || m.termIO == nil {
			return nil
		}
		m.exitOverlayToLive()
		return m.sendKeysCmd(appport.TerminalSendRequest{
			Target: m.paneUID,
			Args:   []string{"C-b"},
		})

	case "copy_mode":
		return m.enterCopyMode(false)

	case "search":
		return m.enterCopyMode(true)

	case "quick_hints":
		m.enterQuickHints(ctx)
		return nil

	case "new_term_tab":
		return m.newTerminalTabCmd()

	case "next_term_tab":
		if len(m.tabs) <= 1 {
			return m.listTabsCmd()
		}
		nextIdx := (m.activeTabIdx + 1) % len(m.tabs)
		return m.switchTerminalTabCmd(nextIdx)

	case "prev_term_tab":
		if len(m.tabs) <= 1 {
			return m.listTabsCmd()
		}
		prevIdx := (m.activeTabIdx - 1 + len(m.tabs)) % len(m.tabs)
		return m.switchTerminalTabCmd(prevIdx)

	case "close_term_tab":
		idx := m.activeTabIdx
		if idx < 0 {
			idx = 0
		}
		return m.closeTerminalTabCmd(idx)

	case "restart_term_tab":
		return m.restartTerminalTabCmd()
	}
	return nil
}

func (m *Model) ackActiveAlert() {
	m.hasNotify = false
	if m.activeTabID != 0 {
		if m.ackedAlerts == nil {
			m.ackedAlerts = make(map[int]bool)
		}
		m.ackedAlerts[m.activeTabID] = true
	}
	if m.activeTabIdx >= 0 && m.activeTabIdx < len(m.tabs) {
		m.tabs[m.activeTabIdx].UnreadAlert = false
	}
}

func (m *Model) exitOverlayToLive() {
	m.mode = modeLive
	m.copySel = selNone
	m.pendingG = false
	m.hints = nil
	m.hintInput = ""
	m.scrollOffset = 0
	m.forwardedMouseHeld = false
	m.searchFetchNextOff = 0
	m.searchFetchEnd = 0
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
