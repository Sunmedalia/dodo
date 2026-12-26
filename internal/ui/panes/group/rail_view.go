package group

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type memberHitAction struct {
	kind   string // "open" | "reopen" | "reopen_bg" | "hide" | "edit" | "remove" | "menu"
	member appport.GroupMemberSummary
}

func (m *Model) showMembersRail(width int) bool {
	if width <= 0 {
		width = m.lastWidth
	}
	if width-railMinChatWidth < railMinWidth {
		return false
	}
	if m.membersPref < 0 {
		return false
	}
	if m.membersPref > 0 {
		return true
	}
	return width >= membersRailMinWidth
}

func (m *Model) computeRailWidth(totalW int) int {
	maxW := min(railMaxWidth, max(railMinWidth, totalW*45/100))
	if totalW-maxW < railMinChatWidth {
		maxW = max(railMinWidth, totalW-railMinChatWidth)
	}
	if m.railWidth > 0 {
		return max(railMinWidth, min(maxW, m.railWidth))
	}
	return max(railMinWidth, min(32, maxW))
}

func (m *Model) memberVisibilityCounts() (offline, visible int) {
	for _, mem := range m.members {
		if strings.EqualFold(mem.Status, "offline") || strings.TrimSpace(mem.PaneUID) == "" {
			offline++
		} else if !mem.Hidden {
			visible++
		}
	}
	return offline, visible
}

func (m *Model) hasActiveMembers() bool {
	if len(m.liveStates) > 0 {
		return true
	}
	for _, mem := range m.members {
		switch strings.ToLower(strings.TrimSpace(mem.Status)) {
		case "working", "busy", "running", "thinking", "permission", "queued":
			return true
		}
	}
	return false
}

func (m *Model) renderInlineActivityStrip(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	for i, mem := range m.members {
		st := strings.ToLower(strings.TrimSpace(mem.Status))
		if st != "working" && st != "busy" && st != "running" && st != "permission" && st != "queued" {
			continue
		}
		tone := kit.ToneInfo
		glyph := "●"
		if st == "permission" {
			tone = kit.ToneWarning
			glyph = "⚠"
		}
		lbl := fmt.Sprintf("%s @%s (%s)", glyph, mem.Alias, st)
		w := render.MeasureWidth(lbl) + 2
		if x+w > endX {
			break
		}
		chipRect := layout.Rect{X: x, Y: rect.Y, W: w, H: 1}
		cSt := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(th.Surface1).Bold(st == "permission")
		c.DrawText(x, rect.Y, w, " "+lbl+" ", cSt)
		m.hits.Add(render.HitTarget{
			Rect:   chipRect,
			Kind:   render.HitButton,
			ID:     fmt.Sprintf("%s:act:%d", m.paneUID, i),
			Data:   memberHitAction{kind: "open", member: mem},
			ZIndex: 18,
		})
		x += w + 1
	}
	_ = ctx
}

func (m *Model) renderMembersRail(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}

	y := rect.Y
	bottomY := rect.Y + rect.H

	// Row 0: Tabs (Members N | Manage) + Collapse button.
	rx := rect.X + rect.W - 1
	lx := rect.X + 1
	rx = m.drawBtn(c, rx, lx, y, "◨", kit.ToneNeutral, false, m.btnID("members"), th, ctx)

	memLbl := fmt.Sprintf("Members %d", len(m.members))
	mw := kit.MeasureButton(memLbl)
	if lx+mw <= rx {
		kit.DrawButton(c, m.hits, lx, y, mw, kit.ButtonSpec{
			ID: m.btnID("rail_members"), Label: memLbl, Tone: kit.ToneAccent, Active: m.railTab == railTabMembers,
		}, th)
		lx += mw + 1
	}
	mgw := kit.MeasureButton("Manage")
	if lx+mgw <= rx {
		kit.DrawButton(c, m.hits, lx, y, mgw, kit.ButtonSpec{
			ID: m.btnID("rail_manage"), Label: "Manage", Tone: kit.ToneAccent, Active: m.railTab == railTabManage,
		}, th)
	}
	y++
	if y >= bottomY {
		return
	}

	c.DrawHLine(rect.X, y, rect.W, '─', th.RuleStyle())
	y++
	if y >= bottomY {
		return
	}

	// Optional bulk Wake / Hide strip.
	offline, visible := m.memberVisibilityCounts()
	if (offline > 0 || visible > 0) && bottomY-y >= 4 {
		bx := rect.X + 1
		if offline > 0 {
			lbl := fmt.Sprintf("⚡Wake %d", offline)
			w := kit.MeasureButton(lbl)
			if bx+w < rect.X+rect.W {
				kit.DrawButton(c, m.hits, bx, y, w, kit.ButtonSpec{ID: m.btnID("wake"), Label: lbl, Tone: kit.ToneSuccess}, th)
				bx += w + 1
			}
		}
		if visible > 0 {
			lbl := fmt.Sprintf("Hide %d", visible)
			w := kit.MeasureButton(lbl)
			if bx+w < rect.X+rect.W {
				kit.DrawButton(c, m.hits, bx, y, w, kit.ButtonSpec{ID: m.btnID("hide"), Label: lbl, Tone: kit.ToneNeutral}, th)
			}
		}
		y++
	}

	// Manage tab live filter box.
	if m.railTab == railTabManage && bottomY-y >= 3 {
		fRect := layout.Rect{X: rect.X + 1, Y: y, W: max(1, rect.W-2), H: 1}
		fBG := th.Surface1
		if m.railFilterFocus {
			fBG = th.Surface2
		}
		fSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(fBG)
		c.Fill(fRect, ' ', fSt)
		txt := "⌕ Filter members…"
		if m.railFilter != "" {
			txt = "⌕ " + m.railFilter
		} else {
			fSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(fBG)
		}
		c.DrawTextEllipsis(fRect.X, fRect.Y, max(1, fRect.W-2), txt, fSt)
		m.hits.Add(render.HitTarget{Rect: fRect, Kind: render.HitButton, ID: m.btnID("rail_filter"), ZIndex: 16})
		if m.railFilter != "" && fRect.W >= 4 {
			clrRect := layout.Rect{X: fRect.X + fRect.W - 2, Y: fRect.Y, W: 2, H: 1}
			c.DrawText(clrRect.X, clrRect.Y, 2, "× ", tcell.StyleDefault.Foreground(th.TextMuted).Background(fBG))
			m.hits.Add(render.HitTarget{Rect: clrRect, Kind: render.HitButton, ID: m.btnID("rail_filter_clear"), ZIndex: 18})
		}
		y++
	}

	// Footer actions (+ Add, Policy, Switch).
	showFooter := bottomY-y >= 3
	if showFooter {
		bottomY--
		fy := bottomY
		fx := rect.X + 1
		fEnd := rect.X + rect.W - 1
		for _, spec := range []struct {
			lbl  string
			id   string
			tone kit.BadgeTone
		}{
			{"+Add", m.btnID("add_member"), kit.ToneAccent},
			{"Policy", m.btnID("policy"), kit.ToneNeutral},
			{"Switch", m.btnID("switch"), kit.ToneInfo},
		} {
			w := kit.MeasureButton(spec.lbl)
			if fx+w > fEnd {
				break
			}
			kit.DrawButton(c, m.hits, fx, fy, w, kit.ButtonSpec{ID: spec.id, Label: spec.lbl, Tone: spec.tone}, th)
			fx += w + 1
		}
	}

	listRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: max(0, bottomY-y)}
	if listRect.H <= 0 {
		return
	}
	list := m.filteredRailMembers()
	if len(list) == 0 {
		msg := "Press a to add agent"
		if m.railTab == railTabManage && m.railFilter != "" {
			msg = "No matching members"
		}
		c.DrawTextEllipsis(listRect.X+1, listRect.Y, max(1, listRect.W-2), msg, th.MutedStyle())
		return
	}

	cardH := 3
	if listRect.H < 4 {
		cardH = 1
	}
	totalH := len(list) * cardH
	maxScroll := max(0, totalH-listRect.H)
	m.railListScroll = max(0, min(m.railListScroll, maxScroll))

	// Keep keyboard-selected member visible.
	selIdx := m.memberList.Selection
	if selIdx < 0 || selIdx >= len(list) {
		selIdx = 0
		m.memberList.Selection = 0
	}
	selTop := selIdx * cardH
	if selTop < m.railListScroll {
		m.railListScroll = selTop
	} else if selTop+cardH > m.railListScroll+listRect.H {
		m.railListScroll = max(0, selTop+cardH-listRect.H)
	}

	for i, mem := range list {
		cy := listRect.Y + i*cardH - m.railListScroll
		if cy+cardH <= listRect.Y || cy >= listRect.Y+listRect.H {
			continue
		}
		cardRect := layout.Rect{
			X: listRect.X,
			Y: max(listRect.Y, cy),
			W: listRect.W,
			H: min(cardH, listRect.Y+listRect.H-max(listRect.Y, cy)),
		}
		isSel := m.focus == focusMembers && i == selIdx
		hovered := ctx.HasHover && cardRect.Contains(ctx.HoverX, ctx.HoverY)
		if m.railTab == railTabManage {
			m.renderManageMemberCard(c, cardRect, mem, i, isSel, hovered, th)
		} else {
			m.renderRichMemberCard(c, cardRect, mem, i, isSel, hovered, th)
		}
	}
}

func (m *Model) renderRichMemberCard(c *render.Canvas, rect layout.Rect, mem appport.GroupMemberSummary, idx int, selected, hovered bool, th theme.Theme) {
	bg := th.Surface0
	st := th.PanelStyle()
	if selected {
		bg = th.SurfaceAccent
		st = th.SelectionStyle()
	} else if hovered {
		bg = th.Surface2
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', st)

	dotColor, statusLbl := memberSemanticStatus(mem, th)
	x := rect.X + 1
	endX := rect.X + rect.W - 1

	// Row 0: dot + @alias + ★ + agentId + right-aligned semantic status.
	sw := render.MeasureWidth(statusLbl)
	statStart := endX - sw
	if statStart > x+6 && sw > 0 {
		c.DrawText(statStart, rect.Y, sw, statusLbl, tcell.StyleDefault.Foreground(dotColor).Background(bg))
	} else {
		statStart = endX
	}
	x += c.DrawText(x, rect.Y, max(0, statStart-x), "● ", tcell.StyleDefault.Foreground(dotColor).Background(bg))
	lbl := "@" + mem.Alias
	if mem.Admin {
		lbl += " ★"
	}
	if mem.AgentID != "" && !strings.EqualFold(mem.AgentID, mem.Alias) {
		lbl += " " + mem.AgentID
	}
	if x < statStart {
		c.DrawTextEllipsis(x, rect.Y, statStart-x-1, lbl, st.Bold(true))
	}

	// Row 1: effective model + effort badge.
	if rect.H >= 2 {
		mdl := strings.TrimSpace(mem.EffectiveModel)
		if mdl == "" {
			mdl = strings.TrimSpace(mem.ModelOverride)
		}
		if mdl == "" {
			mdl = mem.DisplayName
		}
		if eff := shortEffortBadge(mem.EffectiveEffort, mem.ReasoningEffort); eff != "" {
			mdl += " · " + eff
		}
		c.DrawTextEllipsis(rect.X+3, rect.Y+1, max(1, rect.W-4), mdl, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	}

	// Row 2: tokens + tags (admin, role, bg, wt).
	if rect.H >= 3 {
		var tags []string
		if mem.Role != "" {
			tags = append(tags, mem.Role)
		}
		if tot := mem.InputTokens + mem.OutputTokens; tot > 0 {
			tags = append(tags, formatCompactTokens(tot))
		}
		if mem.Hidden || mem.ManagedHidden {
			tags = append(tags, "bg")
		}
		if mem.WorktreeMode == "worktree" {
			tags = append(tags, "wt")
		}
		if len(tags) > 0 {
			c.DrawTextEllipsis(rect.X+3, rect.Y+2, max(1, rect.W-4), strings.Join(tags, " · "), tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		}
	}

	m.hits.Add(render.HitTarget{
		Rect:   rect,
		Kind:   render.HitSidebarItem,
		ID:     fmt.Sprintf("%s:mem:%d", m.paneUID, idx),
		Index:  idx,
		Data:   memberHitAction{kind: "open", member: mem},
		ZIndex: 14,
	})
}

func (m *Model) renderManageMemberCard(c *render.Canvas, rect layout.Rect, mem appport.GroupMemberSummary, idx int, selected, hovered bool, th theme.Theme) {
	bg := th.Surface0
	st := th.PanelStyle()
	if selected {
		bg = th.SurfaceAccent
		st = th.SelectionStyle()
	} else if hovered {
		bg = th.Surface2
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', st)

	dotColor, _ := memberSemanticStatus(mem, th)
	endX := rect.X + rect.W - 1
	x := rect.X + 1

	// Row 0: dot + @alias + quick [×] remove button.
	remW := 3
	if endX-remW > x+4 {
		rx := endX - remW
		remRect := layout.Rect{X: rx, Y: rect.Y, W: remW, H: 1}
		c.DrawText(rx, rect.Y, remW, "[×]", tcell.StyleDefault.Foreground(th.Error).Background(bg))
		m.hits.Add(render.HitTarget{
			Rect:   remRect,
			Kind:   render.HitButton,
			ID:     fmt.Sprintf("%s:mgrem:%d", m.paneUID, idx),
			Data:   memberHitAction{kind: "remove", member: mem},
			ZIndex: 20,
		})
		endX = rx - 1
	}
	x += c.DrawText(x, rect.Y, max(0, endX-x), "● ", tcell.StyleDefault.Foreground(dotColor).Background(bg))
	lbl := "@" + mem.Alias
	if mem.Admin {
		lbl += " ★"
	}
	c.DrawTextEllipsis(x, rect.Y, max(1, endX-x), lbl, st.Bold(true))

	// Row 1: model & effort.
	if rect.H >= 2 {
		info := mem.EffectiveModel
		if info == "" {
			info = mem.AgentID
		}
		if eff := shortEffortBadge(mem.EffectiveEffort, mem.ReasoningEffort); eff != "" {
			info += " · " + eff
		}
		c.DrawTextEllipsis(rect.X+3, rect.Y+1, max(1, rect.W-4), info, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	}

	// Row 2: action buttons (Open/Reopen, Bg/Hide, Edit, Remove).
	if rect.H >= 3 {
		bx := rect.X + 2
		bEnd := rect.X + rect.W - 1
		isOffline := strings.EqualFold(mem.Status, "offline") || strings.TrimSpace(mem.PaneUID) == ""
		type actBtn struct {
			lbl  string
			kind string
			tone kit.BadgeTone
		}
		var btns []actBtn
		if isOffline {
			btns = append(btns,
				actBtn{"Reopen", "reopen", kit.ToneSuccess},
				actBtn{"Bg", "reopen_bg", kit.ToneNeutral},
			)
		} else {
			btns = append(btns, actBtn{"Open", "open", kit.ToneInfo})
			if !mem.Hidden {
				btns = append(btns, actBtn{"Hide", "hide", kit.ToneNeutral})
			}
		}
		btns = append(btns, actBtn{"Edit", "edit", kit.ToneAccent})
		for bi, b := range btns {
			w := kit.MeasureButton(b.lbl)
			if bx+w > bEnd {
				break
			}
			id := fmt.Sprintf("%s:mgbtn:%d:%d", m.paneUID, idx, bi)
			kit.DrawButton(c, m.hits, bx, rect.Y+2, w, kit.ButtonSpec{ID: id, Label: b.lbl, Tone: b.tone, ZIndex: 20}, th)
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: bx, Y: rect.Y + 2, W: w, H: 1},
				Kind:   render.HitButton,
				ID:     id,
				Data:   memberHitAction{kind: b.kind, member: mem},
				ZIndex: 21,
			})
			bx += w + 1
		}
	}

	m.hits.Add(render.HitTarget{
		Rect:   rect,
		Kind:   render.HitSidebarItem,
		ID:     fmt.Sprintf("%s:mem:%d", m.paneUID, idx),
		Index:  idx,
		Data:   memberHitAction{kind: "menu", member: mem},
		ZIndex: 14,
	})
}

func memberSemanticStatus(mem appport.GroupMemberSummary, th theme.Theme) (tcell.Color, string) {
	st := strings.ToLower(strings.TrimSpace(mem.Status))
	bgSuffix := ""
	if mem.Hidden {
		bgSuffix = "·bg"
	}
	switch st {
	case "permission", "waiting":
		return th.Warning, "perm" + bgSuffix
	case "working", "busy", "running", "thinking":
		if mem.Tool != "" {
			return th.Info, mem.Tool + bgSuffix
		}
		return th.Info, "working" + bgSuffix
	case "queued", "delivering":
		return th.Info, st + bgSuffix
	case "error":
		return th.Error, "error" + bgSuffix
	case "offline", "":
		if strings.TrimSpace(mem.PaneUID) == "" {
			return th.TextMuted, "offline"
		}
		return th.Success, "ready" + bgSuffix
	default:
		return th.Success, "ready" + bgSuffix
	}
}

func shortEffortBadge(eff, override string) string {
	v := strings.ToLower(strings.TrimSpace(eff))
	if v == "" {
		v = strings.ToLower(strings.TrimSpace(override))
	}
	switch v {
	case "minimal":
		return "min"
	case "medium":
		return "med"
	case "low", "high", "max", "off":
		return v
	default:
		return v
	}
}

func formatCompactTokens(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM tok", float64(n)/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk tok", float64(n)/1000)
	}
	return fmt.Sprintf("%d tok", n)
}
