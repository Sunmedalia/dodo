package agent

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

func (m *Model) syncCardSliceLen() {
	n := len(m.items)
	if len(m.cards) < n {
		extra := make([]cardLayout, n-len(m.cards))
		m.cards = append(m.cards, extra...)
	} else if len(m.cards) > n {
		clear(m.cards[n:])
		m.cards = m.cards[:n]
	}
}

func (m *Model) invalidateCard(idx int) {
	if idx >= 0 && idx < len(m.cards) {
		m.cards[idx].valid = false
	}
}

func (m *Model) invalidateAllCards() {
	for i := range m.cards {
		m.cards[i].valid = false
	}
}

func (m *Model) ensureTranscriptLayout(width int, th theme.Theme) {
	if width < 4 {
		width = 4
	}
	m.syncCardSliceLen()

	if m.mdCache != nil {
		m.mdCache.ASCII = m.lastASCII
	}
	if m.lastCardWidth != width || m.lastThemeFP != th.Fingerprint || m.lastTheme.Name != th.Name {
		m.invalidateAllCards()
		m.lastCardWidth = width
		m.lastTheme = th
		m.lastThemeFP = th.Fingerprint
		if m.search.active && m.search.query != "" {
			m.search.dirty = true
		}
	}

	if cap(m.cardOffsets) < len(m.items)+1 {
		m.cardOffsets = make([]int, len(m.items)+1)
	} else {
		m.cardOffsets = m.cardOffsets[:len(m.items)+1]
	}
	m.cardOffsets[0] = 0
	total := 0
	for i := range m.items {
		if !m.cards[i].valid {
			m.cards[i] = m.buildCardLayout(i, width, th)
		}
		total += m.cards[i].height()
		m.cardOffsets[i+1] = total
	}
	m.totalRows = total

	if m.search.active && m.search.dirty {
		m.recomputeSearchMatches()
	}
}

func (m *Model) ensureLayoutReady() {
	if len(m.items) == 0 {
		return
	}
	needsBuild := len(m.cards) != len(m.items) || len(m.cardOffsets) != len(m.items)+1
	if !needsBuild {
		for i := range m.cards {
			if !m.cards[i].valid {
				needsBuild = true
				break
			}
		}
	}
	if !needsBuild {
		return
	}
	w := m.lastCardWidth
	if w <= 0 {
		if m.lastViewportRect.W > 1 {
			w = m.lastViewportRect.W - 1
		} else if m.lastBounds.W > 1 {
			w = m.lastBounds.W - 1
		} else {
			w = 80
		}
	}
	th := m.lastTheme
	if th.Name == "" && th.Fingerprint == 0 {
		th = theme.DarkTheme()
	}
	m.ensureTranscriptLayout(w, th)
}

// --- Viewport Scrolling & Auto-Follow ---

func (m *Model) viewportHeight() int {
	if m.lastViewportRect.H > 0 {
		return m.lastViewportRect.H
	}
	if m.lastBounds.H > 4 {
		return m.lastBounds.H - 4
	}
	return 1
}

func (m *Model) maxScroll(viewH int) int {
	if viewH <= 0 {
		return 0
	}
	return max(0, m.totalRows-viewH)
}

func (m *Model) clampScroll(viewH int) {
	if m.scrollOffset < 0 {
		m.scrollOffset = 0
	}
	if maxOff := m.maxScroll(viewH); m.scrollOffset > maxOff {
		m.scrollOffset = maxOff
	}
}

func (m *Model) scrollBy(delta int) {
	if delta == 0 {
		return
	}
	m.ensureLayoutReady()
	viewH := m.viewportHeight()
	maxOff := m.maxScroll(viewH)
	if m.followBottom {
		m.scrollOffset = maxOff
	}
	m.scrollOffset += delta
	if m.scrollOffset < 0 {
		m.scrollOffset = 0
	}
	if m.scrollOffset >= maxOff {
		m.scrollOffset = maxOff
		m.followBottom = true
	} else {
		m.followBottom = false
	}
}

func (m *Model) pageScroll(dir int) {
	step := max(1, m.viewportHeight()-2)
	m.scrollBy(dir * step)
}

func (m *Model) scrollToTop() {
	m.ensureLayoutReady()
	m.scrollOffset = 0
	m.followBottom = m.maxScroll(m.viewportHeight()) == 0
}

func (m *Model) jumpToLatest() {
	m.ensureLayoutReady()
	m.followBottom = true
	m.scrollOffset = m.maxScroll(m.viewportHeight())
}

func (m *Model) ensureRowVisible(virtualRow int) {
	m.ensureLayoutReady()
	viewH := m.viewportHeight()
	maxOff := m.maxScroll(viewH)
	if virtualRow < m.scrollOffset {
		m.scrollOffset = max(0, virtualRow-1)
		m.followBottom = m.scrollOffset >= maxOff
	} else if virtualRow >= m.scrollOffset+viewH {
		m.scrollOffset = min(maxOff, virtualRow-viewH/2)
		m.followBottom = m.scrollOffset >= maxOff
	}
}

func (m *Model) ensureItemVisible(itemIdx int) {
	m.ensureLayoutReady()
	if itemIdx < 0 || itemIdx >= len(m.items) || itemIdx+1 >= len(m.cardOffsets) {
		return
	}
	m.ensureRowVisible(m.cardOffsets[itemIdx])
}

// --- Transcript Viewport Rendering ---

func (m *Model) renderTranscript(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	m.lastViewportRect = rect
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}

	if len(m.items) == 0 {
		m.totalRows = 0
		m.scrollOffset = 0
		m.visibleAssistantID = ""
		m.visibleCodeTarget = ""
		m.renderWelcome(c, hits, rect, th, ctx)
		return
	}

	if m.lastASCII != ctx.ASCII {
		m.lastASCII = ctx.ASCII
		m.invalidateAllCards()
	}

	contentRect := rect
	if rect.W > 2 {
		contentRect.W--
	}
	m.ensureTranscriptLayout(contentRect.W, th)
	hasScrollbar := m.totalRows > rect.H && rect.W > 2

	maxOff := m.maxScroll(contentRect.H)
	if m.followBottom {
		m.scrollOffset = maxOff
	} else {
		m.clampScroll(contentRect.H)
	}

	if hasScrollbar {
		sbRect := layout.Rect{X: rect.X + contentRect.W, Y: rect.Y, W: 1, H: rect.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
		c.DrawScrollbar(sbRect, m.totalRows, contentRect.H, m.scrollOffset, trackSt, thumbSt)
		if hits != nil {
			hits.Add(render.HitTarget{
				Rect:   sbRect,
				Kind:   render.HitScrollTrack,
				ID:     "agent:scroll:" + m.paneUID,
				ZIndex: 8,
			})
		}
	}

	viewStart := m.scrollOffset
	viewEnd := viewStart + contentRect.H
	firstCard := sort.Search(len(m.items), func(i int) bool {
		return m.cardOffsets[i+1] > viewStart
	})

	m.visibleAssistantID = ""
	m.visibleCodeTarget = ""
	for i := firstCard; i < len(m.items); i++ {
		cardTop := m.cardOffsets[i]
		if cardTop >= viewEnd {
			break
		}
		card := m.cards[i]
		if m.items[i].Kind == "assistant" && strings.TrimSpace(m.items[i].Text) != "" {
			m.visibleAssistantID = itemKey(i, m.items[i])
		}
		selected := !m.composerFocused && i == m.selectedItem
		m.renderCard(c, hits, contentRect, cardTop, card, selected, th, ctx)
	}

	// Floating clickable jump-to-bottom pill when scrolled up away from bottom.
	if !m.followBottom && m.scrollOffset < maxOff && contentRect.W >= 14 && contentRect.H >= 2 {
		remaining := maxOff - m.scrollOffset
		label := fmt.Sprintf("↓ %d below · G", remaining)
		if m.turnActive {
			label = "↓ Streaming · G"
		}
		if ctx.ASCII {
			label = strings.ReplaceAll(label, "↓", "v")
			label = strings.ReplaceAll(label, "·", ".")
		}
		pillW := kit.MeasureButton(label)
		px := contentRect.X + max(0, contentRect.W-pillW-1)
		py := contentRect.Y + contentRect.H - 1
		pillRect := layout.Rect{X: px, Y: py, W: min(pillW, contentRect.W-(px-contentRect.X)), H: 1}
		hovered := ctx.HasHover && pillRect.Contains(ctx.HoverX, ctx.HoverY)
		kit.DrawButton(c, hits, px, py, pillRect.W, kit.ButtonSpec{
			ID:      "agent:jump_latest",
			Label:   label,
			Tone:    kit.ToneAccent,
			Hovered: hovered,
			Active:  !hovered,
			ZIndex:  25,
			Data:    jumpLatestHit{},
		}, th)
	}
}

func (m *Model) renderCard(
	c *render.Canvas,
	hits *render.HitMap,
	vp layout.Rect,
	cardTop int,
	card cardLayout,
	selected bool,
	th theme.Theme,
	ctx pane.Context,
) {
	viewStart := m.scrollOffset
	viewEnd := viewStart + vp.H

	drawRow := func(vRow int, row transcriptRow) {
		if vRow < viewStart || vRow >= viewEnd {
			return
		}
		sy := vp.Y + (vRow - viewStart)
		rowRect := layout.Rect{X: vp.X, Y: sy, W: vp.W, H: 1}
		m.renderTranscriptRow(c, hits, rowRect, vRow, row, selected, th, ctx)
	}

	for rIdx, row := range card.rows {
		drawRow(cardTop+rIdx, row)
	}

	if card.diffView != nil && card.diffHeight > 0 {
		diffTop := cardTop + card.diffStartRow
		diffEnd := diffTop + card.diffHeight
		visStart := max(diffTop, viewStart)
		visEnd := min(diffEnd, viewEnd)
		if visStart < visEnd && vp.W > 2 {
			sy := vp.Y + (visStart - viewStart)
			visH := visEnd - visStart
			railSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
			for dy := 0; dy < visH; dy++ {
				c.SetCell(vp.X, sy+dy, '│', railSt)
				c.SetCell(vp.X+1, sy+dy, ' ', th.BaseStyle())
			}
			diffRect := layout.Rect{X: vp.X + 2, Y: sy, W: vp.W - 2, H: visH}
			if m.search.active {
				card.diffView.SetSearch(m.search.query)
			} else {
				card.diffView.SetSearch("")
			}
			card.diffView.ScrollY = visStart - diffTop
			card.diffView.Render(c.Sub(diffRect), nil, diffRect, th)
		}
	}

	tailBase := cardTop + len(card.rows) + card.diffHeight
	for tIdx, row := range card.tailRows {
		drawRow(tailBase+tIdx, row)
	}
}

func (m *Model) isRowSelected(row transcriptRow, cardSelected bool) bool {
	if m.composerFocused {
		return false
	}
	if m.selectedTarget != "" {
		return row.targetID != "" && row.targetID == m.selectedTarget
	}
	return cardSelected && row.toggleCard
}

func (m *Model) renderTranscriptRow(
	c *render.Canvas,
	hits *render.HitMap,
	rowRect layout.Rect,
	vRow int,
	row transcriptRow,
	selected bool,
	th theme.Theme,
	ctx pane.Context,
) {
	if strings.HasPrefix(row.targetID, "code:") {
		m.visibleCodeTarget = row.targetID
	}
	if row.fill {
		c.Fill(rowRect, ' ', row.fillSt)
	}
	rowSel := m.isRowSelected(row, selected)
	prefixSt := row.prefixSt
	if rowSel {
		prefixSt = tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent).Bold(true)
		c.Fill(rowRect, ' ', th.SelectionStyle())
	}

	if row.prefixW > 0 && row.prefix != "" {
		c.DrawText(rowRect.X, rowRect.Y, min(row.prefixW, rowRect.W), row.prefix, prefixSt)
	}

	contentX := rowRect.X + row.prefixW
	contentW := rowRect.W - row.prefixW
	if contentW > 0 {
		rowMatches := m.searchMatchesForRow(vRow)
		if len(rowMatches) > 0 {
			m.drawSearchHighlightedRow(c, layout.Rect{X: contentX, Y: rowRect.Y, W: contentW, H: 1}, row, rowMatches, th)
		} else if row.mdLine != nil {
			if rowSel {
				hlLine := *row.mdLine
				hlLine.Fill = true
				hlLine.Style = th.SelectionStyle()
				kit.DrawRenderedLine(c, layout.Rect{X: contentX, Y: rowRect.Y, W: contentW, H: 1}, hlLine)
			} else {
				kit.DrawRenderedLine(c, layout.Rect{X: contentX, Y: rowRect.Y, W: contentW, H: 1}, *row.mdLine)
			}
		} else if len(row.runs) > 0 {
			x := contentX
			rem := contentW
			for _, sp := range row.runs {
				if rem <= 0 {
					break
				}
				st := sp.style
				if rowSel {
					st = st.Background(th.SurfaceAccent)
				}
				w := c.DrawText(x, rowRect.Y, rem, sp.text, st)
				x += w
				rem -= w
			}
		}
	}

	if hits != nil && row.codeBlockText != "" && rowRect.W >= 16 {
		copyLabel := "Copy"
		bw := kit.MeasureBadge(copyLabel)
		bx := rowRect.X + rowRect.W - bw - 1
		if bx > rowRect.X+8 {
			w := kit.DrawBadge(c, bx, rowRect.Y, bw, copyLabel, kit.ToneInfo, th)
			if w > 0 {
				hits.Add(render.HitTarget{
					Rect:   layout.Rect{X: bx, Y: rowRect.Y, W: w, H: 1},
					Kind:   render.HitButton,
					ID:     "agent:copy_code:" + row.itemID,
					Data:   copyCodeHit{text: row.codeBlockText},
					ZIndex: 7,
				})
			}
		}
	}

	if hits != nil && row.toggleCard {
		hits.Add(render.HitTarget{
			Rect:   rowRect,
			Kind:   render.HitButton,
			ID:     "agent:toggle:" + row.itemID,
			Index:  row.itemIdx,
			Data:   toggleCardHit{itemID: row.itemID, itemIdx: row.itemIdx},
			ZIndex: 5,
		})
		if row.openPath != "" && ctx.OpenFile != nil && rowRect.W >= 18 {
			openLabel := "open"
			bw := kit.MeasureBadge(openLabel)
			bx := rowRect.X + rowRect.W - bw - 1
			if bx > rowRect.X+10 {
				w := kit.DrawBadge(c, bx, rowRect.Y, bw, openLabel, kit.ToneNeutral, th)
				if w > 0 {
					hits.Add(render.HitTarget{
						Rect:   layout.Rect{X: bx, Y: rowRect.Y, W: w, H: 1},
						Kind:   render.HitButton,
						ID:     "agent:open:" + row.itemID,
						Data:   openFileHit{path: row.openPath, line: 1},
						ZIndex: 7,
					})
				}
			}
		}
	}
}

func (m *Model) drawSearchHighlightedRow(
	c *render.Canvas,
	rect layout.Rect,
	row transcriptRow,
	matches []rowSearchSpan,
	th theme.Theme,
) {
	if row.mdLine != nil && row.mdLine.Fill {
		c.Fill(rect, ' ', row.mdLine.Style)
	}
	matchSt := th.BadgeStyle(th.AccentSoft)
	activeSt := th.BadgeStyle(th.Warning)

	type seg struct {
		text  string
		style tcell.Style
	}
	var segs []seg
	if row.mdLine != nil {
		if len(row.mdLine.Runs) > 0 {
			for _, r := range row.mdLine.Runs {
				segs = append(segs, seg{text: r.Text, style: r.Style})
			}
		} else if row.mdLine.Text != "" {
			segs = append(segs, seg{text: row.mdLine.Text, style: row.mdLine.Style})
		}
	} else {
		for _, r := range row.runs {
			segs = append(segs, seg{text: r.text, style: r.style})
		}
	}

	x := rect.X
	rem := rect.W
	bytePos := 0
	mIdx := 0

	for _, s := range segs {
		if rem <= 0 {
			break
		}
		g := uniseg.NewGraphemes(s.text)
		for g.Next() {
			if rem <= 0 {
				break
			}
			str := g.Str()
			startByte := bytePos
			bytePos += len(str)

			for mIdx < len(matches) && matches[mIdx].end <= startByte {
				mIdx++
			}
			st := s.style
			if mIdx < len(matches) && startByte >= matches[mIdx].start && startByte < matches[mIdx].end {
				if matches[mIdx].active {
					st = activeSt
				} else {
					st = matchSt
				}
			}
			w := c.DrawText(x, rect.Y, rem, str, st)
			if w == 0 {
				break
			}
			x += w
			rem -= w
		}
	}
}
