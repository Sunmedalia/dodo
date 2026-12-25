package terminal

import (
	"image/color"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// CellColorKind classifies a snapshot cell color without exposing image/color
// or ultraviolet types across package boundaries.
type CellColorKind uint8

const (
	CellColorDefault CellColorKind = iota
	CellColorIndexed               // ANSI palette index 0..255 (no OSC 4 override active)
	CellColorRGB                   // Explicit 24-bit RGB (or resolved child OSC 4 override)
)

// CellColor is a comparable value-type color representation for terminal cells
// and cursor colors.
type CellColor struct {
	Kind  CellColorKind
	Index uint8
	R     uint8
	G     uint8
	B     uint8
}

// CellAttr packs SGR text attributes into a single comparable bitmask.
type CellAttr uint16

const (
	CellAttrBold CellAttr = 1 << iota
	CellAttrFaint
	CellAttrItalic
	CellAttrBlink
	CellAttrReverse
	CellAttrConceal
	CellAttrStrikethrough
	CellAttrUnderline
	CellAttrCurlyUnderline
	CellAttrDoubleUnderline
	CellAttrDottedUnderline
	CellAttrDashedUnderline
)

// CellStyle is a compact comparable representation of a VT cell's visual style.
type CellStyle struct {
	Fg    CellColor
	Bg    CellColor
	Attrs CellAttr
}

// CursorShape mirrors DECSCUSR cursor shapes without requiring callers to
// import charmbracelet/x/vt.
type CursorShape uint8

const (
	CursorShapeBlock CursorShape = iota
	CursorShapeUnderline
	CursorShapeBar
)

// SnapshotCell holds one immutable VT grid cell captured under the owning
// TerminalTab's VTMu lock.
type SnapshotCell struct {
	Content string
	Width   int
	Style   CellStyle
	LinkURL string
	LinkID  string
}

// ViewportSnapshot is a lock-free snapshot of a terminal's visible viewport,
// cursor metadata, and cell grid.
type ViewportSnapshot struct {
	Width          int
	Height         int
	ScrollbackLen  int
	AltScreen      bool
	FeedSeq        uint64
	CursorHidden   bool
	CursorX        int
	CursorY        int
	CursorShape    CursorShape
	CursorBlink    bool
	CursorExplicit bool
	CursorColor    CellColor
	Cells          []SnapshotCell
}

// HintOSC8Link records a contiguous OSC 8 hyperlink span on a single terminal row.
type HintOSC8Link struct {
	URL      string
	AbsRow   int
	StartCol int
	EndCol   int
}

// HintSnapshotRow captures plain row text, byte-to-column mapping, and OSC 8
// hyperlinks for one visible terminal row so hint scanning runs outside VTMu.
type HintSnapshotRow struct {
	AbsRow    int
	Line      string
	ColOfByte []int
	OSC8Links []HintOSC8Link
}

// CopySelectionMode mirrors Copy Mode selection shapes (char, line, block).
type CopySelectionMode uint8

const (
	CopySelectNone CopySelectionMode = iota
	CopySelectChar
	CopySelectLine
	CopySelectBlock
)

// MouseMod packs Shift/Alt/Ctrl modifiers for terminal mouse forwarding.
type MouseMod uint8

const (
	MouseModShift MouseMod = 1 << iota
	MouseModAlt
	MouseModCtrl
)

// MouseButtons packs left/right/middle mouse button state.
type MouseButtons uint8

const (
	MouseBtnLeft MouseButtons = 1 << iota
	MouseBtnRight
	MouseBtnMiddle
)

// WheelDirection identifies a mouse wheel event direction.
type WheelDirection uint8

const (
	WheelNone WheelDirection = iota
	WheelUp
	WheelDown
	WheelLeft
	WheelRight
)

func mouseModToUV(m MouseMod) uv.KeyMod {
	var out uv.KeyMod
	if m&MouseModShift != 0 {
		out |= uv.ModShift
	}
	if m&MouseModAlt != 0 {
		out |= uv.ModAlt
	}
	if m&MouseModCtrl != 0 {
		out |= uv.ModCtrl
	}
	return out
}

// ColorFromUV converts a VT cell/cursor color into a value-type CellColor,
// resolving active child OSC 4 palette overrides to explicit RGB while keeping
// non-overridden ANSI indices intact for theme palette rendering.
func ColorFromUV(c color.Color, s *Session) CellColor {
	if c == nil {
		return CellColor{}
	}
	resolveIdx := func(idx int) CellColor {
		if idx < 0 || idx > 255 {
			return CellColor{}
		}
		if s != nil && s.VT != nil && s.HasOSC4Override(idx) {
			if ic := s.VT.IndexedColor(idx); ic != nil {
				r, g, b, al := ic.RGBA()
				if al == 0 {
					return CellColor{}
				}
				return CellColor{Kind: CellColorRGB, R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8)}
			}
		}
		return CellColor{Kind: CellColorIndexed, Index: uint8(idx)}
	}
	switch v := c.(type) {
	case ansi.BasicColor:
		return resolveIdx(int(v))
	case ansi.IndexedColor:
		return resolveIdx(int(v))
	default:
		r, g, b, al := c.RGBA()
		if al == 0 {
			return CellColor{}
		}
		return CellColor{Kind: CellColorRGB, R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8)}
	}
}

// StyleFromUV converts an ultraviolet cell style into a comparable CellStyle.
func StyleFromUV(us uv.Style, s *Session) CellStyle {
	var attrs CellAttr
	if us.Attrs&uv.AttrBold != 0 {
		attrs |= CellAttrBold
	}
	if us.Attrs&uv.AttrFaint != 0 {
		attrs |= CellAttrFaint
	}
	if us.Attrs&uv.AttrItalic != 0 {
		attrs |= CellAttrItalic
	}
	if us.Attrs&uv.AttrBlink != 0 || us.Attrs&uv.AttrRapidBlink != 0 {
		attrs |= CellAttrBlink
	}
	if us.Attrs&uv.AttrReverse != 0 {
		attrs |= CellAttrReverse
	}
	if us.Attrs&uv.AttrConceal != 0 {
		attrs |= CellAttrConceal
	}
	if us.Attrs&uv.AttrStrikethrough != 0 {
		attrs |= CellAttrStrikethrough
	}
	switch us.Underline {
	case uv.UnderlineSingle:
		attrs |= CellAttrUnderline
	case uv.UnderlineDouble:
		attrs |= CellAttrUnderline | CellAttrDoubleUnderline
	case uv.UnderlineCurly:
		attrs |= CellAttrUnderline | CellAttrCurlyUnderline
	case uv.UnderlineDotted:
		attrs |= CellAttrUnderline | CellAttrDottedUnderline
	case uv.UnderlineDashed:
		attrs |= CellAttrUnderline | CellAttrDashedUnderline
	default:
		if us.Underline != uv.UnderlineNone {
			attrs |= CellAttrUnderline
		}
	}
	return CellStyle{
		Fg:    ColorFromUV(us.Fg, s),
		Bg:    ColorFromUV(us.Bg, s),
		Attrs: attrs,
	}
}

// IndexedRGB returns the standard xterm-256 RGB values for an ANSI index 0..255.
func IndexedRGB(idx uint8) (r, g, b uint8, ok bool) {
	c := ansi.IndexedColor(idx)
	rr, gg, bb, aa := c.RGBA()
	if aa == 0 {
		return 0, 0, 0, false
	}
	return uint8(rr >> 8), uint8(gg >> 8), uint8(bb >> 8), true
}

// VTGeometry returns scrollback length, emulator width/height, and cursor
// coordinates. Caller must hold the owning TerminalTab.VTMu.
func (s *Session) VTGeometry() (sbLen, width, height, curX, curY int) {
	if s == nil || s.VT == nil {
		return 0, 0, 0, 0, 0
	}
	pos := s.VT.CursorPosition()
	return s.VT.ScrollbackLen(), s.VT.Width(), s.VT.Height(), pos.X, pos.Y
}

// ScrollbackLen returns the current scrollback row count. Caller holds VTMu.
func (s *Session) ScrollbackLen() int {
	if s == nil || s.VT == nil {
		return 0
	}
	return s.VT.ScrollbackLen()
}

func (s *Session) absCellAt(sbLen, absRow, col int) *uv.Cell {
	if s == nil || s.VT == nil || absRow < 0 || col < 0 {
		return nil
	}
	if absRow < sbLen {
		return s.VT.ScrollbackCellAt(col, absRow)
	}
	row := absRow - sbLen
	if row < 0 || row >= s.VT.Height() {
		return nil
	}
	return s.VT.CellAt(col, row)
}

// AbsCellHyperlink returns any OSC 8 hyperlink URL at (absRow, col). Caller holds VTMu.
func (s *Session) AbsCellHyperlink(sbLen, absRow, col int) string {
	cell := s.absCellAt(sbLen, absRow, col)
	if cell == nil {
		return ""
	}
	return cell.Link.URL
}

// SnapshotViewport optionally resizes the emulator, clamps scroll, and captures
// the visible grid + cursor metadata into cellsBuf (reusing capacity when large
// enough). Caller must hold the owning TerminalTab.VTMu.
func (s *Session) SnapshotViewport(width, height, scroll int, allowResize bool, cellsBuf []SnapshotCell) (ViewportSnapshot, int) {
	if s == nil || s.VT == nil || width <= 0 || height <= 0 {
		return ViewportSnapshot{}, 0
	}
	if allowResize && (s.VT.Width() != width || s.VT.Height() != height) {
		_ = s.Resize(width, height)
	}
	sbLen := s.VT.ScrollbackLen()
	if s.AltScreen {
		scroll = 0
		sbLen = 0
	} else if scroll > sbLen {
		scroll = sbLen
	}
	if scroll < 0 {
		scroll = 0
	}
	topAbs := sbLen - scroll

	need := width * height
	if cap(cellsBuf) < need {
		cellsBuf = make([]SnapshotCell, need)
	} else {
		cellsBuf = cellsBuf[:need]
	}

	var styleCache [4]struct {
		uv    uv.Style
		cs    CellStyle
		valid bool
	}
	styleCacheNext := 0

	for row := 0; row < height; row++ {
		rowOff := row * width
		absRow := topAbs + row
		for col := 0; col < width; col++ {
			var cell *uv.Cell
			if absRow < sbLen {
				cell = s.VT.ScrollbackCellAt(col, absRow)
			} else {
				cell = s.VT.CellAt(col, absRow-sbLen)
			}
			if cell == nil || cell.Width == 0 {
				cellsBuf[rowOff+col] = SnapshotCell{}
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			var cs CellStyle
			hit := false
			for ci := range styleCache {
				if styleCache[ci].valid && cell.Style.Equal(&styleCache[ci].uv) {
					cs = styleCache[ci].cs
					hit = true
					break
				}
			}
			if !hit {
				cs = StyleFromUV(cell.Style, s)
				styleCache[styleCacheNext].uv = cell.Style
				styleCache[styleCacheNext].cs = cs
				styleCache[styleCacheNext].valid = true
				styleCacheNext = (styleCacheNext + 1) % len(styleCache)
			}
			var linkID string
			if cell.Link.URL != "" {
				linkID = ParseOSC8ID(cell.Link.Params)
			}
			cellsBuf[rowOff+col] = SnapshotCell{
				Content: ch,
				Width:   cell.Width,
				Style:   cs,
				LinkURL: cell.Link.URL,
				LinkID:  linkID,
			}
		}
	}

	pos := s.VT.CursorPosition()
	hidden := s.CursorHidden()
	var shape CursorShape
	var blink, explicit bool
	var curColor CellColor
	if !hidden {
		vtStyle, bl, exp := s.CursorStyleState()
		switch vtStyle {
		case vt.CursorUnderline:
			shape = CursorShapeUnderline
		case vt.CursorBar:
			shape = CursorShapeBar
		default:
			shape = CursorShapeBlock
		}
		blink = bl
		explicit = exp
		curColor = ColorFromUV(s.VT.CursorColor(), s)
	}

	return ViewportSnapshot{
		Width:          width,
		Height:         height,
		ScrollbackLen:  sbLen,
		AltScreen:      s.AltScreen,
		FeedSeq:        s.CurrentFeedSeq(),
		CursorHidden:   hidden,
		CursorX:        pos.X,
		CursorY:        pos.Y,
		CursorShape:    shape,
		CursorBlink:    blink,
		CursorExplicit: explicit,
		CursorColor:    curColor,
		Cells:          cellsBuf,
	}, scroll
}

// RowText returns trimmed plain text and per-byte/per-column mappings for
// absRow across columns [0, w). Caller holds VTMu.
func (s *Session) RowText(sbLen, absRow, w int) (text string, colOfByte []int, byteOfCol []int) {
	if w <= 0 {
		return "", nil, []int{0}
	}
	var b strings.Builder
	byteOfCol = make([]int, w+1)
	lastNonSpace := 0
	for col := 0; col < w; col++ {
		byteOfCol[col] = b.Len()
		cell := s.absCellAt(sbLen, absRow, col)
		if cell != nil && cell.Width == 0 {
			continue
		}
		ch := " "
		if cell != nil && cell.Content != "" {
			ch = cell.Content
		}
		for range len(ch) {
			colOfByte = append(colOfByte, col)
		}
		b.WriteString(ch)
		if ch != " " {
			lastNonSpace = b.Len()
		}
	}
	byteOfCol[w] = b.Len()
	full := b.String()
	return full[:lastNonSpace], colOfByte, byteOfCol
}

// ExtractCopySelection extracts plain text for a Copy Mode char/line/block
// selection. Caller holds VTMu.
func (s *Session) ExtractCopySelection(mode CopySelectionMode, sbLen, w, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol int) string {
	if mode == CopySelectNone || s == nil || w <= 0 {
		return ""
	}
	r0, c0 := anchorAbsRow, anchorCol
	r1, c1 := cursorAbsRow, cursorCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	blo, bhi := anchorCol, cursorCol
	if blo > bhi {
		blo, bhi = bhi, blo
	}
	var lines []string
	for r := r0; r <= r1; r++ {
		startC, endC := 0, w-1
		switch mode {
		case CopySelectLine:
			startC, endC = 0, w-1
		case CopySelectBlock:
			startC, endC = blo, min(bhi, w-1)
		default:
			if r == r0 {
				startC = c0
			}
			if r == r1 {
				endC = min(c1, w-1)
			}
		}
		var b strings.Builder
		for c := startC; c <= endC; c++ {
			cell := s.absCellAt(sbLen, r, c)
			if cell != nil && cell.Width == 0 {
				continue
			}
			if cell == nil || cell.Content == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(cell.Content)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

// ExtractViewportSelection extracts text from a mouse drag selection bounded by
// viewport rectangle (rectX, rectY, rectW, rectH) and ordered screen coordinates
// (sx, sy) -> (ex, ey), preserving soft-wrapped line continuations. Caller holds VTMu.
func (s *Session) ExtractViewportSelection(rectX, rectY, rectW, rectH, sx, sy, ex, ey, scroll int) (string, bool) {
	if s == nil || s.VT == nil || rectW <= 0 || rectH <= 0 {
		return "", false
	}
	sbLen := s.VT.ScrollbackLen()
	if s.AltScreen {
		scroll = 0
		sbLen = 0
	} else if scroll > sbLen {
		scroll = sbLen
	}
	if scroll < 0 {
		scroll = 0
	}

	var out strings.Builder
	for y := sy; y <= ey; y++ {
		if y < rectY || y >= rectY+rectH {
			continue
		}
		startCol := 0
		endCol := rectW - 1
		if y == sy {
			startCol = max(0, sx-rectX)
		}
		if y == ey {
			endCol = min(rectW-1, ex-rectX)
		}
		rowIdx := y - rectY

		cellAt := func(col int) *uv.Cell {
			if scroll > 0 {
				sbRow := sbLen - scroll + rowIdx
				if sbRow < sbLen {
					return s.VT.ScrollbackCellAt(col, sbRow)
				}
				return s.VT.CellAt(col, sbRow-sbLen)
			}
			return s.VT.CellAt(col, rowIdx)
		}

		if startCol > 0 {
			if c := cellAt(startCol); c != nil && c.Width == 0 {
				if prev := cellAt(startCol - 1); prev != nil && prev.Width == 2 {
					startCol--
				}
			}
		}

		var line strings.Builder
		lastNonBlankEnd := 0
		for col := startCol; col <= endCol; col++ {
			cell := cellAt(col)
			if cell == nil {
				line.WriteByte(' ')
				continue
			}
			if cell.Width == 0 {
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			line.WriteString(ch)
			if strings.TrimSpace(ch) != "" {
				lastNonBlankEnd = col + max(1, cell.Width)
			}
		}

		softWrapped := y < ey && endCol == rectW-1 && lastNonBlankEnd >= rectW
		rowStr := line.String()
		if !softWrapped {
			rowStr = strings.TrimRight(rowStr, " ")
		}
		out.WriteString(rowStr)
		if y < ey && !softWrapped {
			out.WriteByte('\n')
		}
	}
	return out.String(), true
}

// SnapshotHintRows captures visible terminal rows and their OSC 8 hyperlinks so
// URL/path regex matching and os.Stat checks can execute outside VTMu.
// Caller holds VTMu.
func (s *Session) SnapshotHintRows(scroll int) []HintSnapshotRow {
	if s == nil || s.VT == nil {
		return nil
	}
	sbLen := s.VT.ScrollbackLen()
	vtW := max(1, s.VT.Width())
	vtH := max(1, s.VT.Height())
	topAbs := max(0, sbLen-scroll)

	rows := make([]HintSnapshotRow, 0, vtH)
	for row := 0; row < vtH; row++ {
		absRow := topAbs + row
		var osc8 []HintOSC8Link
		for col := 0; col < vtW; {
			cell := s.absCellAt(sbLen, absRow, col)
			if cell != nil && cell.Link.URL != "" {
				linkURL := cell.Link.URL
				sc := col
				for col < vtW {
					c2 := s.absCellAt(sbLen, absRow, col)
					if c2 == nil || c2.Link.URL != linkURL {
						break
					}
					col++
				}
				osc8 = append(osc8, HintOSC8Link{
					URL:      linkURL,
					AbsRow:   absRow,
					StartCol: sc,
					EndCol:   col,
				})
				continue
			}
			col++
		}
		line, colOfByte, _ := s.RowText(sbLen, absRow, vtW)
		rows = append(rows, HintSnapshotRow{
			AbsRow:    absRow,
			Line:      line,
			ColOfByte: colOfByte,
			OSC8Links: osc8,
		})
	}
	return rows
}

// ForwardMouse translates button transitions / drag / hover events into VT
// mouse reporting sequences when DEC mouse reporting is enabled. Caller holds VTMu.
func (s *Session) ForwardMouse(relX, relY int, btns, prevBtns MouseButtons, mods MouseMod) bool {
	if s == nil || !s.MouseReporting {
		return false
	}
	uvMod := mouseModToUV(mods)
	btnMap := []struct {
		mask MouseButtons
		btn  uv.MouseButton
	}{
		{MouseBtnLeft, uv.MouseLeft},
		{MouseBtnRight, uv.MouseRight},
		{MouseBtnMiddle, uv.MouseMiddle},
	}

	sentEdge := false
	for _, bm := range btnMap {
		wasDown := prevBtns&bm.mask != 0
		isDown := btns&bm.mask != 0
		if isDown && !wasDown {
			s.Mouse(uv.MouseClickEvent{X: relX, Y: relY, Button: bm.btn, Mod: uvMod})
			sentEdge = true
		} else if !isDown && wasDown {
			s.Mouse(uv.MouseReleaseEvent{X: relX, Y: relY, Button: bm.btn, Mod: uvMod})
			sentEdge = true
		}
	}
	if !sentEdge {
		heldBtn := uv.MouseNone
		switch {
		case btns&MouseBtnLeft != 0:
			heldBtn = uv.MouseLeft
		case btns&MouseBtnRight != 0:
			heldBtn = uv.MouseRight
		case btns&MouseBtnMiddle != 0:
			heldBtn = uv.MouseMiddle
		}
		s.Mouse(uv.MouseMotionEvent{X: relX, Y: relY, Button: heldBtn, Mod: uvMod})
	}
	return true
}

// ForwardWheel forwards a mouse wheel event to the PTY when mouse reporting is
// enabled. Caller holds VTMu.
func (s *Session) ForwardWheel(relX, relY int, dir WheelDirection, mods MouseMod) bool {
	if s == nil || !s.MouseReporting {
		return false
	}
	var btn uv.MouseButton
	switch dir {
	case WheelUp:
		btn = uv.MouseWheelUp
	case WheelDown:
		btn = uv.MouseWheelDown
	case WheelLeft:
		btn = uv.MouseWheelLeft
	case WheelRight:
		btn = uv.MouseWheelRight
	default:
		return false
	}
	s.Mouse(uv.MouseWheelEvent{
		X:      relX,
		Y:      relY,
		Button: btn,
		Mod:    mouseModToUV(mods),
	})
	return true
}

// SendAltScroll translates a wheel delta into Up/Down arrow keys when the
// terminal is in alternate screen with DEC ?1007 AltScroll enabled. Caller holds VTMu.
func (s *Session) SendAltScroll(delta int) {
	if s == nil || !s.AltScreen || !s.AltScroll || delta == 0 {
		return
	}
	key := uv.KeyUp
	if delta > 0 {
		key = uv.KeyDown
	}
	for range 3 {
		s.Key(uv.Key{Code: key})
	}
}
