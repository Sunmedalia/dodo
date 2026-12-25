package core

import (
	"time"

	"dodo/internal/core/events"
)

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
