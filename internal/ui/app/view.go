package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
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
		m.renderMainBSP(c.Sub(m.mainRect), m.hits, m.mainRect)

		// 4. Crisp 1-cell top & bottom horizontal rules with exact T-junctions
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
		Label:   "◧",
		Tone:    kit.ToneNeutral,
		Hovered: m.hoverHitID == "topbar:sidebar",
		Active:  m.sidebarFocused,
		ZIndex:  10,
	}, th)

	// Brand + active workspace switcher pill.
	if x+5 < endX {
		brandW := c.DrawText(x, rect.Y, min(5, endX-x), " DODO", th.BaseStyle().Bold(true))
		x += brandW
	}
	ws := m.store.ActiveWorkspace()
	if ws != nil && x+3 < endX {
		wsLabel := ws.Title
		if wsLabel == "" {
			wsLabel = ws.Ref
		}
		maxWS := min(22, max(8, rect.W/5))
		if m.sidebarRect.W > 0 && m.sidebarEdgeRect.X > x+2 {
			maxWS = min(maxWS, m.sidebarEdgeRect.X-x)
		}
		if maxWS >= 4 {
			w := kit.DrawButton(c, hm, x, rect.Y, min(maxWS, endX-x), kit.ButtonSpec{
				ID:      "topbar:workspace",
				Label:   wsLabel + " ▾",
				Tone:    kit.ToneNeutral,
				Hovered: m.hoverHitID == "topbar:workspace",
				ZIndex:  10,
			}, th)
			x += w
		}
	}

	// Align Tab Strip directly above the Main canvas when Sidebar is open.
	if m.sidebarRect.W > 0 && m.mainRect.X > x {
		x = m.mainRect.X
	} else if x < endX {
		x++
	}

	// Right-aligned quiet controls: Theme icon, degraded connection status (hidden when connected),
	// and single-pane split/unzoom icons.
	rightX := endX
	if rightX > x+6 {
		rightX-- // 1-cell breathing margin on far right
	}

	themeIcon := m.themeIconGlyph()
	themeW := compactIconWidth(themeIcon)
	if rightX-themeW > x+4 {
		rightX -= themeW
		m.drawCompactIconButton(c, hm, rightX, rect.Y, "topbar:theme", themeIcon, kit.ToneNeutral, false, 10)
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
			rightX = cx - 1
		} else if connIcon != "" && rightX-2 > x+4 {
			cx := rightX - 2
			kit.DrawStatusChip(c, cx, rect.Y, 1, connIcon, "", connTone, th)
			rightX = cx - 1
		}
	}

	// Alert-by-exception global pills (hidden when 0 so TopBar stays serene at rest).
	if perms, _, done, _ := m.globalLiveCounts(); perms > 0 || done > 0 {
		if done > 0 {
			lbl := fmt.Sprintf("✓ %d", done)
			w := kit.MeasureButton(lbl)
			if rightX-w-1 > x+10 {
				rightX -= w
				kit.DrawButton(c, hm, rightX, rect.Y, w, kit.ButtonSpec{
					ID:      "topbar:done",
					Label:   lbl,
					Tone:    kit.ToneSuccess,
					Hovered: m.hoverHitID == "topbar:done",
					ZIndex:  10,
				}, th)
				if hm != nil {
					hm.Add(render.HitTarget{Rect: layout.Rect{X: rightX, Y: rect.Y, W: w, H: 1}, Kind: render.HitStatusPill, ID: "topbar:done", ZIndex: 11})
				}
			}
		}
		if perms > 0 {
			lbl := fmt.Sprintf("⚠ %d", perms)
			w := kit.MeasureButton(lbl)
			if rightX-w-1 > x+10 {
				rightX -= w
				kit.DrawButton(c, hm, rightX, rect.Y, w, kit.ButtonSpec{
					ID:      "topbar:perms",
					Label:   lbl,
					Tone:    kit.ToneWarning,
					Hovered: m.hoverHitID == "topbar:perms",
					ZIndex:  10,
				}, th)
				if hm != nil {
					hm.Add(render.HitTarget{Rect: layout.Rect{X: rightX, Y: rect.Y, W: w, H: 1}, Kind: render.HitStatusPill, ID: "topbar:perms", ZIndex: 11})
				}
			}
		}
	}

	// In single-pane / zoomed mode, surface direct one-click Split (◫ / ⬓) and Unzoom (⤢) buttons.
	if !m.isMultiPaneTab() && m.store.FocusedPane() != nil {
		if rightX > x+8 {
			rightX--
		}
		if m.store.EffectiveZoomPaneUID() != "" {
			unzoomW := compactIconWidth("⤢")
			if rightX-unzoomW > x+6 {
				rightX -= unzoomW
				m.drawCompactIconButton(c, hm, rightX, rect.Y, "topbar:unzoom", "⤢", kit.ToneWarning, true, 10)
			}
		}
		splitDownW := compactIconWidth("⬓")
		if rightX-splitDownW > x+6 {
			rightX -= splitDownW
			m.drawCompactIconButton(c, hm, rightX, rect.Y, "topbar:split_down", "⬓", kit.ToneNeutral, false, 10)
		}
		splitRightW := compactIconWidth("◫")
		if rightX-splitRightW > x+6 {
			rightX -= splitRightW
			m.drawCompactIconButton(c, hm, rightX, rect.Y, "topbar:split_right", "◫", kit.ToneNeutral, false, 10)
		}
		if rightX > x+2 {
			rightX--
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
		m.activeTabBar.ZIndex = 10
		tabRect := layout.Rect{X: x, Y: rect.Y, W: rightX - x, H: 1}
		m.activeTabBar.Render(c.Sub(tabRect), hm, tabRect, th)
	}
}

func (m *WorkbenchModel) themeIconGlyph() string {
	switch m.themeName {
	case "light":
		return "☀"
	case "dark":
		return "☾"
	case "high-contrast":
		return "◈"
	default:
		return "◐"
	}
}

func (m *WorkbenchModel) connectionStatus() (icon, label string, tone kit.BadgeTone) {
	switch m.store.ConnState {
	case store.ConnConnected:
		return "", "", kit.ToneSuccess
	case store.ConnConnecting:
		return "◐", "connecting", kit.ToneWarning
	case store.ConnReconnecting:
		if m.store.ReconnectAttempt > 1 {
			return "◐", fmt.Sprintf("reconnecting (%d)", m.store.ReconnectAttempt), kit.ToneWarning
		}
		return "◐", "reconnecting", kit.ToneWarning
	default:
		if m.store.HasSnapshot && m.store.LastError == nil {
			return "", "", kit.ToneSuccess
		}
		if !m.store.HasSnapshot && m.store.LastError == nil {
			return "◐", "connecting", kit.ToneWarning
		}
		return "✗", "offline", kit.ToneError
	}
}

func (m *WorkbenchModel) renderSidebarEdge(c *render.Canvas, hm *render.HitMap, edge layout.Rect) {
	if edge.W <= 0 || edge.H <= 0 {
		return
	}
	active := m.draggingSidebar || m.hoverSidebarEdge
	glyph := '│'
	if active {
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
	c.Fill(rect, ' ', th.PanelStyle())

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitButton,
			ID:     "pane:header:" + info.UID,
			Data:   info.UID,
			ZIndex: baseZ + 2,
		})
	}

	x := rect.X
	rightX := rect.X + rect.W
	if focused {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0).Bold(true))
	} else {
		c.SetCell(x, rect.Y, ' ', th.BaseStyle())
	}
	x++

	// Reveal compact action icons only on the focused pane or when hovering the header.
	headerHovered := m.overlay == overlayNone && m.hasHover && rect.Contains(m.hoverX, m.hoverY)
	if focused || headerHovered || zoomed {
		if rightX > x+6 {
			rightX-- // 1-cell breathing margin before vertical divider or edge
		}
		drawIcon := func(id, glyph string, tone kit.BadgeTone, active bool) {
			bw := compactIconWidth(glyph)
			if rightX-bw <= x+4 {
				return
			}
			rightX -= bw
			m.drawCompactIconButton(c, hm, rightX, rect.Y, id, glyph, tone, active, baseZ+5)
		}
		drawIcon("pane:close:"+info.UID, "×", kit.ToneError, false)
		drawIcon("pane:zoom:"+info.UID, "⤢", kit.ToneWarning, zoomed)
		drawIcon("pane:split_h:"+info.UID, "⬓", kit.ToneNeutral, false)
		drawIcon("pane:split_v:"+info.UID, "◫", kit.ToneNeutral, false)
		if rightX > x+2 {
			rightX--
		}
	} else if rightX > x+1 {
		rightX--
	}

	// Left-aligned status light (for agents) or quiet kind glyph + clean display title.
	ind, hasInd := m.paneHeaderStatus(info, pm)
	if hasInd {
		glyphFG := statusToneColor(ind.Tone, th)
		if x+2 < rightX {
			st := th.StatusChipStyle(glyphFG)
			if ind.Tone == "warning" || ind.Tone == "error" {
				st = st.Bold(true)
			}
			c.DrawText(x, rect.Y, 2, ind.Glyph+" ", st)
			x += 2
		}
	} else {
		glyph := paneKindGlyph(info.Kind)
		glyphFG := th.TextMuted
		if focused {
			glyphFG = th.TextSecondary
		}
		if x+2 < rightX {
			c.DrawText(x, rect.Y, 2, glyph+" ", tcell.StyleDefault.Foreground(glyphFG).Background(th.Surface0))
			x += 2
		}
	}

	title := displayPaneTitle(info, pm)
	if x < rightX {
		titleSt := th.MutedStyle()
		if focused {
			titleSt = th.BaseStyle().Bold(true)
		}
		x += c.DrawTextEllipsis(x, rect.Y, rightX-x, title, titleSt)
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
	if badgeText == "" && hasInd && ind.Label != "" {
		badgeText = ind.Label
		badgeSt = th.StatusChipStyle(statusToneColor(ind.Tone, th))
		if ind.Tone == "warning" || ind.Tone == "error" {
			badgeSt = badgeSt.Bold(true)
		}
	}
	if badgeText != "" && x+3 < rightX {
		c.DrawTextEllipsis(x, rect.Y, rightX-x, " · "+badgeText, badgeSt)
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
		if info.PendingPermissions > 0 {
			lbl := "approval"
			if info.PendingPermissions > 1 {
				lbl = fmt.Sprintf("approval (%d)", info.PendingPermissions)
			}
			return pane.StatusIndicator{Glyph: "⚠", Label: lbl, Tone: "warning"}, true
		}
		if info.AgentTurnActive || strings.EqualFold(info.AgentState, "running") || strings.EqualFold(info.AgentState, "thinking") {
			return pane.StatusIndicator{Glyph: "◐", Label: "thinking", Tone: "info"}, true
		}
		if strings.EqualFold(info.AgentState, "error") {
			return pane.StatusIndicator{Glyph: "✗", Label: "error", Tone: "error"}, true
		}
		return pane.StatusIndicator{Glyph: "●", Tone: "success"}, true
	}
	if (kind == "terminal" || kind == "term" || kind == "shell") && strings.TrimSpace(info.ExternalAgent) != "" {
		st := strings.ToLower(strings.TrimSpace(info.ExternalState))
		switch {
		case info.PendingPermissions > 0 || st == "permission":
			return pane.StatusIndicator{Glyph: "⚠", Label: "approval", Tone: "warning"}, true
		case st == "running":
			return pane.StatusIndicator{Glyph: "◐", Label: "running", Tone: "info"}, true
		case st == "error":
			return pane.StatusIndicator{Glyph: "✗", Label: "error", Tone: "error"}, true
		default:
			return pane.StatusIndicator{Glyph: "●", Tone: "success"}, true
		}
	}
	return pane.StatusIndicator{}, false
}

func statusToneColor(tone string, th theme.Theme) tcell.Color {
	switch tone {
	case "success":
		return th.Success
	case "info":
		return th.Info
	case "warning":
		return th.Warning
	case "error":
		return th.Error
	default:
		return th.TextSecondary
	}
}

func paneKindGlyph(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "agent":
		return "◆"
	case "terminal":
		return "▸"
	case "files":
		return "▤"
	case "diff", "review":
		return "±"
	default:
		return "▪"
	}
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
