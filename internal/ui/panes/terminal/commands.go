package terminal

import (
	"context"
	"errors"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

// --- Geometry, Resize Coalescing & Focus Sync ---

func (m *Model) hasSubTabBar(totalH int) bool {
	return len(m.tabs) > 1 && totalH >= 3
}

func (m *Model) desiredTermSize(w, h int) (cols, rows int) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	cols = w
	rows = h
	if m.hasSubTabBar(h) {
		rows--
	}
	if cols < 1 || rows < 1 {
		return 0, 0
	}
	return cols, rows
}

func (m *Model) viewportSize() (cols, rows int) {
	if m.bodyRect.W > 0 && m.bodyRect.H > 0 {
		return m.bodyRect.W, m.bodyRect.H
	}
	cols, rows = m.desiredTermSize(m.paneW, m.paneH)
	if cols > 0 && rows > 0 {
		if m.mode != modeLive && rows >= 3 {
			rows--
		}
		return cols, rows
	}
	return max(1, m.buf.width), max(1, m.buf.height)
}

func (m *Model) topAbsRow(viewH int) int {
	if m.modes.AltScreen {
		return 0
	}
	top := m.buf.sbLen - m.scrollOffset
	if top < 0 {
		return 0
	}
	return top
}

func (m *Model) syncResizeCmd(ctx pane.Context) runtime.Cmd {
	if m.termIO == nil || m.exited {
		return nil
	}
	w, h := ctx.Width, ctx.Height
	if w <= 0 || h <= 0 {
		w, h = m.paneW, m.paneH
	}
	cols, rows := m.desiredTermSize(w, h)
	if cols <= 0 || rows <= 0 {
		return nil
	}
	if m.resizeInFlight {
		if cols == m.inFlightCols && rows == m.inFlightRows {
			m.pendingCols, m.pendingRows = 0, 0
		} else {
			m.pendingCols, m.pendingRows = cols, rows
		}
		return nil
	}
	if (cols == m.lastSentCols && rows == m.lastSentRows) ||
		(cols == m.lastFailedCols && rows == m.lastFailedRows) {
		return nil
	}
	return m.dispatchResizeCmd(cols, rows)
}

func (m *Model) dispatchResizeCmd(cols, rows int) runtime.Cmd {
	if m.termIO == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	m.resizeInFlight = true
	m.inFlightCols = cols
	m.inFlightRows = rows
	m.pendingCols = 0
	m.pendingRows = 0
	port := m.termIO
	target := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.ResizeTerminal(ctx, target, cols, rows)
		return termResizeDoneMsg{cols: cols, rows: rows, err: err}
	}
}

func (m *Model) syncFocusCmd(ctx pane.Context) runtime.Cmd {
	if m.stream == nil || m.exited {
		return nil
	}
	if !m.modes.FocusEvents {
		m.focusSentValid = false
		return nil
	}
	effective := ctx.Focused && m.windowFocused
	if m.focusSentValid && m.lastSentFocus == effective {
		return nil
	}
	m.focusSentValid = true
	m.lastSentFocus = effective
	port := m.stream
	target := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.SendTerminalFocus(ctx, target, effective)
		return termFocusDoneMsg{focused: effective, err: err}
	}
}

// --- Async Port Command Helpers ---

const (
	maxInputQueueItems       = 4096
	maxCoalescedLiteralBytes = 4096
)

type termInputKind uint8

const (
	termInputKeys termInputKind = iota + 1
	termInputMouse
	termInputTab
)

type termInputItem struct {
	kind  termInputKind
	keys  appport.TerminalSendRequest
	mouse appport.TerminalMouseRequest
	tab   runtime.Cmd
}

type termActionDoneMsg struct {
	action      string
	refreshTabs bool
	err         error
}

type termInputDoneMsg struct {
	action string
	err    error
}

// termInputQueue enforces strict per-pane FIFO delivery for terminal key,
// paste, and mouse RPCs so concurrent goroutines (or daemon Unix-socket dials)
// can never reorder fast keystrokes or multi-character IME commits.
type termInputQueue struct {
	inFlight         bool
	overflowReported bool
	items            []termInputItem
}

// Only discard input for the exited tab. A queued switch or restart still
// needs to run, along with the input intended for its destination.
func (q *termInputQueue) discardExitedInput() {
	for i, item := range q.items {
		if item.kind == termInputTab {
			clear(q.items[:i])
			q.items = q.items[i:]
			return
		}
	}
	q.clearPending()
}

func (q *termInputQueue) clearPending() {
	q.overflowReported = false
	clear(q.items)
	q.items = q.items[:0]
}

// AcceptsLiveSyncInput reports whether this terminal pane should broadcast or
// receive synchronized input across sibling terminal panes (only in live mode
// while the shell process is still running).
func (m *Model) AcceptsLiveSyncInput() bool {
	return m != nil && m.mode == modeLive && !m.exited
}

func canCoalesceLiteralKeyReq(prev, next appport.TerminalSendRequest) bool {
	return prev.Literal && next.Literal &&
		!prev.Paste && !next.Paste &&
		!prev.Enter && !next.Enter &&
		prev.Target == next.Target &&
		len(prev.Args) == 1 && len(next.Args) == 1 &&
		len(prev.Args[0])+len(next.Args[0]) <= maxCoalescedLiteralBytes
}

func canCoalesceMouseMoveReq(prev, next appport.TerminalMouseRequest) bool {
	return prev.Kind == "move" && next.Kind == "move" &&
		prev.Target == next.Target &&
		prev.Button == next.Button &&
		prev.Shift == next.Shift &&
		prev.Alt == next.Alt &&
		prev.Ctrl == next.Ctrl
}

func (m *Model) enqueueInputCmd(item termInputItem) runtime.Cmd {
	if !m.input.inFlight {
		m.input.inFlight = true
		return m.dispatchInputItemCmd(item)
	}
	if n := len(m.input.items); n > 0 {
		last := &m.input.items[n-1]
		if last.kind == termInputKeys && item.kind == termInputKeys && canCoalesceLiteralKeyReq(last.keys, item.keys) {
			last.keys.Args = []string{last.keys.Args[0] + item.keys.Args[0]}
			return nil
		}
		if last.kind == termInputMouse && item.kind == termInputMouse && canCoalesceMouseMoveReq(last.mouse, item.mouse) {
			last.mouse = item.mouse
			return nil
		}
	}
	if len(m.input.items) < maxInputQueueItems {
		m.input.items = append(m.input.items, item)
	} else {
		return m.inputOverflowCmd()
	}
	return nil
}

func (m *Model) inputOverflowCmd() runtime.Cmd {
	if !m.input.overflowReported {
		m.input.overflowReported = true
		return func(context.Context) runtime.Msg {
			return termIOErrMsg{action: "queue_input", err: errors.New("terminal input queue full, some input was dropped")}
		}
	}
	return nil
}

func (m *Model) dispatchInputItemCmd(item termInputItem) runtime.Cmd {
	switch item.kind {
	case termInputTab:
		return item.tab
	case termInputKeys:
		if m.termIO == nil {
			m.input.inFlight = false
			return nil
		}
		port := m.termIO
		req := item.keys
		return func(ctx context.Context) runtime.Msg {
			if ctx == nil {
				ctx = context.Background()
			}
			return termInputDoneMsg{action: "send_keys", err: port.SendTerminalKeys(ctx, req)}
		}
	case termInputMouse:
		if m.stream == nil {
			m.input.inFlight = false
			return nil
		}
		port := m.stream
		req := item.mouse
		return func(ctx context.Context) runtime.Msg {
			if ctx == nil {
				ctx = context.Background()
			}
			return termInputDoneMsg{action: "send_mouse", err: port.SendTerminalMouse(ctx, req)}
		}
	default:
		m.input.inFlight = false
		return nil
	}
}

func (m *Model) handleTabDone(ev termActionDoneMsg, ctx pane.Context) runtime.Cmd {
	if ev.action == "switch_term_tab" || ev.err != nil {
		m.switchingToTabID = 0
	}
	if ev.err != nil {
		// Never send queued keystrokes to the previous tab after a failed switch.
		m.input.clearPending()
		if ev.action == "restart_term_tab" {
			m.exited = true
		}
		if ctx.Notify != nil {
			ctx.Notify("error", ev.err.Error())
		}
	}
	next := m.advanceInputQueue()
	if ev.err != nil || ev.refreshTabs {
		return runtime.Batch(m.listTabsCmd(), next)
	}
	return next
}

func (m *Model) handleInputDone(ev termInputDoneMsg, ctx pane.Context) runtime.Cmd {
	if ev.err != nil && ctx.Notify != nil {
		ctx.Notify("error", ev.err.Error())
	}
	return m.advanceInputQueue()
}

func (m *Model) advanceInputQueue() runtime.Cmd {
	if len(m.input.items) == 0 {
		m.input.inFlight = false
		return nil
	}
	m.input.overflowReported = false
	next := m.input.items[0]
	m.input.items[0] = termInputItem{}
	m.input.items = m.input.items[1:]
	return m.dispatchInputItemCmd(next)
}

func (m *Model) sendKeysCmd(req appport.TerminalSendRequest) runtime.Cmd {
	if m.termIO == nil {
		return nil
	}
	return m.enqueueInputCmd(termInputItem{kind: termInputKeys, keys: req})
}

func (m *Model) sendMouseCmd(req appport.TerminalMouseRequest) runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	return m.enqueueInputCmd(termInputItem{kind: termInputMouse, mouse: req})
}

func (m *Model) fetchScrollbackCmd(offset, limit int) runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	if m.scrollFetchInFlight {
		m.scrollFetchWanted = true
		return nil
	}
	m.scrollFetchInFlight = true
	m.scrollFetchWanted = false
	port := m.stream
	target := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		page, err := port.FetchTerminalScrollback(ctx, appport.TerminalScrollbackRequest{
			Target: target,
			Offset: offset,
			Limit:  limit,
		})
		return termScrollbackPageMsg{page: page, err: err}
	}
}

func (m *Model) maybeFetchScrollbackCmd() runtime.Cmd {
	if m.stream == nil || m.modes.AltScreen {
		return nil
	}
	_, viewH := m.viewportSize()
	topAbs := m.topAbsRow(viewH)
	offset, limit, needed := m.buf.missingScrollbackRange(topAbs, viewH)
	if !needed {
		return nil
	}
	return m.fetchScrollbackCmd(offset, limit)
}

func (m *Model) listTabsCmd() runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	port := m.stream
	target := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		tabs, err := port.ListTerminalTabs(ctx, target)
		return termTabsLoadedMsg{tabs: tabs, err: err}
	}
}

// The server resolves a pane to its active tab when the RPC runs.
// Serialize every operation that can change that target with user input.
func (m *Model) enqueueTabCmd(cmd runtime.Cmd) runtime.Cmd {
	return m.enqueueInputCmd(termInputItem{kind: termInputTab, tab: cmd})
}

func (m *Model) newTerminalTabCmd() runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	port := m.stream
	target := m.paneUID
	return m.enqueueTabCmd(func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.NewTerminalTab(ctx, target, "")
		return termActionDoneMsg{action: "new_term_tab", refreshTabs: true, err: err}
	})
}

func (m *Model) switchTerminalTabCmd(tabIndex int) runtime.Cmd {
	if m.stream == nil || tabIndex < 0 {
		return nil
	}
	if len(m.input.items) >= maxInputQueueItems {
		return m.inputOverflowCmd()
	}
	if tabIndex < len(m.tabs) {
		m.activeTabIdx = tabIndex
		m.activeTabID = m.tabs[tabIndex].ID
		m.switchingToTabID = m.tabs[tabIndex].ID
		for i := range m.tabs {
			m.tabs[i].Active = i == tabIndex
		}
		m.ackActiveAlert()
	}
	m.forwardedMouseHeld = false
	m.exitOverlayToLive()
	m.buf.clearScrollback()
	m.scrollOffset = 0
	port := m.stream
	target := m.paneUID
	return m.enqueueTabCmd(func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.SwitchTerminalTab(ctx, target, tabIndex)
		return termActionDoneMsg{action: "switch_term_tab", refreshTabs: true, err: err}
	})
}

func (m *Model) closeTerminalTabCmd(tabIndex int) runtime.Cmd {
	if m.stream == nil || tabIndex < 0 {
		return nil
	}
	m.exitOverlayToLive()
	port := m.stream
	target := m.paneUID
	return m.enqueueTabCmd(func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.CloseTerminalTab(ctx, target, tabIndex)
		return termActionDoneMsg{action: "close_term_tab", refreshTabs: true, err: err}
	})
}

func (m *Model) restartTerminalTabCmd() runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	if len(m.input.items) >= maxInputQueueItems {
		return m.inputOverflowCmd()
	}
	m.exited = false
	m.exitCode = 0
	m.exitErr = ""
	m.hasNotify = false
	m.forwardedMouseHeld = false
	m.exitOverlayToLive()
	m.buf.clearScrollback()
	m.scrollOffset = 0
	port := m.stream
	target := m.paneUID
	return m.enqueueTabCmd(func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.RestartTerminalTab(ctx, target)
		return termActionDoneMsg{action: "restart_term_tab", refreshTabs: true, err: err}
	})
}
