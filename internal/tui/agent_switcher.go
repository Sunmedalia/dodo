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

// Use the same hook-backed states as the status bar. A detected CLI without
// lifecycle evidence can still be focused, but is never labelled as idle.
func (c *agentController) openAgentSwitcher(filter string) {
	a := c.a
	if filter == "done" || filter == "permission" || filter == "running" {
		c.openAgentStatusDropdown(filter, nil, false)
		return
	}
	title := "Agents"
	var items []ModalItem
	for _, ws := range a.workspaceQueryPort().WorkspaceStatuses() {
		for _, tab := range ws.Tabs {
			for _, p := range tab.Panes {
				if !isAgentPane(p) {
					continue
				}
				displayState := agentDisplayState(p)
				state, priority := agentStateLabel(displayState)
				label := agentPaneLabel(p)
				parts := []string{ws.Title}
				if len(ws.Tabs) > 1 || !strings.EqualFold(tab.Title, label) {
					parts = append(parts, tab.Label())
				}
				if p.CustomTitle && p.AgentName != "" && !strings.EqualFold(p.AgentName, label) {
					parts = append(parts, p.AgentName)
				}
				if p.Tool != "" && p.Running {
					parts = append(parts, p.Tool)
				}
				if p.Hidden {
					parts = append(parts, "hidden")
				}
				items = append(items, ModalItem{
					Label: label, AgentState: displayState, Detail: strings.Join(parts, a.dotSep()), Badge: state,
					Value:    fmt.Sprintf("%s %s %s", p.AgentName, ws.Branch, p.Ref),
					MRUBoost: priority,
					Action: func() {
						c.focusAgentPane(p.ID)
					},
				})
			}
		}
	}
	if len(items) == 0 {
		a.Toast("No matching agents")
		return
	}
	a.modalCtrl.openModal(&Modal{Title: title, Filterable: true, Items: items, Placeholder: "Find agent, workspace, branch or status", Hint: "Enter Focus   Esc Back"})
}

func (ctrl *agentController) openAgentStatusDropdown(filter string, anchor *core.Rect, forceDropdown bool) {
	a := ctrl.a
	if a.workspaceQueryPort() == nil {
		return
	}
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	paneRefs := a.workspaceQueryPort().PaneReferences()
	switch filter {
	case "done":
		type doneEntry struct {
			item ModalItem
			at   time.Time
			id   int
		}
		var entries []doneEntry
		for _, ws := range a.workspaceQueryPort().WorkspaceStatuses() {
			for _, tab := range ws.Tabs {
				for _, p := range tab.Panes {
					if !isAgentPane(p) || !a.attention.unreadDone[p.ID] {
						continue
					}
					paneID := p.ID
					info := a.attention.unreadDoneInfo[paneID]
					label := agentPaneLabel(p)
					parts := []string{ws.Title}
					if len(ws.Tabs) > 1 || !strings.EqualFold(tab.Title, label) {
						parts = append(parts, tab.Label())
					}
					if d := strings.TrimSpace(info.detail); d != "" {
						parts = append(parts, d)
					}
					if age := formatRelativeAge(info.at); age != "" {
						parts = append(parts, age)
					}
					if p.Hidden {
						parts = append(parts, "hidden")
					}
					entries = append(entries, doneEntry{
						at: info.at,
						id: paneID,
						item: ModalItem{
							Label:      label,
							AgentState: "done",
							Detail:     strings.Join(parts, a.dotSep()),
							Badge:      "Done",
							Value:      fmt.Sprintf("%s %s %s %s", label, p.AgentName, ws.Branch, p.Ref),
							Action: func() {
								a.jumpToCompletedAgent(paneID)
							},
							OnRightClick: func(_ core.Rect) {
								a.ackListedCompletion(paneID, info.at)
								a.modalCtrl.dismissAllModals()
								if len(a.attention.unreadDone) > 0 {
									ctrl.openAgentStatusDropdown("done", anchorCopy, true)
								}
							},
						},
					})
				}
			}
		}
		if len(entries) == 0 {
			if a.attention.recentDone != nil {
				a.dismissRecentDoneNotice()
			} else {
				a.Toast("No completed agents")
			}
			return
		}
		sort.SliceStable(entries, func(i, j int) bool {
			if !entries[i].at.Equal(entries[j].at) {
				return entries[i].at.After(entries[j].at)
			}
			return entries[i].id > entries[j].id
		})
		if !forceDropdown && len(entries) == 1 {
			entries[0].item.Action()
			return
		}
		confirmLbl := fmt.Sprintf("%s Confirm all (%d)", a.checkGlyph(), len(entries))
		if len(entries) == 1 {
			confirmLbl = fmt.Sprintf("%s Confirm", a.checkGlyph())
		}
		confirmListed := func() {
			n := 0
			for _, entry := range entries {
				if a.ackListedCompletion(entry.id, entry.at) {
					n++
				}
			}
			if n > 0 {
				a.ToastSuccess(fmt.Sprintf("Confirmed %d completed agent(s)", n))
			}
		}
		items := make([]ModalItem, 0, len(entries)+2)
		items = append(items,
			ModalItem{
				Label:     confirmLbl,
				Detail:    "Acknowledge all unread completions",
				Badge:     "a",
				BadgeTone: toneSuccess,
				Action:    confirmListed,
			},
			ModalItem{
				Section: true,
				Label:   fmt.Sprintf("Completed (%d)", len(entries)),
			},
		)
		for _, e := range entries {
			items = append(items, e.item)
		}
		m := &Modal{
			Title:       fmt.Sprintf("Done (%d)", len(entries)),
			NoBack:      true,
			Filterable:  true,
			Dropdown:    anchorCopy != nil,
			Anchor:      anchorCopy,
			MaxRows:     14,
			mouseSelect: true,
			Items:       items,
			Selected:    2,
			Placeholder: "Filter completed agents…",
			Hint:        "Enter focus" + a.dotSep() + "a confirm all" + a.dotSep() + "Esc close",
		}
		m.OnKey = func(_ *tcell.EventKey, name string) bool {
			if m.Input == "" && (name == "a" || name == "ctrl+a") {
				a.modalCtrl.dismissAllModals()
				confirmListed()
				return true
			}
			return false
		}
		a.modalCtrl.openModal(m)

	case "permission":
		var items []ModalItem
		totalPerms := 0
		for _, ws := range a.workspaceQueryPort().WorkspaceStatuses() {
			wsTitle := ws.Title
			for _, tab := range ws.Tabs {
				for _, p := range tab.Panes {
					paneObj := paneRefs[p.ID]
					liveState, _, liveDetail, _ := paneLiveState(paneObj)
					if p.State != "permission" && liveState != "permission" {
						continue
					}
					paneID := p.ID
					permCount := 1
					if ag := paneAgentPort(paneObj); ag != nil {
						if c := ag.AttentionSummary().PermissionCount; c > 0 {
							permCount = c
						}
					}
					totalPerms += permCount
					label := agentPaneLabel(p)
					if label == "" {
						label = p.Title
					}
					badge := "Approval"
					if permCount > 1 {
						badge = fmt.Sprintf("Approval (%d)", permCount)
					}
					detail := strings.TrimSpace(liveDetail)
					parts := []string{wsTitle}
					if len(ws.Tabs) > 1 || !strings.EqualFold(tab.Title, label) {
						parts = append(parts, tab.Label())
					}
					if detail != "" {
						parts = append(parts, detail)
					}
					if p.Hidden {
						parts = append(parts, "hidden")
					}
					items = append(items, ModalItem{
						Label:      label,
						AgentState: "permission",
						Detail:     strings.Join(parts, a.dotSep()),
						Badge:      badge,
						Value:      fmt.Sprintf("%s %s %s %s", label, p.AgentName, ws.Branch, p.Ref),
						Action: func() {
							if !a.focusNotificationPane(paneID) {
								a.Toast("Agent pane closed")
								return
							}
							if detail != "" {
								a.Toast(fmt.Sprintf("Permission needed in %s (%s): %s", wsTitle, label, detail))
							} else {
								a.Toast(fmt.Sprintf("Permission needed in %s (%s)", wsTitle, label))
							}
						},
					})
				}
			}
		}
		if len(items) == 0 {
			a.Toast("No pending permissions")
			return
		}
		if !forceDropdown && len(items) == 1 {
			items[0].Action()
			return
		}
		a.modalCtrl.openModal(&Modal{
			Title:       fmt.Sprintf("Permissions (%d)", totalPerms),
			Filterable:  true,
			Dropdown:    anchorCopy != nil,
			Anchor:      anchorCopy,
			MaxRows:     14,
			mouseSelect: true,
			Items:       items,
			Placeholder: "Filter permission requests…",
			Hint:        "Enter focus" + a.dotSep() + "Esc close",
		})

	case "running":
		var items []ModalItem
		for _, ws := range a.workspaceQueryPort().WorkspaceStatuses() {
			for _, tab := range ws.Tabs {
				for _, p := range tab.Panes {
					if !isAgentPane(p) {
						continue
					}
					paneObj := paneRefs[p.ID]
					liveState, _, liveDetail, _ := paneLiveState(paneObj)
					if !p.Running && liveState != "running" {
						continue
					}
					paneID := p.ID
					label := agentPaneLabel(p)
					tool := strings.TrimSpace(p.Tool)
					if tool == "" {
						tool = strings.TrimSpace(liveDetail)
					}
					badge := "Working"
					badgeHasTool := false
					if tool != "" && displayWidth(tool) <= 14 {
						badge = tool
						badgeHasTool = true
					}
					parts := []string{ws.Title}
					if len(ws.Tabs) > 1 || !strings.EqualFold(tab.Title, label) {
						parts = append(parts, tab.Label())
					}
					if tool != "" && !badgeHasTool {
						parts = append(parts, tool)
					}
					if p.Hidden {
						parts = append(parts, "hidden")
					}
					items = append(items, ModalItem{
						Label:      label,
						AgentState: "running",
						Detail:     strings.Join(parts, a.dotSep()),
						Badge:      badge,
						Value:      fmt.Sprintf("%s %s %s %s", label, p.AgentName, ws.Branch, p.Ref),
						Action: func() {
							if !a.focusNotificationPane(paneID) {
								a.Toast("Agent pane closed")
							}
						},
					})
				}
			}
		}
		if len(items) == 0 {
			a.Toast("No working agents")
			return
		}
		if !forceDropdown && len(items) == 1 {
			items[0].Action()
			return
		}
		a.modalCtrl.openModal(&Modal{
			Title:       fmt.Sprintf("Working (%d)", len(items)),
			Filterable:  true,
			Dropdown:    anchorCopy != nil,
			Anchor:      anchorCopy,
			MaxRows:     14,
			mouseSelect: true,
			Items:       items,
			Placeholder: "Filter working agents…",
			Hint:        "Enter focus" + a.dotSep() + "Esc close",
		})
	}
}

func (c *agentController) openGroupStatusDropdown(groupID string, active []group.Dispatch, onlyPerm bool, anchor core.Rect, forceDropdown bool) {
	a := c.a
	if a.groupDispatchPort() == nil || (onlyPerm && a.groupMemberPort() == nil) || strings.TrimSpace(groupID) == "" {
		return
	}
	if onlyPerm {
		// The badge includes members waiting outside the focused round, even
		// when their pane has no active group dispatch.
		members, err := a.groupMemberPort().GroupMembers(groupID)
		if err != nil {
			a.ToastError(err.Error())
			return
		}
		byMember := make(map[string]group.Dispatch)
		for _, d := range active {
			if d.Status == group.DispatchPermission {
				byMember[d.MemberID] = d
			}
		}
		active = nil
		for _, m := range members {
			if m.Status != group.DispatchPermission {
				continue
			}
			d := byMember[m.ID]
			d.MemberID, d.MemberAlias, d.PaneUID = m.ID, m.Alias, m.PaneUID
			d.Status = group.DispatchPermission
			active = append(active, d)
		}
	}
	var items []ModalItem
	for _, disp := range active {
		live := a.groupDispatchPort().GroupDispatchLiveState(disp)
		state := "running"
		badge := "Working"
		if disp.Status == group.DispatchPermission {
			state = "permission"
			badge = "Approval"
		} else if disp.Status == group.DispatchQueued {
			state = "idle"
			badge = "Queued"
		} else if disp.Status == group.DispatchDelivering {
			badge = "Delivering"
		} else if phase := strings.TrimSpace(live.PhaseLabel); phase != "" && displayWidth(phase) <= 14 {
			badge = phase
		}
		var parts []string
		if disp.Status == group.DispatchPermission && strings.TrimSpace(live.PermissionText) != "" {
			parts = append(parts, strings.TrimSpace(live.PermissionText))
		} else if strings.TrimSpace(live.ToolSummary) != "" {
			parts = append(parts, strings.TrimSpace(live.ToolSummary))
		} else if strings.TrimSpace(live.PhaseLabel) != "" && badge != strings.TrimSpace(live.PhaseLabel) {
			parts = append(parts, strings.TrimSpace(live.PhaseLabel))
		}
		if elapsed := formatLiveElapsed(live.StartedAt); elapsed != "" {
			parts = append(parts, elapsed)
		}
		items = append(items, ModalItem{
			Label:      "@" + disp.MemberAlias,
			AgentState: state,
			Detail:     strings.Join(parts, a.dotSep()),
			Badge:      badge,
			Value:      disp.MemberAlias + " " + disp.Status,
			Action: func() {
				a.groupCtrl.jumpToLiveGroupMember(group.Member{GroupID: groupID, Alias: disp.MemberAlias, PaneUID: disp.PaneUID})
			},
		})
	}
	if len(items) == 0 {
		if onlyPerm {
			a.Toast("No pending group approvals")
		} else {
			a.Toast("No working agents")
		}
		return
	}
	if !forceDropdown && len(items) == 1 {
		items[0].Action()
		return
	}
	anchorCopy := anchor
	title := fmt.Sprintf("Group working (%d)", len(items))
	if onlyPerm {
		title = fmt.Sprintf("Group approvals (%d)", len(items))
	}
	a.modalCtrl.openModal(&Modal{
		Title:       title,
		Filterable:  true,
		Dropdown:    true,
		Anchor:      &anchorCopy,
		MaxRows:     14,
		mouseSelect: true,
		Items:       items,
		Placeholder: "Filter group members…",
		Hint:        "Enter focus" + a.dotSep() + "Esc close",
	})
}

func isAgentPane(p core.PaneStatus) bool {
	return p.Kind == core.PaneAgent || (p.Kind == core.PaneTerminal && p.AgentName != "")
}

func agentDisplayState(p core.PaneStatus) string {
	if p.State != "" {
		return p.State
	}
	if p.Activity != "" {
		return p.Activity
	}
	return "detected"
}

func agentStateLabel(status string) (string, int) {
	state, priority := "Detected", 0
	switch status {
	case "active":
		state = "Active"
	case "open":
		state = "Open"
	case "blocked":
		state, priority = "Blocked", 5
	case "permission":
		state, priority = "Approval", 5
	case "error":
		state, priority = "Error", 4
	case "running":
		state, priority = "Working", 3
	case "done":
		state, priority = "Done", 2
	case "idle":
		state, priority = "Idle", 1
	}
	return state, priority
}

func agentPaneLabel(p core.PaneStatus) string {
	label := p.Title
	if !p.CustomTitle && p.AgentName != "" {
		label = p.AgentName
	}
	return label
}

func (c *agentController) focusAgentPane(id int) {
	a := c.a
	if !c.focusPaneByID(id, false) {
		a.Toast("Agent pane closed")
	}
}

func (c *agentController) focusPaneByID(id int, zoom bool) bool {
	a := c.a
	if a.layoutPort() == nil {
		return false
	}
	// Re-resolve at activation in case the pane was moved or closed.
	target, tabID, pane := a.layoutPort().FocusPaneByIDIn(id, !a.viewOverride, zoom)
	if target == nil || pane == nil {
		return false
	}
	if a.viewOverride {
		a.viewWSID, a.viewTabID = a.workspaceDesc(target).ID, tabID
	}
	a.SyncFocusWithActivePane()
	return true
}
