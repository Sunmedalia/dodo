package tui

import (
	"fmt"
	"image/color"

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
	badge := "live"
	badgeSt := a.styles.Success
	var tabExited bool
	var tabExitCode int
	var tabExitErr error
	if tab != nil {
		tabExited, tabExitCode, tabExitErr = tab.ExitStatus()
	}
	if tab != nil && tabExited {
		badge = fmt.Sprintf("exit(%d) · Esc close · r restart", tabExitCode)
		badgeSt = a.styles.Warning
	} else if tab != nil && tab.Scroll > 0 {
		badge = fmt.Sprintf("scroll +%d", tab.Scroll)
		badgeSt = a.styles.Info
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

	closable := ws != nil && len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	if inner.W < 2 || inner.H < 2 {
		p.BodyRect = core.Rect{}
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
			idx := i
			a.registerClick(core.Rect{X: tx, Y: y, W: w, H: 1}, func() {
				p.ActiveTab = idx
				a.syncTerminalFocus()
			})
			tx += w + 1
		}
		a.drawPill(inner.X+inner.W-4, y, " + ", a.styles.Surface.Foreground(a.palette.Accent))
		a.registerClick(core.Rect{X: inner.X + inner.W - 4, Y: y, W: 3, H: 1}, func() {
			a.mgr.AddTerminalTab()
			a.syncTerminalFocus()
		})
		y++
		h--
	}

	p.BodyRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: h}

	if tab == nil {
		a.put(inner.X+1, y+1, max(0, inner.W-2), fitLabel("Terminal not running", max(0, inner.W-2)), a.styles.Muted)
		return
	}

	// Sync PTY dimensions to viewport
	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()
	if tab.Session == nil {
		msg := "Terminal not running"
		if tab.ExitErr != nil {
			msg = "Terminal error: " + tab.ExitErr.Error()
		} else if tabExitErr != nil {
			msg = "Terminal error: " + tabExitErr.Error()
		}
		a.put(inner.X+1, y+1, max(0, inner.W-2), fitLabel(msg, max(0, inner.W-2)), a.styles.Muted)
		return
	}
	if tab.Session.VT.Width() != inner.W || tab.Session.VT.Height() != h {
		_ = tab.Session.Resize(inner.W, h)
	}

	sbLen := tab.Session.VT.ScrollbackLen()
	if tab.Scroll > sbLen {
		tab.Scroll = sbLen
	}

	for row := 0; row < h; row++ {
		for col := 0; col < inner.W; col++ {
			var cell *uv.Cell
			if tab.Scroll > 0 {
				sbRow := sbLen - tab.Scroll + row
				if sbRow < sbLen {
					cell = tab.Session.VT.ScrollbackCellAt(col, sbRow)
				} else {
					cell = tab.Session.VT.CellAt(col, sbRow-sbLen)
				}
			} else {
				cell = tab.Session.VT.CellAt(col, row)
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
			a.screen.Put(inner.X+col, y+row, ch, st)
		}
	}

	if focused && tab.Scroll == 0 && a.modal == nil && !tab.Session.VT.CursorHidden() {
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
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil || p.Kind != core.PaneTerminal {
		return
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return
	}

	// When the shell has exited, let the user close the pane or restart with a single key.
	tab.VTMu.Lock()
	exitedOrClosed := tab.Exited || tab.Session == nil
	tab.VTMu.Unlock()
	if exitedOrClosed {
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

	// Scrollback navigation in terminal
	switch name {
	case "shift+pageup":
		tab.Scroll += 10
		return
	case "shift+pagedown":
		tab.Scroll = max(0, tab.Scroll-10)
		return
	}

	// Any interactive key snaps back to live bottom and forwards directly to PTY.
	tab.Scroll = 0
	if uk, ok := tcellEventToUVKey(e); ok {
		tab.VTMu.Lock()
		if tab.Session != nil {
			tab.Session.Key(uk)
		}
		tab.VTMu.Unlock()
	}
}

func terminalMouseEventBase(e *tcell.EventMouse, x, y int, r core.Rect) uv.Mouse {
	cx := max(r.X, min(x, r.X+max(1, r.W)-1))
	cy := max(r.Y, min(y, r.Y+max(1, r.H)-1))
	m := uv.Mouse{X: cx - r.X, Y: cy - r.Y}
	if e.Modifiers()&tcell.ModCtrl != 0 {
		m.Mod |= uv.ModCtrl
	}
	if e.Modifiers()&tcell.ModAlt != 0 {
		m.Mod |= uv.ModAlt
	}
	if e.Modifiers()&tcell.ModShift != 0 {
		m.Mod |= uv.ModShift
	}
	return m
}

const terminalMouseButtonMask = tcell.ButtonPrimary | tcell.ButtonMiddle | tcell.ButtonSecondary

func forwardTerminalMouseButtons(sess *terminal.Session, base uv.Mouse, curBtns, prevBtns tcell.ButtonMask, wheel int) {
	if sess == nil || !sess.MouseReporting {
		return
	}
	if wheel != 0 {
		wm := base
		if wheel < 0 {
			wm.Button = uv.MouseWheelUp
		} else {
			wm.Button = uv.MouseWheelDown
		}
		sess.Mouse(uv.MouseWheelEvent(wm))
	}
	released := prevBtns &^ curBtns
	pressed := curBtns &^ prevBtns
	buttons := [...]struct {
		mask tcell.ButtonMask
		btn  uv.MouseButton
	}{
		{tcell.ButtonPrimary, uv.MouseLeft},
		{tcell.ButtonMiddle, uv.MouseMiddle},
		{tcell.ButtonSecondary, uv.MouseRight},
	}
	for _, b := range buttons {
		if released&b.mask != 0 {
			rm := base
			rm.Button = b.btn
			sess.Mouse(uv.MouseReleaseEvent(rm))
		}
	}
	for _, b := range buttons {
		if pressed&b.mask != 0 {
			pm := base
			pm.Button = b.btn
			sess.Mouse(uv.MouseClickEvent(pm))
		}
	}
	if wheel == 0 && released == 0 && pressed == 0 {
		mm := base
		switch {
		case curBtns&tcell.ButtonPrimary != 0:
			mm.Button = uv.MouseLeft
		case curBtns&tcell.ButtonMiddle != 0:
			mm.Button = uv.MouseMiddle
		case curBtns&tcell.ButtonSecondary != 0:
			mm.Button = uv.MouseRight
		}
		sess.Mouse(uv.MouseMotionEvent(mm))
	}
}

func (a *App) terminalBodyRect(p *core.Pane) core.Rect {
	if p == nil {
		return core.Rect{}
	}
	if p.BodyRect.W > 0 && p.BodyRect.H > 0 {
		return p.BodyRect
	}
	// Fallback before first Draw (e.g. unit tests setting p.Rect directly).
	if p.Rect.W > 2 && p.Rect.H > 2 {
		return core.Rect{X: p.Rect.X + 1, Y: p.Rect.Y + 1, W: p.Rect.W - 2, H: p.Rect.H - 2}
	}
	return p.Rect
}

func (a *App) handleTerminalMouseWheel(p *core.Pane, e *tcell.EventMouse, x, y, delta int) {
	t := p.ActiveTerminal()
	if t == nil {
		return
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil || t.Exited {
		t.Scroll = max(0, t.Scroll-delta)
		return
	}
	r := a.terminalBodyRect(p)
	if t.Session.MouseReporting && t.Scroll == 0 && r.W > 0 && r.H > 0 {
		wm := terminalMouseEventBase(e, x, y, r)
		if delta < 0 {
			wm.Button = uv.MouseWheelUp
		} else {
			wm.Button = uv.MouseWheelDown
		}
		t.Session.Mouse(uv.MouseWheelEvent(wm))
		return
	}
	if t.Session.AltScreen {
		t.Scroll = 0
		if t.Session.AltScroll {
			keyCode := uv.KeyDown
			if delta < 0 {
				keyCode = uv.KeyUp
			}
			steps := delta
			if steps < 0 {
				steps = -steps
			}
			for range steps {
				t.Session.Key(uv.Key{Code: keyCode})
			}
		}
		return
	}
	sbLen := t.Session.VT.ScrollbackLen()
	t.Scroll = max(0, min(sbLen, t.Scroll-delta))
}

func (a *App) anyWindowFocused() bool {
	if a.mirror != nil {
		if len(a.mirror.clients) == 0 {
			return false
		}
		for _, c := range a.mirror.clients {
			if c.focused {
				return true
			}
		}
		return false
	}
	return a.windowFocused
}

// syncTerminalFocus delivers DEC ?1004 Focus/Blur notifications whenever focus
// moves into or out of a live terminal session (pane switch, modal open/close,
// terminal tab switch, or outer terminal window focus change).
func (a *App) syncTerminalFocus() {
	var desiredTab *core.TerminalTab
	var desiredSess *terminal.Session
	if a.anyWindowFocused() && a.focus == FocusTerminal && a.modal == nil && a.mgr != nil {
		if ws := a.mgr.ActiveWorkspace(); ws != nil {
			if p := ws.ActivePane(); p != nil && p.Kind == core.PaneTerminal {
				if tab := p.ActiveTerminal(); tab != nil {
					tab.VTMu.Lock()
					if !tab.Exited && tab.Session != nil {
						desiredTab = tab
						desiredSess = tab.Session
					}
					tab.VTMu.Unlock()
				}
			}
		}
	}
	if desiredSess == a.focusedTermSess {
		return
	}
	if a.focusedTermSess != nil {
		if a.focusedTermTab != nil {
			a.focusedTermTab.VTMu.Lock()
			if a.focusedTermTab.Session == a.focusedTermSess {
				a.focusedTermSess.Blur()
			}
			a.focusedTermTab.VTMu.Unlock()
		} else {
			a.focusedTermSess.Blur()
		}
	}
	a.focusedTermTab = desiredTab
	a.focusedTermSess = desiredSess
	if desiredSess != nil && desiredTab != nil {
		desiredTab.VTMu.Lock()
		desiredSess.Focus()
		desiredTab.VTMu.Unlock()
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
