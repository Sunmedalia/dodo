package termctrl

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/terminal"
)

// EncodeCellColor packs a terminal.CellColor into appport's uint32 tagged color format.
func EncodeCellColor(c terminal.CellColor) uint32 {
	switch c.Kind {
	case terminal.CellColorIndexed:
		return appport.TermColorIndexed | uint32(c.Index)
	case terminal.CellColorRGB:
		return appport.TermColorTrueColor | (uint32(c.R) << 16) | (uint32(c.G) << 8) | uint32(c.B)
	default:
		return appport.TermColorDefault
	}
}

// EncodeCellAttrs converts terminal.CellAttr bitflags into appport.TermAttr* bitflags.
func EncodeCellAttrs(a terminal.CellAttr) uint16 {
	var out uint16
	if a&terminal.CellAttrBold != 0 {
		out |= appport.TermAttrBold
	}
	if a&terminal.CellAttrFaint != 0 {
		out |= appport.TermAttrDim
	}
	if a&terminal.CellAttrItalic != 0 {
		out |= appport.TermAttrItalic
	}
	if a&terminal.CellAttrBlink != 0 {
		out |= appport.TermAttrBlink
	}
	if a&terminal.CellAttrReverse != 0 {
		out |= appport.TermAttrReverse
	}
	if a&terminal.CellAttrStrikethrough != 0 {
		out |= appport.TermAttrStrike
	}
	switch {
	case a&terminal.CellAttrCurlyUnderline != 0:
		out |= appport.TermAttrCurlyUnderline
	case a&terminal.CellAttrDoubleUnderline != 0:
		out |= appport.TermAttrDoubleUnderline
	case a&terminal.CellAttrDottedUnderline != 0:
		out |= appport.TermAttrDottedUnderline
	case a&terminal.CellAttrDashedUnderline != 0:
		out |= appport.TermAttrDashedUnderline
	case a&terminal.CellAttrUnderline != 0:
		out |= appport.TermAttrUnderline
	}
	if a&terminal.CellAttrConceal != 0 {
		out |= appport.TermAttrConceal
	}
	return out
}

// EncodeTerminalModes converts terminal.ModeSnapshot into appport.TerminalModes.
func EncodeTerminalModes(m terminal.ModeSnapshot) appport.TerminalModes {
	return appport.TerminalModes{
		AltScreen:      m.AltScreen,
		BracketedPaste: m.BracketedPaste,
		MouseMode:      m.MouseMode,
		MouseSGR:       m.MouseSGR,
		FocusEvents:    m.FocusEvents,
		CursorHidden:   m.CursorHidden,
		CursorShape:    uint8(m.CursorShape),
	}
}

// EncodeViewportRows converts a flat row-major cell grid of width x numRows into
// run-length encoded appport.TerminalDirtyRow entries with row indices starting
// at startY. Consecutive cells sharing identical (FG, BG, Attrs, URL) are merged
// into a single TerminalRun, wide-glyph continuation cells are skipped cleanly,
// and trailing unstyled spaces are trimmed.
func EncodeViewportRows(cells []terminal.SnapshotCell, width, numRows, startY int) []appport.TerminalDirtyRow {
	if width <= 0 || numRows <= 0 {
		return nil
	}
	rows := make([]appport.TerminalDirtyRow, numRows)
	var textBuf strings.Builder
	for r := 0; r < numRows; r++ {
		rowOff := r * width
		var runs []appport.TerminalRun
		hasCur := false
		var curFG, curBG uint32
		var curAttrs uint16
		var curURL, curLinkID string
		textBuf.Reset()

		flushRun := func() {
			if !hasCur || textBuf.Len() == 0 {
				return
			}
			runs = append(runs, appport.TerminalRun{
				Text:   textBuf.String(),
				FG:     curFG,
				BG:     curBG,
				Attrs:  curAttrs,
				URL:    curURL,
				LinkID: curLinkID,
			})
			textBuf.Reset()
			hasCur = false
		}

		skipCols := 0
		for col := 0; col < width; col++ {
			if skipCols > 0 {
				skipCols--
				continue
			}
			idx := rowOff + col
			var cell terminal.SnapshotCell
			if idx < len(cells) {
				cell = cells[idx]
			}
			ch := cell.Content
			var fg, bg uint32
			var attrs uint16
			var url, linkID string
			if cell.Width == 0 {
				ch = " "
			} else {
				if ch == "" {
					ch = " "
				}
				if cell.Width > 1 {
					skipCols = cell.Width - 1
				}
				fg = EncodeCellColor(cell.Style.Fg)
				bg = EncodeCellColor(cell.Style.Bg)
				attrs = EncodeCellAttrs(cell.Style.Attrs)
				url = cell.LinkURL
				linkID = cell.LinkID
			}
			if hasCur && fg == curFG && bg == curBG && attrs == curAttrs && url == curURL && linkID == curLinkID {
				textBuf.WriteString(ch)
				continue
			}
			flushRun()
			curFG, curBG, curAttrs, curURL, curLinkID = fg, bg, attrs, url, linkID
			textBuf.WriteString(ch)
			hasCur = true
		}
		flushRun()

		// Trim trailing default-styled spaces to keep frames compact on wire.
		for len(runs) > 0 {
			last := &runs[len(runs)-1]
			if last.FG != appport.TermColorDefault || last.BG != appport.TermColorDefault || last.Attrs != 0 || last.URL != "" || last.LinkID != "" {
				break
			}
			trimmed := strings.TrimRight(last.Text, " ")
			if trimmed == "" {
				runs = runs[:len(runs)-1]
				continue
			}
			last.Text = trimmed
			break
		}
		if len(runs) == 0 {
			runs = nil
		}
		rows[r] = appport.TerminalDirtyRow{
			Y:    startY + r,
			Runs: runs,
		}
	}
	return rows
}
