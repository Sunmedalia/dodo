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
		{Group: "Splits & Panes", Key: "^B \" / s", Label: "Split down (terminal)"},
		{Group: "Splits & Panes", Key: "^B z / I / R", Label: "Zoom / Hide / Restore hidden pane"},
		{Group: "Splits & Panes", Key: "^B x / r", Label: "Close / Rename active pane"},
		{Group: "Splits & Panes", Key: "^B { / }", Label: "Swap pane prev / next"},
		{Group: "Splits & Panes", Key: "^B Space / =", Label: "Cycle preset / Balance ratios"},
		{Group: "Navigation", Key: "^B h/j/k/l", Label: "Focus pane Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B Arrows", Label: "Focus pane in direction"},
		{Group: "Navigation", Key: "^B H/J/K/L", Label: "Resize split Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B o / ; / N", Label: "Next / Last / Jump to pane"},
		{Group: "Navigation", Key: "^B t / f / g", Label: "Focus or split Term/Files/Diff"},
		{Group: "Navigation", Key: "^B : -> git.*", Label: "Git PRs / Issues / History / Branches / Commit"},
		{Group: "Navigation", Key: "^B i / M / C", Label: "Inbox / Group Chat / Settings"},
		{Group: "Navigation", Key: "Alt+B / ^B b", Label: "Dodo Bot (framework operator)"},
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

	// Terminal lock mode: only active while a non-floating terminal pane holds focus.
	// Passes every key straight through except the unlock chord and literal_prefix
	// (which emits a single literal prefix key instead of flushing double keys).
	if m.isTermLockActive() {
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
		if match == chordMatched && (action == "literal_prefix" || action == "literal_ctrl_b") {
			if len(buffered) > 0 && buffered[0] != nil {
				return m.forwardOrSyncInput(runtime.KeyMsg{EventKey: buffered[0]})
			}
			return m.executeKeyAction("literal_prefix")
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
		// Yield Ctrl+P only when the focused pane has an active inline/history search
		// or picker (so live Terminal still opens Quick Open).
		if !wasPending && action == "quick_open" && m.focusedPaneClaimsCtrlP() {
			return m.forwardOrSyncInput(msg)
		}
		// Yield bare Alt+B when the focused pane accepts raw text/shell input so
		// readline/composer backward-word stays intact (^B b works everywhere).
		if !wasPending && action == "open_bot" && m.focusedPaneClaimsAltB() {
			return m.forwardOrSyncInput(msg)
		}
		return m.executeKeyAction(action)
	case chordNone:
		if wasPending {
			m.prefixArmed = false
			return m.pushToast(kit.ToastInfo, "Prefix", "Unknown prefix key: "+prefixKeyName(msg.EventKey))
		}
	}

	// Keyboard sidebar navigation when sidebar holds focus (^B 0).
	if m.sidebarFocused {
		return m.handleSidebarKey(msg.EventKey)
	}

	// Dismiss visible floating popup with Esc (when non-raw) or Esc/Enter/q/Ctrl+D
	// when the floating popup terminal has exited.
	if m.isFloatingPopupFocused() {
		if fp := m.store.FocusedPane(); fp != nil {
			if pm := m.ensurePane(*fp); pm != nil {
				keyName := kit.NormalizeKey(msg.EventKey)
				if strings.Contains(strings.ToUpper(pm.Badge()), "EXITED") &&
					(keyName == "escape" || keyName == "enter" || keyName == "q" || keyName == "ctrl+d") {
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
		if m.ops.zenMode {
			m.exitZenMode()
		}
		if !m.store.SidebarOpen {
			m.store.ToggleSidebar()
			m.persistSidebarState()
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

func (m *WorkbenchModel) isFocusedTerminalPane() bool {
	if m.sidebarFocused {
		return false
	}
	fp := m.store.FocusedPane()
	return fp != nil && canonicalKind(fp.Kind) == "terminal"
}

func (m *WorkbenchModel) isTermLockActive() bool {
	return m.termLocked && !m.isFloatingPopupFocused() && m.isFocusedTerminalPane()
}

type ctrlPClaimer interface {
	ClaimsCtrlP() bool
}

func (m *WorkbenchModel) focusedPaneClaimsCtrlP() bool {
	if m.sidebarFocused {
		return false
	}
	fp := m.store.FocusedPane()
	if fp == nil {
		return false
	}
	pm := m.ensurePane(*fp)
	if pm == nil {
		return false
	}
	if c, ok := pm.(ctrlPClaimer); ok {
		return c.ClaimsCtrlP()
	}
	switch canonicalKind(fp.Kind) {
	case "config", "inbox", "files", "diff":
		return pm.AcceptsRawKeys()
	case "terminal":
		return strings.Contains(strings.ToUpper(pm.Badge()), "SEARCH")
	case "agent", "group", "bot":
		for _, h := range pm.FooterHints() {
			if h.Label == "Navigate" || h.Label == "Close Search" {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (m *WorkbenchModel) focusedPaneClaimsAltB() bool {
	if m.sidebarFocused {
		return false
	}
	fp := m.store.FocusedPane()
	if fp == nil {
		return false
	}
	pm := m.ensurePane(*fp)
	if pm == nil {
		return false
	}
	return pm.AcceptsRawKeys()
}

func (m *WorkbenchModel) toggleTermLock() runtime.Cmd {
	if !m.termLocked && (m.isFloatingPopupFocused() || !m.isFocusedTerminalPane()) {
		return m.pushToast(kit.ToastInfo, "Terminal Lock", "Focus a non-floating terminal pane to enable Terminal Lock")
	}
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
	norm := normalizeKeyToken(tok)
	if norm == "" {
		return nil
	}
	var mods tcell.ModMask
	rest := norm
	for {
		if r, ok := strings.CutPrefix(rest, "ctrl+"); ok {
			mods |= tcell.ModCtrl
			rest = r
		} else if r, ok := strings.CutPrefix(rest, "alt+"); ok {
			mods |= tcell.ModAlt
			rest = r
		} else if r, ok := strings.CutPrefix(rest, "shift+"); ok {
			mods |= tcell.ModShift
			rest = r
		} else {
			break
		}
	}
	if mods&tcell.ModCtrl != 0 {
		switch rest {
		case "space":
			return tcell.NewEventKey(tcell.KeyNUL, "", mods)
		case `\`:
			return tcell.NewEventKey(tcell.KeyFS, "", mods)
		case "]":
			return tcell.NewEventKey(tcell.KeyGS, "", mods)
		case "^":
			return tcell.NewEventKey(tcell.KeyRS, "", mods)
		case "_":
			return tcell.NewEventKey(tcell.KeyUS, "", mods)
		}
		if len(rest) == 1 && rest[0] >= 'a' && rest[0] <= 'z' {
			k := tcell.KeyCtrlA + tcell.Key(rest[0]-'a')
			return tcell.NewEventKey(k, "", mods)
		}
	}
	named := map[string]tcell.Key{
		"escape":    tcell.KeyEsc,
		"enter":     tcell.KeyEnter,
		"tab":       tcell.KeyTab,
		"backspace": tcell.KeyBackspace2,
		"delete":    tcell.KeyDelete,
		"insert":    tcell.KeyInsert,
		"up":        tcell.KeyUp,
		"down":      tcell.KeyDown,
		"left":      tcell.KeyLeft,
		"right":     tcell.KeyRight,
		"home":      tcell.KeyHome,
		"end":       tcell.KeyEnd,
		"pageup":    tcell.KeyPgUp,
		"pagedown":  tcell.KeyPgDn,
		"f1":        tcell.KeyF1,
		"f2":        tcell.KeyF2,
		"f3":        tcell.KeyF3,
		"f4":        tcell.KeyF4,
		"f5":        tcell.KeyF5,
		"f6":        tcell.KeyF6,
		"f7":        tcell.KeyF7,
		"f8":        tcell.KeyF8,
		"f9":        tcell.KeyF9,
		"f10":       tcell.KeyF10,
		"f11":       tcell.KeyF11,
		"f12":       tcell.KeyF12,
	}
	if k, ok := named[rest]; ok {
		return tcell.NewEventKey(k, "", mods)
	}
	if rest == "space" {
		return tcell.NewEventKey(tcell.KeyRune, " ", mods)
	}
	if len([]rune(rest)) == 1 {
		s := rest
		if mods&tcell.ModShift != 0 && len(s) == 1 && s[0] >= 'a' && s[0] <= 'z' {
			s = strings.ToUpper(s)
		}
		return tcell.NewEventKey(tcell.KeyRune, s, mods)
	}
	return nil
}
