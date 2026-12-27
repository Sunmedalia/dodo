package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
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

	// Layout vertical bands: TopBar (1 row), optional top hairline, Body, optional bottom hairline, StatusBar (1 row).
	m.topBarRect = layout.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: 1}
	m.statusBarRect = layout.Rect{}
	if bounds.H >= 2 {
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

	// Capture rendered pane cells before painting selection highlights & drag previews.
	m.captureCanvasSnapshot(c)
	m.renderSelectionOverlay(c)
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

	// Brand / active project switcher + workspace switcher live inside the sidebar column.
	if m.sidebarRect.W > 0 {
		brandLimit := min(endX, m.sidebarEdgeRect.X)
		if m.opts.ListProjects != nil {
			projName := m.activeProjectDisplayName()
			caret := m.asciiGlyph("▾", "v")
			projLabel := projName + " " + caret
			maxProjW := min(20, max(8, brandLimit-x))
			if projBadge, _ := m.otherProjectsAttentionBadge(); projBadge != "" {
				maxProjW = max(6, maxProjW-render.MeasureWidth(projBadge)-1)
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
				if projBadge, projTone := m.otherProjectsAttentionBadge(); projBadge != "" {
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
		} else if x+5 <= brandLimit {
			brandW := c.DrawText(x, rect.Y, min(5, brandLimit-x), " DODO", th.BaseStyle().Bold(true))
			x += brandW
		}
		ws := m.store.ActiveWorkspace()
		if ws != nil && x+3 < brandLimit {
			wsLabel := ws.Title
			if wsLabel == "" {
				wsLabel = ws.Ref
			}
			maxWS := min(22, max(8, rect.W/5))
			maxWS = min(maxWS, brandLimit-x)
			if maxWS >= 4 {
				w := kit.DrawButton(c, hm, x, rect.Y, min(maxWS, endX-x), kit.ButtonSpec{
					ID:      "topbar:workspace",
					Label:   wsLabel + " " + m.asciiGlyph("▾", "v"),
					Tone:    kit.ToneNeutral,
					Hovered: m.hoverHitID == "topbar:workspace",
					ZIndex:  10,
				}, th)
				x += w
			}
		}
		// Align the first tab's leading edge directly over the sidebar border column.
		if m.sidebarEdgeRect.X >= x {
			x = m.sidebarEdgeRect.X
		}
	} else if x < endX {
		x++
	}
	ws := m.store.ActiveWorkspace()

	// Right-aligned quiet controls: degraded connection status (hidden when connected),
	// alert-by-exception global pills, and single-pane split/unzoom icons.
	rightX := endX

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

func (m *WorkbenchModel) renderPaneHeaderBar(
	c *render.Canvas,
	hm *render.HitMap,
	info appport.PaneInfo,
	pm pane.Model,
	rect layout.Rect,
	focused bool,
	zoomed bool,
	baseZ int,
) {
	th := m.theme
	hGlyph := '─'
	if m.opts.ASCII {
		hGlyph = '-'
	}
	lineSt := th.DividerStyle(false)
	if focused {
		lineSt = th.FocusedBorderStyle()
	}
	c.DrawHLine(rect.X, rect.Y, rect.W, hGlyph, lineSt)

	hasLeftLine := rect.X > m.mainRect.X || m.sidebarEdgeRect.W > 0
	stacked := rect.Y > m.mainRect.Y

	titleStartX := rect.X + 1
	if !hasLeftLine && rect.W >= 10 {
		titleStartX = rect.X + 2
	}
	if titleStartX >= rect.X+rect.W {
		titleStartX = rect.X
	}

	rightX := rect.X + rect.W
	if rightX > titleStartX+4 {
		rightX-- // keep rightmost cell clear for rounded corner (╮/╯) or connecting rule
	}

	// Reveal symmetric 3-cell action icons only on the focused pane or when hovering the header.
	headerHovered := m.overlay == overlayNone && m.hasHover && rect.Contains(m.hoverX, m.hoverY)
	if focused || headerHovered || zoomed {
		drawIcon := func(id, glyph string, tone kit.BadgeTone, active bool) {
			bw := paneIconButtonWidth(glyph)
			if rightX-bw < titleStartX+4 {
				return
			}
			rightX -= bw
			m.drawPaneIconButton(c, hm, rightX, rect.Y, id, glyph, tone, active, baseZ+25)
		}
		zoomGlyph := m.asciiGlyph("□", "Z")
		if zoomed {
			zoomGlyph = m.asciiGlyph("❐", "R")
		}
		drawIcon("pane:close:"+info.UID, m.asciiGlyph("×", "x"), kit.ToneError, false)
		if info.OwnerGroupID != "" {
			drawIcon("pane:hide:"+info.UID, m.asciiGlyph("◌", "h"), kit.ToneInfo, false)
		}
		drawIcon("pane:zoom:"+info.UID, zoomGlyph, kit.ToneWarning, zoomed)
		drawIcon("pane:split_h:"+info.UID, m.asciiGlyph("⊟", "="), kit.ToneNeutral, false)
		drawIcon("pane:split_v:"+info.UID, m.asciiGlyph("◫", "|"), kit.ToneNeutral, false)
	}

	titleLimitX := rightX
	if stacked && titleLimitX-titleStartX >= 14 {
		titleLimitX -= 4 // preserve a visible draggable horizontal resize handle on stacked panes
	} else if titleLimitX-titleStartX >= 8 {
		titleLimitX--
	}

	// Embedded title pill: leading space + status light / kind glyph + clean title + optional badge + trailing space.
	x := titleStartX
	if x < titleLimitX {
		c.SetCell(x, rect.Y, ' ', th.BaseStyle())
		x++
	}
	ind, hasInd := m.paneHeaderStatus(info, pm)
	if hasInd {
		glyphFG := statusToneColor(ind.Tone, th)
		if x+2 <= titleLimitX {
			st := th.StatusChipStyle(glyphFG)
			if ind.Tone == "warning" || ind.Tone == "error" {
				st = st.Bold(true)
			}
			c.DrawText(x, rect.Y, 2, ind.Glyph+" ", st)
			x += 2
		}
	} else {
		glyph := m.paneGlyph(info.Kind)
		glyphFG := th.TextMuted
		if focused {
			glyphFG = th.TextSecondary
		}
		if x+2 <= titleLimitX {
			c.DrawText(x, rect.Y, 2, glyph+" ", tcell.StyleDefault.Foreground(glyphFG).Background(th.Surface0))
			x += 2
		}
	}

	title := displayPaneTitle(info, pm)
	if x < titleLimitX {
		titleSt := th.MutedStyle()
		if focused {
			titleSt = th.BaseStyle().Bold(true)
		}
		x += c.DrawTextEllipsis(x, rect.Y, titleLimitX-x, title, titleSt)
	}

	badgeText := ""
	badgeSt := th.MutedStyle()
	isAgentKind := strings.EqualFold(strings.TrimSpace(info.Kind), "agent")
	if pm != nil && !isAgentKind {
		if b := strings.TrimSpace(pm.Badge()); b != "" {
			badgeText = b
			if strings.Contains(b, "⚠") || strings.Contains(b, "COPY") {
				badgeSt = th.WarningStyle().Bold(true)
			} else if strings.Contains(b, "error") || strings.Contains(b, "EXITED") {
				badgeSt = th.ErrorStyle()
			} else if strings.Contains(b, "thinking") {
				badgeSt = th.InfoStyle()
			}
		}
	}
	if badgeText == "" && !focused && m.unreadDone[info.UID] != "" {
		badgeText = m.asciiGlyph("✓ done", "+ done")
		badgeSt = th.SuccessStyle().Bold(true)
	}
	if badgeText == "" && hasInd && ind.Label != "" {
		badgeText = ind.Label
		badgeSt = th.StatusChipStyle(statusToneColor(ind.Tone, th))
		if ind.Tone == "warning" || ind.Tone == "error" {
			badgeSt = badgeSt.Bold(true)
		}
	}
	if badgeText != "" && x+3 < titleLimitX {
		x += c.DrawTextEllipsis(x, rect.Y, titleLimitX-x, " · "+badgeText, badgeSt)
	}
	if x > titleStartX && x < rightX {
		c.SetCell(x, rect.Y, ' ', th.BaseStyle())
		x++
	}

	if hm != nil {
		hdrRect := layout.Rect{X: rect.X, Y: rect.Y, W: max(1, rightX-rect.X), H: 1}
		if stacked {
			// On stacked panes, limit pane-drag hit target to the title pill so the trailing
			// horizontal border rule remains directly draggable as the vertical split divider.
			hdrRect = layout.Rect{X: titleStartX, Y: rect.Y, W: max(1, x-titleStartX), H: 1}
		}
		hm.Add(render.HitTarget{
			Rect:   hdrRect,
			Kind:   render.HitButton,
			ID:     "pane:header:" + info.UID,
			Data:   info.UID,
			ZIndex: baseZ + 22,
		})
	}
}

func paneIconButtonWidth(glyph string) int {
	gw := render.MeasureWidth(glyph)
	if gw < 1 {
		gw = 1
	}
	return gw + 2
}

// drawPaneIconButton renders a symmetric 3-cell icon button (" " + glyph + " ")
// with identical optical spacing at rest and a centered Surface2 hover highlight.
func (m *WorkbenchModel) drawPaneIconButton(
	c *render.Canvas,
	hm *render.HitMap,
	x, y int,
	id, glyph string,
	tone kit.BadgeTone,
	active bool,
	zIndex int,
) {
	th := m.theme
	gw := max(1, render.MeasureWidth(glyph))
	bw := gw + 2
	hovered := m.hoverHitID == id
	st := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0)
	switch {
	case active:
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true)
	case hovered:
		fg := th.TextPrimary
		if tone == kit.ToneError {
			fg = th.Error
		}
		st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
	}
	c.DrawText(x, y, bw, " "+glyph+" ", st)
	if hm != nil && id != "" {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: bw, H: 1},
			Kind:   render.HitButton,
			ID:     id,
			ZIndex: zIndex,
		})
	}
}

func compactIconWidth(glyph string) int {
	gw := render.MeasureWidth(glyph)
	if gw < 1 {
		gw = 1
	}
	return gw + 1
}

// drawCompactIconButton renders a quiet 2-cell icon button (" " + glyph) with
// muted ink at rest and a crisp Surface2 highlight on hover.
func (m *WorkbenchModel) drawCompactIconButton(
	c *render.Canvas,
	hm *render.HitMap,
	x, y int,
	id, glyph string,
	tone kit.BadgeTone,
	active bool,
	zIndex int,
) {
	th := m.theme
	gw := max(1, render.MeasureWidth(glyph))
	bw := gw + 1
	hovered := m.hoverHitID == id
	st := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0)
	switch {
	case active:
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true)
	case hovered:
		fg := th.TextPrimary
		if tone == kit.ToneError {
			fg = th.Error
		}
		st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
	}
	c.SetCell(x, y, ' ', th.BaseStyle())
	c.DrawText(x+1, y, gw, glyph, st)
	if hm != nil && id != "" {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: bw, H: 1},
			Kind:   render.HitButton,
			ID:     id,
			ZIndex: zIndex,
		})
	}
}

func (m *WorkbenchModel) paneHeaderStatus(info appport.PaneInfo, pm pane.Model) (pane.StatusIndicator, bool) {
	if sp, ok := pm.(pane.StatusIndicatorProvider); ok {
		ind := sp.StatusIndicator()
		if ind.Glyph != "" {
			return ind, true
		}
	}
	kind := strings.ToLower(strings.TrimSpace(info.Kind))
	if kind == "agent" {
		if isPaneWaitingApproval(info) {
			lbl := "approval"
			if info.PendingPermissions > 1 {
				lbl = fmt.Sprintf("approval (%d)", info.PendingPermissions)
			}
			return pane.StatusIndicator{Glyph: "⚠", Label: lbl, Tone: "warning"}, true
		}
		if isPaneRunning(info) {
			return pane.StatusIndicator{Glyph: "◐", Label: "thinking", Tone: "info"}, true
		}
		if isPaneError(info) {
			return pane.StatusIndicator{Glyph: "✗", Label: "error", Tone: "error"}, true
		}
		return pane.StatusIndicator{Glyph: "●", Tone: "success"}, true
	}
	if (kind == "terminal" || kind == "term" || kind == "shell") && strings.TrimSpace(info.ExternalAgent) != "" {
		switch {
		case isPaneWaitingApproval(info):
			return pane.StatusIndicator{Glyph: "⚠", Label: "approval", Tone: "warning"}, true
		case isPaneRunning(info):
			return pane.StatusIndicator{Glyph: "◐", Label: "running", Tone: "info"}, true
		case isPaneError(info):
			return pane.StatusIndicator{Glyph: "✗", Label: "error", Tone: "error"}, true
		default:
			return pane.StatusIndicator{Glyph: "●", Tone: "success"}, true
		}
	}
	return pane.StatusIndicator{}, false
}

func (m *WorkbenchModel) renderEmptyMain(c *render.Canvas, rect layout.Rect) {
	th := m.theme
	c.Fill(rect, ' ', th.BaseStyle())
	cy := rect.Y + rect.H/2
	cx := rect.X + 2
	w := max(1, rect.W-4)

	var msg string
	st := th.SecondaryStyle()
	switch {
	case m.store.LastError != nil && !m.store.HasSnapshot:
		msg = "Daemon unavailable: " + m.store.LastError.Error()
		st = th.ErrorStyle()
	case !m.store.HasSnapshot:
		msg = "Connecting to Dodo workbench…"
	default:
		msg = "No panes open — press ^B v to split terminal or click Menu ▴"
	}
	c.DrawTextEllipsis(cx, cy, w, msg, st)
}
