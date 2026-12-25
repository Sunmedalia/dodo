package tui

import (
	"math"

	"dodo/internal/core"
)

type paneDropKind uint8

const (
	dropNone        paneDropKind = iota
	dropSwap                     // center of another pane -> SwapPanes
	dropSplitLeft                // left half of target pane -> SplitHorizontal, before=true
	dropSplitRight               // right half of target pane -> SplitHorizontal, before=false
	dropSplitTop                 // top half of target pane -> SplitVertical, before=true
	dropSplitBottom              // bottom half of target pane -> SplitVertical, before=false
	dropRootLeft                 // outer left edge of canvas -> root SplitHorizontal, before=true
	dropRootRight                // outer right edge of canvas -> root SplitHorizontal, before=false
	dropRootTop                  // outer top edge of canvas -> root SplitVertical, before=true
	dropRootBottom               // outer bottom edge of canvas -> root SplitVertical, before=false
	dropNewTab                   // top bar -> BreakPaneIn into a brand-new tab
	dropIntoTab                  // top bar inactive tab pill -> JoinPaneIn into that tab
)

type paneDropTarget struct {
	kind        paneDropKind
	paneID      int
	tabID       int
	tabLabel    string
	previewRect core.Rect
}

func (k paneDropKind) isLeafSplit() bool {
	switch k {
	case dropSplitLeft, dropSplitRight, dropSplitTop, dropSplitBottom:
		return true
	}
	return false
}

func (k paneDropKind) isRootSplit() bool {
	switch k {
	case dropRootLeft, dropRootRight, dropRootTop, dropRootBottom:
		return true
	}
	return false
}

func (k paneDropKind) isCanvasDrop() bool {
	return k == dropSwap || k.isLeafSplit() || k.isRootSplit()
}

// dropSplitParams translates a directional drop kind into BSP split arguments.
// For root splits, ratio is chosen so the newly docked outer strip occupies ~35%
// of the canvas on whichever side it lands (matching its preview rectangle).
func dropSplitParams(kind paneDropKind) (axis core.SplitAxis, before bool, ratio float64, isRoot bool, ok bool) {
	switch kind {
	case dropSplitLeft:
		return core.SplitHorizontal, true, 0.50, false, true
	case dropSplitRight:
		return core.SplitHorizontal, false, 0.50, false, true
	case dropSplitTop:
		return core.SplitVertical, true, 0.50, false, true
	case dropSplitBottom:
		return core.SplitVertical, false, 0.50, false, true
	case dropRootLeft:
		return core.SplitHorizontal, true, 0.35, true, true
	case dropRootRight:
		return core.SplitHorizontal, false, 0.65, true, true
	case dropRootTop:
		return core.SplitVertical, true, 0.35, true, true
	case dropRootBottom:
		return core.SplitVertical, false, 0.65, true, true
	default:
		return core.SplitHorizontal, false, 0.50, false, false
	}
}

func leafPreviewRect(r core.Rect, kind paneDropKind) core.Rect {
	switch kind {
	case dropSwap:
		return r
	case dropSplitLeft:
		w := max(1, min(r.W, max(2, r.W/2)))
		return core.Rect{X: r.X, Y: r.Y, W: w, H: r.H}
	case dropSplitRight:
		leftW := r.W / 2
		w := max(1, r.W-leftW)
		return core.Rect{X: r.X + leftW, Y: r.Y, W: w, H: r.H}
	case dropSplitTop:
		h := max(1, min(r.H, max(2, r.H/2)))
		return core.Rect{X: r.X, Y: r.Y, W: r.W, H: h}
	case dropSplitBottom:
		topH := r.H / 2
		h := max(1, r.H-topH)
		return core.Rect{X: r.X, Y: r.Y + topH, W: r.W, H: h}
	default:
		return core.Rect{}
	}
}

func rootPreviewRect(canvas core.Rect, kind paneDropKind) core.Rect {
	switch kind {
	case dropRootLeft:
		w := max(4, int(math.Round(float64(canvas.W)*0.35)))
		w = min(canvas.W, w)
		return core.Rect{X: canvas.X, Y: canvas.Y, W: w, H: canvas.H}
	case dropRootRight:
		leftW := int(math.Round(float64(canvas.W) * 0.65))
		w := max(4, canvas.W-leftW)
		w = min(canvas.W, w)
		return core.Rect{X: canvas.X + canvas.W - w, Y: canvas.Y, W: w, H: canvas.H}
	case dropRootTop:
		h := max(3, int(math.Round(float64(canvas.H)*0.35)))
		h = min(canvas.H, h)
		return core.Rect{X: canvas.X, Y: canvas.Y, W: canvas.W, H: h}
	case dropRootBottom:
		topH := int(math.Round(float64(canvas.H) * 0.65))
		h := max(3, canvas.H-topH)
		h = min(canvas.H, h)
		return core.Rect{X: canvas.X, Y: canvas.Y + canvas.H - h, W: canvas.W, H: h}
	default:
		return core.Rect{}
	}
}

// simulateDropPreviewRect clones the current BSP layout, applies the exact
// detach + split/wrap/swap mutation, and lays it out in canvas so the drop
// preview matches the post-drop pane rectangle cell-for-cell.
func simulateDropPreviewRect(layout *core.LayoutNode, canvas core.Rect, srcPaneID, targetPaneID int, kind paneDropKind) (core.Rect, bool) {
	if layout == nil || canvas.W <= 0 || canvas.H <= 0 {
		return core.Rect{}, false
	}
	sim := layout.Clone()
	if kind == dropSwap {
		if !sim.SwapLeaves(srcPaneID, targetPaneID) {
			return core.Rect{}, false
		}
		rects, _ := sim.Layout(canvas, 0)
		r, ok := rects[srcPaneID]
		return r, ok
	}

	axis, before, ratio, isRoot, ok := dropSplitParams(kind)
	if !ok {
		return core.Rect{}, false
	}
	movedID := srcPaneID
	if movedID > 0 {
		next, removed := core.RemoveLeaf(sim, srcPaneID)
		if !removed || next == nil {
			return core.Rect{}, false
		}
		sim = next
	} else {
		// Sentinel ID for external tab drag (real pane IDs are always > 0).
		movedID = -1
	}

	if isRoot {
		sim = core.WrapRootWithNode(sim, axis, &core.LayoutNode{PaneID: movedID}, ratio, before)
	} else {
		if targetPaneID <= 0 || !sim.SplitLeafAt(targetPaneID, axis, movedID, ratio, before) {
			return core.Rect{}, false
		}
	}
	rects, _ := sim.Layout(canvas, 0)
	r, ok := rects[movedID]
	return r, ok
}

// classifyPaneDropZone partitions a pane rectangle into an optional center swap
// zone (inner 44% × 44%) and four normalized edge quadrants for directional
// splitting.
func classifyPaneDropZone(r core.Rect, x, y int, allowSwap bool) (paneDropKind, core.Rect) {
	if r.W <= 0 || r.H <= 0 || !r.Contains(x, y) {
		return dropNone, core.Rect{}
	}
	rx := x - r.X
	ry := y - r.Y
	dLeft := (float64(rx) + 0.5) / float64(r.W)
	dRight := (float64(r.W-1-rx) + 0.5) / float64(r.W)
	dTop := (float64(ry) + 0.5) / float64(r.H)
	dBottom := (float64(r.H-1-ry) + 0.5) / float64(r.H)

	if allowSwap && dLeft >= 0.28 && dRight >= 0.28 && dTop >= 0.28 && dBottom >= 0.28 {
		return dropSwap, r
	}

	kind := dropSplitLeft
	best := dLeft
	if dRight < best {
		best = dRight
		kind = dropSplitRight
	}
	if dTop < best {
		best = dTop
		kind = dropSplitTop
	}
	if dBottom < best {
		kind = dropSplitBottom
	}
	return kind, leafPreviewRect(r, kind)
}

// computeCanvasDropTarget resolves a drop target inside a.canvasRect for either
// an intra-tab pane drag (srcPaneID > 0, allowSwap = true) or an external tab
// drag (srcPaneID == 0, allowSwap = false).
func (a *App) computeCanvasDropTarget(vs core.ViewSnapshot, srcPaneID, x, y int, allowSwap bool) paneDropTarget {
	if vs.WS == nil || vs.ZoomedPaneID != 0 || !a.canvasRect.Contains(x, y) {
		return paneDropTarget{}
	}
	if srcPaneID > 0 && len(vs.LeafIDs) < 2 {
		return paneDropTarget{}
	}

	// Find the pane currently under the pointer.
	hoveredID := 0
	var hoveredRect core.Rect
	for _, id := range vs.LeafIDs {
		if p := a.workspaceQueryPort().WorkspacePane(vs.WS, id); p != nil {
			r := a.paneRect(p)
			if r.Contains(x, y) {
				hoveredID = id
				hoveredRect = r
				break
			}
		}
	}
	if hoveredID == 0 {
		return paneDropTarget{}
	}

	// Root-level outer canvas edge splits: enabled when there are >=3 panes for
	// intra-tab pane drags (for 2 panes, splitting the sibling already changes
	// the root) or >=2 panes for external tab drags. Only activate along an edge
	// when the hovered pane does not already span the full orthogonal dimension.
	allowRoot := (srcPaneID > 0 && len(vs.LeafIDs) >= 3) || (srcPaneID == 0 && len(vs.LeafIDs) >= 2)
	if allowRoot {
		c := a.canvasRect
		marginX := min(3, max(1, c.W/12))
		marginY := min(2, max(1, c.H/12))

		bestKind := dropNone
		bestScore := 2.0
		tryRoot := func(cond bool, dist, margin int, kind paneDropKind) {
			if !cond || dist < 0 || dist >= margin {
				return
			}
			score := float64(dist) / float64(max(1, margin))
			if score < bestScore {
				bestScore = score
				bestKind = kind
			}
		}
		tryRoot(hoveredRect.H < c.H, x-c.X, marginX, dropRootLeft)
		tryRoot(hoveredRect.H < c.H, c.X+c.W-1-x, marginX, dropRootRight)
		tryRoot(hoveredRect.W < c.W, y-c.Y, marginY, dropRootTop)
		tryRoot(hoveredRect.W < c.W, c.Y+c.H-1-y, marginY, dropRootBottom)
		if bestKind != dropNone {
			preview, ok := simulateDropPreviewRect(vs.Layout, c, srcPaneID, 0, bestKind)
			if !ok {
				preview = rootPreviewRect(c, bestKind)
			}
			return paneDropTarget{
				kind:        bestKind,
				previewRect: preview,
			}
		}
	}

	// Cannot split or swap a pane onto itself.
	if srcPaneID > 0 && hoveredID == srcPaneID {
		return paneDropTarget{}
	}

	kind, preview := classifyPaneDropZone(hoveredRect, x, y, allowSwap)
	if kind == dropNone {
		return paneDropTarget{}
	}
	if simRect, ok := simulateDropPreviewRect(vs.Layout, a.canvasRect, srcPaneID, hoveredID, kind); ok {
		preview = simRect
	}
	return paneDropTarget{
		kind:        kind,
		paneID:      hoveredID,
		previewRect: preview,
	}
}

// computePaneDropTarget resolves the drop target for an active pane-header drag,
// checking the top tab bar (join into inactive tab / break into new tab) as well
// as the canvas split and swap zones.
func (a *App) computePaneDropTarget(vs core.ViewSnapshot, dp *paneDragState, x, y int) paneDropTarget {
	if dp == nil || vs.WS == nil || vs.WSID != dp.wsID || vs.TabID != dp.tabID || vs.ZoomedPaneID != 0 {
		return paneDropTarget{}
	}

	if a.topBarRect.Contains(x, y) {
		for i := len(a.tabHits) - 1; i >= 0; i-- {
			h := a.tabHits[i]
			if h.wsID == dp.wsID && h.tabID != dp.tabID && h.rect.Contains(x, y) {
				return paneDropTarget{
					kind:        dropIntoTab,
					tabID:       h.tabID,
					tabLabel:    h.label,
					previewRect: h.rect,
				}
			}
		}
		if len(vs.LeafIDs) > 1 {
			px := a.tabStripEndX
			if px < a.topBarRect.X || px >= a.topBarRect.X+a.topBarRect.W {
				px = a.topBarRect.X
			}
			w := min(11, max(1, a.topBarRect.X+a.topBarRect.W-px))
			return paneDropTarget{
				kind:        dropNewTab,
				previewRect: core.Rect{X: px, Y: a.topBarRect.Y, W: w, H: 1},
			}
		}
		return paneDropTarget{}
	}

	return a.computeCanvasDropTarget(vs, dp.paneID, x, y, true)
}

func (a *App) executePaneDrop(vs core.ViewSnapshot, dp *paneDragState, drop paneDropTarget) {
	if dp == nil || drop.kind == dropNone || vs.WS == nil || vs.WSID != dp.wsID || vs.TabID != dp.tabID || vs.ZoomedPaneID != 0 {
		return
	}
	srcInView := false
	for _, id := range vs.LeafIDs {
		if id == dp.paneID {
			srcInView = true
			break
		}
	}
	if !srcInView {
		return
	}

	switch drop.kind {
	case dropSwap:
		if drop.paneID != 0 && drop.paneID != dp.paneID {
			if err := a.layoutPort().SwapPanes(dp.paneID, drop.paneID); err == nil {
				a.focusPane(dp.paneID)
				a.SyncFocusWithActivePane()
			}
		}
	case dropSplitLeft, dropSplitRight, dropSplitTop, dropSplitBottom:
		if drop.paneID != 0 && drop.paneID != dp.paneID {
			axis, before, ratio, _, ok := dropSplitParams(drop.kind)
			if ok {
				if err := a.joinPane(dp.paneID, drop.paneID, axis, ratio, before); err == nil {
					a.SyncFocusWithActivePane()
				}
			}
		}
	case dropRootLeft, dropRootRight, dropRootTop, dropRootBottom:
		axis, before, ratio, _, ok := dropSplitParams(drop.kind)
		if ok {
			if err := a.movePaneToRootSplit(dp.paneID, vs.WSID, vs.TabID, axis, ratio, before); err == nil {
				a.SyncFocusWithActivePane()
			}
		}
	case dropNewTab:
		if len(vs.LeafIDs) > 1 {
			if _, err := a.breakPane(dp.paneID, ""); err == nil {
				a.SyncFocusWithActivePane()
			}
		}
	case dropIntoTab:
		if drop.tabID > 0 && drop.tabID != dp.tabID {
			dstVS := a.workspaceQueryPort().ViewSnapshotFor(dp.wsID, drop.tabID)
			if dstVS.WS == nil || dstVS.WSID != dp.wsID || dstVS.TabID != drop.tabID {
				return
			}
			dstPaneID := dstVS.ActivePaneID
			if dstPaneID == 0 && len(dstVS.LeafIDs) > 0 {
				dstPaneID = dstVS.LeafIDs[0]
			}
			if dstPaneID > 0 && dstPaneID != dp.paneID {
				if err := a.joinPane(dp.paneID, dstPaneID, core.SplitHorizontal, 0.50, false); err == nil {
					a.SyncFocusWithActivePane()
				}
			}
		}
	}
}

// cancelTabDrag clears active tab drag state and rolls back any live tab
// reorder performed during the cancelled drag.
func (a *App) cancelTabDrag() {
	dt := a.dragTab
	a.dragTab = nil
	if dt != nil && dt.reordered && a.wsOpsPort() != nil {
		a.wsOpsPort().MoveWorkspaceTab(dt.wsID, dt.tabID, dt.origIndex)
	}
}

func (a *App) executeTabDrop(vs core.ViewSnapshot, dt *tabDragState, drop paneDropTarget) {
	if dt == nil || drop.kind == dropNone || vs.WS == nil || vs.WSID != dt.wsID || vs.TabID == dt.tabID || vs.ZoomedPaneID != 0 {
		return
	}
	axis, before, ratio, isRoot, ok := dropSplitParams(drop.kind)
	if !ok {
		return
	}
	dstPaneID := drop.paneID
	if isRoot {
		dstPaneID = 0
	} else if dstPaneID <= 0 {
		return
	}
	if err := a.mergeTabIntoPane(dt.wsID, dt.tabID, vs.TabID, dstPaneID, axis, ratio, before); err == nil {
		a.SyncFocusWithActivePane()
	}
}
