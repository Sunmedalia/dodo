package tui

import (
	"fmt"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

type sidebarMode int

const (
	sidebarSpaces sidebarMode = iota
	sidebarAgents
	sidebarGroups
	sidebarModeCount
)

var sidebarNames = [sidebarModeCount]string{"Spaces", "Agents", "Groups"}

func (a *App) setSidebarMode(mode sidebarMode) {
	if a.sidebarMode == mode {
		return
	}
	a.sidebarMode = mode
	a.sidebarAnchor = sidebarSelection{}
	a.sidebarIdx = 0
	a.groupList = sidebarGroupList{}
	a.selectCurrentSidebarEntry()
}

func (a *App) drawSidebarTabs(r core.Rect) {
	r.H = 1
	st := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	a.fill(r, st)
	label := sidebarNames[a.sidebarMode] + " " + a.caretDown()
	a.put(r.X+1, r.Y, r.W-1, a.fit(label, r.W-1), st)
	a.registerClick(r, func() {
		menu := &Modal{Title: "Sidebar", Dropdown: true, Anchor: &r, mouseSelect: true}
		for mode, label := range sidebarNames {
			menu.Items = append(menu.Items, ModalItem{Label: label, Active: sidebarMode(mode) == a.sidebarMode, Action: func() { a.setSidebarMode(sidebarMode(mode)) }})
		}
		a.openModal(menu)
		menu.Selected = int(a.sidebarMode)
	})
}

type sidebarGroupList struct {
	groups          []group.Group
	err             error
	updated         time.Time
	includeArchived bool
}

func (a *App) groupSidebarEntries() []sidebarEntry {
	// Groups can also be changed by a different client or the CLI.
	if time.Since(a.groupList.updated) > time.Second || a.groupList.includeArchived != a.showArchivedGroups {
		a.groupList.groups, a.groupList.err = a.mgr.ListGroupsWithOptions(a.showArchivedGroups)
		a.groupList.includeArchived = a.showArchivedGroups
		a.groupList.updated = time.Now()
	}
	current := a.mgr.GroupPaneID(a.currentView().ActivePaneID)
	entries := make([]sidebarEntry, 0, len(a.groupList.groups))
	for _, g := range a.groupList.groups {
		info := fmt.Sprintf("%d members", g.MemberCount)
		if g.MemberCount == 1 {
			info = "1 member"
		}
		if g.Archived {
			info += " · archived"
		} else if g.LoopGuard.Paused {
			info += " · paused"
		} else if g.Topic != "" {
			info += " · " + g.Topic
		}
		entries = append(entries, sidebarEntry{
			groupID:       g.ID,
			groupName:     "#" + g.Name,
			groupInfo:     info,
			groupActive:   current == g.ID,
			groupArchived: g.Archived,
		})
	}
	return entries
}

func (a *App) drawGroupRow(r core.Rect, e sidebarEntry, idx int, focused bool) {
	st := a.styles.Surface.Foreground(a.palette.FG)
	if e.groupArchived {
		st = a.styles.Surface.Foreground(a.palette.Muted)
	}
	if e.groupActive {
		st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	}
	if focused && idx == a.sidebarIdx {
		st = a.styles.Selection.Bold(true)
	}
	a.fill(r, st)
	if e.groupActive {
		a.put(r.X, r.Y, 1, a.caretRight(), st)
	}
	a.put(r.X+2, r.Y, r.W-3, a.fit(e.groupName, r.W-3), st)
	if r.H > 1 {
		a.put(r.X+2, r.Y+1, r.W-3, a.fit(a.cleanASCII(e.groupInfo), r.W-3), st.Bold(false).Foreground(a.palette.Muted))
	}
	a.registerClick(r, func() { a.sidebarIdx = idx; a.openGroupPaneWithID(e.groupID) })
	a.registerRightClick(r, func() { a.openGroupSidebarMenu(e.groupID, e.groupName, e.groupArchived) })
}
