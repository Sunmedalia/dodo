package app

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

const defaultResizeStep = 0.05

var cyclePresets = []string{"main-left", "even-h", "even-v", "grid"}

// ShortcutEntry describes one tmux-style Ctrl+B keybinding for the help modal.
type ShortcutEntry struct {
	Group string
	Key   string
	Label string
}

// KeybindingTable returns the curated list of Ctrl+B prefix shortcuts displayed
// in the interactive Keybinding Cheat-Sheet modal.
func KeybindingTable() []ShortcutEntry {
	return []ShortcutEntry{
		{Group: "Splits & Panes", Key: "^B % / v", Label: "Split right (terminal)"},
		{Group: "Splits & Panes", Key: "^B V", Label: "Split right (agent)"},
		{Group: "Splits & Panes", Key: "^B \" / s", Label: "Split down (terminal)"},
		{Group: "Splits & Panes", Key: "^B S", Label: "Split down (agent)"},
		{Group: "Splits & Panes", Key: "^B z", Label: "Toggle zoom active pane"},
		{Group: "Splits & Panes", Key: "^B x", Label: "Close active pane"},
		{Group: "Splits & Panes", Key: "^B { / }", Label: "Swap pane prev / next"},
		{Group: "Splits & Panes", Key: "^B Space", Label: "Cycle BSP layout preset"},
		{Group: "Splits & Panes", Key: "^B =", Label: "Balance split ratios"},
		{Group: "Navigation", Key: "^B h/j/k/l", Label: "Focus pane Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B Arrows", Label: "Focus pane in direction"},
		{Group: "Navigation", Key: "^B H/J/K/L", Label: "Resize split Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B o / ;", Label: "Next pane / Last focused pane"},
		{Group: "Navigation", Key: "^B a / t / f / g", Label: "Focus or split Agent/Term/Files/Diff"},
		{Group: "Navigation", Key: "^B T", Label: "New terminal sub-tab"},
		{Group: "Tabs & Workspaces", Key: "^B c", Label: "New tab (kind picker)"},
		{Group: "Tabs & Workspaces", Key: "^B n / p", Label: "Next / Previous tab"},
		{Group: "Tabs & Workspaces", Key: "^B 1..9", Label: "Jump to tab 1..9"},
		{Group: "Tabs & Workspaces", Key: "^B , / &", Label: "Rename / Close active tab"},
		{Group: "Tabs & Workspaces", Key: "^B w / W", Label: "Switch / New workspace"},
		{Group: "Workbench & Modes", Key: "^B e / 0", Label: "Toggle / Focus sidebar"},
		{Group: "Workbench & Modes", Key: "^B u", Label: "Toggle floating popup"},
		{Group: "Workbench & Modes", Key: "^B [ / / / y", Label: "Copy mode / Search / Quick hints"},
		{Group: "Workbench & Modes", Key: "^B : / ^K", Label: "Command Palette"},
		{Group: "Workbench & Modes", Key: "^B ?", Label: "Keybinding help"},
		{Group: "Workbench & Modes", Key: "^B m", Label: "Cycle theme (dark/light/hc/auto)"},
		{Group: "Workbench & Modes", Key: "^B ^B", Label: "Send literal Ctrl+B to pane"},
		{Group: "Workbench & Modes", Key: "^B Esc", Label: "Cancel prefix mode"},
		{Group: "Workbench & Modes", Key: "^B d / Q", Label: "Detach / Quit & Shutdown modal"},
	}
}

func isCtrlBKey(ev *tcell.EventKey) bool {
	if ev == nil {
		return false
	}
	if ev.Key() == tcell.KeyCtrlB && ev.Modifiers()&tcell.ModAlt == 0 {
		return true
	}
	return kit.NormalizeKey(ev) == "ctrl+b"
}

func prefixKeyName(ev *tcell.EventKey) string {
	name := kit.NormalizeKey(ev)
	if strings.HasPrefix(name, "shift+") && len(name) == 7 {
		ch := name[6]
		if ch >= 'a' && ch <= 'z' {
			return strings.ToUpper(string(ch))
		}
	}
	return name
}

func (m *WorkbenchModel) handleKey(msg runtime.KeyMsg) runtime.Cmd {
	if msg.EventKey == nil {
		return nil
	}
	if m.isDragActive() && kit.NormalizeKey(msg.EventKey) == "escape" {
		m.primaryDown = false
		return m.finishActiveDrags()
	}
	// Active modal overlays always intercept keys first.
	if m.overlay != overlayNone {
		m.prefixArmed = false
		return m.handleOverlayKey(msg.EventKey)
	}

	// Prefix mode armed: consume the very next keypress as a workbench command.
	if m.prefixArmed {
		m.prefixArmed = false
		return m.handlePrefixKey(msg.EventKey)
	}

	// Ctrl+B arms tmux-style prefix mode without leaking to panes.
	if isCtrlBKey(msg.EventKey) {
		m.prefixArmed = true
		return nil
	}

	// Keyboard sidebar navigation when sidebar holds focus (^B 0).
	if m.sidebarFocused {
		return m.handleSidebarKey(msg.EventKey)
	}

	// Dismiss visible floating popup with Esc only when focused floating pane
	// does not capture raw keys.
	if kit.NormalizeKey(msg.EventKey) == "escape" && m.isFloatingPopupFocused() {
		if fp := m.store.FocusedPane(); fp != nil {
			if pm := m.ensurePane(*fp); pm != nil && !pm.AcceptsRawKeys() {
				return m.togglePopup()
			}
		}
	}

	// All other keys pass directly through to the focused pane (or broadcast
	// across sibling tiled terminal panes when SyncInput is active).
	return m.forwardOrSyncInput(msg)
}

func (m *WorkbenchModel) handlePaste(msg runtime.PasteMsg) runtime.Cmd {
	if m.overlay != overlayNone {
		return m.handleOverlayPaste(msg.Text)
	}
	m.prefixArmed = false
	return m.forwardOrSyncInput(msg)
}

func (m *WorkbenchModel) syncInputTargetUIDs() []string {
	tab := m.store.ActiveTab()
	if tab == nil || !tab.SyncInput || m.store.EffectiveZoomPaneUID() != "" || m.isFloatingPopupFocused() {
		return nil
	}
	fp := m.store.FocusedPane()
	if fp == nil || canonicalKind(fp.Kind) != "terminal" {
		return nil
	}
	pm := m.ensurePane(*fp)
	if pm == nil || !pm.AcceptsRawKeys() {
		return nil
	}
	visible := m.store.VisiblePanes()
	uids := make([]string, 0, len(visible))
	floatingUID := ""
	if ws := m.store.ActiveWorkspace(); ws != nil && ws.Floating != nil {
		floatingUID = ws.Floating.PaneUID
	}
	for _, p := range visible {
		if p.UID == "" || p.UID == floatingUID || canonicalKind(p.Kind) != "terminal" {
			continue
		}
		if tpm := m.ensurePane(p); tpm != nil && tpm.AcceptsRawKeys() {
			uids = append(uids, p.UID)
		}
	}
	if len(uids) <= 1 {
		return nil
	}
	return uids
}

func (m *WorkbenchModel) forwardOrSyncInput(msg runtime.Msg) runtime.Cmd {
	if targets := m.syncInputTargetUIDs(); len(targets) > 1 {
		var cmds []runtime.Cmd
		for _, uid := range targets {
			if cmd := m.forwardToPaneUID(uid, msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		return runtime.Batch(cmds...)
	}
	return m.forwardToFocusedPane(msg)
}

func (m *WorkbenchModel) handlePrefixKey(ev *tcell.EventKey) runtime.Cmd {
	if isCtrlBKey(ev) {
		if targets := m.syncInputTargetUIDs(); len(targets) > 1 {
			var cmds []runtime.Cmd
			for _, uid := range targets {
				if cmd := m.forwardToPaneUID(uid, pane.FocusActionMsg{PaneUID: uid, Action: "literal_ctrl_b"}); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			return runtime.Batch(cmds...)
		}
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "literal_ctrl_b"})
	}
	key := prefixKeyName(ev)
	switch key {
	case "escape":
		return nil
	case "%", "v":
		return m.splitFocused("right", "terminal")
	case "V":
		return m.splitFocused("right", "agent")
	case "\"", "s":
		return m.splitFocused("down", "terminal")
	case "S":
		return m.splitFocused("down", "agent")
	case "h", "left":
		return m.focusDirection(layout.DirLeft)
	case "j", "down":
		return m.focusDirection(layout.DirDown)
	case "k", "up":
		return m.focusDirection(layout.DirUp)
	case "l", "right":
		return m.focusDirection(layout.DirRight)
	case "H":
		return m.resizeFocused(layout.DirLeft)
	case "J":
		return m.resizeFocused(layout.DirDown)
	case "K":
		return m.resizeFocused(layout.DirUp)
	case "L":
		return m.resizeFocused(layout.DirRight)
	case "z":
		return m.toggleZoomFocused()
	case "x":
		return m.closeFocusedPane()
	case "{":
		return m.swapFocusedPane(-1)
	case "}":
		return m.swapFocusedPane(1)
	case "space":
		return m.cycleLayoutPreset()
	case "=":
		return m.balanceLayout()
	case "o":
		return m.focusCyclePane(1)
	case ";":
		return m.focusLastPane()
	case "c":
		m.openNewTabPicker()
		return nil
	case "n":
		return m.switchTabOffset(1)
	case "p":
		return m.switchTabOffset(-1)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return m.switchTabNumber(int(key[0] - '0'))
	case ",":
		m.openPrompt(promptRenameTab)
		return nil
	case "&":
		return m.closeActiveTab()
	case "w":
		m.openWorkspaceSwitcher()
		return nil
	case "W":
		m.openPrompt(promptNewWorkspace)
		return nil
	case "e":
		m.store.ToggleSidebar()
		if !m.store.SidebarOpen {
			m.sidebarFocused = false
		}
		return m.syncPaneGeometries(false)
	case "0":
		if !m.store.SidebarOpen {
			m.store.ToggleSidebar()
			m.sidebarFocused = true
			return m.syncPaneGeometries(false)
		}
		m.sidebarFocused = !m.sidebarFocused
		return nil
	case "a":
		return m.focusOrSplitKind("agent")
	case "t":
		return m.focusOrSplitKind("terminal")
	case "T":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "new_term_tab"})
	case "f":
		return m.focusOrSplitKind("files")
	case "g":
		return m.focusOrSplitKind("diff")
	case "u":
		return m.togglePopup()
	case "[":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "copy_mode"})
	case "/":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "search"})
	case "y":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "quick_hints"})
	case ":", "ctrl+k", "ctrl+p":
		m.openCommandPalette()
		return nil
	case "?":
		m.openHelpModal()
		return nil
	case "m":
		return m.cycleTheme()
	case "d":
		return runtime.Quit("detach")
	case "Q":
		m.openQuitModal()
		return nil
	default:
		return nil
	}
}
