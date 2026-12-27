package terminal

import (
	"context"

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

// AcceptsLiveSyncInput reports whether this terminal pane should broadcast or
// receive synchronized input across sibling terminal panes (only in live mode
// while the shell process is still running).
func (m *Model) AcceptsLiveSyncInput() bool {
	return m != nil && m.mode == modeLive && !m.exited
}

func (m *Model) sendKeysCmd(req appport.TerminalSendRequest) runtime.Cmd {
	if m.termIO == nil {
		return nil
	}
	port := m.termIO
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := port.SendTerminalKeys(ctx, req); err != nil {
			return termIOErrMsg{action: "send_keys", err: err}
		}
		return nil
	}
}

func (m *Model) sendMouseCmd(req appport.TerminalMouseRequest) runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	port := m.stream
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := port.SendTerminalMouse(ctx, req); err != nil {
			return termIOErrMsg{action: "send_mouse", err: err}
		}
		return nil
	}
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

func (m *Model) newTerminalTabCmd() runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	port := m.stream
	target := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.NewTerminalTab(ctx, target, "")
		return termActionDoneMsg{action: "new_term_tab", refreshTabs: true, err: err}
	}
}

func (m *Model) switchTerminalTabCmd(tabIndex int) runtime.Cmd {
	if m.stream == nil || tabIndex < 0 {
		return nil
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
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.SwitchTerminalTab(ctx, target, tabIndex)
		return termActionDoneMsg{action: "switch_term_tab", refreshTabs: true, err: err}
	}
}

func (m *Model) closeTerminalTabCmd(tabIndex int) runtime.Cmd {
	if m.stream == nil || tabIndex < 0 {
		return nil
	}
	m.exitOverlayToLive()
	port := m.stream
	target := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.CloseTerminalTab(ctx, target, tabIndex)
		return termActionDoneMsg{action: "close_term_tab", refreshTabs: true, err: err}
	}
}

func (m *Model) restartTerminalTabCmd() runtime.Cmd {
	if m.stream == nil {
		return nil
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
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := port.RestartTerminalTab(ctx, target)
		return termActionDoneMsg{action: "restart_term_tab", refreshTabs: true, err: err}
	}
}
