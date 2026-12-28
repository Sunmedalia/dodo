package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"

	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) renderSidebarSectionHeader(c *render.Canvas, hm *render.HitMap, secIdx int, mode sidebarModeKind, itemCount int, rect layout.Rect) {
	th := m.theme
	toggleID := fmt.Sprintf("sidebar:section:toggle:%d", secIdx)
	newID := fmt.Sprintf("sidebar:section:new:%d", secIdx)
	focusedSec := m.sidebarFocused && m.sidebarMode == mode
	hovered := m.hoverHitID == toggleID

	bg := th.Surface0
	if hovered {
		bg = th.Surface2
	}

	x := rect.X
	endX := rect.X + rect.W

	// Right-aligned symmetric 3-cell "+" action button (" + ") flush to the right edge.
	plusW := paneIconButtonWidth("+")
	hasPlus := endX-plusW > x+4
	if hasPlus {
		endX -= plusW
	}
	if endX > rect.X {
		c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: endX - rect.X, H: 1}, ' ', tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg))
	}
	if hasPlus {
		m.drawPaneIconButton(c, hm, endX, rect.Y, newID, "+", kit.ToneNeutral, false, 7)
	}

	collapsed := m.sidebarSectionCollapsed[secIdx]
	chev := m.asciiGlyph("▾", "v")
	if collapsed {
		chev = m.asciiGlyph("▸", ">")
	}
	chevFG := th.TextMuted
	lblFG := th.TextSecondary
	if focusedSec {
		chevFG = th.Accent
		lblFG = th.Accent
	} else if hovered {
		chevFG = th.TextPrimary
		lblFG = th.TextPrimary
	}

	title := "Spaces"
	badge := ""
	badgeTone := kit.ToneNeutral
	switch mode {
	case sidebarModeSpaces:
		title = "Spaces"
		if collapsed && itemCount > 0 {
			badge = fmt.Sprintf("%d", itemCount)
		}
	case sidebarModeBots:
		title = "Bots"
		busy, unread, errs := m.sidebarBotsLiveCounts()
		if errs > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("✗", "x"), errs)
			badgeTone = kit.ToneError
		} else if busy > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("●", "*"), busy)
			badgeTone = kit.ToneInfo
		} else if unread > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("✓", "+"), unread)
			badgeTone = kit.ToneSuccess
		} else if collapsed && itemCount > 0 {
			badge = fmt.Sprintf("%d", itemCount)
		}
	case sidebarModeAgents:
		title = "Agents"
		if perms, running, done, _ := m.globalLiveCounts(); perms > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("⚠", "!"), perms)
			badgeTone = kit.ToneWarning
		} else if running > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("●", "*"), running)
			badgeTone = kit.ToneInfo
		} else if done > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("✓", "+"), done)
			badgeTone = kit.ToneSuccess
		} else if collapsed && itemCount > 0 {
			badge = fmt.Sprintf("%d", itemCount)
		}
	case sidebarModeGroups:
		title = "Groups"
		if attn, running := m.sidebarGroupsLiveCounts(); attn > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("⚠", "!"), attn)
			badgeTone = kit.ToneWarning
		} else if running > 0 {
			badge = fmt.Sprintf("%s%d", m.asciiGlyph("●", "*"), running)
			badgeTone = kit.ToneInfo
		} else if collapsed && itemCount > 0 {
			badge = fmt.Sprintf("%d", itemCount)
		}
	}

	cx := x + 1
	if cx+2 <= endX {
		c.DrawText(cx, rect.Y, 2, chev+" ", tcell.StyleDefault.Foreground(chevFG).Background(bg))
		cx += 2
	}
	if cx < endX {
		lw := c.DrawTextEllipsis(cx, rect.Y, endX-cx, title, tcell.StyleDefault.Foreground(lblFG).Background(bg).Bold(true))
		cx += lw
	}
	if badge != "" && cx+1 < endX {
		bw := render.MeasureWidth(badge)
		if cx+1+bw <= endX {
			fg := th.TextMuted
			if badgeTone != kit.ToneNeutral {
				fg = kit.ToneColor(badgeTone, th)
			}
			c.DrawText(cx+1, rect.Y, bw, badge, tcell.StyleDefault.Foreground(fg).Background(bg).Bold(badgeTone != kit.ToneNeutral))
		}
	}

	if hm != nil && endX > rect.X {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: rect.X, Y: rect.Y, W: endX - rect.X, H: 1},
			Kind:   render.HitButton,
			ID:     toggleID,
			Index:  secIdx,
			ZIndex: 6,
		})
	}
}

func (m *WorkbenchModel) renderSidebarHeader(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	x := rect.X
	endX := rect.X + rect.W

	// Right-aligned "+" button: use symmetric 3-cell " + " whenever tabs fit (or when
	// tabs collapse into the mode dropdown), falling back to compact 2-cell only at the
	// exact 1-column boundary where inline tabs with badges barely fit at 28 cols.
	botsLabel := m.sidebarBotsTabLabel()
	agLabel := m.sidebarAgentsTabLabel()
	grpLabel := m.sidebarGroupsTabLabel()
	totalTabsW := kit.MeasureButton("Spaces") + kit.MeasureButton(botsLabel) + kit.MeasureButton(agLabel) + kit.MeasureButton(grpLabel)
	plusW := paneIconButtonWidth("+")
	compactW := compactIconWidth("+")
	switch {
	case endX-plusW-x >= totalTabsW:
		px := endX - plusW
		m.drawPaneIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	case endX-compactW-x >= totalTabsW:
		px := endX - compactW
		m.drawCompactIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	case rect.W >= 23 && endX-compactW > x+8:
		px := endX - compactW
		m.drawCompactIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	case endX-plusW > x+8:
		px := endX - plusW
		m.drawPaneIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	}

	if endX-x < totalTabsW {
		if rect.W >= 23 && m.renderCompactSidebarModeTabs(c, hm, x, rect.Y, endX-x, botsLabel, agLabel, grpLabel) {
			return
		}
		lbl := m.sidebarModeDropdownLabel(agLabel)
		kit.DrawButton(c, hm, x, rect.Y, max(1, endX-x), kit.ButtonSpec{
			ID:      "sidebar:mode:dropdown",
			Label:   lbl,
			Tone:    kit.ToneNeutral,
			Hovered: m.hoverHitID == "sidebar:mode:dropdown",
			Active:  true,
			ZIndex:  6,
		}, th)
		return
	}

	x += kit.DrawButton(c, hm, x, rect.Y, endX-x, kit.ButtonSpec{
		ID:      "sidebar:mode:spaces",
		Label:   "Spaces",
		Tone:    kit.ToneNeutral,
		Hovered: m.hoverHitID == "sidebar:mode:spaces",
		Active:  m.sidebarMode == sidebarModeSpaces,
		ZIndex:  6,
	}, th)
	if x < endX {
		x += kit.DrawButton(c, hm, x, rect.Y, endX-x, kit.ButtonSpec{
			ID:      "sidebar:mode:bots",
			Label:   botsLabel,
			Tone:    kit.ToneNeutral,
			Hovered: m.hoverHitID == "sidebar:mode:bots",
			Active:  m.sidebarMode == sidebarModeBots,
			ZIndex:  6,
		}, th)
	}
	if x < endX {
		x += kit.DrawButton(c, hm, x, rect.Y, endX-x, kit.ButtonSpec{
			ID:      "sidebar:mode:agents",
			Label:   agLabel,
			Tone:    kit.ToneNeutral,
			Hovered: m.hoverHitID == "sidebar:mode:agents",
			Active:  m.sidebarMode == sidebarModeAgents,
			ZIndex:  6,
		}, th)
	}
	if x < endX {
		kit.DrawButton(c, hm, x, rect.Y, endX-x, kit.ButtonSpec{
			ID:      "sidebar:mode:groups",
			Label:   grpLabel,
			Tone:    kit.ToneNeutral,
			Hovered: m.hoverHitID == "sidebar:mode:groups",
			Active:  m.sidebarMode == sidebarModeGroups,
			ZIndex:  6,
		}, th)
	}
}

func compactSidebarTabLabel(full, short string) string {
	if _, suf, ok := strings.Cut(full, "·"); ok {
		return short + "·" + suf
	}
	return short
}

func (m *WorkbenchModel) renderCompactSidebarModeTabs(c *render.Canvas, hm *render.HitMap, x, y, availW int, botsLabel, agLabel, grpLabel string) bool {
	type tabSpec struct {
		id     string
		label  string
		active bool
	}
	tiers := [][]tabSpec{
		{
			{id: "sidebar:mode:spaces", label: "Spaces", active: m.sidebarMode == sidebarModeSpaces},
			{id: "sidebar:mode:bots", label: botsLabel, active: m.sidebarMode == sidebarModeBots},
			{id: "sidebar:mode:agents", label: agLabel, active: m.sidebarMode == sidebarModeAgents},
			{id: "sidebar:mode:groups", label: grpLabel, active: m.sidebarMode == sidebarModeGroups},
		},
		{
			{id: "sidebar:mode:spaces", label: "Spaces", active: m.sidebarMode == sidebarModeSpaces},
			{id: "sidebar:mode:bots", label: compactSidebarTabLabel(botsLabel, "Bot"), active: m.sidebarMode == sidebarModeBots},
			{id: "sidebar:mode:agents", label: compactSidebarTabLabel(agLabel, "Agt"), active: m.sidebarMode == sidebarModeAgents},
			{id: "sidebar:mode:groups", label: compactSidebarTabLabel(grpLabel, "Grp"), active: m.sidebarMode == sidebarModeGroups},
		},
		{
			{id: "sidebar:mode:spaces", label: "Spc", active: m.sidebarMode == sidebarModeSpaces},
			{id: "sidebar:mode:bots", label: compactSidebarTabLabel(botsLabel, "Bot"), active: m.sidebarMode == sidebarModeBots},
			{id: "sidebar:mode:agents", label: compactSidebarTabLabel(agLabel, "Agt"), active: m.sidebarMode == sidebarModeAgents},
			{id: "sidebar:mode:groups", label: compactSidebarTabLabel(grpLabel, "Grp"), active: m.sidebarMode == sidebarModeGroups},
		},
	}

	var chosen []tabSpec
	for _, tier := range tiers {
		need := len(tier) - 1 // 1-col separator between tabs
		for _, t := range tier {
			need += render.MeasureWidth(t.label)
		}
		if need <= availW {
			chosen = tier
			break
		}
	}
	if chosen == nil {
		return false
	}

	th := m.theme
	curX := x
	for i, tab := range chosen {
		if i > 0 {
			curX++
		}
		w := render.MeasureWidth(tab.label)
		st := th.BaseStyle().Foreground(th.TextSecondary)
		switch {
		case tab.active:
			st = tcell.StyleDefault.Foreground(th.Surface0).Background(th.Accent).Bold(true)
		case m.hoverHitID == tab.id:
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2).Bold(true)
		}
		c.DrawText(curX, y, w, tab.label, st)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: curX, Y: y, W: w, H: 1},
				Kind:   render.HitButton,
				ID:     tab.id,
				ZIndex: 6,
			})
		}
		curX += w
	}
	return true
}

func (m *WorkbenchModel) renderSidebarRow(c *render.Canvas, hm *render.HitMap, rect layout.Rect, row sidebarRow, idx int, kbdSelected, hovered bool) {
	th := m.theme
	bg := th.Surface0
	rowSt := th.BaseStyle().Foreground(th.TextSecondary)
	switch {
	case kbdSelected || row.Active:
		bg = th.SurfaceAccent
		rowSt = th.SelectionStyle()
	case hovered:
		bg = th.Surface2
		rowSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', rowSt)

	x := rect.X
	endX := rect.X + rect.W
	selGlyph := '▎'
	closeGlyph := '×'
	if m.opts.ASCII {
		selGlyph = '|'
		closeGlyph = 'x'
	}
	if kbdSelected || row.Active {
		c.SetCell(x, rect.Y, selGlyph, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	} else {
		c.SetCell(x, rect.Y, ' ', rowSt)
	}
	x++

	// Right-aligned live status chips.
	rightX := endX - 1
	drawRightChip := func(text string, tone kit.BadgeTone) {
		if text == "" || rightX <= x+4 {
			return
		}
		w := render.MeasureWidth(text)
		if rightX-w <= x+2 {
			return
		}
		st := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(bg).Bold(true)
		c.DrawText(rightX-w, rect.Y, w, text, st)
		rightX -= w + 1
	}

	switch row.Kind {
	case sidebarRowWorkspace:
		if (hovered || kbdSelected) && rightX > x+6 {
			closeID := fmt.Sprintf("sidebar:close:ws:%d", row.WorkspaceID)
			cx := rightX - 1
			cst := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			if m.hoverHitID == closeID {
				cst = tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true)
			}
			c.SetCell(cx, rect.Y, closeGlyph, cst)
			if hm != nil {
				hm.Add(render.HitTarget{Rect: layout.Rect{X: cx, Y: rect.Y, W: 1, H: 1}, Kind: render.HitButton, ID: closeID, Index: row.WorkspaceID, ZIndex: 8})
			}
			rightX -= 2
		}
		if row.Permissions > 0 {
			drawRightChip(fmt.Sprintf("%s%d", m.asciiGlyph("⚠", "!"), row.Permissions), kit.ToneWarning)
		}
		if row.HasError {
			drawRightChip(m.asciiGlyph("✗", "x"), kit.ToneError)
		}
		if row.UnreadDone > 0 {
			drawRightChip(fmt.Sprintf("%s%d", m.asciiGlyph("✓", "+"), row.UnreadDone), kit.ToneSuccess)
		}
		if row.Reviews > 0 {
			drawRightChip(fmt.Sprintf("%s%d", m.asciiGlyph("Δ", "D"), row.Reviews), kit.ToneInfo)
		}
		if row.Running > 0 {
			drawRightChip(fmt.Sprintf("%s%d", m.asciiGlyph("●", "*"), row.Running), kit.ToneInfo)
		}
		if x+2 < rightX {
			x += 2 // align col 3 under section title ("Spaces")
		} else if x < rightX {
			x++
		}
		if row.Slot >= 1 && row.Slot <= 9 && rightX-x >= 10 {
			slotSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			c.DrawText(x, rect.Y, 2, fmt.Sprintf("%d ", row.Slot), slotSt)
			x += 2
		}
		label := row.Label
		if row.IsWorktree {
			label = m.asciiGlyph("⎇ ", "@ ") + label
		}
		if x < rightX {
			textMaxW := rightX - x
			showChev := row.Expandable && textMaxW >= 4
			if showChev {
				textMaxW -= 2
			}
			if row.Sublabel != "" && textMaxW > render.MeasureWidth(label)+5 {
				lw := c.DrawTextEllipsis(x, rect.Y, textMaxW, label, rowSt)
				x += lw
				remW := textMaxW - lw
				if remW > 2 {
					sw := c.DrawTextEllipsis(x, rect.Y, remW, " · "+row.Sublabel, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
					x += sw
				}
			} else {
				lw := c.DrawTextEllipsis(x, rect.Y, textMaxW, label, rowSt)
				x += lw
			}
			if showChev && x+2 <= rightX {
				chev := m.asciiGlyph("▸", ">")
				if row.Expanded {
					chev = m.asciiGlyph("▾", "v")
				}
				chevID := fmt.Sprintf("sidebar:toggle:%d", row.WorkspaceID)
				chevSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
				if m.hoverHitID == chevID {
					chevSt = tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
				}
				c.DrawText(x, rect.Y, 2, " "+chev, chevSt)
				if hm != nil {
					hm.Add(render.HitTarget{
						Rect:   layout.Rect{X: x, Y: rect.Y, W: 2, H: 1},
						Kind:   render.HitButton,
						ID:     chevID,
						Index:  row.WorkspaceID,
						ZIndex: 7,
					})
				}
			}
		}

	case sidebarRowTab:
		if (hovered || kbdSelected) && rightX > x+6 {
			if ws := m.workspaceByID(row.WorkspaceID); ws != nil && len(ws.Tabs) > 1 {
				closeID := fmt.Sprintf("sidebar:close:tab:%d:%d", row.WorkspaceID, row.TabID)
				cx := rightX - 1
				cst := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
				if m.hoverHitID == closeID {
					cst = tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true)
				}
				c.SetCell(cx, rect.Y, closeGlyph, cst)
				if hm != nil {
					hm.Add(render.HitTarget{Rect: layout.Rect{X: cx, Y: rect.Y, W: 1, H: 1}, Kind: render.HitButton, ID: closeID, ZIndex: 8})
				}
				rightX -= 2
			}
		}
		if badge, tone := m.tabAttentionBadge(row.WorkspaceID, row.TabID); badge != "" {
			drawRightChip(badge, tone)
		}
		if row.TreePrefix != "" && x < rightX {
			x += c.DrawTextEllipsis(x, rect.Y, rightX-x, row.TreePrefix, tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(bg))
		}
		if x < rightX {
			labelMaxW := rightX - x
			showChev := row.Expandable && labelMaxW >= 4
			if showChev {
				labelMaxW -= 2
			}
			lw := c.DrawTextEllipsis(x, rect.Y, labelMaxW, row.Label, rowSt)
			x += lw
			if showChev && x+2 <= rightX {
				chev := m.asciiGlyph("▸", ">")
				if row.Expanded {
					chev = m.asciiGlyph("▾", "v")
				}
				chevID := fmt.Sprintf("sidebar:toggle:tab:%d:%d", row.WorkspaceID, row.TabID)
				chevSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
				if m.hoverHitID == chevID {
					chevSt = tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
				}
				c.DrawText(x, rect.Y, 2, " "+chev, chevSt)
				if hm != nil {
					hm.Add(render.HitTarget{Rect: layout.Rect{X: x, Y: rect.Y, W: 2, H: 1}, Kind: render.HitButton, ID: chevID, Index: row.TabID, ZIndex: 7})
				}
			}
		}

	case sidebarRowPane:
		if (hovered || kbdSelected) && row.PaneUID != "" && rightX > x+6 {
			closeID := "sidebar:close:pane:" + row.PaneUID
			if strings.HasPrefix(row.ID, "sidebar:agent:pane:") {
				closeID = "sidebar:agent:close:pane:" + row.PaneUID
			}
			cx := rightX - 1
			cst := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			if m.hoverHitID == closeID {
				cst = tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true)
			}
			c.SetCell(cx, rect.Y, closeGlyph, cst)
			if hm != nil {
				hm.Add(render.HitTarget{Rect: layout.Rect{X: cx, Y: rect.Y, W: 1, H: 1}, Kind: render.HitButton, ID: closeID, ZIndex: 8})
			}
			rightX -= 2
		}
		if row.Zoomed {
			drawRightChip(m.asciiGlyph("❐", "Z"), kit.ToneNeutral)
		}
		if row.Permissions > 0 {
			drawRightChip(fmt.Sprintf("%s%d", m.asciiGlyph("⚠", "!"), row.Permissions), kit.ToneWarning)
		} else if strings.EqualFold(row.PaneState, "error") {
			drawRightChip(m.asciiGlyph("✗", "x"), kit.ToneError)
		} else if strings.EqualFold(row.PaneState, "running") {
			drawRightChip(m.asciiGlyph("●", "*"), kit.ToneInfo)
		} else if m.unreadDone[row.PaneUID] != "" {
			drawRightChip(m.asciiGlyph("✓", "+"), kit.ToneSuccess)
		}
		if row.TreePrefix != "" && x < rightX {
			x += c.DrawTextEllipsis(x, rect.Y, rightX-x, row.TreePrefix, tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(bg))
		}
		icon := m.paneGlyph(row.PaneKind)
		icFG := th.TextMuted
		if kbdSelected || row.Active {
			icFG = th.TextSecondary
		}
		icSt := tcell.StyleDefault.Foreground(icFG).Background(bg)
		if x+2 < rightX {
			c.DrawText(x, rect.Y, 2, icon+" ", icSt)
			x += 2
		}
		if x < rightX {
			lblSt := rowSt
			if row.Hidden && !kbdSelected && !row.Active {
				lblSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			}
			lw := c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, lblSt)
			x += lw
			if row.Sublabel != "" && x+3 < rightX {
				c.DrawTextEllipsis(x, rect.Y, rightX-x, " · "+row.Sublabel, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			}
		}

	case sidebarRowBot:
		if row.BotError {
			drawRightChip(m.asciiGlyph("✗", "x"), kit.ToneError)
		} else if row.BotBusy {
			drawRightChip(m.asciiGlyph("●", "*"), kit.ToneInfo)
		} else if row.UnreadDone > 0 {
			drawRightChip(fmt.Sprintf("%s%d", m.asciiGlyph("✓", "+"), row.UnreadDone), kit.ToneSuccess)
		}
		switch row.BotPermMode {
		case appport.BotPermConfirm:
			drawRightChip("CFG", kit.ToneInfo)
		case appport.BotPermReadOnly:
			drawRightChip("RO", kit.ToneNeutral)
		default:
			drawRightChip("BYP", kit.ToneWarning)
		}
		if x < rightX {
			x += 1
		}
		icon := m.paneGlyph("bot")
		icFG := th.Accent
		if row.BotError {
			icFG = th.Error
		}
		if x+2 < rightX {
			c.DrawText(x, rect.Y, 2, icon+" ", tcell.StyleDefault.Foreground(icFG).Background(bg))
			x += 2
		}
		if x < rightX {
			lw := c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt)
			x += lw
			if row.Sublabel != "" && x+3 < rightX {
				c.DrawTextEllipsis(x, rect.Y, rightX-x, " · "+row.Sublabel, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			}
		}
	}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitSidebarItem,
			ID:     row.ID,
			Index:  idx,
			Data:   row,
			ZIndex: 5,
		})
	}
}

func (m *WorkbenchModel) renderSidebarScrollbar(c *render.Canvas, hm *render.HitMap, rect layout.Rect, total, scroll, visible int) {
	m.renderSidebarScrollbarFor(c, hm, rect, total, scroll, visible, -1)
}

func (m *WorkbenchModel) renderSidebarScrollbarFor(c *render.Canvas, hm *render.HitMap, rect layout.Rect, total, scroll, visible, secIdx int) {
	if rect.H <= 0 || total <= visible {
		return
	}
	upID := "sidebar:scroll:up"
	downID := "sidebar:scroll:down"
	trackID := "sidebar:scrollbar"
	if secIdx >= 0 {
		upID = fmt.Sprintf("sidebar:scroll:up:%d", secIdx)
		downID = fmt.Sprintf("sidebar:scroll:down:%d", secIdx)
		trackID = fmt.Sprintf("sidebar:scrollbar:%d", secIdx)
	}
	th := m.theme
	trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
	thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
	arrowSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0)
	trackGlyph, thumbGlyph := '│', '┃'
	upGlyph, downGlyph := '↑', '↓'
	if m.opts.ASCII {
		trackGlyph, thumbGlyph = '|', '#'
		upGlyph, downGlyph = '^', 'v'
	}

	trackY := rect.Y
	trackH := rect.H
	if rect.H >= 3 {
		upSt := arrowSt
		if m.hoverHitID == upID {
			upSt = thumbSt.Bold(true)
		}
		c.SetCell(rect.X, rect.Y, upGlyph, upSt)
		downSt := arrowSt
		if m.hoverHitID == downID {
			downSt = thumbSt.Bold(true)
		}
		c.SetCell(rect.X, rect.Y+rect.H-1, downGlyph, downSt)
		if hm != nil {
			hm.Add(render.HitTarget{Rect: layout.Rect{X: rect.X, Y: rect.Y, W: 1, H: 1}, Kind: render.HitButton, ID: upID, Index: secIdx, ZIndex: 8})
			hm.Add(render.HitTarget{Rect: layout.Rect{X: rect.X, Y: rect.Y + rect.H - 1, W: 1, H: 1}, Kind: render.HitButton, ID: downID, Index: secIdx, ZIndex: 8})
		}
		trackY++
		trackH -= 2
	}

	thumbH := max(1, trackH*visible/total)
	maxOff := max(1, total-visible)
	thumbY := trackY + (trackH-thumbH)*scroll/maxOff
	for y := trackY; y < trackY+trackH; y++ {
		if y >= thumbY && y < thumbY+thumbH {
			c.SetCell(rect.X, y, thumbGlyph, thumbSt)
		} else {
			c.SetCell(rect.X, y, trackGlyph, trackSt)
		}
	}
	if hm != nil && trackH > 0 {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: rect.X, Y: trackY, W: 1, H: trackH},
			Kind:   render.HitScrollTrack,
			ID:     trackID,
			Index:  secIdx,
			ZIndex: 7,
		})
	}
}

func (m *WorkbenchModel) renderGroupSidebarList(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	rows []sidebarRow,
	curY, listH, contentW int,
) (visibleRows int, hasSB bool) {
	visibleRows, hasSB = m.renderGroupSidebarListInto(c, hm, rect, rows, curY, listH, contentW, &m.sidebarScroll, m.sidebarFocused)
	if hasSB {
		contentW = max(1, rect.W-1)
	}
	m.sidebarListRect = layout.Rect{X: rect.X, Y: curY, W: contentW, H: listH}
	return visibleRows, hasSB
}

func (m *WorkbenchModel) renderGroupSidebarListInto(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	rows []sidebarRow,
	curY, listH, contentW int,
	scroll *int,
	kbdActive bool,
) (visibleRows int, hasSB bool) {
	rowH := 2
	if listH < 2 {
		rowH = 1
	}
	visibleRows = max(1, listH/rowH)
	hasSB = len(rows) > visibleRows && rect.W >= 12
	if hasSB {
		contentW = max(1, rect.W-1)
	}

	maxScroll := max(0, len(rows)-visibleRows)
	if *scroll > maxScroll {
		*scroll = maxScroll
	}
	if *scroll < 0 {
		*scroll = 0
	}

	for vi := 0; vi < visibleRows && *scroll+vi < len(rows); vi++ {
		idx := *scroll + vi
		row := rows[idx]
		y := curY + vi*rowH
		if y >= curY+listH {
			break
		}
		h := min(rowH, curY+listH-y)
		rowRect := layout.Rect{X: rect.X, Y: y, W: contentW, H: h}
		kbdSelected := kbdActive && idx == m.sidebarIdx
		hovered := m.isSidebarRowHovered(row)
		m.renderGroupSidebarRow(c, hm, rowRect, row, idx, kbdSelected, hovered)
	}
	return visibleRows, hasSB
}

func (m *WorkbenchModel) renderGroupSidebarRow(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	row sidebarRow,
	idx int,
	kbdSelected, hovered bool,
) {
	th := m.theme
	bg := th.Surface0
	rowSt := th.BaseStyle().Foreground(th.TextPrimary)
	if row.Hidden {
		rowSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
	}
	switch {
	case kbdSelected || row.Active:
		bg = th.SurfaceAccent
		rowSt = th.SelectionStyle()
	case hovered:
		bg = th.Surface2
		rowSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', rowSt)

	// Left selection bar across both lines (ASCII-aware).
	selGlyph := '▎'
	if m.opts.ASCII {
		selGlyph = '|'
	}
	for y := rect.Y; y < rect.Y+rect.H; y++ {
		if kbdSelected || row.Active {
			c.SetCell(rect.X, y, selGlyph, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		} else {
			c.SetCell(rect.X, y, ' ', rowSt)
		}
	}

	x := rect.X + 3
	rightX := rect.X + rect.W - 1
	drawChip := func(text string, tone kit.BadgeTone) {
		if text == "" || rightX <= x+4 {
			return
		}
		w := render.MeasureWidth(text)
		if rightX-w <= x+2 {
			return
		}
		st := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(bg).Bold(true)
		c.DrawText(rightX-w, rect.Y, w, text, st)
		rightX -= w + 1
	}

	switch {
	case row.Permissions > 0:
		lbl := m.asciiGlyph("⚠", "!")
		if row.Permissions > 1 {
			lbl = fmt.Sprintf("%s%d", lbl, row.Permissions)
		}
		drawChip(lbl, kit.ToneWarning)
	case row.HasError:
		drawChip(m.asciiGlyph("✗", "x"), kit.ToneError)
	case row.Running > 0:
		drawChip(fmt.Sprintf("%s%d", m.asciiGlyph("●", "*"), row.Running), kit.ToneInfo)
	case row.Hidden:
		drawChip("arch", kit.ToneNeutral)
	}
	if x < rightX {
		c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt.Bold(!row.Hidden))
	}
	if rect.H >= 2 && row.Sublabel != "" && rect.W > 5 {
		subSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		if row.Permissions > 0 {
			subSt = tcell.StyleDefault.Foreground(th.Warning).Background(bg)
		}
		c.DrawTextEllipsis(rect.X+3, rect.Y+1, max(1, rect.W-4), row.Sublabel, subSt)
	}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitSidebarItem,
			ID:     row.ID,
			Index:  idx,
			Data:   row,
			ZIndex: 5,
		})
	}
}

// Sidebar interaction handlers (scrollSidebar, handleSidebarClick, handleSidebarKey)
// live in sidebar_input.go.
