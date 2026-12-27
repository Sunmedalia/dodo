package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/store"

	"github.com/gdamore/tcell/v3"
)

// View implements runtime.Model on the single UI goroutine with zero mutexes.
func (m *WorkbenchModel) View(c *render.Canvas, hm *render.HitMap) {
	if c == nil {
		return
	}
	m.hits.Clear()
	bounds := c.Bounds()
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	m.width = bounds.W
	m.height = bounds.H

	th := m.theme
	c.Fill(bounds, ' ', th.BaseStyle())

	// Zen Mode: hide TopBar, Sidebar, and StatusBar so active pane fills 100% of terminal.
	if m.ops.zenMode {
		m.topBarRect = layout.Rect{}
		m.statusBarRect = layout.Rect{}
		m.sidebarRect = layout.Rect{}
		m.sidebarEdgeRect = layout.Rect{}
		m.mainRect = bounds
		m.renderMainBSP(c.Sub(bounds), m.hits, bounds)
		m.renderFloatingPopup(c, m.hits, bounds)
		m.renderZenApprovalPill(c, m.hits, bounds)
		m.captureCanvasSnapshot(c)
		m.renderSelectionOverlay(c)
		m.renderDragDropOverlay(c)
		if m.overlay != overlayNone {
			m.renderOverlay(c, m.hits)
		}
		if hm != nil {
			for _, t := range m.hits.Targets() {
				hm.Add(t)
			}
		}
		return
	}

	// Layout vertical bands: TopBar (1 row), Body, and optional persistent StatusBar (1 row).
	// When the sidebar is collapsed, the persistent bottom StatusBar (Menu ▴ and git branch)
	// collapses with it so the main canvas reclaims the bottom row.
	m.topBarRect = layout.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: 1}
	m.statusBarRect = layout.Rect{}
	if m.showStatusBar() && bounds.H >= 2 {
		m.statusBarRect = layout.Rect{X: bounds.X, Y: bounds.Y + bounds.H - 1, W: bounds.W, H: 1}
	}
	bodyRect, topRuleY, botRuleY := m.computeChromeBodyRect(bounds)
	m.topRuleY = topRuleY
	m.botRuleY = botRuleY

	// Compute Sidebar & Main rects before painting TopBar so TopBar tabs align cleanly with Main canvas.
	m.sidebarRect = layout.Rect{}
	m.sidebarEdgeRect = layout.Rect{}
	m.mainRect = bodyRect
	if bodyRect.W > 0 && bodyRect.H > 0 && m.store.SidebarOpen && bodyRect.W >= 40 {
		sw := m.store.SidebarWidth
		if sw < store.MinSidebarWidth {
			sw = store.MinSidebarWidth
		}
		maxSW := min(store.MaxSidebarWidth, bodyRect.W/2)
		if sw > maxSW {
			sw = maxSW
		}
		m.sidebarRect = layout.Rect{X: bodyRect.X, Y: bodyRect.Y, W: sw, H: bodyRect.H}
		m.sidebarEdgeRect = layout.Rect{X: bodyRect.X + sw, Y: bodyRect.Y, W: 1, H: bodyRect.H}
		m.mainRect = layout.Rect{X: bodyRect.X + sw + 1, Y: bodyRect.Y, W: bodyRect.W - sw - 1, H: bodyRect.H}
	} else {
		m.sidebarFocused = false
	}

	// 1. TopBar
	m.renderTopBar(c.Sub(m.topBarRect), m.hits, m.topBarRect)

	// 2. Body: optional resizable Sidebar + 1-cell draggable edge + Main BSP Canvas
	if bodyRect.W > 0 && bodyRect.H > 0 {
		if m.sidebarRect.W > 0 {
			m.renderSidebar(c.Sub(m.sidebarRect), m.hits, m.sidebarRect)
			m.renderSidebarEdge(c, m.hits, m.sidebarEdgeRect)
		}

		// 3. Main BSP Multi-Pane Canvas (borderless single-pane or shared-hairline multi-pane)
		bspRect := m.mainRect
		if m.shouldShowReconnectBanner() && bspRect.H >= 4 {
			bannerRect := layout.Rect{X: bspRect.X, Y: bspRect.Y, W: bspRect.W, H: 1}
			m.renderReconnectBanner(c, m.hits, bannerRect)
			bspRect = layout.Rect{X: bspRect.X, Y: bspRect.Y + 1, W: bspRect.W, H: bspRect.H - 1}
		}
		m.renderMainBSP(c.Sub(bspRect), m.hits, bspRect)

		// 3b. Legacy-parity focused pane highlight & rounded border corners in multi-pane mode
		m.renderFocusBorderOutline(c)

		// 4. Crisp 1-cell top & bottom horizontal rules with exact T-junctions (when enabled)
		m.renderChromeHairlines(c, bounds)

		// 5. Floating Popup Layer (when visible)
		m.renderFloatingPopup(c, m.hits, m.mainRect)
	}

	// 6. StatusBar (hosts calm minimal controls + all bottom toast messages)
	if m.statusBarRect.H > 0 {
		m.renderStatusBar(c.Sub(m.statusBarRect), m.hits, m.statusBarRect)
	}

	// Capture rendered pane cells before painting selection highlights, transient
	// status overlays, or drag previews.
	m.captureCanvasSnapshot(c)
	m.renderSelectionOverlay(c)

	// 6b. Ephemeral bottom status overlay (prefix hints / active toasts only) when
	// persistent StatusBar is collapsed with sidebar. Keeps mainRect height stable
	// (no PTY resize/SIGWINCH) and hides Menu ▴ / branch.
	if m.statusBarRect.H == 0 && bounds.H >= 2 {
		overlayRect := layout.Rect{X: bounds.X, Y: bounds.Y + bounds.H - 1, W: bounds.W, H: 1}
		transientHM := m.hits
		transientZ := 140 // above pane-local overlays (<=126) so HitMap matches visual paint order
		if m.overlay != overlayNone {
			transientHM = nil
		} else if m.floatingBoxRect.W > 0 {
			// Stay beneath floating popup's full-screen backdrop (ZIndex 79), matching persistent StatusBar.
			transientZ = 40
		}
		m.renderTransientStatusBar(c.Sub(overlayRect), transientHM, overlayRect, transientZ)
	}

	m.renderDragDropOverlay(c)

	// 7. Active Modal Overlay or Context Menu
	if m.overlay != overlayNone {
		m.renderOverlay(c, m.hits)
	}

	// Mirror every recorded HitTarget into the caller's HitMap.
	if hm != nil {
		for _, t := range m.hits.Targets() {
			hm.Add(t)
		}
	}
}

func (m *WorkbenchModel) renderTopBar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	c.Fill(rect, ' ', th.PanelStyle())

	x := rect.X
	endX := rect.X + rect.W

	// Far-left: clickable Sidebar toggle button (◧).
	x += kit.DrawButton(c, hm, x, rect.Y, endX-x, kit.ButtonSpec{
		ID:      "topbar:sidebar",
		Label:   m.asciiGlyph("◧", "|"),
		Tone:    kit.ToneNeutral,
		Hovered: m.hoverHitID == "topbar:sidebar",
		Active:  m.sidebarFocused,
		ZIndex:  10,
	}, th)

	// Active project/directory header lives inside the sidebar column.
	// Spaces are already listed directly underneath in the sidebar, so avoid
	// repeating a redundant workspace dropdown beside the project switcher.
	if m.sidebarRect.W > 0 {
		brandLimit := min(endX, m.sidebarEdgeRect.X)
		projName := m.activeProjectDisplayName()
		if m.opts.ListProjects != nil {
			caret := m.asciiGlyph("▾", "v")
			projLabel := projName + " " + caret
			projBadge, projTone := m.otherProjectsAttentionBadge()
			maxProjW := brandLimit - x
			if projBadge != "" {
				maxProjW = max(4, maxProjW-render.MeasureWidth(projBadge)-1)
			}
			if x+4 <= brandLimit && maxProjW >= 4 {
				pw := kit.DrawButton(c, hm, x, rect.Y, min(maxProjW, brandLimit-x), kit.ButtonSpec{
					ID:      "topbar:projects",
					Label:   projLabel,
					Tone:    kit.ToneNeutral,
					Hovered: m.hoverHitID == "topbar:projects",
					ZIndex:  10,
				}, th)
				x += pw
				if projBadge != "" {
					pbW := render.MeasureWidth(projBadge) + 1
					if x+pbW <= brandLimit {
						st := tcell.StyleDefault.Foreground(kit.ToneColor(projTone, th)).Background(th.Surface1).Bold(true)
						c.DrawText(x, rect.Y, pbW, " "+projBadge, st)
						if hm != nil {
							hm.Add(render.HitTarget{Rect: layout.Rect{X: x, Y: rect.Y, W: pbW, H: 1}, Kind: render.HitButton, ID: "topbar:projects", ZIndex: 10})
						}
						x += pbW
					}
				}
			}
		} else if x+2 <= brandLimit {
			brandW := c.DrawTextEllipsis(x, rect.Y, brandLimit-x, " "+projName, th.BaseStyle().Bold(true))
			x += brandW
		}
		// Align the first tab's leading edge directly over the sidebar border column.
		if m.sidebarEdgeRect.X >= x {
			x = m.sidebarEdgeRect.X
		}
	} else if x < endX {
		x++
	}
	ws := m.store.ActiveWorkspace()

	// Right-aligned quiet controls: collapsed input-mode safety warnings (highest priority),
	// degraded connection status (hidden when connected), alert-by-exception global pills,
	// and single-pane split/unzoom icons.
	rightX := endX

	if !m.showStatusBar() {
		rightX = m.renderTopBarCollapsedSafetyPills(c, hm, rect, x, rightX)
	}

	connIcon, connLabel, connTone := m.connectionStatus()
	if connIcon != "" || connLabel != "" {
		connText := connIcon
		if connLabel != "" {
			connText = connIcon + " " + connLabel
		}
		connW := render.MeasureWidth(connText)
		if rightX-connW-2 > x+8 {
			cx := rightX - connW - 1
			kit.DrawStatusChip(c, cx, rect.Y, connW, connIcon, connLabel, connTone, th)
			if hm != nil {
				hm.Add(render.HitTarget{Rect: layout.Rect{X: cx, Y: rect.Y, W: connW, H: 1}, Kind: render.HitButton, ID: "topbar:reconnect", ZIndex: 10})
			}
			rightX = cx - 1
		} else if connIcon != "" && rightX-2 > x+4 {
			cx := rightX - 2
			kit.DrawStatusChip(c, cx, rect.Y, 1, connIcon, "", connTone, th)
			if hm != nil {
				hm.Add(render.HitTarget{Rect: layout.Rect{X: cx, Y: rect.Y, W: 1, H: 1}, Kind: render.HitButton, ID: "topbar:reconnect", ZIndex: 10})
			}
			rightX = cx - 1
		}
	}

	if m.store.Snapshot.AttachedClients > 1 {
		icon := m.asciiGlyph("⧉", "#")
		lbl := fmt.Sprintf("%d", m.store.Snapshot.AttachedClients)
		cw := render.MeasureWidth(icon) + 1 + len(lbl)
		if rightX-cw-2 > x+8 {
			cx := rightX - cw - 1
			kit.DrawStatusChip(c, cx, rect.Y, cw, icon, lbl, kit.ToneInfo, th)
			rightX = cx - 1
		}
	}

	// Alert-by-exception global pills (hidden when 0 so TopBar stays serene at rest).
	rightX = m.renderTopBarAlertPills(c, hm, rect, x, rightX)

	// In single-pane, zoomed, or ultra-narrow (<56 cols) mode, surface direct one-click
	// Split (◫ / ⊟), Unzoom (❐), Group Hide pill, and pane drag grip (⠿).
	singlePane := !m.isMultiPaneTab() || (m.mainRect.W > 0 && m.mainRect.W < 56)
	if singlePane {
		if fp := m.store.FocusedPane(); fp != nil {
			if m.store.EffectiveZoomPaneUID() != "" {
				unzoomGlyph := m.asciiGlyph("❐", "R")
				unzoomW := paneIconButtonWidth(unzoomGlyph)
				if rightX-unzoomW > x+6 {
					rightX -= unzoomW
					m.drawPaneIconButton(c, hm, rightX, rect.Y, "topbar:unzoom", unzoomGlyph, kit.ToneWarning, true, 10)
				}
			}
			splitDownGlyph := m.asciiGlyph("⊟", "=")
			splitDownW := paneIconButtonWidth(splitDownGlyph)
			if rightX-splitDownW > x+6 {
				rightX -= splitDownW
				m.drawPaneIconButton(c, hm, rightX, rect.Y, "topbar:split_down", splitDownGlyph, kit.ToneNeutral, false, 10)
			}
			splitRightGlyph := m.asciiGlyph("◫", "|")
			splitRightW := paneIconButtonWidth(splitRightGlyph)
			if rightX-splitRightW > x+6 {
				rightX -= splitRightW
				m.drawPaneIconButton(c, hm, rightX, rect.Y, "topbar:split_right", splitRightGlyph, kit.ToneNeutral, false, 10)
			}
			if fp.OwnerGroupID != "" {
				hideLbl := m.asciiGlyph("◌ Hide", "h Hide")
				hideW := kit.MeasureButton(hideLbl)
				if rightX-hideW > x+6 {
					rightX -= hideW
					kit.DrawButton(c, hm, rightX, rect.Y, hideW, kit.ButtonSpec{
						ID:      "topbar:hide_pane",
						Label:   hideLbl,
						Tone:    kit.ToneInfo,
						Hovered: m.hoverHitID == "topbar:hide_pane",
						ZIndex:  10,
					}, th)
				}
			}
			if ws != nil && len(ws.Tabs) > 1 {
				gripGlyph := m.asciiGlyph("⠿", ":")
				gripW := paneIconButtonWidth(gripGlyph)
				if rightX-gripW > x+6 {
					rightX -= gripW
					m.drawPaneIconButton(c, hm, rightX, rect.Y, "topbar:pane_drag", gripGlyph, kit.ToneNeutral, false, 10)
				}
			}
			if rightX > x+2 {
				rightX--
			}
		}
	}

	// Middle: Active workspace tabs via kit.TabBar with trailing clickable "+" button!
	if ws != nil && rightX > x+2 {
		items := make([]kit.TabItem, 0, len(ws.Tabs))
		activeIdx := 0
		activeTab := m.store.ActiveTab()
		for i, tab := range ws.Tabs {
			title := tab.Title
			if title == "" {
				title = fmt.Sprintf("Tab %d", i+1)
			}
			if activeTab != nil && tab.ID == activeTab.ID {
				activeIdx = i
			}
			badge, badgeTone := m.tabAttentionBadge(ws.ID, tab.ID)
			items = append(items, kit.TabItem{
				ID:        fmt.Sprintf("tab:%d", tab.ID),
				Title:     fmt.Sprintf("%d:%s", i+1, title),
				Badge:     badge,
				BadgeTone: badgeTone,
				Closable:  len(ws.Tabs) > 1,
				Data:      tab.ID,
			})
		}
		m.activeTabBar.Items = items
		m.activeTabBar.ActiveIndex = activeIdx
		m.activeTabBar.HoverID = m.hoverHitID
		m.activeTabBar.ShowNewButton = true
		m.activeTabBar.NewButtonID = "topbar:tab:new"
		m.activeTabBar.NewButtonLabel = "+"
		m.activeTabBar.AlignLeftDivider = m.sidebarRect.W > 0 && x == m.sidebarEdgeRect.X
		m.activeTabBar.ASCII = m.opts.ASCII
		m.activeTabBar.ZIndex = 10
		tabRect := layout.Rect{X: x, Y: rect.Y, W: rightX - x, H: 1}
		m.activeTabBar.Render(c.Sub(tabRect), hm, tabRect, th)
	}
}

func (m *WorkbenchModel) activeProjectDisplayName() string {
	for _, p := range m.attention.otherProjects {
		if p.Active && strings.TrimSpace(p.Name) != "" {
			return strings.TrimSpace(p.Name)
		}
	}
	if root := m.activeWorkspaceRoot(); root != "" {
		if base := filepath.Base(filepath.Clean(root)); base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return "DODO"
}

func (m *WorkbenchModel) renderSidebarEdge(c *render.Canvas, hm *render.HitMap, edge layout.Rect) {
	if edge.W <= 0 || edge.H <= 0 {
		return
	}
	active := m.draggingSidebar || m.hoverSidebarEdge
	glyph := '│'
	if m.opts.ASCII {
		glyph = '|'
	} else if active {
		glyph = '┃'
	}
	c.DrawVLine(edge.X, edge.Y, edge.H, glyph, m.theme.DividerStyle(active))
	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   edge,
			Kind:   render.HitSidebarEdge,
			ID:     "sidebar:edge",
			ZIndex: 21,
		})
	}
}

func (m *WorkbenchModel) renderMainBSP(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	clear(m.paneRects)
	m.ensureSplitTreeFresh()
	if m.splitView.Root == nil {
		m.renderEmptyMain(c, rect)
		return
	}

	m.splitView.ZoomedPaneID = 0
	if zoomUID := m.store.EffectiveZoomPaneUID(); zoomUID != "" {
		if zp := m.store.PaneByUID(zoomUID); zp != nil {
			m.splitView.ZoomedPaneID = zp.PaneID
		}
	}
	// Ultra-narrow terminal auto single-pane degradation (< 56 cols focuses active pane full-width).
	if m.splitView.ZoomedPaneID == 0 && (rect.W < 56 || m.ops.zenMode) && len(m.splitView.Root.LeafIDs()) > 1 {
		if fp := m.store.FocusedPane(); fp != nil {
			m.splitView.ZoomedPaneID = fp.PaneID
		}
	}
	m.splitView.FocusedPaneID = 0
	if !m.isFloatingPopupFocused() && !m.sidebarFocused {
		if fp := m.store.FocusedPane(); fp != nil {
			m.splitView.FocusedPaneID = fp.PaneID
		}
	}

	multiPane := len(m.splitView.Root.LeafIDs()) > 1 && m.splitView.ZoomedPaneID == 0
	m.splitView.Render(c, hm, rect, m.theme, func(pc *render.Canvas, paneID int, paneRect layout.Rect, focused bool) {
		info := m.store.PaneByID(paneID)
		if info == nil {
			return
		}
		m.renderLeafPane(pc, hm, *info, paneRect, focused, m.splitView.ZoomedPaneID == paneID, multiPane, 1)
	})
}

// renderLeafPane paints a single pane cleanly without redundant 4-sided boxes:
//   - Single-pane / zoomed mode fills rect edge-to-edge with zero outer frame.
//   - Multi-pane mode uses SplitView's shared 1-cell dividers plus a sleek 1-row
//     pane header bar with focus accent bar and hoverable split/zoom/close icons.
func (m *WorkbenchModel) renderLeafPane(
	c *render.Canvas,
	hm *render.HitMap,
	info appport.PaneInfo,
	rect layout.Rect,
	focused bool,
	zoomed bool,
	multiPane bool,
	baseZ int,
) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	pm := m.ensurePane(info)
	inner := rect

	if multiPane && rect.H >= 2 {
		hdrRect := layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}
		m.renderPaneHeaderBar(c, hm, info, pm, hdrRect, focused, zoomed, baseZ)
		inner = layout.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: rect.H - 1}
	}

	if inner.W <= 0 || inner.H <= 0 {
		return
	}
	m.paneRects[info.UID] = inner
	m.paneSizes[info.UID] = [2]int{inner.W, inner.H}

	if pm != nil {
		ctx := m.paneContextFor(info, inner.W, inner.H, focused, zoomed, nil)
		ctx.MultiPane = multiPane
		pm.View(c.Sub(inner), hm, ctx)
	}
}
