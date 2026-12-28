package runtime

import (
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

type screenCursorState struct {
	valid        bool
	visible      bool
	x            int
	y            int
	style        tcell.CursorStyle
	hiddenAnchor bool
}

func computeCursorState(c *render.Canvas) (st screenCursorState, rawX, rawY int, hasHiddenAnchor bool) {
	anchorX, anchorY, hasAnchor, anchorHidden, cursorShape := c.IMEAnchorFull()
	cursorBlink := c.CursorBlink()
	cursorVisible := hasAnchor && !anchorHidden
	hiddenAnchor := hasAnchor && anchorHidden

	style := tcell.CursorStyleDefault
	if cursorVisible {
		switch cursorShape {
		case 1:
			if cursorBlink {
				style = tcell.CursorStyleBlinkingUnderline
			} else {
				style = tcell.CursorStyleSteadyUnderline
			}
		case 2:
			if cursorBlink {
				style = tcell.CursorStyleBlinkingBar
			} else {
				style = tcell.CursorStyleSteadyBar
			}
		default:
			if cursorBlink {
				style = tcell.CursorStyleBlinkingBlock
			}
		}
	}

	effX, effY := -1, -1
	if cursorVisible || hiddenAnchor {
		effX, effY = anchorX, anchorY
	}
	return screenCursorState{
		valid:        true,
		visible:      cursorVisible,
		x:            effX,
		y:            effY,
		style:        style,
		hiddenAnchor: hiddenAnchor,
	}, anchorX, anchorY, hiddenAnchor
}

// flushDoubleBuffer diffs back against front and writes only changed cells to
// scr. Avoiding per-frame scr.Clear() preserves tcell/v3's cell diffing for
// unchanged wide CJK/emoji glyphs instead of forcing a full-screen re-emit
// with "  \b\b" on every frame.
func flushDoubleBuffer(scr tcell.Screen, front, back *render.BufferSurface, fullRedraw bool) (changed int) {
	w, h := back.Size()
	if fullRedraw {
		scr.Clear()
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				cur, _ := back.RawCellAt(x, y)
				if cur.Width == 0 {
					continue
				}
				scr.SetContent(x, y, cur.Main, cur.Comb, cur.Style)
				changed++
			}
		}
		return changed
	}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			cur, _ := back.RawCellAt(x, y)
			if cur.Width == 0 {
				continue
			}
			prev, _ := front.RawCellAt(x, y)
			if render.CellsEqual(prev, cur) {
				continue
			}
			// If a new width-2 glyph at x overlaps the leading cell of an old
			// width-2 glyph at x+1, clear x+1 first so neither tcell's cell
			// buffer nor BufferSurface-backed screens leave a stale continuation
			// cell at x+2.
			if cur.Width == 2 && x+1 < w {
				if nextPrev, ok := front.RawCellAt(x+1, y); ok && nextPrev.Width == 2 {
					scr.SetContent(x+1, y, ' ', nil, cur.Style)
				}
			}
			scr.SetContent(x, y, cur.Main, cur.Comb, cur.Style)
			changed++
		}
	}
	return changed
}
