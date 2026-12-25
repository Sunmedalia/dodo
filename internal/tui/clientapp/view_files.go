package clientapp

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"dodo/internal/appport"
)

// filesViewController holds client-isolated state for the interactive Files view.
type filesViewController struct {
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

func (f *filesViewController) expandedList() []string {
	if len(f.expanded) == 0 {
		return nil
	}
	out := make([]string, 0, len(f.expanded))
	for p, ok := range f.expanded {
		if ok && p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (f *filesViewController) resetForWorkspace(wsID int) {
	if f.workspaceID == wsID {
		return
	}
	f.workspaceID = wsID
	f.tree = appport.FilesTreeResult{WorkspaceID: wsID}
	f.expanded = make(map[string]bool)
	f.filter = ""
	f.selectedIdx = 0
	f.preview = appport.FilePreviewResult{}
	f.previewScroll = 0
	f.searchQuery = ""
	f.searchResult = appport.FileSearchResult{}
	f.searchIdx = 0
	f.showingSearch = false
}

// FilesState returns thread-safe copies of the Files view tree, preview, and search results.
func (a *App) FilesState() (appport.FilesTreeResult, appport.FilePreviewResult, appport.FileSearchResult) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	tree := a.files.tree
	tree.Entries = append([]appport.FilesTreeEntry(nil), tree.Entries...)
	prev := a.files.preview
	prev.Lines = append([]string(nil), prev.Lines...)
	sr := a.files.searchResult
	sr.Hits = append([]appport.FileSearchHit(nil), sr.Hits...)
	return tree, prev, sr
}

// RefreshFiles fetches the focused workspace's file tree via appport.FilesPort.
func (a *App) RefreshFiles(ctx context.Context) error {
	if a.client.Files == nil {
		return nil
	}
	a.mu.Lock()
	wsID := a.view.FocusedWorkspaceID
	a.files.resetForWorkspace(wsID)
	expanded := a.files.expandedList()
	filter := a.files.filter
	a.mu.Unlock()

	tree, err := a.client.Files.ListFilesTree(ctx, appport.FilesTreeRequest{
		WorkspaceID: wsID,
		Filter:      filter,
		Expanded:    expanded,
		Limit:       1000,
	})
	if err != nil {
		a.setError(err)
		return err
	}

	var previewRel string
	a.mu.Lock()
	if a.files.workspaceID != wsID {
		a.mu.Unlock()
		return nil
	}
	a.files.tree = tree
	if len(tree.Entries) == 0 {
		a.files.selectedIdx = 0
	} else {
		if a.files.selectedIdx >= len(tree.Entries) {
			a.files.selectedIdx = len(tree.Entries) - 1
		}
		if !a.files.showingSearch && !tree.Entries[a.files.selectedIdx].Dir {
			previewRel = tree.Entries[a.files.selectedIdx].RelPath
		}
	}
	a.lastErr = ""
	a.mu.Unlock()

	if previewRel != "" {
		_ = a.OpenFilePreview(ctx, previewRel, 0)
	}
	return nil
}

// OpenFilePreview loads a bounded read-only file preview for relPath via appport.FilesPort.
func (a *App) OpenFilePreview(ctx context.Context, relPath string, jumpLine int) error {
	if a.client.Files == nil {
		return appport.NewError(appport.CodeUnavailable, "files port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()

	prev, err := a.client.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{
		WorkspaceID: wsID,
		Path:        relPath,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.files.preview = prev
	if jumpLine > 0 {
		a.files.previewScroll = max(0, jumpLine-3)
	} else {
		a.files.previewScroll = 0
	}
	a.lastErr = ""
	a.mu.Unlock()
	return nil
}

// ToggleSelectedFileOrDir expands/collapses a selected directory or previews a selected file/hit.
func (a *App) ToggleSelectedFileOrDir(ctx context.Context) error {
	if a.client.Files == nil {
		return appport.NewError(appport.CodeUnavailable, "files port unavailable")
	}
	a.mu.Lock()
	if a.files.showingSearch {
		idx := a.files.searchIdx
		hits := a.files.searchResult.Hits
		a.mu.Unlock()
		if idx >= 0 && idx < len(hits) {
			h := hits[idx]
			return a.OpenFilePreview(ctx, h.RelPath, h.Line)
		}
		return nil
	}
	idx := a.files.selectedIdx
	entries := a.files.tree.Entries
	if idx < 0 || idx >= len(entries) {
		a.mu.Unlock()
		return nil
	}
	ent := entries[idx]
	if ent.Dir {
		if a.files.expanded == nil {
			a.files.expanded = make(map[string]bool)
		}
		if a.files.expanded[ent.RelPath] {
			delete(a.files.expanded, ent.RelPath)
		} else {
			a.files.expanded[ent.RelPath] = true
		}
		a.mu.Unlock()
		return a.RefreshFiles(ctx)
	}
	relPath := ent.RelPath
	a.mu.Unlock()
	return a.OpenFilePreview(ctx, relPath, 0)
}

// FilterFiles sets a path filter on the Files tree and refreshes.
func (a *App) FilterFiles(ctx context.Context, filter string) error {
	a.mu.Lock()
	a.files.filter = strings.TrimSpace(filter)
	a.files.showingSearch = false
	a.files.selectedIdx = 0
	a.mu.Unlock()
	return a.RefreshFiles(ctx)
}

// SearchWorkspaceFiles searches file content across the focused workspace via appport.FilesPort.
func (a *App) SearchWorkspaceFiles(ctx context.Context, query string) error {
	if a.client.Files == nil {
		return appport.NewError(appport.CodeUnavailable, "files port unavailable")
	}
	q := strings.TrimSpace(query)
	if q == "" {
		a.mu.Lock()
		a.files.showingSearch = false
		a.files.searchQuery = ""
		a.files.searchResult = appport.FileSearchResult{}
		a.files.searchIdx = 0
		a.mu.Unlock()
		return nil
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()

	res, err := a.client.Files.SearchFiles(ctx, appport.FileSearchRequest{
		WorkspaceID: wsID,
		Query:       q,
		Limit:       200,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	var topHit *appport.FileSearchHit
	a.mu.Lock()
	a.files.searchQuery = q
	a.files.searchResult = res
	a.files.searchIdx = 0
	a.files.showingSearch = true
	a.lastErr = ""
	a.setToastLocked(fmt.Sprintf("Found %d match(es) for %q", len(res.Hits), q))
	if len(res.Hits) > 0 {
		h := res.Hits[0]
		topHit = &h
	}
	a.mu.Unlock()
	if topHit != nil {
		_ = a.OpenFilePreview(ctx, topHit.RelPath, topHit.Line)
	}
	return nil
}

func (a *App) handleFilesKey(ctx context.Context, str string) bool {
	switch str {
	case "o", "l":
		_ = a.ToggleSelectedFileOrDir(ctx)
		return true
	case "h":
		a.collapseSelectedDir(ctx)
		return true
	case "f":
		a.openPrompt("files_filter", "Filter Files by Path (blank clears)", promptBinding{})
		return true
	case "s":
		a.openPrompt("files_search", "Search Workspace Content", promptBinding{})
		return true
	case "c":
		a.mu.Lock()
		a.files.filter = ""
		a.files.showingSearch = false
		a.files.searchQuery = ""
		a.files.searchResult = appport.FileSearchResult{}
		a.files.searchIdx = 0
		a.setToastLocked("Cleared file filter & search")
		a.mu.Unlock()
		_ = a.RefreshFiles(ctx)
		return true
	case "r":
		_ = a.RefreshFiles(ctx)
		return true
	case "J":
		a.scrollFilePreview(6)
		return true
	case "K":
		a.scrollFilePreview(-6)
		return true
	}
	return false
}

func (a *App) collapseSelectedDir(ctx context.Context) {
	a.mu.Lock()
	if a.files.showingSearch {
		a.files.showingSearch = false
		a.mu.Unlock()
		return
	}
	idx := a.files.selectedIdx
	if idx < 0 || idx >= len(a.files.tree.Entries) {
		a.mu.Unlock()
		return
	}
	ent := a.files.tree.Entries[idx]
	if ent.Dir && a.files.expanded[ent.RelPath] {
		delete(a.files.expanded, ent.RelPath)
		a.mu.Unlock()
		_ = a.RefreshFiles(ctx)
		return
	}
	a.mu.Unlock()
}

func (a *App) scrollFilePreview(delta int) {
	a.mu.Lock()
	next := a.files.previewScroll + delta
	if next < 0 {
		next = 0
	}
	maxScroll := max(0, len(a.files.preview.Lines)-max(1, a.files.previewBodyH))
	if next > maxScroll {
		next = maxScroll
	}
	a.files.previewScroll = next
	a.mu.Unlock()
}

func (a *App) moveFilesSelection(ctx context.Context, delta int) {
	var openRel string
	var jumpLine int
	a.mu.Lock()
	if a.files.showingSearch {
		if n := len(a.files.searchResult.Hits); n > 0 {
			next := max(0, min(n-1, a.files.searchIdx+delta))
			if next != a.files.searchIdx {
				a.files.searchIdx = next
				openRel = a.files.searchResult.Hits[next].RelPath
				jumpLine = a.files.searchResult.Hits[next].Line
			}
		}
	} else if n := len(a.files.tree.Entries); n > 0 {
		next := max(0, min(n-1, a.files.selectedIdx+delta))
		if next != a.files.selectedIdx {
			a.files.selectedIdx = next
			if !a.files.tree.Entries[next].Dir {
				openRel = a.files.tree.Entries[next].RelPath
			}
		}
	}
	a.mu.Unlock()
	if openRel != "" {
		_ = a.OpenFilePreview(ctx, openRel, jumpLine)
	}
}

func (a *App) drawFilesInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.Lock()
	a.files.previewBodyH = max(1, r.H-2)
	tree := a.files.tree
	selIdx := a.files.selectedIdx
	filter := a.files.filter
	prev := a.files.preview
	prevScroll := a.files.previewScroll
	showingSearch := a.files.showingSearch
	searchRes := a.files.searchResult
	searchIdx := a.files.searchIdx
	th := a.theme
	a.mu.Unlock()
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
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, th.TitleActive)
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
			drawClippedText(a.screen, r.X, y, listW, "(no content matches)", th.Muted)
		} else {
			start := max(0, searchIdx-bodyH/2)
			if start+bodyH > len(searchRes.Hits) {
				start = max(0, len(searchRes.Hits)-bodyH)
			}
			for i := start; i < len(searchRes.Hits) && y < r.Y+r.H; i++ {
				h := searchRes.Hits[i]
				mark, st := "  ", th.Base
				if i == searchIdx {
					mark, st = "> ", th.Selected
				}
				line := fmt.Sprintf("%s%s:%d %s", mark, h.RelPath, h.Line, strings.TrimSpace(h.Text))
				drawClippedText(a.screen, r.X, y, listW, line, st)
				y++
			}
		}
	} else {
		if len(tree.Entries) == 0 {
			drawClippedText(a.screen, r.X, y, listW, "(no files; press r to refresh)", th.Muted)
		} else {
			start := max(0, selIdx-bodyH/2)
			if start+bodyH > len(tree.Entries) {
				start = max(0, len(tree.Entries)-bodyH)
			}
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
				drawClippedText(a.screen, r.X, y, listW, mark+indent+icon+e.Name, st)
				y++
			}
		}
	}

	if r.W < 54 {
		return
	}
	for sepY := r.Y + 1; sepY < r.Y+r.H; sepY++ {
		a.screen.Put(r.X+listW, sepY, "│", th.Divider)
	}
	px := r.X + listW + 1
	pw := r.W - listW - 1
	py := r.Y + 1
	if prev.RelPath == "" {
		drawClippedText(a.screen, px, py, pw, "(select a file to preview)", th.Muted)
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
	drawClippedText(a.screen, px, py, pw, meta, th.TitleActive)
	py++
	if prev.Binary {
		drawClippedText(a.screen, px, py, pw, fmt.Sprintf("[binary file · %d bytes]", prev.Size), th.Warning)
		return
	}
	startLine := max(1, prev.StartLine)
	for i := prevScroll; i < len(prev.Lines) && py < r.Y+r.H; i++ {
		ln := fmt.Sprintf("%4d │ %s", startLine+i, prev.Lines[i])
		drawClippedText(a.screen, px, py, pw, ln, th.Base)
		py++
	}
}
