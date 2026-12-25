package client

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

const streamChannelBuffer = 128

var (
	_ appport.TerminalStreamPort   = (*RPCClient)(nil)
	_ appport.AgentStreamPort      = (*RPCClient)(nil)
	_ appport.WorkbenchSurfacePort = (*RPCClient)(nil)
)

// subscribeTyped runs a ModeSubscribe stream on c, decoding each JSON FrameEvent
// into T with synchronous handshake completion, non-blocking buffer-overflow
// resync signaling, mid-stream error reporting, and guaranteed goroutine cleanup.
func subscribeTyped[T any](
	c *RPCClient,
	ctx context.Context,
	subReq daemon.MuxSubscribeRequest,
	decode func(json.RawMessage) (T, bool),
	markOverflow func(*T),
	streamErrEvent func(error) T,
) (<-chan T, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapRPCErr(err)
	}

	subCtx, cancel := context.WithCancel(ctx)
	ch := make(chan T, streamChannelBuffer)
	ready := make(chan error, 1)

	push := func(item T) error {
		if subCtx.Err() != nil {
			return subCtx.Err()
		}
		select {
		case ch <- item:
			return nil
		case <-subCtx.Done():
			return subCtx.Err()
		default:
			select {
			case <-ch:
			default:
			}
			markOverflow(&item)
			select {
			case ch <- item:
			case <-subCtx.Done():
				return subCtx.Err()
			default:
			}
			return nil
		}
	}

	go func() {
		defer close(ch)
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
			item, ok := decode(raw)
			if !ok {
				return nil
			}
			return push(item)
		})
		if signalReady(mapRPCErr(err)) {
			return
		}
		if err != nil && subCtx.Err() == nil {
			_ = push(streamErrEvent(err))
		}
	}()

	if err := <-ready; err != nil {
		cancel()
		return nil, func() {}, err
	}
	return ch, cancel, nil
}

// --- TerminalStreamPort ---

func (c *RPCClient) StreamTerminal(ctx context.Context, req appport.TerminalStreamRequest) (<-chan appport.TerminalFrame, func(), error) {
	return subscribeTyped(
		c,
		ctx,
		daemon.MuxSubscribeRequest{
			Kind:   daemon.SubscribeKindTerminal,
			Target: req.Target,
			Width:  req.Width,
			Height: req.Height,
			MaxFPS: req.MaxFPS,
		},
		func(raw json.RawMessage) (appport.TerminalFrame, bool) {
			var frame daemon.MuxTerminalFrame
			if json.Unmarshal(raw, &frame) != nil {
				return appport.TerminalFrame{}, false
			}
			return frame, true
		},
		func(frame *appport.TerminalFrame) {
			frame.ResyncRequired = true
			if frame.ResyncReason == "" {
				frame.ResyncReason = appport.ResyncReasonBufferOverflow
			}
		},
		func(err error) appport.TerminalFrame {
			return appport.TerminalFrame{
				ResyncRequired: true,
				ResyncReason:   "stream_error: " + err.Error(),
			}
		},
	)
}

func (c *RPCClient) FetchTerminalScrollback(ctx context.Context, req appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	var resp daemon.MuxTerminalScrollbackPage
	if err := c.control(ctx, daemon.ActionMuxTermScrollback, daemon.MuxTerminalScrollbackRequest(req), &resp); err != nil {
		return appport.TerminalScrollbackPage{}, mapRPCErr(err)
	}
	if resp.Rows == nil {
		resp.Rows = []appport.TerminalDirtyRow{}
	}
	return resp, nil
}

func (c *RPCClient) SendTerminalMouse(ctx context.Context, req appport.TerminalMouseRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxTermMouse, daemon.MuxTerminalMouseRequest(req), nil))
}

func (c *RPCClient) SendTerminalFocus(ctx context.Context, target string, focused bool) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxTermFocus, daemon.MuxTerminalFocusRequest{
		Target:  target,
		Focused: focused,
	}, nil))
}

func (c *RPCClient) ListTerminalTabs(ctx context.Context, target string) ([]appport.TerminalTabInfo, error) {
	var resp daemon.MuxTerminalTabsResponse
	if err := c.control(ctx, daemon.ActionMuxTermTabs, daemon.MuxTerminalTabsRequest{
		Target: target,
	}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	if resp.Tabs == nil {
		return []appport.TerminalTabInfo{}, nil
	}
	return resp.Tabs, nil
}

func (c *RPCClient) NewTerminalTab(ctx context.Context, target, title string) (appport.TerminalTabInfo, error) {
	var resp daemon.MuxTerminalNewTabResponse
	if err := c.control(ctx, daemon.ActionMuxTermNewTab, daemon.MuxTerminalTabsRequest{
		Target: target,
		Title:  title,
	}, &resp); err != nil {
		return appport.TerminalTabInfo{}, mapRPCErr(err)
	}
	return resp.Tab, nil
}

func (c *RPCClient) SwitchTerminalTab(ctx context.Context, target string, tabIndex int) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxTermSwitchTab, daemon.MuxTerminalTabsRequest{
		Target:   target,
		TabIndex: tabIndex,
	}, nil))
}

func (c *RPCClient) CloseTerminalTab(ctx context.Context, target string, tabIndex int) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxTermCloseTab, daemon.MuxTerminalTabsRequest{
		Target:   target,
		TabIndex: tabIndex,
	}, nil))
}

func (c *RPCClient) RestartTerminalTab(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxTermRestartTab, daemon.MuxTerminalTabsRequest{
		Target: target,
	}, nil))
}

// --- AgentStreamPort ---

func (c *RPCClient) StreamAgent(ctx context.Context, target string, sinceRevision uint64) (<-chan appport.AgentStreamEvent, func(), error) {
	return subscribeTyped(
		c,
		ctx,
		daemon.MuxSubscribeRequest{
			Kind:          daemon.SubscribeKindAgent,
			Target:        target,
			SinceRevision: sinceRevision,
		},
		func(raw json.RawMessage) (appport.AgentStreamEvent, bool) {
			var ev daemon.MuxAgentStreamEvent
			if json.Unmarshal(raw, &ev) != nil {
				return appport.AgentStreamEvent{}, false
			}
			if ev.Snapshot != nil {
				if ev.Snapshot.Items == nil {
					ev.Snapshot.Items = []appport.TranscriptItem{}
				}
				ev.Snapshot.Permissions = normalizePermissionItems(ev.Snapshot.Permissions)
			}
			if ev.Permissions != nil || ev.Kind == "permissions" {
				ev.Permissions = normalizePermissionItems(ev.Permissions)
			}
			return ev, true
		},
		func(ev *appport.AgentStreamEvent) {
			ev.ResyncRequired = true
			if ev.ResyncReason == "" {
				ev.ResyncReason = appport.ResyncReasonBufferOverflow
			}
		},
		func(err error) appport.AgentStreamEvent {
			return appport.AgentStreamEvent{
				Kind:           "resync_required",
				ResyncRequired: true,
				ResyncReason:   "stream_error: " + err.Error(),
			}
		},
	)
}

// --- WorkbenchSurfacePort ---

// rpcPopupResponse accepts both daemon.MuxPopupResult ("floating") and legacy
// daemon.MuxPopupResponse ("pane") payloads from ActionMuxPopup.
type rpcPopupResponse struct {
	OK       bool                        `json:"ok"`
	Visible  bool                        `json:"visible"`
	Floating *daemon.MuxFloatingPaneInfo `json:"floating,omitempty"`
	Pane     *daemon.MuxPaneInfo         `json:"pane,omitempty"`
}

func (c *RPCClient) SetSplitRatio(ctx context.Context, req appport.SetSplitRatioRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxSetSplitRatio, daemon.MuxSetSplitRatioRequest(req), nil))
}

func (c *RPCClient) MoveTab(ctx context.Context, req appport.MoveTabRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxMoveTab, daemon.MuxMoveTabRequest(req), nil))
}

func (c *RPCClient) TogglePopup(ctx context.Context, req appport.PopupRequest) (appport.PopupResult, error) {
	var resp rpcPopupResponse
	if err := c.control(ctx, daemon.ActionMuxPopup, daemon.MuxPopupRequest{
		Target:    req.Workspace,
		Cmd:       req.Cmd,
		Dir:       req.Dir,
		Title:     req.Title,
		WidthPct:  req.WidthPct,
		HeightPct: req.HeightPct,
		Toggle:    req.Toggle,
	}, &resp); err != nil {
		return appport.PopupResult{}, mapRPCErr(err)
	}
	res := daemon.MuxPopupResult{
		OK:       resp.OK,
		Visible:  resp.Visible,
		Floating: resp.Floating,
	}
	if res.Floating == nil && resp.Pane != nil {
		res.Floating = &appport.FloatingPaneInfo{
			PaneID:  resp.Pane.PaneID,
			PaneUID: resp.Pane.UID,
			Kind:    resp.Pane.Kind,
			Title:   resp.Pane.Title,
			Visible: resp.Visible,
			Width:   resp.Pane.Width,
			Height:  resp.Pane.Height,
		}
	}
	return res, nil
}

func (c *RPCClient) ClosePopup(ctx context.Context, workspace string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxPopup, daemon.MuxPopupRequest{
		Target: workspace,
		Close:  true,
	}, nil))
}

func syncInputTarget(workspace, tab string) string {
	ws := strings.TrimSpace(workspace)
	tb := strings.TrimSpace(tab)
	switch {
	case tb == "":
		return ws
	case ws == "" || strings.Contains(tb, ":") || daemon.ValidEntityUID(tb, daemon.UIDPrefixTab):
		return tb
	default:
		return ws + ":" + tb
	}
}

func (c *RPCClient) ToggleSyncInput(ctx context.Context, workspace, tab string) (bool, error) {
	var resp daemon.MuxSyncInputResponse
	if err := c.control(ctx, daemon.ActionMuxSyncInput, daemon.MuxSyncInputRequest{
		Target: syncInputTarget(workspace, tab),
		Mode:   "toggle",
	}, &resp); err != nil {
		return false, mapRPCErr(err)
	}
	return resp.SyncInput, nil
}
