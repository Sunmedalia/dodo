package clientapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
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
	MaxAttempts  int
	NextRetryIn  time.Duration
	LastError    string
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

func connectionBadge(cs ConnectionStatus, th Theme) (string, tcell.Style) {
	switch cs.State {
	case ConnReconnecting:
		if cs.RetryAttempt > 0 {
			return fmt.Sprintf(" ◐ reconnecting #%d ", cs.RetryAttempt), th.ConnReconnecting
		}
		return " ◐ reconnecting ", th.ConnReconnecting
	case ConnDisconnected:
		return " ○ disconnected ", th.ConnDisconnected
	default:
		return " ● connected ", th.ConnConnected
	}
}

func drawConnectionBanner(scr tcell.Screen, y, w int, cs ConnectionStatus, th Theme) {
	if scr == nil || y < 0 || w <= 0 {
		return
	}
	switch cs.State {
	case ConnReconnecting:
		fillRow(scr, y, w, th.ConnBannerWarn)
		attemptLbl := fmt.Sprintf("#%d", max(1, cs.RetryAttempt))
		if cs.MaxAttempts > 0 {
			attemptLbl = fmt.Sprintf("#%d/%d", max(1, cs.RetryAttempt), cs.MaxAttempts)
		}
		prefix := fmt.Sprintf(" Reconnecting to daemon (attempt %s", attemptLbl)
		if cs.NextRetryIn > 0 {
			prefix += ", retry in " + formatRetryDelay(cs.NextRetryIn)
		}
		prefix += ")..."
		suffix := " · Ctrl+R:retry · Ctrl+Q:detach"
		msg := prefix
		if cs.LastError != "" {
			avail := w - uniseg.StringWidth(prefix) - uniseg.StringWidth(suffix) - 2
			if avail >= 4 {
				msg += " " + truncateDisplayWidth(cs.LastError, avail)
			} else if alt := w - uniseg.StringWidth(prefix) - 1; alt >= 4 {
				msg += " " + truncateDisplayWidth(cs.LastError, alt)
				suffix = ""
			}
		}
		if suffix != "" && uniseg.StringWidth(msg)+uniseg.StringWidth(suffix) <= w {
			msg += suffix
		}
		drawClippedText(scr, 0, y, w, msg, th.ConnBannerWarn)
	case ConnDisconnected:
		fillRow(scr, y, w, th.ConnBannerError)
		prefix := " Disconnected from daemon"
		if cs.RetryAttempt > 0 {
			prefix = fmt.Sprintf(" Disconnected from daemon after %d attempt(s)", cs.RetryAttempt)
		}
		suffix := " · Ctrl+R:retry · Ctrl+Q:detach"
		msg := prefix
		if cs.LastError != "" {
			avail := w - uniseg.StringWidth(prefix) - uniseg.StringWidth(suffix) - 2
			if avail >= 4 {
				msg += ": " + truncateDisplayWidth(cs.LastError, avail)
			} else if alt := w - uniseg.StringWidth(prefix) - 2; alt >= 4 {
				msg += ": " + truncateDisplayWidth(cs.LastError, alt)
				suffix = ""
			}
		}
		if suffix != "" && uniseg.StringWidth(msg)+uniseg.StringWidth(suffix) <= w {
			msg += suffix
		}
		drawClippedText(scr, 0, y, w, msg, th.ConnBannerError)
	default:
		drawClippedText(scr, 0, y, w, strings.Repeat("─", w), th.Divider)
	}
}

type reconnectHooks struct {
	screen              tcell.Screen
	quitCh              <-chan struct{}
	setExitReason       func(ExitReason)
	viewState           func() LocalViewState
	paneInfo            func(uid string) (appport.PaneInfo, bool)
	isTerminalExited    func(uid string) bool
	setFollowedPaneUID  func(uid string)
	startTerminalFollow func(ctx context.Context, paneUID string, redrawCh chan<- struct{}, endedCh chan<- string) (func(), error)
	startResizeWorker   func(ctx context.Context)
	clearSyncedSizes    func()
	refresh             func(ctx context.Context) error
	refreshFocused      func(ctx context.Context) error
	resyncPreserving    func(ctx context.Context) error
	draw                func()
	handleKey           func(ctx context.Context, ev *tcell.EventKey) bool
	handleMouse         func(ctx context.Context, ev *tcell.EventMouse) bool
	handlePaste         func(ctx context.Context, ev *tcell.EventPaste)
	isPasteActive       func() bool
	appendPasteKey      func(ev *tcell.EventKey)
	recordEvent         func(ev appport.EventEnvelope) (needFull, needFocused, needFollowReset bool)
	setToastWake        func(ch chan struct{})
	toastUntil          func() time.Time
	expireToast         func(now time.Time)
	setToast            func(msg string)
	setPersistentNotice func(msg string)
	setError            func(msg string)
	canManualReconnect  func() bool
}

// reconnectController owns connection status, refresh sequence ordering,
// exponential backoff, FollowPane re-subscription, and the main Run event loop.
// It depends strictly on appport.EventStreamPort.
type reconnectController struct {
	mu           sync.RWMutex
	eventsPort   appport.EventStreamPort
	baseDelay    time.Duration
	maxDelay     time.Duration
	maxAttempts  int
	state        ConnectionState
	retryAttempt int
	nextRetryIn  time.Duration
	lastError    string
	listSeq      atomic.Uint64
	focusSeq     atomic.Uint64
}

func newReconnectController(eventsPort appport.EventStreamPort, baseDelay, maxDelay time.Duration, maxAttempts int) *reconnectController {
	return &reconnectController{
		eventsPort:  eventsPort,
		baseDelay:   baseDelay,
		maxDelay:    maxDelay,
		maxAttempts: maxAttempts,
		state:       ConnDisconnected,
	}
}

// Status returns a thread-safe snapshot of the live daemon connection state.
func (r *reconnectController) Status() ConnectionStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	st := r.state
	if st == "" {
		st = ConnDisconnected
	}
	return ConnectionStatus{
		State:        st,
		RetryAttempt: r.retryAttempt,
		MaxAttempts:  r.maxAttempts,
		NextRetryIn:  r.nextRetryIn,
		LastError:    r.lastError,
	}
}

// SetStatus updates the live daemon connection state.
func (r *reconnectController) SetStatus(state ConnectionState, attempt int, lastErr string) {
	r.setStatusWithRetry(state, attempt, 0, lastErr)
}

func (r *reconnectController) setStatusWithRetry(state ConnectionState, attempt int, nextRetry time.Duration, lastErr string) {
	r.mu.Lock()
	r.state = state
	r.retryAttempt = attempt
	r.nextRetryIn = nextRetry
	r.lastError = lastErr
	r.mu.Unlock()
}

// MarkConnectedIfInitial marks the client connected if still in initial disconnected state.
func (r *reconnectController) MarkConnectedIfInitial() {
	r.mu.Lock()
	if r.state == "" || r.state == ConnDisconnected {
		r.state = ConnConnected
		r.retryAttempt = 0
		r.nextRetryIn = 0
		r.lastError = ""
	}
	r.mu.Unlock()
}

// MarkRefreshError records a ListWorkspaces error and transitions Connected -> Reconnecting on transient failures.
func (r *reconnectController) MarkRefreshError(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	r.lastError = formatReconnectError(err)
	if r.state == ConnConnected && isTransientRPCError(err) {
		r.state = ConnReconnecting
	}
	r.mu.Unlock()
}

func (r *reconnectController) NextListSeq() uint64    { return r.listSeq.Add(1) }
func (r *reconnectController) CurrentListSeq() uint64 { return r.listSeq.Load() }
func (r *reconnectController) NextFocusSeq() uint64   { return r.focusSeq.Add(1) }

// RunEventLoop drives the interactive TUI loop with automatic reconnect backoff,
// full snapshot resync on recovery, and FollowPane re-subscription.
func (r *reconnectController) RunEventLoop(ctx context.Context, h reconnectHooks) error {
	if h.screen == nil {
		return appport.NewError(appport.CodeInvalidArgument, "screen is required")
	}
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	coalescer := newRefreshCoalescer()
	redrawCh := make(chan struct{}, 4)
	followEndedCh := make(chan string, 4)
	rpcErrCh := make(chan error, 4)
	toastWake := make(chan struct{}, 1)

	h.setToastWake(toastWake)
	defer h.setToastWake(nil)

	startAsyncRefreshWorker(runCtx, coalescer, h.refresh, h.refreshFocused, redrawCh, rpcErrCh)
	h.startResizeWorker(runCtx)

	if err := h.refresh(runCtx); err != nil {
		r.SetStatus(ConnDisconnected, 0, formatReconnectError(err))
		if h.setExitReason != nil {
			h.setExitReason(ExitConnectionError)
		}
		return fmt.Errorf("connect to dodo daemon: %w", err)
	}
	h.draw()

	backoff := newReconnectBackoff(r.baseDelay, r.maxDelay)
	followBackoff := newReconnectBackoff(r.baseDelay, r.maxDelay)
	var (
		evCh                <-chan appport.EventEnvelope
		unsub               func()
		followCancel        func()
		followedPaneUID     string
		followStartedAt     time.Time
		followTimer         *time.Timer
		followRetryCh       <-chan time.Time
		followBackoffActive bool
		followRetryPaneUID  string
		reconnectTimer      *time.Timer
		reconnectCh         <-chan time.Time
		toastTimer          *time.Timer
		toastCh             <-chan time.Time
		needReconnect       bool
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

	resetFollowBackoff := func() {
		stopTimer(&followTimer, &followRetryCh)
		followBackoffActive = false
		followRetryPaneUID = ""
		followBackoff.Reset()
	}

	scheduleFollowRetry := func(paneUID string, transient bool) {
		if paneUID == "" {
			return
		}
		if paneUID != followRetryPaneUID {
			followBackoff.Reset()
			followRetryPaneUID = paneUID
		}
		followBackoffActive = true
		stopTimer(&followTimer, &followRetryCh)
		if !transient {
			return
		}
		delay, _ := followBackoff.Next()
		followTimer = time.NewTimer(delay)
		followRetryCh = followTimer.C
	}

	armToastTimer := func() {
		until := h.toastUntil()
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
		followStartedAt = time.Time{}
		h.setFollowedPaneUID("")
	}

	syncFollow := func() {
		view := h.viewState()
		cs := r.Status()
		if cs.State == ConnReconnecting || cs.State == ConnDisconnected {
			return
		}
		paneCopy, hasPane := h.paneInfo(view.FocusedPaneUID)
		termExited := false
		if hasPane {
			termExited = paneCopy.Exited || paneCopy.State == "exited" || h.isTerminalExited(paneCopy.UID)
		}
		wantUID := ""
		if hasPane && paneCopy.Kind == "terminal" && !termExited && (view.ActiveView == ViewTerminal || view.ActiveView == ViewWorkbench) {
			wantUID = paneCopy.UID
		}
		if wantUID != followRetryPaneUID && followRetryPaneUID != "" {
			resetFollowBackoff()
		}
		if wantUID == "" {
			stopFollow()
			resetFollowBackoff()
			return
		}
		if wantUID == followedPaneUID {
			return
		}
		if followBackoffActive && followRetryPaneUID == wantUID {
			return
		}
		stopFollow()
		cancel, err := h.startTerminalFollow(runCtx, wantUID, redrawCh, followEndedCh)
		if err != nil {
			scheduleFollowRetry(wantUID, isTransientRPCError(err))
			return
		}
		followCancel = cancel
		followedPaneUID = wantUID
		followStartedAt = time.Now()
		h.setFollowedPaneUID(wantUID)
	}

	defer func() {
		stopTimer(&reconnectTimer, &reconnectCh)
		stopTimer(&followTimer, &followRetryCh)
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
		resetFollowBackoff()

		errMsg := formatReconnectError(err)
		if err != nil && !isTransientRPCError(err) {
			needReconnect = false
			stopTimer(&reconnectTimer, &reconnectCh)
			r.setStatusWithRetry(ConnDisconnected, backoff.attempt, 0, errMsg)
			h.setPersistentNotice("Disconnected (non-retryable error) · Ctrl+R:retry · Ctrl+Q:detach")
			h.setError(errMsg)
			return
		}
		if r.maxAttempts > 0 && backoff.attempt >= r.maxAttempts {
			needReconnect = false
			stopTimer(&reconnectTimer, &reconnectCh)
			r.setStatusWithRetry(ConnDisconnected, backoff.attempt, 0, errMsg)
			h.setPersistentNotice(fmt.Sprintf("Disconnected after %d attempt(s) · Ctrl+R:retry · Ctrl+Q:detach", backoff.attempt))
			h.setError(errMsg)
			return
		}

		needReconnect = true
		delay, attempt := backoff.Next()
		r.setStatusWithRetry(ConnReconnecting, attempt, delay, errMsg)
		h.setPersistentNotice(fmt.Sprintf("Reconnecting (attempt #%d, retry in %s) · Ctrl+R:retry · Ctrl+Q:detach", attempt, formatRetryDelay(delay)))
		if errMsg != "" {
			h.setError(errMsg)
		}

		stopTimer(&reconnectTimer, &reconnectCh)
		reconnectTimer = time.NewTimer(delay)
		reconnectCh = reconnectTimer.C
	}

	connectAndResync := func(isRecovery bool) bool {
		var nextEvCh <-chan appport.EventEnvelope
		var nextUnsub func()
		if r.eventsPort != nil {
			vs := h.viewState()
			ch, cancel, err := r.eventsPort.SubscribeEvents(runCtx, appport.SubscribeRequest{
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

		if isRecovery {
			if err := h.resyncPreserving(runCtx); err != nil {
				if nextUnsub != nil {
					nextUnsub()
				}
				scheduleReconnect(err)
				return false
			}
		}

		if unsub != nil {
			unsub()
		}
		evCh = nextEvCh
		unsub = nextUnsub
		backoff.Reset()
		needReconnect = false
		if isRecovery {
			stopFollow()
			resetFollowBackoff()
			r.SetStatus(ConnConnected, 0, "")
			h.setToast("Reconnected")
			h.setError("")
			armToastTimer()
			syncFollow()
		} else {
			r.SetStatus(ConnConnected, 0, "")
		}
		return true
	}

	if r.eventsPort != nil {
		if !connectAndResync(false) {
			h.draw()
		}
	}
	syncFollow()

	for {
		select {
		case <-runCtx.Done():
			if h.setExitReason != nil {
				h.setExitReason(ExitSignal)
			}
			return nil
		case <-h.quitCh:
			return nil
		case <-toastWake:
			armToastTimer()
		case <-toastCh:
			toastTimer = nil
			toastCh = nil
			h.expireToast(time.Now())
			h.draw()
		case err := <-rpcErrCh:
			if err != nil && isTransientRPCError(err) && !needReconnect {
				scheduleReconnect(err)
				h.draw()
			}
		case endedUID := <-followEndedCh:
			if endedUID == followedPaneUID {
				healthyWindow := max(followBackoff.base*2, 50*time.Millisecond)
				if !followStartedAt.IsZero() && time.Since(followStartedAt) >= healthyWindow {
					followBackoff.Reset()
				}
				stopFollow()
				p, ok := h.paneInfo(endedUID)
				termExited := !ok || p.Exited || p.State == "exited" || h.isTerminalExited(endedUID)
				if !termExited {
					scheduleFollowRetry(endedUID, true)
				}
				coalescer.Request(true)
			}
			h.draw()
		case <-followRetryCh:
			followRetryCh = nil
			followTimer = nil
			followBackoffActive = false
			syncFollow()
			h.draw()
		case <-redrawCh:
			syncFollow()
			h.draw()
		case <-reconnectCh:
			reconnectCh = nil
			reconnectTimer = nil
			connectAndResync(true)
			h.draw()
		case ev, ok := <-evCh:
			if !ok {
				scheduleReconnect(appport.NewError(appport.CodeUnavailable, "event stream closed"))
				h.draw()
				continue
			}
			needFull, needFocused, needFollowReset := h.recordEvent(ev)
			if needFollowReset {
				stopFollow()
				resetFollowBackoff()
				h.clearSyncedSizes()
			}
			if needFull {
				coalescer.Request(true)
			} else if needFocused {
				coalescer.Request(false)
			}
		case ev, ok := <-h.screen.EventQ():
			if !ok {
				if h.setExitReason != nil {
					h.setExitReason(ExitScreenClosed)
				}
				return nil
			}
			switch e := ev.(type) {
			case *tcell.EventResize:
				h.screen.Sync()
				h.draw()
			case *tcell.EventPaste:
				h.handlePaste(runCtx, e)
				h.draw()
			case *tcell.EventMouse:
				if h.handleMouse(runCtx, e) {
					syncFollow()
					h.draw()
				}
			case *tcell.EventKey:
				if h.isPasteActive() {
					h.appendPasteKey(e)
					continue
				}
				if e.Key() == tcell.KeyCtrlR {
					cs := r.Status()
					if h.canManualReconnect() && (needReconnect || (evCh == nil && r.eventsPort != nil) || cs.State != ConnConnected) {
						backoff.Reset()
						stopTimer(&reconnectTimer, &reconnectCh)
						connectAndResync(true)
						syncFollow()
						h.draw()
						continue
					}
				}
				if quit := h.handleKey(runCtx, e); quit {
					return nil
				}
				if h.quitCh != nil {
					select {
					case <-h.quitCh:
						return nil
					default:
					}
				}
				if !needReconnect {
					if cs := r.Status(); cs.State == ConnReconnecting {
						scheduleReconnect(appport.NewError(appport.CodeUnavailable, cs.LastError))
					}
				}
				syncFollow()
				h.draw()
			}
		}
	}
}
