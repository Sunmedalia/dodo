package tui

import (
	"fmt"

	"dodo/internal/core"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

func (a *App) jumpToPermission() {
	from := a.currentView()
	ws, tabID, p, perm := a.navPort().JumpToPendingPermissionIn(!a.viewOverride)
	if perm == nil {
		a.Toast("No pending permissions")
		return
	}
	if a.viewOverride && ws != nil {
		a.viewWSID = ws.ID
		if tabID > 0 {
			a.viewTabID = tabID
		}
	}
	a.SyncFocusWithActivePane()
	if p != nil {
		a.rememberNotificationJump(from, p.ID)
	}
	if p != nil && p.Kind == core.PaneTerminal {
		a.Toast(fmt.Sprintf("Permission needed in %s (%s): %s", ws.DisplayTitle(), perm.AgentName, perm.Title))
		return
	}
	a.Toast(fmt.Sprintf("Permission needed in %s: %s (press a/A/r)", ws.DisplayTitle(), perm.Title))
}

func (a *App) handleSidebarKey(e *tcell.EventKey, name string) {
	entries := a.sidebarEntries()
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}
	if e != nil && e.Key() == tcell.KeyRune && e.Str() == "G" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		if len(entries) > 0 {
			a.sidebarIdx = len(entries) - 1
			a.sidebarFollowCursor = true
		}
		return
	}
	if a.sidebarMode == sidebarGroups {
		switch name {
		case "n":
			a.openGroupCreateModal(0)
			return
		case "a":
			a.toggleShowArchivedGroups()
			return
		case "m", "space":
			if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				a.openGroupMembers(entries[a.sidebarIdx].groupID)
			}
			return
		case "r":
			if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				e := entries[a.sidebarIdx]
				a.openGroupTopicModal(e.groupID, e.groupName)
			}
			return
		case "x", "delete":
			if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
				e := entries[a.sidebarIdx]
				a.confirmDeleteGroup(e.groupID, e.groupName)
			}
			return
		case "t":
			return
		}
	}
	switch name {
	case "escape":
		a.SyncFocusWithActivePane()
	case "tab":
		a.setSidebarMode((a.sidebarMode + 1) % sidebarModeCount)
	case "backtab", "shift+tab":
		a.setSidebarMode((a.sidebarMode + sidebarModeCount - 1) % sidebarModeCount)
	case "space":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if !e.isTab && !e.isPane && (e.ws.TabCount > 1 || (len(e.ws.Tabs) == 1 && len(e.ws.Tabs[0].Panes) > 1)) {
				if a.sidebarExpanded == nil {
					a.sidebarExpanded = map[int]bool{}
				}
				a.sidebarExpanded[e.wsID] = !a.sidebarExpanded[e.wsID]
			} else if e.isTab && len(e.tab.Panes) > 1 {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				k := sidebarTabKey{wsID: e.wsID, tabID: e.tabID}
				a.sidebarTabExpanded[k] = !a.sidebarTabExpanded[k]
			}
		}
	case "p":
		if a.sidebarMode == sidebarSpaces {
			a.toggleSidebarShowPanes()
		}
	case "l", "right":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if !e.isTab && !e.isPane && (e.ws.TabCount > 1 || (len(e.ws.Tabs) == 1 && len(e.ws.Tabs[0].Panes) > 1)) && !a.sidebarExpanded[e.wsID] {
				if a.sidebarExpanded == nil {
					a.sidebarExpanded = map[int]bool{}
				}
				a.sidebarExpanded[e.wsID] = true
				return
			}
			k := sidebarTabKey{wsID: e.wsID, tabID: e.tabID}
			if e.isTab && len(e.tab.Panes) > 1 && !a.sidebarTabExpanded[k] {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				a.sidebarTabExpanded[k] = true
				return
			}
		}
		a.SyncFocusWithActivePane()
	case "h", "left":
		if a.sidebarMode != sidebarSpaces {
			a.setSidebarMode((a.sidebarMode + sidebarModeCount - 1) % sidebarModeCount)
			return
		}
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			k := sidebarTabKey{wsID: e.wsID, tabID: e.tabID}
			if e.isPane && e.parentHasTabs && a.sidebarTabExpanded[k] {
				delete(a.sidebarTabExpanded, k)
				for i := a.sidebarIdx - 1; i >= 0; i-- {
					if entries[i].isTab && entries[i].wsID == e.wsID && entries[i].tabID == e.tabID {
						a.sidebarIdx = i
						a.sidebarFollowCursor = true
						break
					}
				}
				return
			}
			if e.isTab && a.sidebarTabExpanded[k] {
				delete(a.sidebarTabExpanded, k)
				return
			}
			if a.sidebarExpanded[e.wsID] {
				delete(a.sidebarExpanded, e.wsID)
				for i := a.sidebarIdx; i >= 0; i-- {
					if !entries[i].isTab && !entries[i].isPane && entries[i].wsID == e.wsID {
						a.sidebarIdx = i
						a.sidebarFollowCursor = true
						break
					}
				}
			}
		}
	case "j", "down":
		if a.sidebarIdx+1 < len(entries) {
			a.sidebarIdx++
			a.sidebarFollowCursor = true
		}
	case "k", "up":
		if a.sidebarIdx > 0 {
			a.sidebarIdx--
			a.sidebarFollowCursor = true
		}
	case "g", "home":
		if len(entries) > 0 {
			a.sidebarIdx = 0
			a.sidebarScroll = 0
			a.sidebarFollowCursor = true
		}
	case "G", "shift+g", "end":
		if len(entries) > 0 {
			a.sidebarIdx = len(entries) - 1
			a.sidebarFollowCursor = true
		}
	case "pageup":
		if len(entries) > 0 {
			step := max(1, a.sidebarListRect.H)
			if a.sidebarMode != sidebarSpaces {
				step = max(1, step/2)
			}
			a.sidebarIdx = max(0, a.sidebarIdx-step)
			a.sidebarFollowCursor = true
		}
	case "pagedown":
		if len(entries) > 0 {
			step := max(1, a.sidebarListRect.H)
			if a.sidebarMode != sidebarSpaces {
				step = max(1, step/2)
			}
			a.sidebarIdx = min(len(entries)-1, a.sidebarIdx+step)
			a.sidebarFollowCursor = true
		}
	case "/":
		switch a.sidebarMode {
		case sidebarAgents:
			a.openAgentSwitcher("")
		case sidebarGroups:
			a.openGroupSwitcherModal(0)
		default:
			a.openJumpPaneModal()
		}
	case "enter":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			switch {
			case a.sidebarMode == sidebarGroups:
				a.openGroupPaneWithID(e.groupID)
			case a.sidebarMode == sidebarAgents:
				a.focusAgentPane(e.paneID)
			case e.isPane:
				a.switchWorkspaceTab(e.wsID, e.tabID)
				if e.pane.Hidden {
					a.restorePane(e.paneID)
				} else {
					a.focusPane(e.paneID)
				}
				a.SyncFocusWithActivePane()
			case e.isTab:
				a.switchWorkspaceTab(e.wsID, e.tabID)
			default:
				a.switchWorkspaceByID(e.wsID)
			}
		}
	case "t":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			a.switchWorkspaceByID(entries[a.sidebarIdx].wsID)
		}
		a.openNewTabPickerModal()
	case "n":
		if a.sidebarMode == sidebarAgents {
			a.openNewTabPickerModal()
			return
		}
		a.openNewWorkspaceModal()
	case "x", "delete":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			switch {
			case e.isPane:
				a.closePane(e.paneID)
			case e.isTab:
				a.closeWorkspaceTab(e.wsID, e.tabID)
			default:
				a.closeWorkspace(e.wsID)
			}
		}
	case "r":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			switch {
			case e.isTab:
				a.switchWorkspaceTab(e.wsID, e.tabID)
				a.openRenameTabModalFor(e.wsID, e.tabID)
			case e.isPane:
				a.openRenamePaneModal(e.paneID)
			default:
				a.openRenameWorkspaceModal(e.wsID)
			}
		}
	}
}

func (a *App) clientMouseBtns() tcell.ButtonMask {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.lastMouseBtns
		}
	}
	return a.lastMouseBtns
}

func (a *App) setClientMouseBtns(btns tcell.ButtonMask) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.lastMouseBtns = btns
			return
		}
	}
	a.lastMouseBtns = btns
}

func tcellMouseModsToUV(m tcell.ModMask) uv.KeyMod {
	var out uv.KeyMod
	if m&tcell.ModShift != 0 {
		out |= uv.ModShift
	}
	if m&tcell.ModAlt != 0 {
		out |= uv.ModAlt
	}
	if m&tcell.ModCtrl != 0 {
		out |= uv.ModCtrl
	}
	return out
}

const ptyClickButtonsMask = tcell.ButtonPrimary | tcell.ButtonSecondary | tcell.ButtonMiddle

func (a *App) forwardPTYMouseToPane(p *core.Pane, x, y int, btns, prevBtns tcell.ButtonMask, mod tcell.ModMask) bool {
	if p == nil || p.Kind != core.PaneTerminal {
		return false
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return false
	}
	r := a.paneContentRect(p)
	if r.W <= 0 || r.H <= 0 {
		return false
	}

	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()
	if tab.Exited || tab.Session == nil || !tab.Session.MouseReporting {
		return false
	}

	cx, cy := clampToRect(x, y, r)
	relX := cx - r.X
	relY := cy - r.Y
	uvMod := tcellMouseModsToUV(mod)

	btnMap := []struct {
		mask tcell.ButtonMask
		btn  uv.MouseButton
	}{
		{tcell.ButtonPrimary, uv.MouseLeft},
		{tcell.ButtonSecondary, uv.MouseRight},
		{tcell.ButtonMiddle, uv.MouseMiddle},
	}

	sentEdge := false
	for _, bm := range btnMap {
		wasDown := prevBtns&bm.mask != 0
		isDown := btns&bm.mask != 0
		if isDown && !wasDown {
			tab.Session.Mouse(uv.MouseClickEvent{X: relX, Y: relY, Button: bm.btn, Mod: uvMod})
			sentEdge = true
		} else if !isDown && wasDown {
			tab.Session.Mouse(uv.MouseReleaseEvent{X: relX, Y: relY, Button: bm.btn, Mod: uvMod})
			sentEdge = true
		}
	}
	if !sentEdge {
		heldBtn := uv.MouseNone
		switch {
		case btns&tcell.ButtonPrimary != 0:
			heldBtn = uv.MouseLeft
		case btns&tcell.ButtonSecondary != 0:
			heldBtn = uv.MouseRight
		case btns&tcell.ButtonMiddle != 0:
			heldBtn = uv.MouseMiddle
		}
		tab.Session.Mouse(uv.MouseMotionEvent{X: relX, Y: relY, Button: heldBtn, Mod: uvMod})
	}
	return true
}
