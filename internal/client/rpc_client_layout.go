package client

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func toLayoutNodeSpec(n *daemon.MuxLayoutNodeSpec) *appport.LayoutNodeSpec {
	if n == nil {
		return nil
	}
	return &appport.LayoutNodeSpec{
		Axis:    n.Axis,
		Ratio:   n.Ratio,
		PaneID:  n.PaneID,
		PaneUID: n.UID,
		Left:    toLayoutNodeSpec(n.Left),
		Right:   toLayoutNodeSpec(n.Right),
	}
}

func toTabInfo(t daemon.MuxTabInfo) appport.TabInfo {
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
		Layout:       toLayoutNodeSpec(t.Layout),
	}
}

func toPaneInfo(ws daemon.MuxWorkspaceInfo, p daemon.MuxPaneInfo) appport.PaneInfo {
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

func toWorkspaceInfo(ws daemon.MuxWorkspaceInfo) appport.WorkspaceInfo {
	tabs := make([]appport.TabInfo, 0, len(ws.Tabs))
	for _, t := range ws.Tabs {
		tabs = append(tabs, toTabInfo(t))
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

type rpcMuxTabInfo struct {
	daemon.MuxTabInfo
	SyncInput bool `json:"syncInput,omitempty"`
}

type rpcMuxPaneInfo struct {
	daemon.MuxPaneInfo
	ActiveTermTab int                       `json:"activeTermTab,omitempty"`
	TermTabs      []appport.TerminalTabInfo `json:"termTabs,omitempty"`
}

type rpcMuxWorkspaceInfo struct {
	daemon.MuxWorkspaceInfo
	Floating *daemon.MuxFloatingPaneInfo `json:"floating,omitempty"`
	Tabs     []rpcMuxTabInfo             `json:"tabs,omitempty"`
	Panes    []rpcMuxPaneInfo            `json:"panes"`
}

type rpcMuxListResponse struct {
	daemon.MuxListResponse
	Workspaces []rpcMuxWorkspaceInfo `json:"workspaces"`
}

func (c *RPCClient) ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error) {
	var raw rpcMuxListResponse
	if err := c.control(ctx, daemon.ActionMuxList, daemon.MuxListRequest{}, &raw); err != nil {
		return appport.WorkspaceSnapshot{}, mapRPCErr(err)
	}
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
		wsInfo := toWorkspaceInfo(ws.MuxWorkspaceInfo)
		if ws.Floating != nil {
			fp := *ws.Floating
			wsInfo.Floating = &fp
		}
		tabs := make([]appport.TabInfo, 0, len(ws.Tabs))
		for _, t := range ws.Tabs {
			ti := toTabInfo(t.MuxTabInfo)
			ti.SyncInput = t.SyncInput
			tabs = append(tabs, ti)
		}
		wsInfo.Tabs = tabs
		for _, p := range ws.Panes {
			pi := toPaneInfo(ws.MuxWorkspaceInfo, p.MuxPaneInfo)
			pi.ActiveTermTab = p.ActiveTermTab
			if len(p.TermTabs) > 0 {
				pi.TermTabs = append([]appport.TerminalTabInfo(nil), p.TermTabs...)
			}
			if p.PaneID == ws.ActivePaneID {
				wsInfo.ActivePaneUID = p.UID
				if ws.Active {
					out.ActivePaneUID = p.UID
				}
			}
			out.Panes = append(out.Panes, pi)
		}
		out.Workspaces = append(out.Workspaces, wsInfo)
	}
	return out, nil
}

func (c *RPCClient) NewWorkspace(ctx context.Context, title string) (appport.WorkspaceInfo, error) {
	var resp daemon.MuxNewWorkspaceResponse
	if err := c.control(ctx, daemon.ActionMuxNewWorkspace, daemon.MuxNewWorkspaceRequest{Title: title}, &resp); err != nil {
		return appport.WorkspaceInfo{}, mapRPCErr(err)
	}
	return toWorkspaceInfo(resp.Workspace), nil
}

func (c *RPCClient) SwitchWorkspace(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxFocus, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) KillWorkspace(ctx context.Context, target string, removeWorktree bool) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxKillWorkspace, daemon.MuxTargetRequest{Target: target, RemoveWorktree: removeWorktree}, nil))
}

func (c *RPCClient) RenameWorkspace(ctx context.Context, target, title string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxRenameWorkspace, daemon.MuxRenameRequest{Workspace: target, Title: title}, nil))
}

func (c *RPCClient) NewTab(ctx context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	var resp daemon.MuxNewTabResponse
	if err := c.control(ctx, daemon.ActionMuxNewTab, req, &resp); err != nil {
		return appport.NewTabResult{}, mapRPCErr(err)
	}
	return appport.NewTabResult{
		Tab:  toTabInfo(resp.Tab),
		Pane: toPaneInfo(daemon.MuxWorkspaceInfo{ID: resp.Pane.WorkspaceID}, resp.Pane),
	}, nil
}

func toTabActionResult(resp daemon.MuxOKResponse) appport.TabActionResult {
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

func (c *RPCClient) SwitchTab(ctx context.Context, workspace, tab string) (appport.TabActionResult, error) {
	var resp daemon.MuxOKResponse
	if err := c.control(ctx, daemon.ActionMuxSwitchTab, daemon.MuxSwitchTabRequest{Workspace: workspace, Tab: tab}, &resp); err != nil {
		return appport.TabActionResult{}, mapRPCErr(err)
	}
	return toTabActionResult(resp), nil
}

func (c *RPCClient) CloseTab(ctx context.Context, workspace, tab string, force bool) (appport.TabActionResult, error) {
	var resp daemon.MuxOKResponse
	if err := c.control(ctx, daemon.ActionMuxKillTab, daemon.MuxKillTabRequest{Workspace: workspace, Tab: tab, Force: force}, &resp); err != nil {
		return appport.TabActionResult{}, mapRPCErr(err)
	}
	return toTabActionResult(resp), nil
}

func (c *RPCClient) RenameTab(ctx context.Context, workspace, tab, title string) (appport.TabActionResult, error) {
	var resp daemon.MuxOKResponse
	if err := c.control(ctx, daemon.ActionMuxRenameTab, daemon.MuxRenameRequest{Workspace: workspace, Tab: tab, Title: title}, &resp); err != nil {
		return appport.TabActionResult{}, mapRPCErr(err)
	}
	return toTabActionResult(resp), nil
}

func (c *RPCClient) SplitPane(ctx context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	axis := "horizontal"
	if strings.EqualFold(req.Direction, "down") || strings.EqualFold(req.Direction, "vertical") {
		axis = "vertical"
	}
	var resp daemon.MuxSplitResponse
	if err := c.control(ctx, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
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
	}, &resp); err != nil {
		return appport.PaneInfo{}, mapRPCErr(err)
	}
	return toPaneInfo(daemon.MuxWorkspaceInfo{ID: resp.Pane.WorkspaceID}, resp.Pane), nil
}

func (c *RPCClient) FocusPane(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxFocus, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) ClosePane(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxKillPane, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) ResizePane(ctx context.Context, req appport.ResizePaneRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxResize, daemon.MuxResizeRequest{Target: req.Target, Dir: req.Direction, Step: req.Step}, nil))
}

func (c *RPCClient) ZoomPane(ctx context.Context, target, mode string) (appport.ZoomPaneResult, error) {
	var resp daemon.MuxZoomResponse
	if err := c.control(ctx, daemon.ActionMuxZoom, daemon.MuxZoomRequest{Target: target, Mode: mode}, &resp); err != nil {
		return appport.ZoomPaneResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) SwapPane(ctx context.Context, source, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxSwapPane, daemon.MuxSwapPaneRequest{Source: source, Target: target}, nil))
}

func (c *RPCClient) ApplyLayoutPreset(ctx context.Context, workspace, tab, preset string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxLayout, daemon.MuxLayoutRequest{Workspace: workspace, Tab: tab, Preset: preset}, nil))
}

func (c *RPCClient) BalanceLayout(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxBalanceLayout, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) HidePane(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxHide, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) ShowPane(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxShow, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) RenamePane(ctx context.Context, target, title string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxRenamePane, daemon.MuxRenameRequest{Target: target, Title: title}, nil))
}

func (c *RPCClient) RespawnPane(ctx context.Context, target string) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxRespawnPane, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) CapturePane(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return c.capturePane(ctx, target, lines, false)
}

func (c *RPCClient) CapturePaneANSI(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return c.capturePane(ctx, target, lines, true)
}

func (c *RPCClient) capturePane(ctx context.Context, target string, lines int, ansi bool) (appport.TerminalCapture, error) {
	var resp daemon.MuxCaptureResponse
	if err := c.control(ctx, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{Target: target, LastLines: lines, ANSI: ansi}, &resp); err != nil {
		return appport.TerminalCapture{}, mapRPCErr(err)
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

func (c *RPCClient) SendTerminalInput(ctx context.Context, target, text string, enter bool) error {
	return c.SendTerminalKeys(ctx, appport.TerminalSendRequest{
		Target:  target,
		Args:    []string{text},
		Literal: true,
		Enter:   enter,
	})
}

func (c *RPCClient) SendTerminalKeys(ctx context.Context, req appport.TerminalSendRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxSend, daemon.MuxSendRequest{
		Target:  req.Target,
		Args:    append([]string(nil), req.Args...),
		Literal: req.Literal,
		Paste:   req.Paste,
		Enter:   req.Enter,
	}, nil))
}

func (c *RPCClient) ResizeTerminal(ctx context.Context, target string, cols, rows int) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxResize, daemon.MuxResizeRequest{Target: target, Cols: cols, Rows: rows}, nil))
}

func (c *RPCClient) FollowPane(ctx context.Context, req appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	return c.subscribeStream(ctx, daemon.MuxSubscribeRequest{
		Kind:            "follow",
		Target:          req.Target,
		ScrollbackLines: req.ScrollbackLines,
		ANSI:            req.ANSI,
		IncludeSnapshot: req.IncludeSnapshot,
	})
}
