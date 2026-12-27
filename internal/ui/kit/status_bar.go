package kit

import (
	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

// StatusSegment defines one pill, key-hint strip, or text section in a StatusBar.
type StatusSegment struct {
	ID          string
	Text        string
	Badge       string
	KeyHints    []KeyHint
	Tone        BadgeTone
	Interactive bool
	Data        any
}

// StatusBar renders a 1-row chrome bar with optional prefix indicator pill,
// left/center/right segments, guaranteed breathing gap, hover highlighting,
// and clickable HitStatusPill regions.
type StatusBar struct {
	ID           string
	PrefixActive bool
	PrefixLabel  string
	HoverID      string
	MinGap       int
	Left         []StatusSegment
	Center       []StatusSegment
	Right        []StatusSegment
	ZIndex       int
}

// Render paints the status bar into row rect.Y of rect and registers interactive segments.
func (sb *StatusBar) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if sb == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	barSt := th.PanelStyle()
	c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, ' ', barSt)

	leftX := rect.X
	rightEdge := rect.X + rect.W
	minGap := sb.MinGap
	if minGap <= 0 {
		minGap = 2
	}

	if sb.PrefixActive {
		lbl := sb.PrefixLabel
		if lbl == "" {
			lbl = "PREFIX"
		}
		leftX += DrawBadge(c, leftX, rect.Y, rightEdge-leftX, lbl, TonePrefix, th) + 1
	}

	rightStart := rightEdge
	for i := len(sb.Right) - 1; i >= 0; i-- {
		seg := sb.Right[i]
		segW := measureStatusSegment(seg)
		if segW <= 0 {
			continue
		}
		avail := rightStart - leftX
		if avail <= 0 {
			break
		}
		drawW := min(segW, avail)
		sx := rightStart - drawW
		sb.drawSegment(c, hm, sx, rect.Y, drawW, seg, th)
		rightStart = sx
		if i > 0 && rightStart > leftX {
			rightStart--
		}
	}

	leftLimit := rightStart
	if len(sb.Right) > 0 && leftLimit-leftX > minGap {
		leftLimit -= minGap
	}

	for i, seg := range sb.Left {
		if leftX >= leftLimit {
			break
		}
		if i > 0 && leftX+1 < leftLimit {
			leftX++
		}
		leftX += sb.drawSegment(c, hm, leftX, rect.Y, leftLimit-leftX, seg, th)
	}

	if len(sb.Center) > 0 && rightStart-leftX >= 4 {
		centerTotal := 0
		for i, seg := range sb.Center {
			if i > 0 {
				centerTotal++
			}
			centerTotal += measureStatusSegment(seg)
		}
		gap := rightStart - leftX - 2
		if gap > 0 {
			cx := leftX + 1
			if centerTotal < gap {
				cx = leftX + 1 + (gap-centerTotal)/2
			}
			for i, seg := range sb.Center {
				if cx >= rightStart-1 {
					break
				}
				if i > 0 {
					cx++
				}
				cx += sb.drawSegment(c, hm, cx, rect.Y, rightStart-1-cx, seg, th)
			}
		}
	}
}

func measureStatusSegment(seg StatusSegment) int {
	if len(seg.KeyHints) > 0 {
		w := 0
		for i, h := range seg.KeyHints {
			if i > 0 {
				w += 2
			}
			if h.Key != "" {
				w += render.MeasureWidth(h.Key) + 2
			}
			if h.Label != "" {
				if h.Key != "" {
					w++
				}
				w += render.MeasureWidth(h.Label)
			}
		}
		return w
	}
	w := 0
	if seg.Badge != "" {
		w += MeasureBadge(seg.Badge)
	}
	if seg.Text != "" {
		if w > 0 {
			w++
		}
		if seg.Interactive && seg.Badge == "" {
			w += render.MeasureWidth(seg.Text) + 2
		} else {
			w += render.MeasureWidth(seg.Text)
		}
	}
	return w
}

func (sb *StatusBar) drawSegment(c *render.Canvas, hm *render.HitMap, x, y, maxW int, seg StatusSegment, th theme.Theme) int {
	if maxW <= 0 {
		return 0
	}
	if len(seg.KeyHints) > 0 {
		return DrawKeyHints(c, x, y, maxW, seg.KeyHints, th)
	}
	hovered := seg.Interactive && sb.HoverID != "" && seg.ID != "" && sb.HoverID == seg.ID
	used := 0
	if seg.Badge != "" {
		used += DrawBadge(c, x, y, maxW, seg.Badge, seg.Tone, th)
	}
	if seg.Text != "" && used < maxW {
		if used > 0 {
			used++
		}
		rem := maxW - used
		st := th.PanelStyle().Foreground(th.TextSecondary)
		if seg.Tone == ToneWarning || seg.Tone == ToneError {
			st = th.PanelStyle().Foreground(ToneColor(seg.Tone, th))
		}
		if hovered {
			fg := th.TextPrimary
			if seg.Tone == ToneError || seg.Tone == ToneWarning {
				fg = ToneColor(seg.Tone, th)
			}
			st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
		}
		if seg.Interactive && seg.Badge == "" && rem > 2 {
			pill := " " + render.Truncate(seg.Text, rem-2) + " "
			used += c.DrawText(x+used, y, rem, pill, st)
		} else {
			used += c.DrawTextEllipsis(x+used, y, rem, seg.Text, st)
		}
	}
	if seg.Interactive && hm != nil && used > 0 {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: used, H: 1},
			Kind:   render.HitStatusPill,
			ID:     seg.ID,
			Data:   seg.Data,
			ZIndex: sb.ZIndex,
		})
	}
	return used
}
