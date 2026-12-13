package core

import (
	"time"

	"dodo/internal/daemon"
)

const (
	// TermDrainBudgetBytes bounds how much PTY output is fed into a single
	// terminal VT per frame or background drain slice so heavy output bursts
	// cannot starve UI rendering or lock other consumers out of tab.VTMu.
	TermDrainBudgetBytes = 64 * 1024

	// maxTermFlushChunks caps on-demand synchronous drains (for mux capture /
	// wait / info) at 1 MiB per call.
	maxTermFlushChunks = 16

	bgDrainHeadlessInterval = 5 * time.Millisecond
	bgDrainAttachedInterval = 30 * time.Millisecond
)

// DrainOutputLocked consumes up to maxBytes of buffered PTY output and feeds it
// into tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *TerminalTab) DrainOutputLocked(maxBytes int) (drained int, more bool) {
	if t == nil || t.Session == nil {
		return 0, false
	}
	if maxBytes <= 0 {
		maxBytes = TermDrainBudgetBytes
	}
	chunk, more := t.Session.DrainOutput(maxBytes)
	if len(chunk) > 0 {
		t.Session.Feed(chunk)
		drained = len(chunk)
	}
	return drained, more
}

// FlushOutputLocked drains pending PTY output up to maxChunks * chunkBytes into
// tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *TerminalTab) FlushOutputLocked(chunkBytes, maxChunks int) (total int, more bool) {
	if t == nil || t.Session == nil || !t.Session.HasPendingOutput() {
		return 0, false
	}
	if chunkBytes <= 0 {
		chunkBytes = TermDrainBudgetBytes
	}
	if maxChunks <= 0 {
		maxChunks = maxTermFlushChunks
	}
	for i := 0; i < maxChunks; i++ {
		n, m := t.DrainOutputLocked(chunkBytes)
		total += n
		more = m
		if !m || n == 0 {
			break
		}
	}
	return total, more
}

// SetUIAttached tells the WorkspaceManager whether an interactive TUI event
// loop is actively rendering visible terminals. When true, visible terminals
// are drained inline during frame rendering (zero VTMu contention) while
// hidden/background terminals are consumed by the background drain loop without
// triggering foreground UI Notify(). When false (headless daemon or core-only
// tests), all terminals are consumed by the background drain loop.
func (m *WorkspaceManager) SetUIAttached(attached bool) {
	if m == nil {
		return
	}
	prev := m.uiAttached.Swap(attached)
	if prev && !attached {
		m.nudgeBackgroundDrain()
	}
}

// PublishPaneOutput emits a coalesced pane.output mux event for a terminal pane.
func (m *WorkspaceManager) PublishPaneOutput(wsID, wsTabID, paneID int) {
	if m == nil {
		return
	}
	m.publishEvent(daemon.MuxEvent{
		Type:        "pane.output",
		WorkspaceID: wsID,
		TabID:       wsTabID,
		PaneID:      paneID,
	})
}

func (m *WorkspaceManager) emitTermOutput() {
	if m.onTermOutput != nil {
		m.onTermOutput()
		return
	}
	m.emitChange()
}

// TabViewRef identifies a (workspace, workspace-tab) currently viewed by an
// attached client in grouped-session independent view mode.
type TabViewRef struct {
	WorkspaceID int
	TabID       int
}

// SetVisibleViews updates the set of (workspace, tab) pairs currently displayed
// across all attached TUI clients in independent-view mode. Passing nil/empty
// reverts visibility gating to the single active workspace & tab.
func (m *WorkspaceManager) SetVisibleViews(views []TabViewRef) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if len(views) == 0 {
		m.visibleViews = nil
	} else {
		m.visibleViews = append(m.visibleViews[:0], views...)
	}
	m.mu.Unlock()
	m.nudgeBackgroundDrainIfStarted()
}

// ActiveViewContext returns the currently selected (workspaceID, tabID).
func (m *WorkspaceManager) ActiveViewContext() (wsID, tabID int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, 0
	}
	if ws.WorkspaceTab != nil {
		return ws.ID, ws.WorkspaceTab.ID
	}
	return ws.ID, 0
}

// SelectViewContext temporarily switches the manager's active (workspace, tab)
// pointer without emitting change events (used by independent per-client views
// on the single UI goroutine).
func (m *WorkspaceManager) SelectViewContext(wsID, tabID int) (prevWSID, prevTabID int, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur := m.activeWorkspaceLocked(); cur != nil {
		prevWSID = cur.ID
		if cur.WorkspaceTab != nil {
			prevTabID = cur.WorkspaceTab.ID
		}
	}
	var targetWS *Workspace
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			targetWS = ws
			break
		}
	}
	if targetWS == nil {
		targetWS = m.activeWorkspaceLocked()
	}
	if targetWS == nil {
		return prevWSID, prevTabID, false
	}
	m.activeWSID = targetWS.ID
	if tabID > 0 {
		for _, t := range targetWS.tabs {
			if t.ID == tabID {
				targetWS.WorkspaceTab = t
				break
			}
		}
	}
	return prevWSID, prevTabID, true
}

// isTabVisibleLocked reports whether tab is currently rendered on screen across
// all 4 visibility layers: active workspace (or any client's viewed workspace
// tab in independent-view mode), active workspace tab, non-hidden BSP leaf not
// occluded by zoom, and active terminal sub-tab.
func (m *WorkspaceManager) isTabVisibleLocked(ws *Workspace, p *Pane, tab *TerminalTab) bool {
	if ws == nil || p == nil || tab == nil {
		return false
	}
	if len(m.visibleViews) > 0 {
		matchedWS := false
		matchedTab := false
		for _, v := range m.visibleViews {
			if v.WorkspaceID == ws.ID {
				matchedWS = true
				if p.tab != nil && (v.TabID == 0 || v.TabID == p.tab.ID) {
					matchedTab = true
					break
				}
			}
		}
		if !matchedWS {
			return false
		}
		if ws.Floating != nil && ws.Floating.Pane == p {
			return ws.Floating.Visible && p.ActiveTerminal() == tab
		}
		if !matchedTab || p.tab == nil {
			return false
		}
	} else {
		if ws.ID != m.activeWSID {
			return false
		}
		if ws.Floating != nil && ws.Floating.Pane == p {
			return ws.Floating.Visible && p.ActiveTerminal() == tab
		}
		if p.tab == nil || p.tab != ws.WorkspaceTab {
			return false
		}
	}
	if p.tab.hiddenIndex(p.ID) >= 0 {
		return false
	}
	if p.tab.Layout == nil || p.tab.Layout.FindLeaf(p.ID) == nil {
		return false
	}
	if p.tab.ZoomedPaneID > 0 && p.tab.ZoomedPaneID != p.ID {
		return false
	}
	return p.ActiveTerminal() == tab
}

func (m *WorkspaceManager) onTerminalDataReady(wsID, paneID int, tab *TerminalTab) {
	m.mu.RLock()
	visible := false
	if m.uiAttached.Load() {
		for _, ws := range m.workspaces {
			if ws.ID == wsID {
				p := ws.Panes[paneID]
				if p == nil && ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID {
					p = ws.Floating.Pane
				}
				visible = m.isTabVisibleLocked(ws, p, tab)
				break
			}
		}
	}
	m.mu.RUnlock()

	if visible {
		m.emitTermOutput()
		return
	}
	m.nudgeBackgroundDrain()
}

func (m *WorkspaceManager) onTerminalDataReadyLocked(ws *Workspace, p *Pane, tab *TerminalTab) {
	if m.uiAttached.Load() && m.isTabVisibleLocked(ws, p, tab) {
		m.emitTermOutput()
		return
	}
	m.nudgeBackgroundDrain()
}

func (m *WorkspaceManager) startBackgroundDrain() {
	m.drainOnce.Do(func() {
		m.drainStarted.Store(true)
		go m.runBackgroundTermDrain()
	})
}

func (m *WorkspaceManager) nudgeBackgroundDrain() {
	if m == nil || m.drainClosed.Load() {
		return
	}
	m.startBackgroundDrain()
	select {
	case m.drainCh <- struct{}{}:
	default:
	}
}

func (m *WorkspaceManager) nudgeBackgroundDrainIfStarted() {
	if m == nil || !m.drainStarted.Load() || m.drainClosed.Load() {
		return
	}
	select {
	case m.drainCh <- struct{}{}:
	default:
	}
}

func (m *WorkspaceManager) stopBackgroundDrain() {
	if m == nil {
		return
	}
	m.drainClosed.Store(true)
	m.drainStopOnce.Do(func() {
		close(m.drainStop)
	})
	if m.drainStarted.Load() {
		<-m.drainDone
	}
}

type pendingDrainTarget struct {
	wsID    int
	wsTabID int
	paneID  int
	tab     *TerminalTab
}

func (m *WorkspaceManager) runBackgroundTermDrain() {
	defer close(m.drainDone)

	paceTimer := time.NewTimer(time.Hour)
	if !paceTimer.Stop() {
		select {
		case <-paceTimer.C:
		default:
		}
	}
	defer paceTimer.Stop()
	paceArmed := false

	armPace := func() {
		interval := bgDrainHeadlessInterval
		if m.uiAttached.Load() {
			interval = bgDrainAttachedInterval
		}
		if paceArmed {
			if !paceTimer.Stop() {
				select {
				case <-paceTimer.C:
				default:
				}
			}
		}
		paceTimer.Reset(interval)
		paceArmed = true
	}

	drainOnce := func() {
		targets := m.collectBackgroundDrainTargets()
		anyMore := false
		for _, item := range targets {
			select {
			case <-m.drainStop:
				return
			default:
			}
			drained, more := m.DrainTerminalTab(item.wsID, item.wsTabID, item.paneID, item.tab, TermDrainBudgetBytes)
			if more {
				anyMore = true
			}
			_ = drained
		}
		if anyMore {
			armPace()
		}
	}

	for {
		select {
		case <-m.drainStop:
			return
		case <-m.drainCh:
			drainOnce()
		case <-paceTimer.C:
			paceArmed = false
			drainOnce()
		}
	}
}

func (m *WorkspaceManager) collectBackgroundDrainTargets() []pendingDrainTarget {
	m.mu.RLock()
	defer m.mu.RUnlock()

	uiAttached := m.uiAttached.Load()
	var targets []pendingDrainTarget
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			wsTabID := 0
			if p.tab != nil {
				wsTabID = p.tab.ID
			}
			for _, tab := range p.Terms {
				if tab == nil || tab.Session == nil {
					continue
				}
				if uiAttached && m.isTabVisibleLocked(ws, p, tab) {
					continue
				}
				if tab.Session.HasPendingOutput() {
					targets = append(targets, pendingDrainTarget{
						wsID:    ws.ID,
						wsTabID: wsTabID,
						paneID:  p.ID,
						tab:     tab,
					})
				}
			}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			fp := ws.Floating.Pane
			for _, tab := range fp.Terms {
				if tab == nil || tab.Session == nil {
					continue
				}
				if uiAttached && m.isTabVisibleLocked(ws, fp, tab) {
					continue
				}
				if tab.Session.HasPendingOutput() {
					targets = append(targets, pendingDrainTarget{
						wsID:   ws.ID,
						paneID: fp.ID,
						tab:    tab,
					})
				}
			}
		}
	}
	return targets
}

// DrainTerminalTab consumes up to maxBytes of buffered output for tab, feeds it
// into VT under tab.VTMu, and publishes a coalesced pane.output event if bytes
// were drained. It never triggers foreground UI Notify().
func (m *WorkspaceManager) DrainTerminalTab(wsID, wsTabID, paneID int, tab *TerminalTab, maxBytes int) (drained int, more bool) {
	if tab == nil {
		return 0, false
	}
	tab.VTMu.Lock()
	drained, more = tab.DrainOutputLocked(maxBytes)
	tab.VTMu.Unlock()
	if drained > 0 {
		m.PublishPaneOutput(wsID, wsTabID, paneID)
	}
	return drained, more
}
