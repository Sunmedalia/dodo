package tui

import (
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

func (c *groupController) drawGroupManageTab(r core.Rect, v *groupPaneView, g group.Group, rows []groupMemberRow, focused bool) {
	a := c.a
	listTop := r.Y + 1
	availH := r.H - 2
	if availH <= 0 {
		return
	}
	// Filter input row.
	filterRect := core.Rect{X: r.X + 1, Y: listTop, W: r.W - 1, H: 1}
	filterFocused := focused && v != nil && v.railFilterFocus && a.modal == nil && a.formModal == nil
	filterBG := a.styles.Surface
	if v != nil && v.railFilterFocus {
		filterBG = a.styles.Raised
	}
	a.fill(filterRect, filterBG)
	prefix := "⌕ "
	if a.ascii {
		prefix = "/ "
	}
	px := filterRect.X + 1
	pw := a.put(px, filterRect.Y, max(0, filterRect.W-2), prefix, filterBG.Foreground(a.palette.Muted))
	textX := px + pw
	rightEnd := filterRect.X + filterRect.W - 1
	query := ""
	if v != nil {
		query = string(v.railFilter)
	}
	if query != "" && rightEnd-textX >= 4 {
		clearLbl := " × "
		if a.ascii {
			clearLbl = " x "
		}
		cw := displayWidth(clearLbl)
		cx := rightEnd - cw
		a.put(cx, filterRect.Y, cw, clearLbl, filterBG.Foreground(a.palette.Muted))
		a.registerClick(core.Rect{X: cx, Y: filterRect.Y, W: cw, H: 1}, func() {
			v.railFilter = nil
			v.railScroll = 0
			v.railSelected = 0
			v.railFilterFocus = true
		})
		rightEnd = cx
	}
	a.registerClick(core.Rect{X: filterRect.X, Y: filterRect.Y, W: max(0, rightEnd-filterRect.X), H: 1}, func() {
		if v != nil {
			v.railFilterFocus = true
			a.focus = FocusGroupInput
			a.termUI.syncTerminalFocus()
		}
	})
	textAvail := max(0, rightEnd-textX)
	if query == "" {
		ph := "Filter members…"
		if a.ascii {
			ph = "Filter..."
		}
		a.put(textX, filterRect.Y, textAvail, a.fit(ph, textAvail), filterBG.Foreground(a.palette.Muted))
		if filterFocused && a.screen != nil && textAvail > 0 {
			a.screen.ShowCursor(textX, filterRect.Y)
		}
	} else {
		shown := query
		for displayWidth(shown) > textAvail && len(shown) > 0 {
			rs := []rune(shown)
			shown = string(rs[1:])
		}
		nw := a.put(textX, filterRect.Y, textAvail, shown, filterBG.Foreground(a.palette.FG))
		if filterFocused && a.screen != nil {
			a.screen.ShowCursor(min(rightEnd-1, textX+nw), filterRect.Y)
		}
	}

	cardsTop := listTop + 1
	cardsH := availH - 1
	if cardsH <= 0 {
		return
	}
	if offline, visible := countOfflineGroupMembers(rows), countVisibleGroupMembers(rows); (offline > 0 || visible > 0 || a.groupWaking[g.ID]) && cardsH >= 4 {
		if c.drawGroupBulkBanner(r.X+1, cardsTop, r.W-1, g.ID, offline, visible) {
			cardsTop++
			cardsH--
		}
	}
	filtered := c.filterGroupMembers(rows, query)
	if v != nil {
		v.railRows = rows
		if len(filtered) == 0 {
			v.railSelected = 0
		} else {
			v.railSelected = max(0, min(len(filtered)-1, v.railSelected))
		}
	}
	if len(filtered) == 0 {
		if v != nil {
			v.railTotalH, v.railViewH, v.railScroll = 0, cardsH, 0
		}
		msgY := cardsTop + max(0, (cardsH-2)/3)
		msg := "No matching members"
		if len(rows) == 0 {
			msg = "No agents yet"
		}
		a.put(r.X+2, msgY, r.W-3, a.fit(msg, r.W-3), a.styles.Muted)
		if msgY+1 < cardsTop+cardsH {
			w := a.put(r.X+2, msgY+1, r.W-3, "+ Add member", a.styles.Accent)
			a.registerClick(core.Rect{X: r.X + 2, Y: msgY + 1, W: w, H: 1}, func() { a.modalCtrl.openGroupAddMemberModal(g.ID) })
		}
		return
	}

	cardH, step := 3, 4
	if cardsH <= 2 {
		cardH, step = 2, 2
	}
	// Reveal only on keyboard navigation so a wheel or scrollbar drag
	// can still move away from the selection.
	if v != nil && v.railReveal {
		top := v.railSelected * step
		v.railScroll = max(top+cardH-cardsH, min(top, v.railScroll))
		v.railReveal = false
	}
	totalH := len(filtered)*step - (step - cardH)
	overflow := totalH > cardsH
	cardFillW := r.W - 1
	cardW := r.W - 3
	scroll := 0
	if overflow {
		maxScroll := max(0, totalH-cardsH)
		if v != nil {
			v.railScroll = max(0, min(maxScroll, v.railScroll))
			scroll = v.railScroll
		}
		cardFillW = r.W - 2
		cardW = r.W - 4
	} else if v != nil {
		v.railScroll = 0
	}
	if v != nil {
		v.railTotalH = totalH
		v.railViewH = cardsH
	}

	clipBottom := cardsTop + cardsH
	for i, m := range filtered {
		y := cardsTop + i*step - scroll
		if y+cardH <= cardsTop {
			continue
		}
		if y >= clipBottom {
			break
		}
		selected := v != nil && v.railFilterFocus && i == v.railSelected
		c.drawGroupManageCard(r.X+1, y, cardFillW, cardW, cardH, cardsTop, clipBottom, g.ID, m, selected)
	}
	if overflow && v != nil {
		a.drawInteractiveScrollbar(r.X+r.W-1, cardsTop, cardsH, totalH, scroll, cardsH, func(top int) {
			v.railScroll = max(0, min(totalH-cardsH, top))
		})
	}
}

func (c *groupController) drawGroupManageCard(fillX, y, fillW, cardW, cardH, clipTop, clipBottom int, id string, m groupMemberRow, selected bool) {
	a := c.a
	visTop := max(y, clipTop)
	visBot := min(y+cardH, clipBottom)
	if visBot <= visTop || cardW <= 0 {
		return
	}
	glyph, col := c.groupMemberGlyph(m.Status)
	cardBg := a.styles.Base
	if selected {
		cardBg = a.styles.Raised
		a.fill(core.Rect{X: fillX, Y: visTop, W: fillW, H: visBot - visTop}, cardBg)
	} else if m.needsAttention() {
		cardBg = a.styles.Surface
		a.fill(core.Rect{X: fillX, Y: visTop, W: fillW, H: visBot - visTop}, cardBg)
	}
	if m.needsAttention() || selected {
		bar := "▎"
		if a.ascii {
			bar = "|"
		}
		barCol := col
		if selected && !m.needsAttention() {
			barCol = a.palette.Accent
		}
		for ry := visTop; ry < visBot; ry++ {
			a.put(fillX, ry, 1, bar, cardBg.Foreground(barCol))
		}
	}

	cardX := fillX + 1
	visRect := core.Rect{X: fillX, Y: visTop, W: fillW, H: visBot - visTop}
	// Clicking or right-clicking the card body opens the member menu.
	a.registerClick(visRect, func() { a.modalCtrl.openGroupMemberMenu(visRect, id, m.Member) })
	a.registerRightClick(visRect, func() { a.modalCtrl.openGroupMemberMenu(visRect, id, m.Member) })

	online := m.Status != "offline" && m.PaneRef != ""
	// Row 0: glyph + @alias + optional agentId + right-aligned semantic status.
	if y >= clipTop && y < clipBottom {
		status := m.statusText()
		if online && m.Hidden {
			status += "·bg"
		}
		statusSt := cardBg.Foreground(a.palette.Muted)
		switch m.Status {
		case group.DispatchPermission:
			statusSt = cardBg.Foreground(a.palette.Warning).Bold(true)
		case group.DispatchWorking, group.DispatchDelivering:
			statusSt = cardBg.Foreground(a.palette.Info)
		case "error", "offline":
			statusSt = cardBg.Foreground(a.palette.Danger)
		default:
			if online {
				statusSt = cardBg.Foreground(a.palette.Success)
			}
		}
		sw := displayWidth(status)
		aliasEnd := cardX + cardW
		if cardW >= sw+8 {
			sx := cardX + cardW - sw
			a.put(sx, y, sw, status, statusSt)
			aliasEnd = sx - 1
		}
		a.put(cardX, y, 2, glyph, cardBg.Foreground(col))
		aliasAvail := max(1, aliasEnd-(cardX+2))
		aw := a.put(cardX+2, y, aliasAvail, a.fit("@"+m.Alias, aliasAvail), cardBg.Foreground(c.groupAliasColor(m.Alias)).Bold(true))
		badgeX := cardX + 2 + aw + 1
		if m.Admin {
			badge := "★"
			if a.ascii {
				badge = "*"
			}
			bw := displayWidth(badge)
			if badgeX+bw <= aliasEnd {
				a.put(badgeX, y, bw, badge, cardBg.Foreground(a.palette.Accent).Bold(true))
				badgeX += bw + 1
			}
		}
		if m.AgentID != "" && !strings.EqualFold(m.Alias, m.AgentID) {
			tagAvail := aliasEnd - badgeX
			if tagAvail >= len(m.AgentID) {
				a.put(badgeX, y, tagAvail, m.AgentID, cardBg.Foreground(a.palette.Muted))
			}
		}
	}

	// Row 1 (3-row card): model + effort (+ role if space).
	actionRow := y + 1
	if cardH >= 3 {
		modelRow := y + 1
		actionRow = y + 2
		if modelRow >= clipTop && modelRow < clipBottom {
			innerX := cardX + 2
			innerW := max(0, cardW-2)
			c.drawGroupMemberModelRow(innerX, modelRow, innerW, cardBg, m)
		}
	}

	// Action row: Open/Reopen + optional Hide + Edit + Remove.
	if actionRow >= clipTop && actionRow < clipBottom {
		type actBtn struct {
			label string
			style tcell.Style
			fn    func()
		}
		var btns []actBtn
		if online {
			btns = append(btns, actBtn{"Open", cardBg.Foreground(a.palette.Accent).Bold(true), func() { c.jumpToGroupMember(m.Member) }})
			if !m.Hidden {
				btns = append(btns, actBtn{"Hide", cardBg.Foreground(a.palette.FG), func() { c.hideGroupSession(a.workspaceQueryPort().WorkerPaneID(m.PaneUID), id) }})
			}
		} else {
			btns = append(btns, actBtn{"Reopen", cardBg.Foreground(a.palette.Accent).Bold(true), func() { c.reopenGroupMember(m.Member, true) }})
		}
		btns = append(btns,
			actBtn{"Edit", cardBg.Foreground(a.palette.FG), func() { c.editGroupMember(m.Member) }},
			actBtn{"Remove", cardBg.Foreground(a.palette.Danger), func() { a.modalCtrl.confirmRemoveGroupTarget(id, m.Member) }},
		)
		gap := 2
		totalW := 0
		for i, b := range btns {
			totalW += displayWidth(b.label)
			if i > 0 {
				totalW += gap
			}
		}
		innerX := cardX + 2
		innerW := max(0, cardW-2)
		if totalW > innerW {
			gap = 1
		}
		bx := innerX
		bEnd := innerX + innerW
		for _, b := range btns {
			lw := displayWidth(b.label)
			if bx+lw > bEnd {
				break
			}
			a.put(bx, actionRow, lw, b.label, b.style)
			a.registerClick(core.Rect{X: bx, Y: actionRow, W: lw, H: 1}, b.fn)
			bx += lw + gap
		}
	}
}

func (c *groupController) drawGroupMemberModelRow(innerX, y, innerW int, cardBg tcell.Style, m groupMemberRow) {
	a := c.a
	if innerW <= 0 {
		return
	}
	modelStr := m.effectiveModel()
	modelSt := cardBg.Foreground(a.palette.FG)
	if modelStr == "" {
		modelStr = "default"
		modelSt = cardBg.Foreground(a.palette.Muted)
	}
	explicitEffort := m.effectiveEffort() != ""
	effortStr, effortSt := c.memberEffortBadge(m, cardBg, innerW < 23)
	effortW := displayWidth(effortStr)

	if !explicitEffort && effortW > 0 {
		// Only show implicit default effort if it doesn't force needless truncation
		// of the model name (or show compact "def" when the model tail fits).
		if displayWidth(modelStr)+1+effortW > innerW {
			compactStr, compactSt := c.memberEffortBadge(m, cardBg, true)
			cw := displayWidth(compactStr)
			tail := modelStr
			if idx := strings.LastIndex(modelStr, "/"); idx >= 0 && idx+1 < len(modelStr) {
				tail = modelStr[idx+1:]
			}
			if cw > 0 && displayWidth(tail)+1+cw <= innerW {
				effortStr, effortSt, effortW = compactStr, compactSt, cw
			} else {
				effortStr, effortW = "", 0
			}
		}
	}

	modelAvail := innerW
	if effortW > 0 && innerW > effortW+4 {
		ex := innerX + innerW - effortW
		a.put(ex, y, effortW, effortStr, effortSt)
		modelAvail = innerW - effortW - 1
	} else if effortW > 0 && innerW >= effortW && m.effectiveModel() == "" {
		ex := innerX + innerW - effortW
		a.put(ex, y, effortW, effortStr, effortSt)
		modelAvail = 0
	}
	if modelAvail > 0 {
		a.put(innerX, y, modelAvail, fitMemberModel(modelStr, modelAvail, a.ascii), modelSt)
	}
}

func (c *groupController) drawGroupMemberCard(fillX, y, fillW, cardW, cardH, clipTop, clipBottom int, id string, m groupMemberRow) {
	a := c.a
	visTop := max(y, clipTop)
	visBot := min(y+cardH, clipBottom)
	if visBot <= visTop || cardW <= 0 {
		return
	}
	glyph, col := c.groupMemberGlyph(m.Status)
	cardBg := a.styles.Base
	if m.needsAttention() {
		cardBg = a.styles.Surface
		a.fill(core.Rect{X: fillX, Y: visTop, W: fillW, H: visBot - visTop}, cardBg)
		bar := "▎"
		if a.ascii {
			bar = "|"
		}
		for ry := visTop; ry < visBot; ry++ {
			a.put(fillX, ry, 1, bar, cardBg.Foreground(col))
		}
	}

	cardX := fillX + 1
	// Register card hit first so the remove button on row 0 wins.
	c.groupMemberHit(core.Rect{X: fillX, Y: visTop, W: fillW, H: visBot - visTop}, id, m.Member)

	// Row 0: status glyph + @alias + optional agent ID + remove button.
	if y >= clipTop && y < clipBottom {
		rmLabel := " × "
		if a.ascii {
			rmLabel = "[x]"
		}
		rmW := displayWidth(rmLabel)
		rmX := cardX + cardW - rmW
		a.put(cardX, y, 2, glyph, cardBg.Foreground(col))
		aliasAvail := max(1, rmX-(cardX+2)-1)
		aliasStr := "@" + m.Alias
		drawnAlias := a.fit(aliasStr, aliasAvail)
		aw := a.put(cardX+2, y, aliasAvail, drawnAlias, cardBg.Foreground(c.groupAliasColor(m.Alias)).Bold(true))
		badgeX := cardX + 2 + aw + 1
		if m.Admin {
			badge := "★"
			if a.ascii {
				badge = "*"
			}
			bw := displayWidth(badge)
			if badgeX+bw <= rmX {
				a.put(badgeX, y, bw, badge, cardBg.Foreground(a.palette.Accent).Bold(true))
				badgeX += bw + 1
			}
		}
		if m.AgentID != "" && !strings.EqualFold(m.Alias, m.AgentID) {
			tagAvail := rmX - badgeX
			if tagAvail >= len(m.AgentID) {
				a.put(badgeX, y, tagAvail, m.AgentID, cardBg.Foreground(a.palette.Muted))
			}
		}
		btn := core.Rect{X: rmX, Y: y, W: rmW, H: 1}
		a.put(btn.X, btn.Y, btn.W, rmLabel, cardBg.Foreground(a.palette.Muted))
		a.registerClick(btn, func() { a.modalCtrl.confirmRemoveGroupTarget(id, m.Member) })
	}

	// Row 1 (3-row card): model + right-aligned thinking intensity badge.
	statusRow := y + 1
	if cardH >= 3 {
		modelRow := y + 1
		statusRow = y + 2
		if modelRow >= clipTop && modelRow < clipBottom {
			innerX := cardX + 2
			innerW := max(0, cardW-2)
			c.drawGroupMemberModelRow(innerX, modelRow, innerW, cardBg, m)
		}
	}

	// Status row: status + optional role/bg/wt + right-aligned elapsed time.
	if statusRow >= clipTop && statusRow < clipBottom {
		innerX := cardX + 2
		innerW := max(0, cardW-2)
		if !m.started.IsZero() && m.Status != group.DispatchPermission {
			d := max(time.Duration(0), time.Since(m.started)).Truncate(time.Second).String()
			if innerW > len(d)+2 {
				a.put(innerX+innerW-len(d), statusRow, len(d), d, cardBg.Foreground(a.palette.Muted))
				innerW -= len(d) + 1
			}
		}
		st := cardBg.Foreground(a.palette.Muted)
		if m.needsAttention() {
			st = cardBg.Foreground(col)
			if m.Status == group.DispatchPermission {
				st = st.Bold(true)
			}
		}
		statusText := m.statusText()
		sw := a.put(innerX, statusRow, innerW, a.fit(statusText, innerW), st)
		remX := innerX + sw
		remW := innerW - sw
		if remW > 3 {
			var tags []string
			if m.Admin {
				tags = append(tags, "admin")
			}
			if role := strings.TrimSpace(m.Role); role != "" {
				tags = append(tags, role)
			}
			if total := m.InputTokens + m.OutputTokens; total > 0 {
				tags = append(tags, formatCompactTokens(total)+" tok")
			}
			if m.Hidden {
				tags = append(tags, "bg")
			}
			if m.WorktreeMode == group.WorktreeIsolated {
				tags = append(tags, "wt")
			}
			if len(tags) > 0 {
				extra := a.dotSep() + strings.Join(tags, a.dotSep())
				a.put(remX, statusRow, remW, a.fit(extra, remW), cardBg.Foreground(a.palette.Muted))
			}
		}
	}
}
