package terminal

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// View implements pane.Model, painting the optional multi-tab sub-bar, 60fps
// styled terminal cells, live cursor + IME anchor, exited banner, and Copy Mode
// or Quick Hints overlays.
func (m *Model) View(canvas *render.Canvas, hits *render.HitMap, ctx pane.Context) {
	if canvas == nil {
		return
	}
	bounds := canvas.Bounds()
	if bounds.W <= 0 || bounds.H <= 0 {
		m.bodyRect = layout.Rect{}
		m.clickTargets = m.clickTargets[:0]
		return
	}

	th := ctx.Theme
	if th.Name == "" && th.Fingerprint == 0 {
		th = theme.DarkTheme()
	}
	m.buf.lastTheme = th
	m.paneW = bounds.W
	m.paneH = bounds.H
	m.clickTargets = m.clickTargets[:0]

	baseFG, baseBG := resolveThemeBaseColors(th)
	baseStyle := tcell.StyleDefault.Foreground(baseFG).Background(baseBG)
	canvas.Fill(bounds, ' ', baseStyle)

	y := bounds.Y
	h := bounds.H

	if m.hasSubTabBar(h) {
		tabBarRect := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}
		m.renderSubTabBar(canvas, hits, tabBarRect, ctx, th)
		y++
		h--
	}

	showOverlayBar := m.mode != modeLive && h >= 3
	if showOverlayBar {
		h--
	}

	bodyRect := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: h}
	m.bodyRect = bodyRect

	m.renderCells(canvas, bodyRect, th, baseFG, baseBG)

	if m.mode == modeHint {
		m.renderHintTags(canvas, bodyRect, th)
	}

	if showOverlayBar {
		barRect := layout.Rect{X: bounds.X, Y: y + h, W: bounds.W, H: 1}
		m.renderOverlayBar(canvas, barRect, ctx, th)
	}

	if m.exited && m.mode == modeLive {
		m.renderExitedBanner(canvas, hits, bodyRect, ctx, th)
		return
	}

	if m.mode == modeLive && m.scrollOffset > 0 && bodyRect.W >= 16 && bodyRect.H >= 2 {
		m.renderScrollBottomPill(canvas, hits, bodyRect, ctx, th)
	} else if m.mode == modeLive && !ctx.MultiPane && m.externalAgent != "" && bodyRect.W >= 20 && bodyRect.H >= 2 {
		m.renderExternalAgentPill(canvas, bodyRect, th)
	}

	if m.mode == modeLive && m.scrollOffset == 0 {
		m.renderLiveCursor(canvas, bodyRect, ctx, th, baseFG, baseBG)
	}
}

// StatusIndicator implements pane.StatusIndicatorProvider for external CLI
// agents hosted inside a terminal pane (Claude Code, Codex, Gemini CLI, Pi).
// Plain shells return an empty indicator to preserve calm chrome at rest.
func (m *Model) StatusIndicator() pane.StatusIndicator {
	if m == nil {
		return pane.StatusIndicator{}
	}
	if strings.TrimSpace(m.externalAgent) == "" {
		if m.hasNotify && len(m.tabs) <= 1 {
			return pane.StatusIndicator{Glyph: "●", Label: "notify", Tone: "warning"}
		}
		return pane.StatusIndicator{}
	}
	if m.pendingPerms > 0 {
		return pane.StatusIndicator{
			Glyph: "●",
			Label: fmt.Sprintf("perm(%d)", m.pendingPerms),
			Tone:  "warning",
		}
	}
	st := strings.ToLower(strings.TrimSpace(m.externalState))
	switch st {
	case "waiting", "permission", "approval":
		return pane.StatusIndicator{Glyph: "●", Label: "waiting", Tone: "warning"}
	case "busy", "working", "thinking", "streaming", "running":
		lbl := st
		if strings.TrimSpace(m.externalTool) != "" {
			lbl = strings.TrimSpace(m.externalTool)
		}
		return pane.StatusIndicator{Glyph: "●", Label: lbl, Tone: "info"}
	case "error", "failed":
		return pane.StatusIndicator{Glyph: "●", Label: "error", Tone: "error"}
	default:
		return pane.StatusIndicator{Glyph: "●", Tone: "success"}
	}
}

func (m *Model) renderExternalAgentPill(canvas *render.Canvas, body layout.Rect, th theme.Theme) {
	ind := m.StatusIndicator()
	if ind.Label == "" {
		return
	}
	tone := kit.ToneInfo
	switch ind.Tone {
	case "warning":
		tone = kit.ToneWarning
	case "error":
		tone = kit.ToneError
	case "success":
		tone = kit.ToneSuccess
	}
	label := fmt.Sprintf("%s · %s", m.externalAgent, ind.Label)
	chipW := render.MeasureWidth(ind.Glyph+" "+label) + 2
	if chipW > body.W-2 {
		return
	}
	px := body.X + body.W - chipW - 1
	py := body.Y + body.H - 1
	kit.DrawStatusChip(canvas, px, py, chipW, ind.Glyph, label, tone, th)
}

func (m *Model) renderScrollBottomPill(canvas *render.Canvas, hits *render.HitMap, body layout.Rect, ctx pane.Context, th theme.Theme) {
	label := fmt.Sprintf("↓ Bottom (-%d)", m.scrollOffset)
	pillW := kit.MeasureButton(label)
	if pillW > body.W-2 {
		label = "↓ Bottom"
		pillW = kit.MeasureButton(label)
	}
	if pillW > body.W {
		return
	}
	px := body.X + body.W - pillW - 1
	if px < body.X {
		px = body.X
	}
	py := body.Y + body.H - 1
	pillRect := layout.Rect{X: px, Y: py, W: pillW, H: 1}
	hovered := ctx.HasHover && pillRect.Contains(ctx.HoverX, ctx.HoverY)
	drawn := kit.DrawButton(canvas, hits, px, py, body.X+body.W-px, kit.ButtonSpec{
		ID:      fmt.Sprintf("%s:scroll_bottom", m.paneUID),
		Label:   label,
		Tone:    kit.ToneAccent,
		Hovered: hovered,
		Active:  !hovered,
		ZIndex:  20,
	}, th)
	if drawn > 0 {
		m.clickTargets = append(m.clickTargets, clickTarget{
			rect:  layout.Rect{X: px, Y: py, W: drawn, H: 1},
			kind:  clickJumpBottom,
			index: -1,
		})
	}
}

func (m *Model) renderSubTabBar(canvas *render.Canvas, hits *render.HitMap, rect layout.Rect, ctx pane.Context, th theme.Theme) {
	barSt := th.PanelStyle()
	canvas.Fill(rect, ' ', barSt)

	const plusW = 3
	rightLimit := rect.X + rect.W
	showPlus := rect.W >= plusW+4
	if showPlus {
		rightLimit -= plusW
	}

	x := rect.X
	for i, tab := range m.tabs {
		if x >= rightLimit {
			break
		}
		active := i == m.activeTabIdx
		tabSt := barSt.Foreground(th.TextSecondary)
		if active {
			tabSt = th.SelectionStyle()
		} else if tab.Exited {
			tabSt = barSt.Foreground(th.TextMuted)
		}

		title := strings.TrimSpace(tab.Title)
		if title == "" {
			title = "shell"
		}
		prefix := fmt.Sprintf("%d:", i+1)
		if tab.UnreadAlert && !active && !m.ackedAlerts[tab.ID] {
			prefix = "● " + prefix
		}

		startX := x
		estRect := layout.Rect{X: startX, Y: rect.Y, W: min(rightLimit-startX, render.MeasureWidth(prefix+title)+3), H: 1}
		if !active && ctx.HasHover && estRect.Contains(ctx.HoverX, ctx.HoverY) {
			tabSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
		}
		if active {
			canvas.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent))
		} else {
			canvas.SetCell(x, rect.Y, ' ', tabSt)
		}
		x++
		if x >= rightLimit {
			break
		}

		rem := rightLimit - x
		label := prefix + title
		showClose := len(m.tabs) > 1 && (tab.Exited || active) && rem >= 4
		avail := max(1, rem-1)
		if showClose {
			avail = max(1, rem-3)
		}
		x += canvas.DrawTextEllipsis(x, rect.Y, avail, label, tabSt)
		var closeRect layout.Rect
		if showClose && x+1 < rightLimit {
			canvas.SetCell(x, rect.Y, ' ', tabSt)
			x++
			closeRect = layout.Rect{X: x, Y: rect.Y, W: 1, H: 1}
			closeSt := tabSt.Foreground(th.TextMuted)
			if ctx.HasHover && closeRect.Contains(ctx.HoverX, ctx.HoverY) {
				closeSt = tabSt.Foreground(th.Error).Bold(true)
			}
			canvas.SetCell(x, rect.Y, '×', closeSt)
			x++
		}
		if x < rightLimit {
			canvas.SetCell(x, rect.Y, ' ', tabSt)
			x++
		}

		tabW := x - startX
		if tabW > 0 {
			tabRect := layout.Rect{X: startX, Y: rect.Y, W: tabW, H: 1}
			m.clickTargets = append(m.clickTargets, clickTarget{
				rect:  tabRect,
				kind:  clickTabSelect,
				index: i,
			})
			if hits != nil {
				hits.Add(render.HitTarget{
					Rect:   tabRect,
					Kind:   render.HitTermTab,
					ID:     fmt.Sprintf("%s:tab:%d", m.paneUID, i),
					Index:  i,
					Data:   tab.ID,
					ZIndex: 1,
				})
			}
		}
		if closeRect.W > 0 {
			m.clickTargets = append(m.clickTargets, clickTarget{
				rect:  closeRect,
				kind:  clickTabClose,
				index: i,
			})
			if hits != nil {
				hits.Add(render.HitTarget{
					Rect:   closeRect,
					Kind:   render.HitButton,
					ID:     fmt.Sprintf("%s:tab:close:%d", m.paneUID, i),
					Index:  i,
					Data:   tab.ID,
					ZIndex: 2,
				})
			}
		}

		if i < len(m.tabs)-1 && x < rightLimit {
			canvas.SetCell(x, rect.Y, '│', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface1))
			x++
		}
	}

	if showPlus {
		plusX := rect.X + rect.W - plusW
		plusRect := layout.Rect{X: plusX, Y: rect.Y, W: plusW, H: 1}
		hovered := ctx.HasHover && plusRect.Contains(ctx.HoverX, ctx.HoverY)
		kit.DrawButton(canvas, hits, plusX, rect.Y, plusW, kit.ButtonSpec{
			ID:      fmt.Sprintf("%s:tab:new", m.paneUID),
			Label:   "+",
			Tone:    kit.ToneAccent,
			Hovered: hovered,
			ZIndex:  2,
		}, th)
		m.clickTargets = append(m.clickTargets, clickTarget{
			rect:  plusRect,
			kind:  clickTabNew,
			index: -1,
		})
	}
}

func (m *Model) renderCells(canvas *render.Canvas, body layout.Rect, th theme.Theme, baseFG, baseBG tcell.Color) {
	if body.W <= 0 || body.H <= 0 {
		return
	}
	topAbs := m.topAbsRow(body.H)
	selStyle := th.SelectionStyle()
	activeMatchStyle := th.BadgeStyle(th.Accent)
	copyCursorStyle := th.BadgeStyle(th.Warning)

	for dy := 0; dy < body.H; dy++ {
		absRow := topAbs + dy
		row := m.buf.rowAt(absRow)
		if row == nil {
			continue
		}
		rowW := max(body.W, m.buf.width)
		cells := row.ensureTheme(rowW, th)
		if len(cells) == 0 {
			continue
		}

		matchLo, matchHi := 0, 0
		if (m.mode == modeCopy || m.mode == modeSearch) && len(m.searchMatches) > 0 {
			matchLo = sort.Search(len(m.searchMatches), func(i int) bool {
				return m.searchMatches[i].absRow >= absRow
			})
			matchHi = matchLo
			for matchHi < len(m.searchMatches) && m.searchMatches[matchHi].absRow == absRow {
				matchHi++
			}
		}

		sy := body.Y + dy
		maxCols := min(body.W, len(cells))
		for col := 0; col < maxCols; col++ {
			c := cells[col]
			if c.width == 0 {
				continue
			}
			// Guard against wide CJK/emoji cells spilling past body right edge.
			if c.width == 2 && col+1 >= maxCols {
				canvas.SetCell(body.X+col, sy, ' ', c.style)
				continue
			}

			st := c.style
			if m.isCellInSelection(absRow, col) || (c.width == 2 && m.isCellInSelection(absRow, col+1)) {
				st = selStyle
			} else if matchLo < matchHi {
				for mi := matchLo; mi < matchHi; mi++ {
					sm := m.searchMatches[mi]
					if col >= sm.startCol && col < sm.endCol {
						if mi == m.searchMatchIdx {
							st = activeMatchStyle
						} else {
							st = selStyle
						}
						break
					}
				}
			}

			if m.mode == modeCopy && absRow == m.copyRow &&
				(col == m.copyCol || (c.width == 2 && col+1 == m.copyCol)) {
				st = copyCursorStyle
			}

			if len(c.comb) == 0 {
				canvas.SetCell(body.X+col, sy, c.mainc, st)
			} else {
				var sb strings.Builder
				sb.WriteRune(c.mainc)
				for _, r := range c.comb {
					sb.WriteRune(r)
				}
				canvas.DrawText(body.X+col, sy, maxCols-col, sb.String(), st)
			}
		}
	}
}

func (m *Model) renderLiveCursor(canvas *render.Canvas, body layout.Rect, ctx pane.Context, th theme.Theme, baseFG, baseBG tcell.Color) {
	if !ctx.Focused || body.W <= 0 || body.H <= 0 {
		return
	}
	if m.cursorX < 0 || m.cursorX >= body.W || m.cursorY < 0 || m.cursorY >= body.H {
		return
	}

	cx := body.X + m.cursorX
	cy := body.Y + m.cursorY

	if m.modes.CursorHidden {
		// Even when an inner TUI (Claude Code, Gemini CLI, Pi) hides the cursor
		// via DECTCEM ?25l, report a hidden IME anchor so CJK/IME composition
		// tracks the logical cursor instead of the bottom-right corner.
		canvas.SetHiddenIMEAnchor(cx, cy)
		return
	}

	// Read underlying cell at cursor so we preserve its glyph and attributes.
	ch := ' '
	var comb []rune
	st := tcell.StyleDefault.Foreground(baseFG).Background(baseBG)
	row := m.buf.rowAt(m.buf.sbLen + m.cursorY)
	if row != nil {
		cells := row.ensureTheme(max(body.W, m.buf.width), th)
		col := m.cursorX
		if col < len(cells) {
			if cells[col].width == 0 && col > 0 {
				col--
				cx = body.X + col
			}
			ch = cells[col].mainc
			if ch == 0 {
				ch = ' '
			}
			comb = cells[col].comb
			st = cells[col].style
		}
	}

	canvas.SetIMEAnchor(cx, cy)
	canvas.SetCursorShape(m.modes.CursorShape)
	canvas.SetCursorBlink(m.modes.CursorBlink)

	switch m.modes.CursorShape {
	case 1: // Underline cursor
		st = st.Underline(tcell.UnderlineStyleSolid)
	case 2: // Bar cursor
		if ch == ' ' && len(comb) == 0 {
			ch = '▏'
			st = st.Foreground(th.Accent).Bold(true)
		} else {
			st = st.Foreground(th.Accent).Bold(true).Underline(tcell.UnderlineStyleSolid)
		}
	default: // 0: Block cursor (honoring OSC 12 CursorColor with luminance guard)
		appliedOSC12 := false
		if m.modes.CursorColor != 0 && !th.NoColor {
			refBG := baseBG
			if !refBG.IsRGB() && th.ReferenceBG.IsRGB() {
				refBG = th.ReferenceBG
			}
			curCol := theme.DecodeTermColorWithTheme(m.modes.CursorColor, baseFG, th)
			if curCol.IsRGB() && refBG.IsRGB() && theme.ColorLuminanceDiff(curCol, refBG) >= 40 {
				fgCol := baseBG
				if !fgCol.IsRGB() {
					fgCol = th.EffectiveBG()
				}
				if theme.ColorLuminanceDiff(curCol, fgCol) < 40 {
					fgCol = baseFG
				}
				st = st.Foreground(fgCol).Background(curCol)
				appliedOSC12 = true
			}
		}
		if !appliedOSC12 {
			st = theme.BlockCursorStyle(st, th)
		}
	}

	if len(comb) == 0 {
		canvas.SetCell(cx, cy, ch, st)
	} else {
		var sb strings.Builder
		sb.WriteRune(ch)
		for _, r := range comb {
			sb.WriteRune(r)
		}
		canvas.DrawText(cx, cy, body.X+body.W-cx, sb.String(), st)
	}
}

func (m *Model) renderHintTags(canvas *render.Canvas, body layout.Rect, th theme.Theme) {
	if body.W <= 0 || body.H <= 0 || len(m.hints) == 0 {
		return
	}
	topAbs := m.topAbsRow(body.H)
	urlBadge := th.BadgeStyle(th.Warning)
	fileBadge := th.BadgeStyle(th.Accent)

	for _, h := range m.hints {
		if h.label == "" {
			continue
		}
		if m.hintInput != "" && !strings.HasPrefix(h.label, m.hintInput) {
			continue
		}
		dy := h.absRow - topAbs
		if dy < 0 || dy >= body.H {
			continue
		}
		tag := strings.ToUpper(h.label)
		if len(tag) > body.W {
			continue
		}
		col := clampInt(h.startCol, 0, max(0, body.W-len(tag)))
		st := urlBadge
		if h.kind == hintKindFile {
			st = fileBadge
		}
		canvas.DrawText(body.X+col, body.Y+dy, len(tag), tag, st)
	}
}

func (m *Model) renderOverlayBar(canvas *render.Canvas, rect layout.Rect, ctx pane.Context, th theme.Theme) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	barSt := th.PanelStyle()
	canvas.Fill(rect, ' ', barSt)

	x := rect.X
	endX := rect.X + rect.W
	switch m.mode {
	case modeSearch:
		x += kit.DrawBadge(canvas, x, rect.Y, endX-x, "COPY", kit.ToneWarning, th) + 1
		prefix := "/"
		if m.searchBackward {
			prefix = "?"
		}
		prompt := prefix + m.searchQuery
		promptW := canvas.DrawTextEllipsis(x, rect.Y, max(0, endX-x), prompt, barSt.Foreground(th.TextPrimary).Bold(true))
		if ctx.Focused && x+promptW < endX {
			canvas.SetIMEAnchor(x+promptW, rect.Y)
		}
		x += promptW
		if x < endX {
			stat := ""
			if len(m.searchMatches) > 0 {
				stat = fmt.Sprintf("  (%d/%d)", m.searchMatchIdx+1, len(m.searchMatches))
			} else if m.searchQuery != "" {
				stat = "  (no match)"
			}
			if stat != "" {
				canvas.DrawTextEllipsis(x, rect.Y, endX-x, stat, barSt.Foreground(th.TextMuted))
			}
		}

	case modeHint:
		x += kit.DrawBadge(canvas, x, rect.Y, endX-x, "HINTS", kit.ToneWarning, th) + 1
		info := fmt.Sprintf("[%s] press tag to open · Shift+tag send/copy · Esc cancel", strings.ToUpper(m.hintInput))
		if x < endX {
			canvas.DrawTextEllipsis(x, rect.Y, endX-x, info, barSt.Foreground(th.TextSecondary))
		}

	default: // modeCopy
		badge := "COPY"
		tone := kit.ToneWarning
		switch m.copySel {
		case selChar:
			badge = "COPY VISUAL"
			tone = kit.ToneAccent
		case selLine:
			badge = "COPY V-LINE"
			tone = kit.ToneAccent
		case selBlock:
			badge = "COPY V-BLOCK"
			tone = kit.ToneAccent
		}
		x += kit.DrawBadge(canvas, x, rect.Y, endX-x, badge, tone, th) + 1
		totalRows := m.buf.totalRowCount(m.bodyRect.H)
		info := fmt.Sprintf("%d/%d · hjkl/wb move · v/V select · y yank · / search · q exit", m.copyRow+1, totalRows)
		if x < endX {
			canvas.DrawTextEllipsis(x, rect.Y, endX-x, info, barSt.Foreground(th.TextMuted))
		}
	}
}

func (m *Model) renderExitedBanner(canvas *render.Canvas, hits *render.HitMap, body layout.Rect, ctx pane.Context, th theme.Theme) {
	if body.W <= 0 || body.H <= 0 {
		return
	}
	bannerY := body.Y + body.H - 1
	bannerRect := layout.Rect{X: body.X, Y: bannerY, W: body.W, H: 1}
	bg := th.PopupBG()
	barSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	canvas.Fill(bannerRect, ' ', barSt)

	btnLabel := "[Enter / r] Restart"
	btnW := kit.MeasureButton(btnLabel)
	hideLabel := "Hide"
	hideW := kit.MeasureButton(hideLabel)

	statusTone := kit.ToneWarning
	statusText := fmt.Sprintf("Process exited (code %d)", m.exitCode)
	if m.exitErr != "" {
		statusTone = kit.ToneError
		statusText = "Terminal error: " + m.exitErr
	} else if m.exitCode == 0 {
		statusTone = kit.ToneNeutral
	}

	if body.W >= btnW+4 {
		btnX := body.X + body.W - btnW - 1
		if btnX < body.X {
			btnX = body.X
		}
		availRight := btnX
		if ctx.HostAction != nil && btnX-hideW-2 > body.X+12 {
			hideX := btnX - hideW - 1
			hideRect := layout.Rect{X: hideX, Y: bannerY, W: hideW, H: 1}
			hHovered := ctx.HasHover && hideRect.Contains(ctx.HoverX, ctx.HoverY)
			drawnH := kit.DrawButton(canvas, hits, hideX, bannerY, btnX-hideX, kit.ButtonSpec{
				ID:      fmt.Sprintf("%s:hide", m.paneUID),
				Label:   hideLabel,
				Tone:    kit.ToneNeutral,
				Hovered: hHovered,
				ZIndex:  3,
			}, th)
			if drawnH > 0 {
				m.clickTargets = append(m.clickTargets, clickTarget{
					rect:  layout.Rect{X: hideX, Y: bannerY, W: drawnH, H: 1},
					kind:  clickHidePane,
					index: -1,
				})
				availRight = hideX
			}
		}
		availStatus := availRight - (body.X + 1) - 1
		if availStatus > 0 {
			kit.DrawStatusChip(canvas, body.X+1, bannerY, availStatus, "●", statusText, statusTone, th)
		}
		btnRect := layout.Rect{X: btnX, Y: bannerY, W: min(btnW, body.X+body.W-btnX), H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		drawnW := kit.DrawButton(canvas, hits, btnX, bannerY, body.X+body.W-btnX, kit.ButtonSpec{
			ID:      fmt.Sprintf("%s:restart", m.paneUID),
			Label:   btnLabel,
			Tone:    kit.ToneAccent,
			Hovered: hovered,
			Primary: true,
			ZIndex:  3,
		}, th)
		if drawnW > 0 {
			m.clickTargets = append(m.clickTargets, clickTarget{
				rect:  layout.Rect{X: btnX, Y: bannerY, W: drawnW, H: 1},
				kind:  clickRestart,
				index: -1,
			})
		}
	} else {
		drawnW := kit.DrawButton(canvas, hits, body.X, bannerY, body.W, kit.ButtonSpec{
			ID:      fmt.Sprintf("%s:restart", m.paneUID),
			Label:   btnLabel,
			Tone:    kit.ToneAccent,
			Primary: true,
			ZIndex:  3,
		}, th)
		if drawnW > 0 {
			m.clickTargets = append(m.clickTargets, clickTarget{
				rect:  layout.Rect{X: body.X, Y: bannerY, W: drawnW, H: 1},
				kind:  clickRestart,
				index: -1,
			})
		}
	}
}
