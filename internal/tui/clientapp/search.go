package clientapp

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// SearchMatch identifies a single case-insensitive match within a searchable pane.
type SearchMatch struct {
	View    ViewMode
	PaneUID string
	LineIdx int    // logical line index (or -1 for hunk header in review)
	ColByte int    // byte offset inside plain line text
	LenByte int    // byte length inside plain line text
	Text    string // full plain line text
	Snippet string // matched substring preserving original case
	FileIdx int    // ViewReview file index
	HunkIdx int    // ViewReview hunk index
	ItemIdx int    // ViewAgent transcript item index
}

// SearchState holds client-local in-pane incremental search state.
type SearchState struct {
	Active  bool
	Editing bool
	Locked  bool
	View    ViewMode
	PaneUID string
	Query   string
	Matches []SearchMatch
	Current int // 0-based index into Matches, or -1 if none
}

// SearchState returns a thread-safe copy of the current in-pane search state.
func (a *App) SearchState() SearchState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cp := a.search
	cp.Matches = append([]SearchMatch(nil), a.search.Matches...)
	return cp
}

// StartSearch enters incremental search editing mode for Agent, Terminal, or Review views.
func (a *App) StartSearch() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	target := a.activeSearchViewLocked()
	if target == "" {
		return false
	}
	a.search = SearchState{
		Active:  true,
		Editing: true,
		Locked:  false,
		View:    target,
		PaneUID: a.view.FocusedPaneUID,
		Current: -1,
	}
	a.syncSearchToViewLocked()
	return true
}

// ClearSearch exits search mode and clears highlights.
func (a *App) ClearSearch() {
	a.mu.Lock()
	a.clearSearchLocked()
	a.mu.Unlock()
}

func (a *App) clearSearchLocked() {
	a.search = SearchState{Current: -1}
	a.syncSearchToViewLocked()
}

// LockSearch locks the current incremental query (same as pressing Enter in search mode).
func (a *App) LockSearch() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.search.Active {
		return
	}
	if strings.TrimSpace(a.search.Query) == "" {
		a.clearSearchLocked()
		return
	}
	a.search.Editing = false
	a.search.Locked = true
	a.recomputeSearchLocked(true)
	a.scrollToCurrentMatchLocked()
	a.syncSearchToViewLocked()
}

// SetSearchQuery updates the active search query and incrementally recalculates matches.
func (a *App) SetSearchQuery(query string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.search.Active {
		target := a.activeSearchViewLocked()
		if target == "" {
			return
		}
		a.search.Active = true
		a.search.Editing = true
		a.search.View = target
		a.search.PaneUID = a.view.FocusedPaneUID
	}
	a.search.Query = query
	a.recomputeSearchLocked(false)
	a.scrollToCurrentMatchLocked()
	a.syncSearchToViewLocked()
}

// NextSearchMatch jumps to the next match (wrapping around).
func (a *App) NextSearchMatch() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.search.Active || len(a.search.Matches) == 0 {
		return false
	}
	a.search.Current = (a.search.Current + 1) % len(a.search.Matches)
	a.scrollToCurrentMatchLocked()
	a.syncSearchToViewLocked()
	return true
}

// PrevSearchMatch jumps to the previous match (wrapping around).
func (a *App) PrevSearchMatch() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.search.Active || len(a.search.Matches) == 0 {
		return false
	}
	a.search.Current = (a.search.Current - 1 + len(a.search.Matches)) % len(a.search.Matches)
	a.scrollToCurrentMatchLocked()
	a.syncSearchToViewLocked()
	return true
}

func (a *App) activeSearchViewLocked() ViewMode {
	switch a.view.ActiveView {
	case ViewAgent, ViewTerminal, ViewReview:
		return a.view.ActiveView
	case ViewWorkbench:
		if p := a.paneByUIDLocked(a.view.FocusedPaneUID); p != nil {
			switch p.Kind {
			case "agent":
				return ViewAgent
			case "terminal":
				return ViewTerminal
			case "diff":
				return ViewReview
			}
		}
		return ViewAgent
	default:
		return ""
	}
}

func (a *App) syncSearchToViewLocked() {
	a.view.SearchActive = a.search.Active
	a.view.SearchEditing = a.search.Editing
	a.view.SearchLocked = a.search.Locked
	a.view.SearchQuery = a.search.Query
	a.view.SearchMatchTotal = len(a.search.Matches)
	if a.search.Current >= 0 && a.search.Current < len(a.search.Matches) {
		a.view.SearchMatchIdx = a.search.Current + 1
	} else {
		a.view.SearchMatchIdx = 0
	}
}

// handleSearchEditKey processes keyboard input while typing a `/` incremental search query.
// Returns (quit, handled).
func (a *App) handleSearchEditKey(ev *tcell.EventKey) (quit bool, handled bool) {
	if ev == nil {
		return false, false
	}
	switch ev.Key() {
	case tcell.KeyCtrlQ:
		return true, true
	case tcell.KeyEscape, tcell.KeyCtrlC:
		a.ClearSearch()
		return false, true
	case tcell.KeyEnter:
		a.LockSearch()
		return false, true
	case tcell.KeyDown, tcell.KeyCtrlN:
		a.NextSearchMatch()
		return false, true
	case tcell.KeyUp, tcell.KeyCtrlP:
		a.PrevSearchMatch()
		return false, true
	case tcell.KeyBackspace:
		a.mu.Lock()
		if len(a.search.Query) > 0 {
			rs := []rune(a.search.Query)
			a.search.Query = string(rs[:len(rs)-1])
			a.recomputeSearchLocked(false)
			a.scrollToCurrentMatchLocked()
			a.syncSearchToViewLocked()
		}
		a.mu.Unlock()
		return false, true
	case tcell.KeyCtrlU:
		a.mu.Lock()
		a.search.Query = ""
		a.search.Matches = nil
		a.search.Current = -1
		a.syncSearchToViewLocked()
		a.mu.Unlock()
		return false, true
	case tcell.KeyRune:
		if ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			return false, true
		}
		a.mu.Lock()
		a.search.Query += ev.Str()
		a.recomputeSearchLocked(false)
		a.scrollToCurrentMatchLocked()
		a.syncSearchToViewLocked()
		a.mu.Unlock()
		return false, true
	}
	return false, true
}

func (a *App) recomputeSearchLocked(preserveIndex bool) {
	if !a.search.Active {
		return
	}
	q := a.search.Query
	if q == "" {
		a.search.Matches = nil
		a.search.Current = -1
		a.syncSearchToViewLocked()
		return
	}
	lowerQ := strings.ToLower(q)
	prevIdx := a.search.Current
	var matches []SearchMatch
	switch a.search.View {
	case ViewAgent:
		matches = a.collectAgentMatchesLocked(lowerQ)
	case ViewTerminal:
		matches = a.collectTerminalMatchesLocked(lowerQ)
	case ViewReview:
		matches = a.collectReviewMatchesLocked(lowerQ)
	}
	a.search.Matches = matches
	if len(matches) == 0 {
		a.search.Current = -1
	} else if preserveIndex && prevIdx >= 0 && prevIdx < len(matches) {
		a.search.Current = prevIdx
	} else {
		a.search.Current = 0
	}
	a.syncSearchToViewLocked()
}

func (a *App) collectAgentMatchesLocked(lowerQ string) []SearchMatch {
	paneUID := a.search.PaneUID
	if paneUID == "" {
		paneUID = a.view.FocusedPaneUID
	}
	ag := a.agent
	if paneUID != "" && a.agents != nil {
		if cached, ok := a.agents[paneUID]; ok {
			ag = cached
		}
	}
	var expanded map[string]bool
	if st := a.paneStates[paneUID]; st != nil {
		expanded = st.ExpandedItems
	}
	w := a.agentRenderW
	if w <= 0 {
		w = 80
	}
	lines := a.buildAgentLinesLocked(ag, expanded, w)
	var out []SearchMatch
	for li, ln := range lines {
		for _, span := range findLineMatches(ln.plain, lowerQ) {
			out = append(out, SearchMatch{
				View:    ViewAgent,
				PaneUID: paneUID,
				LineIdx: li,
				ColByte: span[0],
				LenByte: span[1],
				Text:    ln.plain,
				Snippet: ln.plain[span[0] : span[0]+span[1]],
				ItemIdx: ln.itemIdx,
			})
		}
	}
	return out
}

func (a *App) collectTerminalMatchesLocked(lowerQ string) []SearchMatch {
	paneUID := a.search.PaneUID
	if paneUID == "" {
		paneUID = a.view.FocusedPaneUID
	}
	term := a.terminal
	if paneUID != "" && a.terminals != nil {
		if cached, ok := a.terminals[paneUID]; ok {
			term = cached
		}
	}
	var out []SearchMatch
	for li, raw := range term.Lines {
		plain := stripANSI(raw)
		for _, span := range findLineMatches(plain, lowerQ) {
			out = append(out, SearchMatch{
				View:    ViewTerminal,
				PaneUID: paneUID,
				LineIdx: li,
				ColByte: span[0],
				LenByte: span[1],
				Text:    plain,
				Snippet: plain[span[0] : span[0]+span[1]],
			})
		}
	}
	return out
}

func (a *App) collectReviewMatchesLocked(lowerQ string) []SearchMatch {
	var out []SearchMatch
	for fi, f := range a.review.Files {
		for hi, h := range f.Hunks {
			exp := a.expandedHunks[reviewExpandKey(f.Path, f.Revision, hi)]
			// Match hunk header too.
			hdr := fmt.Sprintf("Hunk #%d %s", hi+1, h.Header)
			for _, span := range findLineMatches(hdr, lowerQ) {
				out = append(out, SearchMatch{
					View:    ViewReview,
					FileIdx: fi,
					HunkIdx: hi,
					LineIdx: -1,
					ColByte: span[0],
					LenByte: span[1],
					Text:    hdr,
					Snippet: hdr[span[0] : span[0]+span[1]],
				})
			}
			lineIdx := 0
			scanLines := func(lines []appport.ReviewDiffLine) {
				for _, ln := range lines {
					for _, span := range findLineMatches(ln.Text, lowerQ) {
						out = append(out, SearchMatch{
							View:    ViewReview,
							FileIdx: fi,
							HunkIdx: hi,
							LineIdx: lineIdx,
							ColByte: span[0],
							LenByte: span[1],
							Text:    ln.Text,
							Snippet: ln.Text[span[0] : span[0]+span[1]],
						})
					}
					lineIdx++
				}
			}
			scanLines(exp.Above)
			scanLines(h.Lines)
			scanLines(exp.Below)
		}
	}
	return out
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// findLineMatches finds all non-overlapping case-insensitive byte spans [start, length]
// of lowerQuery inside plain, preserving exact UTF-8 rune boundaries even across
// multi-rune or byte-length-changing Unicode case folds (such as U+0130 'İ').
func findLineMatches(plain, lowerQuery string) [][2]int {
	if plain == "" || lowerQuery == "" {
		return nil
	}
	if isASCIIString(plain) && isASCIIString(lowerQuery) {
		lower := strings.ToLower(plain)
		var spans [][2]int
		off := 0
		for off <= len(lower)-len(lowerQuery) {
			idx := strings.Index(lower[off:], lowerQuery)
			if idx < 0 {
				break
			}
			start := off + idx
			spans = append(spans, [2]int{start, len(lowerQuery)})
			off = start + len(lowerQuery)
		}
		return spans
	}

	var folded strings.Builder
	folded.Grow(len(plain))
	origStart := make([]int, 0, len(plain))
	origEnd := make([]int, 0, len(plain))
	for byteIdx, r := range plain {
		rLen := utf8.RuneLen(r)
		if rLen < 1 {
			rLen = 1
		}
		f := strings.ToLower(string(r))
		folded.WriteString(f)
		for k := 0; k < len(f); k++ {
			origStart = append(origStart, byteIdx)
			origEnd = append(origEnd, byteIdx+rLen)
		}
	}
	foldedStr := folded.String()
	var spans [][2]int
	off := 0
	lastOrigEnd := 0
	for off <= len(foldedStr)-len(lowerQuery) {
		idx := strings.Index(foldedStr[off:], lowerQuery)
		if idx < 0 {
			break
		}
		fStart := off + idx
		fEnd := fStart + len(lowerQuery)
		s := origStart[fStart]
		e := origEnd[fEnd-1]
		if s >= lastOrigEnd && e > s && e <= len(plain) {
			spans = append(spans, [2]int{s, e - s})
			lastOrigEnd = e
		}
		off = fEnd
	}
	return spans
}

func (a *App) scrollToCurrentMatchLocked() {
	if !a.search.Active || a.search.Current < 0 || a.search.Current >= len(a.search.Matches) {
		return
	}
	m := a.search.Matches[a.search.Current]
	switch m.View {
	case ViewAgent:
		bodyH := a.agentBodyH
		if bodyH <= 0 {
			bodyH = 16
		}
		target := max(0, m.LineIdx-bodyH/2)
		if a.agentLineCount > 0 {
			maxScroll := max(0, a.agentLineCount-bodyH)
			if target > maxScroll {
				target = maxScroll
			}
		}
		a.view.ScrollOffset = target
		a.saveViewToFocusedPaneStateLocked()
	case ViewTerminal:
		term := a.terminal
		if m.PaneUID != "" && a.terminals != nil {
			if cached, ok := a.terminals[m.PaneUID]; ok {
				term = cached
			}
		}
		bodyH := a.termBodyH
		if bodyH <= 0 {
			bodyH = 16
		}
		total := len(term.Lines)
		maxScroll := max(0, total-bodyH)
		desiredStart := max(0, min(maxScroll, m.LineIdx-bodyH/2))
		a.view.TermScrollOffset = max(0, total-bodyH-desiredStart)
		a.view.TermSelectedLine = m.LineIdx
		a.saveViewToFocusedPaneStateLocked()
	case ViewReview:
		a.view.SelectedReviewIdx = m.FileIdx
		a.view.SelectedHunkIdx = m.HunkIdx
		if m.LineIdx < 0 {
			a.reviewScroll = 0
		} else {
			bodyH := a.reviewBodyH
			if bodyH <= 0 {
				bodyH = 12
			}
			a.reviewScroll = max(0, m.LineIdx-bodyH/2)
		}
	}
}

func searchCounterLabel(st SearchState) string {
	if !st.Active {
		return ""
	}
	if len(st.Matches) == 0 || st.Current < 0 {
		return "[0/0]"
	}
	return fmt.Sprintf("[%d/%d]", st.Current+1, len(st.Matches))
}

func drawSearchBar(scr tcell.Screen, y, w int, st SearchState, th Theme) {
	if scr == nil || y < 0 || w <= 0 || !st.Active {
		return
	}
	fillRow(scr, y, w, th.SearchBar)
	x := 0
	prefix := " /"
	if st.Locked {
		prefix = " Search: /"
	}
	drawClippedText(scr, x, y, w-x, prefix, th.SearchQuery)
	x += uniseg.StringWidth(prefix)

	qText := st.Query
	if st.Editing {
		qText += "█"
	}
	if qText != "" && x < w {
		drawClippedText(scr, x, y, w-x, qText, th.SearchQuery)
		x += uniseg.StringWidth(qText)
	}

	counter := "  " + searchCounterLabel(st)
	cStyle := th.SearchCounter
	if st.Query != "" && len(st.Matches) == 0 {
		cStyle = th.SearchNoMatch
	}
	if x < w {
		drawClippedText(scr, x, y, w-x, counter, cStyle)
		x += uniseg.StringWidth(counter)
	}

	hint := "  Enter:lock · Esc:clear · ↑/↓:jump"
	if st.Locked {
		if st.View == ViewAgent {
			hint = "  n/N:next/prev · Alt+Y:copy · Ctrl+F:new · Esc:clear"
		} else {
			hint = "  n/N:next/prev · y:copy · /:new · Esc:clear"
		}
	}
	if x < w {
		drawClippedText(scr, x, y, w-x, hint, th.HeaderMeta)
	}
}

// highlightLineMatches overlays search match highlight styles onto already-drawn cells
// on row y starting at screen column x0, matching byte spans inside plain.
func highlightLineMatches(scr tcell.Screen, x0, y, maxW int, plain string, matches []SearchMatch, currentIdx int, colShift int, th Theme) {
	if scr == nil || len(matches) == 0 || maxW <= 0 || y < 0 {
		return
	}
	sw, sh := scr.Size()
	if y >= sh || x0 >= sw {
		return
	}
	limit := min(x0+maxW, sw)
	// Walk graphemes of plain once, checking whether each grapheme's byte offset falls in any match.
	col := colShift
	gr := uniseg.NewGraphemes(plain)
	for gr.Next() {
		fromByte, _ := gr.Positions()
		gw := gr.Width()
		if gw < 1 {
			gw = 1
		}
		if x0+col+gw > limit {
			break
		}
		matched := false
		isCurrent := false
		for i, m := range matches {
			if fromByte >= m.ColByte && fromByte < m.ColByte+m.LenByte {
				matched = true
				if i == currentIdx {
					isCurrent = true
					break
				}
			}
		}
		if matched && x0+col >= 0 {
			st := th.SearchMatch
			if isCurrent {
				st = th.SearchMatchCurrent
			}
			ch, _, _ := scr.Get(x0+col, y)
			if ch == "" {
				ch = " "
			}
			scr.Put(x0+col, y, ch, st)
		}
		col += gw
	}
}

// stripANSI removes ANSI CSI/OSC/DCS/2-byte escape sequences and normalizes tabs/control runes
// to single spaces so display columns match drawANSILine 1-to-1.
func stripANSI(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	i := 0
	for i < len(line) {
		if line[i] == 0x1b {
			if i+1 >= len(line) {
				break
			}
			switch line[i+1] {
			case '[':
				j := i + 2
				for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
					j++
				}
				if j < len(line) {
					i = j + 1
				} else {
					i = len(line)
				}
			case ']':
				j := i + 2
				for j < len(line) {
					if line[j] == 0x07 {
						j++
						break
					}
					if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			case 'P', '^', '_', 'X':
				j := i + 2
				for j < len(line) {
					if line[j] == 0x1b && j+1 < len(line) && line[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			case '(', ')', '*', '+', '#', '%':
				if i+2 < len(line) {
					i += 3
				} else {
					i = len(line)
				}
			default:
				i += 2
			}
			continue
		}
		nextEsc := strings.IndexByte(line[i:], 0x1b)
		var seg string
		if nextEsc < 0 {
			seg = line[i:]
			i = len(line)
		} else {
			seg = line[i : i+nextEsc]
			i += nextEsc
		}
		for _, r := range seg {
			if r == '\t' || r < 32 || r == 127 {
				b.WriteByte(' ')
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
