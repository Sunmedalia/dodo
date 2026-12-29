package client

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// Options configures a remote RPC client talking to dodo-server / dodo daemon.
type Options struct {
	ClientID string
	// Root and ConfigPath allow rediscovering a restarted local daemon socket
	// for the same project root when dodo mux restart replaces the daemon ID.
	Root       string
	ConfigPath string
	// ResolveEndpoint optionally overrides daemon socket rediscovery.
	ResolveEndpoint func(ctx context.Context) (string, error)
	// Control optionally overrides the underlying daemon.Control transport
	// (used by CLI DI tests and custom transports).
	Control func(ctx context.Context, sockPath, action string, req, resp any) error
	// Subscribe optionally overrides the underlying daemon.SubscribeWithReady
	// streaming transport (used by CLI DI tests and custom transports).
	Subscribe func(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error
}

// RPCClient implements every purpose-segregated appport interface over the
// daemon control & event transport without importing internal/core,
// internal/bot, internal/orchestration, SQLite, or internal/ui.
type RPCClient struct {
	mu              sync.RWMutex
	endpoint        string
	clientID        string
	root            string
	configPath      string
	resolveEndpoint func(ctx context.Context) (string, error)
	controlFn       func(ctx context.Context, sockPath, action string, req, resp any) error
	subscribeFn     func(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error
}

// NewRPCClient constructs a remote WorkbenchClient bound to endpoint (Unix
// domain socket, Windows Named Pipe, or ssh:// endpoint).
func NewRPCClient(endpoint string, opts Options) appport.WorkbenchClient {
	id := strings.TrimSpace(opts.ClientID)
	if id == "" {
		id = "remote-client"
	}
	c := &RPCClient{
		endpoint:        strings.TrimSpace(endpoint),
		clientID:        id,
		root:            strings.TrimSpace(opts.Root),
		configPath:      strings.TrimSpace(opts.ConfigPath),
		resolveEndpoint: opts.ResolveEndpoint,
		controlFn:       opts.Control,
		subscribeFn:     opts.Subscribe,
	}
	return appport.WorkbenchClient{
		Queries:        c,
		Layout:         c,
		Review:         c,
		Tasks:          c,
		Terminal:       c,
		Events:         c,
		Diagnostics:    c,
		Restore:        c,
		Inbox:          c,
		Groups:         c,
		GroupMembers:   c,
		Scripts:        c,
		Files:          c,
		Git:            c,
		Config:         c,
		TerminalStream: c,
		Surface:        c,
		Bot:            c,
	}
}

func (c *RPCClient) currentEndpoint() string {
	c.mu.RLock()
	ep := c.endpoint
	c.mu.RUnlock()
	return ep
}

// CurrentEndpoint returns the socket currently used by the workbench, including
// a replacement selected after daemon restart. Other transports use fallback.
func CurrentEndpoint(wb appport.WorkbenchClient, fallback string) string {
	if c, ok := wb.Queries.(*RPCClient); ok && c != nil {
		return c.currentEndpoint()
	}
	return fallback
}

// The initial target may be a subdirectory served by an ancestor daemon.
// Pin its real root so a new, more specific daemon cannot take over on restart.
func (c *RPCClient) rememberRoot(root string) {
	if root == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root != "" && c.root != root && daemon.IsPathWithin(root, c.root) {
		c.root = root
	}
}

func (c *RPCClient) rediscoverEndpoint(ctx context.Context, failed string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	cur, root := c.endpoint, c.root
	c.mu.RUnlock()
	if cur != failed {
		return true
	}
	var next string
	if c.resolveEndpoint != nil {
		resolved, err := c.resolveEndpoint(ctx)
		if err != nil {
			return false
		}
		next = strings.TrimSpace(resolved)
	} else if root != "" && !strings.HasPrefix(cur, "ssh://") {
		dir, err := daemon.RuntimeDir(c.configPath)
		if err != nil {
			return false
		}
		list, err := daemon.ListInDir(dir)
		if err != nil {
			return false
		}
		match, ok := daemon.FindBestMatch(list, root)
		if ok && match.SocketPath != "" && daemon.CanonicalPath(match.Root) == daemon.CanonicalPath(root) {
			next = strings.TrimSpace(match.SocketPath)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endpoint != failed {
		return true
	}
	if next == "" || next == cur || c.root != root {
		return false
	}
	c.endpoint = next
	return true
}

func (c *RPCClient) control(ctx context.Context, action string, req, resp any) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	call := func(ep string) error {
		if c.controlFn != nil {
			return c.controlFn(ctx, ep, action, req, resp)
		}
		return daemon.Control(ctx, ep, action, req, resp)
	}
	ep := c.currentEndpoint()
	err := call(ep)
	if err != nil && appport.IsCode(mapRPCErr(err), appport.CodeUnavailable) && c.rediscoverEndpoint(ctx, ep) {
		// A lost response does not imply the daemon failed to apply the
		// request. Only replay the read-only workspace refresh.
		if action == daemon.ActionMuxList {
			return call(c.currentEndpoint())
		}
	}
	return err
}

func (c *RPCClient) subscribe(
	ctx context.Context,
	req daemon.MuxSubscribeRequest,
	onReady func(),
	onEvent func(json.RawMessage) error,
) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	ep := c.currentEndpoint()
	var err error
	if c.subscribeFn != nil {
		err = c.subscribeFn(ctx, ep, req, onReady, onEvent)
	} else {
		err = daemon.SubscribeWithReady(ctx, ep, req, onReady, onEvent)
	}
	if err != nil && appport.IsCode(mapRPCErr(err), appport.CodeUnavailable) && c.rediscoverEndpoint(ctx, ep) {
		ep = c.currentEndpoint()
		if c.subscribeFn != nil {
			return c.subscribeFn(ctx, ep, req, onReady, onEvent)
		}
		return daemon.SubscribeWithReady(ctx, ep, req, onReady, onEvent)
	}
	return err
}

func mapRPCErr(err error) error {
	return appport.MapControlError(err, appport.CodeUnavailable)
}

func (c *RPCClient) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	return c.subscribeStream(ctx, daemon.MuxSubscribeRequest{
		Kind:             "events",
		Target:           req.Target,
		Types:            req.Types,
		SinceSeq:         req.SinceSeq,
		ExpectedDaemonID: req.ExpectedDaemonID,
		Replay:           req.Replay || req.SinceSeq > 0,
	})
}

func (c *RPCClient) subscribeStream(ctx context.Context, subReq daemon.MuxSubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapRPCErr(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	const evBufCap = 128
	ch := make(chan appport.EventEnvelope)
	ready := make(chan error, 1)

	var (
		qMu     sync.Mutex
		q       []appport.EventEnvelope
		qClosed bool
		qWake   = make(chan struct{}, 1)
	)
	wakeDelivery := func() {
		select {
		case qWake <- struct{}{}:
		default:
		}
	}
	pushEv := func(env appport.EventEnvelope) error {
		if err := subCtx.Err(); err != nil {
			return err
		}
		qMu.Lock()
		if len(q) >= evBufCap {
			// Atomically drop oldest queued event and stamp the new head (the first
			// surviving event immediately after the gap) with ResyncRequired so
			// ordering stays strictly monotonic and no post-gap event precedes resync.
			copy(q, q[1:])
			q[len(q)-1] = env
			q[0].ResyncRequired = true
			if q[0].ResyncReason == "" {
				q[0].ResyncReason = appport.ResyncReasonBufferOverflow
			}
		} else {
			q = append(q, env)
		}
		qMu.Unlock()
		wakeDelivery()
		return nil
	}
	go func() {
		defer close(ch)
		for {
			qMu.Lock()
			if len(q) == 0 {
				done := qClosed
				qMu.Unlock()
				if done {
					return
				}
				select {
				case <-qWake:
				case <-subCtx.Done():
					return
				}
				continue
			}
			ev := q[0]
			copy(q, q[1:])
			q[len(q)-1] = appport.EventEnvelope{}
			q = q[:len(q)-1]
			qMu.Unlock()
			select {
			case ch <- ev:
			case <-subCtx.Done():
				return
			}
		}
	}()
	go func() {
		defer func() {
			qMu.Lock()
			qClosed = true
			qMu.Unlock()
			wakeDelivery()
		}()
		var readyOnce sync.Once
		signalReady := func(err error) bool {
			sent := false
			readyOnce.Do(func() {
				sent = true
				ready <- err
			})
			return sent
		}
		err := c.subscribe(subCtx, subReq, func() {
			signalReady(nil)
		}, func(raw json.RawMessage) error {
			signalReady(nil)
			var ev daemon.MuxEvent
			if json.Unmarshal(raw, &ev) != nil {
				return nil
			}
			var exitCode *int
			if ev.ExitCode != nil {
				v := *ev.ExitCode
				exitCode = &v
			}
			return pushEv(appport.EventEnvelope{
				DaemonID:       ev.DaemonID,
				Seq:            ev.Seq,
				Type:           ev.Type,
				TimestampMs:    ev.TimestampMs,
				WorkspaceID:    ev.WorkspaceID,
				WorkspaceRef:   ev.WorkspaceRef,
				TabID:          ev.TabID,
				PaneID:         ev.PaneID,
				PaneRef:        ev.PaneRef,
				PaneUID:        ev.PaneUID,
				ExitCode:       exitCode,
				Detail:         ev.Detail,
				Text:           ev.Text,
				InboxFrom:      ev.InboxFrom,
				InboxTo:        ev.InboxTo,
				InboxKind:      ev.InboxKind,
				InboxRecipient: ev.InboxRecipient,
				InboxRef:       ev.InboxRef,
				InboxID:        ev.InboxID,
				GroupID:        ev.GroupID,
				GroupAlias:     ev.GroupAlias,
				BotID:          ev.BotID,
				ResyncRequired: ev.ResyncRequired,
				ResyncReason:   ev.ResyncReason,
			})
		})
		if signalReady(mapRPCErr(err)) {
			return
		}
		if err != nil && subCtx.Err() == nil {
			_ = pushEv(appport.EventEnvelope{
				Type:           appport.EventTypeResyncRequired,
				ResyncRequired: true,
				ResyncReason:   "stream_error: " + err.Error(),
			})
		}
	}()
	if err := <-ready; err != nil {
		cancel()
		return nil, func() {}, err
	}
	return ch, cancel, nil
}
