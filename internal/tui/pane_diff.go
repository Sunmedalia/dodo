package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/review"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

const diffAsyncTimeout = 15 * time.Second

type diffSyntaxCacheKey struct {
	relPath string
	fileRev uint64
}

type diffRowsCacheKey struct {
	relPath    string
	fileRev    uint64
	hunkCount  int
	added      int
	removed    int
	width      int
	sideBySide bool
	wrap       bool
	palette    Palette
	ascii      bool
}

type diffPaneView struct {
	fileIdx        int
	fileScroll     int
	followFiles    bool
	hunkIdx        int
	followHunk     bool
	scroll         int
	horizScroll    int
	maxHorizScroll int
	wrap           bool
	sideBySide     bool
	focusFiles     bool // true = left file list focused, false = right diff content focused

	// Per-frame hitboxes for independent mouse-wheel scrolling
	fileRect core.Rect
	diffRect core.Rect

	// Async operation state
	refreshSeq uint64
	refreshing bool
	mutating   bool

	// Per-file syntax highlight & rendered row caches
	synKey      diffSyntaxCacheKey
	oldSynLines [][]syntax.Span
	newSynLines [][]syntax.Span

	rowsKey      diffRowsCacheKey
	rowsValid    bool
	hunkStartRow []int
	unifiedRows  []unifiedRow
	splitRows    []splitDiffRow

	showPR           bool // show the pull request view instead of the change list
	prScroll         int
	prNumber         int // 0 = PR of the workspace's current branch
	prRowsCacheKey   prRowsCacheKey
	prRowsCacheValid bool
	prCachedRows     []prRow
}

func (a *App) drawDiffPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if ws == nil || p == nil || ws.Review == nil {
		return
	}
	v := a.diffView(p.ID)
	files := ws.Review.Files()
	sum := ws.Review.Summary()

	diffMark := "Δ"
	if a.ascii {
		diffMark = "D"
	}
	title := diffMark + " Diff"
	badge := "clean"
	badgeSt := a.styles.Muted
	if v.refreshing || ws.Review.Reloading() {
		badge = spinnerGlyph(a.animFrame, a.ascii) + " refreshing"
		badgeSt = a.styles.Accent.Bold(true)
	}
	if sum.PendingFiles > 0 {
		title = fmt.Sprintf("%s Diff (%d)", diffMark, sum.PendingFiles)
		if !v.refreshing && !ws.Review.Reloading() {
			badge = fmt.Sprintf("+%d -%d", sum.Added, sum.Removed)
			badgeSt = a.styles.Success
		}
	}

	closable := len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, closable, p.ID)
	if inner.W < 8 || inner.H < 4 {
		return
	}
	a.drawDiffTabs(ws, core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, v, len(files))
	inner = core.Rect{X: inner.X, Y: inner.Y + 1, W: inner.W, H: inner.H - 1}
	v.fileRect = core.Rect{}
	v.diffRect = core.Rect{}
	if v.showPR {
		a.drawPRView(ws, inner, v, focused)
		return
	}
	if ws.Review.Reloading() {
		a.put(inner.X+2, inner.Y+1, max(0, inner.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Branch switch in progress: reloading the review baseline"+a.ellipsis(), a.styles.Muted)
		a.put(inner.X+2, inner.Y+2, max(0, inner.W-4), "Accept / Reject are disabled until it finishes.", a.styles.Muted)
		return
	}
	if issues := ws.Review.Issues(); len(issues) > 0 {
		inner = a.drawReviewIssues(inner, issues)
	}
	if len(files) == 0 {
		a.put(inner.X+2, inner.Y+1, max(0, inner.W-4), "No pending changes to review.", a.styles.Muted)
		a.put(inner.X+2, inner.Y+2, max(0, inner.W-4), "Press g to refresh from git, or ask the Agent to edit code.", a.styles.Muted)
		a.put(inner.X+2, inner.Y+3, max(0, inner.W-4), "Press p to view this branch's pull request.", a.styles.Muted)
		return
	}
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	curFile := files[v.fileIdx]
	if v.hunkIdx >= len(curFile.Hunks) {
		v.hunkIdx = max(0, len(curFile.Hunks)-1)
	}

	// Narrow pane: switch cleanly between changed file list and diff content.
	narrow := inner.W < 48
	if narrow {
		if v.focusFiles {
			a.drawDiffFileList(inner, files, v, focused)
			return
		}
		a.drawDiffContent(inner, curFile, len(files), v, focused, true)
		return
	}

	listW := min(26, inner.W/3)
	listR := core.Rect{X: inner.X, Y: inner.Y, W: listW, H: inner.H}
	a.drawDiffFileList(listR, files, v, focused && v.focusFiles)
	g := a.glyphs()
	for y := inner.Y; y < inner.Y+inner.H; y++ {
		a.put(inner.X+listW, y, 1, g.v, a.styles.Border)
	}
	diffR := core.Rect{X: inner.X + listW + 1, Y: inner.Y, W: inner.W - listW - 1, H: inner.H}
	a.drawDiffContent(diffR, curFile, len(files), v, focused && !v.focusFiles, false)
}

func (a *App) drawDiffFileList(r core.Rect, files []*review.File, v *diffPaneView, focused bool) {
	v.fileRect = r
	a.fill(r, a.styles.Surface)
	if r.W < 4 || r.H < 1 {
		return
	}
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(fmt.Sprintf("FILES (%d)", len(files)), max(0, r.W-2)), hdrSt)

	listH := max(0, r.H-1)
	if listH <= 0 {
		return
	}
	if v.followFiles {
		if v.fileIdx < v.fileScroll {
			v.fileScroll = v.fileIdx
		}
		if v.fileIdx >= v.fileScroll+listH {
			v.fileScroll = v.fileIdx - listH + 1
		}
		v.followFiles = false
	}
	maxFileScroll := max(0, len(files)-listH)
	if v.fileScroll > maxFileScroll {
		v.fileScroll = maxFileScroll
	}
	if v.fileScroll < 0 {
		v.fileScroll = 0
	}

	hasSB := len(files) > listH && r.W >= 8
	contentW := r.W
	if hasSB {
		contentW--
	}

	for row := 0; row < min(listH, len(files)-v.fileScroll); row++ {
		idx := v.fileScroll + row
		f := files[idx]
		y := r.Y + 1 + row
		rowR := core.Rect{X: r.X, Y: y, W: contentW, H: 1}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if idx == v.fileIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		stat := fmt.Sprintf("+%d/-%d", f.Added, f.Removed)
		sw := displayWidth(stat)
		if contentW >= sw+8 {
			avail := max(2, contentW-sw-3)
			a.put(r.X+1, y, avail, a.fit(f.RelPath, avail), st)
			a.put(r.X+contentW-sw-1, y, sw, stat, st.Foreground(a.palette.Info))
		} else {
			avail := max(1, contentW-2)
			a.put(r.X+1, y, avail, a.fit(f.RelPath, avail), st)
		}

		capturedIdx := idx
		a.registerClick(rowR, func() {
			v.fileIdx = capturedIdx
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
			v.focusFiles = false
		})
	}
	if hasSB {
		a.drawScrollbar(r.X+r.W-1, r.Y+1, listH, len(files), v.fileScroll, listH)
	}
}

func (a *App) drawDiffContent(r core.Rect, f *review.File, fileCount int, v *diffPaneView, focused bool, narrow bool) {
	v.diffRect = r
	if r.W < 6 || r.H < 3 {
		return
	}
	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	effectiveSplit := v.sideBySide && bodyR.W >= 40

	// Header line with clickable [← Files] pill, file path, and effective view mode
	hdrR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	x := r.X
	if narrow || fileCount > 1 {
		backLbl := fmt.Sprintf(" %s Files(%d) ", a.arrowLeft(), fileCount)
		bw := a.drawPill(x, r.Y, backLbl, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, func() {
			v.focusFiles = true
		})
		x += bw + 1
	}
	modeLbl := "Unified"
	if effectiveSplit {
		modeLbl = "Split"
	}
	extraMode := ""
	if v.wrap {
		extraMode = a.dotSep() + "Wrap"
	} else if v.horizScroll > 0 {
		extraMode = fmt.Sprintf("%s+%d", a.dotSep(), v.horizScroll)
	}
	hdr := fmt.Sprintf("%s (%d hunks%s%s%s)", f.RelPath, len(f.Hunks), a.dotSep(), modeLbl, extraMode)
	if avail := r.X + r.W - x; avail > 2 {
		a.put(x, r.Y, avail, a.fit(hdr, avail), a.styles.Raised.Bold(true))
	}

	if bodyR.H <= 0 {
		return
	}
	a.ensureDiffRowsCache(bodyR.W, f, v, effectiveSplit)

	if effectiveSplit {
		a.drawDiffSideBySide(bodyR, v)
		return
	}
	a.drawDiffUnified(bodyR, v)
}

type unifiedRow struct {
	isHdr    bool
	hunk     int
	hdrBase  string
	gutter   string
	gutterSt tcell.Style
	codeRuns []styledRun
	baseSt   tcell.Style
}

type splitDiffRow struct {
	isHdr         bool
	hunk          int
	hdrBase       string
	leftGutter    string
	leftGutterSt  tcell.Style
	leftRuns      []styledRun
	leftSt        tcell.Style
	rightGutter   string
	rightGutterSt tcell.Style
	rightRuns     []styledRun
	rightSt       tcell.Style
}

func (a *App) ensureDiffSyntaxCache(f *review.File, v *diffPaneView) {
	key := diffSyntaxCacheKey{
		relPath: f.RelPath,
		fileRev: f.Rev,
	}
	if v.synKey == key {
		return
	}
	v.synKey = key
	v.oldSynLines = syntax.HighlightLines(f.RelPath, f.BaseText)
	v.newSynLines = syntax.HighlightLines(f.RelPath, f.CurrText)
}

func (a *App) buildDiffCodeRuns(text string, synSpans []syntax.Span, wordSpans []review.ByteSpan, baseSt tcell.Style, wordBG tcell.Color) []styledRun {
	if text == "" {
		return nil
	}
	if len(synSpans) == 0 && len(wordSpans) == 0 {
		return []styledRun{{text: expandTabs(text, 2), style: baseSt}}
	}
	n := len(text)
	pts := make([]int, 0, 2+len(synSpans)*2+len(wordSpans)*2)
	pts = append(pts, 0, n)
	for _, sp := range synSpans {
		if sp.Start >= 0 && sp.Start <= n {
			pts = append(pts, sp.Start)
		}
		if sp.End >= 0 && sp.End <= n {
			pts = append(pts, sp.End)
		}
	}
	for _, ws := range wordSpans {
		if ws.Start >= 0 && ws.Start <= n {
			pts = append(pts, ws.Start)
		}
		if ws.End >= 0 && ws.End <= n {
			pts = append(pts, ws.End)
		}
	}
	sort.Ints(pts)

	bg := baseSt.GetBackground()
	runs := make([]styledRun, 0, len(pts))
	si, wi := 0, 0
	for i := 0; i+1 < len(pts); i++ {
		s, e := pts[i], pts[i+1]
		if e <= s {
			continue
		}
		for si < len(synSpans) && synSpans[si].End <= s {
			si++
		}
		for wi < len(wordSpans) && wordSpans[wi].End <= s {
			wi++
		}
		st := baseSt
		curBG := bg
		inWord := wi < len(wordSpans) && wordSpans[wi].Start <= s && wordSpans[wi].End >= e
		if inWord && wordBG.Valid() {
			curBG = wordBG
			st = st.Background(wordBG).Bold(true)
		}
		if si < len(synSpans) && synSpans[si].Start <= s && synSpans[si].End >= e && synSpans[si].Token != syntax.TokenPlain {
			st = a.palette.syntaxStyle(synSpans[si].Token, curBG)
			if inWord {
				st = st.Bold(true)
			}
		}
		seg := expandTabs(text[s:e], 2)
		if len(runs) > 0 && runs[len(runs)-1].style == st {
			runs[len(runs)-1].text += seg
		} else {
			runs = append(runs, styledRun{text: seg, style: st})
		}
	}
	return runs
}

func diffMaxLineNum(f *review.File) int {
	m := 1
	for _, h := range f.Hunks {
		for _, dr := range h.Rows {
			if dr.OldNum > m {
				m = dr.OldNum
			}
			if dr.NewNum > m {
				m = dr.NewNum
			}
		}
	}
	return m
}

func (a *App) ensureDiffRowsCache(bodyW int, f *review.File, v *diffPaneView, split bool) {
	key := diffRowsCacheKey{
		relPath:    f.RelPath,
		fileRev:    f.Rev,
		hunkCount:  len(f.Hunks),
		added:      f.Added,
		removed:    f.Removed,
		width:      bodyW,
		sideBySide: split,
		wrap:       v.wrap,
		palette:    a.palette,
		ascii:      a.ascii,
	}
	if v.rowsValid && v.rowsKey == key {
		return
	}
	a.ensureDiffSyntaxCache(f, v)
	numW := max(4, len(strconv.Itoa(diffMaxLineNum(f))))
	blankNum := strings.Repeat(" ", numW)
	hunkStarts := make([]int, len(f.Hunks))

	synAt := func(lines [][]syntax.Span, oneBased int) []syntax.Span {
		if oneBased <= 0 || oneBased-1 >= len(lines) {
			return nil
		}
		return lines[oneBased-1]
	}

	if split {
		halfW := max(1, (bodyW-2)/2)
		rightW := max(1, bodyW-1-halfW-1)
		leftCodeW := max(1, halfW-(numW+1))
		rightCodeW := max(1, rightW-(numW+1))
		rows := make([]splitDiffRow, 0, len(f.Hunks)*8)
		for hi, h := range f.Hunks {
			hunkStarts[hi] = len(rows)
			rows = append(rows, splitDiffRow{
				isHdr:   true,
				hunk:    hi,
				hdrBase: fmt.Sprintf("@@ Hunk %d/%d  [a:Accept r:Reject] @@", hi+1, len(f.Hunks)),
			})
			for _, dr := range h.Rows {
				lGutter, rGutter := "", ""
				lSt, rSt := a.styles.Base, a.styles.Base
				lGutterSt := a.styles.Base.Foreground(a.palette.Disabled)
				rGutterSt := a.styles.Base.Foreground(a.palette.Disabled)
				var lRuns, rRuns []styledRun
				if dr.OldNum > 0 {
					lGutter = fmt.Sprintf("%*d ", numW, dr.OldNum)
					if dr.Removed {
						lSt = a.styles.DiffDel
						lGutterSt = a.styles.DiffDel
						lRuns = a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					} else {
						lRuns = a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), nil, a.styles.Base, tcell.ColorDefault)
					}
				}
				if dr.NewNum > 0 {
					rGutter = fmt.Sprintf("%*d ", numW, dr.NewNum)
					if dr.Added {
						rSt = a.styles.DiffAdd
						rGutterSt = a.styles.DiffAdd
						rRuns = a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					} else {
						rRuns = a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
					}
				}
				if !v.wrap {
					rows = append(rows, splitDiffRow{
						hunk:          hi,
						leftGutter:    lGutter,
						leftGutterSt:  lGutterSt,
						leftRuns:      lRuns,
						leftSt:        lSt,
						rightGutter:   rGutter,
						rightGutterSt: rGutterSt,
						rightRuns:     rRuns,
						rightSt:       rSt,
					})
					continue
				}
				lWrapped := [][]styledRun{{}}
				if len(lRuns) > 0 {
					lWrapped = wrapStyledRunsPreserveSpace(lRuns, leftCodeW, leftCodeW)
				}
				rWrapped := [][]styledRun{{}}
				if len(rRuns) > 0 {
					rWrapped = wrapStyledRunsPreserveSpace(rRuns, rightCodeW, rightCodeW)
				}
				lineN := max(len(lWrapped), len(rWrapped))
				for li := 0; li < lineN; li++ {
					lg, rg := "", ""
					var lr, rr []styledRun
					if li == 0 {
						lg, rg = lGutter, rGutter
					} else {
						if lGutter != "" {
							lg = blankNum + " "
						}
						if rGutter != "" {
							rg = blankNum + " "
						}
					}
					if li < len(lWrapped) {
						lr = lWrapped[li]
					}
					if li < len(rWrapped) {
						rr = rWrapped[li]
					}
					rows = append(rows, splitDiffRow{
						hunk:          hi,
						leftGutter:    lg,
						leftGutterSt:  lGutterSt,
						leftRuns:      lr,
						leftSt:        lSt,
						rightGutter:   rg,
						rightGutterSt: rGutterSt,
						rightRuns:     rr,
						rightSt:       rSt,
					})
				}
			}
		}
		v.splitRows = rows
		v.unifiedRows = nil
	} else {
		gutterW := numW*2 + 4 // "%*d %*d + "
		codeW := max(1, bodyW-1-gutterW)
		contGutter := blankNum + " " + blankNum + "   "
		rows := make([]unifiedRow, 0, len(f.Hunks)*8)
		appendCodeRow := func(hi int, gutter string, gutterSt, baseSt tcell.Style, runs []styledRun) {
			if !v.wrap || len(runs) == 0 {
				rows = append(rows, unifiedRow{
					hunk:     hi,
					gutter:   gutter,
					gutterSt: gutterSt,
					codeRuns: runs,
					baseSt:   baseSt,
				})
				return
			}
			wrapped := wrapStyledRunsPreserveSpace(runs, codeW, codeW)
			for li, wr := range wrapped {
				gStr := contGutter
				if li == 0 {
					gStr = gutter
				}
				rows = append(rows, unifiedRow{
					hunk:     hi,
					gutter:   gStr,
					gutterSt: gutterSt,
					codeRuns: wr,
					baseSt:   baseSt,
				})
			}
		}
		for hi, h := range f.Hunks {
			hunkStarts[hi] = len(rows)
			rows = append(rows, unifiedRow{
				isHdr:   true,
				hunk:    hi,
				hdrBase: fmt.Sprintf("@@ Hunk %d/%d  -%d +%d  [a:Accept r:Reject] @@", hi+1, len(f.Hunks), h.BaseStartLine+1, h.CurrStartLine+1),
			})
			for _, dr := range h.Rows {
				switch {
				case dr.Removed && dr.Added:
					delGutter := fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blankNum)
					delRuns := a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					appendCodeRow(hi, delGutter, a.styles.DiffDel, a.styles.DiffDel, delRuns)

					addGutter := fmt.Sprintf("%s %*d + ", blankNum, numW, dr.NewNum)
					addRuns := a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					appendCodeRow(hi, addGutter, a.styles.DiffAdd, a.styles.DiffAdd, addRuns)
				case dr.Removed:
					delGutter := fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blankNum)
					delRuns := a.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					appendCodeRow(hi, delGutter, a.styles.DiffDel, a.styles.DiffDel, delRuns)
				case dr.Added:
					addGutter := fmt.Sprintf("%s %*d + ", blankNum, numW, dr.NewNum)
					addRuns := a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					appendCodeRow(hi, addGutter, a.styles.DiffAdd, a.styles.DiffAdd, addRuns)
				default:
					ctxGutter := fmt.Sprintf("%*d %*d   ", numW, dr.OldNum, numW, dr.NewNum)
					ctxRuns := a.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
					appendCodeRow(hi, ctxGutter, a.styles.Base.Foreground(a.palette.Disabled), a.styles.Base, ctxRuns)
				}
			}
		}
		v.unifiedRows = rows
		v.splitRows = nil
	}

	v.hunkStartRow = hunkStarts
	maxHoriz := 0
	if !v.wrap {
		if split {
			halfW := max(1, (bodyW-2)/2)
			rightW := max(1, bodyW-1-halfW-1)
			leftCodeW := max(1, halfW-(numW+1))
			rightCodeW := max(1, rightW-(numW+1))
			for _, sr := range v.splitRows {
				if sr.isHdr {
					continue
				}
				if over := styledRunsDisplayWidth(sr.leftRuns) - leftCodeW; over > maxHoriz {
					maxHoriz = over
				}
				if over := styledRunsDisplayWidth(sr.rightRuns) - rightCodeW; over > maxHoriz {
					maxHoriz = over
				}
			}
		} else {
			codeW := max(1, bodyW-1-(numW*2+4))
			for _, ur := range v.unifiedRows {
				if ur.isHdr {
					continue
				}
				if over := styledRunsDisplayWidth(ur.codeRuns) - codeW; over > maxHoriz {
					maxHoriz = over
				}
			}
		}
	}
	v.maxHorizScroll = maxHoriz
	if v.horizScroll > v.maxHorizScroll {
		v.horizScroll = v.maxHorizScroll
	}
	v.rowsKey = key
	v.rowsValid = true
}

func styledRunsDisplayWidth(runs []styledRun) int {
	w := 0
	for _, r := range runs {
		w += displayWidth(r.text)
	}
	return w
}

func (a *App) syncDiffHunkScroll(v *diffPaneView, total, viewH int) {
	maxScroll := max(0, total-viewH)
	if v.followHunk {
		if v.hunkIdx >= 0 && v.hunkIdx < len(v.hunkStartRow) {
			target := v.hunkStartRow[v.hunkIdx]
			if target > 0 && viewH > 3 {
				target--
			}
			v.scroll = max(0, min(maxScroll, target))
		}
		v.followHunk = false
	}
	if v.scroll > maxScroll {
		v.scroll = maxScroll
	}
	if v.scroll < 0 {
		v.scroll = 0
	}
}

func (a *App) drawDiffUnified(r core.Rect, v *diffPaneView) {
	rows := v.unifiedRows
	total := len(rows)
	a.syncDiffHunkScroll(v, total, r.H)
	if v.horizScroll > v.maxHorizScroll {
		v.horizScroll = v.maxHorizScroll
	}
	if v.horizScroll < 0 {
		v.horizScroll = 0
	}
	rowW := max(0, r.W-1)
	for row := 0; row < min(r.H, total-v.scroll); row++ {
		ur := rows[v.scroll+row]
		y := r.Y + row
		if ur.isHdr {
			marker := "  "
			hSt := a.styles.Surface.Foreground(a.palette.Info)
			if ur.hunk == v.hunkIdx {
				marker = a.caretRight() + " "
				hSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
			}
			a.fill(core.Rect{X: r.X, Y: y, W: rowW, H: 1}, hSt)
			a.put(r.X, y, rowW, marker+ur.hdrBase, hSt)
			continue
		}
		a.fill(core.Rect{X: r.X, Y: y, W: rowW, H: 1}, ur.baseSt)
		gw := a.put(r.X, y, rowW, ur.gutter, ur.gutterSt)
		codeW := max(0, rowW-gw)
		if codeW > 0 && len(ur.codeRuns) > 0 {
			scrollX := v.horizScroll
			if v.wrap {
				scrollX = 0
			}
			a.drawStyledRunsSlice(r.X+gw, y, codeW, scrollX, ur.codeRuns, ur.baseSt.Foreground(a.palette.Muted))
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.scroll, r.H)
}

func (a *App) drawDiffSideBySide(r core.Rect, v *diffPaneView) {
	rows := v.splitRows
	halfW := max(1, (r.W-2)/2)
	rightW := max(0, r.W-1-halfW-1)
	total := len(rows)
	a.syncDiffHunkScroll(v, total, r.H)
	if v.horizScroll > v.maxHorizScroll {
		v.horizScroll = v.maxHorizScroll
	}
	if v.horizScroll < 0 {
		v.horizScroll = 0
	}
	g := a.glyphs()
	scrollX := v.horizScroll
	if v.wrap {
		scrollX = 0
	}
	for row := 0; row < min(r.H, total-v.scroll); row++ {
		sr := rows[v.scroll+row]
		y := r.Y + row
		if sr.isHdr {
			marker := "  "
			hSt := a.styles.Surface.Foreground(a.palette.Info)
			if sr.hunk == v.hunkIdx {
				marker = a.caretRight() + " "
				hSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
			}
			a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, hSt)
			a.put(r.X, y, r.W-1, marker+sr.hdrBase, hSt)
			continue
		}
		a.fill(core.Rect{X: r.X, Y: y, W: halfW, H: 1}, sr.leftSt)
		if sr.leftGutter != "" {
			lgw := a.put(r.X, y, halfW, sr.leftGutter, sr.leftGutterSt)
			if cw := max(0, halfW-lgw); cw > 0 && len(sr.leftRuns) > 0 {
				a.drawStyledRunsSlice(r.X+lgw, y, cw, scrollX, sr.leftRuns, sr.leftSt.Foreground(a.palette.Muted))
			}
		}
		a.put(r.X+halfW, y, 1, g.v, a.styles.Border)
		a.fill(core.Rect{X: r.X + halfW + 1, Y: y, W: rightW, H: 1}, sr.rightSt)
		if sr.rightGutter != "" && rightW > 0 {
			rgw := a.put(r.X+halfW+1, y, rightW, sr.rightGutter, sr.rightGutterSt)
			if cw := max(0, rightW-rgw); cw > 0 && len(sr.rightRuns) > 0 {
				a.drawStyledRunsSlice(r.X+halfW+1+rgw, y, cw, scrollX, sr.rightRuns, sr.rightSt.Foreground(a.palette.Muted))
			}
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, total, v.scroll, r.H)
}

func (a *App) refreshDiffAsync(ws *core.Workspace, v *diffPaneView) {
	if ws == nil || ws.Review == nil || v == nil || v.mutating {
		return
	}
	v.refreshSeq++
	seq := v.refreshSeq
	v.refreshing = true
	rev := ws.Review
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		err := rev.RefreshFromGit(ctx)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.refreshSeq != seq {
				return
			}
			v.refreshing = false
			v.rowsValid = false
			if err != nil {
				a.Toast("Refresh failed: " + err.Error())
			} else {
				a.Toast("Refreshed diff from git")
			}
		})
	})
}

func (a *App) hasRefreshingDiff() bool {
	for _, dv := range a.diffViews {
		if dv != nil && (dv.refreshing || dv.mutating) {
			return true
		}
	}
	return false
}

func (a *App) handleDiffKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil || ws.Review == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil {
		return
	}
	v := a.diffView(p.ID)
	files := ws.Review.Files()

	if v.showPR {
		a.handlePRKey(ws, v, e, name)
		return
	}
	if name == "p" && e.Str() == "p" {
		a.togglePRView(ws, v)
		return
	}
	if name == "g" && e.Str() == "g" {
		a.refreshDiffAsync(ws, v)
		return
	}
	if name == "escape" {
		if !v.focusFiles && len(files) > 0 {
			v.focusFiles = true
			return
		}
		a.mgr.FocusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return
	}
	if len(files) == 0 {
		return
	}
	// Always clamp indices before acting so background refreshes cannot trigger out-of-bounds panics.
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	if v.hunkIdx >= len(files[v.fileIdx].Hunks) {
		v.hunkIdx = max(0, len(files[v.fileIdx].Hunks)-1)
	}

	switch name {
	case "tab":
		v.focusFiles = !v.focusFiles
	case "backspace":
		if !v.focusFiles {
			v.focusFiles = true
		}
	case "h", "left":
		if !v.focusFiles {
			if !v.wrap && v.horizScroll > 0 {
				v.horizScroll = max(0, v.horizScroll-4)
			} else {
				v.focusFiles = true
			}
		}
	case "l", "right":
		if v.focusFiles {
			v.focusFiles = false
		} else if !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+4)
		}
	case "shift+left":
		if !v.focusFiles && !v.wrap {
			v.horizScroll = max(0, v.horizScroll-12)
		}
	case "shift+right":
		if !v.focusFiles && !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
		}
	case "0":
		if !v.focusFiles {
			v.horizScroll = 0
		}
	case "w":
		v.wrap = !v.wrap
		v.horizScroll = 0
		v.rowsValid = false
		if v.wrap {
			a.Toast("Diff: Soft wrap on")
		} else {
			a.Toast("Diff: Soft wrap off")
		}
	case "v":
		v.sideBySide = !v.sideBySide
		v.rowsValid = false
	case "j", "down":
		if v.focusFiles {
			if v.fileIdx+1 < len(files) {
				v.fileIdx++
				v.followFiles = true
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		} else {
			v.scroll++
		}
	case "k", "up":
		if v.focusFiles {
			if v.fileIdx > 0 {
				v.fileIdx--
				v.followFiles = true
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		} else if v.scroll > 0 {
			v.scroll--
		}
	case "pagedown", "ctrl+d":
		if v.focusFiles {
			v.fileIdx = min(len(files)-1, v.fileIdx+10)
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
		} else {
			v.scroll += 12
		}
	case "pageup", "ctrl+u":
		if v.focusFiles {
			v.fileIdx = max(0, v.fileIdx-10)
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
		} else {
			v.scroll = max(0, v.scroll-12)
		}
	case "enter":
		if v.focusFiles {
			v.focusFiles = false
		}
	case "n":
		if e.Str() == "N" { // normalizeKey lowercases runes; N steps back
			a.prevDiffHunk(v, files)
			return
		}
		if v.fileIdx < len(files) && v.hunkIdx+1 < len(files[v.fileIdx].Hunks) {
			v.hunkIdx++
			v.followHunk = true
		} else if v.fileIdx+1 < len(files) {
			v.fileIdx++
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
			v.followHunk = true
		}
	case "shift+n":
		a.prevDiffHunk(v, files)
	case "o":
		if v.fileIdx >= 0 && v.fileIdx < len(files) {
			rel := files[v.fileIdx].RelPath
			fp := a.mgr.FocusKind(core.PaneFiles)
			if fp != nil {
				fc := paneFilesCtrl(ws, fp)
				fv := a.filesView(fp.ID)
				a.focus = FocusFiles
				a.recordMRUFile(ws.Root, rel)
				a.openFileAsync(fc, fp.ID, rel, func() {
					fv.focusTree = false
					fv.codeLine = 0
					fv.codeScroll = 0
					fv.horizScroll = 0
					fv.selAnchor = -1
				})
			}
		}
	default:
		switch e.Str() {
		case "H":
			if !v.focusFiles && !v.wrap {
				v.horizScroll = max(0, v.horizScroll-12)
			}
			return
		case "L":
			if !v.focusFiles && !v.wrap {
				v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
			}
			return
		case "a", "A", "r", "R":
			if ws.Review.Reloading() {
				a.Toast("Review baseline is reloading after a branch switch")
				return
			}
			if v.mutating || v.refreshing {
				return
			}
		default:
			return
		}
		action := e.Str()
		target := files[v.fileIdx]
		absPath := target.AbsPath
		fileRev := target.Rev
		hunkIdx := v.hunkIdx
		rev := ws.Review
		v.mutating = true
		a.spawnBG(func(bgCtx context.Context) {
			var (
				ok  bool
				err error
			)
			switch action {
			case "a":
				ok, err = rev.AcceptHunkByPath(absPath, fileRev, hunkIdx)
			case "A":
				ok, err = rev.AcceptFileByPath(absPath, fileRev)
			case "r":
				err = rev.RejectHunkByPath(absPath, fileRev, hunkIdx)
				ok = err == nil
			case "R":
				err = rev.RejectFileByPath(absPath, fileRev)
				ok = err == nil
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				v.mutating = false
				v.rowsValid = false
				if err != nil {
					if action == "a" || action == "A" {
						a.Toast("Accept failed: " + err.Error())
					} else {
						a.Toast("Reject failed: " + err.Error())
					}
					return
				}
				switch action {
				case "a":
					if ok {
						a.Toast("Accepted hunk")
					}
				case "A":
					if ok {
						a.Toast("Accepted file")
						v.hunkIdx = 0
						v.scroll = 0
						v.horizScroll = 0
					}
				case "r":
					a.Toast("Rejected hunk (restored on disk)")
				case "R":
					a.Toast("Rejected file (restored on disk)")
					v.hunkIdx = 0
					v.scroll = 0
					v.horizScroll = 0
				}
			})
		})
	}
}

func (a *App) prevDiffHunk(v *diffPaneView, files []*review.File) {
	if len(files) == 0 {
		return
	}
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	if v.hunkIdx > 0 {
		v.hunkIdx--
		v.followHunk = true
	} else if v.fileIdx > 0 {
		v.fileIdx--
		v.followFiles = true
		v.hunkIdx = max(0, len(files[v.fileIdx].Hunks)-1)
		v.scroll = 0
		v.horizScroll = 0
		v.followHunk = true
	}
}
