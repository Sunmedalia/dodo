package render

import (
	"dodo/internal/core/layout"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type imeState struct {
	x      int
	y      int
	set    bool
	hidden bool
	shape  uint8 // 0=default/block, 1=underline, 2=bar
	blink  bool
}

// Canvas provides clipped 2D terminal cell drawing on top of a Surface and
// shares a single IME cursor anchor across all Sub() child canvases.
type Canvas struct {
	surface Surface
	clip    layout.Rect
	ime     *imeState
}

// IntersectRect returns the overlapping rectangle between a and b, or an empty
// Rect if they do not overlap.
func IntersectRect(a, b layout.Rect) layout.Rect {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return layout.Rect{}
	}
	x0 := max(a.X, b.X)
	y0 := max(a.Y, b.Y)
	x1 := min(a.X+a.W, b.X+b.W)
	y1 := min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return layout.Rect{}
	}
	return layout.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// NewCanvas creates a root Canvas covering the full bounds of surface.
func NewCanvas(surface Surface) *Canvas {
	var clip layout.Rect
	if surface != nil {
		w, h := surface.Size()
		if w > 0 && h > 0 {
			clip = layout.Rect{X: 0, Y: 0, W: w, H: h}
		}
	}
	return &Canvas{
		surface: surface,
		clip:    clip,
		ime:     &imeState{},
	}
}

// NewCanvasWithClip creates a Canvas clipped to the intersection of clip and surface bounds.
func NewCanvasWithClip(surface Surface, clip layout.Rect) *Canvas {
	root := NewCanvas(surface)
	root.clip = IntersectRect(root.clip, clip)
	return root
}

// Sub returns a child Canvas clipped to the intersection of c.Bounds() and r,
// sharing the underlying Surface and IME anchor state.
func (c *Canvas) Sub(r layout.Rect) *Canvas {
	if c == nil {
		return &Canvas{ime: &imeState{}}
	}
	ime := c.ime
	if ime == nil {
		ime = &imeState{}
	}
	return &Canvas{
		surface: c.surface,
		clip:    IntersectRect(c.clip, r),
		ime:     ime,
	}
}

// Bounds returns the active screen-space clipping rectangle of the canvas.
func (c *Canvas) Bounds() layout.Rect {
	if c == nil {
		return layout.Rect{}
	}
	return c.clip
}

// CellAt returns the current cell at screen coordinates (x, y) if the backing
// Surface supports cell inspection.
func (c *Canvas) CellAt(x, y int) (Cell, bool) {
	if c == nil || c.surface == nil || !c.clip.Contains(x, y) {
		return Cell{}, false
	}
	rs, ok := c.surface.(ReadableSurface)
	if !ok {
		return Cell{}, false
	}
	return rs.CellAt(x, y)
}

// StyleCell updates the style of the cell at (x, y) while preserving its rune
// content, skipping trailing continuation cells of wide characters.
func (c *Canvas) StyleCell(x, y int, st tcell.Style) {
	cell, ok := c.CellAt(x, y)
	if !ok || cell.Width == 0 {
		return
	}
	mainc := cell.Main
	if mainc == 0 {
		mainc = ' '
	}
	c.surface.SetContent(x, y, mainc, cell.Comb, st)
}

// Width returns the clipped width of the canvas.
func (c *Canvas) Width() int {
	if c == nil || c.clip.W < 0 {
		return 0
	}
	return c.clip.W
}

// Height returns the clipped height of the canvas.
func (c *Canvas) Height() int {
	if c == nil || c.clip.H < 0 {
		return 0
	}
	return c.clip.H
}

// SetIMEAnchor sets the desired terminal cursor / IME anchor position in screen
// coordinates if (x, y) lies inside the canvas clip bounds.
func (c *Canvas) SetIMEAnchor(x, y int) {
	if c == nil || c.ime == nil || !c.clip.Contains(x, y) {
		return
	}
	c.ime.x = x
	c.ime.y = y
	c.ime.set = true
	c.ime.hidden = false
}

// SetHiddenIMEAnchor sets an invisible IME anchor position (used when an inner
// application hides the terminal cursor via DECTCEM ?25l, such as Claude Code,
// Gemini CLI, or Pi, while still accepting CJK/IME composition at the logical cursor).
func (c *Canvas) SetHiddenIMEAnchor(x, y int) {
	if c == nil || c.ime == nil || !c.clip.Contains(x, y) {
		return
	}
	c.ime.x = x
	c.ime.y = y
	c.ime.set = true
	c.ime.hidden = true
}

// SetCursorShape configures the desired host DECSCUSR cursor shape
// (0=default/block, 1=underline, 2=bar) for the active visible cursor.
func (c *Canvas) SetCursorShape(shape uint8) {
	if c == nil || c.ime == nil {
		return
	}
	c.ime.shape = shape
}

// SetCursorBlink configures whether the visible hardware cursor blinks (DECSCUSR).
func (c *Canvas) SetCursorBlink(blink bool) {
	if c == nil || c.ime == nil {
		return
	}
	c.ime.blink = blink
}

// CursorBlink reports whether the visible hardware cursor should blink.
func (c *Canvas) CursorBlink() bool {
	if c == nil || c.ime == nil || !c.ime.set || c.ime.hidden {
		return false
	}
	return c.ime.blink
}

// IMEAnchor returns the shared visible IME cursor position and whether it is active.
// Hidden IME anchors return ok=false; callers that need hidden anchor positioning
// (e.g. ColorTty.EndSyncFrame) should use IMEAnchorFull.
func (c *Canvas) IMEAnchor() (x, y int, ok bool) {
	if c == nil || c.ime == nil || !c.ime.set || c.ime.hidden {
		return 0, 0, false
	}
	return c.ime.x, c.ime.y, true
}

// IMEAnchorFull returns the complete IME anchor state including hidden-cursor
// anchor mode and DECSCUSR cursor shape.
func (c *Canvas) IMEAnchorFull() (x, y int, set, hidden bool, shape uint8) {
	if c == nil || c.ime == nil || !c.ime.set {
		return 0, 0, false, false, 0
	}
	return c.ime.x, c.ime.y, true, c.ime.hidden, c.ime.shape
}

// ClearIMEAnchor unsets the shared IME cursor anchor.
func (c *Canvas) ClearIMEAnchor() {
	if c == nil || c.ime == nil {
		return
	}
	c.ime.x = 0
	c.ime.y = 0
	c.ime.set = false
	c.ime.hidden = false
	c.ime.shape = 0
	c.ime.blink = false
}

// SetCell draws a single rune at (x, y) if inside the canvas clip bounds.
func (c *Canvas) SetCell(x, y int, ch rune, st tcell.Style) {
	if c == nil || c.surface == nil || !c.clip.Contains(x, y) {
		return
	}
	if ch == 0 {
		ch = ' '
	}
	if ch < 0x20 || ch == 0x7f {
		ch = ' '
	}
	// Prevent wide runes from spilling past the right edge of the clip rect.
	if ch > 0x7e && GraphemeWidth(string(ch)) > 1 && x+1 >= c.clip.X+c.clip.W {
		c.surface.SetContent(x, y, ' ', nil, st)
		return
	}
	c.surface.SetContent(x, y, ch, nil, st)
}

// Fill fills the intersection of r and the canvas clip rect with ch and st.
func (c *Canvas) Fill(r layout.Rect, ch rune, st tcell.Style) {
	if c == nil || c.surface == nil {
		return
	}
	area := IntersectRect(c.clip, r)
	if area.W <= 0 || area.H <= 0 {
		return
	}
	if ch == 0 {
		ch = ' '
	}
	if ch < 0x20 || ch == 0x7f {
		ch = ' '
	}
	wide := ch > 0x7e && GraphemeWidth(string(ch)) > 1
	for y := area.Y; y < area.Y+area.H; y++ {
		if !wide {
			for x := area.X; x < area.X+area.W; x++ {
				c.surface.SetContent(x, y, ch, nil, st)
			}
			continue
		}
		for x := area.X; x < area.X+area.W; x += 2 {
			if x+1 < area.X+area.W {
				c.surface.SetContent(x, y, ch, nil, st)
			} else {
				c.surface.SetContent(x, y, ' ', nil, st)
			}
		}
	}
}

// DrawText renders text starting at (x, y) within at most maxW display columns,
// honoring grapheme clusters, wide CJK/emoji widths, and the canvas clip rect.
// It returns the number of display columns consumed (<= maxW).
func (c *Canvas) DrawText(x, y, maxW int, text string, st tcell.Style) int {
	if c == nil || c.surface == nil || maxW <= 0 || text == "" {
		return 0
	}
	if y < c.clip.Y || y >= c.clip.Y+c.clip.H {
		return 0
	}
	clipLeft := c.clip.X
	clipRight := c.clip.X + c.clip.W
	if clipLeft >= clipRight || x >= clipRight {
		return 0
	}

	if isPrintableASCII(text) {
		n := min(len(text), maxW)
		for i := 0; i < n; i++ {
			sx := x + i
			if sx >= clipRight {
				return i
			}
			if sx < clipLeft {
				continue
			}
			c.surface.SetContent(sx, y, rune(text[i]), nil, st)
		}
		return n
	}

	col := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		str := g.Str()
		gw := g.Width()

		// Sanitize control characters into spaces so terminal output cannot be corrupted.
		sanitized := false
		for _, r := range str {
			if r < 0x20 || r == 0x7f {
				sanitized = true
				break
			}
		}
		if sanitized {
			str = " "
			gw = 1
		}
		if gw <= 0 {
			continue
		}
		if col+gw > maxW {
			break
		}

		sx := x + col
		if sx >= clipRight {
			break
		}
		if sx+gw <= clipLeft {
			col += gw
			continue
		}
		// Wide grapheme straddling the left clip edge: fill the exposed right half with space.
		if sx < clipLeft && sx+gw > clipLeft {
			c.surface.SetContent(clipLeft, y, ' ', nil, st)
			col += gw
			continue
		}
		// Wide grapheme straddling the right clip edge: fill the exposed left half with space and stop.
		if sx+gw > clipRight {
			c.surface.SetContent(sx, y, ' ', nil, st)
			break
		}

		runes := []rune(str)
		if len(runes) == 1 {
			c.surface.SetContent(sx, y, runes[0], nil, st)
		} else if len(runes) > 1 {
			c.surface.SetContent(sx, y, runes[0], runes[1:], st)
		}
		col += gw
	}
	return col
}

// DrawTextEllipsis truncates text to maxW with "…" when needed and draws it at (x, y).
func (c *Canvas) DrawTextEllipsis(x, y, maxW int, text string, st tcell.Style) int {
	if maxW <= 0 || text == "" {
		return 0
	}
	return c.DrawText(x, y, maxW, Truncate(text, maxW), st)
}

// DrawHLine draws a horizontal line of length cells starting at (x, y).
func (c *Canvas) DrawHLine(x, y, length int, ch rune, st tcell.Style) {
	if c == nil || c.surface == nil || length <= 0 {
		return
	}
	if ch == 0 {
		ch = '─'
	}
	if y < c.clip.Y || y >= c.clip.Y+c.clip.H {
		return
	}
	start := max(x, c.clip.X)
	end := min(x+length, c.clip.X+c.clip.W)
	for sx := start; sx < end; sx++ {
		c.surface.SetContent(sx, y, ch, nil, st)
	}
}

// DrawVLine draws a vertical line of length cells starting at (x, y).
func (c *Canvas) DrawVLine(x, y, length int, ch rune, st tcell.Style) {
	if c == nil || c.surface == nil || length <= 0 {
		return
	}
	if ch == 0 {
		ch = '│'
	}
	if x < c.clip.X || x >= c.clip.X+c.clip.W {
		return
	}
	start := max(y, c.clip.Y)
	end := min(y+length, c.clip.Y+c.clip.H)
	for sy := start; sy < end; sy++ {
		c.surface.SetContent(x, sy, ch, nil, st)
	}
}

// BorderStyle selects the box-drawing glyph family for DrawBox.
type BorderStyle uint8

const (
	BorderRounded BorderStyle = iota // ╭╮╰╯─│
	BorderLight                      // ┌┐└┘─│
	BorderHeavy                      // ┏┓┗┛━┃
	BorderDouble                     // ╔╗╚╝═║
	BorderASCII                      // ++++-|
	BorderNone                       // no border; inner == r
)

type borderGlyphs struct {
	tl, tr, bl, br, h, v rune
}

func glyphsForBorder(style BorderStyle) borderGlyphs {
	switch style {
	case BorderLight:
		return borderGlyphs{'┌', '┐', '└', '┘', '─', '│'}
	case BorderHeavy:
		return borderGlyphs{'┏', '┓', '┗', '┛', '━', '┃'}
	case BorderDouble:
		return borderGlyphs{'╔', '╗', '╚', '╝', '═', '║'}
	case BorderASCII:
		return borderGlyphs{'+', '+', '+', '+', '-', '|'}
	default:
		return borderGlyphs{'╭', '╮', '╰', '╯', '─', '│'}
	}
}

// BoxOptions configures DrawBox appearance and header chrome.
type BoxOptions struct {
	Border        BorderStyle
	Focused       bool
	BorderStyle   tcell.Style
	FocusedStyle  tcell.Style
	Fill          bool
	FillStyle     tcell.Style
	Title         string
	TitleStyle    tcell.Style
	Subtitle      string
	SubtitleStyle tcell.Style
}

// DrawBox draws a framed box in r with optional title, right-aligned subtitle/badge,
// focus highlight, and interior fill. It returns the inner content Rect.
func (c *Canvas) DrawBox(r layout.Rect, opts BoxOptions) layout.Rect {
	if r.W <= 0 || r.H <= 0 {
		return layout.Rect{}
	}
	if opts.Border == BorderNone {
		if opts.Fill {
			c.Fill(r, ' ', opts.FillStyle)
		}
		return r
	}
	if r.W < 2 || r.H < 2 {
		if opts.Fill {
			c.Fill(r, ' ', opts.FillStyle)
		}
		return layout.Rect{}
	}

	inner := layout.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
	if opts.Fill && inner.W > 0 && inner.H > 0 {
		c.Fill(inner, ' ', opts.FillStyle)
	}

	bStyle := opts.BorderStyle
	if opts.Focused {
		if opts.FocusedStyle != (tcell.Style{}) {
			bStyle = opts.FocusedStyle
		} else {
			bStyle = bStyle.Bold(true)
		}
	}

	g := glyphsForBorder(opts.Border)
	right := r.X + r.W - 1
	bottom := r.Y + r.H - 1

	c.SetCell(r.X, r.Y, g.tl, bStyle)
	c.SetCell(right, r.Y, g.tr, bStyle)
	c.SetCell(r.X, bottom, g.bl, bStyle)
	c.SetCell(right, bottom, g.br, bStyle)

	if inner.W > 0 {
		c.DrawHLine(r.X+1, r.Y, inner.W, g.h, bStyle)
		c.DrawHLine(r.X+1, bottom, inner.W, g.h, bStyle)
	}
	if inner.H > 0 {
		c.DrawVLine(r.X, r.Y+1, inner.H, g.v, bStyle)
		c.DrawVLine(right, r.Y+1, inner.H, g.v, bStyle)
	}

	c.drawBoxHeader(r, opts, bStyle)
	return inner
}

func (c *Canvas) drawBoxHeader(r layout.Rect, opts BoxOptions, bStyle tcell.Style) {
	if opts.Title == "" && opts.Subtitle == "" {
		return
	}
	avail := r.W - 2
	if avail <= 0 {
		return
	}
	startX := r.X + 1
	endX := r.X + r.W - 1
	span := avail
	if avail >= 4 {
		startX = r.X + 2
		endX = r.X + r.W - 2
		span = avail - 2
	}

	titleSt := opts.TitleStyle
	if titleSt == (tcell.Style{}) {
		titleSt = bStyle
		if opts.Focused {
			titleSt = titleSt.Bold(true)
		}
	}
	subSt := opts.SubtitleStyle
	if subSt == (tcell.Style{}) {
		subSt = bStyle
	}

	formatLabel := func(raw string, budget int) string {
		if budget <= 0 || raw == "" {
			return ""
		}
		if budget >= 3 {
			return " " + Truncate(raw, budget-2) + " "
		}
		return Truncate(raw, budget)
	}

	switch {
	case opts.Title != "" && opts.Subtitle == "":
		label := formatLabel(opts.Title, span)
		c.DrawText(startX, r.Y, span, label, titleSt)

	case opts.Title == "" && opts.Subtitle != "":
		label := formatLabel(opts.Subtitle, span)
		lw := MeasureWidth(label)
		c.DrawText(endX-lw, r.Y, lw, label, subSt)

	default:
		// Both title and subtitle present: maintain at least 1 border cell gap.
		if span < 3 {
			label := Truncate(opts.Title, span)
			c.DrawText(startX, r.Y, span, label, titleSt)
			return
		}
		const gap = 1
		usable := span - gap
		titleWant := MeasureWidth(opts.Title) + 2
		subWant := MeasureWidth(opts.Subtitle) + 2

		var titleBudget, subBudget int
		if titleWant+subWant <= usable {
			titleBudget = titleWant
			subBudget = subWant
		} else {
			subBudget = min(subWant, max(1, usable/2))
			titleBudget = usable - subBudget
			if titleBudget < 1 {
				titleBudget = 1
				subBudget = usable - 1
			}
		}

		titleLabel := formatLabel(opts.Title, titleBudget)
		subLabel := formatLabel(opts.Subtitle, subBudget)
		c.DrawText(startX, r.Y, titleBudget, titleLabel, titleSt)
		if subLabel != "" {
			sw := MeasureWidth(subLabel)
			if startX+MeasureWidth(titleLabel)+gap <= endX-sw {
				c.DrawText(endX-sw, r.Y, sw, subLabel, subSt)
			}
		}
	}
}

// ScrollbarGeometry computes thumb start row (0-based within trackH) and thumb height.
func ScrollbarGeometry(trackH, total, visible, offset int) (thumbY, thumbH int) {
	if trackH <= 0 || total <= 0 || visible <= 0 || total <= visible {
		return 0, 0
	}
	thumbH = (trackH*visible + total/2) / total
	if thumbH < 1 {
		thumbH = 1
	}
	if trackH > 1 && thumbH >= trackH {
		thumbH = trackH - 1
	}
	if thumbH > trackH {
		thumbH = trackH
	}
	maxOff := total - visible
	if offset < 0 {
		offset = 0
	}
	if offset > maxOff {
		offset = maxOff
	}
	if trackH == thumbH || maxOff <= 0 {
		return 0, thumbH
	}
	thumbY = (offset*(trackH-thumbH) + maxOff/2) / maxOff
	if thumbY < 0 {
		thumbY = 0
	}
	if thumbY > trackH-thumbH {
		thumbY = trackH - thumbH
	}
	return thumbY, thumbH
}

// DrawScrollbar renders a vertical scrollbar inside r when total > visible.
func (c *Canvas) DrawScrollbar(r layout.Rect, total, visible, offset int, st, thumbSt tcell.Style) {
	if c == nil || c.surface == nil || r.W <= 0 || r.H <= 0 || total <= visible || visible <= 0 {
		return
	}
	thumbY, thumbH := ScrollbarGeometry(r.H, total, visible, offset)
	for row := 0; row < r.H; row++ {
		ch := '│'
		cellSt := st
		if row >= thumbY && row < thumbY+thumbH {
			ch = '┃'
			cellSt = thumbSt
		}
		for col := 0; col < r.W; col++ {
			c.SetCell(r.X+col, r.Y+row, ch, cellSt)
		}
	}
}
