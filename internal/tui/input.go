package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// normalizeKey converts a tcell.EventKey into a canonical lowercase key name
// like "ctrl+k", "alt+t", "alt+enter", "shift+tab", "escape", "a".
func normalizeKey(e *tcell.EventKey) string {
	k := e.Key()
	m := e.Modifiers()
	name := ""
	switch {
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		name = string(rune('a' + k - tcell.KeyCtrlA))
		if m&tcell.ModAlt == 0 || m&tcell.ModCtrl != 0 {
			m |= tcell.ModCtrl
		}
	case k == tcell.KeyRune:
		s := e.Str()
		if len(s) == 1 && s[0] >= 'A' && s[0] <= 'Z' && m&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			m |= tcell.ModShift
		}
		name = strings.ToLower(s)
	case k >= 32 && k < 127:
		if k >= 'A' && k <= 'Z' && m&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			m |= tcell.ModShift
		}
		name = strings.ToLower(string(rune(k)))
	case k == tcell.KeyNUL:
		name = "space"
		m |= tcell.ModCtrl
	case k == tcell.KeyBacktab:
		name = "tab"
		m |= tcell.ModShift
	case k == tcell.KeyPgUp:
		name = "pageup"
	case k == tcell.KeyPgDn:
		name = "pagedown"
	case k == tcell.KeyEsc:
		name = "escape"
	case k == tcell.KeyEnter:
		name = "enter"
	case k == tcell.KeyTab:
		name = "tab"
	case k == tcell.KeyBackspace:
		name = "backspace"
	case k == tcell.KeyDelete:
		name = "delete"
	case k == tcell.KeyUp:
		name = "up"
	case k == tcell.KeyDown:
		name = "down"
	case k == tcell.KeyLeft:
		name = "left"
	case k == tcell.KeyRight:
		name = "right"
	case k == tcell.KeyHome:
		name = "home"
	case k == tcell.KeyEnd:
		name = "end"
	default:
		name = strings.ToLower(tcell.KeyNames[k])
	}
	if name == " " {
		name = "space"
	}
	var prefix strings.Builder
	if m&tcell.ModCtrl != 0 {
		prefix.WriteString("ctrl+")
	}
	if m&tcell.ModAlt != 0 {
		prefix.WriteString("alt+")
	}
	if m&tcell.ModShift != 0 {
		prefix.WriteString("shift+")
	}
	return prefix.String() + name
}

// HandleEvent processes a single tcell event on the UI event loop.
func (a *App) HandleEvent(ev tcell.Event) {
	switch e := ev.(type) {
	case *tcell.EventResize:
		if a.screen != nil && a.mirror == nil {
			a.screen.Sync()
		}
	case *tcell.EventKey:
		a.handleKey(e)
	case *tcell.EventPaste:
		// Bracketed paste boundaries are handled seamlessly via key/rune events.
	case *tcell.EventMouse:
		a.handleMouse(e)
	}
}

func (a *App) clientPrefix() string {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.prefix
		}
	}
	return a.prefix
}

func (a *App) setClientPrefix(prefix string) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.prefix = prefix
			return
		}
	}
	a.prefix = prefix
}

func (a *App) activePrefix() string {
	if a.mirror != nil {
		return a.mirror.activePrefix()
	}
	return a.prefix
}

// handleKey implements the strict 3-Tier Input Router:
//
//	Tier 1: Modal overlay (blocks everything underneath)
//	Tier 2: Global workbench shortcuts (Alt+... and Ctrl+Space prefix — 100% consistent across all panes)
//	Tier 3: Focused pane local input (strictly by FocusTarget)
func (a *App) handleKey(e *tcell.EventKey) {
	name := normalizeKey(e)

	// --- Tier 1: Modal Overlay ---
	if a.modal != nil {
		a.setClientPrefix("")
		a.handleModalKey(e, name)
		return
	}

	// --- Tier 2a: Armed Ctrl+Space prefix chord (tmux-style fallback for macOS Option) ---
	if a.clientPrefix() == "ctrl+space" {
		a.setClientPrefix("")
		if name == "escape" {
			return
		}
		if a.handlePrefixChord(e, name) {
			return
		}
		a.Toast("Unknown prefix key: " + name)
		return
	}
	if name == "ctrl+space" {
		a.setClientPrefix("ctrl+space")
		return
	}

	// --- Tier 1.5: Floating Popup Terminal Overlay ---
	if a.handleFloatingKey(e, name) {
		return
	}

	// --- Tier 2b: Global Workbench Shortcuts (always work regardless of FocusTarget) ---
	if a.handleGlobalKey(name) {
		return
	}

	// --- Tier 3: Focused Pane Local Input ---
	switch a.focus {
	case FocusSidebar:
		a.handleSidebarKey(e, name)
	case FocusAgentInput, FocusAgentLog:
		a.handleAgentKey(e, name)
	case FocusTerminal:
		a.handleTerminalKey(e, name)
	case FocusDiff:
		a.handleDiffKey(e, name)
	case FocusFiles:
		a.handleFilesKey(e, name)
	case FocusConfig:
		a.handleConfigKey(e, name)
	case FocusInbox:
		a.handleInboxKey(e, name)
	}
}

func (a *App) handleGlobalKey(name string) bool {
	switch name {
	case "ctrl+q":
		if a.daemon != nil {
			// In daemon mode, Ctrl+Q detaches cleanly; use Command Palette -> Quit Daemon to kill.
			a.detachReq = true
		} else {
			a.RequestQuit()
		}
		return true
	case "alt+q":
		if a.daemon != nil {
			a.detachReq = true
		} else {
			a.RequestQuit()
		}
		return true
	case "alt+space":
		a.toggleFloatingPopup()
		return true
	case "ctrl+k", "f1":
		a.openCommandPalette()
		return true
	case "ctrl+p":
		a.openQuickOpenModal()
		return true
	case "ctrl+b":
		a.toggleSidebar()
		return true
	case "alt+a":
		a.focusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return true
	case "alt+t":
		a.togglePane(core.PaneTerminal)
		return true
	case "alt+d":
		a.togglePane(core.PaneDiff)
		return true
	case "alt+f":
		a.togglePane(core.PaneFiles)
		return true
	case "alt+n":
		a.openNewWorkspaceModal()
		return true
	case "alt+shift+n":
		a.openNewTabPickerModal()
		return true
	case "alt+,":
		a.cycleWorkspaceTab(-1)
		return true
	case "alt+.":
		a.cycleWorkspaceTab(1)
		return true
	case "alt+shift+w":
		a.closeActiveTab()
		return true
	case "alt+w":
		a.closeActivePane()
		return true
	case "alt+z":
		a.toggleZoom()
		return true
	case "alt+p":
		a.jumpToPermission()
		return true
	case "alt+i":
		a.openInboxPane()
		return true
	case "alt+v":
		a.openSplitPickerModal(core.SplitHorizontal)
		return true
	case "alt+s":
		a.openSplitPickerModal(core.SplitVertical)
		return true
	case "alt+h", "alt+left":
		wsID, tabID := a.viewScope()
		if !a.mgr.NavigateIn(wsID, tabID, core.DirLeft) && a.sidebarRect.W > 0 {
			a.focus = FocusSidebar
		} else {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+l", "alt+right":
		wsID, tabID := a.viewScope()
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		} else if a.mgr.NavigateIn(wsID, tabID, core.DirRight) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+k", "alt+up":
		wsID, tabID := a.viewScope()
		if a.mgr.NavigateIn(wsID, tabID, core.DirUp) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+j", "alt+down":
		wsID, tabID := a.viewScope()
		if a.mgr.NavigateIn(wsID, tabID, core.DirDown) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "alt+shift+h", "alt+shift+left":
		wsID, tabID := a.viewScope()
		a.mgr.ResizeActiveIn(wsID, tabID, core.DirLeft, 0.05)
		return true
	case "alt+shift+l", "alt+shift+right":
		wsID, tabID := a.viewScope()
		a.mgr.ResizeActiveIn(wsID, tabID, core.DirRight, 0.05)
		return true
	case "alt+shift+k", "alt+shift+up":
		wsID, tabID := a.viewScope()
		a.mgr.ResizeActiveIn(wsID, tabID, core.DirUp, 0.05)
		return true
	case "alt+shift+j", "alt+shift+down":
		wsID, tabID := a.viewScope()
		a.mgr.ResizeActiveIn(wsID, tabID, core.DirDown, 0.05)
		return true
	case "alt+1", "alt+2", "alt+3", "alt+4", "alt+5", "alt+6", "alt+7", "alt+8", "alt+9":
		slot := int(name[len(name)-1] - '0')
		if a.switchWorkspaceByIndex(slot) {
			a.sidebarIdx = slot - 1
		}
		return true
	}
	return false
}

func (a *App) handlePrefixChord(e *tcell.EventKey, name string) bool {
	// Check exact rune casing first for shifted tmux/Zellij chords (S, P, M, {, }, !, =).
	if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		switch e.Str() {
		case "=":
			wsID, tabID := a.viewScope()
			if a.mgr.BalanceLayoutIn(wsID, tabID) {
				a.Toast("Balanced split ratios")
			}
			return true
		case "{":
			wsID, tabID := a.viewScope()
			if a.mgr.SwapActivePaneCycleIn(wsID, tabID, -1) {
				a.Toast("Swapped pane with previous")
			}
			return true
		case "}":
			wsID, tabID := a.viewScope()
			if a.mgr.SwapActivePaneCycleIn(wsID, tabID, 1) {
				a.Toast("Swapped pane with next")
			}
			return true
		case "!":
			if p := a.currentPane(); p != nil {
				if _, err := a.breakPane(p.ID, ""); err != nil {
					a.Toast(err.Error())
				} else {
					a.SyncFocusWithActivePane()
					a.Toast("Moved pane to new tab")
				}
			}
			return true
		case "S":
			wsID, tabID := a.viewScope()
			on := a.mgr.ToggleSyncInputIn(wsID, tabID)
			if on {
				a.Toast("Synchronize-panes ON (broadcasting to visible terminals)")
			} else {
				a.Toast("Synchronize-panes OFF")
			}
			return true
		case "P":
			a.toggleFloatingPopup()
			return true
		case "M":
			a.openLayoutPresetsModal()
			return true
		}
	}
	switch name {
	case "a":
		return a.handleGlobalKey("alt+a")
	case "t":
		return a.handleGlobalKey("alt+t")
	case "d":
		return a.handleGlobalKey("alt+d")
	case "f":
		return a.handleGlobalKey("alt+f")
	case "c", "n":
		return a.handleGlobalKey("alt+n")
	case "x", "w":
		return a.handleGlobalKey("alt+w")
	case "z":
		return a.handleGlobalKey("alt+z")
	case "+":
		return a.handleGlobalKey("alt+shift+n")
	case ",":
		return a.handleGlobalKey("alt+,")
	case ".":
		return a.handleGlobalKey("alt+.")
	case "&":
		return a.handleGlobalKey("alt+shift+w")
	case "p":
		return a.handleGlobalKey("alt+p")
	case "i":
		return a.handleGlobalKey("alt+i")
	case ":", "space":
		return a.handleGlobalKey("ctrl+k")
	case "o":
		return a.handleGlobalKey("ctrl+p")
	case "b":
		return a.handleGlobalKey("ctrl+b")
	case "v", "\\", "%":
		return a.handleGlobalKey("alt+v")
	case "s", "-", "\"":
		return a.handleGlobalKey("alt+s")
	case "h", "left":
		return a.handleGlobalKey("alt+h")
	case "j", "down":
		return a.handleGlobalKey("alt+j")
	case "k", "up":
		return a.handleGlobalKey("alt+k")
	case "l", "right":
		return a.handleGlobalKey("alt+l")
	case "q":
		return a.handleGlobalKey("ctrl+q")
	case "[":
		a.enterTerminalCopyMode(false, false, false)
		return true
	case "/":
		a.enterTerminalCopyMode(true, false, false)
		return true
	case "u":
		a.enterTerminalCopyMode(false, false, true)
		return true
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return a.handleGlobalKey("alt+" + name)
	}
	return false
}

func (a *App) jumpToPermission() {
	ws, p, perm := a.mgr.JumpToPendingPermission()
	if perm == nil {
		a.Toast("No pending permissions")
		return
	}
	a.SyncFocusWithActivePane()
	if p != nil && p.Kind == core.PaneTerminal {
		a.Toast(fmt.Sprintf("Permission needed in %s (%s): %s", ws.DisplayTitle(), perm.AgentName, perm.Title))
		return
	}
	a.Toast(fmt.Sprintf("Permission needed in %s: %s (press a/A/r)", ws.DisplayTitle(), perm.Title))
}

func (a *App) handleSidebarKey(_ *tcell.EventKey, name string) {
	entries := a.sidebarEntries()
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}
	switch name {
	case "escape", "l", "right":
		a.SyncFocusWithActivePane()
	case "j", "down":
		if a.sidebarIdx+1 < len(entries) {
			a.sidebarIdx++
		}
	case "k", "up":
		if a.sidebarIdx > 0 {
			a.sidebarIdx--
		}
	case "enter":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if e.isTab {
				a.switchWorkspaceTab(e.wsID, e.tabID)
			} else {
				a.switchWorkspaceByID(e.wsID)
			}
		}
	case "t":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			a.switchWorkspaceByID(entries[a.sidebarIdx].wsID)
		}
		a.openNewTabPickerModal()
	case "n":
		a.openNewWorkspaceModal()
	case "x", "delete":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if e.isTab {
				a.closeWorkspaceTab(e.wsID, e.tabID)
			} else {
				a.closeWorkspace(e.wsID)
			}
		}
	case "r":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			e := entries[a.sidebarIdx]
			if e.isTab {
				a.switchWorkspaceTab(e.wsID, e.tabID)
				a.openRenameTabModal()
			} else {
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

func (a *App) handleMouse(e *tcell.EventMouse) {
	x, y := e.Position()
	btns := e.Buttons()
	prevBtns := a.clientMouseBtns()
	a.setClientMouseBtns(btns)
	pressed := btns&tcell.Button1 != 0 && prevBtns&tcell.Button1 == 0

	// Prevent another attached terminal from disrupting an active drag.
	if (a.dragSidebar || a.dragDivider != nil) && a.dragClientID != a.activeClientID {
		return
	}

	// Active sidebar divider drag (resize within [min, max], or drag past hide threshold to collapse)
	if a.dragSidebar {
		if btns&tcell.Button1 == 0 {
			a.dragSidebar = false
			a.dragClientID = 0
			return
		}
		screenW := a.topBarRect.W
		if screenW <= 0 && a.screen != nil {
			screenW, _ = a.screen.Size()
		}
		if x <= sidebarHideThreshold {
			a.sidebarOpen = false
			a.sidebarManual = true
			if a.focus == FocusSidebar {
				a.SyncFocusWithActivePane()
			}
			return
		}
		maxW := sidebarMaxForScreen(screenW)
		minW := min(sidebarMinWidth, maxW)
		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = max(minW, min(maxW, x))
		return
	}

	// Active divider drag
	if a.dragDivider != nil {
		if btns&tcell.Button1 == 0 {
			a.dragDivider = nil
			a.dragClientID = 0
			return
		}
		if a.dragAxis == core.SplitHorizontal && a.dragBounds.W > 2 {
			ratio := float64(x-a.dragBounds.X) / float64(a.dragBounds.W-1)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		} else if a.dragAxis == core.SplitVertical && a.dragBounds.H > 2 {
			ratio := float64(y-a.dragBounds.Y) / float64(a.dragBounds.H-1)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		}
		return
	}

	// Ignore clicks/scrolls in the dim margin outside the shared viewport.
	if a.screen != nil {
		vw, vh := a.screen.Size()
		if x < 0 || y < 0 || x >= vw || y >= vh {
			return
		}
	}

	if m := a.modal; m != nil {
		if btns&tcell.WheelUp != 0 {
			if m.Selected > 0 {
				m.Selected--
			}
			return
		}
		if btns&tcell.WheelDown != 0 {
			if m.Selected+1 < len(m.Visible) {
				m.Selected++
			}
			return
		}
		if pressed {
			if !m.rect.Contains(x, y) {
				a.dismissAllModals()
			} else if m.mouseSelect && m.itemRect.Contains(x, y) {
				a.activateModalItem(m.firstItem + y - m.itemRect.Y)
			}
		}
		return
	}

	// Tier 1.5: Visible floating popup intercepts mouse scroll & clicks so
	// pointer events never bleed through into underlying BSP panes/dividers.
	if vs := a.currentView(); vs.WS != nil && vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil {
		fp := vs.Floating.Pane
		if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
			if fp.Rect.Contains(x, y) {
				if tab := fp.ActiveTerminal(); tab != nil && tab.Session != nil {
					if btns&tcell.WheelUp != 0 {
						tab.Scroll += 3
					} else {
						tab.Scroll = max(0, tab.Scroll-3)
					}
				}
			}
			return
		}
		if pressed {
			for i := len(a.popupClicks) - 1; i >= 0; i-- {
				if a.popupClicks[i].rect.Contains(x, y) {
					a.popupClicks[i].fn()
					return
				}
			}
			if fp.Rect.Contains(x, y) && e.Modifiers()&(tcell.ModCtrl|tcell.ModMeta) != 0 {
				v := a.termView(fp.ID)
				if tab := fp.ActiveTerminal(); tab != nil && tab.Session != nil && v.lastInnerRect.Contains(x, y) {
					col := x - v.lastInnerRect.X
					row := y - v.lastInnerRect.Y
					tab.VTMu.Lock()
					sbLen := tab.Session.VT.ScrollbackLen()
					cell := termAbsCellAtLocked(tab.Session, sbLen, sbLen-tab.Scroll+row, col)
					linkURL := ""
					if cell != nil {
						linkURL = cell.Link.URL
					}
					tab.VTMu.Unlock()
					if linkURL != "" {
						a.openTerminalURL(linkURL)
					}
				}
			}
		}
		return
	}

	// Mouse wheel scrolling
	if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
		delta := -3
		if btns&tcell.WheelDown != 0 {
			delta = 3
		}
		a.handleMouseScroll(x, y, delta)
		return
	}

	if !pressed {
		return
	}

	// 1. Check sidebar divider drag start
	if a.sidebarDivider.Contains(x, y) {
		a.dragSidebar = true
		a.dragClientID = a.activeClientID
		return
	}

	// 2. Check split divider drag start
	for _, d := range a.dividers {
		if d.Rect.Contains(x, y) {
			a.dragDivider = d.Node
			a.dragAxis = d.Axis
			a.dragBounds = d.Bounds
			a.dragClientID = a.activeClientID
			return
		}
	}

	// 2. Check registered button/tab/row clicks (in reverse so topmost wins)
	for i := len(a.clicks) - 1; i >= 0; i-- {
		if a.clicks[i].rect.Contains(x, y) {
			a.clicks[i].fn()
			return
		}
	}

	// 3. Click inside a pane focuses it
	if vs := a.currentView(); vs.WS != nil {
		ws := vs.WS
		for _, id := range vs.LeafIDs {
			if p := ws.Panes[id]; p != nil && p.Rect.Contains(x, y) {
				a.focusPane(p.ID)
				a.SyncFocusWithActivePane()
				// Ctrl/Meta+Click opens an OSC 8 hyperlink embedded at the clicked terminal cell.
				if p.Kind == core.PaneTerminal && e.Modifiers()&(tcell.ModCtrl|tcell.ModMeta) != 0 {
					v := a.termView(p.ID)
					if tab := p.ActiveTerminal(); tab != nil && tab.Session != nil && v.lastInnerRect.Contains(x, y) {
						col := x - v.lastInnerRect.X
						row := y - v.lastInnerRect.Y
						tab.VTMu.Lock()
						sbLen := tab.Session.VT.ScrollbackLen()
						cell := termAbsCellAtLocked(tab.Session, sbLen, sbLen-tab.Scroll+row, col)
						linkURL := ""
						if cell != nil {
							linkURL = cell.Link.URL
						}
						tab.VTMu.Unlock()
						if linkURL != "" {
							a.openTerminalURL(linkURL)
						}
					}
				}
				return
			}
		}
	}
}

func (a *App) handleMouseScroll(x, y, delta int) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	for _, id := range vs.LeafIDs {
		p := ws.Panes[id]
		if p == nil || !p.Rect.Contains(x, y) {
			continue
		}
		switch p.Kind {
		case core.PaneAgent:
			v := a.agentView(p.ID)
			v.scrollBy(-delta) // wheel up -> increase scroll offset from bottom
		case core.PaneTerminal:
			if t := p.ActiveTerminal(); t != nil {
				t.Scroll = max(0, t.Scroll-delta)
			}
		case core.PaneDiff:
			dv := a.diffView(p.ID)
			if dv.showPR {
				dv.prScroll = max(0, dv.prScroll+delta)
			} else {
				dv.scroll = max(0, dv.scroll+delta)
			}
		case core.PaneFiles:
			fv := a.filesView(p.ID)
			scrollTree := fv.focusTree
			if fv.treeRect.Contains(x, y) {
				scrollTree = true
			} else if fv.codeRect.Contains(x, y) {
				scrollTree = false
			}
			if scrollTree {
				fv.followTree = false
				fv.treeScroll = max(0, fv.treeScroll+delta)
			} else if fc := paneFilesCtrl(ws, p); fc != nil && isMarkdownFile(fc.Snapshot().RelPath) && !fv.mdRawMode {
				fv.mdScroll = max(0, fv.mdScroll+delta)
			} else {
				fv.followCode = false
				fv.codeScroll = max(0, fv.codeScroll+delta)
			}
		case core.PaneConfig:
			cv := a.configView(p.ID)
			cur := cv.current()
			cur.selected = max(0, cur.selected+delta)
		case core.PaneInbox:
			iv := a.inboxView(p.ID)
			if iv.detailID != 0 {
				iv.detailScroll = max(0, iv.detailScroll+delta)
			} else {
				step := 1
				if delta < 0 {
					step = -1
				}
				iv.selected = max(0, iv.selected+step)
			}
		}
		return
	}
}
