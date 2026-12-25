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
