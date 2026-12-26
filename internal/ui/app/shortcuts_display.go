package app

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) shortcut(action, fallback string) string {
	if m != nil && m.keys != nil {
		return m.keys.shortcutFor(action, fallback)
	}
	return fallback
}

func (m *WorkbenchModel) prefixDisplay() string {
	if m != nil && m.keys != nil && m.keys.prefixKey != "" {
		return formatKeyDisplay(m.keys.prefixKey)
	}
	return "^B"
}

func (m *WorkbenchModel) dynamicHelpModalTitle() string {
	return fmt.Sprintf("Keybindings (%s Prefix)", m.prefixDisplay())
}

func (m *WorkbenchModel) dynamicPrefixHints() []kit.KeyHint {
	pfx := m.prefixDisplay() + " "
	strip := func(action, fallback string) string {
		s := m.shortcut(action, fallback)
		if rest, ok := strings.CutPrefix(s, pfx); ok && rest != "" {
			return rest
		}
		return s
	}
	return []kit.KeyHint{
		{Key: strip("split_right_terminal", "v"), Label: "Split→"},
		{Key: strip("split_down_terminal", "s"), Label: "Split↓"},
		{Key: strip("new_tab", "c"), Label: "Tab"},
		{Key: strip("toggle_zoom", "z"), Label: "Zoom"},
		{Key: strip("toggle_term_lock", "G"), Label: "Lock"},
		{Key: strip("open_palette", ":"), Label: "Palette"},
		{Key: strip("show_help", "?"), Label: "Help"},
		{Key: "Esc", Label: "Cancel"},
	}
}

func (m *WorkbenchModel) dynamicKeybindingTable() []ShortcutEntry {
	p := m.prefixDisplay()
	sc := func(action, fallback string) string {
		return m.shortcut(action, fallback)
	}
	pair := func(a1, f1, a2, f2 string) string {
		s1, s2 := sc(a1, f1), sc(a2, f2)
		if rest, ok := strings.CutPrefix(s2, p+" "); ok && strings.HasPrefix(s1, p+" ") {
			return s1 + " / " + rest
		}
		return s1 + " / " + s2
	}
	splitRight := sc("split_right_terminal", p+" % / v")
	if splitRight == p+" v" || splitRight == p+" %" {
		splitRight = p + " % / v"
	}
	splitDown := sc("split_down_terminal", p+" \" / s")
	if splitDown == p+" s" || splitDown == p+" \"" {
		splitDown = p + " \" / s"
	}
	paletteKey := sc("open_palette", p+" : / ^K")
	if paletteKey == p+" :" || paletteKey == p+" ^K" {
		paletteKey = p + " : / ^K"
	}
	return []ShortcutEntry{
		{Group: "Splits & Panes", Key: splitRight, Label: "Split right (terminal)"},
		{Group: "Splits & Panes", Key: sc("split_right_agent", p+" V"), Label: "Split right (agent)"},
		{Group: "Splits & Panes", Key: splitDown, Label: "Split down (terminal)"},
		{Group: "Splits & Panes", Key: sc("split_down_agent", p+" S"), Label: "Split down (agent)"},
		{Group: "Splits & Panes", Key: pair("toggle_zoom", p+" z", "hide_pane", p+" I") + " / " + strings.TrimPrefix(sc("restore_hidden", p+" R"), p+" "), Label: "Zoom / Hide / Restore hidden pane"},
		{Group: "Splits & Panes", Key: pair("close_pane", p+" x", "rename_pane", p+" r"), Label: "Close / Rename active pane"},
		{Group: "Splits & Panes", Key: pair("swap_prev", p+" {", "swap_next", p+" }"), Label: "Swap pane prev / next"},
		{Group: "Splits & Panes", Key: pair("cycle_preset", p+" Space", "balance_layout", p+" ="), Label: "Cycle preset / Balance ratios"},
		{Group: "Navigation", Key: p + " h/j/k/l", Label: "Focus pane Left/Down/Up/Right"},
		{Group: "Navigation", Key: p + " Arrows", Label: "Focus pane in direction"},
		{Group: "Navigation", Key: p + " H/J/K/L", Label: "Resize split Left/Down/Up/Right"},
		{Group: "Navigation", Key: pair("focus_next_pane", p+" o", "focus_last_pane", p+" ;") + " / " + strings.TrimPrefix(sc("jump_pane", p+" N"), p+" "), Label: "Next / Last / Jump to pane"},
		{Group: "Navigation", Key: p + " a / t / f / g", Label: "Focus or split Agent/Term/Files/Diff"},
		{Group: "Navigation", Key: pair("pane_inbox", p+" i", "pane_group", p+" M") + " / " + strings.TrimPrefix(sc("pane_config", p+" C"), p+" "), Label: "Inbox / Group Chat / Settings"},
		{Group: "Navigation", Key: pair("agent_switcher", p+" A", "jump_permission", p+" P"), Label: "Agent switcher / Jump to approval"},
		{Group: "Navigation", Key: sc("jump_back", p+" -"), Label: "Return to previous pane after jump"},
		{Group: "Navigation", Key: pair("new_term_tab", p+" T", "prev_term_tab", p+" <") + " / " + strings.TrimPrefix(sc("next_term_tab", p+" >"), p+" "), Label: "New / Prev / Next terminal sub-tab"},
		{Group: "Tabs & Workspaces", Key: pair("new_tab", p+" c", "rename_tab", p+" ,") + " / " + strings.TrimPrefix(sc("close_tab", p+" &"), p+" "), Label: "New / Rename / Close active tab"},
		{Group: "Tabs & Workspaces", Key: pair("next_tab", p+" n", "prev_tab", p+" p") + " / 1..9", Label: "Next / Prev / Jump to tab 1..9"},
		{Group: "Tabs & Workspaces", Key: pair("switch_workspace", p+" w", "new_workspace", p+" W") + " / " + strings.TrimPrefix(sc("rename_workspace", p+" $"), p+" "), Label: "Switch / New / Rename workspace"},
		{Group: "Tabs & Workspaces", Key: "Alt+1..9", Label: "Switch workspace 1..9"},
		{Group: "Workbench & Modes", Key: sc("quick_open", "^P") + " / " + p + " F", Label: "Quick Open file (MRU)"},
		{Group: "Workbench & Modes", Key: pair("toggle_sidebar", p+" e", "focus_sidebar", p+" 0"), Label: "Toggle / Focus sidebar"},
		{Group: "Workbench & Modes", Key: pair("toggle_popup", p+" u", "run_popup_cmd", p+" U"), Label: "Floating popup / Run command"},
		{Group: "Workbench & Modes", Key: pair("toggle_term_lock", p+" G", "toggle_zen", p+" Z"), Label: "Terminal lock / Zen full-screen mode"},
		{Group: "Workbench & Modes", Key: pair("switch_project", p+" E", "open_todos", p+" Y"), Label: "Switch project / Workbench todos"},
		{Group: "Workbench & Modes", Key: pair("open_tasks", p+" O", "open_scripts", p+" B") + " / " + strings.TrimPrefix(sc("open_diagnostics", p+" D"), p+" "), Label: "Tasks / Scripts & Ports / Diagnostics"},
		{Group: "Workbench & Modes", Key: pair("copy_mode", p+" [", "pane_search", p+" /") + " / " + strings.TrimPrefix(sc("quick_hints", p+" y"), p+" "), Label: "Copy mode / Search / Quick hints"},
		{Group: "Workbench & Modes", Key: paletteKey, Label: "Command Palette"},
		{Group: "Workbench & Modes", Key: pair("show_help", p+" ?", "cycle_theme", p+" m"), Label: "Keybinding help / Cycle theme"},
		{Group: "Workbench & Modes", Key: p + " " + p + " / Esc", Label: "Literal " + p + " / Cancel prefix"},
		{Group: "Workbench & Modes", Key: pair("detach", p+" d", "quit_modal", p+" Q"), Label: "Detach / Quit & Shutdown modal"},
	}
}

func (m *WorkbenchModel) renderHelpModal(c *render.Canvas, hm *render.HitMap) {
	m.helpModal.Title = m.dynamicHelpModalTitle()
	entries := m.dynamicKeybindingTable()
	m.helpModal.Render(c, hm, m.theme, func(body *render.Canvas, _ *render.HitMap, rect layout.Rect) {
		th := m.theme
		bg := th.PopupBG()
		lblSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		body.Fill(rect, ' ', lblSt)

		twoCol := rect.W >= 68
		var rows [][]ShortcutEntry
		if twoCol {
			half := (len(entries) + 1) / 2
			for i := 0; i < half; i++ {
				row := []ShortcutEntry{entries[i]}
				if i+half < len(entries) {
					row = append(row, entries[i+half])
				}
				rows = append(rows, row)
			}
		} else {
			for _, e := range entries {
				rows = append(rows, []ShortcutEntry{e})
			}
		}

		maxScroll := max(0, len(rows)-rect.H)
		if m.helpScroll > maxScroll {
			m.helpScroll = maxScroll
		}

		colW := rect.W
		if twoCol {
			colW = (rect.W - 3) / 2
		}
		keySt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		sepSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg)

		for r := 0; r < rect.H && m.helpScroll+r < len(rows); r++ {
			y := rect.Y + r
			pair := rows[m.helpScroll+r]
			drawHelpCell(body, rect.X+1, y, colW-1, pair[0], keySt, lblSt)
			if twoCol {
				divX := rect.X + colW + 1
				body.SetCell(divX, y, '│', sepSt)
				if len(pair) > 1 {
					drawHelpCell(body, divX+2, y, rect.X+rect.W-(divX+2), pair[1], keySt, lblSt)
				}
			}
		}
	})
}

func drawHelpCell(c *render.Canvas, x, y, maxW int, e ShortcutEntry, keySt, lblSt tcell.Style) {
	if maxW <= 0 {
		return
	}
	keyColW := min(17, maxW/2)
	c.DrawTextEllipsis(x, y, keyColW, e.Key, keySt)
	rem := maxW - keyColW - 1
	if rem > 0 {
		c.DrawTextEllipsis(x+keyColW+1, y, rem, e.Label, lblSt)
	}
}
