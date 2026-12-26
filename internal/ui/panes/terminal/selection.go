package terminal

import (
	"strings"
	"unicode/utf8"
)

type selMode uint8

const (
	selNone selMode = iota
	selChar
	selLine
	selBlock
)

// osc8Span identifies a contiguous OSC 8 hyperlink column span on one row.
type osc8Span struct {
	url      string
	linkID   string
	startCol int
	endCol   int
}

// rowPlainText builds a right-trimmed plain UTF-8 string for absRow along with
// byte-offset-to-column and column-to-byte-offset lookup tables.
func (b *rowBuffer) rowPlainText(absRow, fallbackW int) (line string, colOfByte []int, byteOfCol []int) {
	row := b.rowAt(absRow)
	w := b.width
	if w <= 0 {
		w = fallbackW
	}
	if row == nil || w <= 0 {
		return "", nil, nil
	}
	cells := row.ensureTheme(w, b.lastTheme)
	if len(cells) == 0 {
		return "", nil, nil
	}

	lastNonSpace := -1
	for i := len(cells) - 1; i >= 0; i-- {
		if cells[i].width == 0 {
			continue
		}
		if cells[i].mainc != ' ' || len(cells[i].comb) > 0 {
			lastNonSpace = i
			break
		}
	}
	if lastNonSpace < 0 {
		return "", nil, nil
	}

	var sb strings.Builder
	byteOfCol = make([]int, len(cells))
	for col := 0; col <= lastNonSpace; col++ {
		c := cells[col]
		if c.width == 0 {
			continue
		}
		startByte := sb.Len()
		byteOfCol[col] = startByte
		ch := c.mainc
		if ch == 0 {
			ch = ' '
		}
		sb.WriteRune(ch)
		for _, comb := range c.comb {
			sb.WriteRune(comb)
		}
		nBytes := sb.Len() - startByte
		for k := 0; k < nBytes; k++ {
			colOfByte = append(colOfByte, col)
		}
		if c.width == 2 && col+1 < len(cells) {
			byteOfCol[col+1] = startByte
		}
	}
	endByte := sb.Len()
	tailStart := lastNonSpace + 1
	if cells[lastNonSpace].width == 2 && tailStart < len(cells) {
		tailStart++
	}
	for col := tailStart; col < len(cells); col++ {
		byteOfCol[col] = endByte
	}
	return sb.String(), colOfByte, byteOfCol
}

// extractSelection extracts plain text across [anchor..cursor] in absolute rows.
func (b *rowBuffer) extractSelection(mode selMode, anchorRow, anchorCol, curRow, curCol, fallbackW int) string {
	if mode == selNone {
		return ""
	}
	r0, c0 := anchorRow, anchorCol
	r1, c1 := curRow, curCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	w := b.width
	if w <= 0 {
		w = fallbackW
	}
	if w <= 0 {
		return ""
	}

	var lines []string
	for r := r0; r <= r1; r++ {
		row := b.rowAt(r)
		if row == nil {
			lines = append(lines, "")
			continue
		}
		cells := row.ensureTheme(w, b.lastTheme)
		lo, hi := 0, len(cells)-1
		switch mode {
		case selLine:
			// full line
		case selBlock:
			lo, hi = anchorCol, curCol
			if lo > hi {
				lo, hi = hi, lo
			}
		default: // selChar
			if r == r0 {
				lo = c0
			}
			if r == r1 {
				hi = c1
			}
		}
		if lo < 0 {
			lo = 0
		}
		if hi >= len(cells) {
			hi = len(cells) - 1
		}
		if lo > hi {
			lines = append(lines, "")
			continue
		}
		// Include leading cell if lo lands on a wide glyph's continuation cell.
		if cells[lo].width == 0 && lo > 0 {
			lo--
		}
		var sb strings.Builder
		for col := lo; col <= hi; col++ {
			c := cells[col]
			if c.width == 0 {
				continue
			}
			ch := c.mainc
			if ch == 0 {
				ch = ' '
			}
			sb.WriteRune(ch)
			for _, comb := range c.comb {
				sb.WriteRune(comb)
			}
		}
		lines = append(lines, strings.TrimRight(sb.String(), " "))
	}
	return strings.Join(lines, "\n")
}

// rowOSC8Links extracts contiguous OSC 8 hyperlink spans from a row's cells.
func (b *rowBuffer) rowOSC8Links(absRow, fallbackW int) []osc8Span {
	row := b.rowAt(absRow)
	w := b.width
	if w <= 0 {
		w = fallbackW
	}
	if row == nil || w <= 0 {
		return nil
	}
	cells := row.ensureTheme(w, b.lastTheme)
	var out []osc8Span
	for col := 0; col < len(cells); {
		u := cells[col].url
		if u == "" {
			col++
			continue
		}
		lid := cells[col].linkID
		start := col
		for col < len(cells) && cells[col].url == u && cells[col].linkID == lid {
			col++
		}
		out = append(out, osc8Span{
			url:      u,
			linkID:   lid,
			startCol: start,
			endCol:   col,
		})
	}
	return out
}

// runeCountToByteOffset returns the byte index of the rIdx-th rune in s.
func runeCountToByteOffset(s string, rIdx int) int {
	if rIdx <= 0 {
		return 0
	}
	i := 0
	for off := range s {
		if i == rIdx {
			return off
		}
		i++
	}
	return len(s)
}

// byteOffsetToRuneIndex returns the rune index at byte offset pos in s.
func byteOffsetToRuneIndex(s string, pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos > len(s) {
		pos = len(s)
	}
	return utf8.RuneCountInString(s[:pos])
}
