package server

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/session"
	"dodo/internal/server/muxrpc"
)

func layoutNodeSpecToAppPort(n *session.LayoutNodeSpec) *appport.LayoutNodeSpec {
	if n == nil {
		return nil
	}
	return &appport.LayoutNodeSpec{
		Axis:    n.Axis,
		Ratio:   n.Ratio,
		PaneID:  n.PaneID,
		PaneUID: n.UID,
		Left:    layoutNodeSpecToAppPort(n.Left),
		Right:   layoutNodeSpecToAppPort(n.Right),
	}
}

func tabInfoToAppPort(t muxrpc.TabInfo) appport.TabInfo {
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
		SyncInput:    t.SyncInput,
		Layout:       layoutNodeSpecToAppPort(t.Layout),
	}
}

func paneInfoToAppPort(ws muxrpc.WorkspaceInfo, p muxrpc.PaneInfo) appport.PaneInfo {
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
		GroupID:            p.GroupID,
		OwnerGroupID:       p.OwnerGroupID,
		BotID:              p.BotID,
		OwnerBotID:         p.OwnerBotID,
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
		ExitErr:            p.ExitErr,
		State:              p.State,
		ExternalAgent:      p.ExternalAgent,
		ExternalState:      p.ExternalAgentState,
		ExternalTool:       p.ExternalAgentTool,
		PendingPermissions: p.PendingPermissions,
		Blocked:            p.Blocked,
		BlockSource:        p.BlockSource,
		BlockSummary:       p.BlockSummary,
		ActiveTermTab:      p.ActiveTermTab,
		TermTabs:           append([]appport.TerminalTabInfo(nil), p.TermTabs...),
	}
}

func workspaceInfoToAppPort(ws muxrpc.WorkspaceInfo) appport.WorkspaceInfo {
	tabs := make([]appport.TabInfo, 0, len(ws.Tabs))
	for _, t := range ws.Tabs {
		tabs = append(tabs, tabInfoToAppPort(t))
	}
	var floating *appport.FloatingPaneInfo
	if ws.Floating != nil {
		cp := *ws.Floating
		floating = &cp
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
		Floating:       floating,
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

func (c *localAppClient) ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.WorkspaceSnapshot{}, err
	}
	raw := c.disp.ListWorkspacesDomain(muxrpc.ListRequest{})
	ver := raw.StructuralRevision
	if ver == 0 {
		ver = raw.EventSeq
	}
	out := appport.WorkspaceSnapshot{
		DaemonID:          raw.DaemonID,
		Version:           ver,
		AttachedClients:   raw.AttachedClients,
		ActiveWorkspaceID: raw.ActiveWSID,
	}
	for _, ws := range raw.Workspaces {
		wsInfo := workspaceInfoToAppPort(ws)
		for _, p := range ws.Panes {
			pi := paneInfoToAppPort(ws, p)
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
	if err := c.requireReady(ctx); err != nil {
		return appport.WorkspaceInfo{}, err
	}
	ws, err := c.disp.NewWorkspaceDomain(ctx, muxrpc.NewWorkspaceRequest{Title: title})
	if err != nil {
		return appport.WorkspaceInfo{}, mapControlErr(err)
	}
	return workspaceInfoToAppPort(ws), nil
}

func (c *localAppClient) SwitchWorkspace(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.FocusTargetDomain(muxrpc.TargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) KillWorkspace(ctx context.Context, target string, removeWorktree bool) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.KillWorkspaceDomain(ctx, muxrpc.TargetRequest{Target: target, RemoveWorktree: removeWorktree})
	return mapControlErr(err)
}

func (c *localAppClient) RenameWorkspace(ctx context.Context, target, title string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.RenameWorkspaceDomain(muxrpc.RenameRequest{Workspace: target, Title: title})
	return mapControlErr(err)
}

func (c *localAppClient) NewTab(ctx context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.NewTabResult{}, err
	}
	resp, err := c.disp.NewTabDomain(muxrpc.NewTabRequest{
		Workspace: req.Workspace,
		Kind:      req.Kind,
		Title:     req.Title,
		Agent:     req.Agent,
		BotID:     req.BotID,
		Focus:     req.Focus,
	})
	if err != nil {
		return appport.NewTabResult{}, mapControlErr(err)
	}
	return appport.NewTabResult{
		Tab:  tabInfoToAppPort(resp.Tab),
		Pane: paneInfoToAppPort(muxrpc.WorkspaceInfo{ID: resp.Pane.WorkspaceID}, resp.Pane),
	}, nil
}

func okResultToTabAction(resp muxrpc.OKResult) appport.TabActionResult {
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
	if err := c.requireReady(ctx); err != nil {
		return appport.TabActionResult{}, err
	}
	resp, err := c.disp.SwitchTabDomain(muxrpc.SwitchTabRequest{Workspace: workspace, Tab: tab})
	if err != nil {
		return appport.TabActionResult{}, mapControlErr(err)
	}
	return okResultToTabAction(resp), nil
}

func (c *localAppClient) CloseTab(ctx context.Context, workspace, tab string, force bool) (appport.TabActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.TabActionResult{}, err
	}
	resp, err := c.disp.KillTabDomain(muxrpc.KillTabRequest{Workspace: workspace, Tab: tab, Force: force})
	if err != nil {
		return appport.TabActionResult{}, mapControlErr(err)
	}
	return okResultToTabAction(resp), nil
}

func (c *localAppClient) RenameTab(ctx context.Context, workspace, tab, title string) (appport.TabActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.TabActionResult{}, err
	}
	resp, err := c.disp.RenameTabDomain(muxrpc.RenameRequest{Workspace: workspace, Tab: tab, Title: title})
	if err != nil {
		return appport.TabActionResult{}, mapControlErr(err)
	}
	return okResultToTabAction(resp), nil
}

func (c *localAppClient) SplitPane(ctx context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.PaneInfo{}, err
	}
	axis := "horizontal"
	if strings.EqualFold(req.Direction, "down") || strings.EqualFold(req.Direction, "vertical") {
		axis = "vertical"
	}
	pane, err := c.disp.SplitPaneDomain(muxrpc.SplitRequest{
		Target: req.Target,
		Axis:   axis,
		Kind:   req.Kind,
		Agent:  req.Agent,
		BotID:  req.BotID,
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
	return paneInfoToAppPort(muxrpc.WorkspaceInfo{ID: pane.WorkspaceID}, pane), nil
}

func (c *localAppClient) FocusPane(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.FocusTargetDomain(muxrpc.TargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ClosePane(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.KillPaneDomain(muxrpc.TargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ResizePane(ctx context.Context, req appport.ResizePaneRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.ResizePaneDomain(muxrpc.ResizeRequest{Target: req.Target, Dir: req.Direction, Step: req.Step})
	return mapControlErr(err)
}

func (c *localAppClient) ZoomPane(ctx context.Context, target, mode string) (appport.ZoomPaneResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ZoomPaneResult{}, err
	}
	resp, err := c.disp.ZoomPaneDomain(muxrpc.ZoomRequest{Target: target, Mode: mode})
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

func (c *localAppClient) SwapPane(ctx context.Context, source, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.SwapPaneDomain(muxrpc.SwapPaneRequest{Source: source, Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ApplyLayoutPreset(ctx context.Context, workspace, tab, preset string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.ApplyLayoutPresetDomain(muxrpc.LayoutPresetRequest{Workspace: workspace, Tab: tab, Preset: preset})
	return mapControlErr(err)
}

func (c *localAppClient) BalanceLayout(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.BalanceLayoutDomain(muxrpc.TargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) HidePane(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.HidePaneDomain(muxrpc.TargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ShowPane(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.ShowPaneDomain(muxrpc.TargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) RenamePane(ctx context.Context, target, title string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.RenamePaneDomain(muxrpc.RenameRequest{Target: target, Title: title})
	return mapControlErr(err)
}

func (c *localAppClient) RespawnPane(ctx context.Context, target string) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.RespawnPaneDomain(muxrpc.TargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) CapturePane(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return c.capturePane(ctx, target, lines, false)
}

func (c *localAppClient) CapturePaneANSI(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return c.capturePane(ctx, target, lines, true)
}

func (c *localAppClient) capturePane(ctx context.Context, target string, lines int, ansi bool) (appport.TerminalCapture, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.TerminalCapture{}, err
	}
	resp, err := c.disp.CapturePaneDomain(muxrpc.CaptureRequest{Target: target, LastLines: lines, ANSI: ansi})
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
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.SendToPaneDomain(ctx, muxrpc.SendRequest{
		Target:  req.Target,
		Args:    append([]string(nil), req.Args...),
		Literal: req.Literal,
		Paste:   req.Paste,
		Enter:   req.Enter,
	})
	return mapControlErr(err)
}

func (c *localAppClient) ResizeTerminal(ctx context.Context, target string, cols, rows int) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.ResizePaneDomain(muxrpc.ResizeRequest{Target: target, Cols: cols, Rows: rows})
	return mapControlErr(err)
}

func (c *localAppClient) FollowPane(ctx context.Context, req appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	return c.subscribeStream(ctx, muxrpc.SubscribeRequest{
		Kind:            "follow",
		Target:          req.Target,
		ScrollbackLines: req.ScrollbackLines,
		ANSI:            req.ANSI,
		IncludeSnapshot: req.IncludeSnapshot,
	})
}
