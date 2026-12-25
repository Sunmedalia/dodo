package termctrl

import (
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/core/events"
)

const (
	bgDrainHeadlessInterval = 5 * time.Millisecond
	bgDrainAttachedInterval = 30 * time.Millisecond
)

// DrainTab is the minimal tab surface needed by DrainCoordinator so it can
// drain buffered PTY output strictly under each tab's VTMu without holding any
// workspace lock. Implementations must be comparable (pointer types).
type DrainTab interface {
	DrainOutput(maxBytes int) (drained int, more bool)
	FlushOutput(chunkBytes, maxChunks int) (total int, more bool)
	HasPendingOutput() bool
	TabScope() (wsID, wsTabID, paneID int)
}

// DrainTarget binds a pending terminal tab to its workspace/tab/pane routing IDs.
type DrainTarget struct {
	WorkspaceID int
	TabID       int
	PaneID      int
	Tab         DrainTab
}

// DrainHost decouples DrainCoordinator from WorkspaceManager and its internal
// locks. Implementations acquire workspace locks ONLY inside these methods, and
// DrainCoordinator GUARANTEES it never invokes any DrainHost method while
// holding any tab's VTMu lock.
type DrainHost interface {
	IsClosed() bool
	IsTabVisible(wsID, paneID int, tab DrainTab) bool
	EmitTermOutput()
	EmitChange()
	PublishPaneOutput(wsID, wsTabID, paneID int)
	HasExternalDataReadyHandler() bool
	NotifyExternalDataReady() bool
	AllTerminalTabs() []DrainTab
	PendingTerminalTabs(wsTarget string) []DrainTab
	ResolvePendingTarget(target string) (DrainTarget, bool)
	CollectAllPendingTargets(uiAttached bool) (targets []DrainTarget, requeue []DrainTab)
	CollectDirtyTargets(dirty []DrainTab, uiAttached bool) (targets []DrainTarget, requeue []DrainTab)
}

// PaneOutputEvent builds the canonical coalesced pane.output domain event.
func PaneOutputEvent(wsID, wsTabID, paneID int) events.Event {
	return events.Event{
		Type:        "pane.output",
		WorkspaceID: wsID,
		TabID:       wsTabID,
		PaneID:      paneID,
	}
}

// DrainCoordinator owns PTY output draining across both UI-attached
// (visible-inline + background-hidden) and headless modes.
type DrainCoordinator struct {
	host DrainHost

	uiAttached    atomic.Bool
	drainOnce     sync.Once
	drainStopOnce sync.Once
	drainStarted  atomic.Bool
	drainClosed   atomic.Bool
	drainCh       chan struct{}
	drainStop     chan struct{}
	drainDone     chan struct{}

	dirtyMu   sync.Mutex
	dirtyTabs map[DrainTab]struct{}
	dirtyScan atomic.Bool

	headlessOnce     sync.Once
	headlessStopOnce sync.Once
	headlessCh       chan struct{}
	headlessStop     chan struct{}
	headlessDone     chan struct{}
}

// NewDrainCoordinator constructs a DrainCoordinator backed by host.
func NewDrainCoordinator(host DrainHost) *DrainCoordinator {
	return &DrainCoordinator{
		host:         host,
		drainCh:      make(chan struct{}, 1),
		drainStop:    make(chan struct{}),
		drainDone:    make(chan struct{}),
		dirtyTabs:    make(map[DrainTab]struct{}),
		headlessCh:   make(chan struct{}, 1),
		headlessStop: make(chan struct{}),
		headlessDone: make(chan struct{}),
	}
}

// UIAttached reports whether an interactive UI loop owns visible-tab draining.
func (c *DrainCoordinator) UIAttached() bool {
	return c != nil && c.uiAttached.Load()
}

// Closed reports whether background draining has been stopped.
func (c *DrainCoordinator) Closed() bool {
	return c == nil || c.drainClosed.Load()
}

// SetUIAttached toggles interactive UI attachment. Transitioning from attached
// to detached schedules a full dirty scan so background draining picks up any
// previously visible tabs with pending output.
func (c *DrainCoordinator) SetUIAttached(attached bool) {
	if c == nil {
		return
	}
	prev := c.uiAttached.Swap(attached)
	if prev && !attached {
		c.dirtyScan.Store(true)
		c.Nudge()
	}
}

// MarkDirty records tab as having pending PTY output for the background worker.
func (c *DrainCoordinator) MarkDirty(tab DrainTab) {
	if c == nil || tab == nil {
		return
	}
	c.dirtyMu.Lock()
	if c.dirtyTabs == nil {
		c.dirtyTabs = make(map[DrainTab]struct{})
	}
	c.dirtyTabs[tab] = struct{}{}
	c.dirtyMu.Unlock()
}

// OnDataReady handles a PTY read notification outside any workspace or VT lock.
func (c *DrainCoordinator) OnDataReady(wsID, paneID int, tab DrainTab) {
	if c == nil || c.host == nil {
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

	visible := false
	if c.uiAttached.Load() {
		visible = c.host.IsTabVisible(wsID, paneID, tab)
	}
	if visible {
		c.host.EmitTermOutput()
		return
	}
	c.Nudge()
}

// OnDataReadyWithVisibility handles a PTY readiness signal when the caller has
// already evaluated visibility under its own lock, avoiding re-entering host
// lock methods.
func (c *DrainCoordinator) OnDataReadyWithVisibility(tab DrainTab, visible bool) {
	if c == nil || c.host == nil {
		return
	}
	c.MarkDirty(tab)
	c.StartBackground()
	if visible {
		c.host.EmitTermOutput()
		return
	}
	c.Nudge()
}

// StartBackground lazily starts the background drain worker goroutine.
func (c *DrainCoordinator) StartBackground() {
	if c == nil {
		return
	}
	c.drainOnce.Do(func() {
		c.drainStarted.Store(true)
		go c.runBackground()
	})
}

// Nudge starts (if needed) and wakes the background drain worker.
func (c *DrainCoordinator) Nudge() {
	if c == nil || c.drainClosed.Load() {
		return
	}
	c.StartBackground()
	select {
	case c.drainCh <- struct{}{}:
	default:
	}
}

// NudgeIfStarted wakes the background drain worker only if it is already running.
func (c *DrainCoordinator) NudgeIfStarted() {
	if c == nil || !c.drainStarted.Load() || c.drainClosed.Load() {
		return
	}
	select {
	case c.drainCh <- struct{}{}:
	default:
	}
}

// StopBackground shuts down the background drain worker and waits for exit.
func (c *DrainCoordinator) StopBackground() {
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

// SignalHeadlessReady wakes an external UI data-ready callback if installed,
// otherwise waking the built-in headless background drainer.
func (c *DrainCoordinator) SignalHeadlessReady() {
	if c == nil || c.host == nil || c.host.IsClosed() {
		return
	}
	if c.host.NotifyExternalDataReady() {
		return
	}
	c.WakeHeadlessDrainer()
}

// WakeHeadlessDrainer ensures the headless drainer goroutine is running and
// nudges it to drain pending output.
func (c *DrainCoordinator) WakeHeadlessDrainer() {
	if c == nil || c.host == nil || c.host.IsClosed() {
		return
	}
	c.EnsureHeadlessDrainer()
	select {
	case c.headlessCh <- struct{}{}:
	default:
	}
}

// EnsureHeadlessDrainer lazily launches the headless background drainer goroutine.
func (c *DrainCoordinator) EnsureHeadlessDrainer() {
	if c == nil || c.host == nil {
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
					for !c.host.IsClosed() {
						// If an external UI loop took ownership, stop draining in background.
						if c.host.HasExternalDataReadyHandler() {
							break
						}
						if !c.DrainAll(DefaultDrainBytes) {
							break
						}
					}
				}
			}
		}()
	})
}

// StopHeadlessDrainer stops the headless drainer goroutine and waits for exit.
func (c *DrainCoordinator) StopHeadlessDrainer() {
	if c == nil {
		return
	}
	c.headlessStopOnce.Do(func() {
		close(c.headlessStop)
	})
	// Ensure headlessOnce won't spawn a new goroutine after Close, and wait if it did.
	drainerStarted := true
	c.headlessOnce.Do(func() { drainerStarted = false })
	if drainerStarted {
		<-c.headlessDone
	}
}
