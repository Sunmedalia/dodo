package app

import (
	"fmt"
	"strings"

	"dodo/internal/ui/kit"

	"github.com/gdamore/tcell/v3"
)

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
