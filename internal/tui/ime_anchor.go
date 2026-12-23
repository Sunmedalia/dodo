package tui

import (
	"fmt"

	"github.com/gdamore/tcell/v3"
)

// imeAnchor is the screen cell where the host terminal's IME should anchor its
// composition / candidate window when no visible cursor is shown.
//
// TUI agent CLIs (Pi, Claude Code, Qwen Code, Gemini CLI, ...) hide the
// terminal cursor and paint their own caret, while keeping the hidden VT cursor
// on the input cell. tcell, however, parks a hidden cursor at the bottom-right
// corner of the whole screen, so the host terminal's IME popup jumps to the
// screen corner (and outside dodo's viewport in multi-client margins). When
// flushing a frame with a hidden cursor, we rewrite the synchronized frame (via
// ColorTty) or move the hidden cursor back to the focused pane's VT cursor cell.
type imeAnchor struct {
	x, y int
	ok   bool
}

// imeAnchorSurface is implemented by render surfaces that carry an IME anchor
// through to the real terminal.
type imeAnchorSurface interface {
	setIMEAnchor(imeAnchor)
}

type syncFrameTty interface {
	BeginSyncFrame()
	EndSyncFrame(screenW, screenH, anchorX, anchorY int, hasAnchor bool)
}

func (a *App) setIMEAnchor(x, y int) {
	a.imeAnchor = imeAnchor{x: x, y: y, ok: true}
}

func clampAnchorBounds(cw, ch, viewW, viewH int) (int, int) {
	maxW, maxH := cw, ch
	if viewW > 0 && viewW < maxW {
		maxW = viewW
	}
	if viewH > 0 && viewH < maxH {
		maxH = viewH
	}
	return maxW, maxH
}

func anchorInBounds(anchor imeAnchor, maxW, maxH int) bool {
	return anchor.ok && anchor.x >= 0 && anchor.y >= 0 && anchor.x < maxW && anchor.y < maxH
}

func showScreenWithIMEAnchor(scr tcell.Screen, forceSync bool, anchor imeAnchor, viewW, viewH int) {
	if scr == nil {
		return
	}
	runShow := func() {
		if forceSync {
			scr.Sync()
		} else {
			scr.Show()
		}
	}
	if !anchor.ok {
		runShow()
		return
	}
	tty, ok := scr.Tty()
	if !ok || tty == nil {
		runShow()
		return
	}
	if sf, ok := tty.(syncFrameTty); ok {
		flushed := false
		sf.BeginSyncFrame()
		defer func() {
			if !flushed {
				sf.EndSyncFrame(0, 0, 0, 0, false)
			}
		}()
		runShow()
		cw, ch := scr.Size()
		maxW, maxH := clampAnchorBounds(cw, ch, viewW, viewH)
		sf.EndSyncFrame(cw, ch, anchor.x, anchor.y, anchorInBounds(anchor, maxW, maxH))
		flushed = true
		return
	}
	runShow()
	cw, ch := scr.Size()
	maxW, maxH := clampAnchorBounds(cw, ch, viewW, viewH)
	placeHiddenCursor(scr, anchor, maxW, maxH)
}

// placeHiddenCursor moves the hidden terminal cursor to anchor without showing
// it. Used as fallback when scr.Tty() does not implement syncFrameTty.
func placeHiddenCursor(scr tcell.Screen, anchor imeAnchor, maxW, maxH int) {
	if scr == nil || !anchorInBounds(anchor, maxW, maxH) {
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
	if existing, ok := scr.(*standaloneScreen); ok {
		return existing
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
	if s.cursorVisible {
		s.Screen.Show()
		return
	}
	showScreenWithIMEAnchor(s.Screen, false, s.anchor, 0, 0)
}

func (s *standaloneScreen) Sync() {
	if s.cursorVisible {
		s.Screen.Sync()
		return
	}
	showScreenWithIMEAnchor(s.Screen, true, s.anchor, 0, 0)
}
