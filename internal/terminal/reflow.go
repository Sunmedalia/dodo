package terminal

import (
	"fmt"

	uv "github.com/charmbracelet/ultraviolet"
)

type reflowPhysicalRow struct {
	cells   []uv.Cell // logical non-zero-width cells in display order
	colLen  int       // display column span up to last non-blank cell
	wrapped bool      // true when this physical row soft-wrapped into the next row
}

type reflowLogicalLine struct {
	cells []uv.Cell
}

func isBlankCell(c *uv.Cell) bool {
	if c == nil {
		return true
	}
	if c.Width == 0 {
		return false
	}
	return (c.Content == "" || c.Content == " ") && c.Style.IsZero() && c.Link.URL == ""
}

func extractPhysicalRowFromSlice(line uv.Line, maxCols int) reflowPhysicalRow {
	limit := min(len(line), maxCols)
	lastNonBlankCol := 0
	for col := 0; col < limit; {
		c := line[col]
		if c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		if !isBlankCell(&c) {
			lastNonBlankCol = col + w
		}
		col += w
	}
	if lastNonBlankCol == 0 {
		return reflowPhysicalRow{}
	}
	cells := make([]uv.Cell, 0, lastNonBlankCol)
	for col := 0; col < lastNonBlankCol && col < limit; {
		c := line[col]
		if c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		cellCopy := c
		if cellCopy.Content == "" {
			cellCopy.Content = " "
		}
		cellCopy.Width = w
		cells = append(cells, cellCopy)
		col += w
	}
	return reflowPhysicalRow{cells: cells, colLen: lastNonBlankCol}
}

func extractPhysicalRowFromScreen(s *Session, row, oldW int) reflowPhysicalRow {
	lastNonBlankCol := 0
	for col := 0; col < oldW; {
		c := s.VT.CellAt(col, row)
		if c == nil {
			col++
			continue
		}
		if c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		if !isBlankCell(c) {
			lastNonBlankCol = col + w
		}
		col += w
	}
	if lastNonBlankCol == 0 {
		return reflowPhysicalRow{}
	}
	cells := make([]uv.Cell, 0, lastNonBlankCol)
	for col := 0; col < lastNonBlankCol; {
		c := s.VT.CellAt(col, row)
		if c == nil {
			cells = append(cells, uv.Cell{Content: " ", Width: 1})
			col++
			continue
		}
		if c.Width == 0 {
			col++
			continue
		}
		w := max(1, c.Width)
		cellCopy := *c
		if cellCopy.Content == "" {
			cellCopy.Content = " "
		}
		cellCopy.Width = w
		cells = append(cells, cellCopy)
		col += w
	}
	return reflowPhysicalRow{cells: cells, colLen: lastNonBlankCol}
}

// reflowPrimaryScreen performs bidirectional soft-wrap reflow across scrollback
// and the active primary screen when terminal width or height changes, preserving
// cell styles, OSC 8 hyperlinks, wide CJK graphemes, and cursor position.
// Alternate screen buffers (full-screen TUIs) are never reflowed.
func (s *Session) reflowPrimaryScreen(oldW, oldH, newW, newH int) {
	if s == nil || s.VT == nil || oldW <= 0 || oldH <= 0 || newW <= 0 || newH <= 0 {
		return
	}
	if s.AltScreenActive() {
		s.VT.Resize(newW, newH)
		return
	}

	curPos := s.VT.CursorPosition()
	curX := max(0, min(curPos.X, oldW-1))
	curY := max(0, min(curPos.Y, oldH-1))

	// 1. Collect scrollback + active rows up to max(cursorRow, lastNonEmptyRow).
	sb := s.VT.Scrollback()
	sbRaw := sb.Lines()
	sbLen := len(sbRaw)

	activeRows := make([]reflowPhysicalRow, oldH)
	lastActiveUsed := curY
	for y := 0; y < oldH; y++ {
		activeRows[y] = extractPhysicalRowFromScreen(s, y, oldW)
		if activeRows[y].colLen > 0 && y > lastActiveUsed {
			lastActiveUsed = y
		}
	}

	totalPhys := sbLen + lastActiveUsed + 1
	phys := make([]reflowPhysicalRow, 0, totalPhys)
	for i := 0; i < sbLen; i++ {
		phys = append(phys, extractPhysicalRowFromSlice(sbRaw[i], oldW))
	}
	for y := 0; y <= lastActiveUsed; y++ {
		phys = append(phys, activeRows[y])
	}
	curAbsRow := sbLen + curY

	// 2. Infer soft-wrap boundaries: a row soft-wrapped into row+1 when it filled
	// oldW (or oldW-1 before a leading wide char on row+1) and row+1 is non-empty.
	for i := 0; i+1 < len(phys); i++ {
		next := phys[i+1]
		if next.colLen == 0 {
			continue
		}
		if phys[i].colLen >= oldW {
			phys[i].wrapped = true
		} else if phys[i].colLen == oldW-1 && len(next.cells) > 0 && next.cells[0].Width == 2 {
			phys[i].wrapped = true
		}
	}

	// 3. Merge soft-wrapped physical rows into logical lines while tracking cursor.
	var logical []reflowLogicalLine
	curLogLine := 0
	curLogCellIdx := 0
	curFound := false

	for i := 0; i < len(phys); {
		var merged []uv.Cell
		logIdx := len(logical)
		for {
			row := phys[i]
			baseCellIdx := len(merged)
			if i == curAbsRow && !curFound {
				// Map curX column offset in this physical row to logical cell offset.
				col := 0
				cellOff := 0
				for _, c := range row.cells {
					if col >= curX {
						break
					}
					col += max(1, c.Width)
					cellOff++
				}
				curLogLine = logIdx
				curLogCellIdx = baseCellIdx + cellOff
				curFound = true
			}
			merged = append(merged, row.cells...)
			wrapped := row.wrapped
			i++
			if !wrapped || i >= len(phys) {
				break
			}
		}
		logical = append(logical, reflowLogicalLine{cells: merged})
	}
	if !curFound {
		curLogLine = max(0, len(logical)-1)
		if len(logical) > 0 {
			curLogCellIdx = len(logical[curLogLine].cells)
		}
	}

	// 4. Re-wrap every logical line to newW, tracking new cursor physical coordinates.
	var reflowed []uv.Line
	newCurAbsRow := 0
	newCurCol := 0
	curMapped := false

	for li, ll := range logical {
		if len(ll.cells) == 0 {
			if li == curLogLine && !curMapped {
				newCurAbsRow = len(reflowed)
				newCurCol = 0
				curMapped = true
			}
			reflowed = append(reflowed, nil)
			continue
		}
		curLine := make(uv.Line, 0, min(len(ll.cells), newW))
		col := 0
		for ci, cell := range ll.cells {
			cw := max(1, cell.Width)
			if cw > newW {
				cw = 1
				cell.Width = 1
			}
			if col > 0 && col+cw > newW {
				reflowed = append(reflowed, curLine)
				curLine = make(uv.Line, 0, min(len(ll.cells)-ci, newW))
				col = 0
			}
			if li == curLogLine && ci == curLogCellIdx && !curMapped {
				newCurAbsRow = len(reflowed)
				newCurCol = col
				curMapped = true
			}
			curLine = append(curLine, cell)
			if cw == 2 {
				curLine = append(curLine, uv.Cell{Width: 0})
			}
			col += cw
		}
		if li == curLogLine && !curMapped {
			if col >= newW {
				// Cursor sits at start of next wrapped line when logical line ended flush.
				reflowed = append(reflowed, curLine)
				curLine = nil
				col = 0
			}
			newCurAbsRow = len(reflowed)
			newCurCol = col
			curMapped = true
		}
		reflowed = append(reflowed, curLine)
	}

	// 5. Partition reflowed rows into scrollback (top) and visible primary screen (bottom).
	visibleStart := 0
	if len(reflowed) > newH {
		visibleStart = len(reflowed) - newH
	}
	if newCurAbsRow < visibleStart {
		visibleStart = newCurAbsRow
	}
	sbStart := 0
	if s.scrollbackSize > 0 && visibleStart > s.scrollbackSize {
		sbStart = visibleStart - s.scrollbackSize
	} else if s.scrollbackSize <= 0 {
		sbStart = visibleStart
	}

	// 6. Resize VT and rebuild scrollback + active screen cleanly in one pass.
	s.VT.Resize(newW, newH)
	s.VT.Scrollback().Clear()
	for i := sbStart; i < visibleStart; i++ {
		s.VT.Scrollback().Push(reflowed[i])
	}

	blank := uv.Cell{Content: " ", Width: 1}
	for y := 0; y < newH; y++ {
		srcIdx := visibleStart + y
		var line uv.Line
		if srcIdx < len(reflowed) {
			line = reflowed[srcIdx]
		}
		for x := 0; x < newW; x++ {
			if x < len(line) {
				if line[x].Width == 0 {
					continue
				}
				c := line[x]
				s.VT.SetCell(x, y, &c)
				if c.Width == 2 {
					x++
				}
			} else {
				s.VT.SetCell(x, y, &blank)
			}
		}
	}

	newCurY := max(0, min(newCurAbsRow-visibleStart, newH-1))
	newCurX := max(0, min(newCurCol, newW-1))
	_, _ = s.VT.Write([]byte(fmt.Sprintf("\x1b[%d;%dH", newCurY+1, newCurX+1)))
}
