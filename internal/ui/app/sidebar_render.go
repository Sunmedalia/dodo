package app

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"

	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) renderSidebarFooterDock(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	var btns []kit.ButtonSpec
	switch m.sidebarMode {
	case sidebarModeAgents:
		inboxLbl := m.asciiGlyph("✉", "@") + " Inbox"
		inboxTone := kit.ToneNeutral
		if m.ops.inboxUnread > 0 {
			inboxLbl = fmt.Sprintf("%s Inbox (%d)", m.asciiGlyph("✉", "@"), m.ops.inboxUnread)
			inboxTone = kit.ToneInfo
		}
		btns = []kit.ButtonSpec{
			{ID: "sidebar:inbox", Label: inboxLbl, Tone: inboxTone},
			{ID: "sidebar:find_agent", Label: "Find", Tone: kit.ToneNeutral},
			{ID: "sidebar:new_tab", Label: "+ New", Tone: kit.ToneNeutral},
		}
	case sidebarModeGroups:
		btns = []kit.ButtonSpec{
			{ID: "sidebar:new_group", Label: "+ New Group", Tone: kit.ToneNeutral},
			{ID: "sidebar:switch_group", Label: "Switch", Tone: kit.ToneNeutral},
			{ID: "sidebar:group_policy", Label: "Policy", Tone: kit.ToneNeutral},
		}
	default:
		btns = []kit.ButtonSpec{
			{ID: "sidebar:new_ws", Label: "+ Space", Tone: kit.ToneNeutral},
			{ID: "sidebar:new_tab", Label: "+ Tab", Tone: kit.ToneNeutral},
			{ID: "sidebar:settings", Label: m.asciiGlyph("⚙", "Cfg"), Tone: kit.ToneNeutral},
		}
	}
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	for i, b := range btns {
		w := kit.MeasureButton(b.Label)
		if i > 0 && x+w > endX {
			break
		}
		if x >= endX {
			break
		}
		b.Hovered = m.hoverHitID == b.ID
		b.ZIndex = 6
		drawn := kit.DrawButton(c, hm, x, rect.Y, endX-x, b, th)
		x += drawn + 1
	}
}

func (m *WorkbenchModel) renderSidebarHeader(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	x := rect.X
	endX := rect.X + rect.W

	// Right-aligned "+" create workspace button (flush right when tight so default 28-col sidebar fits all 3 tabs).
	agLabel := m.sidebarAgentsTabLabel()
	grpLabel := m.sidebarGroupsTabLabel()
	totalTabsW := kit.MeasureButton("Spaces") + kit.MeasureButton(agLabel) + kit.MeasureButton(grpLabel)
	plusW := compactIconWidth("+")
	if endX-plusW-1-x >= totalTabsW {
		px := endX - plusW - 1
		m.drawCompactIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	} else if endX-plusW > x+8 {
		px := endX - plusW
		m.drawCompactIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	}

	if endX-x < totalTabsW {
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
		if row.Expandable && x+2 < rightX {
			chev := m.asciiGlyph("▸", ">")
			if row.Expanded {
				chev = m.asciiGlyph("▾", "v")
			}
			chevID := fmt.Sprintf("sidebar:toggle:%d", row.WorkspaceID)
			chevSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			if m.hoverHitID == chevID {
				chevSt = tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
			}
			c.DrawText(x, rect.Y, 2, chev+" ", chevSt)
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   layout.Rect{X: x, Y: rect.Y, W: 2, H: 1},
					Kind:   render.HitButton,
					ID:     chevID,
					Index:  row.WorkspaceID,
					ZIndex: 7,
				})
			}
			x += 2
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
		if row.Sublabel != "" && rightX-x > render.MeasureWidth(label)+5 {
			lw := c.DrawTextEllipsis(x, rect.Y, rightX-x, label, rowSt)
			x += lw
			if x+2 < rightX {
				c.DrawTextEllipsis(x, rect.Y, rightX-x, " · "+row.Sublabel, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			}
		} else if x < rightX {
			c.DrawTextEllipsis(x, rect.Y, rightX-x, label, rowSt)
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
		if row.Expandable && x+2 < rightX {
			chev := m.asciiGlyph("▸", ">")
			if row.Expanded {
				chev = m.asciiGlyph("▾", "v")
			}
			chevID := fmt.Sprintf("sidebar:toggle:tab:%d:%d", row.WorkspaceID, row.TabID)
			chevSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			if m.hoverHitID == chevID {
				chevSt = tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
			}
			c.DrawText(x, rect.Y, 2, chev+" ", chevSt)
			if hm != nil {
				hm.Add(render.HitTarget{Rect: layout.Rect{X: x, Y: rect.Y, W: 2, H: 1}, Kind: render.HitButton, ID: chevID, Index: row.TabID, ZIndex: 7})
			}
			x += 2
		}
		if x < rightX {
			c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt)
		}

	case sidebarRowPane:
		if (hovered || kbdSelected) && row.PaneUID != "" && rightX > x+6 {
			closeID := "sidebar:close:pane:" + row.PaneUID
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
	if rect.H <= 0 || total <= visible {
		return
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
		if m.hoverHitID == "sidebar:scroll:up" {
			upSt = thumbSt.Bold(true)
		}
		c.SetCell(rect.X, rect.Y, upGlyph, upSt)
		downSt := arrowSt
		if m.hoverHitID == "sidebar:scroll:down" {
			downSt = thumbSt.Bold(true)
		}
		c.SetCell(rect.X, rect.Y+rect.H-1, downGlyph, downSt)
		if hm != nil {
			hm.Add(render.HitTarget{Rect: layout.Rect{X: rect.X, Y: rect.Y, W: 1, H: 1}, Kind: render.HitButton, ID: "sidebar:scroll:up", ZIndex: 8})
			hm.Add(render.HitTarget{Rect: layout.Rect{X: rect.X, Y: rect.Y + rect.H - 1, W: 1, H: 1}, Kind: render.HitButton, ID: "sidebar:scroll:down", ZIndex: 8})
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
			ID:     "sidebar:scrollbar",
			ZIndex: 7,
		})
	}
}

// Sidebar interaction handlers (scrollSidebar, handleSidebarClick, handleSidebarKey)
// live in sidebar_input.go.
