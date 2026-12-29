package app

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

// --- Workbench Action Helpers ---

func (m *WorkbenchModel) isMultiClient() bool {
	return m.store.Snapshot.AttachedClients > 1
}

func (m *WorkbenchModel) reconnectNow() runtime.Cmd {
	wasBanner := m.shouldShowReconnectBanner()
	m.ops.pauseEventSub = true
	m.store.ConnState = store.ConnConnecting
	m.store.ReconnectAttempt = 0
	resumeCmd := func(context.Context) runtime.Msg { return resumeEventSubMsg{} }
	if wasBanner != m.shouldShowReconnectBanner() {
		return runtime.Batch(m.syncPaneGeometries(true), resumeCmd)
	}
	return resumeCmd
}

func (m *WorkbenchModel) handlePasteOverflow(ev runtime.PasteOverflowMsg) runtime.Cmd {
	if ev.InputDropped {
		return m.pushToast(kit.ToastWarning, "Input Overflow", "Input burst overflow — some keystrokes were dropped")
	}
	return m.pushToast(kit.ToastError, "Paste Aborted", "Pasted content exceeded buffer limit and was discarded (nothing truncated was sent)")
}

func (m *WorkbenchModel) activeWorkspaceRef() string {
	ws := m.store.ActiveWorkspace()
	if ws == nil {
		return ""
	}
	if ws.Ref != "" {
		return ws.Ref
	}
	if ws.ID > 0 {
		return fmt.Sprintf("w%d", ws.ID)
	}
	return ""
}

func (m *WorkbenchModel) activeTabRef() string {
	tab := m.store.ActiveTab()
	if tab == nil {
		return ""
	}
	if tab.Ref != "" {
		return tab.Ref
	}
	if tab.Index > 0 {
		return fmt.Sprintf("t%d", tab.Index)
	}
	if tab.ID > 0 {
		return fmt.Sprintf("t%d", tab.ID)
	}
	return ""
}

func (m *WorkbenchModel) focusedPaneTarget() string {
	if fp := m.store.FocusedPane(); fp != nil {
		if fp.UID != "" {
			return fp.UID
		}
		if fp.Ref != "" {
			return fp.Ref
		}
	}
	return m.store.FocusedPaneUID
}

func (m *WorkbenchModel) isFloatingPopupFocused() bool {
	ws := m.store.ActiveWorkspace()
	if ws == nil || ws.Floating == nil || !ws.Floating.Visible {
		return false
	}
	return ws.Floating.PaneUID != "" && m.store.FocusedPaneUID == ws.Floating.PaneUID
}

func (m *WorkbenchModel) splitFocused(direction, kind string) runtime.Cmd {
	focus := true
	return store.SplitPaneCmd(m.opts.Client, appport.SplitRequest{
		Target:    m.focusedPaneTarget(),
		Direction: direction,
		Kind:      kind,
		Focus:     &focus,
	})
}

func (m *WorkbenchModel) focusDirection(dir layout.NavDir) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if m.splitView.Root == nil {
		return nil
	}
	if fp := m.store.FocusedPane(); fp != nil {
		m.splitView.FocusedPaneID = fp.PaneID
	}
	bounds := m.mainRect
	if bounds.W <= 0 || bounds.H <= 0 {
		w, h := max(80, m.width), max(24, m.height)
		bounds = layout.Rect{X: 0, Y: 0, W: w, H: h}
	}
	leaves := m.splitView.Compute(bounds).Leaves
	nextID, ok := navigateLeavesDeterministic(leaves, m.splitView.FocusedPaneID, dir)
	if !ok || nextID <= 0 {
		if dir == layout.DirLeft && m.store.SidebarOpen && m.sidebarRect.W > 0 {
			m.sidebarFocused = true
			return nil
		}
		return nil
	}
	return m.focusPaneByID(nextID)
}

// navigateLeavesDeterministic matches layout.NavigateRects geometry while
// breaking exact score ties deterministically (top-most, left-most, then paneID)
// so Go map iteration order never causes nondeterministic focus jumps.
func navigateLeavesDeterministic(rects map[int]layout.Rect, activeID int, dir layout.NavDir) (int, bool) {
	cur, ok := rects[activeID]
	if !ok {
		return 0, false
	}
	ids := make([]int, 0, len(rects))
	for id := range rects {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		ri, rj := rects[ids[i]], rects[ids[j]]
		if ri.Y != rj.Y {
			return ri.Y < rj.Y
		}
		if ri.X != rj.X {
			return ri.X < rj.X
		}
		return ids[i] < ids[j]
	})

	curCX2 := cur.X*2 + cur.W
	curCY2 := cur.Y*2 + cur.H
	bestID := 0
	bestScore := math.MaxFloat64
	for _, id := range ids {
		r := rects[id]
		if id == activeID || r.W <= 0 || r.H <= 0 {
			continue
		}
		cx2 := r.X*2 + r.W
		cy2 := r.Y*2 + r.H
		var primary, secondary int
		switch dir {
		case layout.DirLeft:
			if r.X+r.W > cur.X+1 {
				continue
			}
			primary = cur.X - (r.X + r.W)
			secondary = absInt(cy2 - curCY2)
		case layout.DirRight:
			if r.X < cur.X+cur.W-1 {
				continue
			}
			primary = r.X - (cur.X + cur.W)
			secondary = absInt(cy2 - curCY2)
		case layout.DirUp:
			if r.Y+r.H > cur.Y+1 {
				continue
			}
			primary = cur.Y - (r.Y + r.H)
			secondary = absInt(cx2 - curCX2)
		case layout.DirDown:
			if r.Y < cur.Y+cur.H-1 {
				continue
			}
			primary = r.Y - (cur.Y + cur.H)
			secondary = absInt(cx2 - curCX2)
		}
		if primary < 0 {
			primary = 0
		}
		score := float64(primary)*20 + float64(secondary)
		if score < bestScore {
			bestScore = score
			bestID = id
		}
	}
	return bestID, bestID != 0
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (m *WorkbenchModel) focusPaneByID(paneID int) runtime.Cmd {
	p := m.store.PaneByID(paneID)
	if p == nil || p.UID == "" {
		return nil
	}
	return m.focusPaneByUID(p.UID)
}

func (m *WorkbenchModel) focusPaneByUID(uid string) runtime.Cmd {
	if uid == "" || uid == m.store.FocusedPaneUID {
		return nil
	}
	prevWS := m.store.FocusedWorkspaceID
	prevTab := m.store.FocusedTabID
	prevFocused := m.store.FocusedPaneUID
	prevZoom := m.store.EffectiveZoomPaneUID()
	if !m.store.FocusPane(uid) {
		return nil
	}
	if prevFocused != uid {
		m.restoreThemePreview()
		m.clearTerminalProgressOnFocusChange()
	}
	m.clearUnreadDone(uid)
	m.sidebarFocused = false
	var cmds []runtime.Cmd
	crossed := m.store.FocusedWorkspaceID != prevWS || m.store.FocusedTabID != prevTab
	unzoomed := false
	if !crossed && prevZoom != "" && prevZoom != uid && !m.isFloatingPopupFocused() {
		m.store.SetLocalZoom("")
		unzoomed = true
		if !m.isMultiClient() {
			m.clearActiveTabServerZoom()
			if m.opts.Client.Layout != nil {
				cmds = append(cmds, store.ZoomPaneCmd(m.opts.Client, prevZoom, "off"))
			}
		}
	}
	if crossed || unzoomed {
		m.syncSplitTreeFromStore()
		if geoCmd := m.syncPaneGeometries(false); geoCmd != nil {
			cmds = append(cmds, geoCmd)
		}
	}
	if p := m.store.PaneByUID(uid); p != nil {
		m.splitView.FocusedPaneID = p.PaneID
	}
	if !m.isMultiClient() && m.opts.Client.Layout != nil {
		cmds = append(cmds, store.FocusPaneCmd(m.opts.Client, uid))
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) focusCyclePane(delta int) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if m.splitView.Root == nil {
		return nil
	}
	ids := m.splitView.Root.LeafIDs()
	if len(ids) < 2 {
		return nil
	}
	curID := 0
	if fp := m.store.FocusedPane(); fp != nil {
		curID = fp.PaneID
	}
	idx := 0
	for i, id := range ids {
		if id == curID {
			idx = i
			break
		}
	}
	nextID := ids[(idx+delta+len(ids))%len(ids)]
	return m.focusPaneByID(nextID)
}

func (m *WorkbenchModel) focusLastPane() runtime.Cmd {
	if m.store.LastFocusedPaneUID == "" {
		return nil
	}
	return m.focusPaneByUID(m.store.LastFocusedPaneUID)
}

func (m *WorkbenchModel) resizeFocused(dir layout.NavDir) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if fp := m.store.FocusedPane(); fp != nil {
		m.splitView.FocusedPaneID = fp.PaneID
	}
	m.splitView.ResizeFocused(dir, defaultResizeStep)
	return store.ResizePaneCmd(m.opts.Client, appport.ResizePaneRequest{
		Target:    m.focusedPaneTarget(),
		Direction: navDirName(dir),
		Step:      defaultResizeStep,
	})
}

func navDirName(dir layout.NavDir) string {
	switch dir {
	case layout.DirLeft:
		return "left"
	case layout.DirRight:
		return "right"
	case layout.DirUp:
		return "up"
	case layout.DirDown:
		return "down"
	default:
		return "right"
	}
}

func (m *WorkbenchModel) toggleZoomFocused() runtime.Cmd {
	return m.toggleZoomPane(m.focusedPaneTarget())
}

func (m *WorkbenchModel) toggleZoomPane(uid string) runtime.Cmd {
	if uid == "" {
		return nil
	}
	if m.ops.zenMode {
		m.exitZenMode()
	}
	currentlyZoomed := m.store.EffectiveZoomPaneUID() == uid
	mode := "on"
	if currentlyZoomed {
		mode = "off"
		m.store.SetLocalZoom("")
		if !m.isMultiClient() {
			m.clearActiveTabServerZoom()
		}
	} else {
		m.store.SetLocalZoom(uid)
	}
	geoCmd := m.syncPaneGeometries(false)
	if !m.isMultiClient() && m.opts.Client.Layout != nil {
		return runtime.Batch(geoCmd, store.ZoomPaneCmd(m.opts.Client, uid, mode))
	}
	return geoCmd
}

func (m *WorkbenchModel) closeFocusedPane() runtime.Cmd {
	target := m.focusedPaneTarget()
	if target == "" {
		return nil
	}
	return m.requestClosePane(target)
}

func (m *WorkbenchModel) hideFocusedPane() runtime.Cmd {
	target := m.focusedPaneTarget()
	if target == "" {
		return nil
	}
	return store.HidePaneCmd(m.opts.Client, target)
}

func (m *WorkbenchModel) swapFocusedPane(delta int) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if m.splitView.Root == nil {
		return nil
	}
	ids := m.splitView.Root.LeafIDs()
	if len(ids) < 2 {
		return nil
	}
	fp := m.store.FocusedPane()
	if fp == nil {
		return nil
	}
	idx := -1
	for i, id := range ids {
		if id == fp.PaneID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	dstID := ids[(idx+delta+len(ids))%len(ids)]
	dst := m.store.PaneByID(dstID)
	if dst == nil || dst.UID == "" {
		return nil
	}
	return store.SwapPaneCmd(m.opts.Client, fp.UID, dst.UID)
}

func (m *WorkbenchModel) cycleLayoutPreset() runtime.Cmd {
	preset := cyclePresets[m.presetIndex%len(cyclePresets)]
	m.presetIndex = (m.presetIndex + 1) % len(cyclePresets)
	return store.ApplyPresetCmd(m.opts.Client, m.activeWorkspaceRef(), m.activeTabRef(), preset)
}

func (m *WorkbenchModel) applyPreset(preset string) runtime.Cmd {
	return store.ApplyPresetCmd(m.opts.Client, m.activeWorkspaceRef(), m.activeTabRef(), preset)
}

func (m *WorkbenchModel) balanceLayout() runtime.Cmd {
	target := m.activeTabRef()
	if ws := m.activeWorkspaceRef(); ws != "" && target != "" {
		target = ws + ":" + target
	} else if ws != "" {
		target = ws
	}
	return store.BalanceLayoutCmd(m.opts.Client, target)
}

func (m *WorkbenchModel) switchTabOffset(delta int) runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	if ws == nil || len(ws.Tabs) < 2 {
		return nil
	}
	curTab := m.store.ActiveTab()
	idx := 0
	if curTab != nil {
		for i, t := range ws.Tabs {
			if t.ID == curTab.ID {
				idx = i
				break
			}
		}
	}
	next := ws.Tabs[(idx+delta+len(ws.Tabs))%len(ws.Tabs)]
	return m.switchToTab(ws, next)
}

func (m *WorkbenchModel) switchTabNumber(oneBased int) runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	if ws == nil || oneBased < 1 || oneBased > len(ws.Tabs) {
		return nil
	}
	return m.switchToTab(ws, ws.Tabs[oneBased-1])
}

func (m *WorkbenchModel) switchToTab(ws *appport.WorkspaceInfo, tab appport.TabInfo) runtime.Cmd {
	if ws == nil {
		return nil
	}
	m.sidebarFocused = false
	m.mouseCapturePaneUID = ""
	m.clearShellSelection()
	m.restoreThemePreview()
	m.clearTerminalProgressOnFocusChange()
	crossingWS := ws.ID != m.store.FocusedWorkspaceID
	m.store.FocusWorkspaceTab(ws.ID, tab.ID)
	m.syncSplitTreeFromStore()
	geoCmd := m.syncPaneGeometries(false)
	if m.isMultiClient() || m.opts.Client.Layout == nil {
		return geoCmd
	}
	wsRef := ws.Ref
	if wsRef == "" && ws.ID > 0 {
		wsRef = fmt.Sprintf("w%d", ws.ID)
	}
	tabRef := tab.Ref
	if tabRef == "" {
		if tab.Index > 0 {
			tabRef = fmt.Sprintf("t%d", tab.Index)
		} else {
			tabRef = fmt.Sprintf("t%d", tab.ID)
		}
	}
	tabCmd := store.SwitchTabCmd(m.opts.Client, wsRef, tabRef)
	if crossingWS && wsRef != "" {
		return runtime.Batch(geoCmd, runtime.Sequence(store.SwitchWorkspaceCmd(m.opts.Client, wsRef), tabCmd))
	}
	return runtime.Batch(geoCmd, tabCmd)
}

func (m *WorkbenchModel) closeActiveTab() runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	tab := m.store.ActiveTab()
	wsRef := m.activeWorkspaceRef()
	tabRef := m.activeTabRef()
	if tabRef == "" {
		return nil
	}
	wsID, tabID := 0, 0
	if ws != nil {
		wsID = ws.ID
	}
	if tab != nil {
		tabID = tab.ID
	}
	return m.requestCloseTab(wsRef, tabRef, wsID, tabID)
}

func (m *WorkbenchModel) switchWorkspaceNumber(oneBased int) runtime.Cmd {
	if oneBased < 1 || oneBased > len(m.store.Snapshot.Workspaces) {
		return nil
	}
	return m.switchToWorkspace(m.store.Snapshot.Workspaces[oneBased-1])
}

func (m *WorkbenchModel) switchToWorkspace(ws appport.WorkspaceInfo) runtime.Cmd {
	m.sidebarFocused = false
	m.mouseCapturePaneUID = ""
	m.clearShellSelection()
	m.restoreThemePreview()
	m.clearTerminalProgressOnFocusChange()
	m.recordRecentWorkspace(ws.ID)
	m.store.FocusWorkspace(ws.ID)
	m.syncSplitTreeFromStore()
	geoCmd := m.syncPaneGeometries(false)
	if m.isMultiClient() || m.opts.Client.Layout == nil {
		return geoCmd
	}
	ref := ws.Ref
	if ref == "" && ws.ID > 0 {
		ref = fmt.Sprintf("w%d", ws.ID)
	}
	return runtime.Batch(geoCmd, store.SwitchWorkspaceCmd(m.opts.Client, ref))
}

func (m *WorkbenchModel) findCollapsedPaneOfKind(want string) *appport.PaneInfo {
	ws := m.store.ActiveWorkspace()
	tab := m.store.ActiveTab()
	var fallback *appport.PaneInfo
	for i := range m.store.Snapshot.Panes {
		p := &m.store.Snapshot.Panes[i]
		if !p.Collapsed || canonicalKind(p.Kind) != want {
			continue
		}
		if ws != nil && p.WorkspaceID != ws.ID {
			continue
		}
		if tab != nil && p.TabID == tab.ID {
			cp := *p
			return &cp
		}
		if fallback == nil {
			cp := *p
			fallback = &cp
		}
	}
	return fallback
}

func (m *WorkbenchModel) focusOrSplitKind(kind string) runtime.Cmd {
	want := canonicalKind(kind)
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == want {
			return m.focusPaneByUID(p.UID)
		}
	}
	if hidden := m.findCollapsedPaneOfKind(want); hidden != nil {
		m.pendingFocusUID = hidden.UID
		return store.ShowPaneCmd(m.opts.Client, hidden.UID)
	}
	return m.splitFocused("right", want)
}

// togglePaneKind implements 3-state pane toggling for keyboard shortcuts (^B a/t/f/g):
//   - Visible & focused (with >1 pane in tab) -> hide pane (keep alive)
//   - Visible & unfocused -> focus pane
//   - Collapsed in active workspace -> restore & focus pane
//   - Absent -> split right to create pane
func (m *WorkbenchModel) togglePaneKind(kind string) runtime.Cmd {
	want := canonicalKind(kind)
	all := m.activeTabAllPanes()
	for _, p := range all {
		if canonicalKind(p.Kind) == want {
			if m.store.FocusedPaneUID == p.UID && len(all) > 1 {
				return m.hidePaneWithGroupSupport(p.UID)
			}
			return m.focusPaneByUID(p.UID)
		}
	}
	if hidden := m.findCollapsedPaneOfKind(want); hidden != nil {
		m.pendingFocusUID = hidden.UID
		return store.ShowPaneCmd(m.opts.Client, hidden.UID)
	}
	return m.splitFocused("right", want)
}

// openOrFocusTabKind focuses an existing pane of kind in the active workspace
// (unhiding if collapsed) or opens a dedicated new tab for kind rather than
// splitting the active working pane.
func (m *WorkbenchModel) openOrFocusTabKind(kind, title string) runtime.Cmd {
	want := canonicalKind(kind)
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == want {
			return m.focusPaneByUID(p.UID)
		}
	}
	if ws := m.store.ActiveWorkspace(); ws != nil {
		for _, p := range m.store.Snapshot.Panes {
			if p.WorkspaceID == ws.ID && !p.Collapsed && canonicalKind(p.Kind) == want {
				return m.focusPaneByUID(p.UID)
			}
		}
	}
	if hidden := m.findCollapsedPaneOfKind(want); hidden != nil {
		m.pendingFocusUID = hidden.UID
		return store.ShowPaneCmd(m.opts.Client, hidden.UID)
	}
	focus := true
	return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
		Workspace: m.activeWorkspaceRef(),
		Kind:      want,
		Title:     title,
		Focus:     &focus,
	})
}

// togglePaneVisibility implements Main Menu pane toggle semantics:
//   - Group / Inbox / Settings open or focus a dedicated tab (never split)
//   - Other panes: Open (and >1 pane in tab) -> hide; Collapsed -> restore; Absent -> split right
func (m *WorkbenchModel) togglePaneVisibility(kind string) runtime.Cmd {
	want := canonicalKind(kind)
	switch want {
	case "bot":
		return m.openOrFocusBotPane("")
	case "inbox":
		return m.openOrToggleInboxTab()
	case "group":
		return m.openOrFocusTabKind("group", "Group")
	case "config":
		return m.openOrFocusTabKind("config", "Settings")
	}
	all := m.activeTabAllPanes()
	for _, p := range all {
		if canonicalKind(p.Kind) == want {
			if len(all) > 1 {
				return m.hidePaneWithGroupSupport(p.UID)
			}
			return m.focusPaneByUID(p.UID)
		}
	}
	if hidden := m.findCollapsedPaneOfKind(want); hidden != nil {
		m.pendingFocusUID = hidden.UID
		return store.ShowPaneCmd(m.opts.Client, hidden.UID)
	}
	return m.splitFocused("right", want)
}

func (m *WorkbenchModel) breakFocusedPane() runtime.Cmd {
	fp := m.store.FocusedPane()
	if fp == nil || fp.UID == "" {
		return nil
	}
	if len(m.activeTabAllPanes()) <= 1 {
		return m.pushToast(kit.ToastInfo, "Break Pane", "Pane is already the only pane in this tab")
	}
	dp := m.surfaceDragPort()
	if dp == nil {
		return m.pushToast(kit.ToastWarning, "Break Pane", "Surface drag port unavailable")
	}
	uid := fp.UID
	title := displayPaneTitle(*fp, m.panes[uid])
	return m.execSurfaceDragCmd("break_pane", func(ctx context.Context) error {
		_, err := dp.BreakPane(ctx, uid, title)
		return err
	})
}

func (m *WorkbenchModel) switchAdjacentProject(delta int) runtime.Cmd {
	if m.opts.ListProjects == nil {
		return m.pushToast(kit.ToastInfo, "Projects", "Multi-project switching unavailable in this mode")
	}
	projects := m.opts.ListProjects()
	if len(projects) < 2 {
		return m.pushToast(kit.ToastInfo, "Projects", "No other projects registered")
	}
	curIdx := 0
	for i, p := range projects {
		if p.Active {
			curIdx = i
			break
		}
	}
	next := projects[(curIdx+delta+len(projects))%len(projects)]
	if next.Active || next.Root == "" {
		return nil
	}
	return runtime.Quit("switch:" + next.Root)
}

func canonicalKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "review", "diff":
		return "diff"
	case "term", "terminal", "shell":
		return "terminal"
	case "file", "files", "code":
		return "files"
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

func (m *WorkbenchModel) togglePopup() runtime.Cmd {
	m.sidebarFocused = false
	return store.TogglePopupCmd(m.opts.Client, appport.PopupRequest{
		Workspace: m.activeWorkspaceRef(),
		Toggle:    true,
		WidthPct:  84,
		HeightPct: 78,
	})
}

func (m *WorkbenchModel) closePopup() runtime.Cmd {
	return store.ClosePopupCmd(m.opts.Client, m.activeWorkspaceRef())
}

func (m *WorkbenchModel) toggleSyncInput() runtime.Cmd {
	return store.ToggleSyncInputCmd(m.opts.Client, m.activeWorkspaceRef(), m.activeTabRef())
}
