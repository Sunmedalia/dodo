package clientapp

import (
	"context"
	"strings"
	"time"

	"dodo/internal/appport"
)

const refreshCoalesceWindow = 30 * time.Millisecond

type refreshSignal struct {
	full bool
}

// ApplyEvent processes one EventEnvelope synchronously, updating LastEventSeq
// and refreshing snapshots. Used directly by callers/tests and by the async
// coalescing worker.
func (a *App) ApplyEvent(ctx context.Context, ev appport.EventEnvelope) error {
	needFull, needFocused := a.recordEvent(ev)
	if needFull {
		return a.Refresh(ctx)
	}
	if needFocused {
		return a.RefreshFocused(ctx)
	}
	return nil
}

// recordEvent updates sequence tracking and resync flags under a.mu and reports
// whether a full workspace refresh or focused-pane refresh is needed.
func (a *App) recordEvent(ev appport.EventEnvelope) (needFull bool, needFocused bool) {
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
		a.view.StatusNotice = "Resynced: " + reason
		return true, false
	}

	switch {
	case strings.HasPrefix(ev.Type, "workspace.") ||
		ev.Type == "pane.created" || ev.Type == "pane.closed" || ev.Type == "pane.focused" ||
		ev.Type == "pane.layout" || ev.Type == "tab.created" || ev.Type == "tab.closed" || ev.Type == "tab.switched":
		return true, false
	case ev.Type == "pane.output" || ev.Type == "pane.snapshot" || ev.Type == "pane.exited":
		return false, true
	case strings.HasPrefix(ev.Type, "pane."):
		return true, false
	case strings.HasPrefix(ev.Type, "agent.") ||
		strings.HasPrefix(ev.Type, "review.") ||
		strings.HasPrefix(ev.Type, "task.") ||
		strings.HasPrefix(ev.Type, "run.") ||
		strings.HasPrefix(ev.Type, "gate."):
		return false, true
	}
	return false, false
}

// startAsyncRefreshWorker drains coalesced refresh signals off the UI goroutine
// so slow RPCs never stall keyboard input or rendering.
func (a *App) startAsyncRefreshWorker(ctx context.Context, reqCh <-chan refreshSignal, redrawCh chan<- struct{}) {
	go func() {
		var (
			pendingFull    bool
			pendingFocused bool
			timer          *time.Timer
			timerCh        <-chan time.Time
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
			full := pendingFull
			focused := pendingFocused
			pendingFull = false
			pendingFocused = false
			if full {
				_ = a.Refresh(ctx)
			} else if focused {
				_ = a.RefreshFocused(ctx)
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
			case sig, ok := <-reqCh:
				if !ok {
					return
				}
				if sig.full {
					pendingFull = true
				} else {
					pendingFocused = true
				}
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
func (a *App) startTerminalFollow(ctx context.Context, paneUID string, redrawCh chan<- struct{}) func() {
	if a.client.Terminal == nil || paneUID == "" {
		return func() {}
	}
	ch, cancel, err := a.client.Terminal.FollowPane(ctx, appport.TerminalFollowRequest{
		Target:          paneUID,
		ScrollbackLines: 200,
		ANSI:            true,
		IncludeSnapshot: true,
	})
	if err != nil {
		return func() {}
	}
	go func() {
		for ev := range ch {
			if ev.Type == "pane.snapshot" {
				lines := strings.Split(strings.TrimRight(ev.Text, "\n"), "\n")
				a.mu.Lock()
				if a.terminals == nil {
					a.terminals = make(map[string]appport.TerminalCapture)
				}
				capSnap := a.terminals[paneUID]
				capSnap.PaneUID = paneUID
				capSnap.ANSI = true
				capSnap.Text = ev.Text
				capSnap.Lines = lines
				a.terminals[paneUID] = capSnap
				if a.view.FocusedPaneUID == paneUID {
					a.terminal = capSnap
				}
				a.mu.Unlock()
			} else if ev.Type == "pane.output" && ev.Text != "" {
				added := strings.Split(strings.TrimRight(ev.Text, "\n"), "\n")
				a.mu.Lock()
				if a.terminals == nil {
					a.terminals = make(map[string]appport.TerminalCapture)
				}
				capSnap := a.terminals[paneUID]
				capSnap.PaneUID = paneUID
				capSnap.ANSI = true
				capSnap.Lines = append(capSnap.Lines, added...)
				if len(capSnap.Lines) > 500 {
					capSnap.Lines = capSnap.Lines[len(capSnap.Lines)-500:]
				}
				capSnap.Text = strings.Join(capSnap.Lines, "\n")
				a.terminals[paneUID] = capSnap
				if a.view.FocusedPaneUID == paneUID {
					a.terminal = capSnap
				}
				a.mu.Unlock()
			} else if ev.Type == "pane.exited" {
				a.mu.Lock()
				if a.terminals != nil {
					capSnap := a.terminals[paneUID]
					capSnap.Exited = true
					a.terminals[paneUID] = capSnap
					if a.view.FocusedPaneUID == paneUID {
						a.terminal = capSnap
					}
				}
				a.mu.Unlock()
			}
			select {
			case redrawCh <- struct{}{}:
			default:
			}
		}
	}()
	return cancel
}
