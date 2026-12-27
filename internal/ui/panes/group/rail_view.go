package group

import (
	"fmt"
	"sort"
	"strings"
	"time"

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

type rosterRow struct {
	member  appport.GroupMemberSummary
	status  string
	started time.Time
}

func memberPriority(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "permission", "waiting":
		return 0
	case "working", "busy", "running", "thinking", "delivering":
		return 1
	case "queued":
		return 2
	case "error":
		return 3
	default:
		return 4
	}
}

func (r rosterRow) needsAttention() bool { return memberPriority(r.status) < 4 }

func (r rosterRow) statusLabel() string {
	switch strings.ToLower(strings.TrimSpace(r.status)) {
	case "permission", "waiting":
		return "perm"
	case "working", "busy", "running", "thinking":
		if r.member.Tool != "" {
			return r.member.Tool
		}
		return "working"
	case "delivering":
		return "delivering"
	case "queued":
		return "queued"
	case "error":
		return "error"
	case "offline", "":
		if strings.TrimSpace(r.member.PaneUID) == "" {
			return "offline"
		}
		return "ready"
	default:
		return "ready"
	}
}

func effectiveMemberModel(mem appport.GroupMemberSummary) string {
	if s := strings.TrimSpace(mem.EffectiveModel); s != "" {
		return s
	}
	return strings.TrimSpace(mem.ModelOverride)
}

func effectiveMemberEffort(mem appport.GroupMemberSummary) string {
	if s := strings.TrimSpace(mem.EffectiveEffort); s != "" {
		return s
	}
	return strings.TrimSpace(mem.ReasoningEffort)
}

// buildRoster merges member snapshots with active dispatch status & elapsed time,
// sorted by attention priority (permission > working/delivering > queued > error > idle).
func (m *Model) buildRoster() []rosterRow {
	activeByMember := make(map[string]appport.GroupDispatch)
	for _, d := range m.dispatches {
		if isTerminalDispatch(d.Status) {
			continue
		}
		if prev, ok := activeByMember[d.MemberID]; !ok || memberPriority(d.Status) < memberPriority(prev.Status) {
			activeByMember[d.MemberID] = d
		}
	}
	liveByAlias := make(map[string]appport.GroupDispatchLive)
	for _, ls := range m.liveStates {
		key := strings.ToLower(ls.MemberAlias)
		liveByAlias[key] = ls
	}
	rows := make([]rosterRow, 0, len(m.members))
	for _, mem := range m.members {
		row := rosterRow{member: mem, status: mem.Status}
		if d, ok := activeByMember[mem.ID]; ok && !strings.EqualFold(mem.Status, "permission") {
			row.status = d.Status
			row.started = d.StartedAt
		}
		if ls, ok := liveByAlias[strings.ToLower(mem.Alias)]; ok {
			if ls.Phase == "permission" || ls.Status == "permission" {
				row.status = "permission"
			} else if row.started.IsZero() && !ls.StartedAt.IsZero() {
				row.started = ls.StartedAt
			}
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return memberPriority(rows[i].status) < memberPriority(rows[j].status)
	})
	return rows
}

func (m *Model) rosterAttentionCounts() (permN, activeN int) {
	for _, rr := range m.buildRoster() {
		if strings.EqualFold(rr.status, "permission") {
			permN++
		} else if rr.needsAttention() {
			activeN++
		}
	}
	return permN, activeN
}

func (m *Model) filteredRailRoster() []rosterRow {
	rows := m.buildRoster()
	q := strings.ToLower(strings.TrimSpace(m.railFilter))
	if q == "" {
		return rows
	}
	out := make([]rosterRow, 0, len(rows))
	for _, r := range rows {
		mem := r.member
		hay := strings.ToLower(strings.Join([]string{
			mem.Alias, mem.DisplayName, mem.AgentID, mem.Role,
			effectiveMemberModel(mem), effectiveMemberEffort(mem), r.statusLabel(),
		}, " "))
		if mem.Hidden || mem.ManagedHidden {
			hay += " hidden bg"
		}
		if mem.Admin {
			hay += " admin"
		}
		if strings.Contains(hay, q) {
			out = append(out, r)
		}
	}
	return out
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
	maxW := min(railMaxWidth, max(railMinWidth, totalW*42/100))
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
	tint := cardTintBG(th)
	c.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextSecondary).Background(tint))
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	for i, row := range m.buildRoster() {
		if !row.needsAttention() {
			continue
		}
		mem := row.member
		st := strings.ToLower(strings.TrimSpace(row.status))
		tone := kit.ToneInfo
		glyph := uiGlyph(ctx, "●", "*")
		if st == "permission" {
			tone = kit.ToneWarning
			glyph = uiGlyph(ctx, "⚠", "!")
		} else if st == "error" {
			tone = kit.ToneError
			glyph = uiGlyph(ctx, "✗", "x")
		}
		stat := row.statusLabel()
		if el := formatLiveElapsed(row.started, m.lastNow); el != "" && st != "permission" {
			stat += " " + el
		}
		lbl := fmt.Sprintf("%s @%s %s", glyph, mem.Alias, stat)
		w := render.MeasureWidth(lbl) + 2
		if x+w > endX {
			break
		}
		chipRect := layout.Rect{X: x, Y: rect.Y, W: w, H: 1}
		bg := tint
		if ctx.HasHover && chipRect.Contains(ctx.HoverX, ctx.HoverY) {
			bg = th.SurfaceAccent
		}
		cSt := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(bg).Bold(st == "permission")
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
}

// renderMembersRail renders the unified single-view Members rail:
// 1-row header (Members N + [+][⌕][◨]), conditional Wake/Filter strips,
// and compact 2-line member cards separated by clean breathing room.
func (m *Model) renderMembersRail(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	m.railScrollbarRect = layout.Rect{}
	m.railTotalH, m.railViewH = 0, 0
	if rect.W <= 0 || rect.H <= 0 {
		return
	}

	y := rect.Y
	bottomY := rect.Y + rect.H

	// Row 0: Unified header — "Members N [⚠/●]" left, "[+] [⌕]" right.
	// (Rail toggle ◨ stays anchored in the pane's top-right header row.)
	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	rx = m.drawBtn(c, rx, lx, y, uiGlyph(ctx, "⌕", "/"), kit.ToneAccent, m.railFilterOpen || m.railFilter != "", m.btnID("rail_filter_toggle"), th, ctx)
	rx = m.drawBtn(c, rx, lx, y, "+", kit.ToneAccent, false, m.btnID("add_member"), th, ctx)

	hdrSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.Surface0).Bold(true)
	if m.focus == focusMembers {
		hdrSt = th.AccentStyle().Bold(true)
	}
	title := fmt.Sprintf("Members %d", len(m.members))
	if lx < rx {
		tw := c.DrawTextEllipsis(lx, y, rx-lx, title, hdrSt)
		lx += tw + 1
	}
	permN, activeN := m.rosterAttentionCounts()
	if permN > 0 && lx+2 < rx {
		badge := fmt.Sprintf("%s%d", uiGlyph(ctx, "⚠", "!"), permN)
		c.DrawTextEllipsis(lx, y, rx-lx, badge, tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0).Bold(true))
	} else if activeN > 0 && lx+2 < rx {
		badge := fmt.Sprintf("%s%d", uiGlyph(ctx, "●", "*"), activeN)
		c.DrawTextEllipsis(lx, y, rx-lx, badge, tcell.StyleDefault.Foreground(th.Info).Background(th.Surface0))
	}
	y++
	if y >= bottomY {
		return
	}

	c.DrawHLine(rect.X, y, rect.W, uiRune(ctx, '─', '-'), th.RuleStyle())
	y++
	if y >= bottomY {
		return
	}

	// Conditional bulk Wake bar (only when offline members exist or waking).
	offline, _ := m.memberVisibilityCounts()
	waking := m.wakingGroups[m.activeGroupID]
	if (offline > 0 || waking) && bottomY-y >= 4 {
		lbl := fmt.Sprintf("%s Wake %d offline", uiGlyph(ctx, "⚡", ">"), offline)
		if waking {
			lbl = spinGlyph(ctx, m.liveTickIdx) + " Waking…"
		}
		wRect := layout.Rect{X: rect.X + 1, Y: y, W: max(1, rect.W-2), H: 1}
		bg := cardTintBG(th)
		if ctx.HasHover && wRect.Contains(ctx.HoverX, ctx.HoverY) {
			bg = th.SurfaceAccent
		}
		c.Fill(wRect, ' ', tcell.StyleDefault.Foreground(th.Success).Background(bg))
		c.DrawTextEllipsis(wRect.X+1, wRect.Y, max(1, wRect.W-2), lbl, tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true))
		m.hits.Add(render.HitTarget{Rect: wRect, Kind: render.HitButton, ID: m.btnID("wake"), ZIndex: 16})
		y++
		if bottomY-y >= 5 && !(m.railFilterOpen || m.railFilter != "") {
			y++ // clean breathing gap before first member card
		}
	}

	// Conditional inline filter box (only when toggled open via '/' or 'm' or non-empty).
	if m.railFilterOpen || m.railFilter != "" {
		if bottomY-y >= 3 {
			fRect := layout.Rect{X: rect.X + 1, Y: y, W: max(1, rect.W-2), H: 1}
			fBG := th.Surface2
			if m.railFilterFocus {
				fBG = th.SurfaceAccent
			}
			fSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(fBG)
			c.Fill(fRect, ' ', fSt)
			searchGlyph := uiGlyph(ctx, "⌕ ", "/ ")
			txt := searchGlyph + "Filter members…"
			if m.railFilter != "" {
				txt = searchGlyph + m.railFilter
			} else {
				fSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(fBG)
			}
			c.DrawTextEllipsis(fRect.X+1, fRect.Y, max(1, fRect.W-3), txt, fSt)
			m.hits.Add(render.HitTarget{Rect: fRect, Kind: render.HitButton, ID: m.btnID("rail_filter"), ZIndex: 16})
			if fRect.W >= 4 {
				clrRect := layout.Rect{X: fRect.X + fRect.W - 2, Y: fRect.Y, W: 2, H: 1}
				c.DrawText(clrRect.X, clrRect.Y, 2, uiGlyph(ctx, "× ", "x "), tcell.StyleDefault.Foreground(th.TextMuted).Background(fBG))
				m.hits.Add(render.HitTarget{Rect: clrRect, Kind: render.HitButton, ID: m.btnID("rail_filter_clear"), ZIndex: 18})
			}
			y++
		} else {
			m.railFilterFocus = false
		}
	}

	listRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: max(0, bottomY-y)}
	if listRect.H <= 0 {
		return
	}
	list := m.filteredRailRoster()
	if len(list) == 0 {
		msg := "Press + or /add to invite"
		if m.railFilter != "" {
			msg = "No matching members"
		}
		c.DrawTextEllipsis(listRect.X+2, listRect.Y+min(1, listRect.H-1), max(1, listRect.W-3), msg, th.MutedStyle())
		return
	}

	// Compact 2-line cards + 1 blank breathing row (stride = 3), degrading to 1-line on very short heights.
	cardStride := 3
	contentH := 2
	if listRect.H < 3 {
		cardStride = 1
		contentH = 1
	}
	totalH := len(list) * cardStride
	if cardStride == 3 && len(list) > 0 {
		totalH-- // trim trailing breathing row after last card
	}
	overflow := totalH > listRect.H
	viewH := listRect.H
	if overflow && listRect.H >= 3 {
		viewH = listRect.H - 1
	}
	cardW := listRect.W
	if overflow && listRect.W > 2 {
		cardW = listRect.W - 1
	}
	m.railTotalH = totalH
	m.railViewH = viewH
	maxScroll := max(0, totalH-viewH)
	m.railListScroll = max(0, min(m.railListScroll, maxScroll))

	selIdx := m.memberList.Selection
	if selIdx < 0 || selIdx >= len(list) {
		selIdx = 0
		m.memberList.Selection = 0
	}
	if m.ensureMemberVisible {
		selTop := selIdx * cardStride
		if selTop < m.railListScroll {
			m.railListScroll = selTop
		} else if selTop+contentH > m.railListScroll+viewH {
			m.railListScroll = max(0, selTop+contentH-viewH)
		}
		m.railListScroll = max(0, min(m.railListScroll, maxScroll))
		m.ensureMemberVisible = false
	}

	visibleCards := 0
	for i, row := range list {
		cy := listRect.Y + i*cardStride - m.railListScroll
		if cy+contentH <= listRect.Y || cy >= listRect.Y+viewH {
			continue
		}
		visibleCards++
		topY := max(listRect.Y, cy)
		visH := min(cy+contentH, listRect.Y+viewH) - topY
		if visH <= 0 {
			continue
		}
		visRect := layout.Rect{X: listRect.X, Y: topY, W: cardW, H: visH}
		cardRect := layout.Rect{X: listRect.X, Y: cy, W: cardW, H: contentH}
		isSel := m.focus == focusMembers && i == selIdx
		hovered := ctx.HasHover && visRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderUnifiedMemberCard(c.Sub(visRect), cardRect, visRect, row, i, isSel, hovered, th, ctx)
	}

	if overflow && listRect.W > 2 && viewH > 0 {
		sbRect := layout.Rect{X: listRect.X + listRect.W - 1, Y: listRect.Y, W: 1, H: viewH}
		m.railScrollbarRect = sbRect
		c.DrawScrollbar(sbRect, totalH, viewH, m.railListScroll,
			tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0),
			tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0),
		)
		m.hits.Add(render.HitTarget{Rect: sbRect, Kind: render.HitScrollTrack, ID: m.btnID("rail_scroll"), ZIndex: 20})
	}
	if overflow && viewH < listRect.H {
		moreY := listRect.Y + listRect.H - 1
		hiddenN := max(1, len(list)-visibleCards)
		lbl := fmt.Sprintf("+%d more %s", hiddenN, uiGlyph(ctx, "▸", ">"))
		mw := c.DrawTextEllipsis(listRect.X+2, moreY, max(1, listRect.W-3), lbl, th.AccentStyle().Bold(true))
		if mw > 0 {
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: listRect.X + 2, Y: moreY, W: mw, H: 1},
				Kind:   render.HitButton,
				ID:     m.btnID("rail_more"),
				ZIndex: 18,
			})
		}
	}
}

func (m *Model) renderUnifiedMemberCard(c *render.Canvas, rect, visRect layout.Rect, row rosterRow, idx int, selected, hovered bool, th theme.Theme, ctx pane.Context) {
	mem := row.member
	bg := th.Surface0
	st := th.PanelStyle()
	switch {
	case selected:
		bg = th.SurfaceAccent
		st = th.SelectionStyle()
	case hovered:
		bg = th.Surface2
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	case row.needsAttention():
		bg = cardTintBG(th)
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	}
	c.Fill(visRect, ' ', st)

	dotColor, statusLbl := rosterSemanticStatus(row, th)
	if row.needsAttention() || selected {
		barCol := dotColor
		if selected && !row.needsAttention() {
			barCol = th.Accent
		}
		barCh := uiRune(ctx, '▎', '|')
		for ry := visRect.Y; ry < visRect.Y+visRect.H; ry++ {
			c.SetCell(rect.X, ry, barCh, tcell.StyleDefault.Foreground(barCol).Background(bg).Bold(selected))
		}
	}

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	row0Visible := rect.Y >= visRect.Y && rect.Y < visRect.Y+visRect.H

	// Row 0 right slot: hover reveals subtle [⋯] action trigger (no accidental × remove!),
	// resting state shows right-aligned semantic status (+ live elapsed time when busy).
	menuLbl := " " + uiGlyph(ctx, "⋯", "...") + " "
	mw := render.MeasureWidth(menuLbl)
	if hovered && row0Visible && endX-mw > x+6 {
		mx := endX - mw
		mRect := layout.Rect{X: mx, Y: rect.Y, W: mw, H: 1}
		mBG := bg
		if ctx.HasHover && mRect.Contains(ctx.HoverX, ctx.HoverY) {
			mBG = th.SurfaceAccent
		}
		c.DrawText(mx, rect.Y, mw, menuLbl, tcell.StyleDefault.Foreground(th.TextPrimary).Background(mBG).Bold(true))
		m.hits.Add(render.HitTarget{
			Rect:   mRect,
			Kind:   render.HitButton,
			ID:     fmt.Sprintf("%s:memmenu:%d", m.paneUID, idx),
			Index:  idx,
			Data:   memberHitAction{kind: "menu", member: mem},
			ZIndex: 20,
		})
		endX = mx - 1
	} else if row0Visible {
		rightStat := statusLbl
		if !row.started.IsZero() && !strings.EqualFold(row.status, "permission") {
			if el := formatLiveElapsed(row.started, m.lastNow); el != "" {
				rightStat += " " + el
			}
		}
		sw := render.MeasureWidth(rightStat)
		if sw > 0 && endX-sw > x+6 {
			statSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			if row.needsAttention() {
				statSt = tcell.StyleDefault.Foreground(dotColor).Background(bg).Bold(strings.EqualFold(row.status, "permission"))
			}
			c.DrawText(endX-sw, rect.Y, sw, rightStat, statSt)
			endX -= sw + 1
		}
	}

	// Row 0 left: semantic status glyph + @alias (+ ★ admin).
	dotGlyph := uiGlyph(ctx, "● ", "* ")
	if strings.EqualFold(row.status, "permission") {
		dotGlyph = uiGlyph(ctx, "⚠ ", "! ")
	} else if statusLbl == "offline" {
		dotGlyph = uiGlyph(ctx, "○ ", "o ")
	}
	x += c.DrawText(x, rect.Y, max(0, endX-x), dotGlyph, tcell.StyleDefault.Foreground(dotColor).Background(bg).Bold(row.needsAttention()))

	aliasCol := m.aliasColor(mem.Alias, "agent", th)
	if statusLbl == "offline" && !selected {
		aliasCol = th.TextSecondary
	}
	aliasSt := tcell.StyleDefault.Foreground(aliasCol).Background(bg).Bold(true)
	if selected {
		aliasSt = st.Bold(true)
	}
	lbl := "@" + mem.Alias
	if mem.Admin {
		lbl += " " + uiGlyph(ctx, "★", "*")
	}
	if x < endX {
		c.DrawTextEllipsis(x, rect.Y, endX-x, lbl, aliasSt)
	}

	// Row 1: compact metadata line (model · effort · role · tokens · bg · wt) with zero duplication.
	if rect.H >= 2 {
		var meta []string
		mdl := effectiveMemberModel(mem)
		if mdl == "" {
			if mem.AgentID != "" && !strings.EqualFold(mem.AgentID, mem.Alias) {
				mdl = mem.AgentID
			} else if mem.DisplayName != "" && !strings.EqualFold(mem.DisplayName, mem.Alias) {
				mdl = mem.DisplayName
			}
		}
		if mdl != "" {
			meta = append(meta, mdl)
		}
		if eff := shortEffortBadge(mem.EffectiveEffort, mem.ReasoningEffort); eff != "" {
			meta = append(meta, eff)
		}
		if role := strings.TrimSpace(mem.Role); role != "" {
			meta = append(meta, role)
		}
		if tot := mem.InputTokens + mem.OutputTokens; tot > 0 {
			meta = append(meta, formatCompactTokens(tot))
		}
		if mem.Hidden || mem.ManagedHidden {
			meta = append(meta, "bg")
		}
		if mem.WorktreeMode == "worktree" {
			meta = append(meta, "wt")
		}
		if len(meta) == 0 {
			meta = append(meta, mem.AgentID)
		}
		c.DrawTextEllipsis(rect.X+3, rect.Y+1, max(1, rect.W-4), strings.Join(meta, " · "), tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	}

	m.hits.Add(render.HitTarget{
		Rect:   visRect,
		Kind:   render.HitSidebarItem,
		ID:     fmt.Sprintf("%s:mem:%d", m.paneUID, idx),
		Index:  idx,
		Data:   memberHitAction{kind: "open", member: mem},
		ZIndex: 14,
	})
}

func rosterSemanticStatus(row rosterRow, th theme.Theme) (tcell.Color, string) {
	mem := row.member
	st := strings.ToLower(strings.TrimSpace(row.status))
	switch st {
	case "permission", "waiting":
		return th.Warning, "perm"
	case "working", "busy", "running", "thinking":
		if mem.Tool != "" {
			return th.Info, mem.Tool
		}
		return th.Info, "working"
	case "queued", "delivering":
		return th.Info, st
	case "error":
		return th.Error, "error"
	case "offline", "":
		if strings.TrimSpace(mem.PaneUID) == "" {
			return th.TextMuted, "offline"
		}
		return th.Success, "ready"
	default:
		return th.Success, "ready"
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
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}
