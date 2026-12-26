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
	activeTrail []string // buffered partial chord keys while waiting for next step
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
			}
		} else if vLow == "prefix" || vLow == "app.prefix" {
			if p := normalizeKeyToken(rawKey); p != "" {
				customPrefix = p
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
				continue
			}
			if action == "" || action == "unbind" || action == "none" {
				km.unbindSteps(steps)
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
	lower := strings.ToLower(t)
	switch lower {
	case "esc":
		return "escape"
	case "return", "cr":
		return "enter"
	case "spc":
		return "space"
	case "gt":
		return ">"
	case "lt":
		return "<"
	case "ctrl+@", "ctrl+spc":
		return "ctrl+space"
	}
	// Normalize legacy modifier aliases like c-b, m-1, s-v.
	if strings.HasPrefix(lower, "c-") && len(lower) > 2 {
		return "ctrl+" + normalizeKeyToken(lower[2:])
	}
	if strings.HasPrefix(lower, "m-") && len(lower) > 2 {
		return "alt+" + normalizeKeyToken(lower[2:])
	}
	if strings.HasPrefix(lower, "s-") && len(lower) > 2 {
		return "shift+" + strings.ToLower(strings.TrimSpace(lower[2:]))
	}
	return lower
}

func canonicalKeyAction(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "_")
	// Accept common legacy dot-notation command IDs from cfg.Keybindings.
	switch s {
	case "pane.split_right", "split.right":
		return "split_right_terminal"
	case "pane.split_down", "split.down":
		return "split_down_terminal"
	case "pane.zoom":
		return "toggle_zoom"
	case "pane.close":
		return "close_pane"
	case "pane.hide":
		return "hide_pane"
	case "pane.restore_hidden":
		return "restore_hidden"
	case "pane.rename":
		return "rename_pane"
	case "pane.jump":
		return "jump_pane"
	case "pane.toggle_agent", "pane.agent":
		return "pane_agent"
	case "pane.toggle_term", "pane.terminal":
		return "pane_terminal"
	case "pane.toggle_files", "pane.files":
		return "pane_files"
	case "pane.toggle_diff", "pane.diff":
		return "pane_diff"
	case "sidebar.toggle":
		return "toggle_sidebar"
	case "palette.open", "command_palette":
		return "open_palette"
	case "file.quick_open", "quick_open_file":
		return "quick_open"
	case "term.lock", "terminal.lock":
		return "toggle_term_lock"
	case "popup.toggle":
		return "toggle_popup"
	case "popup.run":
		return "run_popup_cmd"
	case "tab.new":
		return "new_tab"
	case "tab.next":
		return "next_tab"
	case "tab.prev":
		return "prev_tab"
	case "tab.rename":
		return "rename_tab"
	case "tab.close":
		return "close_tab"
	case "workspace.new":
		return "new_workspace"
	case "workspace.switch":
		return "switch_workspace"
	case "workspace.rename":
		return "rename_workspace"
	case "workspace.close":
		return "close_workspace"
	case "agent.switcher", "agent.jump":
		return "agent_switcher"
	case "permission.jump":
		return "jump_permission"
	case "app.detach":
		return "detach"
	case "app.quit":
		return "quit_modal"
	case "app.help":
		return "show_help"
	case "pane.inbox", "inbox.open":
		return "pane_inbox"
	case "pane.group", "group.open":
		return "pane_group"
	case "pane.config", "app.settings":
		return "pane_config"
	case "ops.tasks", "app.tasks":
		return "open_tasks"
	case "ops.scripts", "app.scripts":
		return "open_scripts"
	case "ops.diagnostics", "app.diagnostics":
		return "open_diagnostics"
	case "ops.restore", "app.restore":
		return "open_restore"
	case "app.zen", "view.zen":
		return "toggle_zen"
	case "app.projects", "project.switch":
		return "switch_project"
	case "ops.worktrees", "git.worktrees":
		return "open_worktrees"
	case "ops.todos", "app.todos":
		return "open_todos"
	case "ops.notifications", "app.notifications":
		return "open_toasts"
	case "app.theme":
		return "cycle_theme"
	case "app.switch_theme":
		return "open_theme_picker"
	case "workbench.open_inbox", "app.inbox":
		return "pane_inbox"
	case "workbench.jump_back", "app.jump_back", "nav.return":
		return "jump_back"
	case "git.branches", "git.history", "git.pr", "git.issues", "git.commit", "git.fetch", "git.pull", "git.push", "git.stash", "git.pr_create", "git.issue_create":
		return s
	default:
		return s
	}
}

func (km *keybindingMap) bindSteps(steps []string, action string) {
	if len(steps) == 0 {
		return
	}
	cur := km.root
	for _, step := range steps {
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
