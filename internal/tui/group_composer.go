package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

func (c *groupController) drawGroupComposer(l groupLayout, ws *core.Workspace, p *core.Pane, v *groupPaneView, g group.Group, members []group.Member, focused bool) {
	a := c.a
	r := l.input
	v.inputAreaRect = r
	v.composerRect = core.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H + l.footer.H}
	v.composerWidth = max(1, r.W-4)
	v.pasteTokenHitboxes = v.pasteTokenHitboxes[:0]
	v.acRect = core.Rect{}
	v.histSearchRect = core.Rect{}

	base := a.styles.Raised
	a.fill(r, base)
	// Transparent themes need a visible boundary in place of the tint.
	if r.H >= 3 && a.styles.Raised.GetBackground() == a.styles.Base.GetBackground() {
		a.put(r.X, r.Y, r.W, strings.Repeat(a.glyphs().h, r.W), a.styles.Border)
	}
	visible := v.visibleInputRows()
	inputY := r.Y + (r.H-visible)/2
	inputW := max(1, r.W-4)
	promptGlyph := "› "
	if a.ascii {
		promptGlyph = "> "
	}
	a.put(r.X+1, inputY, 2, promptGlyph, base.Foreground(a.palette.Accent).Bold(true))

	// Register composer focus click BEFORE per-token paste hitboxes so
	// clicking `[Pasted text #N ...]` wins reverse hitbox lookup.
	a.registerClick(core.Rect{X: r.X, Y: r.Y, W: max(1, r.W-1), H: r.H}, func() {
		v.railFilterFocus = false
		a.focus = FocusGroupInput
		a.termUI.syncTerminalFocus()
	})
	if len(v.input) == 0 {
		v.inputScroll = 0
		v.inputScrollManual = false
		hint := "Message @member or @all · / commands"
		if len(members) == 0 {
			hint = "Use /add to invite agents, or write a note"
		} else if v.roundRef != "" && v.round != nil {
			hint = fmt.Sprintf("Follow up in Round #%d (@member or @all) · / commands", v.round.Root)
		}
		a.put(r.X+3, inputY, inputW, a.fit(hint, inputW), base.Foreground(a.palette.Muted))
		if focused && a.modal == nil && a.formModal == nil && a.screen != nil && !v.histSearchActive {
			a.showComposerCursor(r.X+3, inputY)
		}
	} else {
		maxScroll := max(0, len(l.lines)-visible)
		if !v.inputScrollManual {
			v.inputScroll = max(l.cursorRow-visible+1, min(v.inputScroll, l.cursorRow))
		}
		v.inputScroll = max(0, min(maxScroll, v.inputScroll))
		for i, line := range l.lines[v.inputScroll:min(len(l.lines), v.inputScroll+visible)] {
			a.composerCtrl.drawComposerLineWithPasteTokens(r.X+3, inputY+i, inputW, line, &v.composerBuffer, FocusGroupInput)
		}
		if maxScroll > 0 {
			a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, r.H, len(l.lines), v.inputScroll, visible, func(topOffset int) {
				v.inputScroll = max(0, min(maxScroll, topOffset))
				v.inputScrollManual = true
			})
		}
		if focused && a.modal == nil && a.formModal == nil && a.screen != nil && !v.histSearchActive && l.cursorRow >= v.inputScroll && l.cursorRow < v.inputScroll+visible {
			a.showComposerCursor(r.X+3+min(inputW, l.cursorCol), inputY+l.cursorRow-v.inputScroll)
		}
	}

	text, style := c.groupPreview(v, g, members, l.footer.W-2)
	a.put(l.footer.X+1, l.footer.Y, l.footer.W-2, a.fit(text, l.footer.W-2), style)

	if focused && a.modal == nil && a.formModal == nil && a.screen != nil {
		if v.histSearchActive {
			v.pastePreviewRect = core.Rect{}
			a.composerCtrl.drawComposerHistorySearch(l.log.Y, v.composerRect, &v.composerBuffer, func() {
				a.composerCtrl.acceptHistorySearchFor(&v.composerBuffer, func() {
					c.updateGroupAutocomplete(ws, p, v)
				})
			})
		} else if v.acMode != "" && len(v.acItems) > 0 {
			v.pastePreviewRect = core.Rect{}
			c.drawGroupAutocomplete(l.log, v)
		} else if ch := v.activePastePreview(focused); ch != nil {
			a.composerCtrl.drawPastePreview(l.log.Y, v.composerRect, &v.composerBuffer, ch, FocusGroupInput, func() {
				c.updateGroupAutocomplete(ws, p, v)
			})
		} else {
			v.pastePreviewRect = core.Rect{}
		}
	} else {
		v.pastePreviewRect = core.Rect{}
	}
}

func (c *groupController) groupPreview(v *groupPaneView, g group.Group, members []group.Member, w int) (string, tcell.Style) {
	a := c.a
	draft := strings.TrimSpace(string(v.input))
	if a.focus == FocusGroupLog {
		return "i Write   f Filter   m Members   a Add   p Policy   s Switch   G Latest", a.styles.Muted
	}
	if v.acMode != "" && len(v.acItems) > 0 && (strings.HasPrefix(draft, "/") || draft == "@") {
		if v.acMode == "/" && v.acIdx >= 0 && v.acIdx < len(v.acItems) && !v.acItems[v.acIdx].section &&
			strings.EqualFold(strings.TrimSpace(v.acItems[v.acIdx].insert), draft) {
			if cmd, ok := findGroupSlashCmd(draft); ok && cmd.directRun {
				return "Enter run   Esc dismiss", a.styles.Muted
			}
		}
		return "Tab/Enter complete   Esc dismiss", a.styles.Muted
	}
	fields := strings.Fields(draft)
	discuss := len(fields) > 0 && strings.EqualFold(fields[0], "/discuss") && len(draft) > len(fields[0])
	anyMode := len(fields) > 0 && strings.EqualFold(fields[0], "/any") && len(draft) > len(fields[0])
	goalMode := len(fields) > 0 && strings.EqualFold(fields[0], "/goal") && len(draft) > len(fields[0])
	if goalMode {
		coord, maxWaves, obj, err := parseGroupGoalSlashArgs(strings.TrimSpace(draft[len(fields[0]):]))
		if err != nil {
			return err.Error(), a.styles.Warning
		}
		if maxWaves <= 0 {
			maxWaves = group.DefaultGoalMaxWaves
		}
		return fmt.Sprintf("Goal %s @%s (max %d waves)%s%s", a.arrowRight(), coord, maxWaves, a.dotSep(), obj), a.styles.Accent
	}
	if draft == "" || (strings.HasPrefix(draft, "/") && !discuss && !anyMode) {
		if v.roundRef != "" && v.round != nil && draft == "" {
			if w < 58 {
				return fmt.Sprintf("Round #%d · @ Mention · / Cmds", v.round.Root), a.styles.Accent
			}
			return fmt.Sprintf("Round #%d%s@ Mention   / Commands   Tab Browse", v.round.Root, a.dotSep()), a.styles.Muted
		}
		if w < 58 {
			return "@ Mention   / Commands", a.styles.Muted
		}
		return "@ Mention   / Commands   Tab Browse   Shift+Enter New line", a.styles.Muted
	}
	mentionText := draft
	if discuss || anyMode {
		mentionText = strings.TrimSpace(draft[len(fields[0]):])
	}
	parsed := group.ParseMentions(mentionText, members, group.SenderHuman)
	targets := parsed.Targets
	if len(targets) == 0 && !g.Policy.RequireMention && !discuss && !anyMode {
		targets = members
	}
	if discuss || anyMode {
		roundIndependent := v.roundRef != "" && v.round != nil && v.round.Mode == group.DispatchModeIndependent
		if (anyMode && (g.Policy.DispatchMode == group.DispatchModeIndependent || roundIndependent)) || (discuss && v.roundRef == "" && g.Policy.DispatchMode == group.DispatchModeIndependent) {
			if anyMode {
				return "/any requires a parallel or sequential group", a.styles.Warning
			}
			return "Discussions require a parallel or sequential group", a.styles.Warning
		}
		if len(parsed.UnknownMentions) > 0 {
			return "Unknown @" + strings.Join(parsed.UnknownMentions, ", @"), a.styles.Warning
		}
		if len(targets) < 2 {
			return "Mention at least two known members or @all", a.styles.Warning
		}
		names := make([]string, len(targets))
		for i, t := range targets {
			names[i] = "@" + t.Alias
		}
		if anyMode {
			return "Any (first wins)  " + strings.Join(names, " | "), a.styles.Accent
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
func (c *groupController) drawGroupAutocomplete(log core.Rect, v *groupPaneView) {
	a := c.a
	framed := log.H >= 4
	n := min(14, len(v.acItems), log.H)
	h := n
	if framed {
		n = min(n, log.H-2)
		h = n + 2
	}
	r := core.Rect{X: log.X, Y: log.Y + log.H - h, W: min(log.W-1, 70), H: h}
	v.acRect = r
	a.fill(r, a.styles.Raised)
	a.registerClick(r, func() {})

	selectableCount := 0
	selectablePos := 0
	for i, it := range v.acItems {
		if it.section {
			continue
		}
		selectableCount++
		if i == v.acIdx {
			selectablePos = selectableCount
		}
	}
	badge := fmt.Sprintf("%d/%d", selectablePos, selectableCount)
	if framed {
		r = a.drawPaneFrame(r, "Complete ("+v.acMode+")", badge, a.styles.Muted, true, 0)
	}
	start := max(0, v.acIdx-n+1)
	// Keep the category header directly above the selected item visible.
	if n > 1 && start > 0 && start == v.acIdx && v.acItems[start-1].section {
		start--
	}
	for i := 0; i < n; i++ {
		idx := start + i
		item := v.acItems[idx]
		row := core.Rect{X: r.X, Y: r.Y + i, W: r.W, H: 1}
		if item.section {
			rule := "── "
			if a.ascii {
				rule = "-- "
			}
			hdr := rule + item.label
			a.put(row.X, row.Y, row.W, a.fit(hdr, row.W), a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			continue
		}
		st, detail := a.styles.Raised, a.styles.Raised.Foreground(a.palette.Muted)
		if idx == v.acIdx {
			st = a.styles.Selection.Bold(true)
			detail = a.styles.Selection
			a.fill(row, st)
		}
		endX := row.X + row.W
		if item.category != "" && row.W >= 48 {
			catW := displayWidth(item.category)
			cx := endX - catW - 1
			if cx > row.X+16 {
				a.put(cx, row.Y, catW, item.category, detail)
				endX = cx - 2
			}
		}
		hiSt := st.Foreground(a.palette.Accent).Bold(true)
		var w int
		if len(item.matches) > 0 {
			a.putHighlighted(row.X, row.Y, max(0, endX-row.X), item.label, item.matches, st, hiSt)
			w = min(max(0, endX-row.X), displayWidth(item.label))
		} else {
			w = a.put(row.X, row.Y, max(0, endX-row.X), a.fit(item.label, max(0, endX-row.X)), st)
		}
		if room := endX - (row.X + w + 2); room > 3 {
			a.put(row.X+w+2, row.Y, room, a.fit(item.detail, room), detail)
		}
		a.registerClick(row, func() { v.acIdx = idx; c.acceptGroupAutocomplete(v) })
	}
}
