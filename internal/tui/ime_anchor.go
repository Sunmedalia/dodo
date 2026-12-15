package tui

import (
	"fmt"

	"github.com/gdamore/tcell/v3"
)

// imeAnchor is the screen cell where the host terminal's IME should anchor its
// composition / candidate window when no visible cursor is shown.
//
// TUI agent CLIs (Qwen Code, Claude Code, Gemini CLI, ...) hide the terminal
// cursor and paint their own caret, but keep the hidden VT cursor on the input
// line. A native terminal anchors the IME there. tcell, however, parks a hidden
// cursor at the bottom-right corner of the whole screen, so the IME popup would
// jump to the screen corner. After each frame we therefore move the (still
// hidden) real cursor back to the focused pane's VT cursor cell.
type imeAnchor struct {
	x, y int
	ok   bool
}

// imeAnchorSurface is implemented by render surfaces that can carry an IME
// anchor through to the real terminal.
type imeAnchorSurface interface {
	setIMEAnchor(imeAnchor)
}

func (a *App) setIMEAnchor(x, y int) {
	a.imeAnchor = imeAnchor{x: x, y: y, ok: true}
}

// placeHiddenCursor moves the hidden terminal cursor to anchor without showing
// it. It must run right after scr.Show()/Sync() on the goroutine that owns scr;
// tcell re-homes the cursor at the start of every draw, so it never relies on
// the position we leave behind.
func placeHiddenCursor(scr tcell.Screen, anchor imeAnchor, maxW, maxH int) {
	if scr == nil || !anchor.ok || anchor.x < 0 || anchor.y < 0 || anchor.x >= maxW || anchor.y >= maxH {
		return
	}
	tty, ok := scr.Tty()
	if !ok || tty == nil {
		return
	}
	_, _ = fmt.Fprintf(tty, "\x1b[%d;%dH", anchor.y+1, anchor.x+1)
}

// standaloneScreen wraps the single tcell.Screen used without a daemon so it
// can honour IME anchors like the multi-client surfaces do.
type standaloneScreen struct {
	tcell.Screen
	cursorVisible bool
	anchor        imeAnchor
}

var (
	_ renderSurface    = (*standaloneScreen)(nil)
	_ imeAnchorSurface = (*standaloneScreen)(nil)
)

func newStandaloneScreen(scr tcell.Screen) renderSurface {
	if scr == nil {
		return nil
	}
	return &standaloneScreen{Screen: scr}
}

func (s *standaloneScreen) setIMEAnchor(anchor imeAnchor) { s.anchor = anchor }

func (s *standaloneScreen) HideCursor() {
	s.cursorVisible = false
	s.Screen.HideCursor()
}

func (s *standaloneScreen) ShowCursor(x, y int) {
	w, h := s.Screen.Size()
	s.cursorVisible = x >= 0 && y >= 0 && x < w && y < h
	s.Screen.ShowCursor(x, y)
}

func (s *standaloneScreen) Show() {
	s.Screen.Show()
	s.placeAnchor()
}

func (s *standaloneScreen) Sync() {
	s.Screen.Sync()
	s.placeAnchor()
}

func (s *standaloneScreen) placeAnchor() {
	if s.cursorVisible {
		return
	}
	w, h := s.Screen.Size()
	placeHiddenCursor(s.Screen, s.anchor, w, h)
}
