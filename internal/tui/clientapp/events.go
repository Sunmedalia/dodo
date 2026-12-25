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

func classifyEventRefresh(ev appport.EventEnvelope, followedPaneUID string) (needFull bool, needFocused bool) {
	switch {
	case strings.HasPrefix(ev.Type, "workspace.") ||
		ev.Type == "pane.created" || ev.Type == "pane.closed" || ev.Type == "pane.focused" ||
		ev.Type == "pane.layout" || ev.Type == "tab.created" || ev.Type == "tab.closed" || ev.Type == "tab.switched":
		return true, false
	case ev.Type == "pane.output":
		if ev.PaneUID != "" && ev.PaneUID == followedPaneUID {
			return false, false
		}
		return false, true
	case ev.Type == "pane.exited":
		return true, false
	case ev.Type == "pane.snapshot":
		return false, true
	case strings.HasPrefix(ev.Type, "pane."):
		return true, false
	case strings.HasPrefix(ev.Type, "agent.") ||
		strings.HasPrefix(ev.Type, "review.") ||
		strings.HasPrefix(ev.Type, "task.") ||
		strings.HasPrefix(ev.Type, "run.") ||
		strings.HasPrefix(ev.Type, "gate.") ||
		strings.HasPrefix(ev.Type, "git.") ||
		strings.HasPrefix(ev.Type, "config.") ||
		strings.HasPrefix(ev.Type, "group."):
		return false, true
	}
	return false, false
}

// startAsyncRefreshWorker drains coalesced refresh signals off the UI goroutine
// so slow RPCs never stall keyboard input or rendering.
func startAsyncRefreshWorker(
	ctx context.Context,
	coalescer *refreshCoalescer,
	refresh func(context.Context) error,
	refreshFocused func(context.Context) error,
	redrawCh chan<- struct{},
	rpcErrCh chan<- error,
) {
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
			if full && refresh != nil {
				err = refresh(ctx)
			} else if focused && refreshFocused != nil {
				err = refreshFocused(ctx)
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
