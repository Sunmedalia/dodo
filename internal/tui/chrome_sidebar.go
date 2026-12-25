package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// drawSidebar renders the left workspace, tab, and optional pane/agent tree.
func (a *App) drawSidebar() {
	r := a.sidebarRect
	a.fill(r, a.styles.Surface)
	a.sidebarListRect = core.Rect{}
	a.sidebarTotalRows = 0
	if r.W < 8 || r.H < 4 {
		return
	}

	focused := a.focus == FocusSidebar && a.modal == nil && a.formModal == nil && !a.hasVisibleFloatingPopup()
	entries := a.sidebarEntries()
	a.groupCtrl.drawSidebarTabs(r)
	if prev := a.sidebarAnchor; focused && prev.idx == a.sidebarIdx && (prev.ws != 0 || prev.groupID != "") {
		for i, e := range entries {
			if a.sidebarMode == sidebarGroups {
				if e.groupID == prev.groupID {
					a.sidebarIdx = i
					break
				}
			} else if e.wsID == prev.ws && e.tabID == prev.tab && e.paneID == prev.pane {
				a.sidebarIdx = i
				break
			}
		}
	}
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}

	if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
		e := entries[a.sidebarIdx]
		a.sidebarAnchor = sidebarSelection{a.sidebarIdx, e.wsID, e.tabID, e.paneID, e.groupID}
	} else {
		a.sidebarAnchor = sidebarSelection{}
	}
	listY := r.Y + 2
	listMaxY := r.Y + r.H - 2
	availRows := max(1, listMaxY-listY)

	entryRows := func(e sidebarEntry) int {
		if a.sidebarMode != sidebarSpaces {
			return 2
		}
		if !e.isTab && !e.isPane {
			rows := 1
			if e.ws.Branch != "" && e.ws.Branch != e.ws.Title {
				rows++
			}
			return rows
		}
		return 1
	}

	rowStart := make([]int, len(entries))
	totalRows := 0
	for i, e := range entries {
		rowStart[i] = totalRows
		totalRows += entryRows(e)
	}
	hasSB := totalRows > availRows && r.W >= 12
	contentW := r.W
	if hasSB {
		contentW--
	}
	a.sidebarListRect = core.Rect{X: r.X, Y: listY, W: contentW, H: availRows}
	a.sidebarTotalRows = totalRows
	maxScroll := max(0, totalRows-availRows)
	a.sidebarScroll = max(0, min(maxScroll, a.sidebarScroll))
	if a.sidebarFollowCursor && a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
		selTop := rowStart[a.sidebarIdx]
		selBot := selTop + entryRows(entries[a.sidebarIdx])
		if selTop < a.sidebarScroll {
			a.sidebarScroll = selTop
		} else if selBot > a.sidebarScroll+availRows {
			a.sidebarScroll = selBot - availRows
		}
		a.sidebarScroll = max(0, min(maxScroll, a.sidebarScroll))
	}

	// Subtle top & bottom divider lines with clickable overflow arrows.
	rule := "─"
	if a.ascii {
		rule = "-"
	}
	ruleSt := a.styles.Surface.Foreground(a.palette.Border)
	if r.Y+1 < r.Y+r.H {
		a.putRepeat(r.X, r.Y+1, r.W, rule, ruleSt)
		if a.sidebarScroll > 0 && r.W >= 4 {
			arrow := "↑"
			if a.ascii {
				arrow = "^"
			}
			ax := r.X + r.W - 2
			a.put(ax, r.Y+1, 1, arrow, a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: ax - 1, Y: r.Y + 1, W: 3, H: 1}, func() {
				a.sidebarScroll = max(0, a.sidebarScroll-max(1, availRows-1))
				a.sidebarFollowCursor = false
				a.focusSidebar()
			})
		}
	}
	if listMaxY < r.Y+r.H-1 && listMaxY > r.Y+1 {
		a.putRepeat(r.X, listMaxY, r.W, rule, ruleSt)
		if a.sidebarScroll < maxScroll && r.W >= 4 {
			arrow := "↓"
			if a.ascii {
				arrow = "v"
			}
			ax := r.X + r.W - 2
			a.put(ax, listMaxY, 1, arrow, a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: ax - 1, Y: listMaxY, W: 3, H: 1}, func() {
				a.sidebarScroll = min(maxScroll, a.sidebarScroll+max(1, availRows-1))
				a.sidebarFollowCursor = false
				a.focusSidebar()
			})
		}
	}

	if hasSB {
		a.drawInteractiveScrollbar(r.X+r.W-1, listY, availRows, totalRows, a.sidebarScroll, availRows, func(top int) {
			a.sidebarScroll = top
			a.sidebarFollowCursor = false
		})
	}

	if a.sidebarMode == sidebarGroups && len(entries) == 0 && listY < listMaxY {
		msg := "No groups yet"
		if a.groupList.err != nil {
			msg = a.groupList.err.Error()
		}
		a.put(r.X+2, listY, max(0, contentW-3), a.fit(msg, max(0, contentW-3)), a.styles.Muted)
	}
	if a.sidebarMode == sidebarAgents && len(entries) == 0 && listY < listMaxY {
		a.put(r.X+2, listY, max(0, contentW-3), a.fit("No agents", max(0, contentW-3)), a.styles.Surface.Foreground(a.palette.Muted))
	}

	for idx, e := range entries {
		eTop := rowStart[idx]
		eH := entryRows(e)
		if eTop+eH <= a.sidebarScroll {
			continue
		}
		if eTop >= a.sidebarScroll+availRows {
			break
		}
		y := listY + eTop - a.sidebarScroll
		if a.sidebarMode != sidebarSpaces {
			rr := core.Rect{X: r.X, Y: y, W: contentW, H: eH}
			if a.sidebarMode == sidebarGroups {
				a.groupCtrl.drawGroupRow(rr, listY, listMaxY, e, idx, focused)
			} else {
				a.drawAgentRow(rr, listY, listMaxY, e, idx, focused)
			}
			continue
		}

		if !e.isTab && !e.isPane {
			st := e.ws
			wsID := e.wsID
			entryIdx := idx
			if y >= listY && y < listMaxY {
				rowR := core.Rect{X: r.X, Y: y, W: contentW, H: 1}
				rowSt := a.styles.Surface.Foreground(a.palette.Muted)
				hasCurrentChild := false
				if st.Active {
					for _, child := range entries[idx+1:] {
						if child.wsID != e.wsID {
							break
						}
						if child.tab.Active && (child.isTab || child.pane.Active) {
							hasCurrentChild = true
							break
						}
					}
				}
				if hasCurrentChild {
					rowSt = a.styles.Surface.Foreground(a.palette.FG).Bold(true)
				} else if st.Active {
					rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
					a.fill(rowR, rowSt)
					if !a.sidebarExpanded[st.WorkspaceID] {
						mark := "┃"
						if a.ascii {
							mark = ">"
						}
						a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
					}
				}
				if focused && idx == a.sidebarIdx {
					rowSt = a.styles.Selection
					a.fill(rowR, rowSt)
				}

				expandable := st.TabCount > 1 || (len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1)
				caretW := 0
				if expandable {
					expMark := a.caretRight()
					if a.sidebarExpanded[st.WorkspaceID] {
						expMark = a.caretDown()
					}
					a.put(r.X+1, y, 1, expMark, rowSt.Foreground(a.palette.Muted))
					caretW = 2
				}

				badge, badgeSt := a.workspaceBadge(st, rowSt)
				countPill := ""
				countPillW := 0
				if expandable && !a.sidebarExpanded[st.WorkspaceID] {
					if st.TabCount > 1 {
						countPill = fmt.Sprintf("%dt", st.TabCount)
					} else if len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1 {
						countPill = fmt.Sprintf("%dp", len(st.Tabs[0].Panes))
					}
					countPillW = displayWidth(countPill)
				}
				bw := displayWidth(badge)
				rightUsed := 0
				closeX := -1
				if contentW >= 14 && focused && idx == a.sidebarIdx {
					closeGlyph := "×"
					if a.ascii {
						closeGlyph = "x"
					}
					closeX = r.X + contentW - 2
					closeSt := rowSt.Foreground(a.palette.Muted)
					a.put(closeX, y, 1, closeGlyph, closeSt)
					rightUsed += 2
				}
				if bw > 0 && contentW > rightUsed+bw+6 {
					a.put(r.X+contentW-rightUsed-bw-1, y, bw, badge, badgeSt)
					rightUsed += bw + 1
				}
				countX := -1
				if countPillW > 0 && contentW > rightUsed+countPillW+7 {
					pad := 1
					if rightUsed == 0 {
						pad = 2
					}
					countX = r.X + contentW - pad - rightUsed - countPillW
					a.put(countX, y, countPillW, countPill, rowSt.Foreground(a.palette.Muted))
					rightUsed += countPillW + pad
				}

				labelX := r.X + 3
				label := fmt.Sprintf("%d %s", e.wsSlot, st.Title)
				avail := max(2, r.X+contentW-rightUsed-1-labelX)
				a.put(labelX, y, avail, a.fit(label, avail), rowSt)

				// Register full-row click first so leading glyph has no dead zone,
				// then small controls on top (clicks are matched in reverse order).
				a.registerClick(rowR, func() {
					a.sidebarIdx = entryIdx
					a.sidebarFollowCursor = true
					a.switchWorkspaceByID(wsID)
					a.focusSidebar()
				})
				if st.Active {
					dblX := r.X
					if caretW > 0 {
						dblX = r.X + 3
					}
					dblW := max(1, r.X+contentW-rightUsed-dblX)
					a.registerDoubleClick(core.Rect{X: dblX, Y: y, W: dblW, H: 1}, func() {
						a.sidebarIdx = entryIdx
						a.modalCtrl.openRenameWorkspaceModal(wsID)
					})
				}
				if expandable {
					a.registerClick(core.Rect{X: r.X + 1, Y: y, W: 2, H: 1}, func() {
						if a.sidebarExpanded == nil {
							a.sidebarExpanded = map[int]bool{}
						}
						a.sidebarExpanded[wsID] = !a.sidebarExpanded[wsID]
						a.focusSidebar()
					})
				}
				if countX >= 0 {
					a.registerClick(core.Rect{X: countX, Y: y, W: countPillW, H: 1}, func() {
						if a.sidebarExpanded == nil {
							a.sidebarExpanded = map[int]bool{}
						}
						a.sidebarExpanded[wsID] = !a.sidebarExpanded[wsID]
						a.focusSidebar()
					})
				}
				if closeX >= 0 {
					a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
						a.closeWorkspace(wsID)
					})
				}
				a.registerRightClick(rowR, func() {
					a.modalCtrl.openWorkspaceContextMenu(rowR, wsID)
				})
			}

			branchY := y + 1
			if st.Branch != "" && st.Branch != st.Title && branchY >= listY && branchY < listMaxY {
				sub := "⎇ " + strings.TrimPrefix(st.Branch, "dodo/")
				if a.ascii {
					sub = "git:" + strings.TrimPrefix(st.Branch, "dodo/")
				}
				a.put(r.X+4, branchY, max(0, contentW-5), a.fit(sub, max(0, contentW-5)), a.styles.Surface.Foreground(a.palette.Disabled))
				branchRowRect := core.Rect{X: r.X, Y: branchY, W: contentW, H: 1}
				wasActive := st.Active
				a.registerClick(branchRowRect, func() {
					a.sidebarIdx = entryIdx
					a.sidebarFollowCursor = true
					if wasActive {
						a.gitCtrl.openBranchDropdown(branchRowRect)
						return
					}
					a.switchWorkspaceByID(wsID)
					a.focusSidebar()
				})
				a.registerRightClick(branchRowRect, func() {
					a.modalCtrl.openWorkspaceContextMenu(branchRowRect, wsID)
				})
			}
			continue
		}

		if y < listY || y >= listMaxY {
			continue
		}
		rowR := core.Rect{X: r.X, Y: y, W: contentW, H: 1}

		if e.isPane {
			isCurrentPane := e.ws.Active && e.tab.Active && e.pane.Active && !e.pane.Hidden
			rowSt := a.styles.Surface.Foreground(a.palette.Muted)
			treeSt := a.styles.Surface.Foreground(a.palette.Disabled)
			if e.pane.Hidden {
				rowSt = a.styles.Surface.Foreground(a.palette.Disabled)
			} else if isCurrentPane {
				rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
				treeSt = a.styles.Raised.Foreground(a.palette.Accent)
				a.fill(rowR, rowSt)
				mark := "┃"
				if a.ascii {
					mark = ">"
				}
				a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			} else if e.pane.AgentName != "" {
				rowSt = a.styles.Surface.Foreground(a.palette.FG)
			}
			if focused && idx == a.sidebarIdx {
				rowSt = a.styles.Selection.Bold(true)
				treeSt = a.styles.Selection.Foreground(a.palette.Accent)
				a.fill(rowR, rowSt)
			}

			var branchGlyph string
			if e.parentHasTabs {
				lead := "│ "
				if e.isLastTab {
					lead = "  "
				}
				conn := "├─ "
				if e.isLastPane {
					conn = "└─ "
				}
				if a.ascii {
					if e.isLastTab {
						lead = "  "
					} else {
						lead = "| "
					}
					conn = "|- "
					if e.isLastPane {
						conn = `\- `
					}
				}
				branchGlyph = lead + conn
			} else {
				branchGlyph = "├─ "
				if e.isLastPane {
					branchGlyph = "└─ "
				}
				if a.ascii {
					branchGlyph = "|- "
					if e.isLastPane {
						branchGlyph = `\- `
					}
				}
			}

			prefixX := r.X + 2
			pw := a.put(prefixX, y, max(0, contentW-3), branchGlyph, treeSt)

			rightW := 0
			pBadge, pBadgeSt := a.paneStatusBadge(e.pane.State, rowSt)
			if pBadge != "" && contentW > displayWidth(pBadge)+pw+5 {
				bw := displayWidth(pBadge)
				a.put(r.X+contentW-bw-1, y, bw, pBadge, pBadgeSt)
				rightW = bw + 1
			}
			wsID, tabID, paneID, hidden := e.wsID, e.tabID, e.paneID, e.pane.Hidden
			entryIdx := idx
			closeW := 0
			closeX := -1
			if focused && idx == a.sidebarIdx && contentW >= 16 && a.workspaceQueryPort().CanClosePane(paneID) {
				closeGlyph := "×"
				if a.ascii {
					closeGlyph = "x"
				}
				candX := r.X + contentW - 2 - rightW
				if candX > prefixX+pw+3 {
					closeX = candX
					a.put(closeX, y, 1, closeGlyph, rowSt.Foreground(a.palette.Muted))
					closeW = 2
				}
			}

			paneLabel := e.pane.Title
			if !e.pane.CustomTitle && e.pane.AgentName != "" {
				paneLabel = e.pane.AgentName
				if e.pane.Tool != "" && e.pane.State == "running" {
					paneLabel += a.dotSep() + e.pane.Tool
				}
			}
			if e.pane.Hidden {
				paneLabel += " (hidden)"
			}
			labelX := prefixX + pw
			avail := max(1, r.X+contentW-1-rightW-closeW-labelX)
			a.put(labelX, y, avail, a.fit(paneLabel, avail), rowSt)

			// Full-row click first; close button registered last so it wins.
			a.registerClick(rowR, func() {
				a.sidebarIdx = entryIdx
				a.sidebarFollowCursor = true
				a.switchWorkspaceTab(wsID, tabID)
				if hidden {
					a.restorePane(paneID)
				} else {
					a.focusPane(paneID)
				}
				a.SyncFocusWithActivePane()
			})
			if closeX >= 0 {
				a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
					a.closePane(paneID)
				})
			}
			a.registerRightClick(rowR, func() {
				a.modalCtrl.openPaneContextMenu(rowR, wsID, tabID, paneID, hidden)
			})
			continue
		}

		// Child tab row under its workspace.
		isCurrentTab := e.ws.Active && e.tab.Active
		rowSt := a.styles.Surface.Foreground(a.palette.Muted)
		treeSt := a.styles.Surface.Foreground(a.palette.Disabled)
		if isCurrentTab {
			rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
			treeSt = a.styles.Raised.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
			if !(len(e.tab.Panes) > 1 && a.sidebarTabExpanded[sidebarTabKey{wsID: e.wsID, tabID: e.tabID}]) {
				mark := "┃"
				if a.ascii {
					mark = ">"
				}
				a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			}
		} else if e.tab.Active {
			rowSt = a.styles.Surface.Foreground(a.palette.FG)
		}
		if focused && idx == a.sidebarIdx {
			rowSt = a.styles.Selection.Bold(true)
			treeSt = a.styles.Selection.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
		}

		branchGlyph := "├─ "
		if e.isLastTab {
			branchGlyph = "└─ "
		}
		if a.ascii {
			branchGlyph = "|- "
			if e.isLastTab {
				branchGlyph = `\- `
			}
		}
		prefixX := r.X + 2
		pw := a.put(prefixX, y, max(0, contentW-3), branchGlyph, treeSt)

		wsID, tabID := e.wsID, e.tabID
		entryIdx := idx
		k := sidebarTabKey{wsID: wsID, tabID: tabID}
		caretW := 0
		caretX := -1
		if len(e.tab.Panes) > 1 {
			expMark := a.caretRight()
			if a.sidebarTabExpanded[k] {
				expMark = a.caretDown()
			}
			cx := prefixX + pw
			if cx+1 < r.X+contentW {
				caretX = cx
				a.put(cx, y, 1, expMark, rowSt.Foreground(a.palette.Muted))
				caretW = 2
			}
		}

		rightW := 0
		tabBadge, tabBadgeSt := a.tabBadge(e.tab, rowSt)
		if tabBadge != "" && contentW > displayWidth(tabBadge)+pw+caretW+5 {
			bw := displayWidth(tabBadge)
			a.put(r.X+contentW-bw-1, y, bw, tabBadge, tabBadgeSt)
			rightW = bw + 1
		}
		closeW := 0
		closeX := -1
		if focused && idx == a.sidebarIdx && contentW >= 14 {
			closeGlyph := "×"
			if a.ascii {
				closeGlyph = "x"
			}
			candX := r.X + contentW - 2 - rightW
			if candX > prefixX+pw+caretW+3 {
				closeX = candX
				a.put(closeX, y, 1, closeGlyph, rowSt.Foreground(a.palette.Muted))
				closeW = 2
			}
		}

		panePillX := -1
		panePillW := 0
		if len(e.tab.Panes) > 1 && !a.sidebarTabExpanded[k] {
			panePill := fmt.Sprintf("%dp", len(e.tab.Panes))
			panePillW = displayWidth(panePill)
			if r.X+contentW-1-rightW-closeW-panePillW > prefixX+pw+caretW+4 {
				panePillX = r.X + contentW - 1 - rightW - closeW - panePillW
				a.put(panePillX, y, panePillW, panePill, rowSt.Foreground(a.palette.Muted))
				rightW += panePillW + 1
			}
		}

		labelX := prefixX + pw + caretW
		avail := max(1, r.X+contentW-1-rightW-closeW-labelX)
		a.put(labelX, y, avail, a.fit(e.tab.Label(), avail), rowSt)

		// Full-row click first so tree connector has no dead zone;
		// caret, pill, and close button registered after so they win.
		a.registerClick(rowR, func() {
			a.sidebarIdx = entryIdx
			a.sidebarFollowCursor = true
			a.switchWorkspaceTab(wsID, tabID)
			a.focusSidebar()
		})
		if isCurrentTab {
			dblX := r.X
			if caretW > 0 {
				dblX = labelX
			}
			dblW := max(1, r.X+contentW-closeW-rightW-dblX)
			a.registerDoubleClick(core.Rect{X: dblX, Y: y, W: dblW, H: 1}, func() {
				a.sidebarIdx = entryIdx
				a.modalCtrl.openRenameTabModalFor(wsID, tabID)
			})
		}
		if caretX >= 0 {
			a.registerClick(core.Rect{X: caretX, Y: y, W: 2, H: 1}, func() {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				a.sidebarTabExpanded[k] = !a.sidebarTabExpanded[k]
				a.focusSidebar()
			})
		}
		if panePillX >= 0 {
			a.registerClick(core.Rect{X: panePillX, Y: y, W: panePillW, H: 1}, func() {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				a.sidebarTabExpanded[k] = !a.sidebarTabExpanded[k]
				a.focusSidebar()
			})
		}
		if closeX >= 0 {
			a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
				a.closeWorkspaceTab(wsID, tabID)
			})
		}
		a.registerRightClick(rowR, func() {
			a.modalCtrl.openTabContextMenu(rowR, wsID, tabID)
		})
	}

	a.drawSidebarFooterDock(core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, entries)
}

func (a *App) drawSidebarFooterDock(r core.Rect, entries []sidebarEntry) {
	a.fill(r, a.styles.Raised)
	if r.W < 6 || r.H <= 0 {
		return
	}
	type dockAction struct {
		label string
		style tcell.Style
		fn    func()
	}
	accentSt := a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	mutedSt := a.styles.Raised.Foreground(a.palette.Muted)

	var actions []dockAction
	switch a.sidebarMode {
	case sidebarAgents:
		findLbl := "Find"
		if r.W >= 24 {
			findLbl = "Find agent"
		}
		actions = append(actions, dockAction{findLbl, accentSt, func() { a.agentCtrl.openAgentSwitcher("") }})
		if r.W >= 20 {
			actions = append(actions, dockAction{"+ New", mutedSt, a.modalCtrl.openNewTabPickerModal})
		}
		if r.W >= 25 {
			unread := a.frameGlobalStats().UnreadInbox
			lbl := "Inbox"
			st := mutedSt
			if unread > 0 {
				mark := "✉"
				if a.ascii {
					mark = "M"
				}
				lbl = fmt.Sprintf("%s%d", mark, unread)
				st = a.styles.Raised.Foreground(a.palette.Info).Bold(true)
			}
			actions = append(actions, dockAction{lbl, st, a.inboxCtrl.openInboxPane})
		}
	case sidebarGroups:
		actions = append(actions, dockAction{"+ Group", accentSt, func() { a.modalCtrl.openGroupCreateModal(0) }})
		if r.W >= 20 {
			actions = append(actions, dockAction{"Switch", mutedSt, func() { a.modalCtrl.openGroupSwitcherModal(0) }})
		}
		if r.W >= 27 {
			gid := a.groupQueryPort().GroupPaneID(a.currentView().ActivePaneID)
			if gid == "" && a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				gid = entries[a.sidebarIdx].groupID
			}
			if gid != "" {
				actions = append(actions, dockAction{"Policy", mutedSt, func() { a.modalCtrl.openGroupPolicyModal(gid) }})
			}
		}
	default:
		actions = append(actions, dockAction{"+ Space", accentSt, a.modalCtrl.openNewWorkspaceModal})
		if r.W >= 18 {
			actions = append(actions, dockAction{"+ Tab", mutedSt, a.modalCtrl.openNewTabPickerModal})
		}
		if r.W >= 28 {
			actions = append(actions, dockAction{"Settings", mutedSt, a.settingsCtrl.openConfigPane})
		} else if r.W >= 22 {
			lbl := "⚙"
			if a.ascii {
				lbl = "Cfg"
			}
			actions = append(actions, dockAction{lbl, mutedSt, a.settingsCtrl.openConfigPane})
		}
	}

	gap := 2
	totalW := func(g int) int {
		sum := 0
		for i, act := range actions {
			if i > 0 {
				sum += g
			}
			sum += displayWidth(act.label)
		}
		return sum
	}
	if totalW(gap) > r.W-2 {
		gap = 1
	}
	if totalW(gap) > r.W && len(actions) > 1 {
		actions = actions[:1]
	}
	tw := totalW(gap)
	x := r.X + max(0, (r.W-tw)/2)
	end := r.X + r.W
	for i, act := range actions {
		if i > 0 {
			x += gap
		}
		w := displayWidth(act.label)
		if x+w > end {
			break
		}
		a.put(x, r.Y, w, act.label, act.style)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, act.fn)
		x += w
	}
}

func (a *App) tabBadge(tab core.WorkspaceTabStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case tab.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), tab.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case tab.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case tab.RunningCount > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), tab.RunningCount), rowSt.Foreground(a.palette.Info).Bold(true)
	case a.tabHasUnreadDone(tab):
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	default:
		return "", rowSt
	}
}
