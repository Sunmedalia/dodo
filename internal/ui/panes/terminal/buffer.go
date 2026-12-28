package terminal

import (
	"slices"

	"dodo/internal/appport"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// termCell is one expanded display cell in the local styled row buffer.
// Width is 1 for normal cells, 2 for the leading cell of a wide CJK/emoji
// grapheme, and 0 for the trailing continuation cell of a wide glyph.
type termCell struct {
	mainc  rune
	comb   []rune
	width  int
	style  tcell.Style
	url    string
	linkID string
}

// styledRow stores both the compact TerminalRun wire representation (for fast
// re-decoding on theme switches) and the expanded cell slice for O(1) rendering
// and selection/copy operations.
type styledRow struct {
	runs    []appport.TerminalRun
	cells   []termCell
	baseFG  tcell.Color
	baseBG  tcell.Color
	themeFP uint64
	width   int
	valid   bool
}

// rowBuffer maintains the 60fps dirty-row live viewport grid alongside an
// on-demand cache of fetched scrollback rows indexed by absolute row number
// [0, sbLen + liveHeight).
type rowBuffer struct {
	width           int
	height          int
	sbLen           int
	totalRows       int
	cwd             string
	liveRows        []styledRow
	sbRows          map[int]*styledRow
	promptRows      []int
	sbStale         bool
	lastLiveFeedSeq uint64
	lastTheme       theme.Theme
	hasLiveData     bool
}

func newRowBuffer() *rowBuffer {
	return &rowBuffer{
		sbRows:    make(map[int]*styledRow),
		lastTheme: theme.DarkTheme(),
	}
}

func resolveThemeBaseColors(th theme.Theme) (fg, bg tcell.Color) {
	if th.Name == "" && th.Fingerprint == 0 {
		th = theme.DarkTheme()
	}
	return th.TextPrimary, th.Surface0
}

func cloneRuns(runs []appport.TerminalRun) []appport.TerminalRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]appport.TerminalRun, len(runs))
	copy(out, runs)
	return out
}

func sanitizeRunGrapheme(str string, gw int) (string, int) {
	for _, r := range str {
		if r < 0x20 || r == 0x7f {
			return " ", 1
		}
	}
	if gw < 0 {
		gw = 0
	}
	if gw > 2 {
		gw = 2
	}
	return str, gw
}

func expandRuns(runs []appport.TerminalRun, width int, th theme.Theme) []termCell {
	if width <= 0 {
		return nil
	}
	baseFG, baseBG := resolveThemeBaseColors(th)
	baseStyle := tcell.StyleDefault.Foreground(baseFG).Background(baseBG)
	cells := make([]termCell, width)
	blank := termCell{mainc: ' ', width: 1, style: baseStyle}
	for i := range cells {
		cells[i] = blank
	}

	col := 0
	for _, run := range runs {
		if col >= width {
			break
		}
		if run.Text == "" {
			continue
		}
		fg := theme.DecodeTermColorWithTheme(run.FG, baseFG, th)
		bg := theme.DecodeTermColorWithTheme(run.BG, baseBG, th)
		attrs := run.Attrs
		if attrs&theme.TermAttrReverse != 0 && !th.NoColor {
			if fg.IsRGB() && bg.IsRGB() {
				if theme.ColorLuminanceDiff(fg, bg) < 40 {
					fg, bg = baseBG, baseFG
				} else {
					fg, bg = bg, fg
				}
				attrs &^= theme.TermAttrReverse
			} else if th.Surface0 == tcell.ColorDefault && fg.IsRGB() && th.ReferenceBG.IsRGB() && theme.ColorLuminanceDiff(fg, th.ReferenceBG) < 40 {
				fg, bg = th.ReferenceBG, baseFG
				attrs &^= theme.TermAttrReverse
			}
		}
		concealed := attrs&theme.TermAttrConceal != 0
		if concealed && bg.IsRGB() {
			fg = bg
		} else if concealed && !th.NoColor && th.ReferenceBG.IsRGB() {
			fg = th.ReferenceBG
		}
		st := theme.ApplyTermAttrs(tcell.StyleDefault.Foreground(fg).Background(bg), attrs)
		if run.URL != "" {
			st = st.Url(run.URL)
			if run.LinkID != "" {
				st = st.UrlId(run.LinkID)
			}
		}

		if isPrintableASCII(run.Text) {
			for i := 0; i < len(run.Text) && col < width; i++ {
				ch := rune(run.Text[i])
				if concealed && (th.NoColor || !bg.IsRGB()) {
					ch = ' '
				}
				cells[col] = termCell{
					mainc:  ch,
					width:  1,
					style:  st,
					url:    run.URL,
					linkID: run.LinkID,
				}
				col++
			}
			continue
		}

		for rest := run.Text; len(rest) > 0 && col < width; {
			var str string
			var gw int
			str, rest, gw = render.NextGrapheme(rest)
			str, gw = sanitizeRunGrapheme(str, gw)
			if gw == 0 {
				continue
			}
			if gw == 2 && col+1 >= width {
				cells[col] = termCell{
					mainc:  ' ',
					width:  1,
					style:  st,
					url:    run.URL,
					linkID: run.LinkID,
				}
				col++
				break
			}
			runes := []rune(str)
			if len(runes) == 0 {
				continue
			}
			if concealed && (th.NoColor || !bg.IsRGB()) {
				runes = []rune{' '}
			}
			var comb []rune
			if len(runes) > 1 {
				comb = slices.Clone(runes[1:])
			}
			cells[col] = termCell{
				mainc:  runes[0],
				comb:   comb,
				width:  gw,
				style:  st,
				url:    run.URL,
				linkID: run.LinkID,
			}
			if gw == 2 {
				cells[col+1] = termCell{
					mainc:  0,
					width:  0,
					style:  st,
					url:    run.URL,
					linkID: run.LinkID,
				}
				col += 2
			} else {
				col++
			}
		}
	}
	return cells
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func (r *styledRow) setRuns(runs []appport.TerminalRun, width int, th theme.Theme) {
	baseFG, baseBG := resolveThemeBaseColors(th)
	r.runs = cloneRuns(runs)
	r.width = width
	r.baseFG = baseFG
	r.baseBG = baseBG
	r.themeFP = th.Fingerprint
	r.cells = expandRuns(r.runs, width, th)
	r.valid = true
}

func (r *styledRow) ensureTheme(width int, th theme.Theme) []termCell {
	if width <= 0 {
		return nil
	}
	baseFG, baseBG := resolveThemeBaseColors(th)
	if !r.valid || r.width != width || r.baseFG != baseFG || r.baseBG != baseBG || r.themeFP != th.Fingerprint {
		r.width = width
		r.baseFG = baseFG
		r.baseBG = baseBG
		r.themeFP = th.Fingerprint
		r.cells = expandRuns(r.runs, width, th)
		r.valid = true
	}
	return r.cells
}

func inferRowWidth(runs []appport.TerminalRun) int {
	w := 0
	for _, run := range runs {
		if isPrintableASCII(run.Text) {
			w += len(run.Text)
			continue
		}
		for rest := run.Text; len(rest) > 0; {
			var str string
			var gw int
			str, rest, gw = render.NextGrapheme(rest)
			_, gw = sanitizeRunGrapheme(str, gw)
			w += gw
		}
	}
	return w
}

// applyFrame applies either a Full=true viewport frame or an incremental
// DirtyRows patch into the local styled row buffer.
func (b *rowBuffer) applyFrame(frame appport.TerminalFrame, th theme.Theme) (sbChanged bool) {
	if th.Name == "" && th.Fingerprint == 0 {
		th = theme.DarkTheme()
	}
	b.lastTheme = th

	w := frame.Width
	if w <= 0 {
		w = b.width
	}
	if w <= 0 {
		for _, r := range frame.Rows {
			if rw := inferRowWidth(r.Runs); rw > w {
				w = rw
			}
		}
	}
	h := frame.Height
	if h <= 0 {
		h = b.height
		for _, r := range frame.Rows {
			if r.Y+1 > h {
				h = r.Y + 1
			}
		}
	}

	if frame.Full {
		b.width = w
		b.height = h
		if h > 0 {
			b.liveRows = make([]styledRow, h)
			for i := range b.liveRows {
				b.liveRows[i].setRuns(nil, w, th)
			}
		} else {
			b.liveRows = nil
		}
	} else {
		widthChanged := w > 0 && w != b.width
		if w > 0 {
			b.width = w
		}
		if h > 0 && h != b.height {
			prev := b.liveRows
			next := make([]styledRow, h)
			copied := min(len(prev), h)
			copy(next[:copied], prev[:copied])
			for i := copied; i < h; i++ {
				next[i].setRuns(nil, b.width, th)
			}
			b.liveRows = next
			b.height = h
		} else if len(b.liveRows) < h {
			next := make([]styledRow, h)
			copy(next, b.liveRows)
			for i := len(b.liveRows); i < h; i++ {
				next[i].setRuns(nil, b.width, th)
			}
			b.liveRows = next
			b.height = h
		}
		if widthChanged {
			for i := range b.liveRows {
				b.liveRows[i].valid = false
			}
		}
	}

	for _, dr := range frame.Rows {
		if dr.Y < 0 {
			continue
		}
		if dr.Y >= len(b.liveRows) {
			if frame.Height > 0 {
				continue
			}
			grow := make([]styledRow, dr.Y+1)
			copy(grow, b.liveRows)
			for i := len(b.liveRows); i < len(grow); i++ {
				grow[i].setRuns(nil, b.width, th)
			}
			b.liveRows = grow
			b.height = len(grow)
		}
		b.liveRows[dr.Y].setRuns(dr.Runs, b.width, th)
	}

	newSB := frame.ScrollbackLen
	if frame.Modes.AltScreen {
		newSB = 0
	}
	if newSB < 0 {
		newSB = 0
	}
	if newSB != b.sbLen {
		sbChanged = true
		b.sbLen = newSB
		b.sbStale = true
		if newSB == 0 {
			clear(b.sbRows)
			b.sbStale = false
		}
	} else if newSB > 0 && len(frame.Rows) > 0 && frame.FeedSeq > 0 && frame.FeedSeq != b.lastLiveFeedSeq {
		// When the backend scrollback ring buffer is at capacity, new output rolls
		// lines off the top without changing sbLen; mark cached scrollback stale.
		b.sbStale = true
	}
	if frame.FeedSeq > 0 {
		b.lastLiveFeedSeq = frame.FeedSeq
	}
	b.totalRows = b.sbLen + b.height
	b.hasLiveData = true
	return sbChanged
}

// applyScrollbackPage stores fetched scrollback/viewport rows into the cache.
func (b *rowBuffer) applyScrollbackPage(page appport.TerminalScrollbackPage, th theme.Theme) {
	if th.Name == "" && th.Fingerprint == 0 {
		th = theme.DarkTheme()
	}
	b.lastTheme = th

	if b.sbStale {
		clear(b.sbRows)
		b.sbStale = false
	}
	if page.CWD != "" {
		b.cwd = page.CWD
	}
	if len(page.PromptRows) > 0 {
		b.promptRows = append([]int(nil), page.PromptRows...)
	}
	w := page.Width
	if w <= 0 {
		w = b.width
	}
	if w <= 0 {
		for _, r := range page.Rows {
			if rw := inferRowWidth(r.Runs); rw > w {
				w = rw
			}
		}
	}
	if w > 0 && b.width == 0 {
		b.width = w
	}
	if page.Height > 0 && b.height == 0 {
		b.height = page.Height
	}
	if page.ScrollbackLen >= 0 {
		if page.ScrollbackLen != b.sbLen {
			clear(b.sbRows)
		}
		b.sbLen = page.ScrollbackLen
	}
	if page.TotalRows > 0 {
		b.totalRows = page.TotalRows
	} else {
		b.totalRows = b.sbLen + b.height
	}
	if len(page.Rows) == 0 {
		return
	}

	// Detect whether fake/legacy rows use 0-based relative Y offsets vs absolute Y.
	relativeY := page.StartRow > 0 && page.Rows[0].Y == 0

	for _, dr := range page.Rows {
		absY := dr.Y
		if relativeY {
			absY = page.StartRow + dr.Y
		}
		if absY < 0 {
			continue
		}
		row := &styledRow{}
		row.setRuns(dr.Runs, max(1, w), th)
		b.sbRows[absY] = row
	}
	const maxScrollbackCacheRows = 16384
	if len(b.sbRows) > maxScrollbackCacheRows {
		center := page.StartRow + len(page.Rows)/2
		for len(b.sbRows) > maxScrollbackCacheRows {
			var farKey int
			farDist := -1
			for k := range b.sbRows {
				d := k - center
				if d < 0 {
					d = -d
				}
				if d > farDist {
					farDist = d
					farKey = k
				}
			}
			if farDist < 0 {
				break
			}
			delete(b.sbRows, farKey)
		}
	}
}

func (b *rowBuffer) clearScrollback() {
	clear(b.sbRows)
	b.promptRows = nil
	b.sbStale = false
}

func (b *rowBuffer) totalRowCount(fallbackH int) int {
	h := b.height
	if h <= 0 {
		h = fallbackH
	}
	total := b.sbLen + h
	if b.totalRows > total {
		total = b.totalRows
	}
	if total < 1 {
		return 1
	}
	return total
}

// rowAt returns the styledRow for absolute row index absRow in [0, totalRows),
// preferring live viewport rows for indices >= sbLen when live data exists.
func (b *rowBuffer) rowAt(absRow int) *styledRow {
	if absRow < 0 {
		return nil
	}
	if b.hasLiveData && absRow >= b.sbLen {
		liveY := absRow - b.sbLen
		if liveY >= 0 && liveY < len(b.liveRows) {
			return &b.liveRows[liveY]
		}
	}
	if r, ok := b.sbRows[absRow]; ok {
		return r
	}
	if !b.hasLiveData && absRow >= b.sbLen {
		liveY := absRow - b.sbLen
		if liveY >= 0 && liveY < len(b.liveRows) {
			return &b.liveRows[liveY]
		}
	}
	return nil
}

// missingScrollbackRange checks whether any scrollback rows in [topAbs, topAbs+viewH)
// are absent or stale and computes a buffered fetch window (offset, limit).
func (b *rowBuffer) missingScrollbackRange(topAbs, viewH int) (offset, limit int, needed bool) {
	if b.sbLen <= 0 || viewH <= 0 {
		return 0, 0, false
	}
	endAbs := min(b.sbLen, topAbs+viewH)
	if topAbs < 0 {
		topAbs = 0
	}
	if topAbs >= endAbs {
		return 0, 0, false
	}
	if !b.sbStale {
		missing := false
		for r := topAbs; r < endAbs; r++ {
			if _, ok := b.sbRows[r]; !ok {
				missing = true
				break
			}
		}
		if !missing {
			return 0, 0, false
		}
	}
	const padBefore = 64
	const padAfter = 64
	offset = max(0, topAbs-padBefore)
	end := min(b.sbLen, endAbs+padAfter)
	limit = max(viewH, end-offset)
	if limit > 512 {
		limit = 512
	}
	return offset, limit, true
}

// cellURL returns the OSC 8 hyperlink URL attached to the cell at (absRow, col), if any.
func (b *rowBuffer) cellURL(absRow, col, width int) string {
	if b == nil || col < 0 {
		return ""
	}
	row := b.rowAt(absRow)
	if row == nil {
		return ""
	}
	rowW := max(width, b.width)
	cells := row.ensureTheme(rowW, b.lastTheme)
	if col >= len(cells) {
		return ""
	}
	if cells[col].width == 0 && col > 0 {
		col--
	}
	return cells[col].url
}
