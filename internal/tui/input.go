package tui

import (
	"strings"

	"dodo/internal/core"
	"dodo/internal/tui/composer"
	"dodo/internal/tui/tty"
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
	case k == tcell.KeyFS:
		name = "\\"
		m |= tcell.ModCtrl
	case k == tcell.KeyGS:
		name = "]"
		m |= tcell.ModCtrl
	case k == tcell.KeyRS:
		name = "^"
		m |= tcell.ModCtrl
	case k == tcell.KeyUS:
		name = "_"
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
	case k == tcell.KeyBackspace, k == tcell.KeyBackspace2:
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

// HandleEvent processes a single tcell event on the UI event loop and reports
// whether visible UI state may have changed (dirty == false skips redrawing).
func (a *App) HandleEvent(ev tcell.Event) bool {
	prevColors := a.terminalColors
	a.refreshTerminalTheme()
	dirty := a.terminalColors != prevColors
	switch e := ev.(type) {
	case *tcell.EventResize:
		if a.screen != nil && a.mirror == nil {
			a.screen.Sync()
		}
		dirty = true
	case *tcell.EventPaste:
		ps := a.clientPaste()
		if e.Start() {
			ps.buf.Reset()
			ps.active = true
			ps.overflow = false
		} else if ps.active {
			text := ps.buf.String()
			overflowed := ps.overflow
			ps.buf.Reset()
			ps.active = false
			ps.overflow = false
			a.handlePaste(text, overflowed)
			dirty = true
		}
	case *tty.EventInputOverflow:
		ps := a.clientPaste()
		if ps.active {
			ps.overflow = true
		} else {
			a.Toast("Input burst overflow — some keystrokes were dropped")
			dirty = true
		}
	case *tcell.EventKey:
		if !e.Pressed() {
			return dirty
		}
		if ps := a.clientPaste(); ps.active {
			a.appendPasteKey(ps, e)
			return dirty
		}
		a.handleKey(e)
		dirty = true
	case *tcell.EventMouse:
		if a.handleMouse(e) {
			dirty = true
		}
	case *tcell.EventFocus:
		if a.handleFocusEvent(e) {
			dirty = true
		}
	}
	a.termUI.syncTerminalFocus()
	return dirty
}

func (a *App) handleFocusEvent(e *tcell.EventFocus) bool {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.focused = e.Focused
		}
	} else {
		a.windowFocused = e.Focused
	}
	dirty := false
	if !e.Focused {
		// Cancel this client's in-flight pointer drags on window focus loss so
		// releases outside the terminal window never leave stale drag state,
		// without interrupting another attached client's active drag.
		owner := a.activeClientID
		if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragClientID == owner {
			a.dragSidebar = false
			a.dragDivider = nil
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			dirty = true
		}
		if a.dragScrollbar != nil && a.dragScrollbar.clientID == owner {
			a.dragScrollbar = nil
			dirty = true
		}
		if a.dragTab != nil && a.dragTab.clientID == owner {
			a.cancelTabDrag()
			dirty = true
		}
		if a.dragPane != nil && a.dragPane.clientID == owner {
			a.dragPane = nil
			dirty = true
		}
	}
	if e.Focused {
		prevColors := a.terminalColors
		prevScheme := a.terminalScheme
		a.requestTerminalColorProbe()
		a.refreshTerminalTheme()
		branchChanged := a.branchSyncPort() != nil && a.branchSyncPort().RefreshWorkspaceBranches()
		if a.terminalColors != prevColors || a.terminalScheme != prevScheme || a.hasUnreadDoneAttention() || branchChanged {
			dirty = true
		}
	}
	return dirty
}

func (a *App) clientPaste() *pasteState {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return &c.paste
		}
	}
	return &a.composerCtrl.paste
}

func (a *App) appendPasteKey(ps *pasteState, e *tcell.EventKey) {
	var chunk string
	switch e.Key() {
	case tcell.KeyEnter:
		chunk = "\r"
	case tcell.KeyCtrlJ:
		chunk = "\n"
	case tcell.KeyTab:
		chunk = "\t"
	case tcell.KeyRune:
		chunk = e.Str()
	default:
		if s := e.Str(); s != "" {
			chunk = s
		}
	}
	if chunk == "" {
		return
	}
	if ps.buf.Len()+len(chunk) > maxPasteBytes {
		ps.overflow = true
		return
	}
	ps.buf.WriteString(chunk)
}

func normalizePasteNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func sanitizeSingleLinePaste(s string) string {
	return composer.SanitizeSingleLine(s)
}

func (a *App) handlePaste(raw string, overflowed bool) {
	text := normalizePasteNewlines(raw)
	if text == "" {
		if overflowed {
			a.Toast("Large paste truncated (input queue overflow)")
		}
		return
	}

	// Tier 1: Modal overlay takes priority over underlying panes.
	if fm := a.formModal; fm != nil {
		if fm.FocusIdx >= 0 && fm.FocusIdx < len(fm.Fields) {
			f := &fm.Fields[fm.FocusIdx]
			switch f.Kind {
			case FormFieldText:
				if f.input.Insert(text) {
					fm.errMsg = ""
				}
			case FormFieldMultiline:
				if f.mlInsertText(text) {
					fm.errMsg = ""
				}
			}
		}
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}
		return
	}
	if m := a.modal; m != nil {
		if m.Filterable || m.OnSubmit != nil {
			m.textInput.SyncFrom(m.Input)
			if m.textInput.Insert(text) {
				m.applyTextChange()
			}
		}
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}
		return
	}

	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	paneID := vs.ActivePaneID
	if p == nil || paneID == 0 {
		return
	}
	paneSum, _ := paneQueryPort(a).PaneSummary(paneID)

	switch a.focus {
	case FocusTerminal:
		if paneSum.Kind != core.PaneTerminal {
			return
		}
		tab := paneTerminalPort(p)
		if tab == nil || tab.IsExited() || text == "" {
			return
		}
		if overflowed {
			a.Toast("Large paste truncated (input overflow) — cancelled for terminal safety")
			return
		}
		sent := tab.SendPaste(strings.ReplaceAll(text, "\n", "\r"))
		if !sent {
			a.Toast("Terminal unavailable or input buffer full — paste cancelled")
		}

	case FocusAgentInput, FocusAgentLog:
		if paneAgentPort(p) == nil {
			return
		}
		a.focus = FocusAgentInput
		v := a.agentView(paneID)
		if v.histSearchActive {
			if v.histSearchInput.Insert(text) {
				v.histSearchIdx = 0
				a.composerCtrl.refreshHistorySearch(ws, v)
			}
			return
		}
		if !a.composerCtrl.tryAttachDraggedPaths(ws, v, text) {
			v.recordUndo(editKindOther)
			v.insertPastedText(text)
			v.histIdx = -1
			v.desiredCol = -1
			a.agentCtrl.refreshAgentAutocomplete(ws, v)
		}
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}

	case FocusDiff:
		if paneSum.Kind != core.PaneDiff {
			return
		}
		v := a.diffView(paneID)
		singleLine := strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ")
		switch {
		case v.tab == gitTabChanges && v.filterActive:
			if v.filterInput.Insert(singleLine) {
				v.filterQuery = strings.TrimSpace(v.filterInput.Value())
				v.fileIdx = 0
				v.fileScroll = 0
			}
		case v.tab == gitTabHistory && v.histFilterOn:
			if v.histFilterInput.Insert(singleLine) {
				v.histFilterQuery = strings.TrimSpace(v.histFilterInput.Value())
			}
		case v.tab == gitTabPRs && v.prSearchOn:
			v.prSearchInput.Insert(singleLine)
		case v.tab == gitTabIssues && v.issueSearchOn:
			v.issueSearchInput.Insert(singleLine)
		}

	case FocusFiles:
		v := a.filesView(paneID)
		if v.filterMode {
			v.filterInput.SyncFrom(v.filter)
			if v.filterInput.Insert(text) {
				v.filter = v.filterInput.Value()
				v.treeIdx = 0
			}
		} else if v.searchMode {
			v.searchInput.SyncFrom(v.searchQuery)
			if v.searchInput.Insert(text) {
				v.searchQuery = v.searchInput.Value()
			}
		}

	case FocusInbox:
		v := a.inboxView(paneID)
		if v.composing {
			v.composeEditor.SyncFrom(v.composeInput)
			if v.composeEditor.Insert(text) {
				v.composeInput = v.composeEditor.Value()
			}
		} else if v.searching {
			v.searchInput.SyncFrom(v.search)
			if v.searchInput.Insert(text) {
				v.search = v.searchInput.Value()
				v.selected = 0
				v.selectedID = 0
				v.scroll = 0
			}
		}

	case FocusGroupInput, FocusGroupLog:
		a.focus = FocusGroupInput
		v := a.groupCtrl.groupView(paneID)
		if v.railTab == groupRailTabManage && v.railFilterFocus && v.railRect.H > 1 {
			clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " ")
			if rs := []rune(clean); len(rs) > 0 {
				v.railFilter = append(v.railFilter, rs...)
				v.railScroll = 0
				v.railSelected = 0
			}
			break
		}
		if v.histSearchActive {
			if v.histSearchInput.Insert(text) {
				v.histSearchIdx = 0
				a.composerCtrl.refreshHistorySearchFor(ws, &v.composerBuffer)
			}
			break
		}
		v.recordUndo(editKindOther)
		v.insertPastedText(text)
		v.histIdx = -1
		v.desiredCol = -1
		a.groupCtrl.updateGroupAutocomplete(ws, p, v)
		if overflowed {
			a.Toast("Large paste truncated at input limit")
		}

	case FocusConfig:
		v := a.settingsCtrl.configView(paneID)
		if v.edit != nil {
			v.edit.input.SyncFrom(v.edit.value)
			if v.edit.input.Insert(text) {
				v.edit.value = v.edit.input.Value()
				v.edit.errMsg = ""
			}
		} else if cur := v.current(); cur != nil && cur.filtering {
			cur.filterInput.SyncFrom(cur.filter)
			if cur.filterInput.Insert(text) {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
			}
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

func (a *App) activePaneClaimsInlineCtrlP() bool {
	vs := a.currentView()
	if vs.WS == nil || vs.ActivePaneID == 0 {
		return false
	}
	paneID := vs.ActivePaneID
	sum, ok := paneQueryPort(a).PaneSummary(paneID)
	if !ok {
		return false
	}
	switch a.focus {
	case FocusAgentInput:
		if sum.Kind == core.PaneAgent && a.agentView(paneID).histSearchActive {
			return true
		}
	case FocusGroupInput:
		if sum.Kind == core.PaneGroup && a.groupCtrl.groupView(paneID).histSearchActive {
			return true
		}
	case FocusConfig:
		if sum.Kind == core.PaneConfig {
			if cur := a.settingsCtrl.configView(paneID).current(); cur != nil && cur.filtering {
				return true
			}
		}
	case FocusInbox:
		if sum.Kind == core.PaneInbox {
			if a.inboxView(paneID).searching {
				return true
			}
		}
	}
	return false
}

// normalizeChordStep normalizes a follow-up key pressed after an armed chord prefix.
// Uppercase ASCII letters always map to "shift+<lower>" (regardless of whether the
// terminal attached ModShift), while shifted punctuation drops redundant "shift+"
// so defaults like "ctrl+space>{", "ctrl+space>!", "ctrl+space>shift+s" match reliably.
func normalizeChordStep(e *tcell.EventKey, fallback string) string {
	if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		s := e.Str()
		if len(s) == 1 {
			if s[0] >= 'A' && s[0] <= 'Z' {
				return "shift+" + strings.ToLower(s)
			}
			if s[0] < 'a' || s[0] > 'z' {
				return s
			}
		}
	}
	return fallback
}

func (a *App) hasVisibleFloatingPopup() bool {
	vs := a.currentView()
	return vs.WS != nil && vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil
}

// handleKey implements the configurable 3-Tier Input Router:
//
//	Tier 1: Modal overlay (blocks everything underneath)
//	Tier 1.5: Visible floating popup overlay (below Modals, above regular panes; chord prefixes still work)
//	Tier 2: Configurable Ghostty-style chord trie & workbench shortcuts
//	        (bypassed in Terminal Locked / Passthrough mode except unlock/send_prefix)
//	Tier 3: Focused pane local input (strictly by FocusTarget)
func (a *App) handleKey(e *tcell.EventKey) {
	if a.sel.active || a.sel.pending || a.sel.dragging {
		a.clearSelection()
	}
	name := normalizeKey(e)
	if name == "escape" {
		if a.dragPane != nil && a.dragPane.clientID == a.activeClientID {
			a.dragPane = nil
			return
		}
		if a.dragTab != nil && a.dragTab.clientID == a.activeClientID {
			a.cancelTabDrag()
			return
		}
	}

	// --- Tier 1: Modal Overlay ---
	if a.formModal != nil {
		a.setClientPrefix("")
		a.setClientLockedPending(nil)
		a.gitCtrl.handleFormModalKey(e, name)
		return
	}
	if a.modal != nil {
		a.setClientPrefix("")
		a.setClientLockedPending(nil)
		a.modalCtrl.handleModalKey(e, name)
		return
	}

	router := a.keyRouter
	if router == nil {
		router = newKeyRouter(a.cfg.Keybindings)
		a.keyRouter = router
	}
	floatingOpen := a.hasVisibleFloatingPopup()

	// --- Terminal Locked / Passthrough Mode (Zellij / tmux style) ---
	if !floatingOpen && a.focus == FocusTerminal && a.clientTermLocked() {
		pfx := a.clientPrefix()
		if pfx != "" {
			if name == "escape" {
				a.setClientPrefix("")
				a.setClientLockedPending(nil)
				return
			}
			step := normalizeChordStep(e, name)
			steps := append(strings.Split(pfx, ">"), step)
			node := router.lockedRoot.lookup(steps)
			if node == nil && step != name {
				steps = append(strings.Split(pfx, ">"), name)
				node = router.lockedRoot.lookup(steps)
			}
			if node != nil {
				if node.entry != nil && len(node.children) == 0 {
					a.setClientPrefix("")
					a.setClientLockedPending(nil)
					a.executeKeyAction(node.entry.action)
					return
				}
				if len(node.children) > 0 {
					a.setClientPrefix(strings.Join(steps, ">"))
					a.setClientLockedPending(append(a.clientLockedPending(), e))
					return
				}
			}
			// Not an unlock / send_prefix chord: flush held leader key(s) + this key directly to PTY.
			pending := a.clientLockedPending()
			a.setClientPrefix("")
			a.setClientLockedPending(nil)
			for _, pe := range pending {
				a.termUI.handleTerminalKey(pe, normalizeKey(pe))
			}
			a.termUI.handleTerminalKey(e, name)
			return
		}
		if node := router.lockedRoot.lookup([]string{name}); node != nil {
			if node.entry != nil && len(node.children) == 0 {
				a.executeKeyAction(node.entry.action)
				return
			}
			if len(node.children) > 0 {
				a.setClientPrefix(name)
				a.setClientLockedPending([]*tcell.EventKey{e})
				return
			}
		}
		a.termUI.handleTerminalKey(e, name)
		return
	}

	// --- Tier 2a: Armed chord prefix (e.g. Ctrl+Space ...) ---
	if pfx := a.clientPrefix(); pfx != "" {
		if name == "escape" {
			a.setClientPrefix("")
			return
		}
		step := normalizeChordStep(e, name)
		steps := append(strings.Split(pfx, ">"), step)
		node := router.root.lookup(steps)
		if node == nil && step != name {
			steps = append(strings.Split(pfx, ">"), name)
			node = router.root.lookup(steps)
		}
		if node != nil {
			if len(node.children) > 0 && node.entry == nil {
				a.setClientPrefix(strings.Join(steps, ">"))
				return
			}
			if node.entry != nil {
				a.setClientPrefix("")
				a.executeKeyAction(node.entry.action)
				return
			}
		}
		a.setClientPrefix("")
		a.Toast("Unknown prefix key: " + name)
		return
	}

	// --- Tier 1.5: Floating Popup Terminal Overlay ---
	// Allow chord prefix leaders (e.g. Ctrl+Space) to arm even while a floating popup
	// is visible so Ctrl+Space [ (copy mode) and Ctrl+Space P (hide) continue to work.
	if floatingOpen {
		if node := router.root.lookup([]string{name}); node != nil && node.entry == nil && len(node.children) > 0 {
			a.setClientPrefix(name)
			return
		}
		if a.handleFloatingKey(e, name) {
			return
		}
	}

	// --- Tier 2b: Global workbench shortcuts & chord roots ---
	if !(name == "ctrl+p" && a.activePaneClaimsInlineCtrlP()) {
		if node := router.root.lookup([]string{name}); node != nil {
			if node.entry != nil {
				if node.entry.scope != scopeNonTerminal || a.focus != FocusTerminal {
					a.executeKeyAction(node.entry.action)
					return
				}
			} else if len(node.children) > 0 {
				a.setClientPrefix(name)
				return
			}
		}
	}

	// --- Tier 3: Focused Pane Local Input ---
	switch a.focus {
	case FocusSidebar:
		a.handleSidebarKey(e, name)
	case FocusAgentInput, FocusAgentLog:
		a.agentCtrl.handleAgentKey(e, name)
	case FocusTerminal:
		a.termUI.handleTerminalKey(e, name)
	case FocusDiff:
		a.diffCtrl.handleDiffKey(e, name)
	case FocusFiles:
		a.filesCtrl.handleFilesKey(e, name)
	case FocusConfig:
		a.settingsCtrl.handleConfigKey(e, name)
	case FocusInbox:
		a.inboxCtrl.handleInboxKey(e, name)
	case FocusGroupInput, FocusGroupLog:
		a.groupCtrl.handleGroupKey(e, name)
	}
}
