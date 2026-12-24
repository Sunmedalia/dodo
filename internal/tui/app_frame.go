package tui

import (
	"dodo/internal/core"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
)

func (a *App) updateDaemonState(attachedClients int) {
	if a.daemon == nil {
		return
	}
	g := a.mgr.GlobalStats()
	if attachedClients == 0 {
		a.syncDetachedAttention()
	}
	errors := 0
	for _, st := range a.attention.current {
		if st == AttentionError {
			errors++
		}
	}
	a.daemon.UpdateState(daemon.StateSnapshot{
		AgentErrors:        errors,
		UnreadDone:         len(a.attention.unreadDone),
		Root:               a.mgr.Root(),
		Attached:           attachedClients > 0,
		AttachedClients:    attachedClients,
		Terminals:          g.Terminals,
		ActiveAgents:       g.ActiveAgents,
		PendingPermissions: g.PendingPermissions,
		PendingReviews:     g.PendingReviews,
		WorkspaceMode:      "ade",
		ActiveLanes:        g.Workspaces,
		RunningLanes:       g.RunningAgents,
	})
}

func pollScreenEvents(scr tcell.Screen, out chan<- tcell.Event, stop <-chan struct{}) {
	defer close(out)
	for {
		ev := <-scr.EventQ()
		if ev == nil {
			return
		}
		select {
		case out <- ev:
		case <-stop:
			return
		}
	}
}

func (a *App) defaultCursorColor() tcell.Color {
	if a.palette.NoColor || !a.palette.FG.IsRGB() {
		return tcell.ColorReset
	}
	return a.palette.FG
}

// Child applications can override the default input cursor with DECSCUSR.
const inputCursorStyle = tcell.CursorStyleSteadyBlock

// Draw the block into the frame so it survives hosts that omit the hardware
// cursor on colored cells. A thin native caret keeps IME positioning intact
// without inverting the entire block a second time.
func (a *App) showComposerCursor(x, y int) {
	ch, st, width := a.screen.Get(x, y)
	bg := st.GetBackground()
	if !bg.Valid() {
		bg = a.palette.ReferenceBG
	}
	fill := tcell.ColorReset
	st = st.Dim(false)
	if !a.palette.NoColor && bg.IsRGB() {
		fill = a.palette.Accent
		if !fill.IsRGB() || contrastRatio(fill, bg) < 3 {
			fill = bestOnColor(bg)
		}
		st = st.Reverse(false).Background(fill).Foreground(bestOnColor(fill))
	} else {
		st = st.Reverse(!st.HasReverse())
	}
	if a.showInputCursor(x, y, tcell.CursorStyleSteadyBar, fill) && width > 0 {
		a.screen.Put(x, y, ch, st)
	}
}

// showInputCursor reports whether the cursor was shown outside a selection.
func (a *App) showInputCursor(x, y int, style tcell.CursorStyle, color tcell.Color) bool {
	// The outer terminal paints its cursor after SGR selection highlighting.
	// Logical selections are confined to the transcript, outside the input.
	if a.sel.active && !a.sel.logical && a.sel.clipRect.Contains(x, y) {
		sx, sy, ex, ey := a.sel.ordered()
		if (y > sy || y == sy && x >= sx) && (y < ey || y == ey && x <= ex) {
			a.screen.HideCursor()
			a.setIMEAnchor(x, y)
			return false
		}
	}
	a.screen.SetCursorStyle(style, color)
	a.screen.ShowCursor(x, y)
	return true
}

// Draw renders the entire frame cleanly from top to bottom.
func (a *App) Draw() {
	a.moreTermOutput = false
	if a.screen == nil {
		return
	}
	a.inDrawFrame = true
	a.frameStatusesValid = false
	a.frameStatsValid = false
	defer func() {
		a.inDrawFrame = false
		a.frameStatusesValid = false
		a.frameStatsValid = false
		a.frameStatuses = nil
	}()
	a.reconcileThemePreview()
	a.refreshTerminalTheme()
	if a.mirror != nil {
		a.mirror.setTheme(a.styles.Surface, a.styles.Border, a.styles.Surface.Foreground(a.palette.Muted), a.ascii)
	}
	a.syncInboxNotice()
	a.curView = core.ViewSnapshot{}
	a.curView = a.currentView()
	if a.paneReturn.to != a.curView.ActivePaneID {
		a.paneReturn = notificationReturn{}
	}
	a.rememberView(a.curView.WSID)
	if a.launcher.paneID != a.curView.ActivePaneID {
		a.launcher = launcherState{}
	}
	a.launcher.visible = false
	a.reconcileFocus()
	a.syncPaneAttention()
	a.syncTerminalFocus()
	w, h := a.screen.Size()
	a.clicks = a.clicks[:0]
	a.rightClicks = a.rightClicks[:0]
	a.doubleClicks = a.doubleClicks[:0]
	a.scrollbars = a.scrollbars[:0]
	a.tabHits = a.tabHits[:0]
	a.paneHeaders = a.paneHeaders[:0]
	a.groupRailDividers = a.groupRailDividers[:0]
	a.popupClicks = a.popupClicks[:0]
	a.screen.Fill(' ', a.styles.Base)
	a.screen.HideCursor()
	a.screen.SetCursorStyle(tcell.CursorStyleDefault, a.defaultCursorColor())
	a.imeAnchor = imeAnchor{}
	if s, ok := a.screen.(imeAnchorSurface); ok {
		s.setIMEAnchor(imeAnchor{})
	}

	if w < 28 || h < 8 {
		msg := "◆ dodo — enlarge terminal"
		if a.ascii {
			msg = "* dodo -- enlarge terminal"
		}
		a.put(1, 0, max(0, w-2), msg, a.styles.Accent.Bold(true))
		a.screen.Show()
		return
	}

	if fullscreen := a.curView.ZoomedPaneID > 0 && a.curView.Layout != nil && a.curView.Layout.FindLeaf(a.curView.ZoomedPaneID) != nil; fullscreen || a.zen {
		a.topBarRect = core.Rect{}
		a.bottomBarRect = core.Rect{}
		a.sidebarRect = core.Rect{}
		a.sidebarDivider = core.Rect{}
		a.canvasRect = core.Rect{X: 0, Y: 0, W: w, H: h}
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		}
		a.drawCanvas()
		a.drawSelectionOverlay()
		a.syncSavedUIState()
	} else {
		bodyY := 1
		a.syncSidebarIndex()
		a.topBarRect = core.Rect{X: 0, Y: 0, W: w, H: 1}
		a.bottomBarRect = core.Rect{X: 0, Y: h - 1, W: w, H: 1}
		bodyH := h - bodyY - 1

		sideW := 0
		a.sidebarDivider = core.Rect{}
		if a.sidebarOpen && (w >= 90 || a.sidebarManual) {
			maxW := sidebarMaxForScreen(w)
			minW := min(sidebarMinWidth, maxW)
			want := a.sidebarWidth
			if want <= 0 {
				want = sidebarDefaultWidth
				if w < 120 {
					want = 22
				}
			}
			sideW = max(minW, min(maxW, want))
		}
		if sideW > 0 {
			a.sidebarRect = core.Rect{X: 0, Y: bodyY, W: sideW, H: bodyH}
			a.canvasRect = core.Rect{X: sideW, Y: bodyY, W: w - sideW, H: bodyH}
			// Resize the sidebar by dragging the leftmost pane border directly (no separate divider line).
			a.sidebarDivider = core.Rect{X: a.canvasRect.X, Y: bodyY, W: 1, H: bodyH}
		} else {
			a.sidebarRect = core.Rect{}
			a.canvasRect = core.Rect{X: 0, Y: bodyY, W: w, H: bodyH}
			if a.focus == FocusSidebar {
				a.SyncFocusWithActivePane()
			}
		}

		if sideW > 0 {
			a.drawSidebar()
		}
		a.tabPaneStatus = paneBarStatus{}
		a.drawCanvas()
		// The single pane supplies its live status while drawing its body.
		a.drawTopBar()
		a.drawSelectionOverlay()
		a.drawDragDropOverlay()
		a.drawBottomBar()
		a.syncSavedUIState()
	}

	if a.curView.WS != nil {
		a.drawFloatingPane(a.curView, w, h)
	}

	if a.modal != nil {
		a.drawModal(w, h)
	} else if a.formModal != nil {
		a.drawFormModal(w, h)
	}

	if s, ok := a.screen.(imeAnchorSurface); ok {
		s.setIMEAnchor(a.imeAnchor)
	}
	a.screen.Show()
	a.pruneClosedPaneViews()
}

// pruneClosedPaneViews drops cached view state for panes that no longer exist
// in any workspace so long-running daemons do not retain stale transcript caches.
func (a *App) pruneClosedPaneViews() {
	if len(a.agentViews)+len(a.termViews)+len(a.diffViews)+len(a.filesViews)+len(a.configViews)+len(a.inboxViews)+len(a.groupViews)+len(a.prStates)+len(a.issueStates)+len(a.historyStates)+len(a.attention.lastState) == 0 {
		return
	}
	live := a.mgr.LivePaneIDs()
	liveRoots := make(map[string]struct{})
	for _, ws := range a.mgr.Workspaces() {
		if ws.Root != "" {
			liveRoots[ws.Root] = struct{}{}
		}
	}
	for id, av := range a.agentViews {
		if _, ok := live[id]; !ok {
			av.clearAttachments()
			delete(a.agentViews, id)
		}
	}
	for id := range a.termViews {
		if _, ok := live[id]; !ok {
			delete(a.termViews, id)
		}
	}
	for id := range a.diffViews {
		if _, ok := live[id]; !ok {
			delete(a.diffViews, id)
		}
	}
	for id := range a.filesViews {
		if _, ok := live[id]; !ok {
			delete(a.filesViews, id)
		}
	}
	for id, v := range a.configViews {
		if _, ok := live[id]; !ok {
			if v != nil && v.themePreviewActive {
				a.cancelConfigPaneThemePreview(id)
			}
			delete(a.configViews, id)
		}
	}
	for id := range a.inboxViews {
		if _, ok := live[id]; !ok {
			delete(a.inboxViews, id)
		}
	}
	for id := range a.groupViews {
		if _, ok := live[id]; !ok {
			delete(a.groupViews, id)
			if a.dragGroupRailPaneID == id {
				a.dragGroupRailPaneID = 0
				a.dragClientID = 0
			}
		}
	}
	for root := range a.prStates {
		if _, ok := liveRoots[root]; !ok {
			delete(a.prStates, root)
		}
	}
	for root := range a.issueStates {
		if _, ok := liveRoots[root]; !ok {
			delete(a.issueStates, root)
		}
	}
	for root := range a.historyStates {
		if _, ok := liveRoots[root]; !ok {
			delete(a.historyStates, root)
		}
	}
	a.attention.prune(live)
}

// syncSidebarIndex keeps the sidebar cursor on the active pane/tab (when expanded)
// or active workspace unless the user is browsing the sidebar.
func (a *App) syncSidebarIndex() {
	if a.focus == FocusSidebar {
		return
	}
	a.selectCurrentSidebarEntry()
}

func (a *App) selectCurrentSidebarEntry() {
	entries := a.sidebarEntries()
	next := -1
	if a.sidebarMode == sidebarGroups {
		for i, e := range entries {
			if e.groupActive {
				next = i
				break
			}
		}
	} else {
		fallbackTab := -1
		fallbackWS := -1
		for i, e := range entries {
			if e.isPane && e.ws.Active && e.tab.Active && e.pane.Active {
				next = i
				break
			}
			if e.isTab && e.ws.Active && e.tab.Active {
				fallbackTab = i
			}
			if !e.isTab && !e.isPane && e.ws.Active {
				fallbackWS = i
			}
		}
		if next < 0 && fallbackTab >= 0 {
			next = fallbackTab
		} else if next < 0 && fallbackWS >= 0 {
			next = fallbackWS
		}
	}
	if next >= 0 && next != a.sidebarIdx {
		a.sidebarIdx = next
		a.sidebarFollowCursor = true
	}
}

// reconcileFocus keeps a.focus aligned with the active pane whenever a pane is
// closed asynchronously (e.g. shell exit or `dodo mux kill-pane`).
func (a *App) reconcileFocus() {
	if a.focus == FocusSidebar {
		return
	}
	p := a.currentPane()
	if p == nil {
		return
	}
	switch p.Kind {
	case core.PaneAgent:
		if a.focus != FocusAgentInput && a.focus != FocusAgentLog {
			a.focus = FocusAgentInput
		}
	case core.PaneTerminal:
		a.focus = FocusTerminal
	case core.PaneDiff:
		a.focus = FocusDiff
	case core.PaneFiles:
		a.focus = FocusFiles
	case core.PaneConfig:
		a.focus = FocusConfig
	case core.PaneInbox:
		a.focus = FocusInbox
	case core.PaneGroup:
		if a.focus != FocusGroupInput && a.focus != FocusGroupLog {
			a.focus = FocusGroupInput
		}
	}
	a.syncTerminalFocus()
}

func (a *App) registerClick(r core.Rect, fn func()) {
	a.registerClickTarget(clickTarget{rect: r, fn: fn})
}

func (a *App) registerClickTarget(t clickTarget) {
	if t.rect.W > 0 && t.rect.H > 0 && (t.kind != clickActionFunc || t.fn != nil) {
		if a.inPopupRender {
			a.popupClicks = append(a.popupClicks, t)
		} else {
			a.clicks = append(a.clicks, t)
		}
	}
}

func (a *App) registerRightClick(r core.Rect, fn func()) {
	if r.W > 0 && r.H > 0 && fn != nil {
		a.rightClicks = append(a.rightClicks, clickTarget{rect: r, fn: fn})
	}
}

func (a *App) registerDoubleClick(r core.Rect, fn func()) {
	if r.W > 0 && r.H > 0 && fn != nil {
		a.doubleClicks = append(a.doubleClicks, clickTarget{rect: r, fn: fn})
	}
}

func (a *App) registerScrollbar(sb scrollbarTarget) {
	if sb.rect.W > 0 && sb.rect.H > 0 && sb.total > sb.visible && sb.onScroll != nil {
		a.scrollbars = append(a.scrollbars, sb)
	}
}

func (a *App) drawCanvas() {
	vs := a.currentView()
	a.curView = vs
	ws := vs.WS
	if ws == nil || vs.Layout == nil {
		return
	}
	zoom := vs.ZoomedPaneID
	if a.zen {
		zoom = vs.ActivePaneID
	}
	rects, divs := vs.Layout.Layout(a.canvasRect, zoom)
	// Temporarily isolate the active pane when the split tree no longer fits.
	// Never rewrite the saved tree or the shared zoom flag.
	if zoom == 0 && a.canvasRect.W < 90 && len(vs.LeafIDs) > 1 {
		for _, rect := range rects {
			if rect.W < 32 || rect.H < 7 || len(rects) < len(vs.LeafIDs) {
				rects, divs = vs.Layout.Layout(a.canvasRect, vs.ActivePaneID)
				break
			}
		}
	}
	// Only the leading edge of the next pane is a divider. The last
	// row of the previous pane now belongs to its content.
	for i := range divs {
		d := &divs[i]
		if d.Axis == core.SplitVertical {
			d.Rect.Y++
			d.Rect.H--
		}
	}
	a.dividers = divs

	// Refresh mouse hitboxes for visible panes without clobbering sibling tabs'
	// rects when multiple independent clients render different tabs of ws.
	if a.paneRects == nil {
		a.paneRects = make(map[int]core.Rect, len(rects))
	} else {
		clear(a.paneRects)
	}
	if a.paneContentRects == nil {
		a.paneContentRects = make(map[int]core.Rect, len(rects))
	} else {
		clear(a.paneContentRects)
	}
	panes := a.mgr.WorkspacePaneReferences(ws)
	if !a.viewOverride {
		for id, p := range panes {
			if p == nil {
				continue
			}
			if _, visible := rects[id]; !visible {
				p.Rect = core.Rect{}
				p.BodyRect = core.Rect{}
				if tv := a.termViews[id]; tv != nil {
					tv.contentRect = core.Rect{}
				}
			}
		}
	}
	a.tiledPaneCount = len(rects)
	a.activeTiledFrame = core.Rect{}
	for _, id := range vs.LeafIDs {
		p := panes[id]
		if p == nil {
			continue
		}
		r, visible := rects[id]
		if !visible {
			if !a.viewOverride {
				p.Rect = core.Rect{}
				p.BodyRect = core.Rect{}
				if tv := a.termViews[id]; tv != nil {
					tv.contentRect = core.Rect{}
				}
			}
			continue
		}
		a.paneRects[id] = r
		p.Rect = r
		focused := vs.ActivePaneID == id && a.focus != FocusSidebar && a.modal == nil && a.formModal == nil
		switch p.Kind {
		case core.PaneAgent:
			a.drawAgentPane(ws, p, r, focused)
		case core.PaneTerminal:
			a.drawTerminalPane(ws, p, r, focused)
		case core.PaneDiff:
			a.drawDiffPane(ws, p, r, focused)
		case core.PaneFiles:
			a.drawFilesPane(ws, p, r, focused)
		case core.PaneConfig:
			a.drawConfigPane(ws, p, r, focused)
		case core.PaneInbox:
			a.drawInboxPane(ws, p, r, focused)
		case core.PaneGroup:
			a.drawGroupPane(ws, p, r, focused)
		}
	}
	// A resize guide replaces all focus corners, including those away from
	// the moving seam. Restore the outline on the first frame after release.
	if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragVisibleForDraw(a.dragClientID) {
		a.drawResizeGuide()
	} else if a.activeTiledFrame.W > 0 {
		a.drawFocusOutline(a.activeTiledFrame)
	} else if a.tiledPaneCount > 1 && a.sidebarRect.W > 0 && a.focus == FocusSidebar && a.modal == nil && a.formModal == nil && !a.hasVisibleFloatingPopup() {
		a.drawFocusOutline(a.sidebarRect)
	}
	a.activeTiledFrame = core.Rect{}
}
