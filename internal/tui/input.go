package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"dodo/internal/terminal"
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
	a.refreshTerminalTheme()
	switch e := ev.(type) {
	case *tcell.EventResize:
		if a.screen != nil && a.mirror == nil {
			a.screen.Sync()
		}
	case *terminal.EventInputOverflow:
		if a.clientInPaste() {
			a.setClientPasteOverflow(true)
		} else {
			a.Toast("Terminal input exceeded capacity. Some keys were dropped.")
		}
	case *tcell.EventPaste:
		if e.Start() {
			a.setClientPasteOverflow(false)
			a.setClientInPaste(true)
			a.clientPasteBuf().Reset()
		}
		if e.End() {
			a.setClientInPaste(false)
			buf := a.clientPasteBuf()
			pasted := buf.String()
			buf.Reset()
			a.handlePaste(pasted)
			if a.clientPasteOverflow() {
				a.setClientPasteOverflow(false)
				a.Toast("Paste exceeded input capacity. Check for missing text.")
			}
		}
	case *tcell.EventKey:
		if a.clientInPaste() {
			a.clientPasteBuf().WriteString(pasteText(e))
		} else {
			a.handleKey(e)
		}
	case *tcell.EventMouse:
		a.handleMouse(e)
	case *tcell.EventFocus:
		a.handleFocusEvent(e)
	}
	a.syncTerminalFocus()
}

func (a *App) handleFocusEvent(e *tcell.EventFocus) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.focused = e.Focused
		}
	} else {
		a.windowFocused = e.Focused
	}
	if e.Focused {
		a.requestTerminalColors()
		a.refreshTerminalTheme()
	}
}

func (a *App) clientInPaste() bool {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.inPaste
		}
	}
	return a.inPaste
}

func (a *App) setClientInPaste(v bool) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.inPaste = v
			return
		}
	}
	a.inPaste = v
}

func (a *App) clientPasteOverflow() bool {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.pasteOverflow
		}
	}
	return a.pasteOverflow
}

func (a *App) setClientPasteOverflow(v bool) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.pasteOverflow = v
			return
		}
	}
	a.pasteOverflow = v
}

func (a *App) clientPasteBuf() *strings.Builder {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return &c.pasteBuf
		}
	}
	return &a.pasteBuf
}

func pasteText(e *tcell.EventKey) string {
	switch e.Key() {
	case tcell.KeyEnter:
		return "\r"
	case tcell.KeyTab:
		return "\t"
	case tcell.KeyEsc:
		return "\x1b"
	}
	name := normalizeKey(e)
	if len(name) == 6 && strings.HasPrefix(name, "ctrl+") && name[5] >= 'a' && name[5] <= 'z' {
		return string([]byte{name[5] - 'a' + 1})
	}
	return e.Str()
}

func singleLinePaste(s string) string {
	s = strings.Trim(s, "\r\n")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func (a *App) handlePaste(text string) {
	if text == "" {
		return
	}
	// Tier 1: Active modal input / filter
	if m := a.modal; m != nil {
		if !m.Confirm && (m.Filterable || m.OnSubmit != nil) {
			m.Input += singleLinePaste(text)
			if m.Filterable {
				m.Selected = 0
				m.refilter()
			}
		}
		return
	}
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil {
		return
	}
	switch a.focus {
	case FocusTerminal:
		if p.Kind != core.PaneTerminal {
			return
		}
		tab := p.ActiveTerminal()
		if tab == nil {
			return
		}
		tab.VTMu.Lock()
		if !tab.Exited && tab.Session != nil {
			tab.Scroll = 0
			tab.Session.Paste(text)
		}
		tab.VTMu.Unlock()
	case FocusAgentInput:
		if p.Kind != core.PaneAgent {
			return
		}
		v := a.agentView(p.ID)
		norm := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		v.insertText(norm)
		a.refreshAgentAutocomplete(ws, v)
	case FocusConfig:
		if p.Kind != core.PaneConfig {
			return
		}
		cv := a.configView(p.ID)
		if cv.edit != nil {
			cv.edit.value += singleLinePaste(text)
		} else if cur := cv.current(); cur != nil && cur.filtering {
			cur.filter += singleLinePaste(text)
		}
	case FocusFiles:
		if p.Kind != core.PaneFiles {
			return
		}
		fv := a.filesView(p.ID)
		if fv.filterMode {
			fv.filter += singleLinePaste(text)
			fv.treeIdx = 0
			fv.treeScroll = 0
		} else if fv.searchMode {
			fv.searchQuery += singleLinePaste(text)
		}
	case FocusInbox:
		if p.Kind != core.PaneInbox {
			return
		}
		iv := a.inboxView(p.ID)
		if iv.composing {
			iv.composeInput += singleLinePaste(text)
		} else if iv.searching {
			iv.search += singleLinePaste(text)
			iv.selected = 0
			iv.scroll = 0
		}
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
		if a.handlePrefixChord(name) {
			return
		}
		a.Toast("Unknown prefix key: " + name)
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
	if a.bindings == nil {
		a.rebuildKeybindings()
	}
	cmdID, ok := a.bindings[name]
	if !ok || cmdID == "" {
		return false
	}
	if !a.executeGlobalCommand(cmdID) {
		a.Toast("Unknown command: " + cmdID)
	}
	return true
}

func (a *App) handlePrefixChord(name string) bool {
	switch name {
	case "a":
		return a.executeGlobalCommand("pane.agent")
	case "t":
		return a.executeGlobalCommand("pane.terminal")
	case "d":
		return a.executeGlobalCommand("pane.diff")
	case "f":
		return a.executeGlobalCommand("pane.files")
	case "c", "n":
		return a.executeGlobalCommand("workspace.new")
	case "x", "w":
		return a.executeGlobalCommand("pane.close")
	case "z":
		return a.executeGlobalCommand("view.toggleZoom")
	case "+":
		return a.executeGlobalCommand("tab.new")
	case ",":
		return a.executeGlobalCommand("tab.prev")
	case ".":
		return a.executeGlobalCommand("tab.next")
	case "&":
		return a.executeGlobalCommand("tab.close")
	case "p":
		return a.executeGlobalCommand("agent.jumpPermission")
	case "i":
		return a.executeGlobalCommand("pane.inbox")
	case ":", "space":
		return a.executeGlobalCommand("app.commands")
	case "o":
		return a.executeGlobalCommand("app.quickOpen")
	case "b":
		return a.executeGlobalCommand("view.toggleSidebar")
	case "v", "\\", "%":
		return a.executeGlobalCommand("pane.splitRight")
	case "s", "-", "\"":
		return a.executeGlobalCommand("pane.splitDown")
	case "h", "left":
		return a.executeGlobalCommand("pane.focusLeft")
	case "j", "down":
		return a.executeGlobalCommand("pane.focusDown")
	case "k", "up":
		return a.executeGlobalCommand("pane.focusUp")
	case "l", "right":
		return a.executeGlobalCommand("pane.focusRight")
	case "q":
		return a.executeGlobalCommand("app.quit")
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return a.executeGlobalCommand("workspace." + name)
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
				a.mgr.SwitchWorkspaceByID(e.wsID)
				a.SyncFocusWithActivePane()
			}
		}
	case "t":
		if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
			a.mgr.SwitchWorkspaceByID(entries[a.sidebarIdx].wsID)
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
				a.mgr.SwitchWorkspaceTab(e.wsID, e.tabID)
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
	if (a.dragSidebar || a.dragDivider != nil || a.dragTermTab != nil) && a.dragClientID != a.activeClientID {
		return
	}

	// Active terminal mouse drag (forwards motion & release back to the captured PTY)
	if a.dragTermTab != nil {
		curTermBtns := btns & terminalMouseButtonMask
		prevTermBtns := a.dragTermBtns
		wheel := 0
		if btns&tcell.WheelUp != 0 {
			wheel = -3
		} else if btns&tcell.WheelDown != 0 {
			wheel = 3
		}
		tab := a.dragTermTab
		var paneRect core.Rect
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			if tp := ws.Panes[a.dragTermPaneID]; tp != nil && tp.Kind == core.PaneTerminal {
				paneRect = a.terminalBodyRect(tp)
			}
		}
		tab.VTMu.Lock()
		if !tab.Exited && tab.Session != nil && tab.Session.MouseReporting && paneRect.W > 0 && paneRect.H > 0 {
			base := terminalMouseEventBase(e, x, y, paneRect)
			forwardTerminalMouseButtons(tab.Session, base, curTermBtns, prevTermBtns, wheel)
		}
		tab.VTMu.Unlock()
		if curTermBtns == 0 {
			a.dragTermPaneID = 0
			a.dragTermTab = nil
			a.dragTermBtns = 0
			a.dragClientID = 0
		} else {
			a.dragTermBtns = curTermBtns
		}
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

	// Mouse wheel scrolling
	if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
		delta := -3
		if btns&tcell.WheelDown != 0 {
			delta = 3
		}
		a.handleMouseScroll(e, x, y, delta)
		return
	}

	curTermBtns := btns & terminalMouseButtonMask
	prevTermBtns := prevBtns & terminalMouseButtonMask
	anyBtnPressed := (curTermBtns &^ prevTermBtns) != 0

	if !pressed && !anyBtnPressed {
		// Forward pure hover motion (no button held before or now) to child
		// terminals that requested ModeMouseAnyEvent. Guarding both curTermBtns
		// and prevTermBtns avoids injecting a ghost release when dragging from
		// another pane into a terminal.
		if curTermBtns == 0 && prevTermBtns == 0 {
			if ws := a.mgr.ActiveWorkspace(); ws != nil {
				for _, id := range ws.Layout.LeafIDs() {
					p := ws.Panes[id]
					if p == nil || p.Kind != core.PaneTerminal {
						continue
					}
					bodyR := a.terminalBodyRect(p)
					if !bodyR.Contains(x, y) {
						continue
					}
					if tab := p.ActiveTerminal(); tab != nil {
						tab.VTMu.Lock()
						if !tab.Exited && tab.Session != nil && tab.Session.MouseReporting {
							base := terminalMouseEventBase(e, x, y, bodyR)
							forwardTerminalMouseButtons(tab.Session, base, 0, 0, 0)
						}
						tab.VTMu.Unlock()
					}
					break
				}
			}
		}
		return
	}

	// 1. Check sidebar divider drag start
	if pressed && a.sidebarDivider.Contains(x, y) {
		a.dragSidebar = true
		a.dragClientID = a.activeClientID
		return
	}

	// 2. Check split divider drag start
	if pressed {
		for _, d := range a.dividers {
			if d.Rect.Contains(x, y) {
				a.dragDivider = d.Node
				a.dragAxis = d.Axis
				a.dragBounds = d.Bounds
				a.dragClientID = a.activeClientID
				return
			}
		}

		// 3. Check registered button/tab/row clicks (in reverse so topmost wins)
		for i := len(a.clicks) - 1; i >= 0; i-- {
			if a.clicks[i].rect.Contains(x, y) {
				a.clicks[i].fn()
				return
			}
		}
	}

	// 4. Click inside a pane focuses it (and forwards mouse events to PTY apps if MouseReporting is enabled)
	ws := a.mgr.ActiveWorkspace()
	if ws != nil {
		for _, id := range ws.Layout.LeafIDs() {
			if p := ws.Panes[id]; p != nil && p.Rect.Contains(x, y) {
				a.mgr.FocusPane(p.ID)
				a.SyncFocusWithActivePane()
				if p.Kind == core.PaneTerminal {
					bodyR := a.terminalBodyRect(p)
					if bodyR.Contains(x, y) {
						if tab := p.ActiveTerminal(); tab != nil {
							tab.VTMu.Lock()
							if !tab.Exited && tab.Session != nil && tab.Session.MouseReporting {
								tab.Scroll = 0
								base := terminalMouseEventBase(e, x, y, bodyR)
								forwardTerminalMouseButtons(tab.Session, base, curTermBtns, prevTermBtns, 0)
								if curTermBtns != 0 {
									a.dragTermPaneID = p.ID
									a.dragTermTab = tab
									a.dragTermBtns = curTermBtns
									a.dragClientID = a.activeClientID
								}
							}
							tab.VTMu.Unlock()
						}
					}
				}
				return
			}
		}
	}
}

func (a *App) handleMouseScroll(e *tcell.EventMouse, x, y, delta int) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	for _, id := range ws.Layout.LeafIDs() {
		p := ws.Panes[id]
		if p == nil || !p.Rect.Contains(x, y) {
			continue
		}
		switch p.Kind {
		case core.PaneAgent:
			v := a.agentView(p.ID)
			v.scrollBy(-delta) // wheel up -> increase scroll offset from bottom
		case core.PaneTerminal:
			a.handleTerminalMouseWheel(p, e, x, y, delta)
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
