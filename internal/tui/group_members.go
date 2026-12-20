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
	items := make([]ModalItem, 0, len(members)+1)
	for _, m := range groupRoster(members, nil) {
		detail := m.AgentID
		for _, s := range []string{m.ModelOverride, m.Role} {
			if s != "" {
				detail += a.dotSep() + s
			}
		}
		status := m.statusText()
		if m.Hidden {
			status += " · hidden"
		}
		var buttons []modalButton
		if m.PaneRef != "" {
			buttons = append(buttons, modalButton{label: "Open", action: func() { a.jumpToGroupMember(m.Member) }})
			if !m.Hidden {
				buttons = append(buttons, modalButton{label: "Hide", action: func() { a.hideGroupSession(a.mgr.WorkerPaneID(m.PaneUID), id) }})
			}
		}
		buttons = append(buttons, modalButton{label: "Edit", action: func() { a.editGroupMember(m.Member) }}, modalButton{label: "Remove", danger: true, action: func() { a.confirmRemoveGroupTarget(id, m.Member) }})
		items = append(items, ModalItem{
			buttons: buttons, Label: "@" + m.Alias, Detail: detail,
			Badge: status, Value: m.Alias + " " + detail + " " + status,
			Action: func() { a.openGroupMemberMenu(core.Rect{}, id, m.Member) },
		})
	}
	items = append(items, ModalItem{Label: "+ Add", Action: func() { a.openGroupAddMemberModal(id) }})
	a.openModal(&Modal{mouseSelect: true, Wide: true, Title: fmt.Sprintf("%s (%d)", title, len(members)), Filterable: true, Items: items,
		Placeholder: "Find by name, role, model or status", Hint: "Enter actions   Ctrl+N add   Esc close",
		OnKey: func(_ *tcell.EventKey, name string) bool {
			if name == "ctrl+n" {
				a.openGroupAddMemberModal(id)
				return true
			}
			return false
		}})
}

func (a *App) groupMemberHit(r core.Rect, id string, m group.Member) {
	a.registerClick(r, func() { a.jumpToGroupMember(m) })
	a.registerRightClick(r, func() { a.openGroupMemberMenu(r, id, m) })
}

func (a *App) drawGroupMembers(l groupLayout, v *groupPaneView, g group.Group, rows []groupMemberRow) {
	r := l.members
	if r.H == 0 {
		return
	}
	open := func() { a.openGroupMembers(g.ID) }
	wide := r.H > 1
	actionsY := r.Y + r.H - 1
	button := func(x, y int, label string, style tcell.Style, fn func()) int {
		w := a.put(x, y, r.X+r.W-1-x, label, style)
		a.registerClick(core.Rect{X: x, Y: y, W: w, H: 1}, fn)
		return x + w + 2
	}
	x := r.X + 1
	label := fmt.Sprintf("Members %d", len(rows))
	if wide {
		a.drawLeftDivider(r, a.styles.Border)
		x++
		button(x, r.Y, label+" "+a.caretRight(), a.styles.Base.Bold(true), open)
		room := r.H - 2
		step := 3
		if len(rows)*step > room+1 {
			step = 2
		}
		// Two lines per member. Drop the spacer before hiding rows,
		// reserving a final line for the link to the complete list.
		count := len(rows)
		if count*2 > room {
			count = (room - 1) / 2
		}
		y := r.Y + 1
		if count == len(rows) && room >= count*step+1 {
			y++
		}
		for _, m := range rows[:count] {
			a.drawGroupMember(core.Rect{X: x, Y: y, W: r.W - 3, H: 2}, g.ID, m)
			y += step
		}
		if count < len(rows) {
			button(x, y, fmt.Sprintf("+%d more", len(rows)-count), a.styles.Accent, open)
		}
	} else {
		if r.W < 35 {
			label = "Members"
		}
		x = button(x, r.Y, label, a.styles.Base.Bold(true), open)
		if l.activity.H > 0 {
			a.drawGroupActivity(l.activity, g.ID, rows)
		}
	}
	// Align the three actions, allowing a cell on the right edge.
	const actionsWidth = len("+ Add  Policy  Switch")
	x = max(x, r.X+r.W-actionsWidth-1)
	for _, act := range []struct {
		label string
		style tcell.Style
		fn    func()
	}{
		{"+ Add", a.styles.Accent.Bold(true), func() { a.openGroupAddMemberModal(g.ID) }},
		{"Policy", a.styles.Muted, func() { a.openGroupPolicyModal(g.ID) }},
		{"Switch", a.styles.Muted, func() { a.openGroupSwitcherModal(v.paneID) }},
	} {
		if x+len(act.label) > r.X+r.W-1 {
			break
		}
		x = button(x, actionsY, act.label, act.style, act.fn)
	}
}

func (a *App) drawGroupMember(r core.Rect, id string, m groupMemberRow) {
	glyph, col := a.groupMemberGlyph(m.Status)
	a.put(r.X, r.Y, 2, glyph, a.styles.Base.Foreground(col))
	a.put(r.X+2, r.Y, r.W-5, a.fit("@"+m.Alias, r.W-5), a.styles.Base.Foreground(a.groupAliasColor(m.Alias)).Bold(true))
	w := r.W - 2
	if !m.started.IsZero() && m.Status != group.DispatchPermission {
		d := max(time.Duration(0), time.Since(m.started)).Truncate(time.Second).String()
		a.put(r.X+r.W-len(d), r.Y+1, len(d), d, a.styles.Muted)
		w -= len(d) + 1
	}
	st := a.styles.Muted
	if m.needsAttention() {
		st = a.styles.Base.Foreground(col)
	}
	a.put(r.X+2, r.Y+1, w, a.fit(m.statusText(), w), st)
	a.groupMemberHit(r, id, m.Member)
	btn := core.Rect{X: r.X + r.W - 3, Y: r.Y, W: 3, H: 1}
	a.put(btn.X, btn.Y, btn.W, "[x]", a.styles.Muted)
	a.registerClick(btn, func() { a.confirmRemoveGroupTarget(id, m.Member) })
}

func (a *App) drawGroupActivity(r core.Rect, id string, rows []groupMemberRow) {
	x, end := r.X+1, r.X+r.W-1
	for _, m := range rows {
		if !m.needsAttention() || end-x < 8 {
			break
		}
		glyph, col := a.groupMemberGlyph(m.Status)
		label := glyph + " @" + m.Alias + " " + m.statusText()
		if x > r.X+1 && displayWidth(label) > end-x {
			break
		}
		w := a.put(x, r.Y, end-x, a.fit(label, end-x), a.styles.Base.Foreground(col))
		a.groupMemberHit(core.Rect{X: x, Y: r.Y, W: w, H: 1}, id, m.Member)
		x += w + 3
	}
}

func (a *App) editGroupMember(m group.Member) {
	a.openFormModal(&FormModal{Title: "Edit @" + m.Alias, SubmitLabel: "Save", Fields: []FormField{
		newTextField("alias", "Alias", "Handle", m.Alias, true), newTextField("role", "Role", "Optional", m.Role, false),
	}, OnSubmit: func(v map[string]string, _ map[string]bool) error {
		eng, err := a.mgr.GroupEngine()
		if err != nil {
			return err
		}
		_, err = eng.Store().UpdateMember(m.GroupID, m.Alias, func(target *group.Member) error {
			if target.ID != m.ID {
				return fmt.Errorf("member has changed, reopen the list")
			}
			target.Alias = group.NormalizeAlias(v["alias"])
			target.Role = strings.TrimSpace(v["role"])
			return nil
		})
		if err == nil {
			a.Toast("Updated @" + group.NormalizeAlias(v["alias"]))
		}
		return err
	}})
}
