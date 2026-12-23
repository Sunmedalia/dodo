package tui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

type groupMemberRow struct {
	group.Member
	started time.Time
}

func memberPriority(status string) int {
	switch status {
	case group.DispatchPermission:
		return 0
	case group.DispatchWorking, group.DispatchDelivering:
		return 1
	case group.DispatchQueued:
		return 2
	case "error":
		return 3
	default:
		return 4
	}
}

func (m groupMemberRow) needsAttention() bool { return memberPriority(m.Status) < 4 }

// Keep group-wide pane presence separate from the elapsed time of a
// dispatch in the current view. One member can have several queued turns.
func groupRoster(members []group.Member, active []group.Dispatch) []groupMemberRow {
	current := make(map[string]group.Dispatch)
	for _, d := range active {
		if prev, ok := current[d.MemberID]; !ok || memberPriority(d.Status) < memberPriority(prev.Status) {
			current[d.MemberID] = d
		}
	}
	rows := make([]groupMemberRow, 0, len(members))
	for _, m := range members {
		row := groupMemberRow{Member: m}
		// A queued turn in the focused round can be blocked by approval in another.
		if d, ok := current[m.ID]; ok && m.Status != group.DispatchPermission {
			row.Status, row.started = d.Status, d.StartedAt
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return memberPriority(rows[i].Status) < memberPriority(rows[j].Status)
	})
	return rows
}

func (m groupMemberRow) statusText() string {
	switch m.Status {
	case group.DispatchPermission:
		return "Needs approval"
	case group.DispatchWorking:
		if m.Tool != "" {
			return m.Tool
		}
		return "Working"
	case group.DispatchDelivering:
		return "Delivering"
	case group.DispatchQueued:
		return "Queued"
	case "error":
		return "Error"
	case "offline":
		return "Offline"
	default:
		return "Idle"
	}
}

func (m groupMemberRow) effectiveModel() string {
	if s := strings.TrimSpace(m.EffectiveModel); s != "" {
		return s
	}
	return strings.TrimSpace(m.ModelOverride)
}

func (m groupMemberRow) effectiveEffort() string {
	if s := strings.TrimSpace(m.EffectiveEffort); s != "" {
		return s
	}
	return strings.TrimSpace(m.ReasoningEffort)
}

func fitMemberModel(model string, maxW int, ascii bool) string {
	if maxW <= 0 || model == "" {
		return ""
	}
	if displayWidth(model) <= maxW {
		return model
	}
	if idx := strings.LastIndex(model, "/"); idx >= 0 && idx+1 < len(model) {
		tail := model[idx+1:]
		prefix := "…/"
		if ascii {
			prefix = ".../"
		}
		if displayWidth(prefix+tail) <= maxW {
			return prefix + tail
		}
		if displayWidth(tail) <= maxW {
			return tail
		}
		return fitLabelASCII(tail, maxW, ascii)
	}
	return fitLabelASCII(model, maxW, ascii)
}

func (a *App) memberEffortBadge(m groupMemberRow, base tcell.Style, compact bool) (string, tcell.Style) {
	effort := strings.ToLower(m.effectiveEffort())
	if effort == "" {
		if _, levels := core.GroupLaunchOptions(m.AgentID); len(levels) > 0 && !compact {
			label := "◇ default"
			if a.ascii {
				label = "default"
			}
			return label, base.Foreground(a.palette.Muted)
		}
		return "", base.Foreground(a.palette.Muted)
	}
	label := effort
	if compact {
		switch label {
		case "medium":
			label = "med"
		case "minimal":
			label = "min"
		case "default":
			label = "def"
		}
	}
	switch effort {
	case "max", "xhigh", "ultra", "persistent":
		if !a.ascii {
			label = "◆ " + label
		}
		return label, base.Foreground(a.palette.Accent).Bold(true)
	case "high":
		if !a.ascii {
			label = "◆ " + label
		}
		return label, base.Foreground(a.palette.Accent)
	case "medium", "on", "auto":
		if !a.ascii {
			label = "◇ " + label
		}
		return label, base.Foreground(a.palette.Info)
	case "low", "minimal", "off", "none":
		if !a.ascii {
			label = "◇ " + label
		}
		return label, base.Foreground(a.palette.Muted)
	default:
		if !a.ascii {
			label = "◇ " + label
		}
		return label, base.Foreground(a.palette.Info)
	}
}

func countOfflineGroupMembers(rows []groupMemberRow) int {
	n := 0
	for _, m := range rows {
		if m.Status == "offline" || m.PaneRef == "" {
			n++
		}
	}
	return n
}

func countVisibleGroupMembers(rows []groupMemberRow) int {
	n := 0
	for _, m := range rows {
		if m.Status != "offline" && m.PaneRef != "" && !m.Hidden {
			n++
		}
	}
	return n
}

func (a *App) drawGroupBulkBanner(x, y, w int, groupID string, offlineCount, visibleCount int) bool {
	waking := a.groupWaking[groupID]
	showWake := offlineCount > 0 || waking
	showHide := visibleCount > 0
	if w <= 0 || (!showWake && !showHide) {
		return false
	}

	wakeLabel := func(full bool) string {
		if waking {
			if a.ascii {
				return fmt.Sprintf(" %s Waking... ", spinnerGlyph(a.animFrame, a.ascii))
			}
			return fmt.Sprintf(" %s Waking… ", spinnerGlyph(a.animFrame, a.ascii))
		}
		mark := "⚡"
		if a.ascii {
			mark = "*"
		}
		if full {
			return fmt.Sprintf(" %s Wake all (%d) ", mark, offlineCount)
		}
		return fmt.Sprintf(" %s Wake %d ", mark, offlineCount)
	}
	hideLabel := func(full bool) string {
		mark := "◌"
		if a.ascii {
			mark = "-"
		}
		if full {
			return fmt.Sprintf(" %s Hide all (%d) ", mark, visibleCount)
		}
		return fmt.Sprintf(" Hide %d ", visibleCount)
	}

	if showWake && !showHide {
		r := core.Rect{X: x, Y: y, W: w, H: 1}
		st := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		a.fill(r, st)
		a.put(x+1, y, max(0, w-2), a.fit(wakeLabel(true), max(0, w-2)), st)
		a.registerClick(r, func() { a.wakeGroupMembers(groupID, nil) })
		return true
	}
	if showHide && !showWake {
		r := core.Rect{X: x, Y: y, W: w, H: 1}
		st := a.styles.Raised.Foreground(a.palette.Info).Bold(true)
		a.fill(r, st)
		a.put(x+1, y, max(0, w-2), a.fit(hideLabel(true), max(0, w-2)), st)
		a.registerClick(r, func() { a.hideGroupMembers(groupID, nil) })
		return true
	}

	// Both Wake and Hide apply: split into two side-by-side buttons with a 1-cell gap.
	a.fill(core.Rect{X: x, Y: y, W: w, H: 1}, a.styles.Surface)
	if w < 10 {
		r := core.Rect{X: x, Y: y, W: w, H: 1}
		st := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		a.fill(r, st)
		a.put(x, y, w, a.fit(wakeLabel(false), w), st)
		a.registerClick(r, func() { a.wakeGroupMembers(groupID, nil) })
		return true
	}
	leftW := (w - 1) / 2
	rightW := w - 1 - leftW
	leftR := core.Rect{X: x, Y: y, W: leftW, H: 1}
	rightR := core.Rect{X: x + leftW + 1, Y: y, W: rightW, H: 1}
	wLbl := wakeLabel(false)
	if displayWidth(wakeLabel(true)) <= leftW {
		wLbl = wakeLabel(true)
	}
	hLbl := hideLabel(false)
	if displayWidth(hideLabel(true)) <= rightW {
		hLbl = hideLabel(true)
	}
	wakeSt := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	hideSt := a.styles.Raised.Foreground(a.palette.Info).Bold(true)
	a.fill(leftR, wakeSt)
	a.fill(rightR, hideSt)
	a.put(leftR.X, y, leftR.W, a.fit(wLbl, leftR.W), wakeSt)
	a.put(rightR.X, y, rightR.W, a.fit(hLbl, rightR.W), hideSt)
	a.registerClick(leftR, func() { a.wakeGroupMembers(groupID, nil) })
	a.registerClick(rightR, func() { a.hideGroupMembers(groupID, nil) })
	return true
}

func (a *App) openGroupMembers(id string) {
	members, err := a.mgr.GroupMembers(id)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	title := "Manage members"
	if eng, err := a.mgr.GroupEngine(); err == nil {
		if g, err := eng.Store().GetGroup(id); err == nil {
			title += " · #" + g.Name
		}
	}
	roster := groupRoster(members, nil)
	offlineCount := countOfflineGroupMembers(roster)
	visibleCount := countVisibleGroupMembers(roster)
	items := make([]ModalItem, 0, len(members)+1)
	for _, m := range roster {
		detail := m.AgentID
		if m.SkipHistory {
			detail += a.dotSep() + "history off"
		}
		if m.Admin {
			detail += a.dotSep() + "admin"
		}
		for _, s := range []string{m.effectiveModel(), m.effectiveEffort(), m.Role} {
			if s != "" {
				detail += a.dotSep() + s
			}
		}
		status := m.statusText()
		if m.Hidden {
			status += " · hidden"
		}
		var buttons []modalButton
		if m.PaneRef != "" && m.Status != "offline" {
			buttons = append(buttons, modalButton{label: "Open", action: func() { a.jumpToGroupMember(m.Member) }})
			if !m.Hidden {
				buttons = append(buttons, modalButton{label: "Hide", action: func() { a.hideGroupSession(a.mgr.WorkerPaneID(m.PaneUID), id) }})
			}
		} else {
			buttons = append(buttons, modalButton{label: "Reopen", action: func() { a.reopenGroupMember(m.Member, true) }})
		}
		buttons = append(buttons, modalButton{label: "Edit", action: func() { a.editGroupMember(m.Member) }}, modalButton{label: "Remove", danger: true, action: func() { a.confirmRemoveGroupTarget(id, m.Member) }})
		items = append(items, ModalItem{
			buttons: buttons, Label: "@" + m.Alias, Detail: detail,
			Badge: status, Value: m.Alias + " " + detail + " " + status,
			Action: func() { a.openGroupMemberMenu(core.Rect{}, id, m.Member) },
		})
	}
	items = append(items, ModalItem{Label: "+ Add", Action: func() { a.openGroupAddMemberModal(id) }})
	hintParts := []string{"Enter actions"}
	if offlineCount > 0 {
		hintParts = append(hintParts, fmt.Sprintf("Ctrl+W wake (%d)", offlineCount))
	}
	if visibleCount > 0 {
		hintParts = append(hintParts, fmt.Sprintf("Ctrl+H hide (%d)", visibleCount))
	}
	hintParts = append(hintParts, "Ctrl+N add", "Esc close")
	hint := strings.Join(hintParts, "   ")
	a.openModal(&Modal{mouseSelect: true, Wide: true, Title: fmt.Sprintf("%s (%d)", title, len(members)), Filterable: true, Items: items,
		Placeholder: "Find by name, role, model or status", Hint: hint,
		OnKey: func(_ *tcell.EventKey, name string) bool {
			if name == "ctrl+n" {
				a.openGroupAddMemberModal(id)
				return true
			}
			if name == "ctrl+w" && offlineCount > 0 {
				a.dismissAllModals()
				a.wakeGroupMembers(id, nil)
				return true
			}
			if name == "ctrl+h" && visibleCount > 0 {
				a.dismissAllModals()
				a.hideGroupMembers(id, nil)
				return true
			}
			return false
		}})
}

func (a *App) groupMemberHit(r core.Rect, id string, m group.Member) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	a.registerClick(r, func() { a.jumpToGroupMember(m) })
	a.registerRightClick(r, func() { a.openGroupMemberMenu(r, id, m) })
}

func (a *App) filterGroupMembers(rows []groupMemberRow, query string) []groupMemberRow {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return rows
	}
	out := make([]groupMemberRow, 0, len(rows))
	for _, m := range rows {
		hay := strings.ToLower(strings.Join([]string{
			m.Alias,
			m.AgentID,
			m.effectiveModel(),
			m.effectiveEffort(),
			m.Role,
			m.statusText(),
		}, " "))
		if m.Hidden {
			hay += " hidden bg"
		}
		if m.Admin {
			hay += " admin"
		}
		if strings.Contains(hay, q) {
			out = append(out, m)
		}
	}
	return out
}

func (a *App) drawGroupMembers(l groupLayout, v *groupPaneView, g group.Group, rows []groupMemberRow, focused bool) {
	if l.activity.H > 0 {
		a.drawGroupActivity(l.activity, g.ID, rows)
	}
	r := l.members
	if r.H == 0 {
		return
	}
	openManage := func() { a.openGroupManage(v) }
	actionsY := r.Y + r.H - 1
	button := func(x, y, maxX int, label string, style tcell.Style, fn func()) int {
		if x >= maxX {
			return x
		}
		w := a.put(x, y, maxX-x, label, style)
		if w > 0 {
			a.registerClick(core.Rect{X: x, Y: y, W: w, H: 1}, fn)
		}
		return x + w
	}

	if r.H == 1 {
		x := r.X + 1
		end := r.X + r.W - 1
		label := fmt.Sprintf("Members %d", len(rows))
		if r.W < 35 {
			label = "Members"
		}
		x = button(x, r.Y, end, label, a.styles.Base.Bold(true), func() { a.openGroupMembers(g.ID) }) + 2
		const actionsWidth = len("+ Add  Policy  Switch")
		actX := max(x, end-actionsWidth)
		if offline := countOfflineGroupMembers(rows); offline > 0 || a.groupWaking[g.ID] {
			wLabel := fmt.Sprintf("⚡ Wake %d", offline)
			if a.ascii {
				wLabel = fmt.Sprintf("* Wake %d", offline)
			}
			if a.groupWaking[g.ID] {
				wLabel = spinnerGlyph(a.animFrame, a.ascii) + " Waking…"
				if a.ascii {
					wLabel = spinnerGlyph(a.animFrame, a.ascii) + " Waking..."
				}
			}
			if x+displayWidth(wLabel)+2 <= actX {
				x = button(x, r.Y, actX-2, wLabel, a.styles.Accent.Bold(true), func() { a.wakeGroupMembers(g.ID, nil) }) + 2
			}
		}
		if visible := countVisibleGroupMembers(rows); visible > 0 {
			hLabel := fmt.Sprintf("Hide %d", visible)
			if x+displayWidth(hLabel)+2 <= actX {
				x = button(x, r.Y, actX-2, hLabel, a.styles.Info.Bold(true), func() { a.hideGroupMembers(g.ID, nil) }) + 2
			}
		}
		x = max(x, actX)
		for _, act := range []struct {
			label string
			style tcell.Style
			fn    func()
		}{
			{"+ Add", a.styles.Accent.Bold(true), func() { a.openGroupAddMemberModal(g.ID) }},
			{"Policy", a.styles.Muted, func() { a.openGroupPolicyModal(g.ID) }},
			{"Switch", a.styles.Muted, func() { a.openGroupSwitcherModal(v.paneID) }},
		} {
			if x+displayWidth(act.label) > end {
				break
			}
			x = button(x, actionsY, end, act.label, act.style, act.fn) + 2
		}
		return
	}

	// Wide right sidebar mode.
	a.drawLeftDivider(r, a.styles.Border)
	if r.H >= 5 {
		grip := "⋮"
		if a.ascii {
			grip = ":"
		}
		a.put(r.X, r.Y+r.H/2, 1, grip, a.styles.Muted)
	}

	// Header row with Members | Manage tabs and collapse button on one row.
	headerRect := core.Rect{X: r.X + 1, Y: r.Y, W: r.W - 1, H: 1}
	a.fill(headerRect, a.styles.Surface)
	collapseLabel := " ◨ "
	if a.ascii {
		collapseLabel = " > "
	}
	cw := displayWidth(collapseLabel)
	cx := r.X + r.W - cw
	a.put(cx, r.Y, cw, collapseLabel, a.styles.Surface.Foreground(a.palette.Muted))
	a.registerClick(core.Rect{X: cx, Y: r.Y, W: cw, H: 1}, func() { toggleGroupRail(v) })

	membersLabel := fmt.Sprintf(" Members %d ", len(rows))
	manageLabel := " Manage "
	if r.W < 26 {
		membersLabel = fmt.Sprintf("Members %d", len(rows))
		manageLabel = "Manage"
	}
	activeTab := groupRailTabMembers
	if v != nil {
		activeTab = v.railTab
	}
	membersSt := a.styles.Surface.Foreground(a.palette.Muted)
	manageSt := a.styles.Surface.Foreground(a.palette.Muted)
	if activeTab == groupRailTabMembers {
		membersSt = a.styles.ActiveTab
	} else {
		manageSt = a.styles.ActiveTab
	}
	hx := r.X + 1
	hx = button(hx, r.Y, cx, membersLabel, membersSt, func() {
		if v != nil {
			v.railTab = groupRailTabMembers
			v.railFilterFocus = false
			v.railScroll = 0
		}
	})
	if hx < cx {
		hx++
	}
	hx = button(hx, r.Y, cx, manageLabel, manageSt, func() {
		if v != nil {
			v.railTab = groupRailTabManage
			v.railScroll = 0
		}
	})

	permCount, activeCount := 0, 0
	for _, m := range rows {
		if m.Status == group.DispatchPermission {
			permCount++
		} else if m.needsAttention() {
			activeCount++
		}
	}
	if permCount > 0 {
		mark := "⚠"
		if a.ascii {
			mark = "!"
		}
		badge := fmt.Sprintf("%s%d", mark, permCount)
		bw := displayWidth(badge)
		if cx-hx >= bw+2 {
			a.put(cx-bw-1, r.Y, bw, badge, a.styles.Surface.Foreground(a.palette.Warning).Bold(true))
		}
	} else if activeCount > 0 {
		mark := "●"
		if a.ascii {
			mark = "*"
		}
		badge := fmt.Sprintf("%s%d", mark, activeCount)
		bw := displayWidth(badge)
		if cx-hx >= bw+2 {
			a.put(cx-bw-1, r.Y, bw, badge, a.styles.Surface.Foreground(a.palette.Info))
		}
	}

	// Footer action bar (Surface tint) with adaptive spacing so all 3 fit at min width 22.
	footerRect := core.Rect{X: r.X + 1, Y: actionsY, W: r.W - 1, H: 1}
	a.fill(footerRect, a.styles.Surface)
	gap := 2
	if r.W <= 23 {
		gap = 1
	} else if r.W >= 29 {
		gap = 3
	}
	actions := []struct {
		label string
		style tcell.Style
		fn    func()
	}{
		{"+ Add", a.styles.Surface.Foreground(a.palette.Accent).Bold(true), func() { a.openGroupAddMemberModal(g.ID) }},
		{"Policy", a.styles.Surface.Foreground(a.palette.Muted), func() { a.openGroupPolicyModal(g.ID) }},
		{"Switch", a.styles.Surface.Foreground(a.palette.Muted), func() { a.openGroupSwitcherModal(v.paneID) }},
	}
	totalActW := 0
	for i, act := range actions {
		totalActW += displayWidth(act.label)
		if i > 0 {
			totalActW += gap
		}
	}
	ax := r.X + 2
	if innerW := r.W - 3; innerW > totalActW {
		ax += (innerW - totalActW) / 2
	}
	aEnd := r.X + r.W - 1
	for _, act := range actions {
		if ax+displayWidth(act.label) > aEnd {
			break
		}
		ax = button(ax, actionsY, aEnd, act.label, act.style, act.fn) + gap
	}

	if activeTab == groupRailTabManage {
		a.drawGroupManageTab(r, v, g, rows, focused)
		return
	}

	// Member card list.
	listTop := r.Y + 1
	listH := r.H - 2
	if listH <= 0 {
		return
	}
	if offline, visible := countOfflineGroupMembers(rows), countVisibleGroupMembers(rows); (offline > 0 || visible > 0 || a.groupWaking[g.ID]) && listH >= 4 {
		if a.drawGroupBulkBanner(r.X+1, listTop, r.W-1, g.ID, offline, visible) {
			listTop++
			listH--
		}
	}
	if len(rows) == 0 {
		msgY := listTop + max(0, (listH-2)/3)
		a.put(r.X+2, msgY, r.W-3, a.fit("No agents yet", r.W-3), a.styles.Muted)
		if msgY+1 < listTop+listH {
			button(r.X+2, msgY+1, r.X+r.W-1, "+ Add or /add", a.styles.Accent, func() { a.openGroupAddMemberModal(g.ID) })
		}
		return
	}
	if listH == 1 {
		label := fmt.Sprintf("+%d more %s", len(rows), a.caretRight())
		button(r.X+2, listTop, r.X+r.W-1, label, a.styles.Accent, openManage)
		return
	}

	cardH, step := 3, 4
	if listH == 2 {
		cardH, step = 2, 2
	}
	totalH := len(rows)*step - (step - cardH)
	overflow := totalH > listH
	viewH := listH
	cardFillW := r.W - 1
	cardW := r.W - 3
	startY := listTop
	scroll := 0
	if overflow {
		viewH = listH - 1
		maxScroll := max(0, totalH-viewH)
		if v != nil {
			v.railScroll = max(0, min(maxScroll, v.railScroll))
			scroll = v.railScroll
		}
		cardFillW = r.W - 2
		cardW = r.W - 4
	} else {
		if v != nil {
			v.railScroll = 0
		}
		if listH >= totalH+1 {
			startY++
		}
	}
	if v != nil {
		v.railTotalH = totalH
		v.railViewH = viewH
	}

	clipBottom := listTop + viewH
	visibleCards := 0
	for i, m := range rows {
		y := startY + i*step - scroll
		if y+cardH <= listTop {
			continue
		}
		if y >= clipBottom {
			break
		}
		visibleCards++
		a.drawGroupMemberCard(r.X+1, y, cardFillW, cardW, cardH, listTop, clipBottom, g.ID, m)
	}

	if overflow {
		if v != nil && viewH > 0 {
			a.drawInteractiveScrollbar(r.X+r.W-1, listTop, viewH, totalH, scroll, viewH, func(top int) {
				v.railScroll = max(0, min(totalH-viewH, top))
			})
		}
		hiddenCount := max(1, len(rows)-visibleCards)
		moreY := listTop + listH - 1
		moreLabel := fmt.Sprintf("+%d more %s", hiddenCount, a.caretRight())
		button(r.X+2, moreY, r.X+r.W-1, moreLabel, a.styles.Accent, openManage)
	}
}

func (a *App) drawGroupManageTab(r core.Rect, v *groupPaneView, g group.Group, rows []groupMemberRow, focused bool) {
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
			a.syncTerminalFocus()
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
		if a.drawGroupBulkBanner(r.X+1, cardsTop, r.W-1, g.ID, offline, visible) {
			cardsTop++
			cardsH--
		}
	}
	filtered := a.filterGroupMembers(rows, query)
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
			a.registerClick(core.Rect{X: r.X + 2, Y: msgY + 1, W: w, H: 1}, func() { a.openGroupAddMemberModal(g.ID) })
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
		a.drawGroupManageCard(r.X+1, y, cardFillW, cardW, cardH, cardsTop, clipBottom, g.ID, m, selected)
	}
	if overflow && v != nil {
		a.drawInteractiveScrollbar(r.X+r.W-1, cardsTop, cardsH, totalH, scroll, cardsH, func(top int) {
			v.railScroll = max(0, min(totalH-cardsH, top))
		})
	}
}

func (a *App) drawGroupManageCard(fillX, y, fillW, cardW, cardH, clipTop, clipBottom int, id string, m groupMemberRow, selected bool) {
	visTop := max(y, clipTop)
	visBot := min(y+cardH, clipBottom)
	if visBot <= visTop || cardW <= 0 {
		return
	}
	glyph, col := a.groupMemberGlyph(m.Status)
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
	a.registerClick(visRect, func() { a.openGroupMemberMenu(visRect, id, m.Member) })
	a.registerRightClick(visRect, func() { a.openGroupMemberMenu(visRect, id, m.Member) })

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
		aw := a.put(cardX+2, y, aliasAvail, a.fit("@"+m.Alias, aliasAvail), cardBg.Foreground(a.groupAliasColor(m.Alias)).Bold(true))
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
			a.drawGroupMemberModelRow(innerX, modelRow, innerW, cardBg, m)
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
			btns = append(btns, actBtn{"Open", cardBg.Foreground(a.palette.Accent).Bold(true), func() { a.jumpToGroupMember(m.Member) }})
			if !m.Hidden {
				btns = append(btns, actBtn{"Hide", cardBg.Foreground(a.palette.FG), func() { a.hideGroupSession(a.mgr.WorkerPaneID(m.PaneUID), id) }})
			}
		} else {
			btns = append(btns, actBtn{"Reopen", cardBg.Foreground(a.palette.Accent).Bold(true), func() { a.reopenGroupMember(m.Member, true) }})
		}
		btns = append(btns,
			actBtn{"Edit", cardBg.Foreground(a.palette.FG), func() { a.editGroupMember(m.Member) }},
			actBtn{"Remove", cardBg.Foreground(a.palette.Danger), func() { a.confirmRemoveGroupTarget(id, m.Member) }},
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

func (a *App) drawGroupMemberModelRow(innerX, y, innerW int, cardBg tcell.Style, m groupMemberRow) {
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
	effortStr, effortSt := a.memberEffortBadge(m, cardBg, innerW < 23)
	effortW := displayWidth(effortStr)

	if !explicitEffort && effortW > 0 {
		// Only show implicit default effort if it doesn't force needless truncation
		// of the model name (or show compact "def" when the model tail fits).
		if displayWidth(modelStr)+1+effortW > innerW {
			compactStr, compactSt := a.memberEffortBadge(m, cardBg, true)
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

func (a *App) drawGroupMemberCard(fillX, y, fillW, cardW, cardH, clipTop, clipBottom int, id string, m groupMemberRow) {
	visTop := max(y, clipTop)
	visBot := min(y+cardH, clipBottom)
	if visBot <= visTop || cardW <= 0 {
		return
	}
	glyph, col := a.groupMemberGlyph(m.Status)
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
	a.groupMemberHit(core.Rect{X: fillX, Y: visTop, W: fillW, H: visBot - visTop}, id, m.Member)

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
		aw := a.put(cardX+2, y, aliasAvail, drawnAlias, cardBg.Foreground(a.groupAliasColor(m.Alias)).Bold(true))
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
		a.registerClick(btn, func() { a.confirmRemoveGroupTarget(id, m.Member) })
	}

	// Row 1 (3-row card): model + right-aligned thinking intensity badge.
	statusRow := y + 1
	if cardH >= 3 {
		modelRow := y + 1
		statusRow = y + 2
		if modelRow >= clipTop && modelRow < clipBottom {
			innerX := cardX + 2
			innerW := max(0, cardW-2)
			a.drawGroupMemberModelRow(innerX, modelRow, innerW, cardBg, m)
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

func (a *App) drawGroupActivity(r core.Rect, id string, rows []groupMemberRow) {
	x, end := r.X+1, r.X+r.W-1
	for _, m := range rows {
		if !m.needsAttention() || end-x < 8 {
			break
		}
		glyph, col := a.groupMemberGlyph(m.Status)
		label := glyph + " @" + m.Alias + " " + m.statusText()
		if !m.started.IsZero() && m.Status != group.DispatchPermission {
			d := max(time.Duration(0), time.Since(m.started)).Truncate(time.Second).String()
			if displayWidth(label)+1+len(d) <= end-x || x == r.X+1 {
				label += " " + d
			}
		}
		if x > r.X+1 && displayWidth(label) > end-x {
			break
		}
		w := a.put(x, r.Y, end-x, a.fit(label, end-x), a.styles.Base.Foreground(col))
		a.groupMemberHit(core.Rect{X: x, Y: r.Y, W: w, H: 1}, id, m.Member)
		x += w + 3
	}
}

func groupPrivilegeField(options []string, mode string) FormField {
	if mode == "" {
		mode = options[0]
	}
	idx := slices.Index(options, mode)
	if idx < 0 {
		idx = slices.Index(options, "default")
	}
	return newSelectField("privilegeMode", "Privilege mode (full = bypass where supported)", options, idx)
}

func (a *App) editGroupMember(m group.Member) {
	fields := []FormField{
		newTextField("alias", "Alias", "Handle", m.Alias, true),
		newTextField("role", "Role", "Optional", m.Role, false),
		newToggleField("history", "Send chat history", !m.SkipHistory),
		newToggleField("admin", "Group admin (can dispatch tasks & @all)", m.Admin),
	}
	online := m.Status != "offline" && m.PaneRef != ""
	isSpawned := m.Source == group.SourceSpawned
	if isSpawned {
		supportsModel, efforts := core.GroupLaunchOptions(m.AgentID)
		if m.AgentID == config.NativeAgentID {
			options := []string{"Default"}
			current := ""
			if m.ProviderOverride != "" && m.ModelOverride != "" {
				current = m.ProviderOverride + "/" + m.ModelOverride
			}
			for _, mdl := range a.cfg.NativeAgent.EffectiveModels() {
				if provider, ok := a.cfg.NativeAgent.EffectiveProviderConfig(mdl.Provider); ok && !provider.Disabled && !mdl.Disabled {
					opt := mdl.Provider + "/" + mdl.ID
					if !slices.Contains(options, opt) {
						options = append(options, opt)
					}
				}
			}
			if current != "" && !slices.Contains(options, current) {
				options = append(options, current)
			}
			idx := 0
			if current != "" {
				if i := slices.Index(options, current); i >= 0 {
					idx = i
				}
			}
			fields = append(fields, newSelectField("model", "Model", options, idx))
		} else if supportsModel {
			fields = append(fields, newTextField("model", "Model", "CLI default (or enter model ID)", m.ModelOverride, false))
		}
		if len(efforts) > 0 {
			options := append([]string{"Default"}, efforts...)
			if m.ReasoningEffort != "" && !slices.Contains(options, m.ReasoningEffort) {
				options = append(options, m.ReasoningEffort)
			}
			idx := max(0, slices.Index(options, m.ReasoningEffort))
			fields = append(fields, newSelectField("effort", "Reasoning effort", options, idx))
		}
		if modes := config.GroupPrivilegeModes(m.AgentID); len(modes) > 0 {
			fields = append(fields, groupPrivilegeField(modes, m.PrivilegeMode))
		}
		wtIdx := 0
		if m.WorktreeMode == group.WorktreeIsolated {
			wtIdx = 1
		}
		fields = append(fields, newSelectField("worktree", "Workspace", []string{"Shared workspace", "New Git worktree"}, wtIdx))
		if online {
			fields = append(fields, newSelectField("apply", "Apply changes", []string{"Save (next Reopen)", "Save & Restart now"}, 0))
		}
	}

	subtitle := "Enter choose   Tab next   Ctrl+S save"
	if isSpawned && online {
		subtitle = "Save applies on next Reopen, or choose Restart to apply immediately"
	} else if !isSpawned {
		subtitle = "Attached session — launch settings are owned by the running pane"
	}

	fm := &FormModal{
		Title:       "Edit @" + m.Alias,
		Subtitle:    a.cleanASCII(subtitle),
		SubmitLabel: "Save",
		Fields:      fields,
		OnSubmit: func(v map[string]string, bools map[string]bool) error {
			alias := group.NormalizeAlias(v["alias"])
			if !group.ValidAlias(alias) {
				return fmt.Errorf("invalid alias %q", v["alias"])
			}
			role := strings.TrimSpace(v["role"])
			skipHistory := !bools["history"]
			admin := bools["admin"]
			req := group.UpdateMemberRequest{
				Group:       m.GroupID,
				Member:      m.ID,
				NewAlias:    alias,
				Role:        &role,
				Admin:       &admin,
				SkipHistory: &skipHistory,
			}
			if isSpawned {
				if rawModel, hasModel := v["model"]; hasModel {
					trimmed := strings.TrimSpace(rawModel)
					if trimmed == "" || trimmed == "Default" {
						empty := ""
						req.ProviderOverride = &empty
						req.ModelOverride = &empty
					} else if m.AgentID == config.NativeAgentID {
						prov, mdl, ok := strings.Cut(trimmed, "/")
						if !ok || strings.TrimSpace(prov) == "" || strings.TrimSpace(mdl) == "" {
							return fmt.Errorf("invalid model %q (expected provider/model)", trimmed)
						}
						prov, mdl = strings.TrimSpace(prov), strings.TrimSpace(mdl)
						req.ProviderOverride = &prov
						req.ModelOverride = &mdl
					} else {
						req.ModelOverride = &trimmed
					}
				}
				if rawEffort, hasEffort := v["effort"]; hasEffort {
					trimmed := strings.TrimSpace(rawEffort)
					if trimmed == "" || trimmed == "Default" {
						empty := ""
						req.ReasoningEffort = &empty
					} else {
						req.ReasoningEffort = &trimmed
					}
				}
				if mode, ok := v["privilegeMode"]; ok {
					req.PrivilegeMode = &mode
				}
				if rawWT, hasWT := v["worktree"]; hasWT {
					wt := group.WorktreeShared
					if rawWT == "New Git worktree" {
						wt = group.WorktreeIsolated
					}
					req.WorktreeMode = &wt
				}
				if v["apply"] == "Save & Restart now" {
					req.Restart = true
				}
			}

			if req.Restart {
				post := a.groupModalPost()
				a.Toast("Restarting @" + alias + "…")
				a.spawnBG(func(ctx context.Context) {
					updated, err := a.mgr.UpdateGroupMember(ctx, req)
					post(func() {
						if err != nil {
							a.Toast("Update failed: " + err.Error())
							return
						}
						a.groupList = sidebarGroupList{}
						if updated.SessionResumed {
							a.Toast("Updated & restarted @" + updated.Alias + " (session resumed)")
						} else {
							a.Toast("Updated & restarted @" + updated.Alias)
						}
					})
				})
				return nil
			}
			updated, err := a.mgr.UpdateGroupMember(context.Background(), req)
			if err != nil {
				return err
			}
			a.groupList = sidebarGroupList{}
			launchChanged := isSpawned && (req.ProviderOverride != nil && *req.ProviderOverride != m.ProviderOverride ||
				req.ModelOverride != nil && *req.ModelOverride != m.ModelOverride ||
				req.ReasoningEffort != nil && *req.ReasoningEffort != m.ReasoningEffort ||
				req.PrivilegeMode != nil && *req.PrivilegeMode != m.PrivilegeMode ||
				req.WorktreeMode != nil && *req.WorktreeMode != m.WorktreeMode)
			if isSpawned && online && launchChanged {
				a.Toast("Saved @" + updated.Alias + " (new launch settings apply on next Reopen)")
			} else {
				a.Toast("Updated @" + updated.Alias)
			}
			return nil
		},
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		f.picker = f.Kind == FormFieldSelect || f.Key == "model"
		if f.Key == "model" && f.Kind == FormFieldText {
			f.Options = []string{""}
		}
	}
	a.openFormModal(fm)
	if isSpawned && m.AgentID != config.NativeAgentID {
		if supportsModel, _ := core.GroupLaunchOptions(m.AgentID); supportsModel {
			a.loadGroupMemberEditModels(fm, m)
		}
	}
}

func (a *App) loadGroupMemberEditModels(fm *FormModal, m group.Member) {
	if a.mgr == nil {
		return
	}
	post := a.groupModalPost()
	a.spawnBG(func(ctx context.Context) {
		cands, err := a.mgr.ListGroupCandidates(m.GroupID)
		if err != nil {
			return
		}
		var match group.AgentCandidate
		for _, c := range cands {
			if c.Kind == "installed_cli" && strings.EqualFold(c.AgentID, m.AgentID) {
				match = c
				break
			}
		}
		if match.AgentID == "" {
			return
		}
		post(func() {
			if a.formModal != fm && (a.modal == nil || a.modal.formOwner != fm) {
				return
			}
			a.loadGroupModels(fm, match)
		})
	})
}
