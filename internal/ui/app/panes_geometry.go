package app

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

// showStatusBar reports whether the persistent bottom StatusBar row
// (Menu ▴, branch picker, and passive status pills) reserves layout height.
// Collapsing the sidebar collapses the persistent bottom bar as well so the
// main canvas reclaims the bottom row.
func (m *WorkbenchModel) showStatusBar() bool {
	return !m.ops.zenMode && m.store.SidebarOpen
}

func (m *WorkbenchModel) minLayoutHeight() int {
	if m.ops.zenMode {
		return 1
	}
	if !m.showStatusBar() {
		return 2
	}
	return 3
}

func (m *WorkbenchModel) computeChromeBodyRect(bounds layout.Rect) (body layout.Rect, topRuleY, botRuleY int) {
	topRuleY, botRuleY = -1, -1
	if m.showStatusBar() {
		if bounds.H >= 3 {
			return layout.Rect{X: bounds.X, Y: bounds.Y + 1, W: bounds.W, H: bounds.H - 2}, -1, -1
		}
		return layout.Rect{}, -1, -1
	}
	if bounds.H >= 2 {
		return layout.Rect{X: bounds.X, Y: bounds.Y + 1, W: bounds.W, H: bounds.H - 1}, -1, -1
	}
	return layout.Rect{}, -1, -1
}

// syncPaneGeometries recomputes inner pane rects/sizes from the current viewport
// dimensions and BSP layout tree so visible panes (especially terminals) receive
// exact inner dimensions immediately on resize, split, zoom, or sidebar toggle.
func (m *WorkbenchModel) syncPaneGeometries(forceNotify bool) runtime.Cmd {
	if m.width <= 0 || m.height < m.minLayoutHeight() {
		return nil
	}
	var mainRect layout.Rect
	if m.ops.zenMode {
		mainRect = layout.Rect{X: 0, Y: 0, W: m.width, H: m.height}
	} else {
		bodyRect, _, _ := m.computeChromeBodyRect(layout.Rect{X: 0, Y: 0, W: m.width, H: m.height})
		if bodyRect.W <= 0 || bodyRect.H <= 0 {
			return nil
		}
		mainRect = bodyRect
		if m.store.SidebarOpen && bodyRect.W >= 40 {
			sw := m.store.SidebarWidth
			if sw < store.MinSidebarWidth {
				sw = store.MinSidebarWidth
			}
			maxSW := min(store.MaxSidebarWidth, bodyRect.W/2)
			if sw > maxSW {
				sw = maxSW
			}
			mainRect = layout.Rect{X: bodyRect.X + sw + 1, Y: bodyRect.Y, W: bodyRect.W - sw - 1, H: bodyRect.H}
		}
	}

	m.ensureSplitTreeFresh()
	m.splitView.ZoomedPaneID = 0
	if zoomUID := m.store.EffectiveZoomPaneUID(); zoomUID != "" {
		if zp := m.store.PaneByUID(zoomUID); zp != nil {
			m.splitView.ZoomedPaneID = zp.PaneID
		}
	}
	if m.splitView.ZoomedPaneID == 0 && (mainRect.W < 56 || m.ops.zenMode) && m.splitView.Root != nil && len(m.splitView.Root.LeafIDs()) > 1 {
		if fp := m.store.FocusedPane(); fp != nil {
			m.splitView.ZoomedPaneID = fp.PaneID
		}
	}
	m.splitView.FocusedPaneID = 0
	if !m.isFloatingPopupFocused() {
		if fp := m.store.FocusedPane(); fp != nil {
			m.splitView.FocusedPaneID = fp.PaneID
		}
	}

	var cmds []runtime.Cmd
	recordInner := func(uid string, inner layout.Rect) {
		if uid == "" || inner.W <= 0 || inner.H <= 0 {
			return
		}
		prev, had := m.paneSizes[uid]
		sz := [2]int{inner.W, inner.H}
		m.paneRects[uid] = inner
		m.paneSizes[uid] = sz
		if forceNotify || !had || prev != sz {
			if cmd := m.forwardToPaneUID(uid, runtime.ResizeMsg{Width: inner.W, Height: inner.H}); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	bspRect := mainRect
	if !m.ops.zenMode && m.shouldShowReconnectBanner() && bspRect.H >= 4 {
		bspRect = layout.Rect{X: bspRect.X, Y: bspRect.Y + 1, W: bspRect.W, H: bspRect.H - 1}
	}
	if m.splitView.Root != nil && bspRect.W > 0 && bspRect.H > 0 {
		res := m.splitView.Compute(bspRect)
		multiPane := len(res.Leaves) > 1 && m.splitView.ZoomedPaneID == 0
		ids := make([]int, 0, len(res.Leaves))
		for id := range res.Leaves {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			info := m.store.PaneByID(id)
			if info == nil {
				continue
			}
			rect := res.Leaves[id]
			inner := rect
			if multiPane && rect.H >= 2 {
				inner = layout.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: rect.H - 1}
			}
			recordInner(info.UID, inner)
		}
	}

	if ws := m.store.ActiveWorkspace(); ws != nil && ws.Floating != nil && ws.Floating.Visible && mainRect.W >= 10 && mainRect.H >= 5 {
		f := ws.Floating
		w := f.Width
		if w <= 0 {
			w = mainRect.W * 80 / 100
		}
		h := f.Height
		if h <= 0 {
			h = mainRect.H * 75 / 100
		}
		w = min(max(24, w), mainRect.W-2)
		h = min(max(6, h), mainRect.H-2)
		boxRect := clampRect(layout.Rect{
			X: mainRect.X + (mainRect.W-w)/2,
			Y: mainRect.Y + (mainRect.H-h)/2,
			W: w,
			H: h,
		}, mainRect)
		inner := boxRect
		if boxRect.W >= 4 && boxRect.H >= 3 {
			inner = layout.Rect{X: boxRect.X + 1, Y: boxRect.Y + 1, W: boxRect.W - 2, H: boxRect.H - 2}
		}
		recordInner(f.PaneUID, inner)
	}

	return runtime.Batch(cmds...)
}

// --- Clipboard & Toast Helpers ---

func (m *WorkbenchModel) copyText(text string) runtime.Cmd {
	if text == "" {
		return nil
	}
	var lastErr error
	wroteAny := false
	if m.opts.OSC52Writer != nil {
		if err := WriteOSC52(m.opts.OSC52Writer, text); err != nil {
			lastErr = err
		} else {
			wroteAny = true
		}
	}
	if m.opts.ClipboardCopy != nil {
		if err := m.opts.ClipboardCopy(text); err != nil {
			lastErr = err
		} else {
			wroteAny = true
		}
	}
	if !wroteAny && lastErr != nil {
		return m.pushToast(kit.ToastError, "Clipboard", "Copy failed: "+lastErr.Error())
	}
	n := utf8.RuneCountInString(text)
	return m.pushToast(kit.ToastSuccess, "Clipboard", fmt.Sprintf("Copied %d chars", n))
}

func toastLevelFromKind(kind string) kit.ToastLevel {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "success", "ok":
		return kit.ToastSuccess
	case "warn", "warning":
		return kit.ToastWarning
	case "error", "err":
		return kit.ToastError
	default:
		return kit.ToastInfo
	}
}

// --- Layout Synchronization ---

func (m *WorkbenchModel) syncSplitTreeFromStore() {
	if m.splitView.DraggingDivider != "" {
		return
	}
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	tab := m.store.ActiveTab()
	tabID := 0
	if tab != nil {
		tabID = tab.ID
	}
	root := m.store.ActiveLayoutNode()
	if root == nil {
		ids := m.activeTabFallbackPaneIDs()
		if len(ids) > 0 {
			if built, err := layout.BuildPresetLayout(ids, layout.PresetMainLeft); err == nil {
				root = built
			}
		}
	}
	m.splitView.Root = root
	m.syncedLayoutWorkspaceID = wsID
	m.syncedLayoutTabID = tabID
	m.syncedSnapshotVer = m.store.Snapshot.Version
	if root != nil {
		m.syncedLayoutLeafIDs = root.LeafIDs()
	} else {
		m.syncedLayoutLeafIDs = nil
	}
}

func (m *WorkbenchModel) ensureSplitTreeFresh() {
	if m.splitView.DraggingDivider != "" {
		return
	}
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	tab := m.store.ActiveTab()
	tabID := 0
	if tab != nil {
		tabID = tab.ID
	}
	// Preserve the existing live SplitView tree pointer when the snapshot
	// version, active workspace, and active tab are unchanged so HitDivider.Node
	// pointers and optimistic local drag ratios are never orphaned mid-frame.
	if m.splitView.Root != nil &&
		wsID == m.syncedLayoutWorkspaceID &&
		tabID == m.syncedLayoutTabID &&
		m.syncedSnapshotVer == m.store.Snapshot.Version {
		return
	}
	root := m.store.ActiveLayoutNode()
	if root == nil {
		ids := m.activeTabFallbackPaneIDs()
		if len(ids) > 0 {
			if built, err := layout.BuildPresetLayout(ids, layout.PresetMainLeft); err == nil {
				root = built
			}
		}
	}
	if root == nil {
		m.splitView.Root = nil
		m.syncedLayoutWorkspaceID = wsID
		m.syncedLayoutTabID = tabID
		m.syncedSnapshotVer = m.store.Snapshot.Version
		m.syncedLayoutLeafIDs = nil
		return
	}
	m.splitView.Root = root
	m.syncedLayoutWorkspaceID = wsID
	m.syncedLayoutTabID = tabID
	m.syncedSnapshotVer = m.store.Snapshot.Version
	m.syncedLayoutLeafIDs = root.LeafIDs()
}

func (m *WorkbenchModel) activeTabFallbackPaneIDs() []int {
	ws := m.store.ActiveWorkspace()
	if ws == nil {
		return nil
	}
	tab := m.store.ActiveTab()
	floatingUID := ""
	if ws.Floating != nil {
		floatingUID = ws.Floating.PaneUID
	}
	var ids []int
	for _, p := range m.store.Snapshot.Panes {
		if p.Collapsed || p.WorkspaceID != ws.ID || p.PaneID <= 0 {
			continue
		}
		if tab != nil && tab.ID > 0 && p.TabID > 0 && p.TabID != tab.ID {
			continue
		}
		if floatingUID != "" && p.UID == floatingUID {
			continue
		}
		ids = append(ids, p.PaneID)
	}
	return ids
}
