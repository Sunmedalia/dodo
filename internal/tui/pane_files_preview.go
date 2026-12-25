package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

func (c *filesController) drawFilesCodeWrapped(r core.Rect, paneID int, snap core.FilePreviewSnapshot, v *filesPaneView, focused bool, gutterW, codeW, selLo, selHi int, hasSel bool) {
	a := c.a
	total := len(snap.Lines)
	if v.followCode {
		if v.codeLine < v.codeScroll {
			v.codeScroll = v.codeLine
		} else if v.codeLine < total && r.H > 0 {
			// Walk backwards from v.codeLine so the cursor always stays inside
			// the r.H visual row viewport even when preceding lines wrap deeply.
			used := wrappedVisualRowCount(snap.Lines[v.codeLine], codeW)
			firstVisible := v.codeLine
			for i := v.codeLine - 1; i >= v.codeScroll; i-- {
				h := wrappedVisualRowCount(snap.Lines[i], codeW)
				if used+h > r.H {
					break
				}
				used += h
				firstVisible = i
			}
			if firstVisible > v.codeScroll {
				v.codeScroll = firstVisible
			}
		}
		v.followCode = false
	}
	if v.codeScroll >= total {
		v.codeScroll = max(0, total-1)
	}
	if v.codeScroll < 0 {
		v.codeScroll = 0
	}

	blankGutter := strings.Repeat(" ", gutterW)
	screenRow := 0
	for lineIdx := v.codeScroll; lineIdx < total && screenRow < r.H; lineIdx++ {
		bg := a.palette.BG
		isSel := hasSel && lineIdx >= selLo && lineIdx <= selHi
		revSel := isSel && a.styles.Selection.HasReverse()
		if isSel {
			bg = a.palette.Selection
		} else if focused && lineIdx == v.codeLine {
			bg = a.palette.Raised
		}
		numSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.Disabled)
		if focused && lineIdx == v.codeLine {
			numSt = tcell.StyleDefault.Background(bg).Foreground(a.palette.Accent).Bold(true)
		}
		if revSel {
			numSt = a.styles.Selection
		}
		baseSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.FG)
		if revSel {
			baseSt = a.styles.Selection
		}
		var spans []syntax.Span
		if !revSel && lineIdx < len(snap.LineSpans) {
			spans = snap.LineSpans[lineIdx]
		}
		runs := c.highlightedLineRuns(snap.Lines[lineIdx], spans, baseSt)
		wrapped := [][]styledRun{{}}
		if len(runs) > 0 {
			wrapped = wrapStyledRunsPreserveSpace(runs, codeW, codeW)
		}
		for wi, wRuns := range wrapped {
			if screenRow >= r.H {
				break
			}
			lineY := r.Y + screenRow
			if revSel {
				a.fill(core.Rect{X: r.X, Y: lineY, W: r.W - 1, H: 1}, a.styles.Selection)
			} else if bg != a.palette.BG {
				a.fill(core.Rect{X: r.X, Y: lineY, W: r.W - 1, H: 1}, tcell.StyleDefault.Background(bg))
			}
			if wi == 0 {
				a.put(r.X, lineY, gutterW, fmt.Sprintf("%*d ", gutterW-1, lineIdx+1), numSt)
			} else {
				a.put(r.X, lineY, gutterW, blankGutter, numSt)
			}
			a.drawRenderedLine(r.X+gutterW, lineY, codeW, renderedLine{runs: wRuns, style: baseSt})
			clickedLine := lineIdx
			a.registerClick(core.Rect{X: r.X, Y: lineY, W: max(0, r.W-1), H: 1}, func() {
				a.focusPane(paneID)
				a.focus = FocusFiles
				v.focusTree = false
				v.codeLine = clickedLine
			})
			screenRow++
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.codeScroll, r.H)
}

func (c *filesController) highlightedLineRuns(line string, spans []syntax.Span, baseSt tcell.Style) []styledRun {
	a := c.a
	if line == "" {
		return nil
	}
	if len(spans) == 0 {
		return []styledRun{{text: expandTabs(line, 2), style: baseSt}}
	}
	bg := baseSt.GetBackground()
	runs := make([]styledRun, 0, len(spans)*2+1)
	byteIdx := 0
	for _, sp := range spans {
		if sp.Start > len(line) {
			break
		}
		s := max(byteIdx, sp.Start)
		e := min(len(line), sp.End)
		if s > byteIdx {
			runs = append(runs, styledRun{text: expandTabs(line[byteIdx:s], 2), style: baseSt})
		}
		if e > s {
			spSt := a.palette.syntaxStyle(sp.Token, bg)
			if baseSt.HasBold() {
				spSt = spSt.Bold(true)
			}
			if baseSt.HasItalic() {
				spSt = spSt.Italic(true)
			}
			runs = append(runs, styledRun{text: expandTabs(line[s:e], 2), style: spSt})
			byteIdx = e
		}
	}
	if byteIdx < len(line) {
		runs = append(runs, styledRun{text: expandTabs(line[byteIdx:], 2), style: baseSt})
	}
	return runs
}

func (c *filesController) drawStyledHighlightedLine(x, y, maxW int, line string, spans []syntax.Span, baseSt tcell.Style) {
	a := c.a
	if len(spans) == 0 {
		a.put(x, y, maxW, strings.ReplaceAll(line, "\t", "  "), baseSt)
		return
	}
	bg := baseSt.GetBackground()
	pos := 0
	byteIdx := 0
	writeSeg := func(seg string, st tcell.Style) {
		if pos >= maxW || seg == "" {
			return
		}
		seg = strings.ReplaceAll(seg, "\t", "  ")
		pos += a.put(x+pos, y, maxW-pos, seg, st)
	}
	for _, sp := range spans {
		if sp.Start > len(line) {
			break
		}
		s := max(byteIdx, sp.Start)
		e := min(len(line), sp.End)
		if s > byteIdx {
			writeSeg(line[byteIdx:s], baseSt)
		}
		if e > s {
			spSt := a.palette.syntaxStyle(sp.Token, bg)
			if baseSt.HasBold() {
				spSt = spSt.Bold(true)
			}
			if baseSt.HasItalic() {
				spSt = spSt.Italic(true)
			}
			writeSeg(line[s:e], spSt)
			byteIdx = e
		}
	}
	if byteIdx < len(line) {
		writeSeg(line[byteIdx:], baseSt)
	}
}

func (c *filesController) handleFilesKey(e *tcell.EventKey, name string) {
	a := c.a
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	fc := paneFilesCtrl(ws, p)
	if p == nil || fc == nil {
		return
	}
	paneID := vs.ActivePaneID
	v := a.filesView(paneID)

	// Active filter typing inside file tree
	if v.filterMode {
		switch name {
		case "escape":
			v.filterMode = false
			v.filter = ""
			v.filterInput.Clear()
			v.treeCacheValid = false
		case "enter":
			v.filterMode = false
		default:
			v.filterInput.SyncFrom(v.filter)
			if handled, changed := v.filterInput.HandleKey(e, name); handled && changed {
				v.filter = v.filterInput.Value()
				v.treeIdx = 0
				v.followTree = true
				v.treeCacheValid = false
			}
		}
		return
	}

	// Active search typing inside code preview
	if v.searchMode {
		switch name {
		case "escape":
			v.searchMode = false
			v.searchQuery = ""
			v.searchInput.Clear()
		case "enter":
			v.searchMode = false
			snap := fc.Snapshot()
			v.syncOpenedFile(snap.RelPath)
			if isMarkdownFile(snap.RelPath) && !v.mdRawMode {
				c.findNextInMarkdownPreview(snap, v)
			} else {
				c.findNextInFile(snap, v, true)
			}
		default:
			v.searchInput.SyncFrom(v.searchQuery)
			if handled, changed := v.searchInput.HandleKey(e, name); handled && changed {
				v.searchQuery = v.searchInput.Value()
			}
		}
		return
	}

	if name == "tab" {
		if fc.Snapshot().RelPath != "" {
			v.focusTree = !v.focusTree
		}
		return
	}

	if v.focusTree {
		entries, _ := v.treeRowsCached(fc)
		switch name {
		case "escape":
			if v.filter != "" {
				v.filter = ""
				v.filterInput.Clear()
				v.treeIdx = 0
				v.treeCacheValid = false
				return
			}
			a.focusKind(core.PaneAgent)
			a.focus = FocusAgentInput
		case "/":
			v.filterMode = true
			v.filterInput.SyncFrom(v.filter)
		case "j", "down":
			if v.treeIdx+1 < len(entries) {
				v.treeIdx++
				v.followTree = true
			}
		case "k", "up":
			if v.treeIdx > 0 {
				v.treeIdx--
				v.followTree = true
			}
		case "h", "left", "backspace":
			// Collapse expanded dir, or jump back up to parent directory!
			if v.treeIdx >= 0 && v.treeIdx < len(entries) {
				ent := entries[v.treeIdx]
				if ent.Dir && ent.Expanded {
					c.toggleDirAsync(fc, paneID, ent.Path)
					return
				}
				if ent.Depth > 0 {
					parentDir := filepath.Dir(ent.Path)
					for i := v.treeIdx - 1; i >= 0; i-- {
						if entries[i].Dir && entries[i].Path == parentDir {
							v.treeIdx = i
							v.followTree = true
							return
						}
					}
				}
			}
		case "enter", "l", "right":
			if v.treeIdx >= 0 && v.treeIdx < len(entries) {
				ent := entries[v.treeIdx]
				if ent.Dir {
					c.toggleDirAsync(fc, paneID, ent.Path)
				} else {
					a.recordMRUFile(workspaceRootOf(a, ws), ent.Path)
					c.openFileAsync(fc, paneID, ent.Path, func() {
						v.codeLine = 0
						v.codeScroll = 0
						v.horizScroll = 0
						v.mdScroll = 0
						v.mdRawMode = false
						v.mdMatchLine = -1
						v.selAnchor = -1
						v.focusTree = false
					})
				}
			}
		}
		return
	}

	// Code viewer / Markdown preview navigation & back-to-tree controls
	snap := fc.Snapshot()
	v.syncOpenedFile(snap.RelPath)
	inMDPreview := isMarkdownFile(snap.RelPath) && !v.mdRawMode
	switch name {
	case "m":
		if isMarkdownFile(snap.RelPath) {
			v.mdRawMode = !v.mdRawMode
			v.selAnchor = -1
			v.mdMatchLine = -1
			if v.mdRawMode {
				a.Toast("Markdown: Raw source")
			} else {
				a.Toast("Markdown: Formatted preview")
			}
		}
	case "w":
		if !inMDPreview {
			v.wrap = !v.wrap
			v.horizScroll = 0
			if v.wrap {
				a.Toast("Files: Soft wrap on")
			} else {
				a.Toast("Files: Soft wrap off")
			}
		}
	case "0":
		if !inMDPreview {
			v.horizScroll = 0
		}
	case "y":
		if len(snap.Lines) > 0 {
			lbl := filepath.Base(snap.RelPath)
			if snap.Truncated {
				lbl += " (first 1 MiB, truncated)"
			}
			a.copyToClipboard(strings.Join(snap.Lines, "\n"), lbl)
		}
	case "escape":
		if v.selAnchor >= 0 {
			v.selAnchor = -1
			return
		}
		if v.searchQuery != "" {
			v.searchQuery = ""
			v.searchInput.SetValue("")
			v.mdMatchLine = -1
			return
		}
		// Always step back to the file tree first (critical on narrow panes!).
		v.focusTree = true
	case "backspace":
		v.selAnchor = -1
		v.focusTree = true
	case "h", "left":
		if !inMDPreview && !v.wrap && v.horizScroll > 0 {
			v.horizScroll = max(0, v.horizScroll-4)
			return
		}
		v.selAnchor = -1
		v.focusTree = true
	case "l", "right":
		if !inMDPreview && !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+4)
		}
	case "shift+left":
		if !inMDPreview && !v.wrap {
			v.horizScroll = max(0, v.horizScroll-12)
		}
	case "shift+right":
		if !inMDPreview && !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
		}
	case "/":
		v.searchMode = true
		v.searchQuery = ""
		v.searchInput.SetValue("")
		v.mdMatchLine = -1
	case "j", "down":
		if inMDPreview {
			v.mdScroll++
		} else if v.codeLine+1 < len(snap.Lines) {
			v.codeLine++
			v.followCode = true
		}
	case "k", "up":
		if inMDPreview {
			v.mdScroll = max(0, v.mdScroll-1)
		} else if v.codeLine > 0 {
			v.codeLine--
			v.followCode = true
		}
	case "pagedown", "ctrl+d":
		if inMDPreview {
			v.mdScroll += 15
		} else {
			v.codeLine = min(max(0, len(snap.Lines)-1), v.codeLine+15)
			v.followCode = true
		}
	case "pageup", "ctrl+u":
		if inMDPreview {
			v.mdScroll = max(0, v.mdScroll-15)
		} else {
			v.codeLine = max(0, v.codeLine-15)
			v.followCode = true
		}
	case "g":
		if inMDPreview {
			if e.Str() == "G" {
				v.mdScroll = max(0, len(v.mdCacheRows)-1)
			} else {
				v.mdScroll = 0
			}
		} else {
			if e.Str() == "G" {
				v.codeLine = max(0, len(snap.Lines)-1)
			} else {
				v.codeLine = 0
			}
			v.followCode = true
		}
	case "shift+g":
		if inMDPreview {
			v.mdScroll = max(0, len(v.mdCacheRows)-1)
		} else {
			v.codeLine = max(0, len(snap.Lines)-1)
			v.followCode = true
		}
	case "n":
		if inMDPreview {
			c.findNextInMarkdownPreview(snap, v)
		} else {
			c.findNextInFile(snap, v, true)
		}
	case "v":
		if inMDPreview {
			a.Toast("Press m to switch to Raw source for line selection")
			return
		}
		if v.selAnchor >= 0 {
			v.selAnchor = -1
		} else {
			v.selAnchor = v.codeLine
		}
	case "enter", "@":
		if snap.RelPath != "" {
			ref := mentionPath(snap.RelPath)
			if !inMDPreview {
				if lo, hi, ok := v.selectedRange(); ok {
					ref = fmt.Sprintf("%s:L%d-L%d", ref, lo+1, hi+1)
					v.selAnchor = -1
				} else if len(snap.Lines) > 0 && name == "@" {
					ref = fmt.Sprintf("%s:L%d", ref, v.codeLine+1)
				}
			}
			c.sendRefToAgent(ws, ref)
		}
	default:
		if !inMDPreview && !v.wrap {
			switch e.Str() {
			case "H":
				v.horizScroll = max(0, v.horizScroll-12)
			case "L":
				v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
			}
		}
	}
}

func (c *filesController) ensureMarkdownPreviewCache(snap core.FilePreviewSnapshot, v *filesPaneView, w int) []renderedLine {
	a := c.a
	if w < 3 {
		w = 3
	}
	if v.mdCachePath != snap.RelPath || !sameStringSliceHeader(v.mdCacheLines, snap.Lines) || v.mdCacheWidth != w || v.mdCachePal != a.palette || v.mdCacheASCII != a.ascii {
		v.mdCachePath = snap.RelPath
		v.mdCacheLines = snap.Lines
		v.mdCacheWidth = w
		v.mdCachePal = a.palette
		v.mdCacheASCII = a.ascii
		v.mdCacheRows = a.renderMarkdown(strings.Join(snap.Lines, "\n"), w, mdRenderOpts{
			AllowFrontmatter: true,
			ShowCodeLineNums: true,
		})
	}
	return v.mdCacheRows
}

func (c *filesController) drawFilesMarkdownPreview(r core.Rect, snap core.FilePreviewSnapshot, v *filesPaneView, paneID int) {
	a := c.a
	if r.W < 4 || r.H <= 0 {
		return
	}
	w := max(3, r.W-3)
	rows := c.ensureMarkdownPreviewCache(snap, v, w)
	total := len(rows)
	maxScroll := max(0, total-r.H)
	if v.mdScroll > maxScroll {
		v.mdScroll = maxScroll
	}
	if v.mdScroll < 0 {
		v.mdScroll = 0
	}

	for i := 0; i < min(r.H, total-v.mdScroll); i++ {
		rowIdx := v.mdScroll + i
		line := rows[rowIdx]
		y := r.Y + i
		isMatch := v.searchQuery != "" && rowIdx == v.mdMatchLine
		if isMatch {
			a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, a.styles.Selection)
			a.put(r.X+1, y, w, line.text, a.styles.Selection.Bold(true))
		} else {
			bg := line.style.GetBackground()
			if line.fill || bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface || bg == a.palette.CodeBG || bg == a.palette.DiffAddBG || bg == a.palette.DiffDelBG {
				if bg != a.palette.BG {
					a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
				}
			}
			a.drawRenderedLine(r.X+1, y, w, line)
		}
		a.registerClick(core.Rect{X: r.X, Y: y, W: max(0, r.W-1), H: 1}, func() {
			a.focusPane(paneID)
			a.focus = FocusFiles
			v.focusTree = false
		})
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.mdScroll, r.H)
}

func (c *filesController) findNextInMarkdownPreview(snap core.FilePreviewSnapshot, v *filesPaneView) {
	a := c.a
	q := strings.ToLower(strings.TrimSpace(v.searchQuery))
	if q == "" {
		return
	}
	w := v.mdCacheWidth
	if v.codeRect.W >= 6 {
		w = max(3, v.codeRect.W-3)
	}
	if w < 3 {
		w = 80
	}
	rows := c.ensureMarkdownPreviewCache(snap, v, w)
	if len(rows) == 0 {
		return
	}
	n := len(rows)
	start := v.mdMatchLine
	if start < 0 || start >= n {
		start = v.mdScroll - 1
	}
	for i := 1; i <= n; i++ {
		idx := (start + i) % n
		if strings.Contains(strings.ToLower(rows[idx].text), q) {
			v.mdMatchLine = idx
			v.mdScroll = max(0, idx-2)
			return
		}
	}
	v.mdMatchLine = -1
	a.Toast("No match for " + v.searchQuery)
}

func (c *filesController) findNextInFile(snap core.FilePreviewSnapshot, v *filesPaneView, forward bool) {
	a := c.a
	q := strings.ToLower(strings.TrimSpace(v.searchQuery))
	if q == "" || len(snap.Lines) == 0 {
		return
	}
	n := len(snap.Lines)
	step := 1
	if !forward {
		step = -1
	}
	for i := 1; i <= n; i++ {
		idx := (v.codeLine + i*step + n) % n
		if strings.Contains(strings.ToLower(snap.Lines[idx]), q) {
			v.codeLine = idx
			v.followCode = true
			return
		}
	}
	a.Toast("No match for " + v.searchQuery)
}

// sendRefToAgent inserts @path or @path:L1-L2 directly into the active Agent composer and focuses it.
func (c *filesController) sendRefToAgent(ws *core.Workspace, ref string) {
	a := c.a
	ap := a.focusKind(core.PaneAgent)
	if ap == nil {
		return
	}
	av := a.agentView(a.currentView().ActivePaneID)
	if len(av.input) > 0 && av.input[len(av.input)-1] != ' ' {
		av.insertText(" ")
	}
	av.insertText(ref + " ")
	a.focus = FocusAgentInput
	a.Toast("Inserted " + ref + " into Agent")
}

// Show the basename before spending columns on its parents.
func (c *filesController) fitFilePath(path string, width int) string {
	a := c.a
	if displayWidth(path) <= width {
		return path
	}
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) < 2 {
		return a.fit(path, width)
	}
	tail := parts[len(parts)-1]
	for i := len(parts) - 2; i > 0; i-- {
		next := parts[i] + "/" + tail
		if displayWidth(a.ellipsis()+"/"+next) > width {
			break
		}
		tail = next
	}
	if displayWidth(a.ellipsis()+"/"+tail) <= width {
		return a.ellipsis() + "/" + tail
	}
	return a.fit(tail, width)
}
