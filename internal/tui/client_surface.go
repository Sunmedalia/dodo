package tui

import (
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// clientFrameSurface implements renderSurface for a single attachedClient in
// grouped-session independent view mode, pushing immutable frameSnapshots into
// that client's non-blocking renderLoop (or directly to c.screen in sync tests).
type clientFrameSurface struct {
	client      *attachedClient
	viewW       int
	viewH       int
	groupCount  int
	policyLabel string

	marginStyle tcell.Style
	borderStyle tcell.Style
	mutedStyle  tcell.Style
	ascii       bool

	fillRune      rune
	fillStyle     tcell.Style
	cells         []frameCell
	cursorVisible bool
	cursorX       int
	cursorY       int
	cursorStyle   tcell.CursorStyle
	cursorColors  []tcell.Color
	imeAnchor     imeAnchor
}

var (
	_ renderSurface    = (*clientFrameSurface)(nil)
	_ imeAnchorSurface = (*clientFrameSurface)(nil)
)

func (s *clientFrameSurface) setIMEAnchor(anchor imeAnchor) { s.imeAnchor = anchor }

func newClientFrameSurface(c *attachedClient) *clientFrameSurface {
	return &clientFrameSurface{
		client:      c,
		fillRune:    ' ',
		policyLabel: "independent",
		groupCount:  1,
	}
}

func (s *clientFrameSurface) configure(viewW, viewH, groupCount int, policy string, marginSt, borderSt, mutedSt tcell.Style, ascii bool) {
	s.viewW = max(1, viewW)
	s.viewH = max(1, viewH)
	s.groupCount = max(1, groupCount)
	s.policyLabel = policy
	s.marginStyle = marginSt
	s.borderStyle = borderSt
	s.mutedStyle = mutedSt
	s.ascii = ascii
	want := s.viewW * s.viewH
	if len(s.cells) != want {
		s.cells = make([]frameCell, want)
	}
}

func (s *clientFrameSurface) Size() (int, int) { return s.viewW, s.viewH }

func (s *clientFrameSurface) Fill(ch rune, style tcell.Style) {
	s.fillRune = ch
	s.fillStyle = style
	want := s.viewW * s.viewH
	if len(s.cells) != want {
		s.cells = make([]frameCell, want)
	}
	fc := frameCell{str: string(ch), style: style, width: 1}
	for i := range s.cells {
		s.cells[i] = fc
	}
}

func (s *clientFrameSurface) FillArea(x, y, w, h int, ch rune, style tcell.Style) {
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > s.viewW {
		w = s.viewW - x
	}
	if y+h > s.viewH {
		h = s.viewH - y
	}
	if w <= 0 || h <= 0 {
		return
	}
	fc := frameCell{str: string(ch), style: style, width: 1}
	for row := y; row < y+h; row++ {
		off := row * s.viewW
		for col := x; col < x+w; col++ {
			s.cells[off+col] = fc
		}
	}
}

func (s *clientFrameSurface) Put(x, y int, str string, style tcell.Style) (string, int) {
	if x < 0 || y < 0 || x >= s.viewW || y >= s.viewH {
		return "", 0
	}
	gw := 1
	rem := ""
	cellStr := str
	if len(str) == 0 {
		cellStr = " "
	} else if !fastSingleWidthGlyph(str) {
		g := uniseg.NewGraphemes(str)
		if g.Next() {
			cellStr = g.Str()
			gw = max(1, g.Width())
			if x+gw > s.viewW {
				return "", 0
			}
			rem = str[len(cellStr):]
		}
	}
	idx := y*s.viewW + x
	if s.cells[idx].width == 0 && x > 0 {
		s.cells[idx-1] = frameCell{str: " ", style: s.fillStyle, width: 1}
	} else if s.cells[idx].width == 2 && x+1 < s.viewW {
		s.cells[idx+1] = frameCell{str: " ", style: s.fillStyle, width: 1}
	}
	s.cells[idx] = frameCell{str: cellStr, style: style, width: uint8(min(2, gw))}
	if gw == 2 && x+1 < s.viewW {
		if s.cells[idx+1].width == 2 && x+2 < s.viewW {
			s.cells[idx+2] = frameCell{str: " ", style: s.fillStyle, width: 1}
		}
		s.cells[idx+1] = frameCell{width: 0}
	}
	return rem, gw
}

func (s *clientFrameSurface) Get(x, y int) (string, tcell.Style, int) {
	if x < 0 || y < 0 || x >= s.viewW || y >= s.viewH {
		return "", tcell.StyleDefault, 0
	}
	idx := y*s.viewW + x
	if idx < 0 || idx >= len(s.cells) {
		return "", tcell.StyleDefault, 0
	}
	c := s.cells[idx]
	return c.str, c.style, int(c.width)
}

func (s *clientFrameSurface) HideCursor() { s.cursorVisible = false }

func (s *clientFrameSurface) ShowCursor(x, y int) {
	if x < 0 || y < 0 || x >= s.viewW || y >= s.viewH {
		s.cursorVisible = false
		return
	}
	s.cursorVisible = true
	s.cursorX = x
	s.cursorY = y
}

func (s *clientFrameSurface) SetCursorStyle(cs tcell.CursorStyle, color ...tcell.Color) {
	s.cursorStyle = cs
	s.cursorColors = append(s.cursorColors[:0], color...)
}

func (s *clientFrameSurface) present(forceSync bool) {
	if s.client == nil || s.viewW <= 0 || s.viewH <= 0 || len(s.cells) != s.viewW*s.viewH {
		return
	}
	cellsCopy := make([]frameCell, len(s.cells))
	copy(cellsCopy, s.cells)
	var colorsCopy []tcell.Color
	if len(s.cursorColors) > 0 {
		colorsCopy = append([]tcell.Color(nil), s.cursorColors...)
	}
	snap := &frameSnapshot{
		viewW:         s.viewW,
		viewH:         s.viewH,
		clientCount:   s.groupCount,
		policyLabel:   s.policyLabel,
		fillRune:      s.fillRune,
		fillStyle:     s.fillStyle,
		marginStyle:   s.marginStyle,
		borderStyle:   s.borderStyle,
		mutedStyle:    s.mutedStyle,
		ascii:         s.ascii,
		cells:         cellsCopy,
		cursorVisible: s.cursorVisible,
		cursorX:       s.cursorX,
		cursorY:       s.cursorY,
		cursorStyle:   s.cursorStyle,
		cursorColors:  colorsCopy,
		imeAnchor:     s.imeAnchor,
	}
	if s.client.asyncRender {
		s.client.enqueueFrame(snap, forceSync)
		return
	}
	renderSnapshotToScreen(s.client.screen, snap, forceSync)
}

func (s *clientFrameSurface) Show() { s.present(false) }
func (s *clientFrameSurface) Sync() { s.present(true) }
