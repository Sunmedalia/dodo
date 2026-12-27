package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) renderFocusBorderOutline(c *render.Canvas) {
	if c == nil || m.ops.zenMode {
		return
	}
	// Preserve active resize drag guides and floating popup focus cleanly.
	if m.draggingSidebar || m.splitView.DraggingDivider != "" || m.isFloatingPopupFocused() {
		return
	}

	th := m.theme
	focusSt := th.FocusedBorderStyle()
	vGlyph := '│'
	hGlyph := '─'
	tl, tr, bl, br := '╭', '╮', '╰', '╯'
	if m.opts.ASCII {
		vGlyph, hGlyph = '|', '-'
		tl, tr, bl, br = '+', '+', '+', '+'
	}

	if m.sidebarFocused {
		if m.sidebarEdgeRect.W > 0 && m.sidebarEdgeRect.H > 0 {
			c.DrawVLine(m.sidebarEdgeRect.X, m.sidebarEdgeRect.Y, m.sidebarEdgeRect.H, vGlyph, focusSt)
		}
		return
	}

	if m.mainRect.W < 56 || m.splitView.Root == nil || m.splitView.ZoomedPaneID != 0 || len(m.splitView.Root.LeafIDs()) <= 1 {
		return
	}

	focusedID := m.splitView.FocusedPaneID
	if focusedID <= 0 {
		return
	}
	r, ok := m.splitView.LastLayout().Leaves[focusedID]
	if !ok || r.W < 2 || r.H < 2 {
		return
	}

	hasLeftLine := r.X > m.mainRect.X || m.sidebarEdgeRect.W > 0
	hasRightLine := r.X+r.W < m.mainRect.X+m.mainRect.W
	hasBottomLine := r.Y+r.H < m.mainRect.Y+m.mainRect.H

	lx := r.X
	if hasLeftLine {
		lx = r.X - 1
	}
	rx := r.X + r.W - 1
	if hasRightLine {
		rx = r.X + r.W
	}
	ty := r.Y
	by := r.Y + r.H - 1
	if hasBottomLine {
		by = r.Y + r.H
	}

	isBorderCell := func(cell render.Cell) bool {
		if !th.NoColor && !th.UseTerminalPalette {
			fg := cell.Style.GetForeground()
			if fg != th.Divider && fg != th.BorderFocused && fg != th.BorderUnfocused && fg != th.BorderSubtle {
				return false
			}
		}
		if m.opts.ASCII {
			return cell.Main == '-' || cell.Main == '|' || cell.Main == '+'
		}
		switch cell.Main {
		case '─', '│', '╭', '╮', '╰', '╯', '├', '┤', '┬', '┴', '┼':
			return true
		}
		return false
	}
	recolorBorder := func(x, y int, expected ...rune) {
		cell, ok := c.CellAt(x, y)
		if !ok || !isBorderCell(cell) {
			return
		}
		for _, want := range expected {
			if cell.Main == want {
				c.SetCell(x, y, cell.Main, focusSt.Background(cell.Style.GetBackground()))
				return
			}
		}
	}
	putCorner := func(x, y int, glyph rune) {
		cell, ok := c.CellAt(x, y)
		if !ok || !isBorderCell(cell) {
			return
		}
		c.SetCell(x, y, glyph, focusSt.Background(cell.Style.GetBackground()))
	}

	// Highlight shared vertical borders along the focused pane's height.
	vEndY := r.Y + r.H - 1
	if hasLeftLine {
		for y := ty + 1; y <= vEndY; y++ {
			recolorBorder(lx, y, vGlyph, '├', '┤', '┼', '+')
		}
	}
	if hasRightLine {
		for y := ty + 1; y <= vEndY; y++ {
			recolorBorder(rx, y, vGlyph, '├', '┤', '┼', '+')
		}
	}

	// Highlight only border cells on the shared bottom horizontal divider, preserving
	// the lower pane's embedded title and controls untouched.
	if hasBottomLine {
		for x := lx + 1; x < rx; x++ {
			recolorBorder(x, by, hGlyph, '┬', '┴', '┼', '+')
		}
	}

	putCorner(lx, ty, tl)
	putCorner(rx, ty, tr)
	if hasBottomLine {
		putCorner(lx, by, bl)
		putCorner(rx, by, br)
	}
}

func (m *WorkbenchModel) renderChromeHairlines(c *render.Canvas, bounds layout.Rect) {
	if m.topRuleY < 0 && m.botRuleY < 0 {
		return
	}
	ruleSt := m.theme.RuleStyle()
	hGlyph, tTop, tBot := '─', '┬', '┴'
	if m.opts.ASCII {
		hGlyph, tTop, tBot = '-', '+', '+'
	}
	if m.topRuleY >= 0 {
		c.DrawHLine(bounds.X, m.topRuleY, bounds.W, hGlyph, ruleSt)
		if m.sidebarEdgeRect.W > 0 {
			c.SetCell(m.sidebarEdgeRect.X, m.topRuleY, tTop, ruleSt)
		}
	}
	if m.botRuleY >= 0 {
		c.DrawHLine(bounds.X, m.botRuleY, bounds.W, hGlyph, ruleSt)
		if m.sidebarEdgeRect.W > 0 {
			c.SetCell(m.sidebarEdgeRect.X, m.botRuleY, tBot, ruleSt)
		}
	}
	for _, div := range m.splitView.LastLayout().Dividers {
		if div.Axis != layout.SplitHorizontal {
			continue
		}
		if m.topRuleY >= 0 && div.Rect.Y == m.mainRect.Y {
			c.SetCell(div.Rect.X, m.topRuleY, tTop, ruleSt)
		}
		if m.botRuleY >= 0 && div.Rect.Y+div.Rect.H == m.mainRect.Y+m.mainRect.H {
			c.SetCell(div.Rect.X, m.botRuleY, tBot, ruleSt)
		}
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
	bg := th.PopupBG()
	const popupZ = 80
	if hm != nil {
		// Full-screen backdrop prevents clicks/wheels outside popup from bleeding through.
		hm.Add(render.HitTarget{
			Rect:   c.Bounds(),
			Kind:   render.HitBackdrop,
			ID:     "popup:backdrop",
			ZIndex: popupZ - 1,
		})
		hm.Add(render.HitTarget{
			Rect:   boxRect,
			Kind:   render.HitModal,
			ID:     "popup:frame",
			ZIndex: popupZ,
		})
	}

	focused := m.store.FocusedPaneUID == f.PaneUID
	borderFG := th.BorderUnfocused
	if focused {
		borderFG = th.BorderFocused
	}
	borderSt := tcell.StyleDefault.Foreground(borderFG).Background(bg)
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	title := f.Title
	if title == "" {
		title = "Floating Popup"
	}
	borderStyle := render.BorderRounded
	if m.opts.ASCII {
		borderStyle = render.BorderASCII
	}
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:       borderStyle,
		Focused:      focused,
		BorderStyle:  borderSt,
		FocusedStyle: borderSt,
		Fill:         true,
		FillStyle:    fillSt,
	})

	hy := boxRect.Y
	hx := boxRect.X + 2
	hEnd := boxRect.X + boxRect.W - 2
	if hEnd-3 > hx+4 {
		cx := hEnd - 3
		kit.DrawButton(c, hm, cx, hy, 3, kit.ButtonSpec{
			ID:      "popup:close",
			Label:   m.asciiGlyph("×", "x"),
			Tone:    kit.ToneError,
			Hovered: m.hoverHitID == "popup:close",
			ZIndex:  popupZ + 5,
		}, th)
		hEnd = cx - 1
	}
	if hEnd > hx {
		hx += kit.DrawStatusChip(c, hx, hy, hEnd-hx, m.asciiGlyph("❏ POPUP ·", "[POPUP]"), title, kit.ToneInfo, th)
	}
	if boxRect.H >= 4 && boxRect.W >= 24 {
		popupExited := false
		if pm := m.panes[f.PaneUID]; pm != nil && strings.Contains(strings.ToUpper(pm.Badge()), "EXITED") {
			popupExited = true
		}
		hint := fmt.Sprintf(" %s / Alt+Space hide ", m.shortcut("toggle_popup", "^B u"))
		if popupExited {
			hint = " Esc / Enter / ^D close "
		}
		hintW := render.MeasureWidth(hint)
		if boxRect.W > hintW+4 {
			c.DrawText(boxRect.X+boxRect.W-hintW-2, boxRect.Y+boxRect.H-1, hintW, hint, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		}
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
		ctx := m.paneContextFor(info, inner.W, inner.H, focused, false, nil)
		ctx.MultiPane = false
		pm.View(c.Sub(inner), hm, ctx)
	}
}

func (m *WorkbenchModel) hasTransientStatusBarContent() bool {
	if m.prefixArmed || m.termLocked || m.paneReturnLabel() != "" || m.themeState.configErr != "" {
		return true
	}
	if tab := m.store.ActiveTab(); tab != nil && tab.SyncInput {
		return true
	}
	return len(m.toasts.Active(m.now())) > 0
}

func (m *WorkbenchModel) renderStatusBar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	m.renderStatusBarWithOptions(c, hm, rect, true, 10)
}

func (m *WorkbenchModel) renderTransientStatusBar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	const transientZ = 40
	if hm != nil {
		// Shield underlying bottom-row pane controls while the transient bar is shown.
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitStatusPill,
			ID:     "status:bar_bg",
			ZIndex: transientZ - 1,
		})
	}
	m.renderStatusBarWithOptions(c, hm, rect, false, transientZ)
}

func (m *WorkbenchModel) renderStatusBarWithOptions(c *render.Canvas, hm *render.HitMap, rect layout.Rect, includeChrome bool, zIndex int) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	prefixLbl := "^B PREFIX"
	if m.keys != nil {
		if pl := m.keys.pendingLabel(); pl != "" {
			prefixLbl = pl
		}
	}
	sb := &kit.StatusBar{
		ID:           "workbench:statusbar",
		PrefixActive: m.prefixArmed,
		PrefixLabel:  prefixLbl,
		HoverID:      m.hoverHitID,
		MinGap:       2,
		ZIndex:       zIndex,
	}

	if m.prefixArmed {
		sb.Left = append(sb.Left, kit.StatusSegment{
			KeyHints: m.dynamicPrefixHints(),
		})
	} else {
		if includeChrome {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:menu",
				Text:        "Menu " + m.asciiGlyph("▴", "^"),
				Interactive: true,
			})
		}

		if m.termLocked {
			lockLbl := "LOCKED"
			if m.keys != nil && m.keys.lockChord != "" {
				lockLbl = "LOCKED · " + m.keys.lockChord
			}
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:lock",
				Badge:       lockLbl,
				Tone:        kit.ToneWarning,
				Interactive: true,
			})
		}

		if includeChrome && m.store.EffectiveZoomPaneUID() != "" {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:unzoom",
				Text:        m.asciiGlyph("❐", "R") + " Zoomed",
				Tone:        kit.ToneWarning,
				Interactive: true,
			})
		}

		if tab := m.store.ActiveTab(); tab != nil && tab.SyncInput {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:sync_input",
				Text:        m.asciiGlyph("⇄ SYNC", "SYNC"),
				Tone:        kit.ToneWarning,
				Interactive: true,
			})
		}

		if retLbl := m.paneReturnLabel(); retLbl != "" {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:return",
				Text:        retLbl,
				Tone:        kit.ToneAccent,
				Interactive: true,
			})
		}

		if m.themeState.configErr != "" {
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:config_err",
				Text:        m.asciiGlyph("⚠ Config error", "! Config error"),
				Tone:        kit.ToneError,
				Interactive: true,
			})
		}

		if includeChrome {
			_, _, _, reviews := m.globalLiveCounts()
			if reviews > 0 {
				sb.Left = append(sb.Left, kit.StatusSegment{
					ID:          "status:reviews",
					Text:        fmt.Sprintf("%s%d", m.asciiGlyph("Δ", "D"), reviews),
					Tone:        kit.ToneNeutral,
					Interactive: true,
				})
			}
		}

		activeToasts := m.toasts.Active(m.now())
		if len(activeToasts) > 0 {
			latest := activeToasts[len(activeToasts)-1]
			txt := latest.Message
			if latest.Title != "" && txt != "" {
				txt = latest.Title + ": " + txt
			} else if latest.Title != "" {
				txt = latest.Title
			}
			icon := m.asciiGlyph("·", "*")
			tone := kit.ToneNeutral
			switch latest.Level {
			case kit.ToastSuccess:
				icon = m.asciiGlyph("✓", "+")
			case kit.ToastWarning:
				icon = m.asciiGlyph("⚠", "!")
				tone = kit.ToneWarning
			case kit.ToastError:
				icon = m.asciiGlyph("✗", "x")
				tone = kit.ToneError
			}
			sb.Left = append(sb.Left, kit.StatusSegment{
				ID:          "status:toast",
				Text:        icon + " " + txt,
				Tone:        tone,
				Interactive: true,
			})
		}
	}

	if includeChrome {
		if ws := m.store.ActiveWorkspace(); ws != nil && ws.Branch != "" {
			branchText := m.asciiGlyph("⎇ ", "git:") + ws.Branch
			if m.ops.gitStatusWSID == ws.ID && (m.ops.gitAhead > 0 || m.ops.gitBehind > 0) {
				if m.ops.gitAhead > 0 {
					branchText += fmt.Sprintf(" %s%d", m.asciiGlyph("↑", "+"), m.ops.gitAhead)
				}
				if m.ops.gitBehind > 0 {
					branchText += fmt.Sprintf(" %s%d", m.asciiGlyph("↓", "-"), m.ops.gitBehind)
				}
			}
			branchText += m.asciiGlyph(" ▴", " ^")
			sb.Right = append(sb.Right, kit.StatusSegment{
				ID:          "status:branch",
				Text:        branchText,
				Tone:        kit.ToneNeutral,
				Interactive: true,
			})
		}
	}

	sb.Render(c, hm, rect, th)
}

func (m *WorkbenchModel) workspaceLiveCounts(ws *appport.WorkspaceInfo) (perms, running, reviews int) {
	if ws != nil {
		reviews = ws.PendingReviews
	}
	for _, p := range m.store.Snapshot.Panes {
		if ws != nil && p.WorkspaceID != ws.ID {
			continue
		}
		perms += paneApprovalCount(p)
		if isPaneRunning(p) {
			running++
		}
	}
	return perms, running, reviews
}

func (m *WorkbenchModel) themeIconGlyph() string {
	if m.opts.ASCII {
		switch m.themeName {
		case "light":
			return "L"
		case "dark":
			return "D"
		case "high-contrast":
			return "H"
		default:
			return "A"
		}
	}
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

func (m *WorkbenchModel) asciiGlyph(unicodeGlyph, asciiFallback string) string {
	if m.opts.ASCII {
		return asciiFallback
	}
	return unicodeGlyph
}

func (m *WorkbenchModel) shouldShowReconnectBanner() bool {
	if m == nil || m.opts.ModeLabel == "v2/standalone" || m.opts.Client.Events == nil {
		return false
	}
	switch m.store.ConnState {
	case store.ConnReconnecting:
		return true
	case store.ConnDisconnected:
		return m.store.HasSnapshot || m.store.LastError != nil
	default:
		return false
	}
}

func (m *WorkbenchModel) renderReconnectBanner(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	tone := kit.ToneWarning
	msg := fmt.Sprintf("%s Daemon connection interrupted — reconnecting (attempt %d)…  Press Ctrl+R or click to retry",
		m.asciiGlyph("⚠", "!"), max(1, m.store.ReconnectAttempt))
	if m.store.ConnState == store.ConnDisconnected {
		tone = kit.ToneError
		msg = fmt.Sprintf("%s Disconnected from daemon — Press Ctrl+R or click to reconnect",
			m.asciiGlyph("✗", "x"))
		if m.store.LastError != nil {
			msg += " (" + m.store.LastError.Error() + ")"
		}
	}
	fg := kit.ToneColor(tone, th)
	st := tcell.StyleDefault.Foreground(fg).Background(th.Surface1).Bold(true)
	c.Fill(rect, ' ', st)
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), msg, st)
	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitButton,
			ID:     "banner:reconnect",
			ZIndex: 15,
		})
	}
}

func (m *WorkbenchModel) connectionStatus() (icon, label string, tone kit.BadgeTone) {
	switch m.store.ConnState {
	case store.ConnConnected:
		return "", "", kit.ToneSuccess
	case store.ConnConnecting:
		return m.asciiGlyph("◐", "~"), "connecting", kit.ToneWarning
	case store.ConnReconnecting:
		if m.store.ReconnectAttempt > 1 {
			return m.asciiGlyph("◐", "~"), fmt.Sprintf("reconnecting (%d)", m.store.ReconnectAttempt), kit.ToneWarning
		}
		return m.asciiGlyph("◐", "~"), "reconnecting", kit.ToneWarning
	default:
		if m.store.HasSnapshot && m.store.LastError == nil {
			return "", "", kit.ToneSuccess
		}
		if !m.store.HasSnapshot && m.store.LastError == nil {
			return m.asciiGlyph("◐", "~"), "connecting", kit.ToneWarning
		}
		return m.asciiGlyph("✗", "x"), "offline", kit.ToneError
	}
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

func (m *WorkbenchModel) paneGlyph(kind string) string {
	if m.opts.ASCII {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "agent":
			return "*"
		case "terminal":
			return ">"
		case "files":
			return "F"
		case "diff", "review":
			return "D"
		case "inbox":
			return "@"
		case "group":
			return "#"
		case "config", "settings":
			return "S"
		default:
			return "-"
		}
	}
	return paneKindGlyph(kind)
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
	case "inbox":
		return "✉"
	case "group":
		return "#"
	case "config", "settings":
		return "⚙"
	default:
		return "▪"
	}
}
