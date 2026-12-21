package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

func (a *App) drawGroupComposer(l groupLayout, v *groupPaneView, g group.Group, members []group.Member, focused bool) {
	r := l.input
	base := a.styles.Surface
	if focused {
		base = a.styles.Raised
	}
	a.fill(r, base)
	first := min(l.cursorRow, max(0, len(l.lines)-r.H))
	for i := 0; i < r.H; i++ {
		mark := ">"
		if first+i > 0 {
			mark = a.glyphs().v
		}
		a.put(r.X+1, r.Y+i, 1, mark, base.Foreground(a.palette.Accent).Bold(focused))
		a.put(r.X+3, r.Y+i, r.W-4, l.lines[first+i], base.Foreground(a.palette.FG))
	}
	if len(v.input) == 0 {
		hint := "Message @member or @all"
		if len(members) == 0 {
			hint = "Write a note"
		}
		a.put(r.X+3, r.Y, r.W-4, a.fit(hint, r.W-4), base.Foreground(a.palette.Muted))
	}
	a.registerClick(r, func() {
		v.railFilterFocus = false
		a.focus = FocusGroupInput
		a.syncTerminalFocus()
	})
	text, style := a.groupPreview(v, g, members, l.footer.W-2)
	a.put(l.footer.X+1, l.footer.Y, l.footer.W-2, a.fit(text, l.footer.W-2), style)
	if focused && a.modal == nil && a.formModal == nil && a.screen != nil {
		a.screen.ShowCursor(r.X+3+l.cursorCol, r.Y+l.cursorRow-first)
		if v.acMode != "" && len(v.acItems) > 0 {
			a.drawGroupAutocomplete(l.log, v)
		}
	}
}

func (a *App) groupPreview(v *groupPaneView, g group.Group, members []group.Member, w int) (string, tcell.Style) {
	draft := strings.TrimSpace(string(v.input))
	if a.focus == FocusGroupLog {
		return "i Write   m Members   a Add   p Policy   s Switch   G Latest", a.styles.Muted
	}
	if v.acMode != "" && len(v.acItems) > 0 && (strings.HasPrefix(draft, "/") || draft == "@") {
		return "Tab complete   Esc dismiss", a.styles.Muted
	}
	discuss := strings.HasPrefix(strings.ToLower(draft), "/discuss ")
	if draft == "" || (strings.HasPrefix(draft, "/") && !discuss) {
		if w < 58 {
			return "@ Mention   / Commands", a.styles.Muted
		}
		return "@ Mention   / Commands   Tab Browse   Shift+Enter New line", a.styles.Muted
	}
	parsed := group.ParseMentions(draft, members, group.SenderHuman)
	targets := parsed.Targets
	if len(targets) == 0 && !g.Policy.RequireMention && !discuss {
		targets = members
	}
	if discuss {
		if len(parsed.UnknownMentions) > 0 || len(targets) < 2 {
			return "Mention at least two known members or @all", a.styles.Warning
		}
		names := make([]string, len(targets))
		for i, t := range targets {
			names[i] = "@" + t.Alias
		}
		return "Discuss  " + strings.Join(names, " "+a.arrowRight()+" "), a.styles.Accent
	}
	label, style := "Note only", a.styles.Muted
	if len(targets) > 0 {
		names := make([]string, 0, len(targets))
		for _, m := range targets {
			names = append(names, "@"+m.Alias)
		}
		label, style = "Send to "+strings.Join(names, ", "), a.styles.Accent
		if len(names) > 1 && (displayWidth(label) > w || (len(parsed.UnknownMentions) > 0 && displayWidth(label) > w/2)) {
			label = fmt.Sprintf("Send to %d agents", len(names))
		}
	}
	if len(parsed.UnknownMentions) > 0 {
		unknown := "Unknown @" + strings.Join(parsed.UnknownMentions, ", @")
		if len(label)+len(unknown)+3 > w {
			label = a.fit(label, w/2)
		}
		return label + a.dotSep() + unknown, a.styles.Warning
	}
	if len(targets) == 0 && w >= 31 {
		label += a.dotSep() + "No agents notified"
	}
	return label, style
}

// Keep suggestions inside the log even when the pane is below a split or
// the input has expanded. A one-row log still shows the selected completion.
func (a *App) drawGroupAutocomplete(log core.Rect, v *groupPaneView) {
	framed := log.H >= 4
	n := min(10, len(v.acItems), log.H)
	h := n
	if framed {
		n = min(n, log.H-2)
		h = n + 2
	}
	r := core.Rect{X: log.X, Y: log.Y + log.H - h, W: min(log.W-1, 64), H: h}
	v.acRect = r
	a.fill(r, a.styles.Base)
	a.registerClick(r, func() {})
	if framed {
		r = a.drawPaneFrame(r, "Complete ("+v.acMode+")", fmt.Sprintf("%d/%d", v.acIdx+1, len(v.acItems)), a.styles.Muted, true, 0)
	}
	start := max(0, v.acIdx-n+1)
	for i := 0; i < n; i++ {
		idx := start + i
		item := v.acItems[idx]
		row := core.Rect{X: r.X, Y: r.Y + i, W: r.W, H: 1}
		st, detail := a.styles.Base, a.styles.Muted
		if idx == v.acIdx {
			st = a.styles.Selection.Bold(true)
			detail = a.styles.Selection
			a.fill(row, st)
		}
		w := a.put(row.X, row.Y, row.W, a.fit(item.label, row.W), st)
		if room := row.W - w - 2; room > 3 {
			a.put(row.X+w+2, row.Y, room, a.fit(item.detail, room), detail)
		}
		a.registerClick(row, func() { v.acIdx = idx; a.acceptGroupAutocomplete(v) })
	}
}
