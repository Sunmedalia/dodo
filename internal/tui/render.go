package tui

import (
	"strings"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type styledRun struct {
	text  string
	style tcell.Style
}

type renderedLine struct {
	text         string
	style        tcell.Style
	spans        []syntax.Span
	runs         []styledRun
	fill         bool
	codeBlockNum int // 1-based fenced code block header marker within an assistant reply
}

func (l renderedLine) withText(s string) renderedLine {
	l.text = s
	return l
}

func newRunsLine(base tcell.Style, fill bool, runs ...styledRun) renderedLine {
	merged := mergeStyledRuns(runs)
	var sb strings.Builder
	for _, r := range merged {
		sb.WriteString(r.text)
	}
	return renderedLine{
		text:  sb.String(),
		style: base,
		runs:  merged,
		fill:  fill,
	}
}

func mergeStyledRuns(runs []styledRun) []styledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]styledRun, 0, len(runs))
	for _, r := range runs {
		if r.text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].style == r.style {
			out[n-1].text += r.text
			continue
		}
		out = append(out, r)
	}
	return out
}

func runsDisplayWidth(runs []styledRun) int {
	w := 0
	for _, r := range runs {
		w += displayWidth(r.text)
	}
	return w
}

func (a *App) drawRenderedLine(x, y, maxW int, line renderedLine) {
	if maxW <= 0 {
		return
	}
	if len(line.runs) > 0 {
		pos := 0
		for _, run := range line.runs {
			if pos >= maxW {
				break
			}
			if run.text == "" {
				continue
			}
			pos += a.put(x+pos, y, maxW-pos, run.text, run.style)
		}
		return
	}
	if len(line.spans) > 0 {
		a.filesCtrl.drawStyledHighlightedLine(x, y, maxW, line.text, line.spans, line.style)
		return
	}
	a.put(x, y, maxW, line.text, line.style)
}

// drawStyledRunsSlice renders the horizontal cell window [scrollX, scrollX+maxW)
// of runs at (x, y), placing a subtle overflow indicator on the right edge when
// content continues past the viewport.
func (a *App) drawStyledRunsSlice(x, y, maxW, scrollX int, runs []styledRun, overflowSt tcell.Style) {
	if a.screen == nil || maxW <= 0 || len(runs) == 0 {
		return
	}
	if scrollX < 0 {
		scrollX = 0
	}
	col := 0 // logical display column across runs
	drawn := 0
	overflowed := false
	for _, run := range runs {
		if run.text == "" {
			continue
		}
		g := uniseg.NewGraphemes(run.text)
		for g.Next() {
			str := g.Str()
			if str == "\t" {
				str = "  "
			}
			for _, r := range str {
				if r < 32 || r == 127 {
					str = " "
					break
				}
			}
			w := max(1, uniseg.StringWidth(str))
			nextCol := col + w
			if nextCol <= scrollX {
				col = nextCol
				continue
			}
			if col < scrollX {
				// Wide grapheme straddling the left edge: pad the remaining visible cell.
				pad := nextCol - scrollX
				for p := 0; p < pad && drawn < maxW; p++ {
					a.screen.Put(x+drawn, y, " ", run.style)
					drawn++
				}
				col = nextCol
				continue
			}
			if drawn+w > maxW {
				overflowed = true
				break
			}
			a.screen.Put(x+drawn, y, str, run.style)
			drawn += w
			col = nextCol
		}
		if overflowed {
			break
		}
	}
	if overflowed && maxW >= 2 {
		mark := "›"
		if a.ascii {
			mark = ">"
		}
		a.screen.Put(x+maxW-1, y, mark, overflowSt)
	}
}

type boxGlyphs struct {
	tl, tr, bl, br, h, v, focusV string
}

func (a *App) glyphs() boxGlyphs {
	if a.ascii {
		return boxGlyphs{"+", "+", "+", "+", "-", "|", "|"}
	}
	return boxGlyphs{"╭", "╮", "╰", "╯", "─", "│", "┃"}
}

func (a *App) fill(r core.Rect, st tcell.Style) {
	if a.screen == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	// A popup or pill can cover just half of a wide glyph. Erase the
	// exposed half in its original style before replacing the covered cells.
	right := r.X + r.W
	for y := r.Y; y < r.Y+r.H; y++ {
		if r.X > 0 {
			if _, old, width := a.screen.Get(r.X-1, y); width == 2 {
				a.screen.Put(r.X-1, y, " ", old)
			}
		}
		if _, old, width := a.screen.Get(right-1, y); width == 2 {
			a.screen.Put(right, y, " ", old)
		}
	}
	a.screen.FillArea(r.X, r.Y, r.W, r.H, ' ', st)
}

var asciiCellStrings = func() [128]string {
	var tbl [128]string
	for i := 0; i < 128; i++ {
		if i < 32 || i == 127 {
			tbl[i] = " "
		} else {
			tbl[i] = string(byte(i))
		}
	}
	return tbl
}()

// fastSingleWidthGlyph returns true for single-cell ASCII and common box-drawing
// / UI chrome runes so hot cell-drawing paths avoid redundant uniseg grapheme
// iterator allocations.
func fastSingleWidthGlyph(s string) bool {
	if len(s) == 1 {
		return s[0] < 0x80
	}
	if len(s) == 0 || len(s) > 3 {
		return false
	}
	switch s {
	case "─", "│", "┃", "━", "╭", "╮", "╰", "╯", "├", "└", "┼", "┬", "┴", "┤",
		"·", "•", "×", "✕", "✓", "✗", "▸", "▾", "▴", "▶", "↻", "◆", "◇", "Δ",
		"⇄", "⇅", "□", "‹", "›", "▎", "…", "—", "–", "→", "←", "↔", "↑", "↓":
		return true
	}
	return false
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func (a *App) putRepeat(x, y, count int, glyph string, st tcell.Style) {
	if a.screen == nil || count <= 0 || glyph == "" {
		return
	}
	for i := 0; i < count; i++ {
		a.screen.Put(x+i, y, glyph, st)
	}
}

func (a *App) put(x, y, maxW int, s string, st tcell.Style) int {
	if a.screen == nil || maxW <= 0 || s == "" {
		return 0
	}
	if isPrintableASCII(s) {
		n := min(len(s), maxW)
		for i := 0; i < n; i++ {
			a.screen.Put(x+i, y, asciiCellStrings[s[i]], st)
		}
		return n
	}
	g := uniseg.NewGraphemes(s)
	pos := 0
	for g.Next() {
		str := g.Str()
		if str == "\t" {
			str = " "
		}
		for _, r := range str {
			if r < 32 || r == 127 {
				str = " "
				break
			}
		}
		w := max(1, g.Width())
		if pos+w > maxW {
			break
		}
		a.screen.Put(x+pos, y, str, st)
		pos += w
	}
	return pos
}

func (a *App) drawPill(x, y int, label string, st tcell.Style) int {
	w := displayWidth(label)
	if w <= 0 {
		return 0
	}
	a.fill(core.Rect{X: x, Y: y, W: w, H: 1}, st)
	a.put(x, y, w, label, st)
	return w
}

func (a *App) drawPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, controlsW int) core.Rect {
	return a.drawPaneFrameWithAttention(r, title, badge, badgeSt, focused, controlsW, AttentionNone)
}

func (a *App) drawPaneFrameWithAttention(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, controlsW int, attn PaneAttention) core.Rect {
	inner, _ := a.drawPaneFrameDetailed(r, title, badge, badgeSt, focused, controlsW, attn, false, false)
	return inner
}

type frameStyle struct {
	border, header, title tcell.Style
}

func (a *App) paneFrameStyle(active, tiled bool) frameStyle {
	f := frameStyle{border: a.styles.Border, header: a.styles.Surface, title: a.styles.Muted}
	if tiled {
		f.title = f.header.Foreground(a.palette.Muted)
	}
	if !active {
		return f
	}
	f.border = a.styles.BorderFocus
	if tiled {
		f.title = a.styles.PaneTitle
	} else {
		f.title = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
	}
	return f
}

func (a *App) resizeBorder() tcell.Style {
	st := a.styles.BorderFocus.Bold(true)
	if a.palette.NoColor {
		st = st.Reverse(true)
	}
	return st
}

func (a *App) drawLeftDivider(r core.Rect, st tcell.Style) {
	vertical := '│'
	if a.ascii {
		vertical = '|'
	}
	if a.screen != nil {
		a.screen.FillArea(r.X, r.Y, 1, r.H, vertical, st)
	}
}

func (a *App) paneAttentionBadge(badge string, badgeSt tcell.Style, focused bool, attn PaneAttention) (string, tcell.Style) {
	// Attention is persistent and never flashes.
	switch attn {
	case AttentionPermission:
		if badge == "" {
			badge = a.warnGlyph() + " approval"
		}
		badgeSt = a.styles.Warning.Bold(true)
	case AttentionError:
		if badge == "" {
			badge = a.crossGlyph() + " error"
		}
		if !focused {
			badgeSt = a.styles.Danger.Bold(true)
		}
	case AttentionDone:
		if !focused {
			if badge == "" {
				badge = a.checkGlyph() + " done"
			}
			badgeSt = a.styles.Success.Bold(true)
		}
	}
	return badge, badgeSt
}

func (a *App) drawPaneFrameDetailed(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, controlsW int, attn PaneAttention, dragHighlight, tiled bool) (core.Rect, core.Rect) {
	if r.W < 4 || r.H < 3 {
		return r, core.Rect{}
	}
	g := a.glyphs()
	frame := a.paneFrameStyle(focused, tiled)
	multiPane := a.tiledPaneCount > 1
	highlightTiledBorder := focused && multiPane
	if tiled && !highlightTiledBorder {
		frame.border = a.styles.Border
	}
	bSt := frame.border

	badge, badgeSt = a.paneAttentionBadge(badge, badgeSt, focused, attn)

	stacked := tiled && r.Y > a.canvasRect.Y && !a.inPopupRender
	hasTop := false
	if tiled {
		if a.zen && a.frameGlobalStats().PendingPermissions > 0 && attn != AttentionPermission {
			badge = "! Approval pending"
			badgeSt = a.styles.Warning.Bold(true)
		}
		a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, frame.header)
		hasLeft := r.X > a.canvasRect.X || a.sidebarRect.W > 0
		hasTop = !a.zen && !a.inPopupRender && multiPane
		if hasLeft {
			leftSt := frame.border
			a.put(r.X, r.Y, 1, g.v, leftSt.Background(frame.header.GetBackground()))
			a.drawLeftDivider(core.Rect{X: r.X, Y: r.Y + 1, W: 1, H: r.H - 1}, leftSt)
		}
		if hasTop {
			// The lower header doubles as the resize handle. Draw behind its
			// labels so the upper pane keeps its last row of content.
			line := frame.border.Background(frame.header.GetBackground())
			a.putRepeat(r.X+1, r.Y, r.W-1-controlsW, g.h, line)
		}
		if highlightTiledBorder && !a.inPopupRender {
			a.activeTiledFrame = r
		}
	} else {
		// Floating panels retain an enclosing frame.
		a.put(r.X, r.Y, 1, g.tl, bSt)
		a.put(r.X+r.W-1, r.Y, 1, g.tr, bSt)
		a.put(r.X, r.Y+r.H-1, 1, g.bl, bSt)
		a.put(r.X+r.W-1, r.Y+r.H-1, 1, g.br, bSt)

		// Top & bottom edges (uniform color & weight)
		if r.W > 2 {
			a.putRepeat(r.X+1, r.Y, r.W-2, g.h, bSt)
			a.putRepeat(r.X+1, r.Y+r.H-1, r.W-2, g.h, bSt)
		}
		// Vertical edges (uniform color & weight)
		for y := r.Y + 1; y < r.Y+r.H-1; y++ {
			a.put(r.X, y, 1, g.v, bSt)
			a.put(r.X+r.W-1, y, 1, g.v, bSt)
		}

	}
	// Embedded header title & status badge
	var titleRect core.Rect
	titleX := r.X + 2
	if tiled && !hasTop {
		titleX = r.X + 1
	}
	headerEnd := r.X + r.W - 1 - controlsW
	cleanTitle := a.cleanASCII(title)
	cleanBadge := a.cleanASCII(badge)
	if avail := headerEnd - titleX - 2; avail > 0 && cleanTitle != "" {
		if tiled && cleanBadge != "" && !badgeSt.HasReverse() && badgeSt.GetBackground() == a.palette.BG {
			badgeSt = badgeSt.Background(frame.header.GetBackground())
		}
		if cleanBadge != "" {
			// Keep approval and error markers visible even when the full
			// badge would displace the pane title.
			if displayWidth(cleanBadge)+7 > avail && avail >= 8 {
				switch attn {
				case AttentionPermission:
					cleanBadge = a.warnGlyph()
				case AttentionError:
					cleanBadge = a.crossGlyph()
				}
			}
			badgeW := displayWidth(cleanBadge) + 2
			if badgeW+5 <= avail {
				a.put(headerEnd-badgeW, r.Y, badgeW, " "+cleanBadge+" ", badgeSt)
				avail -= badgeW + 1
			}
		}
		tSt := frame.title
		if dragHighlight {
			tSt = a.styles.AccentPill.Bold(true)
		}
		if stacked && avail >= 12 {
			avail -= 4 // Keep part of the resize handle visible beside long titles.
		}
		label := a.fit(cleanTitle, avail)
		if tiled && strings.HasPrefix(cleanTitle, "◇ ") && displayWidth(cleanTitle) > avail && avail > 3 {
			label = "◇ " + a.filesCtrl.fitFilePath(strings.TrimPrefix(cleanTitle, "◇ "), avail-2)
		}
		rendered := " " + label + " "
		tw := a.put(titleX, r.Y, avail+2, rendered, tSt)
		if tw > 0 {
			titleRect = core.Rect{X: titleX, Y: r.Y, W: tw, H: 1}
		}
	}

	if tiled {
		return tiledBody(r), titleRect
	}
	return core.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}, titleRect
}

// drawResizeGuide paints the moving seam last, from this frame's layout.
// The hit area spans two columns, but only its right column is visible.
// A horizontal seam temporarily occupies the lower pane's header row.
func (a *App) drawResizeGuide() {
	if a.dragGroupRailPaneID != 0 {
		var r core.Rect
		for _, d := range a.groupCtrl.railDividers {
			if d.paneID == a.dragGroupRailPaneID {
				r = d.rect
				break
			}
		}
		if r.W <= 0 || r.H <= 0 {
			return
		}
		glyph := a.glyphs().v
		for y := r.Y; y < r.Y+r.H; y++ {
			_, st, _ := a.screen.Get(r.X, y)
			a.screen.Put(r.X, y, glyph, a.resizeBorder().Background(st.GetBackground()))
		}
		return
	}
	r := a.sidebarDivider
	vertical := true
	if !a.dragSidebar {
		r = core.Rect{}
		for _, d := range a.dividers {
			if d.Node == a.dragDivider {
				r = d.Rect
				vertical = d.Axis == core.SplitHorizontal
				break
			}
		}
	}
	if r.W <= 0 || r.H <= 0 {
		return
	}
	g := a.glyphs()
	x, y := r.X, r.Y
	dx, dy, length, glyph := 1, 0, r.W, g.h
	if vertical {
		x += r.W - 1
		dx, dy, length, glyph = 0, 1, r.H, g.v
	}
	// Determine branches from layout geometry, independent of focus styling.
	branches := make(map[int]string)
	addBranch := func(pos int, glyph string) {
		if g := branches[pos]; g != "" && g != glyph {
			glyph = "┼"
		}
		if a.ascii {
			glyph = "+"
		}
		branches[pos] = glyph
	}
	for _, d := range a.dividers {
		b := d.Rect
		if vertical && d.Axis == core.SplitVertical {
			if b.X == x {
				addBranch(b.Y, "├")
			} else if b.X+b.W == x {
				addBranch(b.Y, "┤")
			}
		} else if !vertical && d.Axis == core.SplitHorizontal {
			if b.Y == y {
				addBranch(b.X+b.W-1, "┬")
			} else if b.Y+b.H == y {
				addBranch(b.X+b.W-1, "┴")
			}
		}
	}
	for i := 0; i < length; i++ {
		line := glyph
		pos := x
		bg := a.styles.Surface.GetBackground()
		if vertical {
			pos = y
			_, st, _ := a.screen.Get(x, y)
			bg = st.GetBackground()
		}
		if branch := branches[pos]; branch != "" && i > 0 && i < length-1 {
			line = branch
		}
		a.screen.Put(x, y, line, a.resizeBorder().Background(bg))
		x, y = x+dx, y+dy
	}
	// A nested seam may meet the next pane's border outside its bounds.
	if !a.canvasRect.Contains(x, y) {
		return
	}
	ch, st, _ := a.screen.Get(x, y)
	if st != a.styles.Border.Background(st.GetBackground()) && st != a.styles.BorderFocus.Background(st.GetBackground()) {
		return
	}
	if (vertical && ch == g.h) || (!vertical && ch == g.v) {
		end := "┤"
		if vertical {
			end = "┴"
		}
		if a.ascii {
			end = "+"
		}
		a.screen.Put(x, y, end, a.resizeBorder().Background(st.GetBackground()))
	}
}
