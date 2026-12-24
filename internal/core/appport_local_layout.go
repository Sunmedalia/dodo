package core

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func daemonLayoutNodeToAppPort(n *daemon.MuxLayoutNodeSpec) *appport.LayoutNodeSpec {
	if n == nil {
		return nil
	}
	return &appport.LayoutNodeSpec{
		Axis:    n.Axis,
		Ratio:   n.Ratio,
		PaneID:  n.PaneID,
		PaneUID: n.UID,
		Left:    daemonLayoutNodeToAppPort(n.Left),
		Right:   daemonLayoutNodeToAppPort(n.Right),
	}
}

func daemonTabToAppPort(t daemon.MuxTabInfo) appport.TabInfo {
	return appport.TabInfo{
		ID:           t.ID,
		WorkspaceID:  t.WorkspaceID,
		Index:        t.Index,
		Ref:          t.Ref,
		UID:          t.UID,
		Title:        t.Title,
		Active:       t.Active,
		ActivePaneID: t.ActivePaneID,
		ZoomedPaneID: t.ZoomedPaneID,
		PaneCount:    t.PaneCount,
		HiddenCount:  t.HiddenCount,
		Layout:       daemonLayoutNodeToAppPort(t.Layout),
	}
}

func daemonPaneToAppPort(ws daemon.MuxWorkspaceInfo, p daemon.MuxPaneInfo) appport.PaneInfo {
	wsID := p.WorkspaceID
	if wsID == 0 {
		wsID = ws.ID
	}
	wsTitle := p.WorkspaceTitle
	if wsTitle == "" {
		wsTitle = ws.Title
	}
	return appport.PaneInfo{
		WorkspaceID:        wsID,
		WorkspaceTitle:     wsTitle,
		TabID:              p.TabID,
		TabIndex:           p.TabIndex,
		TabTitle:           p.TabTitle,
		PaneID:             p.PaneID,
		Ref:                p.Ref,
		UID:                p.UID,
		Kind:               p.Kind,
		Title:              p.Title,
		Branch:             p.Branch,
		CWD:                p.CWD,
		Width:              p.Width,
		Height:             p.Height,
		Focused:            p.Focused,
		Zoomed:             p.Zoomed,
		Collapsed:          p.Collapsed,
		Foreground:         p.Foreground,
		AltScreen:          p.AltScreen,
		Exited:             p.Exited,
		ExitCode:           p.ExitCode,
		State:              p.State,
		AgentID:            p.AgentID,
		AgentState:         p.AgentState,
		AgentTurnActive:    p.AgentTurnActive,
		ExternalAgent:      p.ExternalAgent,
		ExternalState:      p.ExternalAgentState,
		PendingPermissions: p.PendingPermissions,
		Blocked:            p.Blocked,
		BlockSummary:       p.BlockSummary,
	}
}

func daemonWorkspaceToAppPort(ws daemon.MuxWorkspaceInfo) appport.WorkspaceInfo {
	tabs := make([]appport.TabInfo, 0, len(ws.Tabs))
	for _, t := range ws.Tabs {
		tabs = append(tabs, daemonTabToAppPort(t))
	}
	info := appport.WorkspaceInfo{
		ID:             ws.ID,
		Ref:            ws.Ref,
		UID:            ws.UID,
		Title:          ws.Title,
		Root:           ws.WorkRoot,
		Branch:         ws.Branch,
		IsWorktree:     ws.Worktree,
		Active:         ws.Active,
		ActiveTabID:    ws.ActiveTabID,
		ActivePaneID:   ws.ActivePaneID,
		ZoomedPaneID:   ws.ZoomedPaneID,
		SetupState:     ws.SetupState,
		SetupMessage:   ws.SetupMessage,
		PendingReviews: ws.PendingReviews,
		Tabs:           tabs,
	}
	for _, p := range ws.Panes {
		if p.PaneID == ws.ActivePaneID {
			info.ActivePaneUID = p.UID
			break
		}
	}
	return info
}

func (c *localAppClient) ListWorkspaces(_ context.Context) (appport.WorkspaceSnapshot, error) {
	if err := c.requireManager(); err != nil {
		return appport.WorkspaceSnapshot{}, err
	}
	raw := c.m.muxList(daemon.MuxListRequest{})
	ver := raw.StructuralRevision
	if ver == 0 {
		ver = raw.EventSeq
	}
	out := appport.WorkspaceSnapshot{
		DaemonID:          raw.DaemonID,
		Version:           ver,
		ActiveWorkspaceID: raw.ActiveWSID,
	}
	for _, ws := range raw.Workspaces {
		wsInfo := daemonWorkspaceToAppPort(ws)
		for _, p := range ws.Panes {
			pi := daemonPaneToAppPort(ws, p)
			if p.PaneID == ws.ActivePaneID && ws.Active {
				out.ActivePaneUID = p.UID
			}
			out.Panes = append(out.Panes, pi)
		}
		out.Workspaces = append(out.Workspaces, wsInfo)
	}
	return out, nil
}

func (c *localAppClient) NewWorkspace(ctx context.Context, title string) (appport.WorkspaceInfo, error) {
	if err := c.requireManager(); err != nil {
		return appport.WorkspaceInfo{}, err
	}
	resp, err := c.m.muxNewWorkspace(ctx, daemon.MuxNewWorkspaceRequest{Title: title})
	if err != nil {
		return appport.WorkspaceInfo{}, mapControlErr(err)
	}
	return daemonWorkspaceToAppPort(resp.Workspace), nil
}

func (c *localAppClient) SwitchWorkspace(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxFocus(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) KillWorkspace(ctx context.Context, target string, removeWorktree bool) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxKillWorkspace(ctx, daemon.MuxTargetRequest{Target: target, RemoveWorktree: removeWorktree})
	return mapControlErr(err)
}

func (c *localAppClient) RenameWorkspace(_ context.Context, target, title string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxRenameWorkspace(daemon.MuxRenameRequest{Workspace: target, Title: title})
	return mapControlErr(err)
}

func (c *localAppClient) NewTab(_ context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.NewTabResult{}, err
	}
	resp, err := c.m.muxNewTab(daemon.MuxNewTabRequest{
		Workspace: req.Workspace,
		Kind:      req.Kind,
		Title:     req.Title,
		Agent:     req.Agent,
		Focus:     req.Focus,
	})
	if err != nil {
		return appport.NewTabResult{}, mapControlErr(err)
	}
	return appport.NewTabResult{
		Tab:  daemonTabToAppPort(resp.Tab),
		Pane: daemonPaneToAppPort(daemon.MuxWorkspaceInfo{ID: resp.Pane.WorkspaceID}, resp.Pane),
	}, nil
}

func daemonOKToTabAction(resp daemon.MuxOKResponse) appport.TabActionResult {
	return appport.TabActionResult{
		OK:           resp.OK,
		WorkspaceRef: resp.WorkspaceRef,
		TabRef:       resp.TabRef,
		PaneRef:      resp.PaneRef,
		PaneUID:      resp.PaneUID,
		WorkspaceID:  resp.WorkspaceID,
		TabID:        resp.TabID,
		PaneID:       resp.PaneID,
	}
}

func (c *localAppClient) SwitchTab(ctx context.Context, workspace, tab string) (appport.TabActionResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.TabActionResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.TabActionResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxSwitchTab(daemon.MuxSwitchTabRequest{Workspace: workspace, Tab: tab})
	if err != nil {
		return appport.TabActionResult{}, mapControlErr(err)
	}
	return daemonOKToTabAction(resp), nil
}

func (c *localAppClient) CloseTab(ctx context.Context, workspace, tab string, force bool) (appport.TabActionResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.TabActionResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.TabActionResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxKillTab(daemon.MuxKillTabRequest{Workspace: workspace, Tab: tab, Force: force})
	if err != nil {
		return appport.TabActionResult{}, mapControlErr(err)
	}
	return daemonOKToTabAction(resp), nil
}

func (c *localAppClient) RenameTab(ctx context.Context, workspace, tab, title string) (appport.TabActionResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.TabActionResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.TabActionResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxRenameTab(daemon.MuxRenameRequest{Workspace: workspace, Tab: tab, Title: title})
	if err != nil {
		return appport.TabActionResult{}, mapControlErr(err)
	}
	return daemonOKToTabAction(resp), nil
}

func (c *localAppClient) SplitPane(_ context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	if err := c.requireManager(); err != nil {
		return appport.PaneInfo{}, err
	}
	axis := "horizontal"
	if strings.EqualFold(req.Direction, "down") || strings.EqualFold(req.Direction, "vertical") {
		axis = "vertical"
	}
	resp, err := c.m.muxSplit(daemon.MuxSplitRequest{
		Target: req.Target,
		Axis:   axis,
		Kind:   req.Kind,
		Agent:  req.Agent,
		Cmd:    req.Cmd,
		Dir:    req.Dir,
		Title:  req.Title,
		Ratio:  req.Ratio,
		Before: req.Before,
		Focus:  req.Focus,
	})
	if err != nil {
		return appport.PaneInfo{}, mapControlErr(err)
	}
	return daemonPaneToAppPort(daemon.MuxWorkspaceInfo{ID: resp.Pane.WorkspaceID}, resp.Pane), nil
}

func (c *localAppClient) FocusPane(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxFocus(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ClosePane(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxKillPane(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ResizePane(_ context.Context, req appport.ResizePaneRequest) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxResize(daemon.MuxResizeRequest{Target: req.Target, Dir: req.Direction, Step: req.Step})
	return mapControlErr(err)
}

func (c *localAppClient) ZoomPane(_ context.Context, target, mode string) (appport.ZoomPaneResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.ZoomPaneResult{}, err
	}
	resp, err := c.m.muxZoom(daemon.MuxZoomRequest{Target: target, Mode: mode})
	if err != nil {
		return appport.ZoomPaneResult{}, mapControlErr(err)
	}
	return appport.ZoomPaneResult{
		WorkspaceID:  resp.WorkspaceID,
		PaneID:       resp.PaneID,
		Zoomed:       resp.Zoomed,
		ZoomedPaneID: resp.ZoomedPaneID,
	}, nil
}

func (c *localAppClient) SwapPane(_ context.Context, source, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxSwapPane(daemon.MuxSwapPaneRequest{Source: source, Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ApplyLayoutPreset(_ context.Context, workspace, tab, preset string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxLayout(daemon.MuxLayoutRequest{Workspace: workspace, Tab: tab, Preset: preset})
	return mapControlErr(err)
}

func (c *localAppClient) BalanceLayout(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxBalanceLayout(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) HidePane(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxHide(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ShowPane(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxShow(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) RenamePane(_ context.Context, target, title string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxRenamePane(daemon.MuxRenameRequest{Target: target, Title: title})
	return mapControlErr(err)
}

func (c *localAppClient) RespawnPane(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxRespawnPane(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) CapturePane(_ context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return c.capturePane(target, lines, false)
}

func (c *localAppClient) CapturePaneANSI(_ context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return c.capturePane(target, lines, true)
}

func (c *localAppClient) capturePane(target string, lines int, ansi bool) (appport.TerminalCapture, error) {
	if err := c.requireManager(); err != nil {
		return appport.TerminalCapture{}, err
	}
	resp, err := c.m.muxCapture(daemon.MuxCaptureRequest{Target: target, LastLines: lines, ANSI: ansi})
	if err != nil {
		return appport.TerminalCapture{}, mapControlErr(err)
	}
	capOut := appport.TerminalCapture{
		WorkspaceID: resp.WorkspaceID,
		PaneID:      resp.PaneID,
		PaneUID:     resp.PaneUID,
		Width:       resp.Width,
		Height:      resp.Height,
		AltScreen:   resp.AltScreen,
		Exited:      resp.Exited,
		ExitCode:    resp.ExitCode,
		FeedSeq:     resp.FeedSeq,
		Foreground:  resp.Foreground,
		ANSI:        ansi,
		Text:        resp.Text,
		Lines:       append([]string(nil), resp.Lines...),
	}
	if resp.Cursor != nil {
		capOut.CursorX = resp.Cursor.X
		capOut.CursorY = resp.Cursor.Y
		capOut.CursorVisible = resp.Cursor.Visible
	}
	return capOut, nil
}

func (c *localAppClient) SendTerminalInput(ctx context.Context, target, text string, enter bool) error {
	return c.SendTerminalKeys(ctx, appport.TerminalSendRequest{
		Target:  target,
		Args:    []string{text},
		Literal: true,
		Enter:   enter,
	})
}

func (c *localAppClient) SendTerminalKeys(ctx context.Context, req appport.TerminalSendRequest) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxSend(ctx, daemon.MuxSendRequest{
		Target:  req.Target,
		Args:    append([]string(nil), req.Args...),
		Literal: req.Literal,
		Paste:   req.Paste,
		Enter:   req.Enter,
	})
	return mapControlErr(err)
}

func (c *localAppClient) ResizeTerminal(_ context.Context, target string, cols, rows int) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxResize(daemon.MuxResizeRequest{Target: target, Cols: cols, Rows: rows})
	return mapControlErr(err)
}

func (c *localAppClient) FollowPane(ctx context.Context, req appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	return c.subscribeStream(ctx, daemon.MuxSubscribeRequest{
		Kind:            "follow",
		Target:          req.Target,
		ScrollbackLines: req.ScrollbackLines,
		ANSI:            req.ANSI,
		IncludeSnapshot: req.IncludeSnapshot,
	})
}
