package clientapp

import (
	"context"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
)

const refreshCoalesceWindow = 30 * time.Millisecond

// refreshCoalescer losslessly merges concurrent refresh requests so a full
// workspace refresh (e.g. resync_required / pane.closed) is never dropped
// during a high-frequency burst of focused pane.output events.
type refreshCoalescer struct {
	mu      sync.Mutex
	full    bool
	focused bool
	wake    chan struct{}
}

func newRefreshCoalescer() *refreshCoalescer {
	return &refreshCoalescer{wake: make(chan struct{}, 1)}
}

func (c *refreshCoalescer) Request(full bool) {
	c.mu.Lock()
	if full {
		c.full = true
	} else {
		c.focused = true
	}
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *refreshCoalescer) Take() (full, focused bool) {
	c.mu.Lock()
	full, focused = c.full, c.focused
	c.full, c.focused = false, false
	c.mu.Unlock()
	return full, focused
}

// ApplyEvent processes one EventEnvelope synchronously, updating LastEventSeq
// and refreshing snapshots. Used directly by callers/tests and by the async
// coalescing worker.
func (a *App) ApplyEvent(ctx context.Context, ev appport.EventEnvelope) error {
	needFull, needFocused, _ := a.recordEvent(ev)
	if needFull {
		return a.Refresh(ctx)
	}
	if needFocused {
		return a.RefreshFocused(ctx)
	}
	return nil
}

// recordEvent updates sequence tracking and resync flags under a.mu and reports
// whether a full workspace refresh, focused-pane refresh, or FollowPane reset is needed.
func (a *App) recordEvent(ev appport.EventEnvelope) (needFull bool, needFocused bool, needFollowReset bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	needResync := ev.ResyncRequired
	daemonChanged := false
	if ev.DaemonID != "" {
		if a.view.DaemonID == "" {
			a.view.DaemonID = ev.DaemonID
		} else if ev.DaemonID != a.view.DaemonID {
			daemonChanged = true
			needResync = true
			a.view.DaemonID = ev.DaemonID
		}
	}
	if daemonChanged || (ev.ResyncRequired && ev.Seq > 0) {
		a.view.LastEventSeq = ev.Seq
	} else if ev.Seq > a.view.LastEventSeq {
		a.view.LastEventSeq = ev.Seq
	}
	if needResync {
		a.view.ResyncCount++
		reason := ev.ResyncReason
		if reason == "" && daemonChanged {
			reason = "daemon_changed"
		}
		a.setToastLocked("Resynced: " + reason)
		return true, false, true
	}

	switch {
	case strings.HasPrefix(ev.Type, "workspace.") ||
		ev.Type == "pane.created" || ev.Type == "pane.closed" || ev.Type == "pane.focused" ||
		ev.Type == "pane.layout" || ev.Type == "tab.created" || ev.Type == "tab.closed" || ev.Type == "tab.switched":
		return true, false, false
	case ev.Type == "pane.output":
		if ev.PaneUID != "" && ev.PaneUID == a.followedPaneUID {
			return false, false, false
		}
		return false, true, false
	case ev.Type == "pane.exited":
		return true, false, false
	case ev.Type == "pane.snapshot":
		return false, true, false
	case strings.HasPrefix(ev.Type, "pane."):
		return true, false, false
	case strings.HasPrefix(ev.Type, "agent.") ||
		strings.HasPrefix(ev.Type, "review.") ||
		strings.HasPrefix(ev.Type, "task.") ||
		strings.HasPrefix(ev.Type, "run.") ||
		strings.HasPrefix(ev.Type, "gate.") ||
		strings.HasPrefix(ev.Type, "git.") ||
		strings.HasPrefix(ev.Type, "config.") ||
		strings.HasPrefix(ev.Type, "group."):
		return false, true, false
	}
	return false, false, false
}

// startAsyncRefreshWorker drains coalesced refresh signals off the UI goroutine
// so slow RPCs never stall keyboard input or rendering.
func (a *App) startAsyncRefreshWorker(ctx context.Context, coalescer *refreshCoalescer, redrawCh chan<- struct{}) {
	a.startAsyncRefreshWorkerWithErrs(ctx, coalescer, redrawCh, nil)
}

func (a *App) startAsyncRefreshWorkerWithErrs(ctx context.Context, coalescer *refreshCoalescer, redrawCh chan<- struct{}, rpcErrCh chan<- error) {
	go func() {
		var (
			timer   *time.Timer
			timerCh <-chan time.Time
		)
		stopTimer := func() {
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer = nil
				timerCh = nil
			}
		}
		defer stopTimer()

		flush := func() {
			full, focused := coalescer.Take()
			var err error
			if full {
				err = a.Refresh(ctx)
			} else if focused {
				err = a.RefreshFocused(ctx)
			}
			if err != nil && ctx.Err() == nil && rpcErrCh != nil && isTransientRPCError(err) {
				select {
				case rpcErrCh <- err:
				default:
				}
			}
			select {
			case redrawCh <- struct{}{}:
			default:
			}
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-coalescer.wake:
				if timer == nil {
					timer = time.NewTimer(refreshCoalesceWindow)
					timerCh = timer.C
				}
			case <-timerCh:
				timer = nil
				timerCh = nil
				flush()
			}
		}
	}()
}

// startTerminalFollow subscribes to live FollowPane output for paneUID and
// updates the client's cached terminal capture off the UI goroutine.
func (a *App) startTerminalFollow(ctx context.Context, paneUID string, redrawCh chan<- struct{}, endedCh chan<- string) (func(), error) {
	if a.client.Terminal == nil || paneUID == "" {
		return nil, appport.NewError(appport.CodeUnavailable, "terminal follow unavailable")
	}
	followCtx, followCancel := context.WithCancel(ctx)
	ch, subCancel, err := a.client.Terminal.FollowPane(followCtx, appport.TerminalFollowRequest{
		Target:          paneUID,
		ScrollbackLines: 200,
		ANSI:            true,
		IncludeSnapshot: true,
	})
	if err != nil {
		followCancel()
		return nil, err
	}
	cancel := func() {
		followCancel()
		if subCancel != nil {
			subCancel()
		}
	}
	go func() {
		defer func() {
			if followCtx.Err() == nil && endedCh != nil {
				select {
				case endedCh <- paneUID:
				default:
				}
			}
		}()
		for {
			select {
			case <-followCtx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				if ev.Type == "pane.snapshot" {
					a.mu.Lock()
					capSnap := a.terminals[paneUID]
					initW, initH := a.desiredTerminalSizeLocked(paneUID)
					vtBuf := a.ensureTerminalVTLocked(paneUID, initW, initH)
					vtBuf.Reset(ev.Text, initW, initH)
					lines, w, h, cx, cy := vtBuf.Snapshot()
					capSnap.PaneUID = paneUID
					capSnap.ANSI = true
					capSnap.Width, capSnap.Height = w, h
					capSnap.CursorX, capSnap.CursorY = cx, cy
					capSnap.CursorVisible = true
					capSnap.Text = strings.Join(lines, "\n")
					capSnap.Lines = lines
					a.terminals[paneUID] = capSnap
					if a.view.FocusedPaneUID == paneUID {
						a.terminal = capSnap
					}
					if a.search.Active && a.search.View == ViewTerminal {
						a.recomputeSearchLocked(true)
					}
					a.mu.Unlock()
				} else if ev.Type == "pane.output" && ev.Text != "" {
					a.mu.Lock()
					capSnap := a.terminals[paneUID]
					initW, initH := a.desiredTerminalSizeLocked(paneUID)
					vtBuf := a.ensureTerminalVTLocked(paneUID, initW, initH)
					if ev.Detail == "append_lines" || !strings.ContainsRune(ev.Text, '\r') {
						vtBuf.FeedLineChunk(ev.Text)
					} else {
						vtBuf.Feed(ev.Text)
					}
					lines, w, h, cx, cy := vtBuf.Snapshot()
					capSnap.PaneUID = paneUID
					capSnap.ANSI = true
					capSnap.Width, capSnap.Height = w, h
					capSnap.CursorX, capSnap.CursorY = cx, cy
					capSnap.CursorVisible = true
					capSnap.Lines = lines
					capSnap.Text = strings.Join(lines, "\n")
					a.terminals[paneUID] = capSnap
					if a.view.FocusedPaneUID == paneUID {
						a.terminal = capSnap
					}
					if a.search.Active && a.search.View == ViewTerminal {
						a.recomputeSearchLocked(true)
					}
					a.mu.Unlock()
				} else if ev.Type == "pane.exited" {
					a.mu.Lock()
					if a.terminals != nil {
						capSnap := a.terminals[paneUID]
						capSnap.Exited = true
						if ev.ExitCode != nil {
							capSnap.ExitCode = *ev.ExitCode
						}
						a.terminals[paneUID] = capSnap
						if a.view.FocusedPaneUID == paneUID {
							a.terminal = capSnap
						}
					}
					if p := a.paneByUIDLocked(paneUID); p != nil {
						p.State = "exited"
						p.Exited = true
					}
					if a.view.FocusedPaneUID == paneUID && a.view.TermFocusMode {
						a.view.TermFocusMode = false
						a.saveViewToFocusedPaneStateLocked()
						a.setPersistentNoticeLocked("Terminal exited — left input mode")
					}
					a.mu.Unlock()
				}
				select {
				case redrawCh <- struct{}{}:
				default:
				}
			}
		}
	}()
	return cancel, nil
}
