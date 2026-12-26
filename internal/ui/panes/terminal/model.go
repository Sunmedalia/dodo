package terminal

import (
	"fmt"
	"strings"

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
	progressState uint8
	progressValue int
	externalAgent string
	externalState string
	pendingPerms  int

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

	// Focus tracking for DEC ?1004 focus events.
	windowFocused  bool
	focusSentValid bool
	lastSentFocus  bool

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
	dragAnchorRow       int
	dragAnchorCol       int
	dragCurRow          int
	dragCurCol          int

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

func cleanTermDisplayTitle(raw, cwd string) string {
	t := strings.TrimSpace(raw)
	if t == "" || looksLikeAutoTermRef(t) || looksLikeHostOrPath(t, cwd) {
		return ""
	}
	return t
}

func cleanProcessTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return strings.TrimPrefix(s, "-")
}

func looksLikeAutoTermRef(title string) bool {
	rest, ok := strings.CutPrefix(title, "Term ")
	if !ok || rest == "" {
		return false
	}
	parts := strings.Split(rest, ":")
	last := parts[len(parts)-1]
	if len(last) < 2 || (last[0] != 'p' && last[0] != 'P') {
		return false
	}
	for i := 1; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			return false
		}
	}
	return true
}

func looksLikeHostOrPath(title, cwd string) bool {
	c := strings.TrimSpace(cwd)
	if c != "" && (title == c || strings.HasSuffix(title, ":"+c) || strings.HasSuffix(title, ": "+c)) {
		return true
	}
	if title == "~" || strings.HasPrefix(title, "/") || strings.HasPrefix(title, "~/") {
		return true
	}
	if at := strings.IndexByte(title, '@'); at > 0 {
		if colon := strings.IndexByte(title[at:], ':'); colon > 0 {
			rest := strings.TrimSpace(title[at+colon+1:])
			if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "~") {
				return true
			}
		}
	}
	return false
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
		return fmt.Sprintf("[EXITED %d]", m.exitCode)
	}
	prog := formatProgressBadge(m.progressState, m.progressValue)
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
	m.pendingPerms = info.PendingPermissions
	if info.Exited && !m.buf.hasLiveData {
		m.exited = true
		m.exitCode = info.ExitCode
	}
	if len(info.TermTabs) > 0 {
		m.setTabs(info.TermTabs, info.ActiveTermTab)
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
			if ev.action == "restart_term_tab" {
				m.exited = true
			}
			if ctx.Notify != nil {
				ctx.Notify("error", ev.err.Error())
			}
		} else if ev.refreshTabs {
			addCmd(m.listTabsCmd())
		}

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
	if frame.ResyncRequired {
		// Preserve current terminal modes, cursor, and live rows; mark scrollback
		// stale, allow a previously failed resize to retry, and request a fresh sync.
		m.buf.sbStale = true
		m.forwardedMouseHeld = false
		m.lastFailedCols = 0
		m.lastFailedRows = 0
		var resyncCmds []runtime.Cmd
		if m.scrollOffset > 0 || m.mode == modeCopy || m.mode == modeSearch {
			resyncCmds = append(resyncCmds, m.maybeFetchScrollbackCmd())
		}
		if m.stream != nil {
			resyncCmds = append(resyncCmds, m.listTabsCmd())
		}
		return runtime.Batch(resyncCmds...)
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
	m.exitCode = frame.ExitCode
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
	if (frame.NotifyTitle != "" || frame.NotifyBody != "") && ctx.Notify != nil {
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

	var cmds []runtime.Cmd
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

func (m *Model) exitOverlayToLive() {
	m.mode = modeLive
	m.copySel = selNone
	m.pendingG = false
	m.hints = nil
	m.hintInput = ""
	m.scrollOffset = 0
	m.forwardedMouseHeld = false
}

func formatProgressBadge(state uint8, value int) string {
	val := clampInt(value, 0, 100)
	switch state {
	case 1: // Normal
		filled := (val*4 + 50) / 100
		if filled > 4 {
			filled = 4
		}
		bar := strings.Repeat("▓", filled) + strings.Repeat("░", 4-filled)
		return fmt.Sprintf("%s %d%%", bar, val)
	case 2: // Error
		if val > 0 {
			return fmt.Sprintf("ERR %d%%", val)
		}
		return "ERR"
	case 3: // Indeterminate
		return "BUSY …"
	case 4: // Paused
		if val > 0 {
			return fmt.Sprintf("PAUSE %d%%", val)
		}
		return "PAUSE"
	default:
		return ""
	}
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
