package tui

import (
	"sort"
	"strings"

	"dodo/internal/core"
)

// defaultGlobalKeybindings returns the default Tier 2 global shortcut map
// (normalized lowercase key name -> workbench command ID).
func defaultGlobalKeybindings() map[string]string {
	return map[string]string{
		"ctrl+space":      "app.prefix",
		"ctrl+q":          "app.quit",
		"alt+q":           "app.quit",
		"ctrl+k":          "app.commands",
		"f1":              "app.commands",
		"ctrl+p":          "app.quickOpen",
		"ctrl+b":          "view.toggleSidebar",
		"alt+a":           "pane.agent",
		"alt+t":           "pane.terminal",
		"alt+d":           "pane.diff",
		"alt+f":           "pane.files",
		"alt+i":           "pane.inbox",
		"alt+n":           "workspace.new",
		"alt+shift+n":     "tab.new",
		"alt+,":           "tab.prev",
		"alt+.":           "tab.next",
		"alt+shift+w":     "tab.close",
		"alt+w":           "pane.close",
		"alt+z":           "view.toggleZoom",
		"alt+p":           "agent.jumpPermission",
		"alt+v":           "pane.splitRight",
		"alt+s":           "pane.splitDown",
		"alt+h":           "pane.focusLeft",
		"alt+left":        "pane.focusLeft",
		"alt+l":           "pane.focusRight",
		"alt+right":       "pane.focusRight",
		"alt+k":           "pane.focusUp",
		"alt+up":          "pane.focusUp",
		"alt+j":           "pane.focusDown",
		"alt+down":        "pane.focusDown",
		"alt+shift+h":     "pane.resizeLeft",
		"alt+shift+left":  "pane.resizeLeft",
		"alt+shift+l":     "pane.resizeRight",
		"alt+shift+right": "pane.resizeRight",
		"alt+shift+k":     "pane.resizeUp",
		"alt+shift+up":    "pane.resizeUp",
		"alt+shift+j":     "pane.resizeDown",
		"alt+shift+down":  "pane.resizeDown",
		"alt+1":           "workspace.1",
		"alt+2":           "workspace.2",
		"alt+3":           "workspace.3",
		"alt+4":           "workspace.4",
		"alt+5":           "workspace.5",
		"alt+6":           "workspace.6",
		"alt+7":           "workspace.7",
		"alt+8":           "workspace.8",
		"alt+9":           "workspace.9",
	}
}

// normalizeKeybindingKey canonicalizes a user-configured keybinding string such
// as "Shift+Alt+N" or "Ctrl+Esc" into normalizeKey's canonical format
// ("ctrl+alt+shift+<key>"). Unrecognized modifiers (e.g. "cmd+k", "super+t",
// "ctr+k") are rejected by returning "" so they cannot silently strip to a bare
// printable key and hijack typing globally.
func normalizeKeybindingKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if s == "+" {
		return "+"
	}
	parts := strings.Split(s, "+")
	var hasCtrl, hasAlt, hasShift bool
	var key string
	for i := 0; i < len(parts); i++ {
		p := strings.TrimSpace(parts[i])
		if i < len(parts)-1 {
			// Handle literal "+" key like "alt++" where trailing split parts are ["", ""].
			if p == "" && i == len(parts)-2 && strings.TrimSpace(parts[len(parts)-1]) == "" {
				key = "+"
				break
			}
			switch p {
			case "ctrl", "control":
				hasCtrl = true
			case "alt", "opt", "option", "meta":
				hasAlt = true
			case "shift":
				hasShift = true
			default:
				return ""
			}
			continue
		}
		if p == "" {
			return ""
		}
		switch p {
		case "ctrl", "control", "alt", "opt", "option", "meta", "shift":
			return ""
		}
		key = p
	}
	switch key {
	case "esc":
		key = "escape"
	case "return":
		key = "enter"
	case "pgup":
		key = "pageup"
	case "pgdn", "pgdown":
		key = "pagedown"
	case "del":
		key = "delete"
	case " ":
		key = "space"
	}
	if key == "" {
		return ""
	}
	var b strings.Builder
	if hasCtrl {
		b.WriteString("ctrl+")
	}
	if hasAlt {
		b.WriteString("alt+")
	}
	if hasShift {
		b.WriteString("shift+")
	}
	b.WriteString(key)
	return b.String()
}

// formatKeybindingBadge formats a normalized key name ("alt+shift+n") for display ("Alt+Shift+N").
func formatKeybindingBadge(key string) string {
	if key == "" {
		return ""
	}
	parts := strings.Split(key, "+")
	for i, p := range parts {
		switch p {
		case "ctrl":
			parts[i] = "Ctrl"
		case "alt":
			parts[i] = "Alt"
		case "shift":
			parts[i] = "Shift"
		case "space":
			parts[i] = "Space"
		case "escape":
			parts[i] = "Esc"
		case "enter":
			parts[i] = "Enter"
		case "tab":
			parts[i] = "Tab"
		case "pageup":
			parts[i] = "PgUp"
		case "pagedown":
			parts[i] = "PgDn"
		default:
			if len(p) == 1 && p[0] >= 'a' && p[0] <= 'z' {
				parts[i] = strings.ToUpper(p)
			} else if strings.HasPrefix(p, "f") && len(p) <= 3 {
				parts[i] = strings.ToUpper(p)
			} else if len(p) > 0 {
				parts[i] = strings.ToUpper(p[:1]) + p[1:]
			}
		}
	}
	return strings.Join(parts, "+")
}

// rebuildKeybindings constructs the active global keybinding table from defaults
// overlaid with a.cfg.Keybindings (empty string unbinds a default shortcut) and
// returns any rejected user keybinding specs in sorted order.
func (a *App) rebuildKeybindings() []string {
	bindings := defaultGlobalKeybindings()
	var invalid []string
	for rawKey, rawCmd := range a.cfg.Keybindings {
		k := normalizeKeybindingKey(rawKey)
		if k == "" {
			if trimmed := strings.TrimSpace(rawKey); trimmed != "" {
				invalid = append(invalid, trimmed)
			}
			continue
		}
		cmdID := strings.TrimSpace(rawCmd)
		if cmdID == "" {
			delete(bindings, k)
			continue
		}
		bindings[k] = cmdID
	}
	sort.Strings(invalid)
	a.bindings = bindings
	return invalid
}

// shortcutBadge returns a formatted display badge for cmdID reflecting active
// user keybinding overrides. If cmdID has no bound key, returns fallback
// (typically a slash command hint like "/settings" or "").
func (a *App) shortcutBadge(cmdID, fallback string) string {
	var keys []string
	for k, id := range a.bindings {
		if id == cmdID {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return fallback
	}
	sort.Slice(keys, func(i, j int) bool {
		// Prefer custom keys over defaults, and concise keys (e.g. ctrl+k over f1, alt+h over alt+left).
		_, iDef := defaultGlobalKeybindings()[keys[i]]
		_, jDef := defaultGlobalKeybindings()[keys[j]]
		if iDef != jDef {
			return !iDef
		}
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) < len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return formatKeybindingBadge(keys[0])
}

// executeGlobalCommand executes a named Tier 2 global workbench command.
// It returns true if cmdID is a recognized command.
func (a *App) executeGlobalCommand(cmdID string) bool {
	switch cmdID {
	case "app.prefix":
		a.setClientPrefix("ctrl+space")
		return true
	case "app.quit":
		if a.daemon != nil {
			a.detachReq = true
		} else {
			a.RequestQuit()
		}
		return true
	case "app.commands":
		a.openCommandPalette()
		return true
	case "app.quickOpen":
		a.openQuickOpenModal()
		return true
	case "app.settings":
		a.openConfigPane()
		return true
	case "app.hooks":
		a.openHooksConfigPane()
		return true
	case "app.reloadConfig":
		a.reloadConfig(true)
		return true
	case "app.switchTheme":
		a.openThemePickerModal()
		return true
	case "view.toggleSidebar":
		a.toggleSidebar()
		return true
	case "view.toggleZoom":
		a.toggleZoom()
		return true
	case "pane.agent":
		a.mgr.FocusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return true
	case "pane.terminal":
		a.togglePane(core.PaneTerminal)
		return true
	case "pane.diff":
		a.togglePane(core.PaneDiff)
		return true
	case "pane.files":
		a.togglePane(core.PaneFiles)
		return true
	case "pane.inbox":
		a.openInboxPane()
		return true
	case "pane.hide":
		a.hideActivePane()
		return true
	case "pane.close":
		a.closeActivePane()
		return true
	case "pane.splitRight":
		a.openSplitPickerModal(core.SplitHorizontal)
		return true
	case "pane.splitDown":
		a.openSplitPickerModal(core.SplitVertical)
		return true
	case "pane.focusLeft":
		if !a.mgr.Navigate(core.DirLeft) && a.sidebarRect.W > 0 {
			a.focus = FocusSidebar
		} else {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.focusRight":
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		} else if a.mgr.Navigate(core.DirRight) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.focusUp":
		if a.mgr.Navigate(core.DirUp) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.focusDown":
		if a.mgr.Navigate(core.DirDown) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.resizeLeft":
		a.mgr.ResizeActive(core.DirLeft, 0.05)
		return true
	case "pane.resizeRight":
		a.mgr.ResizeActive(core.DirRight, 0.05)
		return true
	case "pane.resizeUp":
		a.mgr.ResizeActive(core.DirUp, 0.05)
		return true
	case "pane.resizeDown":
		a.mgr.ResizeActive(core.DirDown, 0.05)
		return true
	case "tab.new":
		a.openNewTabPickerModal()
		return true
	case "tab.prev":
		a.cycleWorkspaceTab(-1)
		return true
	case "tab.next":
		a.cycleWorkspaceTab(1)
		return true
	case "tab.close":
		a.closeActiveTab()
		return true
	case "workspace.new":
		a.openNewWorkspaceModal()
		return true
	case "workspace.1", "workspace.2", "workspace.3", "workspace.4", "workspace.5",
		"workspace.6", "workspace.7", "workspace.8", "workspace.9":
		slot := int(cmdID[len(cmdID)-1] - '0')
		if a.mgr.SwitchWorkspaceByIndex(slot) {
			a.sidebarIdx = slot - 1
			a.SyncFocusWithActivePane()
		}
		return true
	case "agent.jumpPermission":
		a.jumpToPermission()
		return true
	case "agent.toggleThinking":
		if ag := a.activeAgent(); ag != nil {
			ag.ToggleLatestThinking()
		}
		return true
	case "git.branches":
		a.openBranchModal()
		return true
	case "git.pr":
		a.openPRView()
		return true
	default:
		return false
	}
}
