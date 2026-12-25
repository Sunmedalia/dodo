package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// Rect is a pure UI terminal cell rectangle.
type Rect struct {
	X, Y, W, H int
}

// Contains reports whether cell (x, y) lies inside r.
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// PaneRect binds one laid-out pane to its screen rectangle.
type PaneRect struct {
	PaneID  int
	PaneUID string
	Rect    Rect
}

// ComputeBSP recursively lays out a pure appport.LayoutNodeSpec BSP tree inside bounds.
func ComputeBSP(root *appport.LayoutNodeSpec, bounds Rect) []PaneRect {
	if root == nil || bounds.W <= 0 || bounds.H <= 0 {
		return nil
	}
	if root.Left == nil && root.Right == nil {
		return []PaneRect{{PaneID: root.PaneID, PaneUID: root.PaneUID, Rect: bounds}}
	}
	ratio := root.Ratio
	if ratio < 0.15 {
		ratio = 0.5
	}
	if ratio > 0.85 {
		ratio = 0.85
	}
	var leftR, rightR Rect
	if strings.EqualFold(root.Axis, "vertical") {
		topH := int(float64(bounds.H) * ratio)
		if topH < 3 {
			topH = min(3, bounds.H)
		}
		if bounds.H-topH < 3 && bounds.H >= 6 {
			topH = bounds.H - 3
		}
		leftR = Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: topH}
		rightR = Rect{X: bounds.X, Y: bounds.Y + topH, W: bounds.W, H: max(0, bounds.H-topH)}
	} else {
		leftW := int(float64(bounds.W) * ratio)
		if leftW < 10 {
			leftW = min(10, bounds.W)
		}
		if bounds.W-leftW < 10 && bounds.W >= 20 {
			leftW = bounds.W - 10
		}
		leftR = Rect{X: bounds.X, Y: bounds.Y, W: leftW, H: bounds.H}
		rightR = Rect{X: bounds.X + leftW, Y: bounds.Y, W: max(0, bounds.W-leftW), H: bounds.H}
	}
	out := ComputeBSP(root.Left, leftR)
	out = append(out, ComputeBSP(root.Right, rightR)...)
	return out
}

// FindDirectionalNeighbor finds the closest laid-out pane in dir ("left"|"right"|"up"|"down").
func FindDirectionalNeighbor(rects []PaneRect, focusedUID string, dir string) (PaneRect, bool) {
	var cur *PaneRect
	for i := range rects {
		if rects[i].PaneUID == focusedUID {
			cur = &rects[i]
			break
		}
	}
	if cur == nil {
		return PaneRect{}, false
	}
	cx := cur.Rect.X + cur.Rect.W/2
	cy := cur.Rect.Y + cur.Rect.H/2
	overlapLen := func(a0, a1, b0, b1 int) int {
		lo := max(a0, b0)
		hi := min(a1, b1)
		if hi > lo {
			return hi - lo
		}
		return 0
	}
	bestScore := int(1 << 30)
	bestIdx := -1
	for i, cand := range rects {
		if cand.PaneUID == focusedUID {
			continue
		}
		nx := cand.Rect.X + cand.Rect.W/2
		ny := cand.Rect.Y + cand.Rect.H/2
		var primary, secondary, ov int
		switch dir {
		case "left":
			if cand.Rect.X+cand.Rect.W > cur.Rect.X {
				continue
			}
			primary = cur.Rect.X - (cand.Rect.X + cand.Rect.W)
			secondary = absInt(ny - cy)
			ov = overlapLen(cur.Rect.Y, cur.Rect.Y+cur.Rect.H, cand.Rect.Y, cand.Rect.Y+cand.Rect.H)
		case "right":
			if cand.Rect.X < cur.Rect.X+cur.Rect.W {
				continue
			}
			primary = cand.Rect.X - (cur.Rect.X + cur.Rect.W)
			secondary = absInt(ny - cy)
			ov = overlapLen(cur.Rect.Y, cur.Rect.Y+cur.Rect.H, cand.Rect.Y, cand.Rect.Y+cand.Rect.H)
		case "up":
			if cand.Rect.Y+cand.Rect.H > cur.Rect.Y {
				continue
			}
			primary = cur.Rect.Y - (cand.Rect.Y + cand.Rect.H)
			secondary = absInt(nx - cx)
			ov = overlapLen(cur.Rect.X, cur.Rect.X+cur.Rect.W, cand.Rect.X, cand.Rect.X+cand.Rect.W)
		case "down":
			if cand.Rect.Y < cur.Rect.Y+cur.Rect.H {
				continue
			}
			primary = cand.Rect.Y - (cur.Rect.Y + cur.Rect.H)
			secondary = absInt(nx - cx)
			ov = overlapLen(cur.Rect.X, cur.Rect.X+cur.Rect.W, cand.Rect.X, cand.Rect.X+cand.Rect.W)
		default:
			return PaneRect{}, false
		}
		score := primary*100 + secondary
		if ov == 0 {
			score += 1_000_000
		}
		if score < bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return PaneRect{}, false
	}
	return rects[bestIdx], true
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// --- Layout, Tab, and Workspace Command Methods ---

func (a *App) SplitFocused(ctx context.Context, direction, kind string) (appport.PaneInfo, error) {
	if a.client.Layout == nil {
		return appport.PaneInfo{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	pane, err := a.client.Layout.SplitPane(ctx, appport.SplitRequest{
		Target:    target,
		Direction: direction,
		Kind:      kind,
	})
	if err != nil {
		a.setError(err)
		return appport.PaneInfo{}, err
	}
	a.mu.Lock()
	a.lastErr = ""
	if pane.UID != "" {
		a.switchFocusedPaneLocked(pane.UID)
	}
	a.view.ActiveView = ViewWorkbench
	a.setPersistentNoticeLocked(fmt.Sprintf("Split %s (%s)", direction, pane.Kind))
	a.mu.Unlock()
	_ = a.Refresh(ctx)
	return pane, nil
}

func (a *App) CloseFocusedPane(ctx context.Context) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		return appport.NewError(appport.CodeNotFound, "no focused pane")
	}
	if err := a.client.Layout.ClosePane(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setPersistentNoticeLocked("Closed pane")
	a.mu.Unlock()
	return a.Refresh(ctx)
}

func (a *App) ZoomFocusedPane(ctx context.Context) (appport.ZoomPaneResult, error) {
	if a.client.Layout == nil {
		return appport.ZoomPaneResult{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	res, err := a.client.Layout.ZoomPane(ctx, target, "toggle")
	if err != nil {
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	if res.Zoomed {
		a.setPersistentNoticeLocked("Pane zoomed")
	} else {
		a.setPersistentNoticeLocked("Pane unzoomed")
	}
	a.mu.Unlock()
	_ = a.Refresh(ctx)
	return res, nil
}

func (a *App) ResizeFocusedPane(ctx context.Context, dir string, step float64) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if err := a.client.Layout.ResizePane(ctx, appport.ResizePaneRequest{
		Target:    target,
		Direction: dir,
		Step:      step,
	}); err != nil {
		a.setError(err)
		return err
	}
	return a.Refresh(ctx)
}

func (a *App) BalanceFocusedLayout(ctx context.Context) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.focusedWorkspaceRefLocked()
	a.mu.RUnlock()
	if err := a.client.Layout.BalanceLayout(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.setPersistentNoticeLocked("Layout balanced")
	a.mu.Unlock()
	return a.Refresh(ctx)
}

func (a *App) NewTab(ctx context.Context, kind, title string) (appport.NewTabResult, error) {
	if a.client.Layout == nil {
		return appport.NewTabResult{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	wsRef := a.focusedWorkspaceRefLocked()
	a.mu.RUnlock()
	res, err := a.client.Layout.NewTab(ctx, appport.NewTabRequest{
		Workspace: wsRef,
		Kind:      kind,
		Title:     title,
	})
	if err != nil {
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.FocusedTabID = res.Tab.ID
	if res.Pane.UID != "" {
		a.switchFocusedPaneLocked(res.Pane.UID)
	}
	a.setPersistentNoticeLocked(fmt.Sprintf("Opened tab %s", res.Tab.Title))
	a.mu.Unlock()
	_ = a.Refresh(ctx)
	return res, nil
}

func (a *App) SwitchTab(ctx context.Context, tabSpec string) error {
	a.mu.Lock()
	ws := a.focusedWorkspaceLocked()
	if ws == nil || len(ws.Tabs) == 0 {
		a.mu.Unlock()
		return appport.NewError(appport.CodeNotFound, "no tabs in focused workspace")
	}
	curIdx := 0
	curTab := a.activeTabLocked()
	if curTab != nil {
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
		a.mu.Unlock()
		return appport.NewError(appport.CodeNotFound, "tab not found: "+tabSpec)
	}
	chosen := ws.Tabs[targetIdx]
	// Multi-client focus isolation: switching tabs updates ONLY this client's
	// local FocusedTabID/FocusedPaneUID without mutating server active tab.
	a.view.FocusedTabID = chosen.ID
	var nextPaneUID string
	for _, p := range a.workspace.Panes {
		if p.WorkspaceID == ws.ID && p.TabID == chosen.ID && p.PaneID == chosen.ActivePaneID {
			nextPaneUID = p.UID
			break
		}
	}
	if nextPaneUID == "" {
		for _, p := range a.workspace.Panes {
			if p.WorkspaceID == ws.ID && p.TabID == chosen.ID {
				nextPaneUID = p.UID
				break
			}
		}
	}
	if nextPaneUID != "" {
		a.switchFocusedPaneLocked(nextPaneUID)
	}
	a.lastErr = ""
	a.setPersistentNoticeLocked(fmt.Sprintf("Switched to tab %s", chosen.Title))
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

func (a *App) CloseActiveTab(ctx context.Context) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	wsRef := a.focusedWorkspaceRefLocked()
	tabSpec := ""
	if tab := a.activeTabLocked(); tab != nil {
		tabSpec = tab.Ref
		if tabSpec == "" {
			tabSpec = fmt.Sprintf("t%d", tab.ID)
		}
	}
	a.mu.RUnlock()
	if _, err := a.client.Layout.CloseTab(ctx, wsRef, tabSpec, false); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.FocusedTabID = 0
	a.switchFocusedPaneLocked("")
	a.setPersistentNoticeLocked("Closed tab")
	a.mu.Unlock()
	return a.Refresh(ctx)
}

func (a *App) CreateWorkspace(ctx context.Context, title string) (appport.WorkspaceInfo, error) {
	if a.client.Layout == nil {
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	ws, err := a.client.Layout.NewWorkspace(ctx, title)
	if err != nil {
		a.setError(err)
		return ws, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.FocusedWorkspaceID = ws.ID
	if ws.ActivePaneUID != "" {
		a.switchFocusedPaneLocked(ws.ActivePaneUID)
	}
	a.setPersistentNoticeLocked("Created workspace " + ws.Title)
	a.mu.Unlock()
	_ = a.Refresh(ctx)
	return ws, nil
}

func (a *App) FocusDirection(ctx context.Context, dir string) error {
	a.mu.Lock()
	rects := append([]PaneRect(nil), a.lastPaneRects...)
	focused := a.view.FocusedPaneUID
	a.mu.Unlock()
	neighbor, ok := FindDirectionalNeighbor(rects, focused, dir)
	if !ok || neighbor.PaneUID == "" {
		return nil
	}
	// Multi-client focus isolation: keep navigation strictly client-local
	// instead of mutating server global focus for other attached clients.
	a.mu.Lock()
	a.switchFocusedPaneLocked(neighbor.PaneUID)
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

func (a *App) focusedWorkspaceLocked() *appport.WorkspaceInfo {
	for i := range a.workspace.Workspaces {
		if a.workspace.Workspaces[i].ID == a.view.FocusedWorkspaceID {
			return &a.workspace.Workspaces[i]
		}
	}
	if len(a.workspace.Workspaces) > 0 {
		return &a.workspace.Workspaces[0]
	}
	return nil
}

func (a *App) focusedWorkspaceRefLocked() string {
	if ws := a.focusedWorkspaceLocked(); ws != nil {
		if ws.Ref != "" {
			return ws.Ref
		}
		return fmt.Sprintf("w%d", ws.ID)
	}
	return ""
}

func (a *App) activeTabLocked() *appport.TabInfo {
	ws := a.focusedWorkspaceLocked()
	if ws == nil || len(ws.Tabs) == 0 {
		return nil
	}
	if a.view.FocusedTabID > 0 {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == a.view.FocusedTabID {
				return &ws.Tabs[i]
			}
		}
	}
	for i := range ws.Tabs {
		if ws.Tabs[i].Active || ws.Tabs[i].ID == ws.ActiveTabID {
			return &ws.Tabs[i]
		}
	}
	return &ws.Tabs[0]
}

func (a *App) paneByIDLocked(paneID int) *appport.PaneInfo {
	for i := range a.workspace.Panes {
		if a.workspace.Panes[i].PaneID == paneID {
			return &a.workspace.Panes[i]
		}
	}
	return nil
}

func (a *App) paneByUIDLocked(uid string) *appport.PaneInfo {
	for i := range a.workspace.Panes {
		if a.workspace.Panes[i].UID == uid {
			return &a.workspace.Panes[i]
		}
	}
	return nil
}

// --- Screen Drawing Primitives ---

func drawClippedText(scr tcell.Screen, x0, y, maxW int, text string, style tcell.Style) {
	if scr == nil || maxW <= 0 || y < 0 {
		return
	}
	sw, sh := scr.Size()
	if y >= sh || x0 >= sw {
		return
	}
	limit := min(x0+maxW, sw)
	x := x0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		str := g.Str()
		if str == "\t" {
			str = " "
		}
		for _, r := range str {
			if r < 32 || r == 127 {
				str = " "
				break
			}
		}
		gw := g.Width()
		if gw < 1 {
			gw = 1
		}
		if x+gw > limit {
			break
		}
		if x >= 0 {
			scr.Put(x, y, str, style)
		}
		x += gw
	}
}

// Preserve the ends of long patch lines and gate options in the scrollable prompt.
func wrapPromptLines(lines []string, width int) []string {
	var out []string
	for _, line := range lines {
		for _, row := range strings.Split(line, "\n") {
			start, cols := 0, 0
			g := uniseg.NewGraphemes(row)
			for g.Next() {
				w := max(1, g.Width())
				if cols > 0 && cols+w > width {
					at, _ := g.Positions()
					out = append(out, row[start:at])
					start, cols = at, 0
				}
				cols += w
			}
			out = append(out, row[start:])
		}
	}
	return out
}

func drawBox(scr tcell.Screen, r Rect, title string, focused bool, th Theme) Rect {
	if r.W < 2 || r.H < 2 {
		return Rect{}
	}
	if th.Name == "" {
		th = DarkTheme()
	}
	border := th.BorderInactive
	titleStyle := th.TitleInactive
	tl, tr, bl, br := "┌", "┐", "└", "┘"
	if focused {
		border = th.BorderActive
		titleStyle = th.TitleActive
		tl, tr, bl, br = "╭", "╮", "╰", "╯"
	}
	for x := r.X + 1; x < r.X+r.W-1; x++ {
		scr.Put(x, r.Y, "─", border)
		scr.Put(x, r.Y+r.H-1, "─", border)
	}
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		scr.Put(r.X, y, "│", border)
		scr.Put(r.X+r.W-1, y, "│", border)
	}
	scr.Put(r.X, r.Y, tl, border)
	scr.Put(r.X+r.W-1, r.Y, tr, border)
	scr.Put(r.X, r.Y+r.H-1, bl, border)
	scr.Put(r.X+r.W-1, r.Y+r.H-1, br, border)
	if title != "" && r.W > 4 {
		drawClippedText(scr, r.X+2, r.Y, r.W-4, " "+title+" ", titleStyle)
	}
	return Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
}

func (a *App) drawWorkbenchBSP(body Rect) []PaneRect {
	a.mu.RLock()
	ws := a.focusedWorkspaceLocked()
	wsActivePaneID := 0
	if ws != nil {
		wsActivePaneID = ws.ActivePaneID
	}
	var (
		hasTab       bool
		tabLayout    *appport.LayoutNodeSpec
		zoomedPaneID int
	)
	if tab := a.activeTabLocked(); tab != nil && tab.Layout != nil {
		hasTab = true
		tabLayout = tab.Layout
		zoomedPaneID = tab.ZoomedPaneID
	}
	focusedUID := a.view.FocusedPaneUID
	th := a.theme
	a.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	if !hasTab || tabLayout == nil {
		// Fallback to focused view when server snapshot carries no BSP tree.
		a.drawSingleActiveView(body)
		return nil
	}

	var rects []PaneRect
	if zoomedPaneID > 0 {
		a.mu.RLock()
		var zoomedPane appport.PaneInfo
		hasZoomed := false
		if zp := a.paneByIDLocked(zoomedPaneID); zp != nil {
			zoomedPane = *zp
			hasZoomed = true
		}
		a.mu.RUnlock()
		if hasZoomed {
			rects = []PaneRect{{PaneID: zoomedPane.PaneID, PaneUID: zoomedPane.UID, Rect: body}}
		}
	}
	if len(rects) == 0 {
		rects = ComputeBSP(tabLayout, body)
	}

	for _, pr := range rects {
		a.mu.RLock()
		var p appport.PaneInfo
		found := false
		if ptr := a.paneByUIDLocked(pr.PaneUID); ptr != nil {
			p = *ptr
			found = true
		} else if pr.PaneID > 0 {
			if ptr := a.paneByIDLocked(pr.PaneID); ptr != nil {
				p = *ptr
				found = true
			}
		}
		a.mu.RUnlock()
		if !found {
			continue
		}
		isFocused := p.UID == focusedUID || (focusedUID == "" && wsActivePaneID > 0 && p.PaneID == wsActivePaneID)
		zoomMark := ""
		if p.Zoomed {
			zoomMark = " [Z]"
		}
		title := fmt.Sprintf("%s (%s · %s)%s", p.Title, p.Kind, p.State, zoomMark)
		inner := drawBox(a.screen, pr.Rect, title, isFocused, th)
		if inner.W <= 0 || inner.H <= 0 {
			continue
		}
		switch p.Kind {
		case "agent":
			a.drawAgentInRect(inner, p.UID, isFocused)
		case "diff":
			a.drawReviewInRect(inner)
		case "terminal":
			a.drawTerminalInRect(inner, p.UID, isFocused)
		case "files":
			a.drawFilesInRect(inner)
		case "config":
			a.drawSettingsInRect(inner)
		case "group":
			a.drawGroupsInRect(inner)
		default:
			drawClippedText(a.screen, inner.X, inner.Y, inner.W, fmt.Sprintf("Pane %s (%s)", p.Ref, p.Kind), th.Base)
		}
	}
	return rects
}
