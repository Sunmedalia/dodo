package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"dodo/internal/ui/kit"
	"github.com/gdamore/tcell/v3"
)

type chordNode struct {
	action   string
	children map[string]*chordNode
}

// keybindingMap stores both default v2 bindings and user-configured overrides
// from config.Config.Keybindings (supporting Ghostty-style chords such as
// "ctrl+b>v", "ctrl+space>g", "alt+1", "ctrl+p", and "unbind"/"none").
type keybindingMap struct {
	root        *chordNode
	byAction    map[string]string // canonical display shortcut for each action
	prefixKey   string            // primary prefix trigger (default "ctrl+b")
	lockChord   string            // display label of unlock chord
	hasCustom   bool
	warnings    []string          // validation warnings for invalid user keybinding overrides
	activeTrail []string          // buffered partial chord keys while waiting for next step
}

func newKeybindingMap(overrides map[string]string) *keybindingMap {
	km := &keybindingMap{
		root:      &chordNode{children: make(map[string]*chordNode)},
		byAction:  make(map[string]string),
		prefixKey: "ctrl+b",
	}
	defaults := defaultKeybindings()
	// Support changing the global prefix key via either {"prefix": "ctrl+a"}
	// or {"ctrl+a": "app.prefix"} before applying individual chord overrides.
	sortedOverrideKeys := slices.Sorted(maps.Keys(overrides))
	customPrefix := ""
	for _, rawKey := range sortedOverrideKeys {
		rawVal := overrides[rawKey]
		kLow := strings.ToLower(strings.TrimSpace(rawKey))
		vLow := strings.ToLower(strings.TrimSpace(rawVal))
		if kLow == "prefix" || kLow == "app.prefix" {
			if p := normalizeKeyToken(rawVal); p != "" {
				customPrefix = p
			} else if strings.TrimSpace(rawVal) != "" {
				km.warnings = append(km.warnings, fmt.Sprintf("invalid prefix key %q", rawVal))
			}
		} else if vLow == "prefix" || vLow == "app.prefix" {
			if p := normalizeKeyToken(rawKey); p != "" {
				customPrefix = p
			} else if strings.TrimSpace(rawKey) != "" {
				km.warnings = append(km.warnings, fmt.Sprintf("invalid prefix key %q", rawKey))
			}
		}
	}
	if customPrefix != "" && customPrefix != "ctrl+b" {
		km.prefixKey = customPrefix
		rebound := make(map[string]string, len(defaults))
		for chord, action := range defaults {
			if chord == customPrefix {
				continue // remove conflicting direct binding when prefix is rebound to this key
			}
			if rest, ok := strings.CutPrefix(chord, "ctrl+b>"); ok {
				if rest == "ctrl+b" {
					rest = customPrefix
				}
				rebound[customPrefix+">"+rest] = action
			} else {
				rebound[chord] = action
			}
		}
		defaults = rebound
	}
	// Apply defaults first.
	for chord, action := range defaults {
		km.bindSteps(parseChordSteps(chord), action)
	}
	// Apply user overrides from cfg.Keybindings in deterministic sorted key order.
	if len(overrides) > 0 {
		km.hasCustom = true
		for _, rawChord := range sortedOverrideKeys {
			rawAction := overrides[rawChord]
			kLow := strings.ToLower(strings.TrimSpace(rawChord))
			vLow := strings.ToLower(strings.TrimSpace(rawAction))
			if kLow == "prefix" || kLow == "app.prefix" || vLow == "prefix" || vLow == "app.prefix" {
				continue
			}
			steps := parseChordSteps(rawChord)
			action := canonicalKeyAction(rawAction)
			if len(steps) == 0 {
				km.warnings = append(km.warnings, fmt.Sprintf("invalid keybinding chord %q", rawChord))
				continue
			}
			if action == "" || action == "unbind" || action == "none" {
				km.unbindSteps(steps)
				continue
			}
			if !isKnownKeyAction(action) {
				km.warnings = append(km.warnings, fmt.Sprintf("unknown keybinding action %q for %q", rawAction, rawChord))
				continue
			}
			km.bindSteps(steps, action)
		}
	}
	km.rebuildIndex()
	return km
}

func defaultKeybindings() map[string]string {
	b := map[string]string{
		// Non-colliding direct global shortcuts.
		"ctrl+p":    "quick_open",
		"alt+space": "toggle_popup",
		"alt+1":     "switch_workspace_1",
		"alt+2":     "switch_workspace_2",
		"alt+3":     "switch_workspace_3",
		"alt+4":     "switch_workspace_4",
		"alt+5":     "switch_workspace_5",
		"alt+6":     "switch_workspace_6",
		"alt+7":     "switch_workspace_7",
		"alt+8":     "switch_workspace_8",
		"alt+9":     "switch_workspace_9",

		// Default v2 Ctrl+B prefix bindings.
		"ctrl+b>ctrl+b":  "literal_prefix",
		"ctrl+b>escape":  "cancel_prefix",
		"ctrl+b>%":       "split_right_terminal",
		"ctrl+b>v":       "split_right_terminal",
		"ctrl+b>shift+v": "split_right_agent",
		"ctrl+b>\"":      "split_down_terminal",
		"ctrl+b>s":       "split_down_terminal",
		"ctrl+b>shift+s": "split_down_agent",
		"ctrl+b>h":       "focus_left",
		"ctrl+b>left":    "focus_left",
		"ctrl+b>j":       "focus_down",
		"ctrl+b>down":    "focus_down",
		"ctrl+b>k":       "focus_up",
		"ctrl+b>up":      "focus_up",
		"ctrl+b>l":       "focus_right",
		"ctrl+b>right":   "focus_right",
		"ctrl+b>shift+h": "resize_left",
		"ctrl+b>shift+j": "resize_down",
		"ctrl+b>shift+k": "resize_up",
		"ctrl+b>shift+l": "resize_right",
		"ctrl+b>z":       "toggle_zoom",
		"ctrl+b>x":       "close_pane",
		"ctrl+b>{":       "swap_prev",
		"ctrl+b>}":       "swap_next",
		"ctrl+b>space":   "cycle_preset",
		"ctrl+b>=":       "balance_layout",
		"ctrl+b>o":       "focus_next_pane",
		"ctrl+b>;":       "focus_last_pane",
		"ctrl+b>c":       "new_tab",
		"ctrl+b>n":       "next_tab",
		"ctrl+b>p":       "prev_tab",
		"ctrl+b>1":       "switch_tab_1",
		"ctrl+b>2":       "switch_tab_2",
		"ctrl+b>3":       "switch_tab_3",
		"ctrl+b>4":       "switch_tab_4",
		"ctrl+b>5":       "switch_tab_5",
		"ctrl+b>6":       "switch_tab_6",
		"ctrl+b>7":       "switch_tab_7",
		"ctrl+b>8":       "switch_tab_8",
		"ctrl+b>9":       "switch_tab_9",
		"ctrl+b>,":       "rename_tab",
		"ctrl+b>&":       "close_tab",
		"ctrl+b>w":       "switch_workspace",
		"ctrl+b>shift+w": "new_workspace",
		"ctrl+b>$":       "rename_workspace",
		"ctrl+b>e":       "toggle_sidebar",
		"ctrl+b>0":       "focus_sidebar",
		"ctrl+b>a":       "pane_agent",
		"ctrl+b>t":       "pane_terminal",
		"ctrl+b>shift+t": "new_term_tab",
		"ctrl+b><":       "prev_term_tab",
		"ctrl+b>>":       "next_term_tab",
		"ctrl+b>shift+x": "close_term_tab",
		"ctrl+b>ctrl+r":  "restart_term_tab",
		"ctrl+b>f":       "pane_files",
		"ctrl+b>g":       "pane_diff",
		"ctrl+b>u":       "toggle_popup",
		"ctrl+b>shift+u": "run_popup_cmd",
		"ctrl+b>[":       "copy_mode",
		"ctrl+b>/":       "pane_search",
		"ctrl+b>y":       "quick_hints",
		"ctrl+b>:":       "open_palette",
		"ctrl+b>ctrl+k":  "open_palette",
		"ctrl+b>ctrl+p":  "open_palette",
		"ctrl+b>?":       "show_help",
		"ctrl+b>m":       "cycle_theme",
		"ctrl+b>d":       "detach",
		"ctrl+b>shift+q": "quit_modal",

		// Extended v2 prefix actions for legacy parity.
		"ctrl+b>shift+g": "toggle_term_lock",
		"ctrl+b>shift+i": "hide_pane",
		"ctrl+b>shift+r": "restore_hidden",
		"ctrl+b>r":       "rename_pane",
		"ctrl+b>shift+p": "jump_permission",
		"ctrl+b>shift+f": "quick_open",
		"ctrl+b>shift+a": "agent_switcher",
		"ctrl+b>shift+n": "jump_pane",
		"ctrl+b>*":       "toggle_sync_input",
		"ctrl+b>i":       "pane_inbox",
		"ctrl+b>shift+m": "pane_group",
		"ctrl+b>shift+c": "pane_config",
		"ctrl+b>shift+o": "open_tasks",
		"ctrl+b>shift+b": "open_scripts",
		"ctrl+b>shift+d": "open_diagnostics",
		"ctrl+b>shift+z": "toggle_zen",
		"ctrl+b>shift+e": "switch_project",
		"ctrl+b>(":       "project_prev",
		"ctrl+b>)":       "project_next",
		"ctrl+b>!":       "break_pane",
		"ctrl+b>shift+y": "open_todos",
		"ctrl+b>-":       "jump_back",
	}
	return b
}

// parseChordSteps splits a Ghostty-style chord spec ("ctrl+b>v", "ctrl+b>>", "alt+1")
// into normalized key tokens while preserving a literal '>' key step (e.g. "ctrl+b>>" -> ["ctrl+b", ">"]).
func parseChordSteps(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var parts []string
	cur := strings.Builder{}
	for i := 0; i < len(raw); i++ {
		if raw[i] == '>' {
			if cur.Len() == 0 {
				// Literal '>' token (either standalone ">" or immediately following a '>' delimiter).
				parts = append(parts, ">")
				if i+1 < len(raw) && raw[i+1] == '>' {
					i++ // consume separator after literal '>'
				}
				continue
			}
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(raw[i])
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		k := normalizeKeyToken(p)
		if k == "" {
			return nil
		}
		out = append(out, k)
	}
	return out
}

func normalizeKeyToken(tok string) string {
	t := strings.TrimSpace(tok)
	if t == "" {
		return ""
	}
	// Preserve single uppercase letter as shift+<lower> so "V" == "shift+v".
	if len(t) == 1 && t[0] >= 'A' && t[0] <= 'Z' {
		return "shift+" + strings.ToLower(t)
	}
	// Preserve literal single punctuation/rune keys directly (including "+", "-", ">", "<", "?").
	if runes := []rune(t); len(runes) == 1 {
		r := runes[0]
		if r == ' ' {
			return "space"
		}
		return strings.ToLower(string(r))
	}

	var ctrl, alt, shift bool
	rest := t
	for {
		low := strings.ToLower(rest)
		matched := false
		for _, pfx := range []struct {
			s     string
			c, a, sh bool
		}{
			{"control+", true, false, false},
			{"control-", true, false, false},
			{"ctrl+", true, false, false},
			{"ctrl-", true, false, false},
			{"c+", true, false, false},
			{"c-", true, false, false},
			{"option+", false, true, false},
			{"option-", false, true, false},
			{"opt+", false, true, false},
			{"opt-", false, true, false},
			{"meta+", false, true, false},
			{"meta-", false, true, false},
			{"alt+", false, true, false},
			{"alt-", false, true, false},
			{"m+", false, true, false},
			{"m-", false, true, false},
			{"shift+", false, false, true},
			{"shift-", false, false, true},
			{"s+", false, false, true},
			{"s-", false, false, true},
		} {
			if strings.HasPrefix(low, pfx.s) && len(rest) > len(pfx.s) {
				ctrl = ctrl || pfx.c
				alt = alt || pfx.a
				shift = shift || pfx.sh
				rest = rest[len(pfx.s):]
				matched = true
				break
			}
		}
		if !matched {
			break
		}
	}

	// Single uppercase letter after modifier(s), e.g. "ctrl+V" or "alt+G" -> add shift.
	if len(rest) == 1 && rest[0] >= 'A' && rest[0] <= 'Z' {
		shift = true
		rest = strings.ToLower(rest)
	}
	base := strings.ToLower(strings.TrimSpace(rest))
	switch base {
	case "esc", "escape":
		base = "escape"
	case "return", "cr", "enter":
		base = "enter"
	case "spc", "space", " ":
		base = "space"
	case "backtab":
		shift = true
		base = "tab"
	case "tab":
		base = "tab"
	case "gt":
		base = ">"
	case "lt":
		base = "<"
	case "plus":
		base = "+"
	case "minus":
		base = "-"
	case "pgup", "page_up", "page-up", "pageup":
		base = "pageup"
	case "pgdn", "pgdown", "page_down", "page-down", "pagedown":
		base = "pagedown"
	case "del", "delete":
		base = "delete"
	case "bs", "bksp", "backspace":
		base = "backspace"
	case "ins", "insert":
		base = "insert"
	case "@":
		if ctrl && !alt && !shift {
			base = "space"
		}
	}

	if !isValidKeyBase(base) {
		return ""
	}
	var sb strings.Builder
	if ctrl {
		sb.WriteString("ctrl+")
	}
	if alt {
		sb.WriteString("alt+")
	}
	if shift && (len(base) != 1 || (base[0] >= 'a' && base[0] <= 'z')) {
		sb.WriteString("shift+")
	}
	sb.WriteString(base)
	return sb.String()
}

func isValidKeyBase(base string) bool {
	if base == "" {
		return false
	}
	if len([]rune(base)) == 1 {
		return true
	}
	switch base {
	case "escape", "enter", "space", "tab", "backspace", "delete", "insert",
		"up", "down", "left", "right", "home", "end", "pageup", "pagedown",
		"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12":
		return true
	}
	return false
}

func canonicalKeyAction(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "_")
	// Accept all legacy snake_case, camelCase, and dot-notation command IDs from cfg.Keybindings.
	switch s {
	case "app.commands", "app.palette", "workbench.command_palette", "workbench.commandpalette", "palette.open", "command_palette":
		return "open_palette"
	case "app.quick_open", "app.quickopen", "workbench.quick_open", "workbench.quickopen", "file.quick_open", "quick_open_file":
		return "quick_open"
	case "app.reload_config", "app.reloadconfig", "config.reload", "workbench.reload_config":
		return "reload_config"
	case "app.hooks", "config.hooks", "workbench.hooks", "hooks":
		return "open_hooks"
	case "app.detach", "workbench.detach":
		return "detach"
	case "app.quit", "workbench.quit":
		return "quit_modal"
	case "app.help", "workbench.help":
		return "show_help"
	case "app.theme", "theme.cycle", "workbench.cycle_theme":
		return "cycle_theme"
	case "app.switch_theme", "app.switchtheme", "theme.picker", "theme.pick", "workbench.switch_theme":
		return "open_theme_picker"
	case "app.zen", "view.zen", "view.toggle_zen", "view.togglezen", "workbench.toggle_zen":
		return "toggle_zen"
	case "app.projects", "project.switch", "project.switcher", "workbench.projects", "workbench.switch_project":
		return "switch_project"
	case "project.prev", "project.previous", "app.project_prev", "workbench.project_prev":
		return "project_prev"
	case "project.next", "app.project_next", "workbench.project_next":
		return "project_next"
	case "view.toggle_sidebar", "view.togglesidebar", "sidebar.toggle", "workbench.toggle_sidebar", "workbench.togglesidebar":
		return "toggle_sidebar"
	case "view.focus_sidebar", "view.focussidebar", "sidebar.focus", "workbench.focus_sidebar":
		return "focus_sidebar"
	case "view.toggle_zoom", "view.togglezoom", "pane.zoom", "pane.toggle_zoom", "pane.togglezoom":
		return "toggle_zoom"
	case "pane.split_right", "pane.splitright", "split.right":
		return "split_right_terminal"
	case "pane.split_right_agent", "pane.splitrightagent":
		return "split_right_agent"
	case "pane.split_down", "pane.splitdown", "split.down":
		return "split_down_terminal"
	case "pane.split_down_agent", "pane.splitdownagent":
		return "split_down_agent"
	case "pane.focus_left", "pane.focusleft", "pane.nav_left", "pane.navleft":
		return "focus_left"
	case "pane.focus_right", "pane.focusright", "pane.nav_right", "pane.navright":
		return "focus_right"
	case "pane.focus_up", "pane.focusup", "pane.nav_up", "pane.navup":
		return "focus_up"
	case "pane.focus_down", "pane.focusdown", "pane.nav_down", "pane.navdown":
		return "focus_down"
	case "pane.resize_left", "pane.resizeleft":
		return "resize_left"
	case "pane.resize_right", "pane.resizeright":
		return "resize_right"
	case "pane.resize_up", "pane.resizeup":
		return "resize_up"
	case "pane.resize_down", "pane.resizedown":
		return "resize_down"
	case "pane.focus_next", "pane.focusnext", "pane.next":
		return "focus_next_pane"
	case "pane.focus_last", "pane.focuslast", "pane.last":
		return "focus_last_pane"
	case "pane.swap_prev", "pane.swapprev":
		return "swap_prev"
	case "pane.swap_next", "pane.swapnext":
		return "swap_next"
	case "pane.balance", "pane.balance_layout", "pane.balancelayout", "layout.balance":
		return "balance_layout"
	case "pane.cycle_preset", "pane.cyclepreset", "layout.cycle_preset", "layout.preset":
		return "cycle_preset"
	case "pane.close":
		return "close_pane"
	case "pane.hide":
		return "hide_pane"
	case "pane.restore_hidden", "pane.restorehidden":
		return "restore_hidden"
	case "pane.rename":
		return "rename_pane"
	case "pane.jump":
		return "jump_pane"
	case "pane.break", "pane.break_tab", "pane.breaktab":
		return "break_pane"
	case "pane.join", "pane.join_tab", "pane.jointab":
		return "join_pane"
	case "pane.search", "terminal.search", "terminal.copy_search", "terminal.copysearch":
		return "pane_search"
	case "pane.toggle_agent", "pane.toggleagent", "pane.focus_agent", "pane.focusagent", "pane.agent":
		return "pane_agent"
	case "pane.toggle_term", "pane.toggleterm", "pane.toggle_terminal", "pane.toggleterminal", "pane.terminal", "pane.term":
		return "pane_terminal"
	case "pane.toggle_files", "pane.togglefiles", "pane.files":
		return "pane_files"
	case "pane.toggle_diff", "pane.togglediff", "pane.diff", "pane.review":
		return "pane_diff"
	case "pane.inbox", "inbox.open", "workbench.open_inbox", "workbench.openinbox", "app.inbox":
		return "pane_inbox"
	case "pane.group", "group.open", "workbench.open_group", "workbench.opengroup":
		return "pane_group"
	case "pane.config", "app.settings", "workbench.settings":
		return "pane_config"
	case "term.lock", "terminal.lock", "terminal.toggle_lock", "terminal.togglelock", "workbench.toggle_lock", "workbench.togglelock":
		return "toggle_term_lock"
	case "workbench.send_prefix", "workbench.sendprefix", "app.send_prefix", "send_prefix":
		return "literal_prefix"
	case "terminal.copy_mode", "terminal.copymode", "term.copy_mode":
		return "copy_mode"
	case "terminal.quick_hints", "terminal.quickhints", "term.quick_hints":
		return "quick_hints"
	case "terminal.new_tab", "terminal.newtab", "term.new_tab":
		return "new_term_tab"
	case "terminal.prev_tab", "terminal.prevtab", "term.prev_tab":
		return "prev_term_tab"
	case "terminal.next_tab", "terminal.nexttab", "term.next_tab":
		return "next_term_tab"
	case "terminal.close_tab", "terminal.closetab", "term.close_tab":
		return "close_term_tab"
	case "terminal.restart_tab", "terminal.restarttab", "term.restart_tab":
		return "restart_term_tab"
	case "terminal.sync_input", "terminal.syncinput", "pane.sync_input", "pane.toggle_sync_input", "pane.togglesyncinput", "tab.sync_input":
		return "toggle_sync_input"
	case "popup.toggle", "pane.toggle_floating", "pane.togglefloating", "terminal.popup", "workbench.popup":
		return "toggle_popup"
	case "popup.run", "pane.run_floating", "terminal.popup_run":
		return "run_popup_cmd"
	case "tab.new", "workbench.new_tab":
		return "new_tab"
	case "tab.next", "workbench.next_tab":
		return "next_tab"
	case "tab.prev", "workbench.prev_tab":
		return "prev_tab"
	case "tab.rename", "workbench.rename_tab":
		return "rename_tab"
	case "tab.close", "workbench.close_tab":
		return "close_tab"
	case "tab.1", "workbench.tab_1":
		return "switch_tab_1"
	case "tab.2", "workbench.tab_2":
		return "switch_tab_2"
	case "tab.3", "workbench.tab_3":
		return "switch_tab_3"
	case "tab.4", "workbench.tab_4":
		return "switch_tab_4"
	case "tab.5", "workbench.tab_5":
		return "switch_tab_5"
	case "tab.6", "workbench.tab_6":
		return "switch_tab_6"
	case "tab.7", "workbench.tab_7":
		return "switch_tab_7"
	case "tab.8", "workbench.tab_8":
		return "switch_tab_8"
	case "tab.9", "workbench.tab_9":
		return "switch_tab_9"
	case "workspace.new", "workbench.new_workspace":
		return "new_workspace"
	case "workspace.switch", "workbench.switch_workspace":
		return "switch_workspace"
	case "workspace.rename", "workbench.rename_workspace":
		return "rename_workspace"
	case "workspace.close", "workbench.close_workspace":
		return "close_workspace"
	case "workspace.1", "workbench.workspace_1":
		return "switch_workspace_1"
	case "workspace.2", "workbench.workspace_2":
		return "switch_workspace_2"
	case "workspace.3", "workbench.workspace_3":
		return "switch_workspace_3"
	case "workspace.4", "workbench.workspace_4":
		return "switch_workspace_4"
	case "workspace.5", "workbench.workspace_5":
		return "switch_workspace_5"
	case "workspace.6", "workbench.workspace_6":
		return "switch_workspace_6"
	case "workspace.7", "workbench.workspace_7":
		return "switch_workspace_7"
	case "workspace.8", "workbench.workspace_8":
		return "switch_workspace_8"
	case "workspace.9", "workbench.workspace_9":
		return "switch_workspace_9"
	case "agent.switcher", "agent.jump", "workbench.agent_switcher":
		return "agent_switcher"
	case "agent.jump_permission", "agent.jumppermission", "permission.jump", "workbench.jump_permission":
		return "jump_permission"
	case "agent.toggle_thinking", "agent.togglethinking":
		return "toggle_thinking"
	case "ops.tasks", "app.tasks", "workbench.tasks", "workbench.dashboard", "app.dashboard":
		return "open_tasks"
	case "ops.scripts", "app.scripts", "workbench.scripts":
		return "open_scripts"
	case "ops.diagnostics", "app.diagnostics", "workbench.diagnostics":
		return "open_diagnostics"
	case "ops.restore", "app.restore", "workbench.restore":
		return "open_restore"
	case "ops.worktrees", "git.worktrees", "workbench.worktrees":
		return "open_worktrees"
	case "ops.todos", "app.todos", "workbench.todos":
		return "open_todos"
	case "ops.notifications", "app.notifications", "workbench.notifications":
		return "open_toasts"
	case "workbench.jump_back", "workbench.jumpback", "app.jump_back", "nav.return":
		return "jump_back"
	case "git.branches", "git.history", "git.pr", "git.issues", "git.commit", "git.fetch", "git.pull", "git.push", "git.stash", "git.pr_create", "git.issue_create":
		return s
	default:
		return s
	}
}

func isKnownKeyAction(action string) bool {
	if action == "" {
		return false
	}
	if strings.HasPrefix(action, "switch_tab_") || strings.HasPrefix(action, "switch_workspace_") {
		return len(action) > 0 && action[len(action)-1] >= '1' && action[len(action)-1] <= '9'
	}
	if strings.HasPrefix(action, "agent_cfg:") || strings.HasPrefix(action, "script:") {
		return true
	}
	switch action {
	case "literal_prefix", "literal_ctrl_b", "cancel_prefix",
		"split_right_terminal", "split_right_agent", "split_down_terminal", "split_down_agent",
		"focus_left", "focus_down", "focus_up", "focus_right",
		"resize_left", "resize_down", "resize_up", "resize_right",
		"toggle_zoom", "close_pane", "hide_pane", "restore_hidden", "rename_pane", "jump_pane",
		"break_pane", "join_pane",
		"swap_prev", "swap_next", "cycle_preset", "balance_layout",
		"preset_main_left", "preset_even_h", "preset_even_v", "preset_grid",
		"focus_next_pane", "focus_last_pane",
		"new_tab", "next_tab", "prev_tab", "rename_tab", "close_tab",
		"switch_workspace", "new_workspace", "new_worktree", "rename_workspace", "close_workspace",
		"toggle_sidebar", "focus_sidebar",
		"pane_agent", "pane_terminal", "pane_files", "pane_diff", "pane_inbox", "pane_group", "pane_config",
		"new_term_tab", "prev_term_tab", "next_term_tab", "close_term_tab", "restart_term_tab",
		"toggle_popup", "run_popup_cmd", "copy_mode", "pane_search", "quick_hints",
		"open_palette", "show_help", "cycle_theme", "open_theme_picker", "toggle_theme_transparent",
		"theme_dark", "theme_light", "theme_hc", "theme_auto",
		"detach", "quit_modal", "toggle_term_lock", "jump_permission", "quick_open",
		"agent_switcher", "toggle_sync_input", "toggle_thinking",
		"open_tasks", "open_scripts", "open_diagnostics", "open_restore", "open_worktrees", "open_todos", "open_toasts",
		"open_hooks", "reload_config", "inbox_send", "new_group",
		"toggle_zen", "switch_project", "project_prev", "project_next", "jump_back",
		"toggle_mouse_capture", "toggle_sidebar_show_panes", "cycle_review_view_mode", "cycle_activity_icons",
		"refresh_snapshot",
		"git.branches", "git.history", "git.pr", "git.issues", "git.commit", "git.fetch", "git.pull", "git.push", "git.stash", "git.pr_create", "git.issue_create":
		return true
	}
	return false
}

func (km *keybindingMap) bindSteps(steps []string, action string) {
	if len(steps) == 0 {
		return
	}
	cur := km.root
	for _, step := range steps {
		// Any intermediate node on a multi-step binding is a prefix, not a leaf action.
		cur.action = ""
		if cur.children == nil {
			cur.children = make(map[string]*chordNode)
		}
		next, ok := cur.children[step]
		if !ok {
			next = &chordNode{children: make(map[string]*chordNode)}
			cur.children[step] = next
		}
		cur = next
	}
	// Binding a leaf overrides any sub-chord children previously attached here.
	cur.children = nil
	cur.action = action
}

func (km *keybindingMap) unbindSteps(steps []string) {
	if len(steps) == 0 {
		return
	}
	path := make([]*chordNode, 0, len(steps)+1)
	cur := km.root
	path = append(path, cur)
	for _, step := range steps {
		if cur == nil || cur.children == nil {
			return
		}
		cur = cur.children[step]
		if cur == nil {
			return
		}
		path = append(path, cur)
	}
	cur.action = ""
	// Prune empty leaf nodes upward so unbound chords do not leave zombie prefixes.
	for i := len(steps) - 1; i >= 0; i-- {
		node := path[i+1]
		if node.action == "" && len(node.children) == 0 {
			delete(path[i].children, steps[i])
		} else {
			break
		}
	}
}

func isPreferredShortcut(cand, existing string) bool {
	if len(cand) != len(existing) {
		return len(cand) < len(existing)
	}
	isAlphaNum := func(s string) bool {
		if len(s) == 0 {
			return false
		}
		b := s[len(s)-1]
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
	}
	ca, ea := isAlphaNum(cand), isAlphaNum(existing)
	if ca != ea {
		return ca
	}
	return cand < existing
}

func (km *keybindingMap) rebuildIndex() {
	clear(km.byAction)
	var walk func(n *chordNode, path []string)
	walk = func(n *chordNode, path []string) {
		if n == nil {
			return
		}
		if n.action != "" {
			disp := formatChordDisplay(path)
			if existing, ok := km.byAction[n.action]; !ok || isPreferredShortcut(disp, existing) {
				km.byAction[n.action] = disp
			}
		}
		for k, child := range n.children {
			walk(child, append(path, k))
		}
	}
	walk(km.root, nil)
	if lc := km.byAction["toggle_term_lock"]; lc != "" {
		km.lockChord = lc
	} else {
		km.lockChord = "^B G"
	}
}

func (km *keybindingMap) shortcutFor(action, fallback string) string {
	if km != nil {
		if s := km.byAction[action]; s != "" {
			return s
		}
	}
	return fallback
}

func formatChordDisplay(steps []string) string {
	out := make([]string, 0, len(steps))
	for _, s := range steps {
		out = append(out, formatKeyDisplay(s))
	}
	return strings.Join(out, " ")
}

func formatKeyDisplay(tok string) string {
	if strings.HasPrefix(tok, "ctrl+") && len(tok) == 6 {
		return "^" + strings.ToUpper(tok[5:])
	}
	if strings.HasPrefix(tok, "shift+") && len(tok) == 7 {
		return strings.ToUpper(tok[6:])
	}
	if strings.HasPrefix(tok, "alt+") {
		return "Alt+" + strings.ToUpper(tok[4:])
	}
	switch tok {
	case "ctrl+space":
		return "^Space"
	case "space":
		return "Space"
	case "escape":
		return "Esc"
	default:
		return tok
	}
}

func normalizeEventKeyForChord(ev *tcell.EventKey) string {
	if ev == nil {
		return ""
	}
	alt := ev.Modifiers()&tcell.ModAlt != 0
	if ev.Key() == tcell.KeyCtrlB && !alt {
		return "ctrl+b"
	}
	if !alt {
		switch ev.Key() {
		case tcell.KeyNUL:
			return "ctrl+space"
		case tcell.KeyFS:
			return "ctrl+\\"
		case tcell.KeyGS:
			return "ctrl+]"
		case tcell.KeyRS:
			return "ctrl+^"
		case tcell.KeyUS:
			return "ctrl+_"
		}
	}
	if ev.Key() == tcell.KeyRune && ev.Str() == " " && ev.Modifiers()&tcell.ModCtrl != 0 {
		return "ctrl+space"
	}
	name := kit.NormalizeKey(ev)
	if name == "ctrl+@" {
		return "ctrl+space"
	}
	return normalizeKeyToken(name)
}

type chordMatchKind uint8

const (
	chordNone chordMatchKind = iota
	chordPending
	chordMatched
)

// step advances the chord trie by ev. Returns:
// - chordPending when ev is a valid prefix of a longer binding (armed)
// - chordMatched with action when a full binding completed
// - chordNone when no binding matches (clearing any partial trail).
func (km *keybindingMap) step(ev *tcell.EventKey) (chordMatchKind, string, bool) {
	if km == nil || km.root == nil || ev == nil {
		return chordNone, "", false
	}
	tok := normalizeEventKeyForChord(ev)
	if tok == "" {
		wasPending := len(km.activeTrail) > 0
		km.activeTrail = nil
		return chordNone, "", wasPending
	}
	wasPending := len(km.activeTrail) > 0
	if wasPending && tok == "escape" {
		km.activeTrail = nil
		return chordMatched, "cancel_prefix", true
	}

	cur := km.root
	for _, prev := range km.activeTrail {
		if cur.children == nil {
			km.activeTrail = nil
			return chordNone, "", true
		}
		cur = cur.children[prev]
		if cur == nil {
			km.activeTrail = nil
			return chordNone, "", true
		}
	}
	next := cur.children[tok]
	if next == nil {
		km.activeTrail = nil
		return chordNone, "", wasPending
	}
	if next.action != "" && len(next.children) == 0 {
		km.activeTrail = nil
		return chordMatched, next.action, wasPending
	}
	if len(next.children) > 0 {
		km.activeTrail = append(km.activeTrail, tok)
		return chordPending, "", wasPending
	}
	km.activeTrail = nil
	return chordNone, "", wasPending
}

func (km *keybindingMap) reset() {
	if km != nil {
		km.activeTrail = nil
	}
}

func (km *keybindingMap) pendingLabel() string {
	if km == nil || len(km.activeTrail) == 0 {
		return ""
	}
	return fmt.Sprintf("%s PREFIX", formatChordDisplay(km.activeTrail))
}
