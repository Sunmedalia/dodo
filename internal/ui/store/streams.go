package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
)

const (
	// SubKeyEvents is the stable SubManager key for the daemon event stream.
	SubKeyEvents = "events"
	// SubKeyTerminalPrefix prefixes keyed terminal pane subscriptions ("term:<paneUID>").
	SubKeyTerminalPrefix = "term:"
	// SubKeyAgentPrefix prefixes keyed agent pane subscriptions ("agent:<paneUID>").
	SubKeyAgentPrefix = "agent:"

	// DefaultReconnectBaseDelay is the initial exponential backoff delay.
	DefaultReconnectBaseDelay = 250 * time.Millisecond
	// DefaultReconnectMaxDelay caps exponential backoff delays.
	DefaultReconnectMaxDelay = 5 * time.Second
	// DefaultTerminalMaxFPS is the default frame rate cap for 60fps terminal streams.
	DefaultTerminalMaxFPS = 60
	// defaultFollowScrollbackLines is the initial scrollback line depth for FollowPane fallback.
	defaultFollowScrollbackLines = 200
)

// TerminalSubKey returns the deterministic SubSet key for a terminal pane.
func TerminalSubKey(paneUID string) string {
	return SubKeyTerminalPrefix + paneUID
}

// AgentSubKey returns the deterministic SubSet key for an agent pane.
func AgentSubKey(paneUID string) string {
	return SubKeyAgentPrefix + paneUID
}

// ReconnectPolicy configures bounded exponential backoff for long-lived stream subscriptions.
type ReconnectPolicy struct {
	BaseDelay   time.Duration
	MaxDelay    time.Duration
	MaxAttempts int // <= 0 means unlimited retries
}

// Delay computes the bounded exponential backoff duration for a 1-indexed attempt number.
func (p ReconnectPolicy) Delay(attempt int) time.Duration {
	base := p.BaseDelay
	if base <= 0 {
		base = DefaultReconnectBaseDelay
	}
	maxDelay := p.MaxDelay
	if maxDelay <= 0 {
		maxDelay = DefaultReconnectMaxDelay
	}
	if maxDelay < base {
		maxDelay = base
	}
	if attempt <= 1 {
		return base
	}
	delay := base
	for i := 1; i < attempt && delay < maxDelay; i++ {
		if delay > maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	return delay
}

// IsRetryableError reports whether err represents a transient failure eligible for reconnect backoff.
func IsRetryableError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	switch appport.CodeOf(err) {
	case "", appport.CodeUnavailable, appport.CodeTimeout, appport.CodeInternal, appport.CodeBusy:
		return true
	default:
		return false
	}
}

// StreamOptions configures advanced options for BuildSubsWithOptions.
type StreamOptions struct {
	Reconnect      ReconnectPolicy
	InitialSeq     uint64
	DaemonID       string
	ClientID       string
	TerminalMaxFPS int
	AgentRevisions map[string]uint64
	// NextRefreshSeq optionally allocates monotonic sequence numbers for automatic
	// resync fetches triggered by EventEnvelope.NeedsResync() or reconnect recovery.
	// Must be safe for concurrent invocation when provided.
	NextRefreshSeq func() uint64
}

// BuildSubs builds the active runtime.SubSet for the daemon event stream and every
// currently visible terminal or agent pane. Panes omitted from visiblePanes are omitted
// from the returned SubSet so runtime.SubManager cancels their stream goroutines cleanly.
func BuildSubs(client appport.WorkbenchClient, visiblePanes []appport.PaneInfo, paneSizes map[string][2]int) runtime.SubSet {
	return BuildSubsWithOptions(client, visiblePanes, paneSizes, StreamOptions{})
}

// BuildSubsWithOptions is BuildSubs with explicit reconnect, cursor, and revision tuning.
func BuildSubsWithOptions(
	client appport.WorkbenchClient,
	visiblePanes []appport.PaneInfo,
	paneSizes map[string][2]int,
	opts StreamOptions,
) runtime.SubSet {
	subs := make(runtime.SubSet, 1+len(visiblePanes))

	if client.Events != nil {
		subs[SubKeyEvents] = newEventsSub(client, opts)
	}

	maxFPS := opts.TerminalMaxFPS
	if maxFPS <= 0 {
		maxFPS = DefaultTerminalMaxFPS
	}

	for _, pane := range visiblePanes {
		if pane.UID == "" || pane.Collapsed {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(pane.Kind)) {
		case "terminal":
			key := TerminalSubKey(pane.UID)
			if _, exists := subs[key]; exists {
				continue
			}
			w, h := resolvePaneSize(pane, paneSizes)
			if client.TerminalStream != nil {
				subs[key] = newTerminalStreamSub(client.TerminalStream, pane.UID, opts.ClientID, w, h, maxFPS, opts.Reconnect)
			} else if client.Terminal != nil {
				subs[key] = newTerminalFollowSub(client.Terminal, pane.UID, w, h, opts.Reconnect)
			}
		case "agent":
			key := AgentSubKey(pane.UID)
			if _, exists := subs[key]; exists {
				continue
			}
			if client.AgentStream != nil {
				var sinceRev uint64
				if opts.AgentRevisions != nil {
					sinceRev = opts.AgentRevisions[pane.UID]
				}
				subs[key] = newAgentStreamSub(client.AgentStream, pane.UID, sinceRev, opts.Reconnect)
			}
		}
	}

	return subs
}

// RefreshCmd fetches an immutable WorkspaceSnapshot asynchronously and emits WorkspaceSnapshotMsg.
func RefreshCmd(client appport.WorkbenchClient, seq uint64) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		if client.Queries == nil {
			return WorkspaceSnapshotMsg{
				Seq: seq,
				Err: appport.NewError(appport.CodeUnavailable, "workspace query port unavailable"),
			}
		}
		snap, err := client.Queries.ListWorkspaces(ctx)
		if err != nil {
			return WorkspaceSnapshotMsg{
				Seq: seq,
				Err: err,
			}
		}
		return WorkspaceSnapshotMsg{
			Snapshot: snap,
			Seq:      seq,
		}
	}
}

func resolvePaneSize(pane appport.PaneInfo, paneSizes map[string][2]int) (int, int) {
	w, h := pane.Width, pane.Height
	if paneSizes != nil {
		if sz, ok := paneSizes[pane.UID]; ok {
			if sz[0] > 0 {
				w = sz[0]
			}
			if sz[1] > 0 {
				h = sz[1]
			}
		}
	}
	return w, h
}

func newEventsSub(client appport.WorkbenchClient, opts StreamOptions) runtime.SubFunc {
	return func(ctx context.Context, send func(runtime.Msg)) {
		ctx, cancel := context.WithCancel(ctx)
		sinceSeq := opts.InitialSeq
		expectedDaemonID := opts.DaemonID
		attempt := 0
		hasConnected := false

		// Single coalesced resync worker bound to ctx so NeedsResync() and reconnect
		// recoveries never block event draining and never leak goroutines on cancel.
		var resyncWG sync.WaitGroup
		resyncWake := make(chan struct{}, 1)
		if client.Queries != nil {
			resyncWG.Add(1)
			go func() {
				defer resyncWG.Done()
				for {
					select {
					case <-ctx.Done():
						return
					case <-resyncWake:
						if ctx.Err() != nil {
							return
						}
						var seq uint64
						if opts.NextRefreshSeq != nil {
							seq = opts.NextRefreshSeq()
						}
						cmd := RefreshCmd(client, seq)
						if msg := cmd(ctx); msg != nil && ctx.Err() == nil {
							send(msg)
						}
					}
				}
			}()
		}
		defer func() { cancel(); resyncWG.Wait() }()

		requestResync := func() {
			if client.Queries == nil || ctx.Err() != nil {
				return
			}
			select {
			case resyncWake <- struct{}{}:
			default:
			}
		}

		for {
			if ctx.Err() != nil {
				return
			}
			if attempt == 0 {
				send(ReconnectStateMsg{State: ConnConnecting})
			}

			ch, unsub, err := client.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
				SinceSeq:         sinceSeq,
				ExpectedDaemonID: expectedDaemonID,
				Replay:           true,
			})
			if err != nil {
				if unsub != nil {
					unsub()
				}
				if ctx.Err() != nil {
					return
				}
				if !waitReconnect(ctx, send, opts.Reconnect, &attempt, err) {
					send(StreamClosedMsg{Key: SubKeyEvents, Err: err})
					return
				}
				continue
			}

			wasRecovery := hasConnected || attempt > 0
			hasConnected = true
			attempt = 0
			send(ReconnectStateMsg{State: ConnConnected})
			if wasRecovery {
				requestResync()
			}

			closedErr := drainEvents(ctx, ch, unsub, &sinceSeq, &expectedDaemonID, send, requestResync)
			if ctx.Err() != nil {
				return
			}
			if closedErr == nil {
				closedErr = appport.NewError(appport.CodeUnavailable, "event stream closed")
			}
			if !waitReconnect(ctx, send, opts.Reconnect, &attempt, closedErr) {
				send(StreamClosedMsg{Key: SubKeyEvents, Err: closedErr})
				return
			}
		}
	}
}

func drainEvents(
	ctx context.Context,
	ch <-chan appport.EventEnvelope,
	unsub func(),
	sinceSeq *uint64,
	expectedDaemonID *string,
	send func(runtime.Msg),
	requestResync func(),
) error {
	defer func() {
		if unsub != nil {
			unsub()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			if ev.DaemonID != "" {
				if *expectedDaemonID != "" && ev.DaemonID != *expectedDaemonID {
					*sinceSeq = 0
				}
				*expectedDaemonID = ev.DaemonID
			}
			if ev.NeedsResync() {
				if ev.ResyncReason == appport.ResyncReasonDaemonChanged {
					*sinceSeq = ev.Seq
				} else if ev.Seq > *sinceSeq {
					*sinceSeq = ev.Seq
				}
				send(EventEnvelopeMsg{Event: ev})
				requestResync()
				continue
			}
			if ev.Seq > *sinceSeq {
				*sinceSeq = ev.Seq
			}
			send(EventEnvelopeMsg{Event: ev})
		}
	}
}

func waitReconnect(
	ctx context.Context,
	send func(runtime.Msg),
	policy ReconnectPolicy,
	attempt *int,
	err error,
) bool {
	if !IsRetryableError(err) {
		send(ReconnectStateMsg{
			State:   ConnDisconnected,
			Attempt: *attempt,
			Err:     err,
		})
		return false
	}
	if policy.MaxAttempts > 0 && *attempt >= policy.MaxAttempts {
		send(ReconnectStateMsg{
			State:   ConnDisconnected,
			Attempt: *attempt,
			Err:     err,
		})
		return false
	}
	*attempt++
	delay := policy.Delay(*attempt)
	send(ReconnectStateMsg{
		State:       ConnReconnecting,
		Attempt:     *attempt,
		NextRetryIn: delay,
		Err:         err,
	})
	return sleepContext(ctx, delay)
}

func waitStreamBackoff(ctx context.Context, policy ReconnectPolicy, attempt *int, err error) bool {
	if !IsRetryableError(err) {
		return false
	}
	if policy.MaxAttempts > 0 && *attempt >= policy.MaxAttempts {
		return false
	}
	*attempt++
	return sleepContext(ctx, policy.Delay(*attempt))
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
