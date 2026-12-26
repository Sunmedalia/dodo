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
		{Group: "Splits & Panes", Key: "^B z / I / R", Label: "Zoom / Hide / Restore hidden pane"},
		{Group: "Splits & Panes", Key: "^B x / r", Label: "Close / Rename active pane"},
		{Group: "Splits & Panes", Key: "^B { / }", Label: "Swap pane prev / next"},
		{Group: "Splits & Panes", Key: "^B Space / =", Label: "Cycle preset / Balance ratios"},
		{Group: "Navigation", Key: "^B h/j/k/l", Label: "Focus pane Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B Arrows", Label: "Focus pane in direction"},
		{Group: "Navigation", Key: "^B H/J/K/L", Label: "Resize split Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B o / ; / N", Label: "Next / Last / Jump to pane"},
		{Group: "Navigation", Key: "^B a / t / f / g", Label: "Focus or split Agent/Term/Files/Diff"},
		{Group: "Navigation", Key: "^B : -> git.*", Label: "Git PRs / Issues / History / Branches / Commit"},
		{Group: "Navigation", Key: "^B i / M / C", Label: "Inbox / Group Chat / Settings"},
		{Group: "Navigation", Key: "^B A / P", Label: "Agent switcher / Jump to approval"},
		{Group: "Navigation", Key: "^B T / < / >", Label: "New / Prev / Next terminal sub-tab"},
		{Group: "Tabs & Workspaces", Key: "^B c / , / &", Label: "New / Rename / Close active tab"},
		{Group: "Tabs & Workspaces", Key: "^B n / p / 1..9", Label: "Next / Prev / Jump to tab 1..9"},
		{Group: "Tabs & Workspaces", Key: "^B w / W / $", Label: "Switch / New / Rename workspace"},
		{Group: "Tabs & Workspaces", Key: "Alt+1..9", Label: "Switch workspace 1..9"},
		{Group: "Workbench & Modes", Key: "^P / ^B F", Label: "Quick Open file (MRU)"},
		{Group: "Workbench & Modes", Key: "^B e / 0", Label: "Toggle / Focus sidebar"},
		{Group: "Workbench & Modes", Key: "^B u / U / Alt+Spc", Label: "Floating popup / Run command"},
		{Group: "Workbench & Modes", Key: "^B G / Z", Label: "Terminal lock / Zen full-screen mode"},
		{Group: "Workbench & Modes", Key: "^B E / Y", Label: "Switch project / Workbench todos"},
		{Group: "Workbench & Modes", Key: "^B O / B / D", Label: "Tasks / Scripts & Ports / Diagnostics"},
		{Group: "Workbench & Modes", Key: "^B [ / / / y", Label: "Copy mode / Search / Quick hints"},
		{Group: "Workbench & Modes", Key: "^B : / ^K", Label: "Command Palette"},
		{Group: "Workbench & Modes", Key: "^B ? / m", Label: "Keybinding help / Cycle theme"},
		{Group: "Workbench & Modes", Key: "^B ^B / Esc", Label: "Literal ^B / Cancel prefix"},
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
		return m.cancelActiveDrags()
	}
	if m.sel.active {
		m.clearShellSelection()
	}
	// Active modal overlays always intercept keys first.
	if m.overlay != overlayNone {
		m.prefixArmed = false
		m.keys.reset()
		return m.handleOverlayKey(msg.EventKey)
	}

	// Ctrl+R reconnects immediately whenever the daemon connection is degraded.
	if !m.prefixArmed && !m.termLocked && kit.NormalizeKey(msg.EventKey) == "ctrl+r" && m.shouldShowReconnectBanner() {
		return m.reconnectNow()
	}

	// Terminal lock mode: pass every key straight to the focused pane except
	// the configured toggle_term_lock chord. Buffer pending prefix keys so
	// non-unlock sequences (e.g. nested tmux ^B c) pass through verbatim.
	if m.termLocked {
		match, action, wasPending := m.keys.step(msg.EventKey)
		if match == chordPending {
			m.prefixArmed = true
			m.ops.lockedPendingKeys = append(m.ops.lockedPendingKeys, msg.EventKey)
			return nil
		}
		m.prefixArmed = false
		buffered := m.ops.lockedPendingKeys
		m.ops.lockedPendingKeys = nil
		if match == chordMatched && action == "toggle_term_lock" {
			return m.toggleTermLock()
		}
		var cmds []runtime.Cmd
		if wasPending {
			for _, pev := range buffered {
				if cmd := m.forwardOrSyncInput(runtime.KeyMsg{EventKey: pev}); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
		if cmd := m.forwardOrSyncInput(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return runtime.Batch(cmds...)
	}

	// Chord trie resolution (supports default ^B prefix, non-colliding direct
	// shortcuts, and user overrides from cfg.Keybindings).
	match, action, wasPending := m.keys.step(msg.EventKey)
	switch match {
	case chordPending:
		m.prefixArmed = true
		return nil
	case chordMatched:
		m.prefixArmed = false
		// Do not steal Ctrl+P from panes capturing raw input (e.g. terminal, composer, search).
		if !wasPending && action == "quick_open" && m.focusedPaneAcceptsRawKeys() {
			return m.forwardOrSyncInput(msg)
		}
		return m.executeKeyAction(action)
	case chordNone:
		if wasPending {
			m.prefixArmed = false
			return nil
		}
	}

	// Keyboard sidebar navigation when sidebar holds focus (^B 0).
	if m.sidebarFocused {
		return m.handleSidebarKey(msg.EventKey)
	}

	// Dismiss visible floating popup with Esc (when non-raw) or Esc/Enter/q
	// when the floating popup terminal has exited.
	if m.isFloatingPopupFocused() {
		if fp := m.store.FocusedPane(); fp != nil {
			if pm := m.ensurePane(*fp); pm != nil {
				keyName := kit.NormalizeKey(msg.EventKey)
				if strings.Contains(strings.ToUpper(pm.Badge()), "EXITED") &&
					(keyName == "escape" || keyName == "enter" || keyName == "q") {
					return m.closePopup()
				}
				if keyName == "escape" && !pm.AcceptsRawKeys() {
					return m.togglePopup()
				}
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

type liveSyncInputPane interface {
	AcceptsLiveSyncInput() bool
}

func allowsLiveSyncInput(pm pane.Model) bool {
	if pm == nil {
		return false
	}
	if lp, ok := pm.(liveSyncInputPane); ok {
		return lp.AcceptsLiveSyncInput()
	}
	return pm.AcceptsRawKeys()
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
	if !allowsLiveSyncInput(pm) {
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
		if tpm := m.ensurePane(p); allowsLiveSyncInput(tpm) {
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

func (m *WorkbenchModel) executeKeyAction(action string) runtime.Cmd {
	switch action {
	case "", "cancel_prefix":
		return nil
	case "literal_prefix", "literal_ctrl_b":
		if m.keys != nil && m.keys.prefixKey != "" && m.keys.prefixKey != "ctrl+b" {
			if ev := syntheticPrefixKeyEvent(m.keys.prefixKey); ev != nil {
				return m.forwardOrSyncInput(runtime.KeyMsg{EventKey: ev})
			}
		}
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
	case "focus_left":
		return m.focusDirection(layout.DirLeft)
	case "focus_down":
		return m.focusDirection(layout.DirDown)
	case "focus_up":
		return m.focusDirection(layout.DirUp)
	case "focus_right":
		return m.focusDirection(layout.DirRight)
	case "resize_left":
		return m.resizeFocused(layout.DirLeft)
	case "resize_down":
		return m.resizeFocused(layout.DirDown)
	case "resize_up":
		return m.resizeFocused(layout.DirUp)
	case "resize_right":
		return m.resizeFocused(layout.DirRight)
	case "focus_next_pane":
		return m.focusCyclePane(1)
	case "focus_last_pane":
		return m.focusLastPane()
	case "focus_sidebar":
		m.restoreThemePreview()
		if !m.store.SidebarOpen {
			m.store.ToggleSidebar()
			m.sidebarFocused = true
			return m.syncPaneGeometries(false)
		}
		m.sidebarFocused = !m.sidebarFocused
		return nil
	case "open_palette":
		m.openCommandPalette()
		return nil
	case "toggle_term_lock":
		return m.toggleTermLock()
	}
	if strings.HasPrefix(action, "switch_tab_") && len(action) == len("switch_tab_1") {
		n := int(action[len(action)-1] - '0')
		if n >= 1 && n <= 9 {
			return m.switchTabNumber(n)
		}
	}
	if strings.HasPrefix(action, "switch_workspace_") && len(action) == len("switch_workspace_1") {
		n := int(action[len(action)-1] - '0')
		if n >= 1 && n <= 9 {
			return m.switchWorkspaceNumber(n)
		}
	}
	return m.executePaletteAction(action)
}

func (m *WorkbenchModel) toggleTermLock() runtime.Cmd {
	m.termLocked = !m.termLocked
	m.prefixArmed = false
	m.ops.lockedPendingKeys = nil
	m.keys.reset()
	if m.termLocked {
		return m.pushToast(kit.ToastWarning, "Locked", "Keys pass through — press "+m.keys.lockChord+" to unlock")
	}
	return m.pushToast(kit.ToastInfo, "Unlocked", "Workbench shortcuts enabled")
}

func syntheticPrefixKeyEvent(tok string) *tcell.EventKey {
	if tok == "ctrl+space" {
		return tcell.NewEventKey(tcell.KeyNUL, "", tcell.ModCtrl)
	}
	if strings.HasPrefix(tok, "ctrl+") && len(tok) == 6 && tok[5] >= 'a' && tok[5] <= 'z' {
		k := tcell.KeyCtrlA + tcell.Key(tok[5]-'a')
		return tcell.NewEventKey(k, "", tcell.ModCtrl)
	}
	return nil
}
