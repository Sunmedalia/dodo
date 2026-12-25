package clientapp

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// filesView is a cohesive, independently testable sub-view for workspace files
// and content search that depends strictly on appport.FilesPort.
type filesView struct {
	mu            sync.RWMutex
	port          appport.FilesPort
	cb            viewCallbacks
	workspaceID   int
	tree          appport.FilesTreeResult
	expanded      map[string]bool
	filter        string
	selectedIdx   int
	preview       appport.FilePreviewResult
	previewScroll int
	previewBodyH  int
	searchQuery   string
	searchResult  appport.FileSearchResult
	searchIdx     int
	showingSearch bool
}

func newFilesView(port appport.FilesPort, cb viewCallbacks) *filesView {
	return &filesView{
		port:     port,
		cb:       cb,
		expanded: make(map[string]bool),
	}
}

func (v *filesView) expandedListLocked() []string {
	if len(v.expanded) == 0 {
		return nil
	}
	out := make([]string, 0, len(v.expanded))
	for p, ok := range v.expanded {
		if ok && p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (v *filesView) resetForWorkspaceLocked(wsID int) {
	if v.workspaceID == wsID {
		return
	}
	v.workspaceID = wsID
	v.tree = appport.FilesTreeResult{WorkspaceID: wsID}
	v.expanded = make(map[string]bool)
	v.filter = ""
	v.selectedIdx = 0
	v.preview = appport.FilePreviewResult{}
	v.previewScroll = 0
	v.searchQuery = ""
	v.searchResult = appport.FileSearchResult{}
	v.searchIdx = 0
	v.showingSearch = false
}

// State returns thread-safe copies of the Files view tree, preview, and search results.
func (v *filesView) State() (appport.FilesTreeResult, appport.FilePreviewResult, appport.FileSearchResult) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	tree := v.tree
	tree.Entries = append([]appport.FilesTreeEntry(nil), tree.Entries...)
	prev := v.preview
	prev.Lines = append([]string(nil), prev.Lines...)
	sr := v.searchResult
	sr.Hits = append([]appport.FileSearchHit(nil), sr.Hits...)
	return tree, prev, sr
}

// Refresh fetches the focused workspace's file tree via appport.FilesPort.
func (v *filesView) Refresh(ctx context.Context, wsID int) error {
	if v.port == nil {
		return nil
	}
	v.mu.Lock()
	v.resetForWorkspaceLocked(wsID)
	expanded := v.expandedListLocked()
	filter := v.filter
	v.mu.Unlock()

	tree, err := v.port.ListFilesTree(ctx, appport.FilesTreeRequest{
		WorkspaceID: wsID,
		Filter:      filter,
		Expanded:    expanded,
		Limit:       1000,
	})
	if err != nil {
		v.cb.err(err)
		return err
	}

	var previewRel string
	v.mu.Lock()
	if v.workspaceID != wsID {
		v.mu.Unlock()
		return nil
	}
	v.tree = tree
	if len(tree.Entries) == 0 {
		v.selectedIdx = 0
	} else {
		if v.selectedIdx >= len(tree.Entries) {
			v.selectedIdx = len(tree.Entries) - 1
		}
		if !v.showingSearch && !tree.Entries[v.selectedIdx].Dir {
			previewRel = tree.Entries[v.selectedIdx].RelPath
		}
	}
	v.mu.Unlock()
	v.cb.clearErr()

	if previewRel != "" {
		_ = v.OpenPreview(ctx, wsID, previewRel, 0)
	}
	return nil
}

// OpenPreview loads a bounded read-only file preview for relPath via appport.FilesPort.
func (v *filesView) OpenPreview(ctx context.Context, wsID int, relPath string, jumpLine int) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "files port unavailable")
	}
	prev, err := v.port.ReadFilePreview(ctx, appport.FilePreviewRequest{
		WorkspaceID: wsID,
		Path:        relPath,
	})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.mu.Lock()
	v.preview = prev
	if jumpLine > 0 {
		v.previewScroll = max(0, jumpLine-3)
	} else {
		v.previewScroll = 0
	}
	v.mu.Unlock()
	v.cb.clearErr()
	return nil
}

// ToggleSelected expands/collapses a selected directory or previews a selected file/hit.
func (v *filesView) ToggleSelected(ctx context.Context, wsID int) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "files port unavailable")
	}
	v.mu.Lock()
	if v.showingSearch {
		idx := v.searchIdx
		hits := v.searchResult.Hits
		v.mu.Unlock()
		if idx >= 0 && idx < len(hits) {
			h := hits[idx]
			return v.OpenPreview(ctx, wsID, h.RelPath, h.Line)
		}
		return nil
	}
	idx := v.selectedIdx
	entries := v.tree.Entries
	if idx < 0 || idx >= len(entries) {
		v.mu.Unlock()
		return nil
	}
	ent := entries[idx]
	if ent.Dir {
		if v.expanded == nil {
			v.expanded = make(map[string]bool)
		}
		if v.expanded[ent.RelPath] {
			delete(v.expanded, ent.RelPath)
		} else {
			v.expanded[ent.RelPath] = true
		}
		v.mu.Unlock()
		return v.Refresh(ctx, wsID)
	}
	relPath := ent.RelPath
	v.mu.Unlock()
	return v.OpenPreview(ctx, wsID, relPath, 0)
}

// Filter sets a path filter on the Files tree and refreshes.
func (v *filesView) Filter(ctx context.Context, wsID int, filter string) error {
	v.mu.Lock()
	v.filter = strings.TrimSpace(filter)
	v.showingSearch = false
	v.selectedIdx = 0
	v.mu.Unlock()
	return v.Refresh(ctx, wsID)
}

// Search searches file content across the workspace via appport.FilesPort.
func (v *filesView) Search(ctx context.Context, wsID int, query string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "files port unavailable")
	}
	q := strings.TrimSpace(query)
	if q == "" {
		v.mu.Lock()
		v.showingSearch = false
		v.searchQuery = ""
		v.searchResult = appport.FileSearchResult{}
		v.searchIdx = 0
		v.mu.Unlock()
		return nil
	}
	res, err := v.port.SearchFiles(ctx, appport.FileSearchRequest{
		WorkspaceID: wsID,
		Query:       q,
		Limit:       200,
	})
	if err != nil {
		v.cb.err(err)
		return err
	}
	var topHit *appport.FileSearchHit
	v.mu.Lock()
	v.searchQuery = q
	v.searchResult = res
	v.searchIdx = 0
	v.showingSearch = true
	if len(res.Hits) > 0 {
		h := res.Hits[0]
		topHit = &h
	}
	v.mu.Unlock()
	v.cb.clearErr()
	v.cb.notice(fmt.Sprintf("Found %d match(es) for %q", len(res.Hits), q))
	if topHit != nil {
		_ = v.OpenPreview(ctx, wsID, topHit.RelPath, topHit.Line)
	}
	return nil
}

// HandleKey processes single-rune shortcuts for the Files view.
func (v *filesView) HandleKey(ctx context.Context, wsID int, str string) bool {
	switch str {
	case "o", "l":
		_ = v.ToggleSelected(ctx, wsID)
		return true
	case "h":
		v.CollapseSelectedDir(ctx, wsID)
		return true
	case "f":
		v.cb.prompt("files_filter", "Filter Files by Path (blank clears)", promptBinding{})
		return true
	case "s":
		v.cb.prompt("files_search", "Search Workspace Content", promptBinding{})
		return true
	case "c":
		v.mu.Lock()
		v.filter = ""
		v.showingSearch = false
		v.searchQuery = ""
		v.searchResult = appport.FileSearchResult{}
		v.searchIdx = 0
		v.mu.Unlock()
		v.cb.notice("Cleared file filter & search")
		_ = v.Refresh(ctx, wsID)
		return true
	case "r":
		_ = v.Refresh(ctx, wsID)
		return true
	case "J":
		v.ScrollPreview(6)
		return true
	case "K":
		v.ScrollPreview(-6)
		return true
	}
	return false
}

// CollapseSelectedDir exits search mode or collapses an expanded directory entry.
func (v *filesView) CollapseSelectedDir(ctx context.Context, wsID int) {
	v.mu.Lock()
	if v.showingSearch {
		v.showingSearch = false
		v.mu.Unlock()
		return
	}
	idx := v.selectedIdx
	if idx < 0 || idx >= len(v.tree.Entries) {
		v.mu.Unlock()
		return
	}
	ent := v.tree.Entries[idx]
	if ent.Dir && v.expanded[ent.RelPath] {
		delete(v.expanded, ent.RelPath)
		v.mu.Unlock()
		_ = v.Refresh(ctx, wsID)
		return
	}
	v.mu.Unlock()
}

// ScrollPreview adjusts the vertical scroll offset of the file preview pane.
func (v *filesView) ScrollPreview(delta int) {
	v.mu.Lock()
	next := v.previewScroll + delta
	if next < 0 {
		next = 0
	}
	maxScroll := max(0, len(v.preview.Lines)-max(1, v.previewBodyH))
	if next > maxScroll {
		next = maxScroll
	}
	v.previewScroll = next
	v.mu.Unlock()
}

// MoveSelection moves the highlighted tree entry or search hit and auto-previews files.
func (v *filesView) MoveSelection(ctx context.Context, wsID int, delta int) {
	var openRel string
	var jumpLine int
	v.mu.Lock()
	if v.showingSearch {
		if n := len(v.searchResult.Hits); n > 0 {
			next := max(0, min(n-1, v.searchIdx+delta))
			if next != v.searchIdx {
				v.searchIdx = next
				openRel = v.searchResult.Hits[next].RelPath
				jumpLine = v.searchResult.Hits[next].Line
			}
		}
	} else if n := len(v.tree.Entries); n > 0 {
		next := max(0, min(n-1, v.selectedIdx+delta))
		if next != v.selectedIdx {
			v.selectedIdx = next
			if !v.tree.Entries[next].Dir {
				openRel = v.tree.Entries[next].RelPath
			}
		}
	}
	v.mu.Unlock()
	if openRel != "" {
		_ = v.OpenPreview(ctx, wsID, openRel, jumpLine)
	}
}

// Draw renders the Files tree / search results and right-hand file preview into r.
func (v *filesView) Draw(scr tcell.Screen, r Rect, th Theme) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.Lock()
	v.previewBodyH = max(1, r.H-2)
	tree := v.tree
	selIdx := v.selectedIdx
	filter := v.filter
	prev := v.preview
	prevScroll := v.previewScroll
	showingSearch := v.showingSearch
	searchRes := v.searchResult
	searchIdx := v.searchIdx
	v.mu.Unlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	hdr := fmt.Sprintf("Files (%d entries)", len(tree.Entries))
	if showingSearch {
		hdr = fmt.Sprintf("File Search %q (%d hits)", searchRes.Query, len(searchRes.Hits))
	} else if filter != "" {
		hdr += fmt.Sprintf(" [filter:%s]", filter)
	}
	hdr += " — ↑/↓:select  Enter/o:open/toggle  f:filter  s:search  c:clear  r:refresh"
	drawClippedText(scr, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}

	listW := max(24, r.W*34/100)
	if r.W < 54 {
		listW = r.W
	}
	bodyH := r.H - 1
	y := r.Y + 1

	if showingSearch {
		if len(searchRes.Hits) == 0 {
			drawClippedText(scr, r.X, y, listW, "(no content matches)", th.Muted)
		} else {
			start := listWindow(len(searchRes.Hits), searchIdx, bodyH)
			for i := start; i < len(searchRes.Hits) && y < r.Y+r.H; i++ {
				h := searchRes.Hits[i]
				mark, st := "  ", th.Base
				if i == searchIdx {
					mark, st = "> ", th.Selected
				}
				line := fmt.Sprintf("%s%s:%d %s", mark, h.RelPath, h.Line, strings.TrimSpace(h.Text))
				drawClippedText(scr, r.X, y, listW, line, st)
				y++
			}
		}
	} else {
		if len(tree.Entries) == 0 {
			drawClippedText(scr, r.X, y, listW, "(no files; press r to refresh)", th.Muted)
		} else {
			start := listWindow(len(tree.Entries), selIdx, bodyH)
			for i := start; i < len(tree.Entries) && y < r.Y+r.H; i++ {
				e := tree.Entries[i]
				mark, st := "  ", th.Base
				if i == selIdx {
					mark, st = "> ", th.Selected
				} else if e.Dir {
					st = th.Info
				}
				icon := "  "
				if e.Dir {
					if e.Expanded {
						icon = "▾ "
					} else {
						icon = "▸ "
					}
				}
				indent := strings.Repeat("  ", min(e.Depth, 8))
				drawClippedText(scr, r.X, y, listW, mark+indent+icon+e.Name, st)
				y++
			}
		}
	}

	if r.W < 54 {
		return
	}
	for sepY := r.Y + 1; sepY < r.Y+r.H; sepY++ {
		scr.Put(r.X+listW, sepY, "│", th.Divider)
	}
	px := r.X + listW + 1
	pw := r.W - listW - 1
	py := r.Y + 1
	if prev.RelPath == "" {
		drawClippedText(scr, px, py, pw, "(select a file to preview)", th.Muted)
		return
	}
	meta := fmt.Sprintf("%s (%d lines", prev.RelPath, prev.TotalLines)
	if prev.Language != "" {
		meta += " · " + prev.Language
	}
	if prev.Truncated {
		meta += " · truncated"
	}
	meta += ")"
	drawClippedText(scr, px, py, pw, meta, th.TitleActive)
	py++
	if prev.Binary {
		drawClippedText(scr, px, py, pw, fmt.Sprintf("[binary file · %d bytes]", prev.Size), th.Warning)
		return
	}
	startLine := max(1, prev.StartLine)
	for i := prevScroll; i < len(prev.Lines) && py < r.Y+r.H; i++ {
		ln := fmt.Sprintf("%4d │ %s", startLine+i, prev.Lines[i])
		drawClippedText(scr, px, py, pw, ln, th.Base)
		py++
	}
}
