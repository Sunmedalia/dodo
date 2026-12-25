package termctrl

import "time"

// HasPendingOutput reports whether any live terminal tab has buffered PTY output.
func (c *DrainCoordinator) HasPendingOutput() bool {
	if c == nil || c.host == nil {
		return false
	}
	tabs := c.host.AllTerminalTabs()
	for _, tab := range tabs {
		if tab != nil && tab.HasPendingOutput() {
			return true
		}
	}
	return false
}

// FlushAll drains pending PTY output across all terminal tabs (optionally
// filtered to a single workspace target) WITHOUT holding workspace locks.
func (c *DrainCoordinator) FlushAll(wsTarget string) {
	if c == nil || c.host == nil {
		return
	}
	tabs := c.host.PendingTerminalTabs(wsTarget)
	for _, tab := range tabs {
		if tab == nil {
			continue
		}
		tab.FlushOutput(DrainBudgetBytes, MaxRPCPreReadDrainBatches)
	}
}

// FlushTarget drains pending PTY output for the resolved terminal target
// WITHOUT holding workspace locks, capped at MaxRPCPreReadDrainBatches so
// continuous PTY floods cannot starve capture or UI rendering.
func (c *DrainCoordinator) FlushTarget(target string) {
	if c == nil || c.host == nil {
		return
	}
	item, ok := c.host.ResolvePendingTarget(target)
	if !ok || item.Tab == nil {
		return
	}
	drained, more := item.Tab.FlushOutput(DrainBudgetBytes, MaxRPCPreReadDrainBatches)
	if drained > 0 {
		c.host.PublishPaneOutput(item.WorkspaceID, item.TabID, item.PaneID)
		c.host.EmitChange()
	}
	if more {
		c.SignalHeadlessReady()
	}
}

func (c *DrainCoordinator) runBackground() {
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
		targets := c.CollectTargets()
		anyMore := false
		for _, item := range targets {
			select {
			case <-c.drainStop:
				return
			default:
			}
			_, more := c.DrainTab(item.WorkspaceID, item.TabID, item.PaneID, item.Tab, DrainBudgetBytes)
			if more {
				c.MarkDirty(item.Tab)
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

// CollectTargets returns the current batch of background terminal tabs with
// pending PTY output, requeuing UI-visible tabs so they remain tracked if later
// hidden before the UI renders them.
func (c *DrainCoordinator) CollectTargets() []DrainTarget {
	if c == nil || c.host == nil {
		return nil
	}
	uiAttached := c.uiAttached.Load()

	if c.dirtyScan.Swap(false) {
		c.dirtyMu.Lock()
		clear(c.dirtyTabs)
		c.dirtyMu.Unlock()

		targets, requeue := c.host.CollectAllPendingTargets(uiAttached)
		c.requeueDirty(requeue)
		return targets
	}

	c.dirtyMu.Lock()
	if len(c.dirtyTabs) == 0 {
		c.dirtyMu.Unlock()
		return nil
	}
	dirty := make([]DrainTab, 0, len(c.dirtyTabs))
	for tab := range c.dirtyTabs {
		dirty = append(dirty, tab)
	}
	clear(c.dirtyTabs)
	c.dirtyMu.Unlock()

	targets, requeue := c.host.CollectDirtyTargets(dirty, uiAttached)
	c.requeueDirty(requeue)
	return targets
}

func (c *DrainCoordinator) requeueDirty(tabs []DrainTab) {
	if len(tabs) == 0 {
		return
	}
	c.dirtyMu.Lock()
	if c.dirtyTabs == nil {
		c.dirtyTabs = make(map[DrainTab]struct{}, len(tabs))
	}
	for _, tab := range tabs {
		if tab != nil {
			c.dirtyTabs[tab] = struct{}{}
		}
	}
	c.dirtyMu.Unlock()
}

// DrainTab consumes up to maxBytes of buffered output for tab under VTMu,
// then publishes a coalesced pane.output event outside VTMu if bytes were drained.
func (c *DrainCoordinator) DrainTab(wsID, wsTabID, paneID int, tab DrainTab, maxBytes int) (drained int, more bool) {
	if tab == nil {
		return 0, false
	}
	drained, more = tab.DrainOutput(maxBytes)
	if drained > 0 && c != nil && c.host != nil {
		c.host.PublishPaneOutput(wsID, wsTabID, paneID)
	}
	return drained, more
}

// DrainReadyTab drains one bounded slice for tab using its recorded routing
// scope without triggering a structural change notification.
func (c *DrainCoordinator) DrainReadyTab(tab DrainTab) (bool, bool) {
	if tab == nil {
		return false, false
	}
	wsID, wsTabID, paneID := tab.TabScope()
	n, more := c.DrainTab(wsID, wsTabID, paneID, tab, DrainBudgetBytes)
	return n > 0, more
}

func (c *DrainCoordinator) drainTabSimple(tab DrainTab, maxBytes int) (drained bool, more bool) {
	if tab == nil {
		return false, false
	}
	if maxBytes <= 0 {
		maxBytes = DefaultDrainBytes
	}
	n, more := tab.DrainOutput(maxBytes)
	if n > 0 && c != nil && c.host != nil {
		wsID, wsTabID, paneID := tab.TabScope()
		c.host.PublishPaneOutput(wsID, wsTabID, paneID)
		c.host.EmitChange()
		return true, more
	}
	return false, more
}

// FlushTab drains all currently buffered PTY output for tab in bounded slices.
func (c *DrainCoordinator) FlushTab(tab DrainTab) {
	if tab == nil {
		return
	}
	for {
		_, more := c.drainTabSimple(tab, DefaultDrainBytes)
		if !more {
			return
		}
	}
}

// DrainAll drains up to maxBytesPerTab of coalesced PTY output across every
// live terminal tab and reports whether any tab still has buffered bytes.
func (c *DrainCoordinator) DrainAll(maxBytesPerTab int) bool {
	if c == nil || c.host == nil {
		return false
	}
	if maxBytesPerTab <= 0 {
		maxBytesPerTab = DefaultDrainBytes
	}
	tabs := c.host.AllTerminalTabs()
	anyMore := false
	for _, tab := range tabs {
		_, more := c.drainTabSimple(tab, maxBytesPerTab)
		if more {
			anyMore = true
		}
	}
	return anyMore
}
