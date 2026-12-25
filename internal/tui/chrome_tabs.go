package tui

import (
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) drawWorkspaceTab(x, y, workspaceID int, tab core.WorkspaceTabStatus, labelMax int, closable bool, badge string) int {
	st := a.styles.Chrome.Foreground(a.palette.Muted)
	if tab.Active {
		st = a.styles.ActiveTab
	}
	if a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID) && a.dragTab.wsID == workspaceID && a.dragTab.tabID == tab.ID {
		st = a.styles.AccentPill.Bold(true)
	}
	label := " " + a.fit(tab.Label(), labelMax) + " "
	w := a.drawPill(x, y, label, st)
	// The divider runs through the center of its cell. Paint only the
	// right half of the leading padding without shifting the text or hitbox.
	if tab.Active && a.sidebarRect.W > 0 && x == a.canvasRect.X {
		edge := a.styles.Chrome
		glyph := " "
		if !a.ascii {
			fill := st.GetBackground()
			if st.HasReverse() {
				fill = st.GetForeground()
			}
			edge = edge.Foreground(fill)
			glyph = "▐"
		}
		a.put(x, y, 1, glyph, edge)
	}
	if badge != "" {
		_, bSt := a.tabBadge(tab, st)
		w += a.drawPill(x+w, y, badge+" ", bSt)
	}
	tabRect := core.Rect{X: x, Y: y, W: w, H: 1}
	tabID := tab.ID
	tabActive := tab.Active
	a.tabHits = append(a.tabHits, tabDragHit{
		rect:   tabRect,
		wsID:   workspaceID,
		tabID:  tabID,
		index:  max(0, tab.Index-1),
		label:  tab.Label(),
		active: tabActive,
	})
	a.registerClickTarget(clickTarget{
		rect: tabRect,
		kind: clickActionSwitchWorkspaceTab,
		arg1: workspaceID,
		arg2: tabID,
	})
	if tabActive {
		a.registerDoubleClick(tabRect, func() {
			a.modalCtrl.openRenameTabModalFor(workspaceID, tabID)
		})
	}
	a.registerRightClick(tabRect, func() {
		a.modalCtrl.openTabContextMenu(tabRect, workspaceID, tabID)
	})
	if tab.Active && closable {
		glyph := "×"
		if a.ascii {
			glyph = "x"
		}
		closeX := x + w
		width := a.drawPill(closeX, y, glyph+" ", st)
		a.registerClickTarget(clickTarget{
			rect: core.Rect{X: closeX, Y: y, W: width, H: 1},
			kind: clickActionCloseWorkspaceTab,
			arg1: workspaceID,
			arg2: tab.ID,
		})
		w += width
	}
	return w
}

type sidebarSelection struct {
	idx     int
	ws      int
	tab     int
	pane    int
	groupID string
}

type sidebarEntry struct {
	isTab                         bool
	isLastTab                     bool
	isPane                        bool
	isLastPane                    bool
	parentHasTabs                 bool
	groupID, groupName, groupInfo string
	groupActive                   bool
	groupArchived                 bool
	wsSlot                        int // 1-based workspace display index
	wsID                          int
	tabID                         int
	paneID                        int
	ws                            core.WorkspaceStatus
	tab                           core.WorkspaceTabStatus
	pane                          core.PaneStatus
}

func (a *App) sidebarEntries() []sidebarEntry {
	if a.sidebarMode == sidebarGroups {
		return a.groupCtrl.groupSidebarEntries()
	}
	statuses := a.frameWorkspaceStatuses()
	var viewWSID, viewTabID, viewPaneID int
	if a.viewOverride {
		vs := a.currentView()
		viewWSID, viewTabID, viewPaneID = vs.WSID, vs.TabID, vs.ActivePaneID
	}
	entries := make([]sidebarEntry, 0, len(statuses)*2)
	for i, st := range statuses {
		if a.viewOverride {
			st.Active = st.WorkspaceID == viewWSID
			tabsCopy := make([]core.WorkspaceTabStatus, len(st.Tabs))
			copy(tabsCopy, st.Tabs)
			if st.Active {
				for ti := range tabsCopy {
					tabsCopy[ti].Active = tabsCopy[ti].ID == viewTabID
					if tabsCopy[ti].Active && len(tabsCopy[ti].Panes) > 0 {
						panesCopy := make([]core.PaneStatus, len(tabsCopy[ti].Panes))
						copy(panesCopy, tabsCopy[ti].Panes)
						for pi := range panesCopy {
							panesCopy[pi].Active = panesCopy[pi].ID == viewPaneID
						}
						tabsCopy[ti].Panes = panesCopy
					}
				}
			}
			st.Tabs = tabsCopy
		}
		if a.sidebarMode == sidebarAgents {
			for _, tab := range st.Tabs {
				for _, p := range tab.Panes {
					if isAgentPane(p) {
						entries = append(entries, sidebarEntry{isPane: true, wsSlot: i + 1, wsID: st.WorkspaceID, tabID: tab.ID, paneID: p.ID, ws: st, tab: tab, pane: p})
					}
				}
			}
			continue
		}
		entries = append(entries, sidebarEntry{wsSlot: i + 1, wsID: st.WorkspaceID, ws: st})
		if !a.sidebarExpanded[st.WorkspaceID] {
			continue
		}
		if len(st.Tabs) > 1 {
			for j, tab := range st.Tabs {
				isLastTab := j == len(st.Tabs)-1
				entries = append(entries, sidebarEntry{
					isTab:     true,
					isLastTab: isLastTab,
					wsSlot:    i + 1,
					wsID:      st.WorkspaceID,
					tabID:     tab.ID,
					ws:        st,
					tab:       tab,
				})
				if len(tab.Panes) > 1 && a.sidebarTabExpanded[sidebarTabKey{wsID: st.WorkspaceID, tabID: tab.ID}] {
					for k, pane := range tab.Panes {
						entries = append(entries, sidebarEntry{
							isPane:        true,
							isLastPane:    k == len(tab.Panes)-1,
							isLastTab:     isLastTab,
							parentHasTabs: true,
							wsSlot:        i + 1,
							wsID:          st.WorkspaceID,
							tabID:         tab.ID,
							paneID:        pane.ID,
							ws:            st,
							tab:           tab,
							pane:          pane,
						})
					}
				}
			}
		} else if len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1 {
			onlyTab := st.Tabs[0]
			for k, pane := range onlyTab.Panes {
				entries = append(entries, sidebarEntry{
					isPane:     true,
					isLastPane: k == len(onlyTab.Panes)-1,
					wsSlot:     i + 1,
					wsID:       st.WorkspaceID,
					tabID:      onlyTab.ID,
					paneID:     pane.ID,
					ws:         st,
					tab:        onlyTab,
					pane:       pane,
				})
			}
		}
	}
	if a.sidebarMode == sidebarAgents {
		sortAgentSidebarEntries(entries, a.attention.unreadDone)
	}
	return entries
}

func (a *App) paneStatusBadge(state string, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch state {
	case "open", "detected":
		return pick("◇", "-"), rowSt.Foreground(a.palette.Muted)
	case "active":
		return pick("◆", "+"), rowSt.Foreground(a.palette.Info)
	case "permission", "blocked":
		return pick("⚠", "!"), rowSt.Foreground(a.palette.Warning).Bold(true)
	case "running":
		return pick("●", "*"), rowSt.Foreground(a.palette.Info).Bold(true)
	case "error":
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case "done":
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	case "idle":
		return pick("○", "."), rowSt.Foreground(a.palette.Muted)
	default:
		return "", rowSt
	}
}

// statusChip keeps native and hooked agent headers on the same icon and
// color scheme, without changing the text of mode or permission prompts.
func (a *App) statusChip(state, label string) (string, tcell.Style) {
	icon, st := a.paneStatusBadge(state, a.styles.Base)
	if state == "running" {
		icon = spinnerGlyph(a.animFrame, a.ascii)
	}
	if icon == "" {
		return label, st
	}
	return icon + " " + label, st.Bold(state != "idle")
}
