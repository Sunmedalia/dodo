package agent

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type searchMatch struct {
	virtualRow int
	startByte  int
	endByte    int
}

type rowSearchSpan struct {
	start  int
	end    int
	active bool
}

type searchState struct {
	active    bool
	editing   bool
	query     string
	matches   []searchMatch
	activeIdx int
	dirty     bool
}

func (m *Model) openSearch() {
	m.closeComposerPopups()
	m.closePermissionDetails()
	m.activePicker = pickerNone
	m.search.active = true
	m.search.editing = true
	m.search.dirty = true
	m.composerFocused = false
	m.composer.Focused = false
}

func (m *Model) closeSearch() {
	m.search.active = false
	m.search.editing = false
	m.search.matches = nil
	m.search.activeIdx = -1
	m.composerFocused = true
	m.composer.Focused = true
}

func (m *Model) setSearchQuery(q string) {
	if m.search.query == q {
		return
	}
	m.search.query = q
	m.search.dirty = true
	m.recomputeSearchMatches()
	if len(m.search.matches) > 0 {
		m.search.activeIdx = 0
		m.ensureRowVisible(m.search.matches[0].virtualRow)
	}
}

func (m *Model) insertSearchText(s string) {
	var sb strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\r' || unicode.IsControl(r) {
			continue
		}
		sb.WriteRune(r)
	}
	if sb.Len() == 0 {
		return
	}
	m.setSearchQuery(m.search.query + sb.String())
}

func (m *Model) recomputeSearchMatches() {
	m.search.dirty = false
	m.search.matches = nil
	if !m.search.active || m.search.query == "" {
		m.search.activeIdx = -1
		return
	}
	m.ensureLayoutReady()
	lowerQ := strings.ToLower(m.search.query)
	qLen := len(lowerQ)

	scanRow := func(vRow int, text string) {
		if text == "" {
			return
		}
		if isASCIIAgentStr(text) && isASCIIAgentStr(m.search.query) {
			lowerL := strings.ToLower(text)
			off := 0
			for off <= len(lowerL)-qLen {
				found := strings.Index(lowerL[off:], lowerQ)
				if found < 0 {
					break
				}
				start := off + found
				m.search.matches = append(m.search.matches, searchMatch{
					virtualRow: vRow,
					startByte:  start,
					endByte:    start + qLen,
				})
				off = start + qLen
			}
			return
		}
		type runeSpan struct {
			start int
			end   int
			r     rune
		}
		var spans []runeSpan
		for pos := 0; pos < len(text); {
			r, sz := utf8.DecodeRuneInString(text[pos:])
			spans = append(spans, runeSpan{start: pos, end: pos + sz, r: r})
			pos += sz
		}
		for i := 0; i < len(spans); {
			matchedEnd := -1
			var folded strings.Builder
			for j := i; j < len(spans); j++ {
				folded.WriteString(strings.ToLower(string(spans[j].r)))
				s := folded.String()
				if len(s) == len(lowerQ) {
					if s == lowerQ {
						matchedEnd = j
					}
					break
				}
				if len(s) > len(lowerQ) || !strings.HasPrefix(lowerQ, s) {
					break
				}
			}
			if matchedEnd >= i {
				m.search.matches = append(m.search.matches, searchMatch{
					virtualRow: vRow,
					startByte:  spans[i].start,
					endByte:    spans[matchedEnd].end,
				})
				i = matchedEnd + 1
			} else {
				i++
			}
		}
	}

	for i := range m.cards {
		if i+1 >= len(m.cardOffsets) {
			break
		}
		base := m.cardOffsets[i]
		card := m.cards[i]
		for rIdx, row := range card.rows {
			scanRow(base+rIdx, row.plainText)
		}
		for dIdx, dLine := range card.diffSearchLines {
			scanRow(base+card.diffStartRow+dIdx, dLine)
		}
		tailBase := base + len(card.rows) + card.diffHeight
		for tIdx, row := range card.tailRows {
			scanRow(tailBase+tIdx, row.plainText)
		}
	}

	if len(m.search.matches) == 0 {
		m.search.activeIdx = -1
	} else if m.search.activeIdx < 0 || m.search.activeIdx >= len(m.search.matches) {
		m.search.activeIdx = 0
	}
}

func (m *Model) searchMatchesForRow(vRow int) []rowSearchSpan {
	if !m.search.active || len(m.search.matches) == 0 {
		return nil
	}
	var out []rowSearchSpan
	for i, match := range m.search.matches {
		if match.virtualRow < vRow {
			continue
		}
		if match.virtualRow > vRow {
			break
		}
		out = append(out, rowSearchSpan{
			start:  match.startByte,
			end:    match.endByte,
			active: i == m.search.activeIdx,
		})
	}
	return out
}

func (m *Model) nextSearchMatch() bool {
	if len(m.search.matches) == 0 {
		return false
	}
	m.search.activeIdx = (m.search.activeIdx + 1) % len(m.search.matches)
	m.ensureRowVisible(m.search.matches[m.search.activeIdx].virtualRow)
	return true
}

func (m *Model) prevSearchMatch() bool {
	if len(m.search.matches) == 0 {
		return false
	}
	m.search.activeIdx = (m.search.activeIdx - 1 + len(m.search.matches)) % len(m.search.matches)
	m.ensureRowVisible(m.search.matches[m.search.activeIdx].virtualRow)
	return true
}

func (m *Model) handleSearchKey(ev *tcell.EventKey) bool {
	name := kit.NormalizeKey(ev)
	if name == "escape" {
		m.closeSearch()
		return true
	}

	if !m.search.editing {
		switch name {
		case "n", "enter", "down":
			m.nextSearchMatch()
			return true
		case "N", "shift+n", "up":
			m.prevSearchMatch()
			return true
		case "/":
			m.search.editing = true
			return true
		case "backspace":
			m.search.editing = true
			m.deleteSearchRune()
			return true
		}
		return false
	}

	switch name {
	case "enter":
		m.search.editing = false
		if len(m.search.matches) > 0 {
			if m.search.activeIdx < 0 {
				m.search.activeIdx = 0
			}
			m.ensureRowVisible(m.search.matches[m.search.activeIdx].virtualRow)
		}
		return true
	case "down", "ctrl+n":
		m.nextSearchMatch()
		return true
	case "up", "ctrl+p":
		m.prevSearchMatch()
		return true
	case "backspace":
		m.deleteSearchRune()
		return true
	case "ctrl+u":
		m.setSearchQuery("")
		return true
	default:
		if s := ev.Str(); s != "" && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			m.insertSearchText(s)
			return true
		}
	}
	return true
}

func (m *Model) deleteSearchRune() {
	if m.search.query == "" {
		return
	}
	_, sz := utf8.DecodeLastRuneInString(m.search.query)
	if sz > 0 {
		m.setSearchQuery(m.search.query[:len(m.search.query)-sz])
	}
}

func (m *Model) renderSearchBar(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme, paneFocused bool) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	bg := th.PopupBG()
	barSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', barSt)

	endX := rect.X + rect.W
	rightX := endX
	drawRightBtn := func(lbl, action string) {
		bw := kit.MeasureButton(lbl)
		if rightX-bw <= rect.X+8 {
			return
		}
		rightX -= bw
		kit.DrawButton(c, hits, rightX, rect.Y, bw, kit.ButtonSpec{
			ID:     "agent:search:" + action,
			Label:  lbl,
			Tone:   kit.ToneNeutral,
			ZIndex: 35,
			Data:   searchActionHit{action: action},
		}, th)
	}
	drawRightBtn("×", "close")
	drawRightBtn("▼", "next")
	drawRightBtn("▲", "prev")

	counter := "0/0"
	if len(m.search.matches) > 0 {
		counter = fmt.Sprintf("%d/%d", m.search.activeIdx+1, len(m.search.matches))
	} else if m.search.query != "" {
		counter = "0 matches"
	}
	cw := render.MeasureWidth(counter)
	if rightX-cw-2 > rect.X+8 {
		rightX -= cw + 2
		cntSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		if len(m.search.matches) > 0 {
			cntSt = tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		}
		c.DrawText(rightX, rect.Y, cw, counter, cntSt)
	}

	x := rect.X
	leadSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
	x += c.DrawText(x, rect.Y, max(0, rightX-x), " / ", leadSt)

	avail := rightX - x - 1
	if avail <= 0 {
		return
	}
	if m.search.query == "" {
		c.DrawTextEllipsis(x, rect.Y, avail, "Find in transcript… (Enter then n/N, Esc close)", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		if paneFocused && m.search.editing {
			c.SetIMEAnchor(x, rect.Y)
		}
		return
	}
	drawn := c.DrawTextEllipsis(x, rect.Y, avail, m.search.query, barSt)
	if paneFocused && m.search.editing {
		c.SetIMEAnchor(x+min(drawn, avail-1), rect.Y)
	}
}

func isASCIIAgentStr(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
