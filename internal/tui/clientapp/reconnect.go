package clientapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

const (
	defaultReconnectBase = 250 * time.Millisecond
	defaultReconnectMax  = 5 * time.Second
)

// ConnectionState reports the clientapp's live connection status to the daemon.
type ConnectionState string

const (
	ConnConnected    ConnectionState = "connected"
	ConnReconnecting ConnectionState = "reconnecting"
	ConnDisconnected ConnectionState = "disconnected"
)

// ConnectionStatus captures live connection state, retry count, and last error.
type ConnectionStatus struct {
	State        ConnectionState
	RetryAttempt int
	LastError    string
}

// ConnectionStatus returns a thread-safe snapshot of the live daemon connection state.
func (a *App) ConnectionStatus() ConnectionStatus {
	a.mu.RLock()
	defer a.mu.RUnlock()
	st := a.view.ConnState
	if st == "" {
		st = ConnDisconnected
	}
	return ConnectionStatus{
		State:        st,
		RetryAttempt: a.view.ConnRetryAttempt,
		LastError:    a.view.ConnLastError,
	}
}

func (a *App) setConnectionStatusLocked(state ConnectionState, attempt int, lastErr string) {
	a.view.ConnState = state
	a.view.ConnRetryAttempt = attempt
	a.view.ConnLastError = lastErr
}

// reconnectBackoff computes bounded exponential retry delays.
type reconnectBackoff struct {
	base    time.Duration
	max     time.Duration
	current time.Duration
	attempt int
}

func newReconnectBackoff(base, maxDelay time.Duration) *reconnectBackoff {
	if base <= 0 {
		base = defaultReconnectBase
	}
	if maxDelay <= 0 {
		maxDelay = defaultReconnectMax
	}
	if maxDelay < base {
		maxDelay = base
	}
	return &reconnectBackoff{
		base:    base,
		max:     maxDelay,
		current: base,
	}
}

func (b *reconnectBackoff) Next() (time.Duration, int) {
	delay := b.current
	if delay > b.max {
		delay = b.max
	}
	b.attempt++
	next := b.current * 2
	if next > b.max || next <= 0 {
		next = b.max
	}
	b.current = next
	return delay, b.attempt
}

func (b *reconnectBackoff) Reset() {
	b.current = b.base
	b.attempt = 0
}

// isTransientRPCError reports whether err represents a transient RPC or stream
// outage that should trigger automatic reconnect backoff.
func isTransientRPCError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	switch appport.CodeOf(err) {
	case "", appport.CodeUnavailable, appport.CodeTimeout, appport.CodeInternal:
		return true
	default:
		return false
	}
}

func (a *App) connectionBadgeLocked(th Theme) (string, tcell.Style) {
	switch a.view.ConnState {
	case ConnReconnecting:
		if a.view.ConnRetryAttempt > 0 {
			return fmt.Sprintf(" ◐ reconnecting #%d ", a.view.ConnRetryAttempt), th.ConnReconnecting
		}
		return " ◐ reconnecting ", th.ConnReconnecting
	case ConnDisconnected:
		return " ○ disconnected ", th.ConnDisconnected
	default:
		return " ● connected ", th.ConnConnected
	}
}

func (a *App) drawConnectionBanner(y, w int, th Theme) {
	if a.screen == nil || y < 0 || w <= 0 {
		return
	}
	a.mu.RLock()
	st := a.view.ConnState
	attempt := a.view.ConnRetryAttempt
	lastErr := a.view.ConnLastError
	a.mu.RUnlock()

	switch st {
	case ConnReconnecting:
		fillRow(a.screen, y, w, th.ConnBannerWarn)
		msg := fmt.Sprintf(" Reconnecting to daemon (attempt #%d)...", max(1, attempt))
		if lastErr != "" {
			msg += " " + oneLinePreview(lastErr, max(16, w-len(msg)-2))
		}
		drawClippedText(a.screen, 0, y, w, msg, th.ConnBannerWarn)
	case ConnDisconnected:
		fillRow(a.screen, y, w, th.ConnBannerError)
		msg := " Disconnected from daemon"
		if lastErr != "" {
			msg += ": " + oneLinePreview(lastErr, max(16, w-len(msg)-18))
		}
		msg += " · Ctrl+R:retry"
		drawClippedText(a.screen, 0, y, w, msg, th.ConnBannerError)
	default:
		rule := strings.Repeat("─", w)
		drawClippedText(a.screen, 0, y, w, rule, th.Divider)
	}
}

// ResyncPreservingLocalState performs a full snapshot refresh after reconnect or
// daemon restart while strictly preserving client-local draft text, focus, view mode,
// and scroll offsets.
func (a *App) ResyncPreservingLocalState(ctx context.Context) error {
	a.mu.RLock()
	savedDraft := a.view.DraftText
	savedCursor := a.draftInput.Cursor()
	savedView := a.view.ActiveView
	savedWS := a.view.FocusedWorkspaceID
	savedTab := a.view.FocusedTabID
	savedPane := a.view.FocusedPaneUID
	savedScroll := a.view.ScrollOffset
	savedTermScroll := a.view.TermScrollOffset
	savedTermSel := a.view.TermSelectedLine
	savedReviewScroll := a.reviewScroll
	a.mu.RUnlock()

	if err := a.Refresh(ctx); err != nil {
		return err
	}

	a.mu.Lock()
	// Restore local draft text & cursor without disturbing unchanged edits.
	if a.draftInput.Value() != savedDraft {
		a.draftInput.SetValue(savedDraft)
	}
	_ = savedCursor
	a.view.DraftText = savedDraft
	a.view.ActiveView = savedView
	// Preserve focus & scroll when the workspace/pane still exists after resync.
	if savedWS != 0 && a.view.FocusedWorkspaceID == savedWS {
		if savedTab != 0 {
			for _, ws := range a.workspace.Workspaces {
				if ws.ID == savedWS {
					for _, tab := range ws.Tabs {
						if tab.ID == savedTab {
							a.view.FocusedTabID = savedTab
							break
						}
					}
					break
				}
			}
		}
	}
	if savedPane != "" && a.view.FocusedPaneUID == savedPane {
		a.view.ScrollOffset = savedScroll
		a.view.TermScrollOffset = savedTermScroll
		a.view.TermSelectedLine = savedTermSel
	}
	if a.reviewScroll == 0 && savedReviewScroll > 0 {
		a.reviewScroll = savedReviewScroll
	}
	a.saveViewToFocusedPaneStateLocked()
	clear(a.termSyncedSizes)
	a.view.ResyncCount++
	a.setConnectionStatusLocked(ConnConnected, 0, "")
	a.lastErr = ""
	a.mu.Unlock()
	return nil
}

// runEventLoop drives the interactive TUI loop with automatic reconnect backoff,
// full snapshot resync on recovery, and FollowPane re-subscription.
func (a *App) runEventLoop(ctx context.Context) error {
	if a.screen == nil {
		return appport.NewError(appport.CodeInvalidArgument, "screen is required")
	}
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	coalescer := newRefreshCoalescer()
	redrawCh := make(chan struct{}, 4)
	followEndedCh := make(chan string, 4)
	rpcErrCh := make(chan error, 4)
	toastWake := make(chan struct{}, 1)

	a.mu.Lock()
	a.toastTimerWake = toastWake
	baseDelay := a.reconnectBaseDelay
	maxDelay := a.reconnectMaxDelay
	maxAttempts := a.maxReconnectAttempts
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.toastTimerWake == toastWake {
			a.toastTimerWake = nil
		}
		a.mu.Unlock()
	}()

	a.startAsyncRefreshWorkerWithErrs(runCtx, coalescer, redrawCh, rpcErrCh)
	a.startTerminalResizeWorker(runCtx)

	if err := a.Refresh(runCtx); err != nil {
		a.mu.Lock()
		a.setConnectionStatusLocked(ConnDisconnected, 0, err.Error())
		a.mu.Unlock()
		return err
	}
	a.Draw()

	requestRefresh := func(full bool) {
		coalescer.Request(full)
	}

	backoff := newReconnectBackoff(baseDelay, maxDelay)
	var (
		evCh            <-chan appport.EventEnvelope
		unsub           func()
		followCancel    func()
		followedPaneUID string
		reconnectTimer  *time.Timer
		reconnectCh     <-chan time.Time
		toastTimer      *time.Timer
		toastCh         <-chan time.Time
		needReconnect   bool
	)

	stopTimer := func(t **time.Timer, ch *<-chan time.Time) {
		if *t != nil {
			if !(*t).Stop() {
				select {
				case <-(*t).C:
				default:
				}
			}
			*t = nil
			*ch = nil
		}
	}

	armToastTimer := func() {
		a.mu.RLock()
		until := a.toastUntil
		a.mu.RUnlock()
		stopTimer(&toastTimer, &toastCh)
		if until.IsZero() {
			return
		}
		wait := time.Until(until)
		if wait <= 0 {
			wait = time.Millisecond
		}
		toastTimer = time.NewTimer(wait)
		toastCh = toastTimer.C
	}

	stopFollow := func() {
		if followCancel != nil {
			followCancel()
			followCancel = nil
		}
		followedPaneUID = ""
		a.mu.Lock()
		a.followedPaneUID = ""
		a.mu.Unlock()
	}

	syncFollow := func() {
		a.mu.RLock()
		view := a.view
		p := a.paneByUIDLocked(view.FocusedPaneUID)
		termExited := false
		if p != nil {
			termExited = p.Exited || p.State == "exited" || a.terminals[p.UID].Exited
		}
		reconnecting := view.ConnState == ConnReconnecting || view.ConnState == ConnDisconnected
		a.mu.RUnlock()
		if reconnecting {
			return
		}
		wantUID := ""
		if p != nil && p.Kind == "terminal" && !termExited && (view.ActiveView == ViewTerminal || view.ActiveView == ViewWorkbench) {
			wantUID = p.UID
		}
		if wantUID == followedPaneUID {
			return
		}
		stopFollow()
		if wantUID != "" {
			if cancel, ok := a.startTerminalFollow(runCtx, wantUID, redrawCh, followEndedCh); ok {
				followCancel = cancel
				followedPaneUID = wantUID
				a.mu.Lock()
				a.followedPaneUID = wantUID
				a.mu.Unlock()
			}
		}
	}

	defer func() {
		stopTimer(&reconnectTimer, &reconnectCh)
		stopTimer(&toastTimer, &toastCh)
		stopFollow()
		if unsub != nil {
			unsub()
		}
	}()

	scheduleReconnect := func(err error) {
		if unsub != nil {
			unsub()
			unsub = nil
		}
		evCh = nil
		stopFollow()

		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		// Non-transient errors (e.g. unauthorized/unsupported) transition straight to Disconnected.
		if err != nil && !isTransientRPCError(err) {
			needReconnect = false
			stopTimer(&reconnectTimer, &reconnectCh)
			a.mu.Lock()
			a.setConnectionStatusLocked(ConnDisconnected, backoff.attempt, errMsg)
			a.lastErr = errMsg
			a.mu.Unlock()
			return
		}
		if maxAttempts > 0 && backoff.attempt >= maxAttempts {
			needReconnect = false
			stopTimer(&reconnectTimer, &reconnectCh)
			a.mu.Lock()
			a.setConnectionStatusLocked(ConnDisconnected, backoff.attempt, errMsg)
			a.lastErr = errMsg
			a.mu.Unlock()
			return
		}

		needReconnect = true
		delay, attempt := backoff.Next()
		a.mu.Lock()
		a.setConnectionStatusLocked(ConnReconnecting, attempt, errMsg)
		a.view.StatusNotice = fmt.Sprintf("Reconnecting (attempt #%d)...", attempt)
		a.toastUntil = time.Time{}
		if errMsg != "" {
			a.lastErr = errMsg
		}
		a.mu.Unlock()

		stopTimer(&reconnectTimer, &reconnectCh)
		reconnectTimer = time.NewTimer(delay)
		reconnectCh = reconnectTimer.C
	}

	connectAndResync := func(isRecovery bool) bool {
		// 1. Re-subscribe event stream first (when available) so events emitted during resync are buffered.
		var nextEvCh <-chan appport.EventEnvelope
		var nextUnsub func()
		if a.client.Events != nil {
			vs := a.ViewState()
			ch, cancel, err := a.client.Events.SubscribeEvents(runCtx, appport.SubscribeRequest{
				SinceSeq:         vs.LastEventSeq,
				ExpectedDaemonID: vs.DaemonID,
				Replay:           true,
			})
			if err != nil {
				scheduleReconnect(err)
				return false
			}
			nextEvCh = ch
			nextUnsub = cancel
		}

		// 2. On recovery, perform full snapshot resync while preserving client-local state.
		if isRecovery {
			if err := a.ResyncPreservingLocalState(runCtx); err != nil {
				if nextUnsub != nil {
					nextUnsub()
				}
				scheduleReconnect(err)
				return false
			}
		}

		evCh = nextEvCh
		unsub = nextUnsub
		backoff.Reset()
		needReconnect = false
		if isRecovery {
			stopFollow()
			a.mu.Lock()
			a.setConnectionStatusLocked(ConnConnected, 0, "")
			a.setToastLocked("Reconnected")
			a.lastErr = ""
			a.mu.Unlock()
			armToastTimer()
			syncFollow()
		} else {
			a.mu.Lock()
			a.setConnectionStatusLocked(ConnConnected, 0, "")
			a.mu.Unlock()
		}
		return true
	}

	if a.client.Events != nil {
		if !connectAndResync(false) {
			a.Draw()
		}
	}
	syncFollow()

	for {
		select {
		case <-runCtx.Done():
			return nil
		case <-toastWake:
			armToastTimer()
		case <-toastCh:
			toastTimer = nil
			toastCh = nil
			a.mu.Lock()
			if !a.toastUntil.IsZero() && !time.Now().Before(a.toastUntil) {
				a.view.StatusNotice = ""
				a.toastUntil = time.Time{}
			}
			a.mu.Unlock()
			a.Draw()
		case err := <-rpcErrCh:
			if err != nil && isTransientRPCError(err) && !needReconnect {
				scheduleReconnect(err)
				a.Draw()
			}
		case endedUID := <-followEndedCh:
			if endedUID == followedPaneUID {
				stopFollow()
				requestRefresh(true)
			}
			a.Draw()
		case <-redrawCh:
			syncFollow()
			a.Draw()
		case <-reconnectCh:
			reconnectCh = nil
			reconnectTimer = nil
			connectAndResync(true)
			a.Draw()
		case ev, ok := <-evCh:
			if !ok {
				scheduleReconnect(appport.NewError(appport.CodeUnavailable, "event stream closed"))
				a.Draw()
				continue
			}
			needFull, needFocused, needFollowReset := a.recordEvent(ev)
			if needFollowReset {
				stopFollow()
				a.mu.Lock()
				clear(a.termSyncedSizes)
				a.mu.Unlock()
			}
			if needFull {
				requestRefresh(true)
			} else if needFocused {
				requestRefresh(false)
			}
		case ev, ok := <-a.screen.EventQ():
			if !ok {
				return nil
			}
			switch e := ev.(type) {
			case *tcell.EventResize:
				a.screen.Sync()
				a.Draw()
			case *tcell.EventPaste:
				a.handlePasteEvent(runCtx, e)
				a.Draw()
			case *tcell.EventMouse:
				if a.handleMouse(runCtx, e) {
					syncFollow()
					a.Draw()
				}
			case *tcell.EventKey:
				if a.pasteActive {
					a.appendPasteKey(e)
					continue
				}
				if quit := a.handleKey(runCtx, e); quit {
					return nil
				}
				// Manual Ctrl+R while disconnected/reconnecting triggers immediate retry.
				if e.Key() == tcell.KeyCtrlR && (needReconnect || a.ConnectionStatus().State != ConnConnected) {
					stopTimer(&reconnectTimer, &reconnectCh)
					connectAndResync(true)
				}
				syncFollow()
				a.Draw()
			}
		}
	}
}
