package tui

import (
	"fmt"
	"sort"
	"strings"
)

type keyScope uint8

const (
	scopeGlobal      keyScope = iota // works in all panes unless Terminal Locked
	scopeNonTerminal                 // works outside FocusTerminal (e.g. default F1)
	scopeAlways                      // recognized even inside Terminal Locked mode
)

type keyBindingEntry struct {
	action string
	scope  keyScope
}

type keyTrieNode struct {
	entry    *keyBindingEntry
	children map[string]*keyTrieNode
}

type keyRouter struct {
	root        *keyTrieNode
	lockedRoot  *keyTrieNode
	warnings    []string
	invalidKeys []string
}

type defaultKeySpec struct {
	chord  string
	action string
	scope  keyScope
}

var knownKeyActions = map[string]bool{
	"workbench.quit":             true,
	"workbench.command_palette":  true,
	"workbench.quick_open":       true,
	"workbench.toggle_sidebar":   true,
	"workbench.toggle_lock":      true,
	"workbench.send_prefix":      true,
	"workbench.new_workspace":    true,
	"workbench.new_tab":          true,
	"workbench.prev_tab":         true,
	"workbench.next_tab":         true,
	"workbench.close_tab":        true,
	"workbench.rename_tab":       true,
	"workbench.rename_workspace": true,
	"project.switch":             true,
	"project.prev":               true,
	"project.next":               true,
	"workbench.jump_permission":  true,
	"workbench.jump_back":        true,
	"workbench.open_inbox":       true,
	"workbench.open_group":       true,
	"workbench.workspace_1":      true,
	"workbench.workspace_2":      true,
	"workbench.workspace_3":      true,
	"workbench.workspace_4":      true,
	"workbench.workspace_5":      true,
	"workbench.workspace_6":      true,
	"workbench.workspace_7":      true,
	"workbench.workspace_8":      true,
	"workbench.workspace_9":      true,
	"pane.focus_agent":           true,
	"pane.toggle_terminal":       true,
	"pane.toggle_diff":           true,
	"pane.toggle_files":          true,
	"pane.close":                 true,
	"pane.zoom":                  true,
	"pane.split_right":           true,
	"pane.split_down":            true,
	"pane.nav_left":              true,
	"pane.nav_right":             true,
	"pane.nav_up":                true,
	"pane.nav_down":              true,
	"pane.resize_left":           true,
	"pane.resize_right":          true,
	"pane.resize_up":             true,
	"pane.resize_down":           true,
	"pane.hide":                  true,
	"pane.toggle_floating":       true,
	"pane.toggle_sync_input":     true,
	"pane.layout_presets":        true,
	"pane.balance_layout":        true,
	"pane.swap_prev":             true,
	"pane.swap_next":             true,
	"pane.break":                 true,
	"terminal.copy_mode":         true,
	"terminal.copy_search":       true,
	"terminal.quick_hints":       true,
	"app.prefix":                 true,
	"app.settings":               true,
	"app.hooks":                  true,
	"app.reload_config":          true,
	"app.switch_theme":           true,
	"agent.toggle_thinking":      true,
	"git.branches":               true,
	"git.pr":                     true,
	"git.issues":                 true,
	"git.history":                true,
	"git.commit":                 true,
	"git.fetch":                  true,
	"git.pull":                   true,
	"git.push":                   true,
	"git.stash":                  true,
	"git.pr_create":              true,
	"git.issue_create":           true,
}

// canonicalKeyAction normalizes both PR #18 camelCase command IDs ("pane.terminal",
// "app.quickOpen") and Ghostty/workbench snake_case action IDs ("pane.toggle_terminal",
// "workbench.quick_open") to one canonical action name.
func canonicalKeyAction(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch low {
	case "app.quit":
		return "workbench.quit"
	case "app.commands":
		return "workbench.command_palette"
	case "app.quickopen":
		return "workbench.quick_open"
	case "app.reloadconfig":
		return "app.reload_config"
	case "app.switchtheme":
		return "app.switch_theme"
	case "view.togglesidebar":
		return "workbench.toggle_sidebar"
	case "view.togglezoom":
		return "pane.zoom"
	case "pane.agent":
		return "pane.focus_agent"
	case "pane.terminal":
		return "pane.toggle_terminal"
	case "pane.diff":
		return "pane.toggle_diff"
	case "pane.files":
		return "pane.toggle_files"
	case "pane.inbox":
		return "workbench.open_inbox"
	case "pane.group":
		return "workbench.open_group"
	case "pane.splitright":
		return "pane.split_right"
	case "pane.splitdown":
		return "pane.split_down"
	case "pane.focusleft":
		return "pane.nav_left"
	case "pane.focusright":
		return "pane.nav_right"
	case "pane.focusup":
		return "pane.nav_up"
	case "pane.focusdown":
		return "pane.nav_down"
	case "pane.resizeleft":
		return "pane.resize_left"
	case "pane.resizeright":
		return "pane.resize_right"
	case "pane.resizeup":
		return "pane.resize_up"
	case "pane.resizedown":
		return "pane.resize_down"
	case "tab.new":
		return "workbench.new_tab"
	case "tab.prev":
		return "workbench.prev_tab"
	case "tab.next":
		return "workbench.next_tab"
	case "tab.close":
		return "workbench.close_tab"
	case "workspace.new":
		return "workbench.new_workspace"
	case "workspace.1", "workspace.2", "workspace.3", "workspace.4", "workspace.5",
		"workspace.6", "workspace.7", "workspace.8", "workspace.9":
		return "workbench.workspace_" + low[len(low)-1:]
	case "agent.jumppermission":
		return "workbench.jump_permission"
	case "agent.togglethinking":
		return "agent.toggle_thinking"
	default:
		return low
	}
}

func defaultKeySpecs() []defaultKeySpec {
	specs := []defaultKeySpec{
		// Tier 2b: direct workbench shortcuts
		{"ctrl+q", "workbench.quit", scopeGlobal},
		{"alt+q", "workbench.quit", scopeGlobal},
		{"alt+space", "pane.toggle_floating", scopeGlobal},
		{"ctrl+k", "workbench.command_palette", scopeGlobal},
		{"f1", "workbench.command_palette", scopeNonTerminal},
		{"ctrl+p", "workbench.quick_open", scopeGlobal},
		{"ctrl+b", "workbench.toggle_sidebar", scopeGlobal},
		{"alt+a", "pane.focus_agent", scopeGlobal},
		{"alt+t", "pane.toggle_terminal", scopeGlobal},
		{"alt+d", "pane.toggle_diff", scopeGlobal},
		{"alt+f", "pane.toggle_files", scopeGlobal},
		{"alt+n", "workbench.new_workspace", scopeGlobal},
		{"alt+shift+n", "workbench.new_tab", scopeGlobal},
		{"alt+,", "workbench.prev_tab", scopeGlobal},
		{"alt+.", "workbench.next_tab", scopeGlobal},
		{"alt+shift+w", "workbench.close_tab", scopeGlobal},
		{"alt+w", "pane.close", scopeGlobal},
		{"alt+z", "pane.zoom", scopeGlobal},
		{"alt+p", "workbench.jump_permission", scopeGlobal},
		{"alt+i", "workbench.open_inbox", scopeGlobal},
		{"alt+g", "workbench.open_group", scopeGlobal},
		{"alt+v", "pane.split_right", scopeGlobal},
		{"alt+s", "pane.split_down", scopeGlobal},
		{"alt+h", "pane.nav_left", scopeGlobal},
		{"alt+left", "pane.nav_left", scopeGlobal},
		{"alt+l", "pane.nav_right", scopeGlobal},
		{"alt+right", "pane.nav_right", scopeGlobal},
		{"alt+k", "pane.nav_up", scopeGlobal},
		{"alt+up", "pane.nav_up", scopeGlobal},
		{"alt+j", "pane.nav_down", scopeGlobal},
		{"alt+down", "pane.nav_down", scopeGlobal},
		{"alt+shift+h", "pane.resize_left", scopeGlobal},
		{"alt+shift+left", "pane.resize_left", scopeGlobal},
		{"alt+shift+l", "pane.resize_right", scopeGlobal},
		{"alt+shift+right", "pane.resize_right", scopeGlobal},
		{"alt+shift+k", "pane.resize_up", scopeGlobal},
		{"alt+shift+up", "pane.resize_up", scopeGlobal},
		{"alt+shift+j", "pane.resize_down", scopeGlobal},
		{"alt+shift+down", "pane.resize_down", scopeGlobal},

		// Tier 2a: tmux/Zellij-style Ctrl+Space prefix chords
		{"ctrl+space>m", "project.switch", scopeGlobal},
		{"ctrl+space>e", "project.prev", scopeGlobal},
		{"ctrl+space>y", "project.next", scopeGlobal},
		{"ctrl+space>g", "workbench.toggle_lock", scopeAlways},
		{"ctrl+space>ctrl+space", "workbench.send_prefix", scopeAlways},
		{"ctrl+space>a", "pane.focus_agent", scopeGlobal},
		{"ctrl+space>t", "pane.toggle_terminal", scopeGlobal},
		{"ctrl+space>d", "pane.toggle_diff", scopeGlobal},
		{"ctrl+space>f", "pane.toggle_files", scopeGlobal},
		{"ctrl+space>c", "workbench.new_workspace", scopeGlobal},
		{"ctrl+space>n", "workbench.new_workspace", scopeGlobal},
		{"ctrl+space>x", "pane.close", scopeGlobal},
		{"ctrl+space>w", "pane.close", scopeGlobal},
		{"ctrl+space>z", "pane.zoom", scopeGlobal},
		{"ctrl+space>+", "workbench.new_tab", scopeGlobal},
		{"ctrl+space>,", "workbench.prev_tab", scopeGlobal},
		{"ctrl+space>.", "workbench.next_tab", scopeGlobal},
		{"ctrl+space>&", "workbench.close_tab", scopeGlobal},
		{"ctrl+space>r", "workbench.rename_tab", scopeGlobal},
		{"ctrl+space>$", "workbench.rename_workspace", scopeGlobal},
		{"f2", "workbench.rename_tab", scopeNonTerminal},
		{"ctrl+space>p", "workbench.jump_permission", scopeGlobal},
		{"ctrl+space>backspace", "workbench.jump_back", scopeGlobal},
		{"ctrl+space>ctrl+h", "workbench.jump_back", scopeGlobal}, // BS (0x08)
		{"ctrl+space>i", "workbench.open_inbox", scopeGlobal},
		{"ctrl+space>shift+g", "workbench.open_group", scopeGlobal},
		{"ctrl+space>:", "workbench.command_palette", scopeGlobal},
		{"ctrl+space>space", "workbench.command_palette", scopeGlobal},
		{"ctrl+space>o", "workbench.quick_open", scopeGlobal},
		{"ctrl+space>b", "workbench.toggle_sidebar", scopeGlobal},
		{"ctrl+space>v", "pane.split_right", scopeGlobal},
		{"ctrl+space>\\", "pane.split_right", scopeGlobal},
		{"ctrl+space>%", "pane.split_right", scopeGlobal},
		{"ctrl+space>s", "pane.split_down", scopeGlobal},
		{"ctrl+space>-", "pane.split_down", scopeGlobal},
		{"ctrl+space>\"", "pane.split_down", scopeGlobal},
		{"ctrl+space>h", "pane.nav_left", scopeGlobal},
		{"ctrl+space>left", "pane.nav_left", scopeGlobal},
		{"ctrl+space>j", "pane.nav_down", scopeGlobal},
		{"ctrl+space>down", "pane.nav_down", scopeGlobal},
		{"ctrl+space>k", "pane.nav_up", scopeGlobal},
		{"ctrl+space>up", "pane.nav_up", scopeGlobal},
		{"ctrl+space>l", "pane.nav_right", scopeGlobal},
		{"ctrl+space>right", "pane.nav_right", scopeGlobal},
		{"ctrl+space>q", "workbench.quit", scopeGlobal},
		{"ctrl+space>shift+p", "pane.toggle_floating", scopeGlobal},
		{"ctrl+space>shift+s", "pane.toggle_sync_input", scopeGlobal},
		{"ctrl+space>shift+m", "pane.layout_presets", scopeGlobal},
		{"ctrl+space>=", "pane.balance_layout", scopeGlobal},
		{"ctrl+space>{", "pane.swap_prev", scopeGlobal},
		{"ctrl+space>}", "pane.swap_next", scopeGlobal},
		{"ctrl+space>!", "pane.break", scopeGlobal},
		{"ctrl+space>[", "terminal.copy_mode", scopeGlobal},
		{"ctrl+space>/", "terminal.copy_search", scopeGlobal},
		{"ctrl+space>u", "terminal.quick_hints", scopeGlobal},
	}
	for i := 1; i <= 9; i++ {
		digit := fmt.Sprintf("%d", i)
		act := fmt.Sprintf("workbench.workspace_%d", i)
		specs = append(specs,
			defaultKeySpec{"alt+" + digit, act, scopeGlobal},
			defaultKeySpec{"ctrl+space>" + digit, act, scopeGlobal},
		)
	}
	return specs
}

// parseKeyChord parses Ghostty-style chord syntax like "ctrl+space>v" or "alt+shift+n"
// into canonical normalized key steps matching normalizeKey output.
func parseKeyChord(spec string) ([]string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("empty keybinding spec")
	}
	rawSteps := strings.Split(spec, ">")
	steps := make([]string, 0, len(rawSteps))
	for _, raw := range rawSteps {
		step, err := canonicalizeKeyStep(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid key %q in %q: %w", raw, spec, err)
		}
		steps = append(steps, step)
	}
	return steps, nil
}

func canonicalizeKeyStep(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("empty key step")
	}
	if s == "+" {
		return "+", nil
	}
	// Handle trailing "+" as the literal '+' key (e.g., "ctrl++", "alt++").
	var tokens []string
	if strings.HasSuffix(s, "++") {
		head := strings.TrimSuffix(s, "+")
		tokens = strings.Split(head, "+")
		tokens[len(tokens)-1] = "+"
	} else {
		tokens = strings.Split(s, "+")
	}
	var ctrl, alt, shift bool
	key := ""
	for i, tok := range tokens {
		low := strings.ToLower(strings.TrimSpace(tok))
		if i < len(tokens)-1 {
			switch low {
			case "ctrl", "control", "c":
				ctrl = true
			case "alt", "opt", "option", "meta", "m":
				alt = true
			case "shift", "s":
				shift = true
			default:
				return "", fmt.Errorf("unknown modifier %q", tok)
			}
			continue
		}
		key = canonicalizeKeyName(low)
	}
	switch key {
	case "", "ctrl", "control", "alt", "opt", "option", "meta", "shift":
		return "", fmt.Errorf("missing key name")
	}
	var b strings.Builder
	if ctrl {
		b.WriteString("ctrl+")
	}
	if alt {
		b.WriteString("alt+")
	}
	if shift {
		b.WriteString("shift+")
	}
	b.WriteString(key)
	return b.String(), nil
}

func canonicalizeKeyName(name string) string {
	switch name {
	case "esc":
		return "escape"
	case "ret", "return", "cr":
		return "enter"
	case "spc", " ":
		return "space"
	case "pgup", "page_up":
		return "pageup"
	case "pgdn", "pgdown", "page_down":
		return "pagedown"
	case "del":
		return "delete"
	case "bs", "bksp":
		return "backspace"
	case "ins":
		return "insert"
	case "plus":
		return "+"
	case "minus":
		return "-"
	case "gt":
		return ">"
	case "lt":
		return "<"
	default:
		return name
	}
}

func newKeyTrieNode() *keyTrieNode {
	return &keyTrieNode{}
}

func (n *keyTrieNode) insert(steps []string, entry keyBindingEntry) {
	cur := n
	for _, st := range steps {
		// Adding a deeper chord supersedes any leaf binding at this prefix node.
		cur.entry = nil
		if cur.children == nil {
			cur.children = map[string]*keyTrieNode{}
		}
		next, ok := cur.children[st]
		if !ok {
			next = newKeyTrieNode()
			cur.children[st] = next
		}
		cur = next
	}
	cp := entry
	cur.entry = &cp
	// Binding a shorter key replaces any longer chord subtree rooted here so
	// single-key overrides (e.g. "ctrl+space": "workbench.toggle_lock") fire immediately.
	cur.children = nil
}

func (n *keyTrieNode) remove(steps []string) {
	if len(steps) == 0 || n == nil {
		return
	}
	var removeRec func(cur *keyTrieNode, idx int) bool
	removeRec = func(cur *keyTrieNode, idx int) bool {
		if idx == len(steps) {
			cur.entry = nil
			cur.children = nil
			return true
		}
		child, ok := cur.children[steps[idx]]
		if !ok {
			return false
		}
		if removeRec(child, idx+1) {
			delete(cur.children, steps[idx])
		}
		return cur.entry == nil && len(cur.children) == 0
	}
	removeRec(n, 0)
}

func (n *keyTrieNode) lookup(steps []string) *keyTrieNode {
	cur := n
	for _, st := range steps {
		if cur == nil || cur.children == nil {
			return nil
		}
		cur = cur.children[st]
	}
	return cur
}

func newKeyRouter(overrides map[string]string) *keyRouter {
	r := &keyRouter{
		root:       newKeyTrieNode(),
		lockedRoot: newKeyTrieNode(),
	}
	for _, d := range defaultKeySpecs() {
		steps, err := parseKeyChord(d.chord)
		if err != nil {
			continue
		}
		ent := keyBindingEntry{action: d.action, scope: d.scope}
		r.root.insert(steps, ent)
		if d.scope == scopeAlways {
			r.lockedRoot.insert(steps, ent)
		}
	}

	if len(overrides) == 0 {
		return r
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rawKey := range keys {
		rawAction := canonicalKeyAction(overrides[rawKey])
		steps, err := parseKeyChord(rawKey)
		if err != nil {
			r.warnings = append(r.warnings, err.Error())
			if trimmed := strings.TrimSpace(rawKey); trimmed != "" {
				r.invalidKeys = append(r.invalidKeys, trimmed)
			}
			continue
		}
		if rawAction == "" || rawAction == "unbind" || rawAction == "none" {
			r.root.remove(steps)
			r.lockedRoot.remove(steps)
			continue
		}
		if !knownKeyActions[rawAction] {
			r.warnings = append(r.warnings, fmt.Sprintf("unknown keybinding action %q for %q", rawAction, rawKey))
			continue
		}
		sc := scopeGlobal
		if rawAction == "workbench.toggle_lock" || rawAction == "workbench.send_prefix" {
			sc = scopeAlways
		}
		ent := keyBindingEntry{action: rawAction, scope: sc}
		r.root.insert(steps, ent)
		if sc == scopeAlways {
			r.lockedRoot.insert(steps, ent)
		} else {
			r.lockedRoot.remove(steps)
		}
	}
	sort.Strings(r.invalidKeys)
	return r
}
