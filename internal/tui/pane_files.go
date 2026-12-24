package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

const filesAsyncTimeout = 10 * time.Second

type filesPaneView struct {
	tree           viewTree
	focusTree      bool
	treeIdx        int
	treeScroll     int
	followTree     bool
	filterMode     bool
	filter         string
	filterInput    TextInput
	codeLine       int // 0-based cursor line in code viewer
	codeScroll     int
	followCode     bool
	horizScroll    int
	maxHorizScroll int
	wrap           bool
	selAnchor      int // >= 0 when visual line selection is active
	searchMode     bool
	searchQuery    string
	searchInput    TextInput

	// Per-frame hit rects so mouse wheel scrolls whichever sub-panel is under the cursor.
	treeRect core.Rect
	codeRect core.Rect

	// Cached tree rows keyed by (FilesController ptr, TreeRev, filter)
	treeCacheFC        *core.FilesController
	treeCacheRev       uint64
	treeCacheFilter    string
	treeCacheValid     bool
	treeCacheRows      []core.TreeRow
	treeCacheTruncated bool

	// Async open / toggle guards & cancellation for superseded requests
	treeSeq      uint64
	openSeq      uint64
	treeCancel   context.CancelFunc
	openCancel   context.CancelFunc
	togglingPath string
	openingPath  string
	openingAt    time.Time

	// Markdown formatted preview state (active by default for .md / .markdown files).
	lastOpenPath string
	mdRawMode    bool
	mdScroll     int
	mdMatchLine  int
	mdCachePath  string
	mdCacheLines []string
	mdCacheWidth int
	mdCachePal   Palette
	mdCacheASCII bool
	mdCacheRows  []renderedLine
}

func sameStringSliceHeader(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return &a[0] == &b[0]
}

func (v *filesPaneView) syncOpenedFile(relPath string) {
	if v.lastOpenPath == relPath {
		return
	}
	v.lastOpenPath = relPath
	v.mdRawMode = false
	v.mdScroll = 0
	v.mdMatchLine = -1
	v.horizScroll = 0
}

func (v *filesPaneView) treeRowsCached(fc *core.FilesController) ([]core.TreeRow, bool) {
	if fc == nil {
		return nil, false
	}
	rev := fc.TreeRev()
	if v.treeCacheValid && v.treeCacheFC == fc && v.treeCacheRev == rev && v.treeCacheFilter == v.filter {
		return v.treeCacheRows, v.treeCacheTruncated
	}
	rows, truncated, snapRev := fc.TreeRowsWithRev(v.filter)
	v.treeCacheFC = fc
	v.treeCacheRev = snapRev
	v.treeCacheFilter = v.filter
	v.treeCacheRows = rows
	v.treeCacheTruncated = truncated
	v.treeCacheValid = true
	return rows, truncated
}

func isMarkdownFile(relPath string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(relPath)))
	return ext == ".md" || ext == ".markdown" || ext == ".mdx"
}

func newFilesPaneView() *filesPaneView {
	return &filesPaneView{
		focusTree:   true,
		followTree:  true,
		followCode:  true,
		selAnchor:   -1,
		mdMatchLine: -1,
	}
}

func (v *filesPaneView) selectedRange() (int, int, bool) {
	if v.selAnchor < 0 {
		return 0, 0, false
	}
	lo, hi := v.selAnchor, v.codeLine
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi, true
}

func paneFilesCtrl(ws *core.Workspace, p *core.Pane) *core.FilesController {
	if p != nil && p.Files != nil {
		return p.Files
	}
	if ws != nil {
		return ws.Files
	}
	return nil
}

func (a *App) hasLoadingFiles() bool {
	for _, fv := range a.filesViews {
		if fv != nil && (fv.openingPath != "" || fv.togglingPath != "") {
			return true
		}
	}
	return false
}

func (a *App) toggleDirAsync(fc *core.FilesController, paneID int, path string) {
	if fc == nil || path == "" {
		return
	}
	v := a.filesView(paneID)
	if v.treeCancel != nil {
		v.treeCancel()
	}
	// Flip expanded state and allocate treeGen synchronously on the UI thread
	// before spawning so cancelled earlier workers can never mutate expanded or
	// steal a newer generation.
	gen := fc.ToggleDirState(path)
	v.treeSeq++
	seq := v.treeSeq
	v.togglingPath = path
	v.treeCacheValid = false
	baseCtx := a.bgCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	reqCtx, reqCancel := context.WithTimeout(baseCtx, filesAsyncTimeout)
	v.treeCancel = reqCancel
	a.spawnBG(func(bgCtx context.Context) {
		defer reqCancel()
		_ = fc.RefreshVisibleTreeWithGen(reqCtx, gen)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.treeSeq == seq {
				v.togglingPath = ""
				v.treeCacheValid = false
			}
		})
	})
}

func (a *App) openFileAsync(fc *core.FilesController, paneID int, path string, onDone func()) {
	if fc == nil || path == "" {
		return
	}
	v := a.filesView(paneID)
	if v.openCancel != nil {
		v.openCancel()
	}
	// Allocate openGen synchronously on the UI thread before spawning so a late
	// cancelled worker can never steal a higher generation and drop a newer click.
	gen := fc.NextOpenGen()
	v.openSeq++
	seq := v.openSeq
	v.openingAt = time.Now()
	v.openingPath = path
	baseCtx := a.bgCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	reqCtx, reqCancel := context.WithTimeout(baseCtx, filesAsyncTimeout)
	v.openCancel = reqCancel
	a.spawnBG(func(bgCtx context.Context) {
		defer reqCancel()
		err := fc.OpenFileWithGen(reqCtx, path, gen)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.openSeq != seq {
				return
			}
			v.openingPath = ""
			if err != nil {
				a.Toast("Open failed: " + err.Error())
			}
			if onDone != nil {
				onDone()
			}
		})
	})
}

func (a *App) drawFilesPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	fc := paneFilesCtrl(ws, p)
	if ws == nil || p == nil || fc == nil {
		return
	}
	v := a.filesView(p.ID)
	snap := fc.Snapshot()

	fileMark := "◇"
	if a.ascii {
		fileMark = "#"
	}
	title := fileMark + " Files"
	if snap.RelPath != "" {
		title = fileMark + " " + snap.RelPath
	}
	badge, badgeSt := "", a.styles.Muted
	switch {
	case (v.openingPath != "" && time.Since(v.openingAt) >= 150*time.Millisecond) || v.togglingPath != "":
		badge = spinnerGlyph(a.animFrame, a.ascii) + " loading"
		badgeSt = a.styles.Accent.Bold(true)
	case v.selAnchor >= 0:
		lo, hi, _ := v.selectedRange()
		badge = fmt.Sprintf("L%d-L%d%sEnter%s@Agent", lo+1, hi+1, a.dotSep(), a.arrowRight())
		badgeSt = a.styles.Accent.Bold(true)
	case snap.Truncated:
		badge = "TRUNCATED 1 MiB"
		badgeSt = a.styles.Warning.Bold(true)
	}

	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, true, p.ID)
	if inner.W < 6 || inner.H < 2 {
		return
	}

	narrow := inner.W < 44
	v.treeRect = core.Rect{}
	v.codeRect = core.Rect{}
	if narrow {
		if v.focusTree || snap.RelPath == "" {
			v.focusTree = true
			a.drawFilesTree(inner, p.ID, fc, v, focused)
			return
		}
		a.drawFilesCode(inner, ws, p, fc, snap, v, focused, true)
		return
	}

	treeW := min(26, inner.W/3)
	treeR := core.Rect{X: inner.X, Y: inner.Y, W: treeW, H: inner.H}
	a.drawFilesTree(treeR, p.ID, fc, v, focused && v.focusTree)
	g := a.glyphs()
	for y := inner.Y; y < inner.Y+inner.H; y++ {
		a.put(inner.X+treeW, y, 1, g.v, a.styles.Border)
	}
	codeR := core.Rect{X: inner.X + treeW + 1, Y: inner.Y, W: inner.W - treeW - 1, H: inner.H}
	a.drawFilesCode(codeR, ws, p, fc, snap, v, focused && !v.focusTree, false)
}

func (a *App) drawFilesTree(r core.Rect, paneID int, fc *core.FilesController, v *filesPaneView, focused bool) {
	v.treeRect = r
	a.fill(r, a.styles.Surface)
	y := r.Y
	if v.filterMode || v.filter != "" {
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, a.styles.Raised)
		a.put(r.X+1, y, 1, "/", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		v.filterInput.SyncFrom(v.filter)
		cx := v.filterInput.Render(
			a,
			r.X+2, y, max(0, r.W-3),
			a.styles.Raised.Foreground(a.palette.Accent),
			a.styles.Raised.Foreground(a.palette.Muted),
			"filter"+a.ellipsis(),
			false,
		)
		if focused && v.filterMode && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, y)
		}
		y++
	} else {
		hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
		if focused {
			hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
		}
		a.put(r.X+1, y, max(0, r.W-2), a.fit("FILES (/ filter)", max(0, r.W-2)), hdrSt)
		y++
	}

	entries, treeTruncated := v.treeRowsCached(fc)
	if v.treeIdx >= len(entries) {
		v.treeIdx = max(0, len(entries)-1)
	}
	listH := max(0, r.Y+r.H-y)
	if treeTruncated && listH > 2 {
		listH--
	}
	if v.followTree {
		if v.treeIdx < v.treeScroll {
			v.treeScroll = v.treeIdx
		}
		if listH > 0 && v.treeIdx >= v.treeScroll+listH {
			v.treeScroll = v.treeIdx - listH + 1
		}
		v.followTree = false
	}
	maxTreeScroll := max(0, len(entries)-listH)
	if v.treeScroll > maxTreeScroll {
		v.treeScroll = maxTreeScroll
	}
	if v.treeScroll < 0 {
		v.treeScroll = 0
	}

	hasSB := len(entries) > listH && r.W >= 8
	contentW := r.W
	if hasSB {
		contentW--
	}
	rows := entries[v.treeScroll:min(len(entries), v.treeScroll+listH)]
	area := core.Rect{X: r.X, Y: y, W: contentW, H: len(rows)}
	a.drawTreeRows(&v.tree, area, rows, v.treeIdx-v.treeScroll, v.filter != "")
	for row, ent := range rows {
		idx := v.treeScroll + row
		rowR := core.Rect{X: r.X, Y: y + row, W: contentW, H: 1}
		captured := ent
		capturedIdx := idx
		a.registerClick(rowR, func() {
			v.treeIdx = capturedIdx
			if captured.Dir {
				a.toggleDirAsync(fc, paneID, captured.Path)
			} else {
				if ws := a.workspaceQueryPort().ActiveWorkspace(); ws != nil {
					a.recordMRUFile(ws.Root, captured.Path)
				}
				a.openFileAsync(fc, paneID, captured.Path, func() {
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
		})
	}
	if hasSB {
		a.drawScrollbar(r.X+r.W-1, y, listH, len(entries), v.treeScroll, listH)
	}
	if treeTruncated && r.Y+r.H-1 >= y+listH {
		notice := a.ellipsis() + " 2000+ entries (/ filter)"
		a.put(r.X+1, r.Y+r.H-1, max(0, r.W-2), a.fit(notice, max(0, r.W-2)), a.styles.Surface.Foreground(a.palette.Warning))
	}
}

func (a *App) drawFilesCode(r core.Rect, ws *core.Workspace, p *core.Pane, _ *core.FilesController, snap core.FilePreviewSnapshot, v *filesPaneView, focused bool, narrow bool) {
	v.codeRect = r
	v.syncOpenedFile(snap.RelPath)
	if r.W < 6 || r.H < 2 {
		return
	}

	y := r.Y
	h := r.H

	// Always draw a crisp 1-row action/navigation bar when a file is open so users
	// can ALWAYS click [← Files] (especially on narrow panes!) or [@Agent].
	if snap.RelPath != "" && h >= 2 {
		barR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
		a.fill(barR, a.styles.Raised)
		bx := r.X + 1
		backLbl := a.arrowLeft() + " Files"
		bw := a.drawPill(bx, y, " "+backLbl+" ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: bx, Y: y, W: bw, H: 1}, func() {
			v.focusTree = true
			v.selAnchor = -1
		})
		bx += bw + 1

		// Markdown Preview / Raw mode toggle pill for .md / .markdown files
		if isMarkdownFile(snap.RelPath) {
			modeLbl := " Preview ⇄ "
			modeSt := a.styles.Surface.Foreground(a.palette.Success).Bold(true)
			if a.ascii {
				modeLbl = " MD:Preview "
			}
			if v.mdRawMode {
				modeLbl = " Raw ⇄ "
				modeSt = a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
				if a.ascii {
					modeLbl = " MD:Raw "
				}
			}
			if bx+displayWidth(modeLbl) < r.X+r.W-10 {
				mw := a.drawPill(bx, y, modeLbl, modeSt)
				a.registerClick(core.Rect{X: bx, Y: y, W: mw, H: 1}, func() {
					v.mdRawMode = !v.mdRawMode
					v.selAnchor = -1
					v.mdMatchLine = -1
					if v.mdRawMode {
						a.Toast("Markdown: Raw source")
					} else {
						a.Toast("Markdown: Formatted preview")
					}
				})
				bx += mw + 1
			}
		}

		// Right-aligned [@Agent] pill
		refLbl := " @Agent "
		rw := displayWidth(refLbl)
		rightLimit := r.X + r.W - 1
		if rightLimit-rw > bx+4 {
			rx := rightLimit - rw
			a.drawPill(rx, y, refLbl, a.styles.Surface.Foreground(a.palette.Info))
			rel := snap.RelPath
			a.registerClick(core.Rect{X: rx, Y: y, W: rw, H: 1}, func() {
				ref := mentionPath(rel)
				if lo, hi, ok := v.selectedRange(); ok {
					ref = fmt.Sprintf("%s:L%d-L%d", ref, lo+1, hi+1)
					v.selAnchor = -1
				}
				a.sendRefToAgent(ws, ref)
			})
			rightLimit = rx - 1
		}
		if snap.Truncated {
			truncLbl := " " + a.warnGlyph() + " 1 MiB cap "
			tw := displayWidth(truncLbl)
			if rightLimit-tw > bx+4 {
				tx := rightLimit - tw
				a.drawPill(tx, y, truncLbl, a.styles.WarningPill)
				rightLimit = tx - 1
			}
		}
		if avail := rightLimit - bx; avail > 2 {
			pathLbl := snap.RelPath
			if narrow {
				pathLbl = filepath.Base(snap.RelPath)
			}
			if !isMarkdownFile(snap.RelPath) || v.mdRawMode {
				if v.wrap {
					pathLbl += a.dotSep() + "Wrap"
				} else if v.horizScroll > 0 {
					pathLbl += fmt.Sprintf("%s+%d", a.dotSep(), v.horizScroll)
				}
			}
			a.put(bx, y, avail, a.fitFilePath(pathLbl, avail), a.styles.Raised.Foreground(a.palette.Muted))
		}
		y++
		h--
	}

	if v.openingPath != "" && snap.RelPath == "" {
		if time.Since(v.openingAt) < 150*time.Millisecond {
			return
		}
		a.put(r.X+2, y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Opening "+filepath.Base(v.openingPath)+a.ellipsis(), a.styles.Muted)
		return
	}
	if snap.LoadErr != "" {
		a.put(r.X+2, y+1, max(0, r.W-4), a.fit("Error: "+snap.LoadErr, max(0, r.W-4)), a.styles.Danger)
		return
	}
	if snap.Binary {
		a.put(r.X+2, y+1, max(0, r.W-4), "Binary file preview not supported.", a.styles.Muted)
		return
	}
	if len(snap.Lines) == 0 {
		a.put(r.X+2, y+1, max(0, r.W-4), "Select a file on the left, or press Ctrl+P to Quick Open.", a.styles.Muted)
		a.put(r.X+2, y+2, max(0, r.W-4), "Tip: Press v to select lines, then Enter or @ to reference in Agent.", a.styles.Info)
		return
	}

	if v.searchMode || v.searchQuery != "" {
		a.fill(core.Rect{X: r.X, Y: y, W: r.W, H: 1}, a.styles.Surface)
		pw := a.put(r.X+1, y, max(0, r.W-2), "Find: ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		v.searchInput.SyncFrom(v.searchQuery)
		cx := v.searchInput.Render(
			a,
			r.X+1+pw, y, max(0, r.W-2-pw),
			a.styles.Surface.Foreground(a.palette.Accent),
			a.styles.Surface.Foreground(a.palette.Muted),
			"search"+a.ellipsis(),
			false,
		)
		if focused && v.searchMode && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, y)
		}
		y++
		h--
	}
	if h <= 0 {
		return
	}

	if isMarkdownFile(snap.RelPath) && !v.mdRawMode {
		a.drawFilesMarkdownPreview(core.Rect{X: r.X, Y: y, W: r.W, H: h}, snap, v, p.ID)
		return
	}

	total := len(snap.Lines)
	if v.codeLine >= total {
		v.codeLine = total - 1
	}
	if v.codeLine < 0 {
		v.codeLine = 0
	}

	// Reserve a bottom warning row when preview was truncated at 1 MiB.
	viewH := h
	showTruncFooter := snap.Truncated && h >= 4
	if showTruncFooter {
		viewH--
	}

	// Dynamic line-number gutter width so >=10,000 and >=100,000 lines never clip or collide.
	digits := len(strconv.Itoa(max(1, total)))
	gutterW := max(4, digits+1)
	if r.W < gutterW+6 {
		gutterW = max(3, r.W/3)
	}
	codeW := max(1, r.W-gutterW-1)
	selLo, selHi, hasSel := v.selectedRange()

	if v.wrap {
		a.drawFilesCodeWrapped(core.Rect{X: r.X, Y: y, W: r.W, H: viewH}, p.ID, snap, v, focused, gutterW, codeW, selLo, selHi, hasSel)
	} else {
		if v.followCode {
			if v.codeLine < v.codeScroll {
				v.codeScroll = v.codeLine
			}
			if v.codeLine >= v.codeScroll+viewH {
				v.codeScroll = v.codeLine - viewH + 1
			}
			v.followCode = false
		}
		maxCodeScroll := max(0, total-viewH)
		if v.codeScroll > maxCodeScroll {
			v.codeScroll = maxCodeScroll
		}
		if v.codeScroll < 0 {
			v.codeScroll = 0
		}

		maxVisOver := 0
		visCount := min(viewH, total-v.codeScroll)
		for row := 0; row < visCount; row++ {
			lw := displayWidth(expandTabs(snap.Lines[v.codeScroll+row], 2))
			if over := lw - codeW; over > maxVisOver {
				maxVisOver = over
			}
		}
		v.maxHorizScroll = maxVisOver
		if v.horizScroll > v.maxHorizScroll {
			v.horizScroll = v.maxHorizScroll
		}
		if v.horizScroll < 0 {
			v.horizScroll = 0
		}

		for row := 0; row < visCount; row++ {
			lineIdx := v.codeScroll + row
			lineY := y + row
			bg := a.palette.BG
			if hasSel && lineIdx >= selLo && lineIdx <= selHi {
				bg = a.palette.Selection
			} else if focused && lineIdx == v.codeLine {
				bg = a.palette.Raised
			}
			if bg != a.palette.BG {
				a.fill(core.Rect{X: r.X, Y: lineY, W: r.W - 1, H: 1}, tcell.StyleDefault.Background(bg))
			}
			numSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.Disabled)
			if focused && lineIdx == v.codeLine {
				numSt = tcell.StyleDefault.Background(bg).Foreground(a.palette.Accent).Bold(true)
			}
			numFmt := fmt.Sprintf("%*d ", gutterW-1, lineIdx+1)
			a.put(r.X, lineY, gutterW, numFmt, numSt)

			var spans []syntax.Span
			if lineIdx < len(snap.LineSpans) {
				spans = snap.LineSpans[lineIdx]
			}
			baseSt := tcell.StyleDefault.Background(bg).Foreground(a.palette.FG)
			if v.horizScroll == 0 {
				a.drawStyledHighlightedLine(r.X+gutterW, lineY, codeW, snap.Lines[lineIdx], spans, baseSt)
			} else {
				runs := a.highlightedLineRuns(snap.Lines[lineIdx], spans, baseSt)
				a.drawStyledRunsSlice(r.X+gutterW, lineY, codeW, v.horizScroll, runs, baseSt.Foreground(a.palette.Muted))
			}
			clickedLine := lineIdx
			paneID := p.ID
			a.registerClick(core.Rect{X: r.X, Y: lineY, W: max(0, r.W-1), H: 1}, func() {
				a.layoutPort().FocusPane(paneID)
				a.focus = FocusFiles
				v.focusTree = false
				v.codeLine = clickedLine
			})
		}
		a.drawScrollbar(r.X+r.W-1, y, viewH, total, v.codeScroll, viewH)
	}

	if showTruncFooter {
		fy := y + viewH
		a.fill(core.Rect{X: r.X, Y: fy, W: r.W, H: 1}, a.styles.Surface)
		msg := fmt.Sprintf(" %s File truncated at 1 MiB preview limit (%d lines shown)", a.warnGlyph(), total)
		a.put(r.X, fy, r.W, a.fit(msg, r.W), a.styles.Surface.Foreground(a.palette.Warning).Bold(true))
	}
}

func wrappedVisualRowCount(line string, codeW int) int {
	if codeW <= 0 || line == "" {
		return 1
	}
	w := displayWidth(expandTabs(line, 2))
	if w <= codeW {
		return 1
	}
	return (w + codeW - 1) / codeW
}
