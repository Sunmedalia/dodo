package tui

import (
	"fmt"
	"image/color"
	"sort"
	"strings"

	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	vt "github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v3"
)

func (a *App) drawTerminalPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil {
		return
	}
	tab := p.ActiveTerminal()
	title := "› Terminal"
	if a.ascii {
		title = "$ Terminal"
	}
	if tab != nil {
		title = "› " + tab.Title
		if a.ascii {
			title = "$ " + tab.Title
		}
		if len(p.Terms) > 1 {
			title += fmt.Sprintf(" (%d/%d)", p.ActiveTab+1, len(p.Terms))
		}
	}
	v := a.termView(p.ID)
	if focused && tab != nil {
		tab.UnreadAlert.Store(false)
	}
	badge := "live"
	badgeSt := a.styles.Success
	if v.isActive() {
		switch v.mode {
		case termModeHint:
			badge = "HINT"
			badgeSt = a.styles.WarningPill
		case termModeSearch:
			badge = "SEARCH"
			badgeSt = a.styles.AccentPill
		default:
			switch v.selMode {
			case termSelChar:
				badge = "VISUAL"
				badgeSt = a.styles.AccentPill
			case termSelLine:
				badge = "V-LINE"
				badgeSt = a.styles.AccentPill
			case termSelBlock:
				badge = "V-BLOCK"
				badgeSt = a.styles.AccentPill
			default:
				badge = "COPY"
				badgeSt = a.styles.WarningPill
			}
		}
	} else if tab != nil && tab.Exited {
		badge = fmt.Sprintf("exit(%d) · Esc close · r restart", tab.ExitCode)
		badgeSt = a.styles.Warning
	} else if tab != nil && tab.Scroll > 0 {
		badge = fmt.Sprintf("scroll +%d", tab.Scroll)
		badgeSt = a.styles.Info
	} else if tab != nil && tab.Session != nil && tab.Session.ProgressState().State != terminal.ProgressHidden {
		prog := tab.Session.ProgressState()
		switch prog.State {
		case terminal.ProgressIndeterminate:
			badge = spinnerGlyph(a.animFrame, a.ascii) + " busy"
			badgeSt = a.styles.Accent.Bold(true)
		case terminal.ProgressError:
			badge = fmt.Sprintf("err %d%%", prog.Percent)
			badgeSt = a.styles.Danger.Bold(true)
		case terminal.ProgressPaused:
			badge = fmt.Sprintf("paused %d%%", prog.Percent)
			badgeSt = a.styles.Warning
		default:
			badge = fmt.Sprintf("%d%%", prog.Percent)
			badgeSt = a.styles.Accent.Bold(true)
		}
	} else if tab != nil && tab.UnreadAlert.Load() {
		badge = "notify"
		badgeSt = a.styles.WarningPill
	} else if ext := p.ExternalAgentStatus(); ext != nil {
		switch ext.State {
		case "permission":
			mark := "⚠"
			if a.ascii {
				mark = "!"
			}
			badge = fmt.Sprintf("%s %s perm", mark, ext.Agent)
			badgeSt = a.styles.WarningPill
		case "running":
			badge = fmt.Sprintf("%s %s", spinnerGlyph(a.animFrame, a.ascii), ext.Agent)
			if ext.Tool != "" {
				badge += " · " + ext.Tool
			}
			badgeSt = a.styles.Accent.Bold(true)
		case "error":
			mark := "✕"
			if a.ascii {
				mark = "x"
			}
			badge = fmt.Sprintf("%s %s err", mark, ext.Agent)
			badgeSt = a.styles.Danger.Bold(true)
		case "completed":
			mark := "✓"
			if a.ascii {
				mark = "ok"
			}
			badge = fmt.Sprintf("%s %s done", mark, ext.Agent)
			badgeSt = a.styles.Success
		case "idle":
			badge = ext.Agent + " idle"
			badgeSt = a.styles.Muted
		}
	}

	var inner core.Rect
	if a.curView.Floating != nil && a.curView.Floating.Pane == p && ws != nil {
		inner = a.drawFloatingPaneFrame(r, title, badge, badgeSt, focused, ws.ID)
	} else {
		closable := len(a.curView.LeafIDs) > 1
		inner = a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	}
	if inner.W < 2 || inner.H < 2 {
		// Still drain bounded PTY output when collapsed too small to render,
		// so the 512 KiB backpressure buffer never stalls the child process.
		if tab != nil && tab.Session != nil && tab.Session.HasPendingOutput() {
			tab.VTMu.Lock()
			drained, more := tab.DrainOutputLocked(core.TermDrainBudgetBytes)
			tab.VTMu.Unlock()
			if more {
				a.moreTermOutput = true
			}
			if drained > 0 && ws != nil {
				a.mgr.PublishPaneOutput(ws.ID, a.curView.TabID, p.ID)
			}
		}
		return
	}

	y := inner.Y
	h := inner.H

	// Show compact tab bar when multiple terminal tabs exist (or click [+] to add one)
	if len(p.Terms) > 1 && h >= 4 {
		tabBarR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		a.fill(tabBarR, a.styles.Surface)
		tx := inner.X + 1
		for i, t := range p.Terms {
			lbl := fmt.Sprintf(" %d:%s ", i+1, t.Title)
			w := displayWidth(lbl)
			if tx+w >= inner.X+inner.W-4 {
				break
			}
			st := a.styles.Surface.Foreground(a.palette.Muted)
			if i == p.ActiveTab {
				st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
			}
			a.drawPill(tx, y, lbl, st)
			paneID := p.ID
			idx := i
			a.registerClick(core.Rect{X: tx, Y: y, W: w, H: 1}, func() {
				a.mgr.SetActiveTerminalTab(paneID, idx)
			})
			tx += w + 1
		}
		a.drawPill(inner.X+inner.W-4, y, " + ", a.styles.Surface.Foreground(a.palette.Accent))
		a.registerClick(core.Rect{X: inner.X + inner.W - 4, Y: y, W: 3, H: 1}, func() {
			a.addTerminalTab()
		})
		y++
		h--
	}

	if tab == nil || tab.Session == nil {
		msg := "Terminal not running"
		if tab != nil && tab.ExitErr != nil {
			msg = "Terminal error: " + tab.ExitErr.Error()
		}
		a.put(inner.X+1, y+1, max(0, inner.W-2), fitLabel(msg, max(0, inner.W-2)), a.styles.Muted)
		return
	}

	// Reserve 1 bottom status/search row while Copy Mode / Search / Quick-Hint is active.
	showOverlayBar := v.isActive() && h >= 3
	if showOverlayBar {
		h--
	}
	v.lastViewW = inner.W
	v.lastViewH = h
	v.lastInnerRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: h}

	// Drain bounded PTY output inline on the UI loop and sync PTY dimensions
	// under a single VTMu acquisition (zero lock contention with the PTY reader).
	var drained int
	defer func() {
		if drained > 0 && ws != nil {
			a.mgr.PublishPaneOutput(ws.ID, a.curView.TabID, p.ID)
		}
	}()
	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()
	var more bool
	drained, more = tab.DrainOutputLocked(core.TermDrainBudgetBytes)
	if more {
		a.moreTermOutput = true
	}
	if !v.isActive() && (tab.Session.VT.Width() != inner.W || tab.Session.VT.Height() != h) {
		_ = tab.Session.Resize(inner.W, h)
	}

	sbLen := tab.Session.VT.ScrollbackLen()
	if tab.Scroll > sbLen {
		tab.Scroll = sbLen
	}
	topAbs := sbLen - tab.Scroll

	for row := 0; row < h; row++ {
		absRow := topAbs + row
		matchLo, matchHi := 0, 0
		if v.isActive() && len(v.matches) > 0 {
			matchLo = sort.Search(len(v.matches), func(i int) bool {
				return v.matches[i].absRow >= absRow
			})
			matchHi = matchLo
			for matchHi < len(v.matches) && v.matches[matchHi].absRow == absRow {
				matchHi++
			}
		}
		for col := 0; col < inner.W; col++ {
			var cell *uv.Cell
			if absRow < sbLen {
				cell = tab.Session.VT.ScrollbackCellAt(col, absRow)
			} else {
				cell = tab.Session.VT.CellAt(col, absRow-sbLen)
			}
			if cell == nil {
				continue
			}
			if cell.Width == 0 {
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			st := a.uvCellStyle(cell.Style)
			if cell.Link.URL != "" {
				st = st.Url(cell.Link.URL)
				if lid := terminal.ParseOSC8ID(cell.Link.Params); lid != "" {
					st = st.UrlId(lid)
				}
			}
			if v.isActive() {
				if v.isCellSelected(absRow, col) {
					st = a.styles.Selection
				} else if matchLo < matchHi {
					for mi := matchLo; mi < matchHi; mi++ {
						m := v.matches[mi]
						if col >= m.startCol && col < m.endCol {
							if mi == v.matchIdx {
								st = a.styles.AccentPill
							} else {
								st = a.styles.Selection
							}
							break
						}
					}
				}
				if v.mode == termModeCopy && absRow == v.cursorAbsRow &&
					(col == v.cursorCol || (cell.Width == 2 && col+1 == v.cursorCol)) {
					st = a.styles.AccentPill
				}
			}
			a.screen.Put(inner.X+col, y+row, ch, st)
		}
	}

	// Render Quick-Hint labels over visible URL / OSC 8 / file path targets.
	if v.mode == termModeHint {
		for _, hint := range v.hints {
			row := hint.absRow - topAbs
			if row < 0 || row >= h || hint.label == "" {
				continue
			}
			if v.hintInput != "" && !strings.HasPrefix(hint.label, v.hintInput) {
				continue
			}
			col := hint.startCol
			if col < 0 {
				col = 0
			}
			lbl := strings.ToUpper(hint.label)
			st := a.styles.WarningPill
			if hint.kind == termHintFile {
				st = a.styles.AccentPill
			}
			if col+len(lbl) <= inner.W {
				a.put(inner.X+col, y+row, len(lbl), lbl, st)
			}
		}
	}

	if showOverlayBar {
		barY := y + h
		a.fill(core.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, a.styles.Surface)
		var barText string
		barSt := a.styles.Surface.Foreground(a.palette.Accent)
		switch v.mode {
		case termModeSearch:
			prefix := "/"
			if v.searchBackward {
				prefix = "?"
			}
			matchStat := ""
			if len(v.matches) > 0 {
				matchStat = fmt.Sprintf("  (%d/%d)", v.matchIdx+1, len(v.matches))
			} else if v.searchQuery != "" {
				matchStat = "  (no match)"
			}
			barText = fmt.Sprintf(" %s%s_%s", prefix, v.searchQuery, matchStat)
		case termModeHint:
			barText = fmt.Sprintf(" HINT [%s]: type label to open · Shift+label send to Agent · Esc cancel", strings.ToUpper(v.hintInput))
		default:
			totalRows := max(1, sbLen+h)
			barText = fmt.Sprintf(" COPY %d/%d · hjkl/wb move · v/V/C-v select · y copy · / search · [/] prompt · o hints · q exit",
				v.cursorAbsRow+1, totalRows)
			barSt = a.styles.Surface.Foreground(a.palette.Muted)
		}
		a.put(inner.X, barY, inner.W, fitLabel(barText, inner.W), barSt)
	}

	if focused && !v.isActive() && tab.Scroll == 0 && a.modal == nil && !tab.Session.VT.CursorHidden() {
		pos := tab.Session.VT.CursorPosition()
		if pos.X >= 0 && pos.X < inner.W && pos.Y >= 0 && pos.Y < h {
			vtStyle, blink := tab.Session.VT.CursorStyle()
			curStyle := vtCursorStyleToTcell(vtStyle, blink)
			curColor := a.defaultCursorColor()
			if a.palette.BG.IsRGB() {
				if vc := uvColorToTcell(tab.Session.VT.CursorColor()); vc.IsRGB() && colorLuminanceDiff(vc, a.palette.BG) >= 40 {
					curColor = vc
				}
			}
			a.screen.SetCursorStyle(curStyle, curColor)
			a.screen.ShowCursor(inner.X+pos.X, y+pos.Y)
		}
	}
}

func vtCursorStyleToTcell(style vt.CursorStyle, blink bool) tcell.CursorStyle {
	switch style {
	case vt.CursorUnderline:
		if blink {
			return tcell.CursorStyleBlinkingUnderline
		}
		return tcell.CursorStyleSteadyUnderline
	case vt.CursorBar:
		if blink {
			return tcell.CursorStyleBlinkingBar
		}
		return tcell.CursorStyleSteadyBar
	default:
		if blink {
			return tcell.CursorStyleBlinkingBlock
		}
		return tcell.CursorStyleSteadyBlock
	}
}

func colorLuminanceDiff(a, b tcell.Color) int {
	if !a.IsRGB() || !b.IsRGB() {
		return 255
	}
	ar, ag, ab := a.RGB()
	br, bg, bb := b.RGB()
	la := (299*int(ar) + 587*int(ag) + 114*int(ab)) / 1000
	lb := (299*int(br) + 587*int(bg) + 114*int(bb)) / 1000
	if la > lb {
		return la - lb
	}
	return lb - la
}

func (a *App) uvCellStyle(us uv.Style) tcell.Style {
	fg := a.palette.FG
	bg := a.palette.BG
	explicitFg := false
	if us.Fg != nil {
		if c := uvColorToTcell(us.Fg); c.Valid() {
			fg = c
			explicitFg = true
		}
	}
	if us.Bg != nil {
		if c := uvColorToTcell(us.Bg); c.Valid() {
			bg = c
		}
	}

	faint := us.Attrs&uv.AttrFaint != 0
	reverse := us.Attrs&uv.AttrReverse != 0
	conceal := us.Attrs&uv.AttrConceal != 0
	resolvedRGB := fg.IsRGB() && bg.IsRGB()

	if faint && resolvedRGB && !reverse {
		// Explicitly blend faint/dim foreground toward the cell background so
		// ghost-text autocomplete (e.g. Claude Code prompt suggestions) stays
		// visibly muted across all outer terminals regardless of SGR 2 / contrast settings.
		pct := 50
		if explicitFg {
			pct = 36
		}
		fg = mixColor(fg, bg, pct)
	}
	if reverse && resolvedRGB {
		if colorLuminanceDiff(fg, bg) < 40 {
			// Guard against invisible reverse-video cursors when a child TUI
			// uses dark-mode white foreground on a light workbench background.
			fg, bg = a.palette.BG, a.palette.FG
		} else {
			fg, bg = bg, fg
		}
		if faint {
			bg = mixColor(bg, fg, 22)
		}
	}
	if conceal && resolvedRGB {
		fg = bg
	}

	st := tcell.StyleDefault.Foreground(fg).Background(bg)
	if us.Attrs&uv.AttrBold != 0 {
		st = st.Bold(true)
	}
	if us.Attrs&uv.AttrItalic != 0 {
		st = st.Italic(true)
	}
	if reverse && !resolvedRGB {
		st = st.Reverse(true)
	}
	if faint && !resolvedRGB {
		st = st.Dim(true)
	}
	if us.Attrs&uv.AttrBlink != 0 || us.Attrs&uv.AttrRapidBlink != 0 {
		st = st.Blink(true)
	}
	if us.Attrs&uv.AttrStrikethrough != 0 {
		st = st.StrikeThrough(true)
	}
	if us.Underline != uv.UnderlineNone {
		st = st.Underline(true)
	}
	return st
}

func uvColorToTcell(c color.Color) tcell.Color {
	if c == nil {
		return tcell.ColorDefault
	}
	r, g, b, al := c.RGBA()
	if al == 0 {
		return tcell.ColorDefault
	}
	return tcell.NewRGBColor(int32(r>>8), int32(g>>8), int32(b>>8))
}

func (a *App) handleTerminalKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	if p == nil || p.Kind != core.PaneTerminal {
		return
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return
	}

	// When the shell has exited, let the user close the pane or restart with a single key.
	if tab.Exited || tab.Session == nil {
		switch name {
		case "enter", "escape", "q", "ctrl+d":
			if err := a.mgr.CloseActiveTerminalTab(p.ID); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
			}
		case "r":
			a.mgr.RestartActiveTerminalTab(p.ID)
			a.Toast("Restarted terminal")
		}
		return
	}

	// Route to Copy Mode / Search / Quick-Hint when active.
	if v := a.termView(p.ID); v.isActive() {
		a.handleTerminalCopyModeKey(ws, p, tab, v, e, name)
		return
	}

	// Scrollback navigation in terminal
	switch name {
	case "shift+pageup":
		tab.Scroll += 10
		return
	case "shift+pagedown":
		tab.Scroll = max(0, tab.Scroll-10)
		return
	}

	// Any interactive key snaps back to live bottom and forwards directly to PTY
	// (or broadcasts across all visible terminal panes in the tab when SyncInput
	// is on and the tab is not zoomed onto a single pane).
	tab.Scroll = 0
	if uk, ok := tcellEventToUVKey(e); ok {
		if vs.SyncInput && vs.ZoomedPaneID == 0 {
			for _, id := range vs.LeafIDs {
				tp := ws.Panes[id]
				if tp == nil || tp.Kind != core.PaneTerminal {
					continue
				}
				if tt := tp.ActiveTerminal(); tt != nil && !tt.Exited && tt.Session != nil {
					tt.Scroll = 0
					tt.Session.Key(uk)
				}
			}
		} else {
			tab.Session.Key(uk)
		}
	}
}

func tcellEventToUVKey(e *tcell.EventKey) (uv.Key, bool) {
	var mod uv.KeyMod
	if e.Modifiers()&tcell.ModShift != 0 {
		mod |= uv.ModShift
	}
	if e.Modifiers()&tcell.ModAlt != 0 {
		mod |= uv.ModAlt
	}
	if e.Modifiers()&tcell.ModCtrl != 0 {
		mod |= uv.ModCtrl
	}

	k := e.Key()
	switch {
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		return uv.Key{Code: rune('a' + (k - tcell.KeyCtrlA)), Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyEnter:
		return uv.Key{Code: uv.KeyEnter, Mod: mod}, true
	case k == tcell.KeyTab:
		return uv.Key{Code: uv.KeyTab, Mod: mod}, true
	case k == tcell.KeyBacktab:
		return uv.Key{Code: uv.KeyTab, Mod: mod | uv.ModShift}, true
	case k == tcell.KeyBackspace:
		return uv.Key{Code: uv.KeyBackspace, Mod: mod}, true
	case k == tcell.KeyDelete:
		return uv.Key{Code: uv.KeyDelete, Mod: mod}, true
	case k == tcell.KeyEsc:
		return uv.Key{Code: uv.KeyEscape, Mod: mod}, true
	case k == tcell.KeyUp:
		return uv.Key{Code: uv.KeyUp, Mod: mod}, true
	case k == tcell.KeyDown:
		return uv.Key{Code: uv.KeyDown, Mod: mod}, true
	case k == tcell.KeyLeft:
		return uv.Key{Code: uv.KeyLeft, Mod: mod}, true
	case k == tcell.KeyRight:
		return uv.Key{Code: uv.KeyRight, Mod: mod}, true
	case k == tcell.KeyHome:
		return uv.Key{Code: uv.KeyHome, Mod: mod}, true
	case k == tcell.KeyEnd:
		return uv.Key{Code: uv.KeyEnd, Mod: mod}, true
	case k == tcell.KeyPgUp:
		return uv.Key{Code: uv.KeyPgUp, Mod: mod}, true
	case k == tcell.KeyPgDn:
		return uv.Key{Code: uv.KeyPgDown, Mod: mod}, true
	case k == tcell.KeyInsert:
		return uv.Key{Code: uv.KeyInsert, Mod: mod}, true
	case k == tcell.KeyRune:
		s := e.Str()
		if s == "" {
			return uv.Key{}, false
		}
		runes := []rune(s)
		return uv.Key{Code: runes[0], Text: s, Mod: mod}, true
	}
	return uv.Key{}, false
}
