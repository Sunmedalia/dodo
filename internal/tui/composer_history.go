package tui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/core"
)

const (
	maxPersistedHistory  = 500
	maxComposerUndoSteps = 100
	undoCoalesceWindow   = 600 * time.Millisecond
)

type historyEntry struct {
	Text      string `json:"text"`
	Workspace string `json:"workspace,omitempty"`
	Timestamp int64  `json:"ts,omitempty"`
}

type composerHistoryStore struct {
	mu      sync.Mutex
	path    string
	entries []historyEntry
	writer  serializedFileWriter
}

func loadComposerHistoryStore(cfgPath string) *composerHistoryStore {
	s := &composerHistoryStore{}
	if strings.TrimSpace(cfgPath) == "" {
		return s
	}
	s.path = filepath.Join(filepath.Dir(cfgPath), "history.jsonl")
	f, err := os.Open(s.path)
	if err != nil {
		return s
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e historyEntry
		if json.Unmarshal([]byte(line), &e) == nil && strings.TrimSpace(e.Text) != "" {
			s.entries = append(s.entries, e)
		}
	}
	if len(s.entries) > maxPersistedHistory {
		s.entries = s.entries[len(s.entries)-maxPersistedHistory:]
	}
	return s
}

func (s *composerHistoryStore) Append(wsRoot, text string) {
	s.append(wsRoot, text, false)
}

func (s *composerHistoryStore) append(wsRoot, text string, async bool) {
	if s == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))

	s.mu.Lock()
	if n := len(s.entries); n > 0 && s.entries[n-1].Text == text && s.entries[n-1].Workspace == wsRoot {
		s.mu.Unlock()
		return
	}
	s.entries = append(s.entries, historyEntry{
		Text:      text,
		Workspace: wsRoot,
		Timestamp: time.Now().Unix(),
	})
	if len(s.entries) > maxPersistedHistory {
		s.entries = s.entries[len(s.entries)-maxPersistedHistory:]
	}
	path := s.path
	var buf strings.Builder
	if path != "" {
		for _, e := range s.entries {
			if raw, err := json.Marshal(e); err == nil {
				buf.Write(raw)
				buf.WriteByte('\n')
			}
		}
	}
	payload := []byte(buf.String())
	if async && path != "" && len(payload) > 0 {
		s.writer.Write(path, payload, 0o600, true)
	}
	s.mu.Unlock()

	if !async && path != "" && len(payload) > 0 {
		s.writer.Write(path, payload, 0o600, false)
	}
}

func (s *composerHistoryStore) TextsForWorkspace(wsRoot string) []string {
	if s == nil {
		return nil
	}
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.entries))
	for _, e := range s.entries {
		if wsRoot == "" || e.Workspace == "" || e.Workspace == wsRoot {
			out = append(out, e.Text)
		}
	}
	return out
}

func historyDisplayLine(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", " ↵ ")
}

type histSearchHit struct {
	text    string
	matches []int
	score   int
}

func (s *composerHistoryStore) Search(wsRoot, query string, sessionHistory []string) []histSearchHit {
	wsRoot = filepath.Clean(strings.TrimSpace(wsRoot))
	type cand struct {
		text    string
		recency int
		sameWS  bool
	}
	seen := map[string]int{}
	var all []cand
	add := func(text string, sameWS bool) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		if idx, ok := seen[text]; ok {
			// Keep the newest recency & workspace match.
			all[idx].recency = len(all)
			if sameWS {
				all[idx].sameWS = true
			}
			return
		}
		seen[text] = len(all)
		all = append(all, cand{text: text, recency: len(all), sameWS: sameWS})
	}
	if s != nil {
		s.mu.Lock()
		for _, e := range s.entries {
			add(e.Text, wsRoot != "" && e.Workspace == wsRoot)
		}
		s.mu.Unlock()
	}
	for _, t := range sessionHistory {
		add(t, true)
	}

	q := strings.TrimSpace(query)
	var hits []histSearchHit
	for i := len(all) - 1; i >= 0; i-- {
		c := all[i]
		wsBonus := 0
		if c.sameWS {
			wsBonus = 25
		}
		if q == "" {
			hits = append(hits, histSearchHit{
				text:  c.text,
				score: c.recency*2 + wsBonus,
			})
			continue
		}
		singleLine := historyDisplayLine(c.text)
		if res := fuzzyScore(q, singleLine, false); res.matched {
			hits = append(hits, histSearchHit{
				text:    c.text,
				matches: res.indices,
				score:   res.score + wsBonus + min(30, c.recency/4),
			})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return hits[i].score > hits[j].score
	})
	if len(hits) > 50 {
		hits = hits[:50]
	}
	return hits
}

// --- Composer Undo/Redo ---

type composerEditKind uint8

const (
	editKindOther composerEditKind = iota
	editKindInsertChar
	editKindDeleteChar
)

type composerUndoEntry struct {
	text         string
	cursor       int
	pastedChunks []pastedTextChunk
	kind         composerEditKind
	at           time.Time
}

func (v *composerBuffer) recordUndo(kind composerEditKind) {
	now := time.Now()
	curText := string(v.input)
	if n := len(v.undoStack); n > 0 {
		last := v.undoStack[n-1]
		if last.text == curText && last.cursor == v.cursor && slices.Equal(last.pastedChunks, v.pastedChunks) {
			return
		}
		// Coalesce rapid single-character typing/backspacing into one undo step.
		if (kind == editKindInsertChar || kind == editKindDeleteChar) &&
			last.kind == kind &&
			now.Sub(last.at) <= undoCoalesceWindow {
			v.undoStack[n-1].at = now
			v.redoStack = nil
			return
		}
	}
	v.undoStack = append(v.undoStack, composerUndoEntry{
		text:         curText,
		cursor:       v.cursor,
		pastedChunks: clonePastedChunks(v.pastedChunks),
		kind:         kind,
		at:           now,
	})
	if len(v.undoStack) > maxComposerUndoSteps {
		v.undoStack = v.undoStack[len(v.undoStack)-maxComposerUndoSteps:]
	}
	v.redoStack = nil
}

func (v *composerBuffer) undo() bool {
	if len(v.undoStack) == 0 {
		return false
	}
	v.redoStack = append(v.redoStack, composerUndoEntry{
		text:         string(v.input),
		cursor:       v.cursor,
		pastedChunks: clonePastedChunks(v.pastedChunks),
	})
	top := v.undoStack[len(v.undoStack)-1]
	v.undoStack = v.undoStack[:len(v.undoStack)-1]
	v.input = []rune(top.text)
	v.cursor = min(len(v.input), max(0, top.cursor))
	v.pastedChunks = clonePastedChunks(top.pastedChunks)
	for _, ch := range v.pastedChunks {
		if ch.ID >= v.nextPasteID {
			v.nextPasteID = ch.ID + 1
		}
	}
	v.pruneOrphanedPastedChunks()
	v.histIdx = -1
	v.desiredCol = -1
	return true
}

func (v *composerBuffer) redo() bool {
	if len(v.redoStack) == 0 {
		return false
	}
	v.undoStack = append(v.undoStack, composerUndoEntry{
		text:         string(v.input),
		cursor:       v.cursor,
		pastedChunks: clonePastedChunks(v.pastedChunks),
	})
	top := v.redoStack[len(v.redoStack)-1]
	v.redoStack = v.redoStack[:len(v.redoStack)-1]
	v.input = []rune(top.text)
	v.cursor = min(len(v.input), max(0, top.cursor))
	v.pastedChunks = clonePastedChunks(top.pastedChunks)
	for _, ch := range v.pastedChunks {
		if ch.ID >= v.nextPasteID {
			v.nextPasteID = ch.ID + 1
		}
	}
	v.pruneOrphanedPastedChunks()
	v.histIdx = -1
	v.desiredCol = -1
	return true
}

// --- Reverse History Search (Ctrl+R) ---

func (c *composerController) startHistorySearchFor(ws *core.Workspace, v *composerBuffer) {
	v.histSearchActive = true
	v.histSearchDraft = string(v.input)
	v.histSearchDraftCursor = v.cursor
	v.histSearchInput.Clear()
	v.histSearchIdx = 0
	c.refreshHistorySearchFor(ws, v)
}

func (c *composerController) startHistorySearch(ws *core.Workspace, v *agentPaneView) {
	v.acMode = ""
	v.acItems = nil
	c.startHistorySearchFor(ws, &v.composerBuffer)
}

func (c *composerController) refreshHistorySearchFor(ws *core.Workspace, v *composerBuffer) {
	a := c.a
	wsRoot := ""
	if ws != nil {
		wsRoot = ws.Root
	}
	v.histSearchHits = a.compHistory.Search(wsRoot, v.histSearchInput.Value(), v.history)
	if v.histSearchIdx >= len(v.histSearchHits) {
		v.histSearchIdx = max(0, len(v.histSearchHits)-1)
	}
}

func (c *composerController) refreshHistorySearch(ws *core.Workspace, v *agentPaneView) {
	c.refreshHistorySearchFor(ws, &v.composerBuffer)
}

func (c *composerController) acceptHistorySearchFor(v *composerBuffer, after func()) {
	if v.histSearchIdx >= 0 && v.histSearchIdx < len(v.histSearchHits) {
		v.recordUndo(editKindOther)
		v.input = []rune(v.histSearchHits[v.histSearchIdx].text)
		v.pastedChunks = nil
		v.pruneOrphanedPastedChunks()
		v.cursor = len(v.input)
		v.histIdx = -1
		v.desiredCol = -1
	}
	v.histSearchActive = false
	v.histSearchHits = nil
	v.histSearchRect = core.Rect{}
	if after != nil {
		after()
	}
}

func (c *composerController) acceptHistorySearch(ws *core.Workspace, v *agentPaneView) {
	a := c.a
	c.acceptHistorySearchFor(&v.composerBuffer, func() {
		a.agentCtrl.refreshAgentAutocomplete(ws, v)
	})
}

func (c *composerController) cancelHistorySearchFor(v *composerBuffer) {
	v.input = []rune(v.histSearchDraft)
	v.cursor = min(len(v.input), max(0, v.histSearchDraftCursor))
	v.histSearchActive = false
	v.histSearchHits = nil
	v.histSearchRect = core.Rect{}
}

func (c *composerController) cancelHistorySearch(v *agentPaneView) {
	c.cancelHistorySearchFor(&v.composerBuffer)
}

func (c *composerController) drawAgentHistorySearch(compRect core.Rect, ws *core.Workspace, v *agentPaneView) {
	c.drawComposerHistorySearch(1, compRect, &v.composerBuffer, func() {
		c.acceptHistorySearch(ws, v)
	})
}

func (c *composerController) drawComposerHistorySearch(minY int, compRect core.Rect, v *composerBuffer, onAccept func()) {
	a := c.a
	v.histSearchRect = core.Rect{}
	topBound := max(1, minY)
	maxRows := min(5, compRect.Y-topBound-3)
	if maxRows <= 0 {
		return
	}
	rows := min(maxRows, max(1, len(v.histSearchHits)))
	popW := min(compRect.W-2, 72)
	popH := rows + 3 // frame(2) + search input(1) + hits(rows)
	popY := max(topBound, compRect.Y-popH)
	popR := core.Rect{X: compRect.X + 1, Y: popY, W: popW, H: popH}
	v.histSearchRect = popR

	a.fill(popR, a.styles.Raised)
	badge := "Enter insert · Esc cancel"
	if len(v.histSearchHits) > 0 {
		badge = fmt.Sprintf("%d/%d · Enter insert", v.histSearchIdx+1, len(v.histSearchHits))
	}
	inner := a.drawPaneFrame(popR, "History Search (Ctrl+R)", badge, a.styles.Muted, true, 0)
	if inner.W <= 2 || inner.H < 2 {
		return
	}

	// Search input line
	inR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
	a.fill(inR, a.styles.Surface)
	pw := a.put(inR.X+1, inR.Y, max(0, inR.W-2), "r> ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	cx := v.histSearchInput.Render(
		a,
		inR.X+1+pw, inR.Y, max(0, inR.W-2-pw),
		a.styles.Surface.Foreground(a.palette.FG),
		a.styles.Surface.Foreground(a.palette.Muted),
		"Type to fuzzy-search past prompts…",
		false,
	)
	if a.screen != nil && a.modal == nil {
		a.screen.ShowCursor(cx, inR.Y)
	}

	if len(v.histSearchHits) == 0 {
		a.put(inner.X+1, inner.Y+1, max(0, inner.W-2), "No matching history", a.styles.Muted)
		return
	}
	start := max(0, v.histSearchIdx-rows+1)
	for i := 0; i < rows && start+i < len(v.histSearchHits); i++ {
		idx := start + i
		hit := v.histSearchHits[idx]
		st := a.styles.Raised
		if idx == v.histSearchIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(core.Rect{X: inner.X, Y: inner.Y + 1 + i, W: inner.W, H: 1}, st)
		}
		singleLine := historyDisplayLine(hit.text)
		hiSt := st.Foreground(a.palette.Accent).Bold(true)
		a.putHighlighted(inner.X+1, inner.Y+1+i, max(0, inner.W-2), singleLine, hit.matches, st, hiSt)
		itemIdx := idx
		a.registerClick(core.Rect{X: inner.X, Y: inner.Y + 1 + i, W: inner.W, H: 1}, func() {
			v.histSearchIdx = itemIdx
			if onAccept != nil {
				onAccept()
			}
		})
	}
}
