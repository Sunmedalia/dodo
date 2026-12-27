package kit

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type pastePillHit struct {
	composerID string
	pasteID    int
}

type pastePillBox struct {
	rect    layout.Rect
	pasteID int
	lines   int
	preview []string
}

type attachmentPillHit struct {
	composerID string
	path       string
}

type composerStop struct {
	col     int
	runeIdx int
}

type composerSpan struct {
	col     int
	width   int
	text    string
	style   tcell.Style
	pasteID int
}

type composerVisualLine struct {
	spans []composerSpan
	stops []composerStop
}

type composerVisualLayout struct {
	lines     []composerVisualLine
	cursorRow int
	cursorCol int
}

func (m *MultilineComposer) buildVisualLayout(textW int, th theme.Theme) composerVisualLayout {
	if textW < 1 {
		textW = 1
	}
	baseSt := th.BaseStyle()
	pillSt := th.BadgeStyle(th.AccentSoft)
	expandHdrSt := th.BadgeStyle(th.Info)
	expandBodySt := th.SecondaryStyle()
	mentionSt := th.AccentStyle()

	mentionMask := m.computeMentionMask()

	vl := composerVisualLayout{
		lines: []composerVisualLine{{stops: []composerStop{{col: 0, runeIdx: 0}}}},
	}
	curRow := 0
	curCol := 0
	cursorSet := false

	setCursorHere := func(rIdx int) {
		if cursorSet || rIdx != m.cursor {
			return
		}
		if curCol >= textW {
			curRow++
			curCol = 0
			vl.lines = append(vl.lines, composerVisualLine{
				stops: []composerStop{{col: 0, runeIdx: rIdx}},
			})
		}
		vl.cursorRow = curRow
		vl.cursorCol = curCol
		cursorSet = true
	}

	newLine := func(rIdx int) {
		curRow++
		curCol = 0
		vl.lines = append(vl.lines, composerVisualLine{
			stops: []composerStop{{col: 0, runeIdx: rIdx}},
		})
	}

	n := len(m.runes)
	i := 0
	for i < n {
		setCursorHere(i)
		r := m.runes[i]
		if r == '\n' {
			i++
			newLine(i)
			continue
		}
		if p, ok := m.activePasteSentinel(r); ok {
			id := p.ID
			if p.Expanded {
				if curCol > 0 {
					newLine(i)
				}
				hdr := pastePillLabel(p, true)
				hdrClip := render.Truncate(hdr, textW)
				hw := render.MeasureWidth(hdrClip)
				vl.lines[curRow].spans = append(vl.lines[curRow].spans, composerSpan{
					col: 0, width: hw, text: hdrClip, style: expandHdrSt, pasteID: id,
				})
				for _, pl := range strings.Split(p.Text, "\n") {
					newLine(i)
					for wi, wl := range render.WrapText(pl, textW) {
						if wi > 0 {
							newLine(i)
						}
						ww := render.MeasureWidth(wl)
						vl.lines[curRow].spans = append(vl.lines[curRow].spans, composerSpan{
							col: 0, width: ww, text: wl, style: expandBodySt, pasteID: id,
						})
						curCol = ww
					}
				}
				i++
				newLine(i)
				continue
			}
			lbl := pastePillLabel(p, false)
			lbl = render.Truncate(lbl, textW)
			lw := render.MeasureWidth(lbl)
			if curCol > 0 && curCol+lw > textW {
				newLine(i)
			}
			vl.lines[curRow].spans = append(vl.lines[curRow].spans, composerSpan{
				col: curCol, width: lw, text: lbl, style: pillSt, pasteID: id,
			})
			curCol += lw
			i++
			vl.lines[curRow].stops = append(vl.lines[curRow].stops, composerStop{col: curCol, runeIdx: i})
			continue
		}

		// Plain text chunk up to next newline or active paste sentinel.
		j := i + 1
		for j < n && m.runes[j] != '\n' {
			if _, isSent := m.activePasteSentinel(m.runes[j]); isSent {
				break
			}
			j++
		}
		chunk := string(m.runes[i:j])
		g := uniseg.NewGraphemes(chunk)
		rPos := i
		for g.Next() {
			setCursorHere(rPos)
			str := g.Str()
			rCount := utf8.RuneCountInString(str)
			disp := str
			gw := render.GraphemeWidth(str)
			if str == "\t" {
				disp = "  "
				gw = 2
			}
			if gw <= 0 {
				rPos += rCount
				continue
			}
			if curCol > 0 && curCol+gw > textW {
				newLine(rPos)
			}
			st := baseSt
			if rPos < len(mentionMask) && mentionMask[rPos] {
				st = mentionSt
			}
			vl.lines[curRow].spans = append(vl.lines[curRow].spans, composerSpan{
				col: curCol, width: gw, text: disp, style: st,
			})
			curCol += gw
			rPos += rCount
			vl.lines[curRow].stops = append(vl.lines[curRow].stops, composerStop{col: curCol, runeIdx: rPos})
		}
		i = j
	}
	setCursorHere(n)
	return vl
}

func (m *MultilineComposer) computeMentionMask() []bool {
	if len(m.runes) == 0 {
		return nil
	}
	mask := make([]bool, len(m.runes))
	n := len(m.runes)
	for i := 0; i < n; i++ {
		if m.runes[i] != '@' {
			continue
		}
		if i > 0 && !unicode.IsSpace(m.runes[i-1]) {
			continue
		}
		j := i + 1
		for j < n && !unicode.IsSpace(m.runes[j]) {
			if _, isSent := isPasteSentinel(m.runes[j]); isSent {
				break
			}
			j++
		}
		if j > i+1 {
			for k := i; k < j; k++ {
				mask[k] = true
			}
		}
		i = j
	}
	return mask
}

func closestRuneForCol(line composerVisualLine, targetCol int) int {
	if len(line.stops) == 0 {
		return 0
	}
	best := line.stops[0]
	bestDist := absDiff(best.col, targetCol)
	for _, st := range line.stops[1:] {
		d := absDiff(st.col, targetCol)
		if d < bestDist || (d == bestDist && st.runeIdx > best.runeIdx) {
			best = st
			bestDist = d
		}
	}
	return best.runeIdx
}

func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

// VisualLineCount returns the exact wrapped visual line count for textW using
// the same grapheme/paste layout engine as Render.
func (m *MultilineComposer) VisualLineCount(textW int) int {
	if m == nil {
		return 1
	}
	if len(m.runes) == 0 {
		return 1
	}
	return max(1, len(m.buildVisualLayout(textW, theme.Theme{}).lines))
}

// Render draws attachment pills, prompt prefix, wrapped multiline content,
// paste folding pills, optional scrollbar, and calls Canvas.SetIMEAnchor when
// Focused is true.
func (m *MultilineComposer) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if m == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	m.lastPasteBoxes = m.lastPasteBoxes[:0]
	c.Fill(rect, ' ', th.BaseStyle())

	editorRect := rect
	if len(m.Attachments) > 0 && rect.H >= 2 {
		m.renderAttachmentBar(c, hm, layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, th)
		editorRect.Y++
		editorRect.H--
	}
	if editorRect.W <= 0 || editorRect.H <= 0 {
		return
	}

	promptW := render.MeasureWidth(m.Prompt)
	if promptW >= editorRect.W {
		promptW = 0
	}
	textW := max(1, editorRect.W-promptW)

	vl := m.buildVisualLayout(textW, th)
	hasScrollbar := m.ShowScrollbar && len(vl.lines) > editorRect.H && textW > 1
	if hasScrollbar {
		textW--
		vl = m.buildVisualLayout(textW, th)
	}
	m.lastTextW = textW
	m.lastViewH = editorRect.H
	m.lastEditorRect = editorRect
	m.lastTotalLines = len(vl.lines)

	if !m.scrollManual {
		if vl.cursorRow < m.scrollY {
			m.scrollY = vl.cursorRow
		}
		if vl.cursorRow >= m.scrollY+editorRect.H {
			m.scrollY = vl.cursorRow - editorRect.H + 1
		}
	}
	maxScroll := max(0, len(vl.lines)-editorRect.H)
	if m.scrollY > maxScroll {
		m.scrollY = maxScroll
	}
	if m.scrollY < 0 {
		m.scrollY = 0
	}

	promptSt := th.AccentStyle()
	if !m.Focused {
		promptSt = th.MutedStyle()
	}

	for row := 0; row < editorRect.H; row++ {
		lineIdx := m.scrollY + row
		sy := editorRect.Y + row
		if lineIdx == 0 && promptW > 0 {
			c.DrawText(editorRect.X, sy, promptW, m.Prompt, promptSt)
		}
		if lineIdx >= len(vl.lines) {
			continue
		}
		if len(m.runes) == 0 && lineIdx == 0 && m.Placeholder != "" {
			c.DrawTextEllipsis(editorRect.X+promptW, sy, textW, m.Placeholder, th.MutedStyle())
			continue
		}
		for _, sp := range vl.lines[lineIdx].spans {
			sx := editorRect.X + promptW + sp.col
			avail := textW - sp.col
			if avail <= 0 {
				continue
			}
			written := c.DrawText(sx, sy, avail, sp.text, sp.style)
			if sp.pasteID > 0 && hm != nil && written > 0 {
				pRect := layout.Rect{X: sx, Y: sy, W: written, H: 1}
				hm.Add(render.HitTarget{
					Rect:   pRect,
					Kind:   render.HitButton,
					ID:     fmt.Sprintf("%s:paste:%d", m.ID, sp.pasteID),
					Index:  sp.pasteID,
					Data:   pastePillHit{composerID: m.ID, pasteID: sp.pasteID},
					ZIndex: m.ZIndex,
				})
				if p := m.pasteByID(sp.pasteID); p != nil {
					var prev []string
					for _, ln := range strings.Split(p.Text, "\n") {
						prev = append(prev, ln)
						if len(prev) >= 5 {
							break
						}
					}
					m.lastPasteBoxes = append(m.lastPasteBoxes, pastePillBox{
						rect:    pRect,
						pasteID: sp.pasteID,
						lines:   p.Lines,
						preview: prev,
					})
				}
			}
		}
	}

	if hasScrollbar {
		sbRect := layout.Rect{X: editorRect.X + editorRect.W - 1, Y: editorRect.Y, W: 1, H: editorRect.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
		c.DrawScrollbar(sbRect, len(vl.lines), editorRect.H, m.scrollY, trackSt, thumbSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   sbRect,
				Kind:   render.HitScrollTrack,
				ID:     m.ID + ":scroll",
				ZIndex: m.ZIndex,
			})
		}
	}

	if m.Focused {
		imeX := editorRect.X + promptW + min(vl.cursorCol, textW-1)
		imeY := editorRect.Y + (vl.cursorRow - m.scrollY)
		c.SetIMEAnchor(imeX, imeY)
	}
}

func formatAttachmentPillLabel(att string) string {
	if rest, ok := strings.CutPrefix(att, "img#"); ok {
		if _, name, ok2 := strings.Cut(rest, ":"); ok2 && name != "" {
			return "🖼 " + name + " ×"
		}
		return "🖼 " + rest + " ×"
	}
	if rest, ok := strings.CutPrefix(att, "img:"); ok && rest != "" {
		return "🖼 " + rest + " ×"
	}
	if filepath.IsAbs(att) {
		return "📎 " + filepath.Base(att) + " ×"
	}
	return "📎 @" + att + " ×"
}

func (m *MultilineComposer) renderAttachmentBar(c *render.Canvas, hm *render.HitMap, bar layout.Rect, th theme.Theme) {
	x := bar.X
	endX := bar.X + bar.W
	for i, att := range m.Attachments {
		if x >= endX {
			break
		}
		label := formatAttachmentPillLabel(att)
		w := DrawBadge(c, x, bar.Y, endX-x, label, ToneInfo, th)
		if w > 0 && hm != nil {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: x, Y: bar.Y, W: w, H: 1},
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:att:%s", m.ID, att),
				Index:  i,
				Data:   attachmentPillHit{composerID: m.ID, path: att},
				ZIndex: m.ZIndex,
			})
		}
		x += w + 1
	}
}

// RenderPasteHoverBubble renders a floating preview bubble above any folded
// paste pill currently under (hoverX, hoverY).
func (m *MultilineComposer) RenderPasteHoverBubble(c *render.Canvas, hasHover bool, hoverX, hoverY int, bounds layout.Rect, th theme.Theme) {
	if m == nil || c == nil || !hasHover || len(m.lastPasteBoxes) == 0 || bounds.W < 18 || bounds.H < 4 {
		return
	}
	var hit *pastePillBox
	for i := range m.lastPasteBoxes {
		if m.lastPasteBoxes[i].rect.Contains(hoverX, hoverY) {
			hit = &m.lastPasteBoxes[i]
			break
		}
	}
	if hit == nil || len(hit.preview) == 0 {
		return
	}
	rows := len(hit.preview)
	if hit.lines > rows {
		rows++
	}
	boxH := min(bounds.H-1, rows+2)
	boxW := min(bounds.W-2, 60)
	bx := max(bounds.X+1, min(hit.rect.X, bounds.X+bounds.W-boxW-1))
	by := max(bounds.Y, hit.rect.Y-boxH)
	if by+boxH > bounds.Y+bounds.H {
		by = max(bounds.Y, bounds.Y+bounds.H-boxH)
	}
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	inner := c.DrawBox(layout.Rect{X: bx, Y: by, W: boxW, H: boxH}, render.BoxOptions{
		Border:        render.BorderRounded,
		Focused:       true,
		BorderStyle:   tcell.StyleDefault.Foreground(th.BorderFocused).Background(bg),
		FocusedStyle:  tcell.StyleDefault.Foreground(th.BorderFocused).Background(bg),
		Fill:          true,
		FillStyle:     fillSt,
		Title:         fmt.Sprintf("Paste #%d (%d lines)", hit.pasteID, hit.lines),
		TitleStyle:    tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true),
		Subtitle:      "Click toggle · Alt+E edit",
		SubtitleStyle: tcell.StyleDefault.Foreground(th.TextMuted).Background(bg),
	})
	for i := 0; i < inner.H && i < len(hit.preview); i++ {
		c.DrawTextEllipsis(inner.X+1, inner.Y+i, max(1, inner.W-2), hit.preview[i], fillSt)
	}
	if hit.lines > len(hit.preview) && len(hit.preview) < inner.H {
		more := fmt.Sprintf("… +%d more lines", hit.lines-len(hit.preview))
		c.DrawTextEllipsis(inner.X+1, inner.Y+len(hit.preview), max(1, inner.W-2), more, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	}
}
