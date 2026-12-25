package clientapp

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// EnterTerminalFocus activates interactive terminal key forwarding mode when
// the focused pane is a live (non-exited) terminal pane.
func (a *App) EnterTerminalFocus() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.paneByUIDLocked(a.view.FocusedPaneUID)
	if p == nil || p.Kind != "terminal" {
		a.setPersistentNoticeLocked("Focus a terminal pane to enter input mode")
		return false
	}
	term := a.terminal
	if a.terminals != nil {
		if cached, ok := a.terminals[p.UID]; ok {
			term = cached
		}
	}
	if term.Exited || p.State == "exited" {
		a.setPersistentNoticeLocked("Cannot enter input mode: terminal exited")
		return false
	}
	a.view.TermFocusMode = true
	a.saveViewToFocusedPaneStateLocked()
	a.setPersistentNoticeLocked("Terminal input mode (Ctrl+\\ to exit)")
	return true
}

// ExitTerminalFocus leaves interactive terminal key forwarding mode.
func (a *App) ExitTerminalFocus() {
	a.mu.Lock()
	a.view.TermFocusMode = false
	a.saveViewToFocusedPaneStateLocked()
	a.setPersistentNoticeLocked("Exited terminal input mode")
	a.mu.Unlock()
}

// ForwardTerminalKey converts one tcell key event into an appport TerminalSendRequest
// and forwards it directly to the focused terminal pane.
func (a *App) ForwardTerminalKey(ctx context.Context, ev *tcell.EventKey) error {
	if a.client.Terminal == nil || ev == nil {
		return nil
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		return appport.NewError(appport.CodeNotFound, "no focused terminal pane")
	}

	req := appport.TerminalSendRequest{Target: target}
	switch ev.Key() {
	case tcell.KeyEnter:
		req.Args = []string{"Enter"}
	case tcell.KeyBackspace:
		req.Args = []string{"BSpace"}
	case tcell.KeyTab:
		req.Args = []string{"Tab"}
	case tcell.KeyEscape:
		req.Args = []string{"Escape"}
	case tcell.KeyUp:
		req.Args = []string{"Up"}
	case tcell.KeyDown:
		req.Args = []string{"Down"}
	case tcell.KeyLeft:
		req.Args = []string{"Left"}
	case tcell.KeyRight:
		req.Args = []string{"Right"}
	case tcell.KeyHome:
		req.Args = []string{"Home"}
	case tcell.KeyEnd:
		req.Args = []string{"End"}
	case tcell.KeyPgUp:
		req.Args = []string{"PageUp"}
	case tcell.KeyPgDn:
		req.Args = []string{"PageDown"}
	case tcell.KeyDelete:
		req.Args = []string{"DC"}
	case tcell.KeyCtrlC:
		req.Args = []string{"C-c"}
	case tcell.KeyCtrlD:
		req.Args = []string{"C-d"}
	case tcell.KeyCtrlZ:
		req.Args = []string{"C-z"}
	case tcell.KeyCtrlL:
		req.Args = []string{"C-l"}
	case tcell.KeyCtrlR:
		req.Args = []string{"C-r"}
	case tcell.KeyCtrlA:
		req.Args = []string{"C-a"}
	case tcell.KeyCtrlE:
		req.Args = []string{"C-e"}
	case tcell.KeyCtrlU:
		req.Args = []string{"C-u"}
	case tcell.KeyCtrlW:
		req.Args = []string{"C-w"}
	case tcell.KeyRune:
		s := ev.Str()
		if s == "" {
			return nil
		}
		if ev.Modifiers()&tcell.ModCtrl != 0 && len(s) == 1 {
			req.Args = []string{"C-" + strings.ToLower(s)}
		} else {
			req.Args = []string{s}
			req.Literal = true
		}
	default:
		return nil
	}
	if err := a.client.Terminal.SendTerminalKeys(ctx, req); err != nil {
		a.setError(err)
		return err
	}
	return nil
}

// SendTerminalPaste forwards bracketed paste text into the focused terminal pane.
func (a *App) SendTerminalPaste(ctx context.Context, text string) error {
	if a.client.Terminal == nil || text == "" {
		return nil
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		return appport.NewError(appport.CodeNotFound, "no focused terminal pane")
	}
	return a.client.Terminal.SendTerminalKeys(ctx, appport.TerminalSendRequest{
		Target: target,
		Args:   []string{text},
		Paste:  true,
	})
}

func (a *App) drawTerminalInRect(r Rect, paneUID string, focused bool) {
	a.mu.RLock()
	term := a.terminal
	if paneUID != "" && a.terminals != nil {
		if cached, ok := a.terminals[paneUID]; ok {
			term = cached
		}
	}
	termScroll := a.view.TermScrollOffset
	termSel := a.view.TermSelectedLine
	if paneUID != "" && paneUID != a.view.FocusedPaneUID {
		if st := a.paneStates[paneUID]; st != nil {
			termScroll = st.TermScrollOffset
			termSel = st.TermSelectedLine
		}
	}
	inputMode := a.view.TermFocusMode && focused
	th := a.theme
	searchActive := a.search.Active && a.search.View == ViewTerminal && (a.search.PaneUID == "" || a.search.PaneUID == paneUID)
	var searchMatches []SearchMatch
	searchCur := -1
	if searchActive {
		searchMatches = append([]SearchMatch(nil), a.search.Matches...)
		searchCur = a.search.Current
	}
	a.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	if r.H <= 0 || r.W <= 0 {
		return
	}
	bodyH := r.H - 1
	if bodyH > 0 && paneUID != "" && !term.Exited {
		a.queueTerminalResize(paneUID, r.W, bodyH)
	}

	hdr := "Terminal capture"
	if term.Foreground != "" {
		hdr += " · " + term.Foreground
	}
	if term.Exited {
		hdr += fmt.Sprintf(" [EXITED %d]", term.ExitCode)
	} else if inputMode {
		hdr += " [INPUT MODE · Ctrl+\\ to exit]"
	} else {
		if termScroll > 0 {
			hdr += fmt.Sprintf(" [SCROLL -%d]", termScroll)
		}
		hdr += " (i: input mode)"
	}
	hdrStyle := th.TitleInactive
	if focused {
		hdrStyle = th.TitleActive
	}
	if inputMode {
		hdrStyle = th.TermInput
	}
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, hdrStyle)

	if bodyH <= 0 {
		return
	}
	lines := term.Lines
	maxScroll := max(0, len(lines)-bodyH)
	if inputMode {
		termScroll = 0
	} else if termScroll > maxScroll {
		termScroll = maxScroll
	}
	if focused {
		a.mu.Lock()
		a.termLineCount = len(lines)
		a.termBodyH = bodyH
		if !inputMode && a.view.TermScrollOffset > maxScroll {
			a.view.TermScrollOffset = maxScroll
			a.saveViewToFocusedPaneStateLocked()
		}
		a.mu.Unlock()
	}
	start := max(0, len(lines)-bodyH-termScroll)
	for i := 0; i < bodyH && start+i < len(lines); i++ {
		lineIdx := start + i
		rowY := r.Y + 1 + i
		baseStyle := th.Base
		if !inputMode && focused && termSel == lineIdx {
			baseStyle = th.TermLineSel
			for x := r.X; x < r.X+r.W; x++ {
				a.screen.Put(x, rowY, " ", baseStyle)
			}
		}
		drawANSILineStyled(a.screen, r.X, rowY, r.W, lines[lineIdx], baseStyle)
		if searchActive && len(searchMatches) > 0 {
			var lineMatches []SearchMatch
			curLocal := -1
			for mi, m := range searchMatches {
				if m.LineIdx == lineIdx {
					if mi == searchCur {
						curLocal = len(lineMatches)
					}
					lineMatches = append(lineMatches, m)
				}
			}
			if len(lineMatches) > 0 {
				highlightLineMatches(a.screen, r.X, rowY, r.W, stripANSI(lines[lineIdx]), lineMatches, curLocal, 0, th)
			}
		}
	}
	if inputMode && term.CursorVisible {
		viewportStart := 0
		if term.Height > 0 && len(lines) > term.Height {
			viewportStart = len(lines) - term.Height
		}
		cx := r.X + term.CursorX
		cy := r.Y + 1 + (viewportStart + term.CursorY) - start
		if cx >= r.X && cx < r.X+r.W && cy >= r.Y+1 && cy < r.Y+r.H {
			ch, st, _ := a.screen.Get(cx, cy)
			if ch == "" {
				ch = " "
			}
			a.screen.Put(cx, cy, ch, st.Reverse(true))
		}
	}
}

// drawANSILine renders one line with lightweight SGR escape parsing so terminal
// colors, bold, dim, and reverse attributes display faithfully without core/terminal deps.
func drawANSILine(scr tcell.Screen, x0, y, maxW int, line string) {
	drawANSILineStyled(scr, x0, y, maxW, line, tcell.StyleDefault)
}

func drawANSILineStyled(scr tcell.Screen, x0, y, maxW int, line string, baseStyle tcell.Style) {
	if scr == nil || maxW <= 0 || y < 0 {
		return
	}
	sw, sh := scr.Size()
	if y >= sh || x0 >= sw {
		return
	}
	limit := min(x0+maxW, sw)
	style := baseStyle
	x := x0
	i := 0
	for i < len(line) && x < limit {
		if line[i] == 0x1b {
			if i+1 >= len(line) {
				break
			}
			switch line[i+1] {
			case '[': // CSI sequence: ESC [ params/intermediates final(0x40..0x7E)
				j := i + 2
				for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
					j++
				}
				if j < len(line) {
					if line[j] == 'm' {
						style = applySGRWithBase(style, baseStyle, line[i+2:j])
					}
					i = j + 1
				} else {
					i = len(line)
				}
			case ']': // OSC sequence: ESC ] ... (BEL | ST)
				j := i + 2
				for j < len(line) {
					if line[j] == 0x07 {
						j++
						break
					}
					if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			case 'P', '^', '_', 'X': // DCS, PM, APC, SOS: terminated by ST (ESC \)
				j := i + 2
				for j < len(line) {
					if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			case '(', ')', '*', '+', '#', '%': // 3-byte charset / DEC sequences (e.g. ESC ( B)
				if i+2 < len(line) {
					i += 3
				} else {
					i = len(line)
				}
			default: // 2-byte escape sequence (e.g. ESC 7, ESC 8, ESC =, ESC >)
				i += 2
			}
			continue
		}
		// Find next ESC or end of string for grapheme segmentation.
		// Because line[i] != 0x1b, nextEsc is either -1 or >= 1, guaranteeing progress.
		nextEsc := strings.IndexByte(line[i:], 0x1b)
		var seg string
		if nextEsc < 0 {
			seg = line[i:]
			i = len(line)
		} else {
			seg = line[i : i+nextEsc]
			i += nextEsc
		}
		g := uniseg.NewGraphemes(seg)
		for g.Next() && x < limit {
			str := g.Str()
			if str == "\t" {
				str = " "
			}
			for _, r := range str {
				if r < 32 || r == 127 {
					str = " "
					break
				}
			}
			gw := g.Width()
			if gw < 1 {
				gw = 1
			}
			if x+gw > limit {
				break
			}
			scr.Put(x, y, str, style)
			x += gw
		}
	}
}

func applySGRWithBase(style, baseStyle tcell.Style, params string) tcell.Style {
	if params == "" || params == "0" {
		return baseStyle
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		code, err := strconv.Atoi(parts[i])
		if err != nil {
			continue
		}
		switch {
		case code == 0:
			style = baseStyle
		case code == 1:
			style = style.Bold(true)
		case code == 2:
			style = style.Dim(true)
		case code == 7:
			style = style.Reverse(true)
		case code == 22:
			style = style.Bold(false).Dim(false)
		case code == 27:
			style = style.Reverse(false)
		case code >= 30 && code <= 37:
			style = style.Foreground(tcell.PaletteColor(code - 30))
		case code == 39:
			style = style.Foreground(baseStyle.GetForeground())
		case code >= 40 && code <= 47:
			style = style.Background(tcell.PaletteColor(code - 40))
		case code == 49:
			style = style.Background(baseStyle.GetBackground())
		case code >= 90 && code <= 97:
			style = style.Foreground(tcell.PaletteColor(code - 90 + 8))
		case code >= 100 && code <= 107:
			style = style.Background(tcell.PaletteColor(code - 100 + 8))
		case (code == 38 || code == 48) && i+2 < len(parts) && parts[i+1] == "5":
			if idx, err := strconv.Atoi(parts[i+2]); err == nil && idx >= 0 && idx <= 255 {
				if code == 38 {
					style = style.Foreground(tcell.PaletteColor(idx))
				} else {
					style = style.Background(tcell.PaletteColor(idx))
				}
			}
			i += 2
		case (code == 38 || code == 48) && i+4 < len(parts) && parts[i+1] == "2":
			r, err1 := strconv.Atoi(parts[i+2])
			g, err2 := strconv.Atoi(parts[i+3])
			b, err3 := strconv.Atoi(parts[i+4])
			if err1 == nil && err2 == nil && err3 == nil {
				c := tcell.NewRGBColor(clampByte(r), clampByte(g), clampByte(b))
				if code == 38 {
					style = style.Foreground(c)
				} else {
					style = style.Background(c)
				}
			}
			i += 4
		}
	}
	return style
}

func clampByte(v int) int32 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return int32(v)
}
