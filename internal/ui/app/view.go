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

	// Layout vertical bands: TopBar (1 row), Body (H-2 rows), StatusBar (1 row).
	m.topBarRect = layout.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: 1}
	m.statusBarRect = layout.Rect{}
	bodyRect := layout.Rect{}
	if bounds.H >= 2 {
		m.statusBarRect = layout.Rect{X: bounds.X, Y: bounds.Y + bounds.H - 1, W: bounds.W, H: 1}
	}
	if bounds.H >= 3 {
		bodyRect = layout.Rect{X: bounds.X, Y: bounds.Y + 1, W: bounds.W, H: bounds.H - 2}
	}

	// 1. TopBar
	m.renderTopBar(c.Sub(m.topBarRect), m.hits, m.topBarRect)

	// 2. Body: optional resizable Sidebar + 1-cell draggable edge + Main BSP Canvas
	m.sidebarRect = layout.Rect{}
	m.sidebarEdgeRect = layout.Rect{}
	m.mainRect = bodyRect
	if bodyRect.W > 0 && bodyRect.H > 0 {
		if m.store.SidebarOpen && bodyRect.W >= 40 {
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

			m.renderSidebar(c.Sub(m.sidebarRect), m.hits, m.sidebarRect)
			m.renderSidebarEdge(c, m.hits, m.sidebarEdgeRect)
		}

		// 3. Main BSP Multi-Pane Canvas
		m.renderMainBSP(c.Sub(m.mainRect), m.hits, m.mainRect)

		// 4. Floating Popup Layer (when visible)
		m.renderFloatingPopup(c, m.hits, m.mainRect)
	}

	// 5. StatusBar
	if m.statusBarRect.H > 0 {
		m.renderStatusBar(c.Sub(m.statusBarRect), m.hits, m.statusBarRect)
	}

	// 6. Floating Toast notifications
	toastBounds := bodyRect
	if toastBounds.H < 3 {
		toastBounds = bounds
	}
	m.toasts.Render(c, m.hits, toastBounds, th, m.now())

	// 7. Active Modal Overlay (Command Palette, Help, Switcher, Prompt, Quit)
	if m.overlay != overlayNone {
		m.renderOverlay(c, m.hits)
	}

	// Mirror every recorded HitTarget into the caller's HitMap (e.g. Program / TestHarness).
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
	barSt := th.PanelStyle()
	c.Fill(rect, ' ', barSt)

	x := rect.X
	endX := rect.X + rect.W

	// Left: DODO brand badge + active workspace title/branch pill.
	brand := "DODO"
	x += kit.DrawBadge(c, x, rect.Y, endX-x, brand, kit.ToneAccent, th)
	if x < endX {
		x++
	}

	ws := m.store.ActiveWorkspace()
	if ws != nil && x < endX {
		wsLabel := ws.Title
		if wsLabel == "" {
			wsLabel = ws.Ref
		}
		if ws.Branch != "" {
			wsLabel += " · " + ws.Branch
		}
		maxWS := min(32, max(10, rect.W/4))
		w := kit.DrawBadge(c, x, rect.Y, min(maxWS, endX-x), wsLabel, kit.ToneNeutral, th)
		if hm != nil && w > 0 {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: x, Y: rect.Y, W: w, H: 1},
				Kind:   render.HitStatusPill,
				ID:     "topbar:workspace",
				ZIndex: 10,
			})
		}
		x += w + 1
	}

	// Right: Theme badge + optional mode badge + connection status badge.
	rightX := endX

	themeLabel := m.themeName
	if themeLabel == "auto" {
		themeLabel = "auto:" + m.theme.Name
	}
	themeW := kit.MeasureBadge(themeLabel)
	if rightX-themeW > x+4 {
		tx := rightX - themeW
		kit.DrawBadge(c, tx, rect.Y, themeW, themeLabel, kit.ToneNeutral, th)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: tx, Y: rect.Y, W: themeW, H: 1},
				Kind:   render.HitStatusPill,
				ID:     "topbar:theme",
				ZIndex: 10,
			})
		}
		rightX = tx - 1
	}

	connText, connTone := m.connectionBadge()
	connW := kit.MeasureBadge(connText)
	if rightX-connW > x+2 {
		cx := rightX - connW
		kit.DrawBadge(c, cx, rect.Y, connW, connText, connTone, th)
		rightX = cx - 1
	}

	if m.opts.ModeLabel != "" {
		modeW := kit.MeasureBadge(m.opts.ModeLabel)
		if rightX-modeW > x+12 {
			mx := rightX - modeW
			kit.DrawBadge(c, mx, rect.Y, modeW, m.opts.ModeLabel, kit.ToneInfo, th)
			rightX = mx - 1
		}
	}

	// Middle: Active workspace tabs via kit.TabBar (clickable HitTab!).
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
			items = append(items, kit.TabItem{
				ID:       fmt.Sprintf("tab:%d", tab.ID),
				Title:    fmt.Sprintf("%d:%s", i+1, title),
				Closable: len(ws.Tabs) > 1,
				Data:     tab.ID,
			})
		}
		m.activeTabBar.Items = items
		m.activeTabBar.ActiveIndex = activeIdx
		m.activeTabBar.ZIndex = 10
		tabRect := layout.Rect{X: x, Y: rect.Y, W: rightX - x, H: 1}
		m.activeTabBar.Render(c.Sub(tabRect), hm, tabRect, th)
	}
}

func (m *WorkbenchModel) connectionBadge() (string, kit.BadgeTone) {
	switch m.store.ConnState {
	case store.ConnConnected:
		return "● connected", kit.ToneSuccess
	case store.ConnConnecting:
		return "◐ connecting", kit.ToneWarning
	case store.ConnReconnecting:
		if m.store.ReconnectAttempt > 1 {
			return fmt.Sprintf("◐ reconnecting (%d)", m.store.ReconnectAttempt), kit.ToneWarning
		}
		return "◐ reconnecting", kit.ToneWarning
	default:
		if m.store.HasSnapshot && m.store.LastError == nil {
			return "● connected", kit.ToneSuccess
		}
		if !m.store.HasSnapshot && m.store.LastError == nil {
			return "◐ connecting", kit.ToneWarning
		}
		return "✗ offline", kit.ToneError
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
			ZIndex: 10,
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

	// Sync zoomed & focused pane IDs with ClientStore.
	m.splitView.ZoomedPaneID = 0
	if zoomUID := m.store.EffectiveZoomPaneUID(); zoomUID != "" {
		if zp := m.store.PaneByUID(zoomUID); zp != nil {
			m.splitView.ZoomedPaneID = zp.PaneID
		}
	}
	m.splitView.FocusedPaneID = 0
	if !m.isFloatingPopupFocused() {
		if fp := m.store.FocusedPane(); fp != nil {
			m.splitView.FocusedPaneID = fp.PaneID
		}
	}

	m.splitView.Render(c, hm, rect, m.theme, func(pc *render.Canvas, paneID int, paneRect layout.Rect, focused bool) {
		info := m.store.PaneByID(paneID)
		if info == nil {
			return
		}
		m.renderFramedPane(pc, hm, *info, paneRect, focused, m.splitView.ZoomedPaneID == paneID, 1)
	})
}

func (m *WorkbenchModel) renderFramedPane(
	c *render.Canvas,
	hm *render.HitMap,
	info appport.PaneInfo,
	rect layout.Rect,
	focused bool,
	zoomed bool,
	baseZ int,
) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	pm := m.ensurePane(info)
	title := info.Title
	if title == "" && pm != nil {
		title = pm.Title()
	}
	if title == "" {
		title = defaultTitleForKind(info.Kind)
	}

	var inner layout.Rect
	if rect.W >= 4 && rect.H >= 3 {
		inner = c.DrawBox(rect, render.BoxOptions{
			Border:       render.BorderRounded,
			Focused:      focused,
			BorderStyle:  th.UnfocusedBorderStyle(),
			FocusedStyle: th.FocusedBorderStyle(),
			Fill:         true,
			FillStyle:    th.BaseStyle(),
		})
		m.drawPaneHeaderOnTopBorder(c, hm, info, pm, rect, title, focused, zoomed, baseZ)
	} else {
		c.Fill(rect, ' ', th.BaseStyle())
		inner = rect
	}

	if inner.W <= 0 || inner.H <= 0 {
		return
	}
	m.paneRects[info.UID] = inner
	m.paneSizes[info.UID] = [2]int{inner.W, inner.H}

	if pm != nil {
		ctx := m.paneContextFor(info, inner.W, inner.H, focused, zoomed, false)
		pm.View(c.Sub(inner), hm, ctx)
	}
}

func (m *WorkbenchModel) drawPaneHeaderOnTopBorder(
	c *render.Canvas,
	hm *render.HitMap,
	info appport.PaneInfo,
	pm pane.Model,
	rect layout.Rect,
	title string,
	focused bool,
	zoomed bool,
	baseZ int,
) {
	th := m.theme
	y := rect.Y
	leftX := rect.X + 2
	rightX := rect.X + rect.W - 2
	if rightX <= leftX {
		return
	}

	// Right-aligned clickable close [×] and zoom [Z] icons on the top border.
	iconSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0)
	if focused {
		iconSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.Surface0).Bold(true)
	}
	if rightX-3 > leftX+4 {
		closeX := rightX - 3
		c.DrawText(closeX, y, 3, "[×]", iconSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: closeX, Y: y, W: 3, H: 1},
				Kind:   render.HitButton,
				ID:     "pane:close:" + info.UID,
				ZIndex: baseZ + 4,
			})
		}
		rightX = closeX - 1
	}
	if rightX-3 > leftX+4 {
		zoomX := rightX - 3
		zSt := iconSt
		if zoomed {
			zSt = tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0).Bold(true)
		}
		c.DrawText(zoomX, y, 3, "[Z]", zSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: zoomX, Y: y, W: 3, H: 1},
				Kind:   render.HitButton,
				ID:     "pane:zoom:" + info.UID,
				ZIndex: baseZ + 4,
			})
		}
		rightX = zoomX - 1
	}

	// Left-aligned kind badge + title + optional pane badge.
	x := leftX
	kindLbl := paneKindShortLabel(info.Kind)
	if rightX-x > render.MeasureWidth(kindLbl)+3 {
		x += kit.DrawBadge(c, x, y, rightX-x, kindLbl, paneKindTone(info.Kind), th)
		if x < rightX {
			c.SetCell(x, y, ' ', th.BaseStyle())
			x++
		}
	}
	if x < rightX {
		titleSt := th.SecondaryStyle()
		if focused {
			titleSt = th.AccentStyle()
		}
		x += c.DrawTextEllipsis(x, y, rightX-x, title, titleSt)
	}
	if pm != nil {
		if badge := strings.TrimSpace(pm.Badge()); badge != "" && x+2 < rightX {
			c.SetCell(x, y, ' ', th.BaseStyle())
			x++
			x += c.DrawTextEllipsis(x, y, rightX-x, "· "+badge, th.MutedStyle())
		}
	}
	if x < rightX {
		c.SetCell(x, y, ' ', th.BaseStyle())
	}
}

func (m *WorkbenchModel) renderFloatingPopup(c *render.Canvas, hm *render.HitMap, area layout.Rect) {
	m.floatingBoxRect = layout.Rect{}
	m.floatingRect = layout.Rect{}
	ws := m.store.ActiveWorkspace()
	if ws == nil || ws.Floating == nil || !ws.Floating.Visible || area.W < 10 || area.H < 5 {
		return
	}
	f := ws.Floating
	w := f.Width
	if w <= 0 {
		w = area.W * 80 / 100
	}
	h := f.Height
	if h <= 0 {
		h = area.H * 75 / 100
	}
	w = min(max(24, w), area.W-2)
	h = min(max(6, h), area.H-2)
	boxRect := clampRect(layout.Rect{
		X: area.X + (area.W-w)/2,
		Y: area.Y + (area.H-h)/2,
		W: w,
		H: h,
	}, area)
	m.floatingBoxRect = boxRect

	th := m.theme
	const popupZ = 50
	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   boxRect,
			Kind:   render.HitModal,
			ID:     "popup:frame",
			ZIndex: popupZ,
		})
	}

	focused := m.store.FocusedPaneUID == f.PaneUID
	borderSt := tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(th.Surface2)
	if focused {
		borderSt = tcell.StyleDefault.Foreground(th.BorderFocused).Background(th.Surface2).Bold(true)
	}
	title := f.Title
	if title == "" {
		title = "Floating Popup"
	}
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:       render.BorderRounded,
		Focused:      focused,
		BorderStyle:  borderSt,
		FocusedStyle: borderSt,
		Fill:         true,
		FillStyle:    th.ElevatedStyle(),
	})

	// Popup header: POPUP badge + title + [×] close button.
	hy := boxRect.Y
	hx := boxRect.X + 2
	hEnd := boxRect.X + boxRect.W - 2
	if hEnd-3 > hx+4 {
		cx := hEnd - 3
		c.DrawText(cx, hy, 3, "[×]", tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.Surface2).Bold(true))
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: cx, Y: hy, W: 3, H: 1},
				Kind:   render.HitButton,
				ID:     "popup:close",
				ZIndex: popupZ + 5,
			})
		}
		hEnd = cx - 1
	}
	if hEnd > hx {
		hx += kit.DrawBadge(c, hx, hy, hEnd-hx, "POPUP", kit.ToneInfo, th) + 1
	}
	if hEnd > hx {
		c.DrawTextEllipsis(hx, hy, hEnd-hx, title, tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface2).Bold(true))
	}

	if inner.W <= 0 || inner.H <= 0 {
		return
	}
	m.floatingRect = inner
	m.paneRects[f.PaneUID] = inner
	m.paneSizes[f.PaneUID] = [2]int{inner.W, inner.H}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   inner,
			Kind:   render.HitPane,
			ID:     "popup:" + f.PaneUID,
			Data:   f.PaneUID,
			ZIndex: popupZ + 1,
		})
	}

	info := appport.PaneInfo{
		WorkspaceID:    ws.ID,
		WorkspaceTitle: ws.Title,
		PaneID:         f.PaneID,
		UID:            f.PaneUID,
		Kind:           f.Kind,
		Title:          title,
		Width:          inner.W,
		Height:         inner.H,
	}
	if pm := m.ensurePane(info); pm != nil {
		ctx := m.paneContextFor(info, inner.W, inner.H, focused, false, false)
		pm.View(c.Sub(inner), hm, ctx)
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
		msg = "No panes open — press ^B % to split terminal or ^B : for Command Palette"
	}
	c.DrawTextEllipsis(cx, cy, w, msg, st)
}

func (m *WorkbenchModel) renderStatusBar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	sb := &kit.StatusBar{
		ID:           "workbench:statusbar",
		PrefixActive: m.prefixArmed,
		PrefixLabel:  "^B PREFIX",
		ZIndex:       10,
	}

	// Left segments: prefix quick hints when armed, else focused pane contextual FooterHints().
	if m.prefixArmed {
		sb.Left = append(sb.Left, kit.StatusSegment{
			Text: "% vSplit  \" hSplit  h/j/k/l Focus  z Zoom  e Sidebar  : Palette  ? Help  Esc Cancel",
			Tone: kit.ToneWarning,
		})
	} else {
		var hintsText []string
		if fp := m.store.FocusedPane(); fp != nil {
			if pm := m.ensurePane(*fp); pm != nil {
				for _, h := range pm.FooterHints() {
					if h.Key != "" && h.Label != "" {
						hintsText = append(hintsText, h.Key+" "+h.Label)
					} else if h.Label != "" {
						hintsText = append(hintsText, h.Label)
					}
				}
			}
		}
		if len(hintsText) > 0 {
			sb.Left = append(sb.Left, kit.StatusSegment{
				Text: strings.Join(hintsText, "  "),
			})
		} else {
			sb.Left = append(sb.Left, kit.StatusSegment{
				Text: "Ready",
			})
		}
	}

	// Center: latest active toast summary (if any) or zoomed indicator.
	activeToasts := m.toasts.Active(m.now())
	if len(activeToasts) > 0 {
		latest := activeToasts[len(activeToasts)-1]
		txt := latest.Message
		if latest.Title != "" && txt != "" {
			txt = latest.Title + ": " + txt
		} else if latest.Title != "" {
			txt = latest.Title
		}
		tone := kit.ToneInfo
		switch latest.Level {
		case kit.ToastSuccess:
			tone = kit.ToneSuccess
		case kit.ToastWarning:
			tone = kit.ToneWarning
		case kit.ToastError:
			tone = kit.ToneError
		}
		sb.Center = append(sb.Center, kit.StatusSegment{
			Text: txt,
			Tone: tone,
		})
	} else if m.store.EffectiveZoomPaneUID() != "" {
		sb.Center = append(sb.Center, kit.StatusSegment{
			Badge: "ZOOMED",
			Tone:  kit.ToneWarning,
		})
	}

	// Right segments: clickable Palette & Help key hints.
	sb.Right = []kit.StatusSegment{
		{
			ID:          "status:palette",
			Text:        "^B : Palette",
			Interactive: true,
		},
		{
			ID:          "status:help",
			Text:        "^B ? Help",
			Interactive: true,
		},
	}

	sb.Render(c, hm, rect, th)
}
