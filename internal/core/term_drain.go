package core

import "dodo/internal/core/termctrl"

const (
	// TermDrainBudgetBytes bounds how much PTY output is fed into a single
	// terminal VT per frame or background drain slice so heavy output bursts
	// cannot starve UI rendering or lock other consumers out of tab.VTMu.
	TermDrainBudgetBytes = termctrl.DrainBudgetBytes

	// maxTermFlushChunks caps on-demand synchronous drains (for mux capture /
	// wait / info) at 1 MiB per call.
	maxTermFlushChunks = termctrl.MaxFlushChunks

	// maxRPCPreReadDrainBatches bounds synchronous RPC pre-read draining
	// (2 * 64 KiB = 128 KiB max per pane) so high-throughput PTY floods cannot
	// starve m.mu or stutter TUI rendering.
	maxRPCPreReadDrainBatches = termctrl.MaxRPCPreReadDrainBatches
)

// DrainOutputLocked consumes up to maxBytes of buffered PTY output and feeds it
// into tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *TerminalTab) DrainOutputLocked(maxBytes int) (drained int, more bool) {
	if t == nil {
		return 0, false
	}
	return termctrl.DrainSessionOutputLocked(t.Session, maxBytes)
}

// FlushOutputLocked drains pending PTY output up to maxChunks * chunkBytes into
// tab.Session.VT. The caller MUST hold tab.VTMu.
func (t *TerminalTab) FlushOutputLocked(chunkBytes, maxChunks int) (total int, more bool) {
	if t == nil {
		return 0, false
	}
	return termctrl.FlushSessionOutputLocked(t.Session, chunkBytes, maxChunks)
}

// DrainOutput acquires VTMu and drains up to maxBytes of buffered PTY output.
func (t *TerminalTab) DrainOutput(maxBytes int) (drained int, more bool) {
	if t == nil {
		return 0, false
	}
	t.VTMu.Lock()
	drained, more = t.DrainOutputLocked(maxBytes)
	t.VTMu.Unlock()
	return drained, more
}

// FlushOutput acquires VTMu and drains up to maxChunks * chunkBytes of buffered PTY output.
func (t *TerminalTab) FlushOutput(chunkBytes, maxChunks int) (total int, more bool) {
	if t == nil {
		return 0, false
	}
	t.VTMu.Lock()
	total, more = t.FlushOutputLocked(chunkBytes, maxChunks)
	t.VTMu.Unlock()
	return total, more
}

// HasPendingOutput reports whether the tab's live session has buffered PTY output.
func (t *TerminalTab) HasPendingOutput() bool {
	sess := t.ActiveSession()
	return sess != nil && sess.HasPendingOutput()
}

// TabScope returns the workspace, workspace-tab, and pane IDs owning this tab.
func (t *TerminalTab) TabScope() (wsID, wsTabID, paneID int) {
	if t == nil {
		return 0, 0, 0
	}
	return t.wsID, t.wsTabID, t.paneID
}

var (
	_ termctrl.DrainTab  = (*TerminalTab)(nil)
	_ termctrl.DrainHost = managerDrainHost{}
)

func toDrainTab(tab *TerminalTab) termctrl.DrainTab {
	if tab == nil {
		return nil
	}
	return tab
}

// managerDrainHost adapts *WorkspaceManager to the narrow termctrl.DrainHost
// interface while preserving lock ordering (m.mu is never acquired under VTMu).
type managerDrainHost struct {
	m *WorkspaceManager
}

func (h managerDrainHost) IsClosed() bool {
	return h.m == nil || h.m.closed.Load()
}

func (h managerDrainHost) IsTabVisible(wsID, paneID int, tab termctrl.DrainTab) bool {
	tt, ok := tab.(*TerminalTab)
	if !ok || tt == nil || h.m == nil {
		return false
	}
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	for _, ws := range h.m.workspaces {
		if ws.ID == wsID {
			p := ws.Panes[paneID]
			if p == nil && ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID {
				p = ws.Floating.Pane
			}
			return h.m.isTabVisibleLocked(ws, p, tt)
		}
	}
	return false
}

func (h managerDrainHost) EmitTermOutput() {
	if h.m != nil {
		h.m.emitTermOutput()
	}
}

func (h managerDrainHost) EmitChange() {
	if h.m != nil {
		h.m.emitChange()
	}
}

func (h managerDrainHost) PublishPaneOutput(wsID, wsTabID, paneID int) {
	if h.m != nil {
		h.m.PublishPaneOutput(wsID, wsTabID, paneID)
	}
}

func (h managerDrainHost) HasExternalDataReadyHandler() bool {
	if h.m == nil {
		return false
	}
	h.m.cbMu.RLock()
	has := h.m.onTermDataReady != nil
	h.m.cbMu.RUnlock()
	return has
}

func (h managerDrainHost) NotifyExternalDataReady() bool {
	if h.m == nil {
		return false
	}
	h.m.cbMu.RLock()
	fn := h.m.onTermDataReady
	h.m.cbMu.RUnlock()
	if fn != nil {
		fn(nil)
		return true
	}
	return false
}

func (h managerDrainHost) AllTerminalTabs() []termctrl.DrainTab {
	if h.m == nil {
		return nil
	}
	h.m.mu.RLock()
	var tabs []termctrl.DrainTab
	for _, ws := range h.m.workspaces {
		for _, p := range ws.Panes {
			for _, tab := range p.Terms {
				if tab != nil {
					tabs = append(tabs, tab)
				}
			}
		}
	}
	h.m.mu.RUnlock()
	return tabs
}

func (h managerDrainHost) PendingTerminalTabs(wsTarget string) []termctrl.DrainTab {
	if h.m == nil {
		return nil
	}
	m := h.m
	m.mu.RLock()
	var tabs []termctrl.DrainTab
	var filterWS *Workspace
	if wsTarget != "" {
		filterWS = m.Kernel().findWorkspaceByTargetRLocked(wsTarget)
	}
	for _, ws := range m.workspaces {
		if filterWS != nil && ws != filterWS {
			continue
		}
		for _, p := range ws.Panes {
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			for _, t := range p.Terms {
				if t != nil && t.Session != nil && t.Session.HasPendingOutput() {
					tabs = append(tabs, t)
				}
			}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			for _, t := range ws.Floating.Pane.Terms {
				if t != nil && t.Session != nil && t.Session.HasPendingOutput() {
					tabs = append(tabs, t)
				}
			}
		}
	}
	m.mu.RUnlock()
	return tabs
}

func (h managerDrainHost) ResolvePendingTarget(target string) (termctrl.DrainTarget, bool) {
	if h.m == nil {
		return termctrl.DrainTarget{}, false
	}
	m := h.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, p, err := m.Kernel().resolveTargetRLocked(target)
	if err != nil || p == nil || p.Kind != PaneTerminal {
		return termctrl.DrainTarget{}, false
	}
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil || !t.Session.HasPendingOutput() {
		return termctrl.DrainTarget{}, false
	}
	wsID, wsTabID := 0, 0
	if ws != nil {
		wsID = ws.ID
	}
	if p.tab != nil {
		wsTabID = p.tab.ID
	}
	return termctrl.DrainTarget{
		WorkspaceID: wsID,
		TabID:       wsTabID,
		PaneID:      p.ID,
		Tab:         t,
	}, true
}

func (h managerDrainHost) CollectAllPendingTargets(uiAttached bool) ([]termctrl.DrainTarget, []termctrl.DrainTab) {
	if h.m == nil {
		return nil, nil
	}
	m := h.m
	m.mu.RLock()
	var targets []termctrl.DrainTarget
	var requeue []termctrl.DrainTab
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
				if tab == nil || tab.Session == nil || !tab.Session.HasPendingOutput() {
					continue
				}
				if uiAttached && m.isTabVisibleLocked(ws, p, tab) {
					requeue = append(requeue, tab)
					continue
				}
				targets = append(targets, termctrl.DrainTarget{
					WorkspaceID: ws.ID,
					TabID:       wsTabID,
					PaneID:      p.ID,
					Tab:         tab,
				})
			}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			fp := ws.Floating.Pane
			for _, tab := range fp.Terms {
				if tab == nil || tab.Session == nil || !tab.Session.HasPendingOutput() {
					continue
				}
				if uiAttached && m.isTabVisibleLocked(ws, fp, tab) {
					requeue = append(requeue, tab)
					continue
				}
				targets = append(targets, termctrl.DrainTarget{
					WorkspaceID: ws.ID,
					PaneID:      fp.ID,
					Tab:         tab,
				})
			}
		}
	}
	m.mu.RUnlock()
	return targets, requeue
}

func (h managerDrainHost) CollectDirtyTargets(dirty []termctrl.DrainTab, uiAttached bool) ([]termctrl.DrainTarget, []termctrl.DrainTab) {
	if h.m == nil || len(dirty) == 0 {
		return nil, nil
	}
	m := h.m
	m.mu.RLock()
	var targets []termctrl.DrainTarget
	var requeue []termctrl.DrainTab
	for _, dt := range dirty {
		tab, ok := dt.(*TerminalTab)
		if !ok || tab == nil {
			continue
		}
		var ws *Workspace
		for _, cand := range m.workspaces {
			if cand != nil && cand.ID == tab.wsID {
				ws = cand
				break
			}
		}
		if ws == nil {
			continue
		}
		p := ws.Panes[tab.paneID]
		if p == nil && ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == tab.paneID {
			p = ws.Floating.Pane
		}
		if p == nil || p.Kind != PaneTerminal {
			continue
		}
		found := false
		for _, cand := range p.Terms {
			if cand == tab {
				found = true
				break
			}
		}
		if !found || tab.Session == nil || !tab.Session.HasPendingOutput() {
			continue
		}
		if uiAttached && m.isTabVisibleLocked(ws, p, tab) {
			requeue = append(requeue, tab)
			continue
		}
		wsTabID := 0
		if p.tab != nil {
			wsTabID = p.tab.ID
		}
		targets = append(targets, termctrl.DrainTarget{
			WorkspaceID: ws.ID,
			TabID:       wsTabID,
			PaneID:      p.ID,
			Tab:         tab,
		})
	}
	m.mu.RUnlock()
	return targets, requeue
}

// termDrainCoordinator wraps *termctrl.DrainCoordinator with nil-safe
// WorkspaceManager compatibility helpers so existing internal/core callers
// compile unchanged.
type termDrainCoordinator struct {
	*termctrl.DrainCoordinator
	m *WorkspaceManager
}

func newTermDrainCoordinator(m *WorkspaceManager) *termDrainCoordinator {
	return &termDrainCoordinator{
		DrainCoordinator: termctrl.NewDrainCoordinator(managerDrainHost{m: m}),
		m:                m,
	}
}

func (c *termDrainCoordinator) UIAttached() bool {
	return c != nil && c.DrainCoordinator.UIAttached()
}

func (c *termDrainCoordinator) Closed() bool {
	return c == nil || c.DrainCoordinator.Closed()
}

func (c *termDrainCoordinator) SetUIAttached(attached bool) {
	if c == nil {
		return
	}
	c.DrainCoordinator.SetUIAttached(attached)
}

func (c *termDrainCoordinator) MarkDirty(tab *TerminalTab) {
	if c == nil {
		return
	}
	c.DrainCoordinator.MarkDirty(toDrainTab(tab))
}

func (c *termDrainCoordinator) OnDataReady(wsID, paneID int, tab *TerminalTab) {
	if c == nil {
		return
	}
	c.DrainCoordinator.OnDataReady(wsID, paneID, toDrainTab(tab))
}

func (c *termDrainCoordinator) OnDataReadyLocked(ws *Workspace, p *Pane, tab *TerminalTab) {
	if c == nil || c.m == nil {
		return
	}
	visible := c.UIAttached() && c.m.isTabVisibleLocked(ws, p, tab)
	c.DrainCoordinator.OnDataReadyWithVisibility(toDrainTab(tab), visible)
}

func (c *termDrainCoordinator) StartBackground() {
	if c == nil {
		return
	}
	c.DrainCoordinator.StartBackground()
}

func (c *termDrainCoordinator) Nudge() {
	if c == nil {
		return
	}
	c.DrainCoordinator.Nudge()
}

func (c *termDrainCoordinator) NudgeIfStarted() {
	if c == nil {
		return
	}
	c.DrainCoordinator.NudgeIfStarted()
}

func (c *termDrainCoordinator) StopBackground() {
	if c == nil {
		return
	}
	c.DrainCoordinator.StopBackground()
}

func (c *termDrainCoordinator) SignalHeadlessReady() {
	if c == nil {
		return
	}
	c.DrainCoordinator.SignalHeadlessReady()
}

func (c *termDrainCoordinator) WakeHeadlessDrainer() {
	if c == nil {
		return
	}
	c.DrainCoordinator.WakeHeadlessDrainer()
}

func (c *termDrainCoordinator) EnsureHeadlessDrainer() {
	if c == nil {
		return
	}
	c.DrainCoordinator.EnsureHeadlessDrainer()
}

func (c *termDrainCoordinator) StopHeadlessDrainer() {
	if c == nil {
		return
	}
	c.DrainCoordinator.StopHeadlessDrainer()
}

func (c *termDrainCoordinator) HasPendingOutput() bool {
	return c != nil && c.DrainCoordinator.HasPendingOutput()
}

func (c *termDrainCoordinator) FlushAll(wsTarget string) {
	if c == nil {
		return
	}
	c.DrainCoordinator.FlushAll(wsTarget)
}

func (c *termDrainCoordinator) FlushTarget(target string) {
	if c == nil {
		return
	}
	c.DrainCoordinator.FlushTarget(target)
}

func (c *termDrainCoordinator) collectTargets() []termctrl.DrainTarget {
	if c == nil {
		return nil
	}
	return c.DrainCoordinator.CollectTargets()
}

func (c *termDrainCoordinator) DrainTab(wsID, wsTabID, paneID int, tab *TerminalTab, maxBytes int) (drained int, more bool) {
	if c == nil {
		if tab == nil {
			return 0, false
		}
		return tab.DrainOutput(maxBytes)
	}
	return c.DrainCoordinator.DrainTab(wsID, wsTabID, paneID, toDrainTab(tab), maxBytes)
}

func (c *termDrainCoordinator) DrainReadyTab(tab *TerminalTab) (bool, bool) {
	if c == nil {
		return false, false
	}
	return c.DrainCoordinator.DrainReadyTab(toDrainTab(tab))
}

func (c *termDrainCoordinator) FlushTab(tab *TerminalTab) {
	if c == nil {
		return
	}
	c.DrainCoordinator.FlushTab(toDrainTab(tab))
}

func (c *termDrainCoordinator) DrainAll(maxBytesPerTab int) bool {
	if c == nil {
		return false
	}
	return c.DrainCoordinator.DrainAll(maxBytesPerTab)
}

// SetUIAttached tells the WorkspaceManager whether an interactive TUI event
// loop is actively rendering visible terminals. When true, visible terminals
// are drained inline during frame rendering (zero VTMu contention) while
// hidden/background terminals are consumed by the background drain loop without
// triggering foreground UI Notify().
func (m *WorkspaceManager) SetUIAttached(attached bool) {
	if m == nil {
		return
	}
	m.termDrain.SetUIAttached(attached)
}

// PublishPaneOutput emits a coalesced pane.output mux event for a terminal pane.
func (m *WorkspaceManager) PublishPaneOutput(wsID, wsTabID, paneID int) {
	if m == nil {
		return
	}
	m.publishEvent(termctrl.PaneOutputEvent(wsID, wsTabID, paneID))
}

func (m *WorkspaceManager) emitTermOutput() {
	if m.onTermOutput != nil {
		m.onTermOutput()
		return
	}
	m.emitChange()
}

// DrainTerminalTab consumes up to maxBytes of buffered output for tab, feeds it
// into VT under tab.VTMu, and publishes a coalesced pane.output event if bytes
// were drained. It never triggers foreground UI Notify().
func (m *WorkspaceManager) DrainTerminalTab(wsID, wsTabID, paneID int, tab *TerminalTab, maxBytes int) (drained int, more bool) {
	if m == nil {
		return 0, false
	}
	return m.termDrain.DrainTab(wsID, wsTabID, paneID, tab, maxBytes)
}

// DrainReadyTab publishes output without triggering a session snapshot or
// daemon state update for every write.
func (m *WorkspaceManager) DrainReadyTab(tab *TerminalTab) (bool, bool) {
	if m == nil {
		return false, false
	}
	return m.termDrain.DrainReadyTab(tab)
}

// FlushTerminalTab drains all currently buffered PTY output for tab.
func (m *WorkspaceManager) FlushTerminalTab(tab *TerminalTab) {
	if m == nil {
		return
	}
	m.termDrain.FlushTab(tab)
}

// DrainAllTerminals drains up to maxBytesPerTab of coalesced PTY output across
// every live terminal tab and reports whether any tab still has buffered bytes.
func (m *WorkspaceManager) DrainAllTerminals(maxBytesPerTab int) bool {
	if m == nil {
		return false
	}
	return m.termDrain.DrainAll(maxBytesPerTab)
}
