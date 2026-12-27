package app

import (
	"context"
	"fmt"
	"math"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type dropZoneKind uint8

const (
	dropNone dropZoneKind = iota
	dropPaneSwap
	dropPaneSplit
	dropRootSplit
	dropBreakTab
	dropJoinTab
	dropMergeTab
)

type dropTarget struct {
	kind        dropZoneKind
	targetUID   string
	targetTabID int
	axis        string // "horizontal" | "vertical"
	before      bool
	previewRect layout.Rect
	label       string
}

type paneDragState struct {
	active   bool
	dragging bool
	srcUID   string
	srcTitle string
	startX   int
	startY   int
	curX     int
	curY     int
	drop     dropTarget
}

func (m *WorkbenchModel) emitSplitRatioIfChanged(div *kit.SplitDivider, forceFinal bool) runtime.Cmd {
	if div == nil || div.Node == nil {
		return nil
	}
	ratio := layout.ClampRatio(div.Node.Ratio)
	if !forceFinal && div.ID == m.lastSentSplitDivID && math.Abs(ratio-m.lastSentSplitRatio) < 1e-4 {
		return nil
	}
	if forceFinal && div.ID == m.lastSentSplitDivID && math.Abs(ratio-m.lastSentSplitRatio) < 1e-6 {
		return nil
	}
	req, ok := buildSetSplitRatioReq(m.store.ActiveWorkspace(), m.store.ActiveTab(), div)
	if !ok {
		return nil
	}
	m.lastSentSplitDivID = div.ID
	m.lastSentSplitRatio = ratio
	if m.opts.Client.Surface == nil {
		return nil
	}
	return store.SetSplitRatioCmd(m.opts.Client, req)
}

func buildSetSplitRatioReq(ws *appport.WorkspaceInfo, tab *appport.TabInfo, div *kit.SplitDivider) (appport.SetSplitRatioRequest, bool) {
	if div == nil || div.Node == nil {
		return appport.SetSplitRatioRequest{}, false
	}
	leftIDs := div.Node.Left.LeafIDs()
	rightIDs := div.Node.Right.LeafIDs()
	if len(leftIDs) == 0 || len(rightIDs) == 0 {
		return appport.SetSplitRatioRequest{}, false
	}
	axis := "horizontal"
	if div.Axis == layout.SplitVertical {
		axis = "vertical"
	}
	req := appport.SetSplitRatioRequest{
		Axis:        axis,
		Ratio:       layout.ClampRatio(div.Node.Ratio),
		LeftPaneID:  leftIDs[0],
		RightPaneID: rightIDs[0],
	}
	if ws != nil {
		if ws.Ref != "" {
			req.Workspace = ws.Ref
		} else if ws.ID > 0 {
			req.Workspace = fmt.Sprintf("w%d", ws.ID)
		}
	}
	if tab != nil {
		if tab.Ref != "" {
			req.Tab = tab.Ref
		} else if tab.Index > 0 {
			req.Tab = fmt.Sprintf("t%d", tab.Index)
		}
	}
	return req, true
}

func (m *WorkbenchModel) surfaceDragPort() appport.SurfaceDragPort {
	if m == nil || m.opts.Client.Surface == nil {
		return nil
	}
	dp, _ := m.opts.Client.Surface.(appport.SurfaceDragPort)
	return dp
}

func (m *WorkbenchModel) startPaneDrag(uid string, x, y int) {
	title := uid
	if info := m.lookupPaneInfo(uid); info != nil {
		title = displayPaneTitle(*info, m.panes[uid])
	}
	m.paneDrag = paneDragState{
		active:   true,
		srcUID:   uid,
		srcTitle: title,
		startX:   x,
		startY:   y,
		curX:     x,
		curY:     y,
	}
}

func (m *WorkbenchModel) updatePaneDrag(x, y int) {
	m.paneDrag.curX = x
	m.paneDrag.curY = y
	if !m.paneDrag.dragging {
		dx := x - m.paneDrag.startX
		if dx < 0 {
			dx = -dx
		}
		dy := y - m.paneDrag.startY
		if dy < 0 {
			dy = -dy
		}
		if dx+dy < 2 {
			return
		}
		m.paneDrag.dragging = true
		m.lastClickID = ""
	}
	m.paneDrag.drop = m.computePaneDropTarget(m.paneDrag.srcUID, x, y)
}

func (m *WorkbenchModel) floatingPaneUID() string {
	if ws := m.store.ActiveWorkspace(); ws != nil && ws.Floating != nil && ws.Floating.Visible {
		return ws.Floating.PaneUID
	}
	return ""
}

func (m *WorkbenchModel) computePaneDropTarget(srcUID string, x, y int) dropTarget {
	ws := m.store.ActiveWorkspace()
	tab := m.store.ActiveTab()
	floatingUID := m.floatingPaneUID()
	paneCount := 0
	for _, p := range m.store.VisiblePanes() {
		if p.UID != "" && p.UID != floatingUID {
			paneCount++
		}
	}

	// 1. Dropped onto TopBar: join existing tab or break into new tab.
	if m.topBarRect.Contains(x, y) && ws != nil {
		rects := m.activeTabBar.ItemRects()
		lo := m.activeTabBar.WindowOffset()
		for i, r := range rects {
			tabIdx := lo + i
			if tabIdx < len(ws.Tabs) && x >= r.X && x < r.X+r.W {
				dstTab := ws.Tabs[tabIdx]
				if tab == nil || dstTab.ID != tab.ID {
					return dropTarget{
						kind:        dropJoinTab,
						targetTabID: dstTab.ID,
						axis:        "horizontal",
						previewRect: r,
						label:       fmt.Sprintf("%s Move to Tab %d", m.asciiGlyph("⇥", "->"), tabIdx+1),
					}
				}
			}
		}
		if paneCount > 1 {
			return dropTarget{
				kind:        dropBreakTab,
				previewRect: layout.Rect{X: max(m.topBarRect.X, x-5), Y: m.topBarRect.Y, W: 11, H: 1},
				label:       m.asciiGlyph("↗", "^") + " New Tab",
			}
		}
		return dropTarget{}
	}

	if !m.mainRect.Contains(x, y) {
		return dropTarget{}
	}

	// 2. Canvas outer 2-cell edges trigger root-level split when multi-pane.
	if paneCount > 1 {
		if dt, ok := m.rootEdgeDropTarget(dropRootSplit, x, y); ok {
			return dt
		}
	}

	// 3. Dropped onto another tiled pane: outer 25% splits, center 50% swaps.
	for uid, rect := range m.paneRects {
		if uid == srcUID || uid == floatingUID || !rect.Contains(x, y) {
			continue
		}
		return m.paneBodyDropTarget(uid, rect, x, y, true)
	}
	return dropTarget{}
}

func (m *WorkbenchModel) rootEdgeDropTarget(kind dropZoneKind, x, y int) (dropTarget, bool) {
	mr := m.mainRect
	const edge = 2
	if x < mr.X+edge {
		return dropTarget{
			kind:        kind,
			axis:        "horizontal",
			before:      true,
			previewRect: layout.Rect{X: mr.X, Y: mr.Y, W: max(4, mr.W/4), H: mr.H},
			label:       m.asciiGlyph("◧", "[|") + " Root Left",
		}, true
	}
	if x >= mr.X+mr.W-edge {
		return dropTarget{
			kind:        kind,
			axis:        "horizontal",
			before:      false,
			previewRect: layout.Rect{X: mr.X + mr.W - max(4, mr.W/4), Y: mr.Y, W: max(4, mr.W/4), H: mr.H},
			label:       m.asciiGlyph("◨", "|]") + " Root Right",
		}, true
	}
	if y < mr.Y+edge {
		return dropTarget{
			kind:        kind,
			axis:        "vertical",
			before:      true,
			previewRect: layout.Rect{X: mr.X, Y: mr.Y, W: mr.W, H: max(3, mr.H/4)},
			label:       m.asciiGlyph("⬒", "[^") + " Root Top",
		}, true
	}
	if y >= mr.Y+mr.H-edge {
		return dropTarget{
			kind:        kind,
			axis:        "vertical",
			before:      false,
			previewRect: layout.Rect{X: mr.X, Y: mr.Y + mr.H - max(3, mr.H/4), W: mr.W, H: max(3, mr.H/4)},
			label:       m.asciiGlyph("⊟", "[_") + " Root Bottom",
		}, true
	}
	return dropTarget{}, false
}

func (m *WorkbenchModel) paneBodyDropTarget(dstUID string, rect layout.Rect, x, y int, allowSwap bool) dropTarget {
	relX := float64(x-rect.X) / float64(max(1, rect.W))
	relY := float64(y-rect.Y) / float64(max(1, rect.H))
	const margin = 0.25
	switch {
	case relX < margin:
		return dropTarget{
			kind:        dropPaneSplit,
			targetUID:   dstUID,
			axis:        "horizontal",
			before:      true,
			previewRect: layout.Rect{X: rect.X, Y: rect.Y, W: max(2, rect.W/2), H: rect.H},
			label:       m.asciiGlyph("◧", "[|") + " Split Left",
		}
	case relX > 1-margin:
		half := max(2, rect.W/2)
		return dropTarget{
			kind:        dropPaneSplit,
			targetUID:   dstUID,
			axis:        "horizontal",
			before:      false,
			previewRect: layout.Rect{X: rect.X + rect.W - half, Y: rect.Y, W: half, H: rect.H},
			label:       m.asciiGlyph("◨", "|]") + " Split Right",
		}
	case relY < margin:
		return dropTarget{
			kind:        dropPaneSplit,
			targetUID:   dstUID,
			axis:        "vertical",
			before:      true,
			previewRect: layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: max(2, rect.H/2)},
			label:       m.asciiGlyph("⬒", "[^") + " Split Top",
		}
	case relY > 1-margin:
		half := max(2, rect.H/2)
		return dropTarget{
			kind:        dropPaneSplit,
			targetUID:   dstUID,
			axis:        "vertical",
			before:      false,
			previewRect: layout.Rect{X: rect.X, Y: rect.Y + rect.H - half, W: rect.W, H: half},
			label:       m.asciiGlyph("⊟", "[_") + " Split Bottom",
		}
	default:
		if !allowSwap {
			half := max(2, rect.W/2)
			return dropTarget{
				kind:        dropMergeTab,
				targetUID:   dstUID,
				axis:        "horizontal",
				before:      false,
				previewRect: layout.Rect{X: rect.X + rect.W - half, Y: rect.Y, W: half, H: rect.H},
				label:       m.asciiGlyph("⊞", "[+]") + " Merge Tab",
			}
		}
		return dropTarget{
			kind:        dropPaneSwap,
			targetUID:   dstUID,
			previewRect: rect,
			label:       m.asciiGlyph("⇄", "<>") + " Swap Panes",
		}
	}
}

func (m *WorkbenchModel) finishPaneDrag() runtime.Cmd {
	pd := m.paneDrag
	m.paneDrag = paneDragState{}
	if !pd.dragging || pd.drop.kind == dropNone {
		return nil
	}
	drop := pd.drop
	switch drop.kind {
	case dropPaneSwap:
		return store.SwapPaneCmd(m.opts.Client, pd.srcUID, drop.targetUID)

	case dropPaneSplit:
		dp := m.surfaceDragPort()
		if dp == nil {
			return store.SwapPaneCmd(m.opts.Client, pd.srcUID, drop.targetUID)
		}
		return m.execSurfaceDragCmd("join_pane", func(ctx context.Context) error {
			return dp.JoinPane(ctx, appport.JoinPaneRequest{
				Source: pd.srcUID,
				Target: drop.targetUID,
				Axis:   drop.axis,
				Ratio:  0.5,
				Before: drop.before,
			})
		})

	case dropRootSplit:
		dp := m.surfaceDragPort()
		if dp == nil {
			return nil
		}
		wsID := 0
		if ws := m.store.ActiveWorkspace(); ws != nil {
			wsID = ws.ID
		}
		tabID := 0
		if tab := m.store.ActiveTab(); tab != nil {
			tabID = tab.ID
		}
		return m.execSurfaceDragCmd("move_pane_root", func(ctx context.Context) error {
			return dp.MovePaneToRootSplit(ctx, appport.RootSplitMoveRequest{
				Source:      pd.srcUID,
				WorkspaceID: wsID,
				TabID:       tabID,
				Axis:        drop.axis,
				Ratio:       0.5,
				Before:      drop.before,
			})
		})

	case dropBreakTab:
		dp := m.surfaceDragPort()
		if dp == nil {
			return nil
		}
		return m.execSurfaceDragCmd("break_pane", func(ctx context.Context) error {
			_, err := dp.BreakPane(ctx, pd.srcUID, pd.srcTitle)
			return err
		})

	case dropJoinTab:
		dp := m.surfaceDragPort()
		if dp == nil {
			return nil
		}
		dstUID := m.firstPaneUIDInTab(drop.targetTabID)
		if dstUID == "" {
			return nil
		}
		return m.execSurfaceDragCmd("join_pane", func(ctx context.Context) error {
			return dp.JoinPane(ctx, appport.JoinPaneRequest{
				Source: pd.srcUID,
				Target: dstUID,
				Axis:   "horizontal",
				Ratio:  0.5,
			})
		})
	}
	return nil
}

func (m *WorkbenchModel) updateTabCanvasDrop(x, y int) {
	activeTab := m.store.ActiveTab()
	if !m.dragTab.active || activeTab == nil || activeTab.ID == m.dragTab.tabID || !m.mainRect.Contains(x, y) || y <= m.topBarRect.Y {
		m.tabDrop = dropTarget{}
		return
	}
	floatingUID := m.floatingPaneUID()
	m.dragTab.dragging = true
	// Outer 2-cell canvas edges merge the dragged tab as a root-level split (DstPaneID=0).
	if dt, ok := m.rootEdgeDropTarget(dropMergeTab, x, y); ok {
		m.tabDrop = dt
		return
	}
	for uid, rect := range m.paneRects {
		if uid == floatingUID {
			continue
		}
		if rect.Contains(x, y) {
			dt := m.paneBodyDropTarget(uid, rect, x, y, false)
			dt.kind = dropMergeTab
			dt.label = m.asciiGlyph("⊞", "[+]") + " Merge Tab"
			m.tabDrop = dt
			return
		}
	}
	m.tabDrop = dropTarget{}
}

func (m *WorkbenchModel) finishTabCanvasDrop(dt tabDragState) runtime.Cmd {
	drop := m.tabDrop
	m.tabDrop = dropTarget{}
	if drop.kind != dropMergeTab {
		return nil
	}
	dp := m.surfaceDragPort()
	tab := m.store.ActiveTab()
	if dp == nil || tab == nil || dt.tabID <= 0 || dt.tabID == tab.ID {
		return nil
	}
	dstPaneID := 0
	if info := m.lookupPaneInfo(drop.targetUID); info != nil {
		dstPaneID = info.PaneID
	}
	return m.execSurfaceDragCmd("merge_tab", func(ctx context.Context) error {
		return dp.MergeTabIntoPane(ctx, appport.MergeTabRequest{
			WorkspaceID: dt.wsID,
			SrcTabID:    dt.tabID,
			DstTabID:    tab.ID,
			DstPaneID:   dstPaneID,
			Axis:        drop.axis,
			Ratio:       0.5,
			Before:      drop.before,
		})
	})
}

func (m *WorkbenchModel) firstPaneUIDInTab(tabID int) string {
	for _, p := range m.store.Snapshot.Panes {
		if p.TabID == tabID && !p.Collapsed && p.UID != "" {
			return p.UID
		}
	}
	return ""
}

func (m *WorkbenchModel) execSurfaceDragCmd(action string, fn func(context.Context) error) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		err := fn(ctx)
		return store.ActionResultMsg{Action: action, Err: err}
	}
}

func (m *WorkbenchModel) renderDragDropOverlay(c *render.Canvas) {
	if c == nil {
		return
	}
	var drop dropTarget
	curX, curY := m.hoverX, m.hoverY
	if m.paneDrag.active && m.paneDrag.dragging {
		drop = m.paneDrag.drop
		curX, curY = m.paneDrag.curX, m.paneDrag.curY
	} else if m.dragTab.active && m.tabDrop.kind == dropMergeTab {
		drop = m.tabDrop
	} else {
		return
	}

	th := m.theme
	if drop.kind != dropNone && drop.previewRect.W >= 2 && drop.previewRect.H >= 1 {
		r := drop.previewRect
		st := tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent).Bold(true)
		if r.H == 1 {
			c.Fill(r, ' ', st)
		} else {
			borderStyle := render.BorderRounded
			if m.opts.ASCII {
				borderStyle = render.BorderASCII
			}
			c.DrawBox(r, render.BoxOptions{
				Border:       borderStyle,
				Focused:      true,
				BorderStyle:  st,
				FocusedStyle: st,
			})
		}
	}

	lbl := strings.TrimSpace(drop.label)
	if lbl == "" && m.paneDrag.dragging {
		lbl = m.asciiGlyph("↕ ", "^v ") + m.paneDrag.srcTitle
	}
	if lbl != "" {
		w := kit.MeasureBadge(lbl)
		bx := min(max(0, curX+1), max(0, m.width-w))
		by := min(max(0, curY), max(0, m.height-1))
		kit.DrawBadge(c, bx, by, w, lbl, kit.ToneAccent, th)
	}
}
