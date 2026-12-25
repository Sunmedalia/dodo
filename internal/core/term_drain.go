package core

import (
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/core/events"
)

const (
	// TermDrainBudgetBytes bounds how much PTY output is fed into a single
	// terminal VT per frame or background drain slice so heavy output bursts
	// cannot starve UI rendering or lock other consumers out of tab.VTMu.
	TermDrainBudgetBytes = 64 * 1024

	// maxTermFlushChunks caps on-demand synchronous drains (for mux capture /
	// wait / info) at 1 MiB per call.
	maxTermFlushChunks = 16

	// maxRPCPreReadDrainBatches bounds synchronous RPC pre-read draining
	// (2 * 64 KiB = 128 KiB max per pane) so high-throughput PTY floods cannot
	// starve m.mu or stutter TUI rendering.
	maxRPCPreReadDrainBatches = 2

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

type pendingDrainTarget struct {
	wsID    int
	wsTabID int
	paneID  int
	tab     *TerminalTab
}

// termDrainCoordinator owns PTY output draining across both UI-attached
// (visible-inline + background-hidden) and headless modes.
type termDrainCoordinator struct {
	m *WorkspaceManager

	uiAttached    atomic.Bool
	drainOnce     sync.Once
	drainStopOnce sync.Once
	drainStarted  atomic.Bool
	drainClosed   atomic.Bool
	drainCh       chan struct{}
	drainStop     chan struct{}
	drainDone     chan struct{}

	dirtyMu   sync.Mutex
	dirtyTabs map[*TerminalTab]struct{}
	dirtyScan atomic.Bool

	headlessOnce sync.Once
	headlessCh   chan struct{}
	headlessStop chan struct{}
	headlessDone chan struct{}
}

func newTermDrainCoordinator(m *WorkspaceManager) *termDrainCoordinator {
	return &termDrainCoordinator{
		m:            m,
		drainCh:      make(chan struct{}, 1),
		drainStop:    make(chan struct{}),
		drainDone:    make(chan struct{}),
		dirtyTabs:    make(map[*TerminalTab]struct{}),
		headlessCh:   make(chan struct{}, 1),
		headlessStop: make(chan struct{}),
		headlessDone: make(chan struct{}),
	}
}

func (c *termDrainCoordinator) UIAttached() bool {
	return c != nil && c.uiAttached.Load()
}

func (c *termDrainCoordinator) Closed() bool {
	return c == nil || c.drainClosed.Load()
}

func (c *termDrainCoordinator) SetUIAttached(attached bool) {
	if c == nil {
		return
	}
	prev := c.uiAttached.Swap(attached)
	if prev && !attached {
		c.dirtyScan.Store(true)
		c.Nudge()
	}
}

func (c *termDrainCoordinator) MarkDirty(tab *TerminalTab) {
	if c == nil || tab == nil {
		return
	}
	c.dirtyMu.Lock()
	if c.dirtyTabs == nil {
		c.dirtyTabs = make(map[*TerminalTab]struct{})
	}
	c.dirtyTabs[tab] = struct{}{}
	c.dirtyMu.Unlock()
}

func (c *termDrainCoordinator) OnDataReady(wsID, paneID int, tab *TerminalTab) {
	if c == nil || c.m == nil {
		return
	}
	// Mark dirty before visibility checks so if a visible terminal switches to
	// hidden/background before the next UI frame drains it, the background
	// worker already tracks it without a full workspace scan.
	c.MarkDirty(tab)
	// Ensure the background drain worker is running as soon as any session
	// emits output, so if a visible terminal switches to hidden/background
	// before the next UI frame drains it, emitChange()'s nudge always wakes
	// the worker instead of letting the 512 KiB buffer stall.
	c.StartBackground()

	m := c.m
	m.mu.RLock()
	visible := false
	if c.uiAttached.Load() {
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
	c.Nudge()
}

func (c *termDrainCoordinator) OnDataReadyLocked(ws *Workspace, p *Pane, tab *TerminalTab) {
	if c == nil || c.m == nil {
		return
	}
	c.MarkDirty(tab)
	c.StartBackground()
	if c.uiAttached.Load() && c.m.isTabVisibleLocked(ws, p, tab) {
		c.m.emitTermOutput()
		return
	}
	c.Nudge()
}

func (c *termDrainCoordinator) StartBackground() {
	if c == nil {
		return
	}
	c.drainOnce.Do(func() {
		c.drainStarted.Store(true)
		go c.runBackground()
	})
}

func (c *termDrainCoordinator) Nudge() {
	if c == nil || c.drainClosed.Load() {
		return
	}
	c.StartBackground()
	select {
	case c.drainCh <- struct{}{}:
	default:
	}
}

func (c *termDrainCoordinator) NudgeIfStarted() {
	if c == nil || !c.drainStarted.Load() || c.drainClosed.Load() {
		return
	}
	select {
	case c.drainCh <- struct{}{}:
	default:
	}
}

func (c *termDrainCoordinator) StopBackground() {
	if c == nil {
		return
	}
	c.drainClosed.Store(true)
	c.drainStopOnce.Do(func() {
		close(c.drainStop)
	})
	if c.drainStarted.Load() {
		<-c.drainDone
	}
}

func (c *termDrainCoordinator) SignalHeadlessReady() {
	if c == nil || c.m == nil || c.m.closed.Load() {
		return
	}
	c.m.cbMu.RLock()
	fn := c.m.onTermDataReady
	c.m.cbMu.RUnlock()
	if fn != nil {
		fn(nil)
		return
	}
	c.WakeHeadlessDrainer()
}

func (c *termDrainCoordinator) WakeHeadlessDrainer() {
	if c == nil || c.m == nil || c.m.closed.Load() {
		return
	}
	c.EnsureHeadlessDrainer()
	select {
	case c.headlessCh <- struct{}{}:
	default:
	}
}

func (c *termDrainCoordinator) EnsureHeadlessDrainer() {
	if c == nil {
		return
	}
	c.headlessOnce.Do(func() {
		go func() {
			defer close(c.headlessDone)
			for {
				select {
				case <-c.headlessStop:
					return
				case <-c.headlessCh:
					for !c.m.closed.Load() {
						// If an external UI loop took ownership, stop draining in background.
						c.m.cbMu.RLock()
						hasExternal := c.m.onTermDataReady != nil
						c.m.cbMu.RUnlock()
						if hasExternal {
							break
						}
						if !c.DrainAll(DefaultTerminalDrainBytes) {
							break
						}
					}
				}
			}
		}()
	})
}

func (c *termDrainCoordinator) StopHeadlessDrainer() {
	if c == nil {
		return
	}
	close(c.headlessStop)
	// Ensure headlessOnce won't spawn a new goroutine after Close, and wait if it did.
	drainerStarted := true
	c.headlessOnce.Do(func() { drainerStarted = false })
	if drainerStarted {
		<-c.headlessDone
	}
}

func (c *termDrainCoordinator) HasPendingOutput() bool {
	if c == nil || c.m == nil {
		return false
	}
	c.m.mu.RLock()
	var tabs []*TerminalTab
	for _, ws := range c.m.workspaces {
		for _, p := range ws.Panes {
			tabs = append(tabs, p.Terms...)
		}
	}
	c.m.mu.RUnlock()
	for _, tab := range tabs {
		tab.VTMu.Lock()
		sess := tab.Session
		tab.VTMu.Unlock()
		if sess != nil && sess.HasPendingOutput() {
			return true
		}
	}
	return false
}

// FlushAll drains pending PTY output across all terminal tabs (optionally
// filtered to a single workspace target) WITHOUT holding m.mu.
func (c *termDrainCoordinator) FlushAll(wsTarget string) {
	if c == nil || c.m == nil {
		return
	}
	m := c.m
	m.mu.RLock()
	var tabs []*TerminalTab
	var filterWS *Workspace
	if wsTarget != "" {
		filterWS = m.mux().findWorkspaceByTargetLocked(wsTarget)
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
	for _, t := range tabs {
		t.VTMu.Lock()
		t.FlushOutputLocked(TermDrainBudgetBytes, maxRPCPreReadDrainBatches)
		t.VTMu.Unlock()
	}
}

// FlushTarget drains pending PTY output for the resolved terminal target
// WITHOUT holding m.mu, capped at maxRPCPreReadDrainBatches so continuous PTY
// floods cannot starve CapturePaneDomain or UI rendering.
func (c *termDrainCoordinator) FlushTarget(target string) {
	if c == nil || c.m == nil {
		return
	}
	m := c.m
	m.mu.RLock()
	ws, p, err := m.mux().resolveTargetLocked(target)
	var tab *TerminalTab
	wsID, wsTabID, paneID := 0, 0, 0
	if err == nil && p != nil && p.Kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil && t.Session != nil && t.Session.HasPendingOutput() {
			tab = t
			if ws != nil {
				wsID = ws.ID
			}
			if p.tab != nil {
				wsTabID = p.tab.ID
			}
			paneID = p.ID
		}
	}
	m.mu.RUnlock()
	if tab == nil {
		return
	}
	tab.VTMu.Lock()
	drained, more := tab.FlushOutputLocked(TermDrainBudgetBytes, maxRPCPreReadDrainBatches)
	tab.VTMu.Unlock()
	if drained > 0 {
		m.PublishPaneOutput(wsID, wsTabID, paneID)
		m.emitChange()
	}
	if more {
		c.SignalHeadlessReady()
	}
}

func (c *termDrainCoordinator) runBackground() {
	defer close(c.drainDone)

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
		if c.uiAttached.Load() {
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
		targets := c.collectTargets()
		anyMore := false
		for _, item := range targets {
			select {
			case <-c.drainStop:
				return
			default:
			}
			_, more := c.DrainTab(item.wsID, item.wsTabID, item.paneID, item.tab, TermDrainBudgetBytes)
			if more {
				c.MarkDirty(item.tab)
				anyMore = true
			}
		}
		if anyMore {
			armPace()
		}
	}

	for {
		select {
		case <-c.drainStop:
			return
		case <-c.drainCh:
			drainOnce()
		case <-paceTimer.C:
			paceArmed = false
			drainOnce()
		}
	}
}

func (c *termDrainCoordinator) collectTargets() []pendingDrainTarget {
	uiAttached := c.uiAttached.Load()
	m := c.m

	if c.dirtyScan.Swap(false) {
		c.dirtyMu.Lock()
		clear(c.dirtyTabs)
		c.dirtyMu.Unlock()

		m.mu.RLock()
		var targets []pendingDrainTarget
		var requeue []*TerminalTab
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
					targets = append(targets, pendingDrainTarget{
						wsID:    ws.ID,
						wsTabID: wsTabID,
						paneID:  p.ID,
						tab:     tab,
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
					targets = append(targets, pendingDrainTarget{
						wsID:   ws.ID,
						paneID: fp.ID,
						tab:    tab,
					})
				}
			}
		}
		m.mu.RUnlock()
		c.requeueDirty(requeue)
		return targets
	}

	c.dirtyMu.Lock()
	if len(c.dirtyTabs) == 0 {
		c.dirtyMu.Unlock()
		return nil
	}
	dirty := make([]*TerminalTab, 0, len(c.dirtyTabs))
	for tab := range c.dirtyTabs {
		dirty = append(dirty, tab)
	}
	clear(c.dirtyTabs)
	c.dirtyMu.Unlock()

	m.mu.RLock()
	var targets []pendingDrainTarget
	var requeue []*TerminalTab
	for _, tab := range dirty {
		if tab == nil {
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
		targets = append(targets, pendingDrainTarget{
			wsID:    ws.ID,
			wsTabID: wsTabID,
			paneID:  p.ID,
			tab:     tab,
		})
	}
	m.mu.RUnlock()

	c.requeueDirty(requeue)
	return targets
}

func (c *termDrainCoordinator) requeueDirty(tabs []*TerminalTab) {
	if len(tabs) == 0 {
		return
	}
	c.dirtyMu.Lock()
	if c.dirtyTabs == nil {
		c.dirtyTabs = make(map[*TerminalTab]struct{}, len(tabs))
	}
	for _, tab := range tabs {
		c.dirtyTabs[tab] = struct{}{}
	}
	c.dirtyMu.Unlock()
}

func (c *termDrainCoordinator) DrainTab(wsID, wsTabID, paneID int, tab *TerminalTab, maxBytes int) (drained int, more bool) {
	if tab == nil {
		return 0, false
	}
	tab.VTMu.Lock()
	drained, more = tab.DrainOutputLocked(maxBytes)
	tab.VTMu.Unlock()
	if drained > 0 && c != nil && c.m != nil {
		c.m.PublishPaneOutput(wsID, wsTabID, paneID)
	}
	return drained, more
}

func (c *termDrainCoordinator) DrainReadyTab(tab *TerminalTab) (bool, bool) {
	if tab == nil {
		return false, false
	}
	n, more := c.DrainTab(tab.wsID, tab.wsTabID, tab.paneID, tab, TermDrainBudgetBytes)
	return n > 0, more
}

func (c *termDrainCoordinator) drainTabSimple(tab *TerminalTab, maxBytes int) (drained bool, more bool) {
	if tab == nil {
		return false, false
	}
	if maxBytes <= 0 {
		maxBytes = DefaultTerminalDrainBytes
	}
	tab.VTMu.Lock()
	n, more := tab.DrainOutputLocked(maxBytes)
	tab.VTMu.Unlock()
	if n > 0 && c != nil && c.m != nil {
		c.m.publishEvent(events.Event{
			Type:        "pane.output",
			WorkspaceID: tab.wsID,
			TabID:       tab.wsTabID,
			PaneID:      tab.paneID,
		})
		c.m.emitChange()
		return true, more
	}
	return false, more
}

func (c *termDrainCoordinator) FlushTab(tab *TerminalTab) {
	if tab == nil {
		return
	}
	for {
		_, more := c.drainTabSimple(tab, DefaultTerminalDrainBytes)
		if !more {
			return
		}
	}
}

func (c *termDrainCoordinator) DrainAll(maxBytesPerTab int) bool {
	if c == nil || c.m == nil {
		return false
	}
	if maxBytesPerTab <= 0 {
		maxBytesPerTab = DefaultTerminalDrainBytes
	}
	c.m.mu.RLock()
	var tabs []*TerminalTab
	for _, ws := range c.m.workspaces {
		for _, p := range ws.Panes {
			tabs = append(tabs, p.Terms...)
		}
	}
	c.m.mu.RUnlock()

	anyMore := false
	for _, tab := range tabs {
		_, more := c.drainTabSimple(tab, maxBytesPerTab)
		if more {
			anyMore = true
		}
	}
	return anyMore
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
	m.publishEvent(events.Event{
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
