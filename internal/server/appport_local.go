package server

import (
	"context"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

var _ appport.BotPort = (*localAppClient)(nil)

type localAppClient struct {
	m    *core.WorkspaceManager
	disp *ControlDispatcher
}

// NewLocalAppClient returns a purpose-segregated appport.WorkbenchClient backed
// directly in-process by WorkspaceManager through ControlDispatcher, sharing
// identical semantics and error codes with the remote RPC client.
func NewLocalAppClient(m *core.WorkspaceManager) appport.WorkbenchClient {
	var disp *ControlDispatcher
	if m != nil {
		disp = NewControlDispatcher(m)
	}
	return NewLocalAppClientWithDispatcher(m, disp)
}

// NewLocalAppClientWithDispatcher binds a local WorkbenchClient to an explicit
// ControlDispatcher so callers (e.g. standalone mode) can Close() it on exit.
func NewLocalAppClientWithDispatcher(m *core.WorkspaceManager, disp *ControlDispatcher) appport.WorkbenchClient {
	if disp == nil && m != nil {
		disp = NewControlDispatcher(m)
	}
	ad := &localAppClient{m: m, disp: disp}
	return appport.WorkbenchClient{
		Queries:        ad,
		Layout:         ad,
		Review:         ad,
		Tasks:          ad,
		Terminal:       ad,
		Events:         ad,
		Diagnostics:    ad,
		Restore:        ad,
		Inbox:          ad,
		Groups:         ad,
		GroupMembers:   ad,
		Scripts:        ad,
		Files:          ad,
		Git:            ad,
		Config:         ad,
		TerminalStream: ad,
		Surface:        ad,
		Bot:            ad,
	}
}

func (c *localAppClient) requireManager() error {
	if c == nil || c.m == nil || c.disp == nil {
		return appport.NewError(appport.CodeUnavailable, "workbench unavailable")
	}
	return nil
}

func (c *localAppClient) requireReady(ctx context.Context) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return mapControlErr(ctx.Err())
	}
	return nil
}

func mapControlErr(err error) error {
	return appport.MapControlError(err, appport.CodeInternal)
}

func mapOrchLocalErr(err error) error {
	return appport.MapControlError(err, appport.CodeInvalidArgument)
}

// --- BotPort ---

func (c *localAppClient) BotList(ctx context.Context) (appport.BotListResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotListResult{}, err
	}
	res, err := c.disp.bot.BotList(ctx)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotSnapshot(ctx context.Context, botID string) (appport.BotSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotSnapshot{}, err
	}
	res, err := c.disp.bot.BotSnapshot(ctx, botID)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotSend(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := c.disp.bot.BotSend(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotCancel(ctx context.Context, botID string) (appport.BotActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := c.disp.bot.BotCancel(ctx, botID)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotClear(ctx context.Context, botID string) (appport.BotActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := c.disp.bot.BotClear(ctx, botID)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotRestart(ctx context.Context, botID string) (appport.BotActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := c.disp.bot.BotRestart(ctx, botID)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotConfirm(ctx context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := c.disp.bot.BotConfirm(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotSetMode(ctx context.Context, req appport.BotSetModeRequest) (appport.BotActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := c.disp.bot.BotSetMode(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotBindPane(ctx context.Context, req appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := c.disp.bot.BotBindPane(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotUpsertProfile(ctx context.Context, req appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotListResult{}, err
	}
	res, err := c.disp.bot.BotUpsertProfile(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) BotDeleteProfile(ctx context.Context, botID string) (appport.BotListResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotListResult{}, err
	}
	res, err := c.disp.bot.BotDeleteProfile(ctx, botID)
	return res, mapControlErr(err)
}

// --- EventStreamPort ---

func (c *localAppClient) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	return c.subscribeStream(ctx, muxrpc.SubscribeRequest{
		Kind:             "events",
		Target:           req.Target,
		Types:            req.Types,
		SinceSeq:         req.SinceSeq,
		ExpectedDaemonID: req.ExpectedDaemonID,
		Replay:           req.Replay || req.SinceSeq > 0,
	})
}

func (c *localAppClient) subscribeStream(ctx context.Context, subReq muxrpc.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapControlErr(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	const evBufCap = 128
	ch := make(chan appport.EventEnvelope)
	ready := make(chan error, 1)
	readySent := false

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
		err := c.disp.SubscribeStream(subCtx, 0, subReq, func() error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return nil
		}, func(ev muxrpc.StreamEvent) error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return pushEv(streamEventToAppPort(ev))
		})
		if !readySent {
			ready <- mapControlErr(err)
			return
		}
		if err != nil && subCtx.Err() == nil {
			_ = pushEv(appport.EventEnvelope{
				Type:           "events.resync_required",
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

func streamEventToAppPort(ev muxrpc.StreamEvent) appport.EventEnvelope {
	var exitCode *int
	if ev.ExitCode != nil {
		v := *ev.ExitCode
		exitCode = &v
	}
	return appport.EventEnvelope{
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
	}
}
