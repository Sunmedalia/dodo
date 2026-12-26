package server

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/server/muxrpc"
)

var (
	_ appport.TerminalStreamPort   = (*localAppClient)(nil)
	_ appport.AgentStreamPort      = (*localAppClient)(nil)
	_ appport.WorkbenchSurfacePort = (*localAppClient)(nil)
)

// --- TerminalStreamPort ---

func (c *localAppClient) StreamTerminal(ctx context.Context, req appport.TerminalStreamRequest) (<-chan appport.TerminalFrame, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapControlErr(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	ch := make(chan appport.TerminalFrame, 64)
	ready := make(chan error, 1)
	readySent := false

	pushFrame := func(frame appport.TerminalFrame) error {
		select {
		case ch <- frame:
			return nil
		case <-subCtx.Done():
			return subCtx.Err()
		default:
			select {
			case <-ch:
			default:
			}
			frame.ResyncRequired = true
			if frame.ResyncReason == "" {
				frame.ResyncReason = appport.ResyncReasonBufferOverflow
			}
			select {
			case ch <- frame:
			case <-subCtx.Done():
				return subCtx.Err()
			default:
			}
			return nil
		}
	}

	go func() {
		defer close(ch)
		err := c.disp.SubscribeTerminalStream(subCtx, req, func() error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return nil
		}, func(frame appport.TerminalFrame) error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return pushFrame(frame)
		})
		if !readySent {
			ready <- mapControlErr(err)
			return
		}
		if err != nil && subCtx.Err() == nil {
			_ = pushFrame(appport.TerminalFrame{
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

func (c *localAppClient) FetchTerminalScrollback(ctx context.Context, req appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.TerminalScrollbackPage{}, err
	}
	page, err := c.disp.FetchTerminalScrollbackDomain(req)
	if err != nil {
		return appport.TerminalScrollbackPage{}, mapControlErr(err)
	}
	return page, nil
}

func (c *localAppClient) SendTerminalMouse(ctx context.Context, req appport.TerminalMouseRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.SendTerminalMouseDomain(req))
}

func (c *localAppClient) SendTerminalFocus(ctx context.Context, target string, focused bool) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.SendTerminalFocusDomain(target, focused))
}

func (c *localAppClient) ListTerminalTabs(ctx context.Context, target string) ([]appport.TerminalTabInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	tabs, err := c.disp.ListTerminalTabsDomain(target)
	if err != nil {
		return nil, mapControlErr(err)
	}
	if tabs == nil {
		return []appport.TerminalTabInfo{}, nil
	}
	return tabs, nil
}

func (c *localAppClient) NewTerminalTab(ctx context.Context, target, title string) (appport.TerminalTabInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.TerminalTabInfo{}, err
	}
	tab, err := c.disp.NewTerminalTabDomain(target, title)
	if err != nil {
		return appport.TerminalTabInfo{}, mapControlErr(err)
	}
	return tab, nil
}

func (c *localAppClient) SwitchTerminalTab(ctx context.Context, target string, tabIndex int) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.SwitchTerminalTabDomain(target, tabIndex))
}

func (c *localAppClient) CloseTerminalTab(ctx context.Context, target string, tabIndex int) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.CloseTerminalTabDomain(target, tabIndex))
}

func (c *localAppClient) RestartTerminalTab(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.RestartTerminalTabDomain(target))
}

// --- AgentStreamPort ---

func (c *localAppClient) StreamAgent(ctx context.Context, target string, sinceRevision uint64) (<-chan appport.AgentStreamEvent, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapControlErr(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	ch := make(chan appport.AgentStreamEvent, 128)
	ready := make(chan error, 1)
	readySent := false

	pushEv := func(ev appport.AgentStreamEvent) error {
		select {
		case ch <- ev:
			return nil
		case <-subCtx.Done():
			return subCtx.Err()
		default:
			select {
			case <-ch:
			default:
			}
			ev.ResyncRequired = true
			if ev.ResyncReason == "" {
				ev.ResyncReason = appport.ResyncReasonBufferOverflow
			}
			select {
			case ch <- ev:
			case <-subCtx.Done():
				return subCtx.Err()
			default:
			}
			return nil
		}
	}

	go func() {
		defer close(ch)
		err := c.disp.SubscribeAgentStream(subCtx, target, sinceRevision, func() error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return nil
		}, func(ev appport.AgentStreamEvent) error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return pushEv(ev)
		})
		if !readySent {
			ready <- mapControlErr(err)
			return
		}
		if err != nil && subCtx.Err() == nil {
			_ = pushEv(appport.AgentStreamEvent{
				Kind:           "resync_required",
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

// --- WorkbenchSurfacePort ---

func (c *localAppClient) SetSplitRatio(ctx context.Context, req appport.SetSplitRatioRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.SetSplitRatioDomain(req))
}

func (c *localAppClient) MoveTab(ctx context.Context, req appport.MoveTabRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.MoveTabDomain(req))
}

func (c *localAppClient) TogglePopup(ctx context.Context, req appport.PopupRequest) (appport.PopupResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.PopupResult{}, err
	}
	resp, err := c.disp.PopupDomain(muxrpc.PopupRequest{
		Target:      req.Workspace,
		Cmd:         req.Cmd,
		Dir:         req.Dir,
		Title:       req.Title,
		WidthPct:    req.WidthPct,
		HeightPct:   req.HeightPct,
		Toggle:      req.Toggle,
		CloseOnExit: req.CloseOnExit,
	})
	if err != nil {
		return appport.PopupResult{}, mapControlErr(err)
	}
	out := appport.PopupResult{
		OK:      resp.OK,
		Visible: resp.Visible,
	}
	if resp.Pane != nil {
		out.Floating = &appport.FloatingPaneInfo{
			PaneID:  resp.Pane.PaneID,
			PaneUID: resp.Pane.UID,
			Kind:    resp.Pane.Kind,
			Title:   resp.Pane.Title,
			Visible: resp.Visible,
			Width:   resp.Pane.Width,
			Height:  resp.Pane.Height,
		}
	}
	return out, nil
}

func (c *localAppClient) ClosePopup(ctx context.Context, workspace string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.PopupDomain(muxrpc.PopupRequest{
		Target: workspace,
		Close:  true,
	})
	return mapControlErr(err)
}

func (c *localAppClient) ToggleSyncInput(ctx context.Context, workspace, tab string) (bool, error) {
	if err := c.requireReady(ctx); err != nil {
		return false, err
	}
	resp, err := c.disp.SyncInputTabDomain(workspace, tab, "toggle")
	if err != nil {
		return false, mapControlErr(err)
	}
	return resp.SyncInput, nil
}
