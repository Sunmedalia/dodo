package terminal

import (
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

const mouseClickButtonsMask = tcell.ButtonPrimary | tcell.ButtonMiddle | tcell.ButtonSecondary

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if ev == nil {
		return nil
	}
	switch m.mode {
	case modeHint:
		return m.handleHintKey(ev, ctx)
	case modeSearch:
		return m.handleSearchKey(ev, ctx)
	case modeCopy:
		return m.handleCopyModeKey(ev, ctx)
	}

	m.hasNotify = false
	if m.exited {
		if ev.Key() == tcell.KeyCtrlD || (ev.Modifiers() == tcell.ModCtrl && ev.Key() == tcell.KeyRune && strings.EqualFold(ev.Str(), "d")) {
			return m.dismissExitedTerminal(ctx)
		}
		if ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			if ev.Key() == tcell.KeyEnter {
				return m.restartTerminalTabCmd()
			}
			if ev.Key() == tcell.KeyEsc {
				return m.dismissExitedTerminal(ctx)
			}
			if ev.Key() == tcell.KeyRune {
				if strings.EqualFold(ev.Str(), "r") {
					return m.restartTerminalTabCmd()
				}
				if strings.EqualFold(ev.Str(), "q") {
					return m.dismissExitedTerminal(ctx)
				}
			}
		}
		return nil
	}

	// Shift+PageUp / Shift+PageDown scroll local scrollback history in live mode.
	if !m.modes.AltScreen && ev.Modifiers()&tcell.ModShift != 0 && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		if ev.Key() == tcell.KeyPgUp {
			if m.buf.sbLen > 0 {
				_, viewH := m.viewportSize()
				step := max(1, viewH/2)
				m.scrollOffset = clampInt(m.scrollOffset+step, 0, m.buf.sbLen)
				return m.maybeFetchScrollbackCmd()
			}
			return nil
		}
		if ev.Key() == tcell.KeyPgDn {
			if m.scrollOffset > 0 {
				_, viewH := m.viewportSize()
				step := max(1, viewH/2)
				m.scrollOffset = max(0, m.scrollOffset-step)
				return m.maybeFetchScrollbackCmd()
			}
			return nil
		}
	}

	req, ok := translateKeyEvent(m.paneUID, ev)
	if !ok {
		return nil
	}
	m.scrollOffset = 0
	m.dragActive = false
	m.dragMoved = false
	return m.sendKeysCmd(req)
}

func (m *Model) handlePaste(text string, ctx pane.Context) runtime.Cmd {
	if text == "" {
		return nil
	}
	if m.mode == modeSearch {
		clean := strings.ReplaceAll(text, "\r\n", "\n")
		if idx := strings.IndexByte(clean, '\n'); idx >= 0 {
			clean = clean[:idx]
		}
		if clean != "" {
			m.searchQuery += clean
			m.recomputeSearchMatches(true)
		}
		return nil
	}
	if m.mode != modeLive || m.exited || m.termIO == nil {
		return nil
	}
	m.scrollOffset = 0
	m.dragActive = false
	m.dragMoved = false
	return m.sendKeysCmd(appport.TerminalSendRequest{
		Target: m.paneUID,
		Args:   []string{text},
		Paste:  true,
	})
}

func formatModifiedKey(name string, mod tcell.ModMask) string {
	var b strings.Builder
	if mod&tcell.ModCtrl != 0 {
		b.WriteString("C-")
	}
	if mod&tcell.ModAlt != 0 {
		b.WriteString("M-")
	}
	if mod&tcell.ModShift != 0 {
		b.WriteString("S-")
	}
	b.WriteString(name)
	return b.String()
}

// translateKeyEvent converts a tcell.EventKey into an appport.TerminalSendRequest
// using tmux-style key specs accepted by the backend key parser (or Literal=true
// for unmodified text runes).
func translateKeyEvent(target string, ev *tcell.EventKey) (appport.TerminalSendRequest, bool) {
	if ev == nil {
		return appport.TerminalSendRequest{}, false
	}
	k := ev.Key()
	mod := ev.Modifiers()

	sendSpec := func(spec string) (appport.TerminalSendRequest, bool) {
		return appport.TerminalSendRequest{
			Target: target,
			Args:   []string{spec},
		}, true
	}

	switch {
	case k == tcell.KeyBackspace2:
		return sendSpec(formatModifiedKey("BSpace", mod))
	case k == tcell.KeyEnter && (k != tcell.KeyCtrlM || mod&tcell.ModCtrl == 0):
		return sendSpec(formatModifiedKey("Enter", mod))
	case k == tcell.KeyTab && (k != tcell.KeyCtrlI || mod&tcell.ModCtrl == 0):
		return sendSpec(formatModifiedKey("Tab", mod))
	case k == tcell.KeyBacktab:
		return sendSpec(formatModifiedKey("BTab", mod&^tcell.ModShift))
	case k == tcell.KeyBackspace && (k != tcell.KeyCtrlH || mod&tcell.ModCtrl == 0):
		return sendSpec(formatModifiedKey("BSpace", mod))
	case k == tcell.KeyEsc:
		return sendSpec(formatModifiedKey("Escape", mod))
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		letter := string(rune('a' + (k - tcell.KeyCtrlA)))
		return sendSpec(formatModifiedKey(letter, mod|tcell.ModCtrl))
	case k == tcell.KeyNUL:
		return sendSpec(formatModifiedKey("Space", mod|tcell.ModCtrl))
	case k == tcell.KeyFS:
		return sendSpec(formatModifiedKey(`\`, mod|tcell.ModCtrl))
	case k == tcell.KeyGS:
		return sendSpec(formatModifiedKey("]", mod|tcell.ModCtrl))
	case k == tcell.KeyRS:
		return sendSpec(formatModifiedKey("^", mod|tcell.ModCtrl))
	case k == tcell.KeyUS:
		return sendSpec(formatModifiedKey("_", mod|tcell.ModCtrl))
	case k == tcell.KeyUp:
		return sendSpec(formatModifiedKey("Up", mod))
	case k == tcell.KeyDown:
		return sendSpec(formatModifiedKey("Down", mod))
	case k == tcell.KeyLeft:
		return sendSpec(formatModifiedKey("Left", mod))
	case k == tcell.KeyRight:
		return sendSpec(formatModifiedKey("Right", mod))
	case k == tcell.KeyHome:
		return sendSpec(formatModifiedKey("Home", mod))
	case k == tcell.KeyEnd:
		return sendSpec(formatModifiedKey("End", mod))
	case k == tcell.KeyPgUp:
		return sendSpec(formatModifiedKey("PageUp", mod))
	case k == tcell.KeyPgDn:
		return sendSpec(formatModifiedKey("PageDown", mod))
	case k == tcell.KeyDelete:
		return sendSpec(formatModifiedKey("Delete", mod))
	case k == tcell.KeyInsert:
		return sendSpec(formatModifiedKey("Insert", mod))
	case k == tcell.KeyF1:
		return sendSpec(formatModifiedKey("F1", mod))
	case k == tcell.KeyF2:
		return sendSpec(formatModifiedKey("F2", mod))
	case k == tcell.KeyF3:
		return sendSpec(formatModifiedKey("F3", mod))
	case k == tcell.KeyF4:
		return sendSpec(formatModifiedKey("F4", mod))
	case k == tcell.KeyF5:
		return sendSpec(formatModifiedKey("F5", mod))
	case k == tcell.KeyF6:
		return sendSpec(formatModifiedKey("F6", mod))
	case k == tcell.KeyF7:
		return sendSpec(formatModifiedKey("F7", mod))
	case k == tcell.KeyF8:
		return sendSpec(formatModifiedKey("F8", mod))
	case k == tcell.KeyF9:
		return sendSpec(formatModifiedKey("F9", mod))
	case k == tcell.KeyF10:
		return sendSpec(formatModifiedKey("F10", mod))
	case k == tcell.KeyF11:
		return sendSpec(formatModifiedKey("F11", mod))
	case k == tcell.KeyF12:
		return sendSpec(formatModifiedKey("F12", mod))
	case k == tcell.KeyRune:
		s := ev.Str()
		if s == "" {
			return appport.TerminalSendRequest{}, false
		}
		if mod&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			if s == " " {
				return sendSpec(formatModifiedKey("Space", mod))
			}
			if utf8.RuneCountInString(s) == 1 {
				r, _ := utf8.DecodeRuneInString(s)
				if r >= 'A' && r <= 'Z' && (mod&tcell.ModCtrl != 0 || mod&tcell.ModShift != 0) {
					r = r - 'A' + 'a'
				}
				return sendSpec(formatModifiedKey(string(r), mod))
			}
		}
		return appport.TerminalSendRequest{
			Target:  target,
			Args:    []string{s},
			Literal: true,
		}, true
	}
	return appport.TerminalSendRequest{}, false
}

func (m *Model) effectiveBodyRect(ctx pane.Context) layout.Rect {
	if m.bodyRect.W > 0 && m.bodyRect.H > 0 {
		return m.bodyRect
	}
	w, h := ctx.Width, ctx.Height
	if w <= 0 || h <= 0 {
		w, h = m.paneW, m.paneH
	}
	if w <= 0 {
		w = m.buf.width
	}
	if h <= 0 {
		h = m.buf.height
	}
	if w <= 0 || h <= 0 {
		return layout.Rect{}
	}
	topY := 0
	if m.hasSubTabBar(h) {
		topY = 1
		h--
	}
	if m.mode != modeLive && h >= 3 {
		h--
	}
	return layout.Rect{X: 0, Y: topY, W: w, H: h}
}

func buttonMaskToTermButton(b tcell.ButtonMask) int {
	switch {
	case b&tcell.ButtonPrimary != 0:
		return 1
	case b&tcell.ButtonMiddle != 0:
		return 2
	case b&tcell.ButtonSecondary != 0:
		return 3
	default:
		return 0
	}
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if ev == nil {
		return nil
	}
	mx, my := ev.Position()
	btns := ev.Buttons()
	mod := ev.Modifiers()
	prevBtns := m.lastMouseBtns
	m.lastMouseBtns = btns

	primaryPressed := btns&tcell.ButtonPrimary != 0 && prevBtns&tcell.ButtonPrimary == 0
	if primaryPressed {
		for i := len(m.clickTargets) - 1; i >= 0; i-- {
			t := m.clickTargets[i]
			if !t.rect.Contains(mx, my) {
				continue
			}
			switch t.kind {
			case clickTabSelect:
				return m.switchTerminalTabCmd(t.index)
			case clickTabNew:
				return m.newTerminalTabCmd()
			case clickTabClose:
				return m.closeTerminalTabCmd(t.index)
			case clickRestart:
				return m.restartTerminalTabCmd()
			case clickJumpBottom:
				m.scrollOffset = 0
				return nil
			case clickHidePane:
				if ctx.HostAction != nil {
					ctx.HostAction(pane.HostAction{Kind: "hide_pane", Target: m.paneUID})
				}
				return nil
			}
		}
	}

	body := m.effectiveBodyRect(ctx)
	if body.W <= 0 || body.H <= 0 {
		return nil
	}
	inBody := body.Contains(mx, my)
	if !inBody && !m.dragActive && !m.forwardedMouseHeld {
		return nil
	}

	tx := clampInt(mx-body.X, 0, body.W-1)
	ty := clampInt(my-body.Y, 0, body.H-1)

	// Ctrl/Meta+Click opens safe HTTP(S)/mailto hyperlinks under the cursor.
	if primaryPressed && inBody && m.mode == modeLive && mod&(tcell.ModCtrl|tcell.ModMeta) != 0 {
		absRow := m.topAbsRow(body.H) + ty
		if rawURL := m.urlAtCell(absRow, tx, body.W); rawURL != "" {
			if isSafeExternalURL(rawURL) && ctx.OpenURL != nil {
				ctx.OpenURL(rawURL)
			} else if ctx.CopyText != nil {
				ctx.CopyText(rawURL)
			}
			// Do not let a subsequent button release leak an orphan mouse release to DEC apps.
			m.forwardedMouseHeld = false
			m.lastMouseBtns = btns &^ mouseClickButtonsMask
			return nil
		}
	}

	// Forward mouse events to DEC-mouse-enabled programs when live and Shift is NOT held
	// (or finish releasing a previously forwarded press even if pointer left body).
	if m.modes.MouseMode > 0 && m.mode == modeLive && !m.exited && m.scrollOffset == 0 && !m.dragActive &&
		((mod&tcell.ModShift == 0 && inBody) || m.forwardedMouseHeld) {
		return m.forwardTerminalMouse(tx, ty, btns, prevBtns, mod)
	}

	// In alt-screen apps without DEC mouse tracking (e.g., less, man, git diff),
	// forward wheel events so backend AltScroll translates them into arrow keys.
	if m.modes.AltScreen && m.mode == modeLive && !m.exited && m.scrollOffset == 0 && !m.dragActive &&
		mod&tcell.ModShift == 0 && inBody && btns&(tcell.WheelUp|tcell.WheelDown) != 0 {
		return m.forwardTerminalMouse(tx, ty, btns, prevBtns, mod)
	}

	// Local history wheel scrolling.
	if btns&tcell.WheelUp != 0 {
		if m.modes.AltScreen || m.buf.sbLen <= 0 {
			return nil
		}
		m.scrollOffset = clampInt(m.scrollOffset+3, 0, m.buf.sbLen)
		if m.mode == modeCopy || m.mode == modeSearch {
			m.keepCopyCursorVisible(body.H)
		}
		return m.maybeFetchScrollbackCmd()
	}
	if btns&tcell.WheelDown != 0 {
		if m.scrollOffset <= 0 {
			return nil
		}
		m.scrollOffset = max(0, m.scrollOffset-3)
		if m.mode == modeCopy || m.mode == modeSearch {
			m.keepCopyCursorVisible(body.H)
		}
		return m.maybeFetchScrollbackCmd()
	}

	// Local drag-to-select + non-DEC double/triple-click selection + copy on release.
	if m.mode == modeHint {
		return nil
	}
	absRow := m.topAbsRow(body.H) + ty
	if btns&tcell.ButtonPrimary != 0 {
		m.hasNotify = false
		if !m.dragActive && primaryPressed && inBody {
			now := time.Now()
			if now.Sub(m.lastClickAt) <= 400*time.Millisecond && m.lastClickX == tx && m.lastClickY == ty {
				m.clickCount++
				if m.clickCount > 3 {
					m.clickCount = 1
				}
			} else {
				m.clickCount = 1
			}
			m.lastClickAt = now
			m.lastClickX = tx
			m.lastClickY = ty
			m.dragActive = true
			switch m.clickCount {
			case 2:
				lo, hi := m.selectWordAt(absRow, tx, body.W)
				m.dragMode = selChar
				m.dragMoved = true
				m.dragAnchorRow = absRow
				m.dragAnchorCol = lo
				m.dragCurRow = absRow
				m.dragCurCol = hi
			case 3:
				m.dragMode = selLine
				m.dragMoved = true
				m.dragAnchorRow = absRow
				m.dragAnchorCol = 0
				m.dragCurRow = absRow
				m.dragCurCol = max(0, body.W-1)
			default:
				m.dragMode = selChar
				m.dragMoved = false
				m.dragAnchorRow = absRow
				m.dragAnchorCol = tx
				m.dragCurRow = absRow
				m.dragCurCol = tx
			}
		} else if m.dragActive && m.clickCount <= 1 {
			if absRow != m.dragCurRow || tx != m.dragCurCol {
				m.dragMoved = true
			}
			m.dragCurRow = absRow
			m.dragCurCol = tx
		}
		return nil
	}

	if m.dragActive {
		m.dragActive = false
		moved := m.dragMoved
		m.dragMoved = false
		sel := m.dragMode
		if sel == selNone {
			sel = selChar
		}
		m.dragMode = selNone
		if moved {
			selected := m.buf.extractSelection(sel, m.dragAnchorRow, m.dragAnchorCol, m.dragCurRow, m.dragCurCol, body.W)
			if selected != "" && ctx.CopyText != nil {
				ctx.CopyText(selected)
			}
		}
	}
	return nil
}

func (m *Model) forwardTerminalMouse(tx, ty int, btns, prevBtns tcell.ButtonMask, mod tcell.ModMask) runtime.Cmd {
	if m.stream == nil {
		return nil
	}
	shift := mod&tcell.ModShift != 0
	alt := mod&tcell.ModAlt != 0
	ctrl := mod&tcell.ModCtrl != 0

	makeReq := func(kind string, button int) appport.TerminalMouseRequest {
		return appport.TerminalMouseRequest{
			Target: m.paneUID,
			Kind:   kind,
			Button: button,
			X:      tx,
			Y:      ty,
			Shift:  shift,
			Alt:    alt,
			Ctrl:   ctrl,
		}
	}

	var cmds []runtime.Cmd
	switch {
	case btns&tcell.WheelUp != 0:
		cmds = append(cmds, m.sendMouseCmd(makeReq("wheel_up", 0)))
	case btns&tcell.WheelDown != 0:
		cmds = append(cmds, m.sendMouseCmd(makeReq("wheel_down", 0)))
	case btns&tcell.WheelLeft != 0:
		cmds = append(cmds, m.sendMouseCmd(makeReq("wheel_left", 0)))
	case btns&tcell.WheelRight != 0:
		cmds = append(cmds, m.sendMouseCmd(makeReq("wheel_right", 0)))
	}

	curClick := btns & mouseClickButtonsMask
	prevClick := prevBtns & mouseClickButtonsMask
	pressed := curClick &^ prevClick
	released := prevClick &^ curClick

	if pressed != 0 {
		m.forwardedMouseHeld = true
		cmds = append(cmds, m.sendMouseCmd(makeReq("press", buttonMaskToTermButton(pressed))))
	}
	if released != 0 {
		if curClick == 0 {
			m.forwardedMouseHeld = false
		}
		cmds = append(cmds, m.sendMouseCmd(makeReq("release", buttonMaskToTermButton(released))))
	}
	if pressed == 0 && released == 0 && len(cmds) == 0 {
		moved := tx != m.lastMouseX || ty != m.lastMouseY
		if moved {
			if curClick != 0 && m.modes.MouseMode >= 2 {
				cmds = append(cmds, m.sendMouseCmd(makeReq("move", buttonMaskToTermButton(curClick))))
			} else if curClick == 0 && m.modes.MouseMode >= 3 {
				cmds = append(cmds, m.sendMouseCmd(makeReq("move", 0)))
			}
		}
	}

	m.lastMouseX = tx
	m.lastMouseY = ty
	return runtime.Batch(cmds...)
}

func (m *Model) dismissExitedTerminal(ctx pane.Context) runtime.Cmd {
	if len(m.tabs) > 1 {
		idx := m.activeTabIdx
		if idx < 0 || idx >= len(m.tabs) {
			idx = 0
		}
		return m.closeTerminalTabCmd(idx)
	}
	if ctx.ClosePane != nil {
		ctx.ClosePane()
	}
	return nil
}

func (m *Model) urlAtCell(absRow, col, width int) string {
	if raw := m.buf.cellURL(absRow, col, width); raw != "" {
		return raw
	}
	line, colOfByte, _ := m.buf.rowPlainText(absRow, width)
	if line == "" {
		return ""
	}
	for _, loc := range quickHintURLRe.FindAllStringIndex(line, -1) {
		rawURL := strings.TrimRight(line[loc[0]:loc[1]], ".,;:!?)")
		if rawURL == "" || loc[0] >= len(colOfByte) {
			continue
		}
		sc := colOfByte[loc[0]]
		ec := colOfByte[min(loc[0]+len(rawURL)-1, len(colOfByte)-1)] + 1
		if col >= sc && col < ec {
			return rawURL
		}
	}
	return ""
}

func isSafeExternalURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "-") || strings.ContainsAny(s, "\x00\r\n") {
		return false
	}
	low := strings.ToLower(s)
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "mailto:")
}
