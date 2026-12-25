package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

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

func (c *groupController) memberEffortBadge(m groupMemberRow, base tcell.Style, compact bool) (string, tcell.Style) {
	a := c.a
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

func (c *groupController) drawGroupBulkBanner(x, y, w int, groupID string, offlineCount, visibleCount int) bool {
	a := c.a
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
		a.registerClick(r, func() { c.wakeGroupMembers(groupID, nil) })
		return true
	}
	if showHide && !showWake {
		r := core.Rect{X: x, Y: y, W: w, H: 1}
		st := a.styles.Raised.Foreground(a.palette.Info).Bold(true)
		a.fill(r, st)
		a.put(x+1, y, max(0, w-2), a.fit(hideLabel(true), max(0, w-2)), st)
		a.registerClick(r, func() { c.hideGroupMembers(groupID, nil) })
		return true
	}

	// Both Wake and Hide apply: split into two side-by-side buttons with a 1-cell gap.
	a.fill(core.Rect{X: x, Y: y, W: w, H: 1}, a.styles.Surface)
	if w < 10 {
		r := core.Rect{X: x, Y: y, W: w, H: 1}
		st := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
		a.fill(r, st)
		a.put(x, y, w, a.fit(wakeLabel(false), w), st)
		a.registerClick(r, func() { c.wakeGroupMembers(groupID, nil) })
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
	a.registerClick(leftR, func() { c.wakeGroupMembers(groupID, nil) })
	a.registerClick(rightR, func() { c.hideGroupMembers(groupID, nil) })
	return true
}

func (c *groupController) openGroupMembers(id string) {
	a := c.a
	mp, err := requireGroupMemberPort(a.groupMemberPort())
	if err != nil {
		a.Toast(err.Error())
		return
	}
	members, err := mp.GroupMembers(id)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	title := "Manage members"
	if gp := a.groupQueryPort(); gp != nil {
		if g, err := gp.GetGroup(id); err == nil {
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
			buttons = append(buttons, modalButton{label: "Open", action: func() { c.jumpToGroupMember(m.Member) }})
			if !m.Hidden {
				buttons = append(buttons, modalButton{label: "Hide", action: func() { c.hideGroupSession(a.workspaceQueryPort().WorkerPaneID(m.PaneUID), id) }})
			}
		} else {
			buttons = append(buttons, modalButton{label: "Reopen", action: func() { c.reopenGroupMember(m.Member, true) }})
		}
		buttons = append(buttons, modalButton{label: "Edit", action: func() { c.editGroupMember(m.Member) }}, modalButton{label: "Remove", danger: true, action: func() { a.modalCtrl.confirmRemoveGroupTarget(id, m.Member) }})
		items = append(items, ModalItem{
			buttons: buttons, Label: "@" + m.Alias, Detail: detail,
			Badge: status, Value: m.Alias + " " + detail + " " + status,
			Action: func() { a.modalCtrl.openGroupMemberMenu(core.Rect{}, id, m.Member) },
		})
	}
	items = append(items, ModalItem{Label: "+ Add", Action: func() { a.modalCtrl.openGroupAddMemberModal(id) }})
	hintParts := []string{"Enter actions"}
	if offlineCount > 0 {
		hintParts = append(hintParts, fmt.Sprintf("Ctrl+W wake (%d)", offlineCount))
	}
	if visibleCount > 0 {
		hintParts = append(hintParts, fmt.Sprintf("Ctrl+H hide (%d)", visibleCount))
	}
	hintParts = append(hintParts, "Ctrl+N add", "Esc close")
	hint := strings.Join(hintParts, "   ")
	a.modalCtrl.openModal(&Modal{mouseSelect: true, Wide: true, Title: fmt.Sprintf("%s (%d)", title, len(members)), Filterable: true, Items: items,
		Placeholder: "Find by name, role, model or status", Hint: hint,
		OnKey: func(_ *tcell.EventKey, name string) bool {
			if name == "ctrl+n" {
				a.modalCtrl.openGroupAddMemberModal(id)
				return true
			}
			if name == "ctrl+w" && offlineCount > 0 {
				a.modalCtrl.dismissAllModals()
				c.wakeGroupMembers(id, nil)
				return true
			}
			if name == "ctrl+h" && visibleCount > 0 {
				a.modalCtrl.dismissAllModals()
				c.hideGroupMembers(id, nil)
				return true
			}
			return false
		}})
}

func (c *groupController) groupMemberHit(r core.Rect, id string, m group.Member) {
	a := c.a
	if r.W <= 0 || r.H <= 0 {
		return
	}
	a.registerClick(r, func() { c.jumpToGroupMember(m) })
	a.registerRightClick(r, func() { a.modalCtrl.openGroupMemberMenu(r, id, m) })
}

func (c *groupController) filterGroupMembers(rows []groupMemberRow, query string) []groupMemberRow {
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

func (c *groupController) drawGroupMembers(l groupLayout, v *groupPaneView, g group.Group, rows []groupMemberRow, focused bool) {
	a := c.a
	if l.activity.H > 0 {
		c.drawGroupActivity(l.activity, g.ID, rows)
	}
	r := l.members
	if r.H == 0 {
		return
	}
	openManage := func() { c.openGroupManage(v) }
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
		x = button(x, r.Y, end, label, a.styles.Base.Bold(true), func() { c.openGroupMembers(g.ID) }) + 2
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
				x = button(x, r.Y, actX-2, wLabel, a.styles.Accent.Bold(true), func() { c.wakeGroupMembers(g.ID, nil) }) + 2
			}
		}
		if visible := countVisibleGroupMembers(rows); visible > 0 {
			hLabel := fmt.Sprintf("Hide %d", visible)
			if x+displayWidth(hLabel)+2 <= actX {
				x = button(x, r.Y, actX-2, hLabel, a.styles.Info.Bold(true), func() { c.hideGroupMembers(g.ID, nil) }) + 2
			}
		}
		x = max(x, actX)
		for _, act := range []struct {
			label string
			style tcell.Style
			fn    func()
		}{
			{"+ Add", a.styles.Accent.Bold(true), func() { a.modalCtrl.openGroupAddMemberModal(g.ID) }},
			{"Policy", a.styles.Muted, func() { a.modalCtrl.openGroupPolicyModal(g.ID) }},
			{"Switch", a.styles.Muted, func() { a.modalCtrl.openGroupSwitcherModal(v.paneID) }},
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
		{"+ Add", a.styles.Surface.Foreground(a.palette.Accent).Bold(true), func() { a.modalCtrl.openGroupAddMemberModal(g.ID) }},
		{"Policy", a.styles.Surface.Foreground(a.palette.Muted), func() { a.modalCtrl.openGroupPolicyModal(g.ID) }},
		{"Switch", a.styles.Surface.Foreground(a.palette.Muted), func() { a.modalCtrl.openGroupSwitcherModal(v.paneID) }},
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
		c.drawGroupManageTab(r, v, g, rows, focused)
		return
	}

	// Member card list.
	listTop := r.Y + 1
	listH := r.H - 2
	if listH <= 0 {
		return
	}
	if offline, visible := countOfflineGroupMembers(rows), countVisibleGroupMembers(rows); (offline > 0 || visible > 0 || a.groupWaking[g.ID]) && listH >= 4 {
		if c.drawGroupBulkBanner(r.X+1, listTop, r.W-1, g.ID, offline, visible) {
			listTop++
			listH--
		}
	}
	if len(rows) == 0 {
		msgY := listTop + max(0, (listH-2)/3)
		a.put(r.X+2, msgY, r.W-3, a.fit("No agents yet", r.W-3), a.styles.Muted)
		if msgY+1 < listTop+listH {
			button(r.X+2, msgY+1, r.X+r.W-1, "+ Add or /add", a.styles.Accent, func() { a.modalCtrl.openGroupAddMemberModal(g.ID) })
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
		c.drawGroupMemberCard(r.X+1, y, cardFillW, cardW, cardH, listTop, clipBottom, g.ID, m)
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
