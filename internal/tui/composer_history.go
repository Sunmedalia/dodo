package tui

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/core"
)

const (
	maxPersistedHistory   = 500
	maxComposerUndoSteps  = 100
	maxComposerImages     = 4
	maxAttachmentImgBytes = 10 * 1024 * 1024 // 10 MiB
	undoCoalesceWindow    = 600 * time.Millisecond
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
	s.mu.Unlock()

	if path != "" {
		_ = writeFileAtomic(path, []byte(buf.String()), 0o600)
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
		singleLine := strings.ReplaceAll(c.text, "\n", " ")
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
	text   string
	cursor int
	kind   composerEditKind
	at     time.Time
}

func (v *agentPaneView) recordUndo(kind composerEditKind) {
	now := time.Now()
	curText := string(v.input)
	if n := len(v.undoStack); n > 0 {
		last := v.undoStack[n-1]
		if last.text == curText && last.cursor == v.cursor {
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
		text:   curText,
		cursor: v.cursor,
		kind:   kind,
		at:     now,
	})
	if len(v.undoStack) > maxComposerUndoSteps {
		v.undoStack = v.undoStack[len(v.undoStack)-maxComposerUndoSteps:]
	}
	v.redoStack = nil
}

func (v *agentPaneView) undo() bool {
	if len(v.undoStack) == 0 {
		return false
	}
	v.redoStack = append(v.redoStack, composerUndoEntry{
		text:   string(v.input),
		cursor: v.cursor,
	})
	top := v.undoStack[len(v.undoStack)-1]
	v.undoStack = v.undoStack[:len(v.undoStack)-1]
	v.input = []rune(top.text)
	v.cursor = min(len(v.input), max(0, top.cursor))
	v.histIdx = -1
	v.desiredCol = -1
	return true
}

func (v *agentPaneView) redo() bool {
	if len(v.redoStack) == 0 {
		return false
	}
	v.undoStack = append(v.undoStack, composerUndoEntry{
		text:   string(v.input),
		cursor: v.cursor,
	})
	top := v.redoStack[len(v.redoStack)-1]
	v.redoStack = v.redoStack[:len(v.redoStack)-1]
	v.input = []rune(top.text)
	v.cursor = min(len(v.input), max(0, top.cursor))
	v.histIdx = -1
	v.desiredCol = -1
	return true
}

// --- Dragged File / Image Path Attachments ---

type composerAttachment struct {
	Path     string
	Label    string
	MimeType string
	Data     string // base64 for image attachments
	Size     int
	IsImage  bool
	TempFile bool
}

func imageMIMEForPath(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return ""
	}
}

// parseDraggedPaths parses shell-escaped, quoted, or file:// paths dropped
// onto the terminal via bracketed paste. Returns nil unless EVERY token maps
// to an existing regular file on disk.
func parseDraggedPaths(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, '\n') {
		return nil
	}
	tokens := splitShellPathTokens(s)
	if len(tokens) == 0 || len(tokens) > 8 {
		return nil
	}
	paths := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		p := tok
		if strings.HasPrefix(p, "file://") {
			if u, err := url.Parse(p); err == nil && u.Path != "" {
				p = u.Path
			}
		}
		if !filepath.IsAbs(p) && !strings.HasPrefix(p, "~/") {
			return nil
		}
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || !st.Mode().IsRegular() {
			return nil
		}
		paths = append(paths, filepath.Clean(p))
	}
	return paths
}

func splitShellPathTokens(s string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false

	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if inDouble {
			if r == '"' {
				inDouble = false
			} else if r == '\\' {
				escaped = true
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\\':
			escaped = true
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case ' ', '\t':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	if inSingle || inDouble || escaped {
		return nil
	}
	flush()
	return out
}

func (a *App) tryAttachDraggedPaths(ws *core.Workspace, v *agentPaneView, raw string) bool {
	paths := parseDraggedPaths(raw)
	if len(paths) == 0 {
		return false
	}
	wsRoot := ""
	if ws != nil {
		wsRoot = filepath.Clean(ws.Root)
	}
	v.recordUndo(editKindOther)
	attachedImages := 0
	attachedFiles := 0

	for _, abs := range paths {
		if mime := imageMIMEForPath(abs); mime != "" {
			if err := v.attachImageFile(abs, mime, false); err != nil {
				a.Toast(err.Error())
			} else {
				attachedImages++
			}
			continue
		}
		// Text/code file inside workspace -> insert clean @relpath reference.
		if wsRoot != "" {
			if rel, err := filepath.Rel(wsRoot, abs); err == nil && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
				rel = filepath.ToSlash(rel)
				if v.cursor > 0 && v.input[v.cursor-1] != ' ' && v.input[v.cursor-1] != '\n' {
					v.insertText(" ")
				}
				v.insertText(mentionPath(rel) + " ")
				a.recordMRUFile(wsRoot, rel)
				attachedFiles++
				continue
			}
		}
		// External non-image file -> attach as a removable file chip.
		v.attachments = append(v.attachments, composerAttachment{
			Path:  abs,
			Label: filepath.Base(abs),
		})
		attachedFiles++
	}

	if attachedImages > 0 && attachedFiles > 0 {
		a.Toast(fmt.Sprintf("Attached %d image(s) and %d file(s)", attachedImages, attachedFiles))
	} else if attachedImages > 0 {
		a.Toast(fmt.Sprintf("Attached %d image(s)", attachedImages))
	} else if attachedFiles > 0 {
		a.Toast(fmt.Sprintf("Attached %d file path(s)", attachedFiles))
	}
	return true
}

func (v *agentPaneView) attachImageFile(path, mime string, tempFile bool) error {
	imgCount := 0
	for _, att := range v.attachments {
		if att.IsImage {
			imgCount++
		}
	}
	if imgCount >= maxComposerImages {
		return fmt.Errorf("max %d images per message", maxComposerImages)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read image failed: %w", err)
	}
	if len(data) == 0 {
		return fmt.Errorf("empty image file")
	}
	if len(data) > maxAttachmentImgBytes {
		return fmt.Errorf("image exceeds 10 MiB limit")
	}
	if detected := clipboard.DetectImageMIME(data); detected != "" {
		mime = detected
	}
	if mime == "" {
		mime = "image/png"
	}
	v.attachments = append(v.attachments, composerAttachment{
		Path:     path,
		Label:    filepath.Base(path),
		MimeType: mime,
		Data:     base64.StdEncoding.EncodeToString(data),
		Size:     len(data),
		IsImage:  true,
		TempFile: tempFile,
	})
	return nil
}

func (v *agentPaneView) attachImageBytes(data []byte, mime string) error {
	imgCount := 0
	for _, att := range v.attachments {
		if att.IsImage {
			imgCount++
		}
	}
	if imgCount >= maxComposerImages {
		return fmt.Errorf("max %d images per message", maxComposerImages)
	}
	if len(data) == 0 || len(data) > maxAttachmentImgBytes {
		return fmt.Errorf("clipboard image empty or exceeds 10 MiB")
	}
	ext := ".png"
	switch mime {
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	}
	tmp, err := os.CreateTemp("", "dodo-img-*"+ext)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	_ = tmp.Close()

	label := fmt.Sprintf("image-%d%s", imgCount+1, ext)
	v.attachments = append(v.attachments, composerAttachment{
		Path:     tmpPath,
		Label:    label,
		MimeType: mime,
		Data:     base64.StdEncoding.EncodeToString(data),
		Size:     len(data),
		IsImage:  true,
		TempFile: true,
	})
	return nil
}

func (v *agentPaneView) removeAttachment(idx int) {
	if idx < 0 || idx >= len(v.attachments) {
		return
	}
	att := v.attachments[idx]
	if att.TempFile && att.Path != "" {
		_ = os.Remove(att.Path)
	}
	v.attachments = append(v.attachments[:idx], v.attachments[idx+1:]...)
}

func (v *agentPaneView) takeCoreImageAttachments() ([]core.ImageAttachment, []string) {
	var images []core.ImageAttachment
	var extraFiles []string
	for _, att := range v.attachments {
		if att.IsImage {
			images = append(images, core.ImageAttachment{
				Path:     att.Path,
				Label:    att.Label,
				MimeType: att.MimeType,
				Data:     att.Data,
			})
		} else if att.Path != "" {
			extraFiles = append(extraFiles, att.Path)
		}
	}
	v.attachments = nil
	return images, extraFiles
}

func (a *App) pasteClipboardToComposer(ws *core.Workspace, p *core.Pane, v *agentPaneView) {
	paneID := p.ID
	go func() {
		if data, mime, ok := clipboard.ReadImage(); ok {
			a.Post(func() {
				curWS := a.mgr.ActiveWorkspace()
				if curWS == nil {
					return
				}
				av := a.agentView(paneID)
				if err := av.attachImageBytes(data, mime); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Attached clipboard image (%d KB)", max(1, len(data)/1024)))
			})
			return
		}
		if text, ok := a.clip.Read(); ok && text != "" {
			a.Post(func() {
				curWS := a.mgr.ActiveWorkspace()
				if curWS == nil {
					return
				}
				av := a.agentView(paneID)
				if !a.tryAttachDraggedPaths(curWS, av, text) {
					av.recordUndo(editKindOther)
					av.insertText(normalizePasteNewlines(text))
					av.histIdx = -1
					av.desiredCol = -1
					a.refreshAgentAutocomplete(curWS, av)
				}
			})
			return
		}
		a.Post(func() {
			a.Toast("Clipboard is empty")
		})
	}()
}

// --- Reverse History Search (Ctrl+R) ---

func (a *App) startHistorySearch(ws *core.Workspace, v *agentPaneView) {
	v.histSearchActive = true
	v.histSearchDraft = string(v.input)
	v.histSearchDraftCursor = v.cursor
	v.histSearchInput.Clear()
	v.histSearchIdx = 0
	v.acMode = ""
	v.acItems = nil
	a.refreshHistorySearch(ws, v)
}

func (a *App) refreshHistorySearch(ws *core.Workspace, v *agentPaneView) {
	wsRoot := ""
	if ws != nil {
		wsRoot = ws.Root
	}
	v.histSearchHits = a.compHistory.Search(wsRoot, v.histSearchInput.Value(), v.history)
	if v.histSearchIdx >= len(v.histSearchHits) {
		v.histSearchIdx = max(0, len(v.histSearchHits)-1)
	}
}

func (a *App) acceptHistorySearch(ws *core.Workspace, v *agentPaneView) {
	if v.histSearchIdx >= 0 && v.histSearchIdx < len(v.histSearchHits) {
		v.recordUndo(editKindOther)
		v.input = []rune(v.histSearchHits[v.histSearchIdx].text)
		v.cursor = len(v.input)
		v.histIdx = -1
		v.desiredCol = -1
	}
	v.histSearchActive = false
	v.histSearchHits = nil
	v.histSearchRect = core.Rect{}
	a.refreshAgentAutocomplete(ws, v)
}

func (a *App) cancelHistorySearch(v *agentPaneView) {
	v.input = []rune(v.histSearchDraft)
	v.cursor = min(len(v.input), max(0, v.histSearchDraftCursor))
	v.histSearchActive = false
	v.histSearchHits = nil
	v.histSearchRect = core.Rect{}
}

func (a *App) drawAgentHistorySearch(compRect core.Rect, ws *core.Workspace, v *agentPaneView) {
	v.histSearchRect = core.Rect{}
	maxRows := min(5, max(1, compRect.Y-4))
	if maxRows <= 0 {
		return
	}
	rows := min(maxRows, max(1, len(v.histSearchHits)))
	popW := min(compRect.W-2, 72)
	popH := rows + 3 // frame(2) + search input(1) + hits(rows)
	popY := max(1, compRect.Y-popH)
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
		singleLine := strings.ReplaceAll(hit.text, "\n", " ↵ ")
		hiSt := st.Foreground(a.palette.Accent).Bold(true)
		a.putHighlighted(inner.X+1, inner.Y+1+i, max(0, inner.W-2), singleLine, hit.matches, st, hiSt)
		itemIdx := idx
		a.registerClick(core.Rect{X: inner.X, Y: inner.Y + 1 + i, W: inner.W, H: 1}, func() {
			v.histSearchIdx = itemIdx
			a.acceptHistorySearch(ws, v)
		})
	}
}
