package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
)

func (c *layoutController) currentState() (appport.WorkspaceSnapshot, LocalViewState) {
	if c.hooks.snapshot != nil {
		return c.hooks.snapshot()
	}
	return appport.WorkspaceSnapshot{}, LocalViewState{}
}

func (c *layoutController) refresh(ctx context.Context) error {
	if c.hooks.onRefresh != nil {
		return c.hooks.onRefresh(ctx)
	}
	return nil
}

func (c *layoutController) refreshFocused(ctx context.Context) error {
	if c.hooks.onRefreshFocused != nil {
		return c.hooks.onRefreshFocused(ctx)
	}
	return nil
}

func (c *layoutController) SplitFocused(ctx context.Context, direction, kind string) (appport.PaneInfo, error) {
	if c.port == nil {
		return appport.PaneInfo{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	_, view := c.currentState()
	pane, err := c.port.SplitPane(ctx, appport.SplitRequest{
		Target:    view.FocusedPaneUID,
		Direction: direction,
		Kind:      kind,
	})
	if err != nil {
		c.cb.err(err)
		return appport.PaneInfo{}, err
	}
	c.cb.clearErr()
	if pane.UID != "" && c.hooks.onFocusPane != nil {
		c.hooks.onFocusPane(pane.UID)
	}
	if c.hooks.onSetView != nil {
		c.hooks.onSetView(ViewWorkbench)
	}
	c.cb.persistentNotice(fmt.Sprintf("Split %s (%s)", direction, pane.Kind))
	_ = c.refresh(ctx)
	return pane, nil
}

func (c *layoutController) CloseFocusedPane(ctx context.Context) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	_, view := c.currentState()
	if view.FocusedPaneUID == "" {
		return appport.NewError(appport.CodeNotFound, "no focused pane")
	}
	if err := c.port.ClosePane(ctx, view.FocusedPaneUID); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.clearErr()
	c.cb.persistentNotice("Closed pane")
	return c.refresh(ctx)
}

func (c *layoutController) ZoomFocusedPane(ctx context.Context) (appport.ZoomPaneResult, error) {
	if c.port == nil {
		return appport.ZoomPaneResult{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	_, view := c.currentState()
	res, err := c.port.ZoomPane(ctx, view.FocusedPaneUID, "toggle")
	if err != nil {
		c.cb.err(err)
		return res, err
	}
	c.cb.clearErr()
	if res.Zoomed {
		c.cb.persistentNotice("Pane zoomed")
	} else {
		c.cb.persistentNotice("Pane unzoomed")
	}
	_ = c.refresh(ctx)
	return res, nil
}

func (c *layoutController) ResizeFocusedPane(ctx context.Context, dir string, step float64) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	_, view := c.currentState()
	if err := c.port.ResizePane(ctx, appport.ResizePaneRequest{
		Target:    view.FocusedPaneUID,
		Direction: dir,
		Step:      step,
	}); err != nil {
		c.cb.err(err)
		return err
	}
	return c.refresh(ctx)
}

func (c *layoutController) BalanceFocusedLayout(ctx context.Context) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	target := workspaceRef(ws, view.FocusedWorkspaceID)
	if err := c.port.BalanceLayout(ctx, target); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.persistentNotice("Layout balanced")
	return c.refresh(ctx)
}

func (c *layoutController) HideFocusedPane(ctx context.Context) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	_, view := c.currentState()
	if err := c.port.HidePane(ctx, view.FocusedPaneUID); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.clearErr()
	if c.hooks.onFocusPane != nil {
		c.hooks.onFocusPane("")
	}
	c.cb.persistentNotice("Hid pane")
	return c.refresh(ctx)
}

func (c *layoutController) ShowFocusedPane(ctx context.Context) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	target := ""
	for _, p := range ws.Panes {
		if p.Collapsed && p.WorkspaceID == view.FocusedWorkspaceID && (view.FocusedTabID == 0 || p.TabID == view.FocusedTabID) {
			target = p.UID
			break
		}
	}
	if target == "" {
		for _, p := range ws.Panes {
			if p.Collapsed && p.WorkspaceID == view.FocusedWorkspaceID {
				target = p.UID
				break
			}
		}
	}
	if target == "" {
		for _, p := range ws.Panes {
			if p.Collapsed {
				target = p.UID
				break
			}
		}
	}
	if target == "" {
		c.cb.notice("No hidden panes to show")
		return nil
	}
	if err := c.port.ShowPane(ctx, target); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.notice("Restored hidden pane")
	return c.refresh(ctx)
}

func (c *layoutController) RenameFocusedPane(ctx context.Context, title string) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	_, view := c.currentState()
	if err := c.port.RenamePane(ctx, view.FocusedPaneUID, title); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.notice("Renamed pane")
	return c.refresh(ctx)
}

func (c *layoutController) RespawnFocusedPane(ctx context.Context) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	_, view := c.currentState()
	if err := c.port.RespawnPane(ctx, view.FocusedPaneUID); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.notice("Respawned pane")
	return c.refresh(ctx)
}

func (c *layoutController) ApplyLayoutPreset(ctx context.Context, preset string) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	wsRef := workspaceRef(ws, view.FocusedWorkspaceID)
	tabRef := activeTabRef(ws, view)
	if err := c.port.ApplyLayoutPreset(ctx, wsRef, tabRef, preset); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.notice("Applied layout: " + preset)
	return c.refresh(ctx)
}

func (c *layoutController) NewTab(ctx context.Context, kind, title string) (appport.NewTabResult, error) {
	if c.port == nil {
		return appport.NewTabResult{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	res, err := c.port.NewTab(ctx, appport.NewTabRequest{
		Workspace: workspaceRef(ws, view.FocusedWorkspaceID),
		Kind:      kind,
		Title:     title,
	})
	if err != nil {
		c.cb.err(err)
		return res, err
	}
	c.cb.clearErr()
	if c.hooks.onFocusTab != nil {
		c.hooks.onFocusTab(res.Tab.ID, res.Pane.UID)
	}
	c.cb.persistentNotice(fmt.Sprintf("Opened tab %s", res.Tab.Title))
	_ = c.refresh(ctx)
	return res, nil
}

func (c *layoutController) SwitchTab(ctx context.Context, tabSpec string) error {
	wsSnap, view := c.currentState()
	ws := findWorkspace(wsSnap, view.FocusedWorkspaceID)
	if ws == nil || len(ws.Tabs) == 0 {
		return appport.NewError(appport.CodeNotFound, "no tabs in focused workspace")
	}
	curIdx := 0
	if curTab := findActiveTab(ws, view.FocusedTabID); curTab != nil {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == curTab.ID {
				curIdx = i
				break
			}
		}
	}
	spec := strings.TrimSpace(tabSpec)
	targetIdx := -1
	switch strings.ToLower(spec) {
	case "next":
		targetIdx = (curIdx + 1) % len(ws.Tabs)
	case "prev":
		targetIdx = (curIdx - 1 + len(ws.Tabs)) % len(ws.Tabs)
	default:
		for i, t := range ws.Tabs {
			if strings.EqualFold(t.Ref, spec) || strings.EqualFold(t.UID, spec) ||
				strings.EqualFold(t.Title, spec) || fmt.Sprintf("t%d", t.ID) == strings.ToLower(spec) ||
				fmt.Sprintf("%d", t.Index) == spec {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 || targetIdx >= len(ws.Tabs) {
		return appport.NewError(appport.CodeNotFound, "tab not found: "+tabSpec)
	}
	chosen := ws.Tabs[targetIdx]
	var nextPaneUID string
	for _, p := range wsSnap.Panes {
		if p.WorkspaceID == ws.ID && p.TabID == chosen.ID && p.PaneID == chosen.ActivePaneID {
			nextPaneUID = p.UID
			break
		}
	}
	if nextPaneUID == "" {
		for _, p := range wsSnap.Panes {
			if p.WorkspaceID == ws.ID && p.TabID == chosen.ID {
				nextPaneUID = p.UID
				break
			}
		}
	}
	// Multi-client focus isolation: switching tabs updates ONLY this client's local focus.
	if c.hooks.onFocusTab != nil {
		c.hooks.onFocusTab(chosen.ID, nextPaneUID)
	}
	c.cb.clearErr()
	c.cb.persistentNotice(fmt.Sprintf("Switched to tab %s", chosen.Title))
	return c.refreshFocused(ctx)
}

func (c *layoutController) CloseActiveTab(ctx context.Context) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	wsRef := workspaceRef(ws, view.FocusedWorkspaceID)
	tabRef := activeTabRef(ws, view)
	if _, err := c.port.CloseTab(ctx, wsRef, tabRef, false); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.clearErr()
	if c.hooks.onFocusTab != nil {
		c.hooks.onFocusTab(0, "")
	}
	c.cb.persistentNotice("Closed tab")
	return c.refresh(ctx)
}

func (c *layoutController) RenameActiveTab(ctx context.Context, title string) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	if _, err := c.port.RenameTab(ctx, workspaceRef(ws, view.FocusedWorkspaceID), activeTabRef(ws, view), title); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.notice("Renamed tab")
	return c.refresh(ctx)
}

func (c *layoutController) CreateWorkspace(ctx context.Context, title string) (appport.WorkspaceInfo, error) {
	if c.port == nil {
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, err := c.port.NewWorkspace(ctx, title)
	if err != nil {
		c.cb.err(err)
		return ws, err
	}
	c.cb.clearErr()
	if c.hooks.onFocusWorkspace != nil {
		c.hooks.onFocusWorkspace(ws.ID, ws.ActivePaneUID)
	}
	c.cb.persistentNotice("Created workspace " + ws.Title)
	_ = c.refresh(ctx)
	return ws, nil
}

func (c *layoutController) RenameFocusedWorkspace(ctx context.Context, title string) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	if err := c.port.RenameWorkspace(ctx, workspaceRef(ws, view.FocusedWorkspaceID), title); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.notice("Renamed workspace")
	return c.refresh(ctx)
}

func (c *layoutController) KillFocusedWorkspace(ctx context.Context) error {
	if c.port == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, view := c.currentState()
	if err := c.port.KillWorkspace(ctx, workspaceRef(ws, view.FocusedWorkspaceID), false); err != nil {
		c.cb.err(err)
		return err
	}
	c.cb.notice("Closed workspace")
	return c.refresh(ctx)
}

func (c *layoutController) FocusDirection(ctx context.Context, dir string) error {
	_, view := c.currentState()
	rects := c.LastPaneRects()
	neighbor, ok := FindDirectionalNeighbor(rects, view.FocusedPaneUID, dir)
	if !ok || neighbor.PaneUID == "" {
		return nil
	}
	// Multi-client focus isolation: directional focus stays strictly client-local.
	if c.hooks.onFocusPane != nil {
		c.hooks.onFocusPane(neighbor.PaneUID)
	}
	return c.refreshFocused(ctx)
}

func activeTabRef(ws appport.WorkspaceSnapshot, view LocalViewState) string {
	activeWS := findWorkspace(ws, view.FocusedWorkspaceID)
	tab := findActiveTab(activeWS, view.FocusedTabID)
	if tab == nil {
		return ""
	}
	if tab.Ref != "" {
		return tab.Ref
	}
	if tab.ID > 0 {
		return fmt.Sprintf("t%d", tab.ID)
	}
	return ""
}
