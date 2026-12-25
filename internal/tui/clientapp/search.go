package clientapp

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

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

// SearchViewOverlay is a read-only slice of search matches passed into sub-view
// Draw methods so views highlight matches without depending on searchState or App.
type SearchViewOverlay struct {
	Active        bool
	PaneUID       string
	Matches       []SearchMatch
	Current       int
	OnWidthChange func() SearchViewOverlay
}

type searchHooks struct {
	activeTarget   func() (ViewMode, string)
	collectMatches func(view ViewMode, paneUID, lowerQ string) []SearchMatch
	scrollToMatch  func(m SearchMatch)
}

// searchState is a cohesive, independently testable collaborator owning in-pane
// incremental search state, match navigation, and keyboard editing.
type searchState struct {
	mu    sync.RWMutex
	st    SearchState
	hooks searchHooks
}

func newSearchState(hooks searchHooks) *searchState {
	return &searchState{
		st:    SearchState{Current: -1},
		hooks: hooks,
	}
}

// Snapshot returns a thread-safe copy of the current SearchState.
func (s *searchState) Snapshot() SearchState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.st
	cp.Matches = append([]SearchMatch(nil), s.st.Matches...)
	return cp
}

// OverlayFor builds a read-only SearchViewOverlay for rendering view/paneUID.
func (s *searchState) OverlayFor(view ViewMode, paneUID string, onWidthChange func() SearchViewOverlay) SearchViewOverlay {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.st.Active || s.st.View != view {
		return SearchViewOverlay{}
	}
	if paneUID != "" && s.st.PaneUID != "" && s.st.PaneUID != paneUID {
		return SearchViewOverlay{}
	}
	return SearchViewOverlay{
		Active:        true,
		PaneUID:       s.st.PaneUID,
		Matches:       append([]SearchMatch(nil), s.st.Matches...),
		Current:       s.st.Current,
		OnWidthChange: onWidthChange,
	}
}

// Active reports whether incremental search is currently active.
func (s *searchState) Active() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.st.Active
}

// Editing reports whether incremental search is currently capturing keystrokes.
func (s *searchState) Editing() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.st.Editing
}

// Locked reports whether a non-empty search query is locked for n/N navigation.
func (s *searchState) Locked() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.st.Active && s.st.Locked && s.st.Query != ""
}

// CurrentMatch returns the highlighted SearchMatch, if any.
func (s *searchState) CurrentMatch() (SearchMatch, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.st.Active || s.st.Current < 0 || s.st.Current >= len(s.st.Matches) {
		return SearchMatch{}, false
	}
	return s.st.Matches[s.st.Current], true
}

// ApplyToViewState copies search summary fields onto a LocalViewState snapshot.
func (s *searchState) ApplyToViewState(v *LocalViewState) {
	s.mu.RLock()
	v.SearchActive = s.st.Active
	v.SearchEditing = s.st.Editing
	v.SearchLocked = s.st.Locked
	v.SearchQuery = s.st.Query
	v.SearchMatchTotal = len(s.st.Matches)
	if s.st.Current >= 0 && s.st.Current < len(s.st.Matches) {
		v.SearchMatchIdx = s.st.Current + 1
	} else {
		v.SearchMatchIdx = 0
	}
	s.mu.RUnlock()
}

// Start enters incremental search editing mode for the active searchable view.
func (s *searchState) Start() bool {
	if s.hooks.activeTarget == nil {
		return false
	}
	target, paneUID := s.hooks.activeTarget()
	if target == "" {
		return false
	}
	s.mu.Lock()
	s.st = SearchState{
		Active:  true,
		Editing: true,
		Locked:  false,
		View:    target,
		PaneUID: paneUID,
		Current: -1,
	}
	s.mu.Unlock()
	return true
}

// Clear exits search mode and clears highlights.
func (s *searchState) Clear() {
	s.mu.Lock()
	s.st = SearchState{Current: -1}
	s.mu.Unlock()
}

// ClearIfViewMismatch clears search when the active searchable view no longer matches.
func (s *searchState) ClearIfViewMismatch(target ViewMode) {
	s.mu.Lock()
	if s.st.Active && target != s.st.View {
		s.st = SearchState{Current: -1}
	}
	s.mu.Unlock()
}

// ClearIfPaneChanged clears search when switching away from the searched pane.
func (s *searchState) ClearIfPaneChanged(paneUID string) {
	s.mu.Lock()
	if s.st.Active && s.st.PaneUID != "" && paneUID != "" && s.st.PaneUID != paneUID {
		s.st = SearchState{Current: -1}
	}
	s.mu.Unlock()
}

// Lock locks the current incremental query (same as pressing Enter in search mode).
func (s *searchState) Lock() {
	s.mu.Lock()
	if !s.st.Active {
		s.mu.Unlock()
		return
	}
	if strings.TrimSpace(s.st.Query) == "" {
		s.st = SearchState{Current: -1}
		s.mu.Unlock()
		return
	}
	s.st.Editing = false
	s.st.Locked = true
	s.mu.Unlock()
	s.Recompute(true)
	s.scrollToCurrent()
}

// SetQuery updates the active search query and incrementally recalculates matches.
func (s *searchState) SetQuery(query string) {
	s.mu.RLock()
	active := s.st.Active
	s.mu.RUnlock()
	if !active {
		if s.hooks.activeTarget == nil {
			return
		}
		target, paneUID := s.hooks.activeTarget()
		if target == "" {
			return
		}
		s.mu.Lock()
		if !s.st.Active {
			s.st.Active = true
			s.st.Editing = true
			s.st.View = target
			s.st.PaneUID = paneUID
		}
		s.st.Query = query
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		s.st.Query = query
		s.mu.Unlock()
	}
	s.Recompute(false)
	s.scrollToCurrent()
}

// AppendQuery appends pasted text to an active editing query and recomputes matches.
func (s *searchState) AppendQuery(text string) {
	s.mu.Lock()
	if !s.st.Active {
		s.mu.Unlock()
		return
	}
	s.st.Query += strings.ReplaceAll(text, "\n", " ")
	s.mu.Unlock()
	s.Recompute(false)
	s.scrollToCurrent()
}

// Next jumps to the next match (wrapping around).
func (s *searchState) Next() bool {
	s.mu.Lock()
	if !s.st.Active || len(s.st.Matches) == 0 {
		s.mu.Unlock()
		return false
	}
	s.st.Current = (s.st.Current + 1) % len(s.st.Matches)
	m := s.st.Matches[s.st.Current]
	s.mu.Unlock()
	if s.hooks.scrollToMatch != nil {
		s.hooks.scrollToMatch(m)
	}
	return true
}

// Prev jumps to the previous match (wrapping around).
func (s *searchState) Prev() bool {
	s.mu.Lock()
	if !s.st.Active || len(s.st.Matches) == 0 {
		s.mu.Unlock()
		return false
	}
	s.st.Current = (s.st.Current - 1 + len(s.st.Matches)) % len(s.st.Matches)
	m := s.st.Matches[s.st.Current]
	s.mu.Unlock()
	if s.hooks.scrollToMatch != nil {
		s.hooks.scrollToMatch(m)
	}
	return true
}

// RecomputeForView recomputes matches only when search is active on view.
func (s *searchState) RecomputeForView(view ViewMode, preserveIndex bool) {
	s.mu.RLock()
	match := s.st.Active && s.st.View == view
	s.mu.RUnlock()
	if match {
		s.Recompute(preserveIndex)
	}
}

// Recompute recalculates matches for the active query without holding s.mu during collection.
func (s *searchState) Recompute(preserveIndex bool) {
	s.mu.RLock()
	if !s.st.Active {
		s.mu.RUnlock()
		return
	}
	q := s.st.Query
	view := s.st.View
	paneUID := s.st.PaneUID
	s.mu.RUnlock()

	if q == "" {
		s.mu.Lock()
		if s.st.Active && s.st.Query == "" {
			s.st.Matches = nil
			s.st.Current = -1
		}
		s.mu.Unlock()
		return
	}
	var matches []SearchMatch
	if s.hooks.collectMatches != nil {
		matches = s.hooks.collectMatches(view, paneUID, strings.ToLower(q))
	}
	s.mu.Lock()
	if !s.st.Active || s.st.Query != q || s.st.View != view {
		s.mu.Unlock()
		return
	}
	prevIdx := s.st.Current
	s.st.Matches = matches
	if len(matches) == 0 {
		s.st.Current = -1
	} else if preserveIndex && prevIdx >= 0 && prevIdx < len(matches) {
		s.st.Current = prevIdx
	} else {
		s.st.Current = 0
	}
	s.mu.Unlock()
}

func (s *searchState) scrollToCurrent() {
	if m, ok := s.CurrentMatch(); ok && s.hooks.scrollToMatch != nil {
		s.hooks.scrollToMatch(m)
	}
}

// HandleEditKey processes keyboard input while typing a `/` incremental search query.
// Returns (quit, handled).
func (s *searchState) HandleEditKey(ev *tcell.EventKey) (quit bool, handled bool) {
	if ev == nil {
		return false, false
	}
	switch ev.Key() {
	case tcell.KeyCtrlQ:
		return true, true
	case tcell.KeyEscape, tcell.KeyCtrlC:
		s.Clear()
		return false, true
	case tcell.KeyEnter:
		s.Lock()
		return false, true
	case tcell.KeyDown, tcell.KeyCtrlN:
		s.Next()
		return false, true
	case tcell.KeyUp, tcell.KeyCtrlP:
		s.Prev()
		return false, true
	case tcell.KeyBackspace:
		changed := false
		s.mu.Lock()
		if len(s.st.Query) > 0 {
			rs := []rune(s.st.Query)
			s.st.Query = string(rs[:len(rs)-1])
			changed = true
		}
		s.mu.Unlock()
		if changed {
			s.Recompute(false)
			s.scrollToCurrent()
		}
		return false, true
	case tcell.KeyCtrlU:
		s.mu.Lock()
		s.st.Query = ""
		s.st.Matches = nil
		s.st.Current = -1
		s.mu.Unlock()
		return false, true
	case tcell.KeyRune:
		if ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			return false, true
		}
		s.mu.Lock()
		s.st.Query += ev.Str()
		s.mu.Unlock()
		s.Recompute(false)
		s.scrollToCurrent()
		return false, true
	}
	return false, true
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
