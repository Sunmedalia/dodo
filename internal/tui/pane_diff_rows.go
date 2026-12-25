package tui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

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

func (c *diffController) ensureDiffSyntaxCache(f *review.File, v *diffPaneView) {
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

func (c *diffController) buildDiffCodeRuns(text string, synSpans []syntax.Span, wordSpans []review.ByteSpan, baseSt tcell.Style, wordBG tcell.Color) []styledRun {
	a := c.a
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

func (c *diffController) ensureDiffRowsCache(bodyW int, f *review.File, v *diffPaneView, split bool) {
	a := c.a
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
	c.ensureDiffSyntaxCache(f, v)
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
				hdrBase: fmt.Sprintf("@@ Hunk %d/%d  -%d +%d @@", hi+1, len(f.Hunks), h.BaseStartLine+1, h.CurrStartLine+1),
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
						lRuns = c.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					} else {
						lRuns = c.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), nil, a.styles.Base, tcell.ColorDefault)
					}
				}
				if dr.NewNum > 0 {
					rGutter = fmt.Sprintf("%*d ", numW, dr.NewNum)
					if dr.Added {
						rSt = a.styles.DiffAdd
						rGutterSt = a.styles.DiffAdd
						rRuns = c.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					} else {
						rRuns = c.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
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
				hdrBase: fmt.Sprintf("@@ Hunk %d/%d  -%d +%d @@", hi+1, len(f.Hunks), h.BaseStartLine+1, h.CurrStartLine+1),
			})
			for _, dr := range h.Rows {
				switch {
				case dr.Removed && dr.Added:
					delGutter := fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blankNum)
					delRuns := c.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					appendCodeRow(hi, delGutter, a.styles.DiffDel, a.styles.DiffDel, delRuns)

					addGutter := fmt.Sprintf("%s %*d + ", blankNum, numW, dr.NewNum)
					addRuns := c.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					appendCodeRow(hi, addGutter, a.styles.DiffAdd, a.styles.DiffAdd, addRuns)
				case dr.Removed:
					delGutter := fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blankNum)
					delRuns := c.buildDiffCodeRuns(dr.OldLine, synAt(v.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
					appendCodeRow(hi, delGutter, a.styles.DiffDel, a.styles.DiffDel, delRuns)
				case dr.Added:
					addGutter := fmt.Sprintf("%s %*d + ", blankNum, numW, dr.NewNum)
					addRuns := c.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
					appendCodeRow(hi, addGutter, a.styles.DiffAdd, a.styles.DiffAdd, addRuns)
				default:
					ctxGutter := fmt.Sprintf("%*d %*d   ", numW, dr.OldNum, numW, dr.NewNum)
					ctxRuns := c.buildDiffCodeRuns(dr.NewLine, synAt(v.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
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

func (c *diffController) syncDiffHunkScroll(v *diffPaneView, total, viewH int) {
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

func (c *diffController) drawHunkHeaderRow(ws *core.Workspace, f *review.File, v *diffPaneView, x, y, rowW, hunkIdx int, hdrBase string) {
	a := c.a
	marker := "  "
	hSt := a.styles.Surface.Foreground(a.palette.Info)
	if hunkIdx == v.hunkIdx {
		marker = a.caretRight() + " "
		hSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
	}
	a.fill(core.Rect{X: x, Y: y, W: rowW, H: 1}, hSt)
	lbl := marker + hdrBase
	rx := x + rowW
	// Draw clickable [Stage] [Reject] [Accept] pills on the right edge when space allows.
	if ws != nil && f != nil && rowW >= displayWidth(lbl)+24 {
		capturedHunk := hunkIdx
		drawBtn := func(text string, st tcell.Style, onClick func()) {
			bw := displayWidth(text)
			if rx-bw <= x+displayWidth(lbl)+2 {
				return
			}
			rx -= bw
			a.put(rx, y, bw, text, st)
			a.registerClick(core.Rect{X: rx, Y: y, W: bw, H: 1}, onClick)
			rx--
		}
		drawBtn("[S:Stage]", hSt.Foreground(a.palette.Info).Bold(true), func() {
			v.hunkIdx = capturedHunk
			c.stageHunkAsync(ws, v, f, capturedHunk)
		})
		drawBtn("[r:Reject]", hSt.Foreground(a.palette.Danger).Bold(true), func() {
			v.hunkIdx = capturedHunk
			c.runReviewMutationAsync(ws, v, f, capturedHunk, "r")
		})
		drawBtn("[a:Accept]", hSt.Foreground(a.palette.Success).Bold(true), func() {
			v.hunkIdx = capturedHunk
			c.runReviewMutationAsync(ws, v, f, capturedHunk, "a")
		})
	}
	a.put(x, y, max(0, rx-x), a.fit(lbl, max(0, rx-x)), hSt)
	capturedHunk := hunkIdx
	a.registerClick(core.Rect{X: x, Y: y, W: max(0, rx-x), H: 1}, func() {
		v.hunkIdx = capturedHunk
	})
}

func (c *diffController) drawDiffUnified(ws *core.Workspace, f *review.File, r core.Rect, v *diffPaneView) {
	a := c.a
	rows := v.unifiedRows
	total := len(rows)
	c.syncDiffHunkScroll(v, total, r.H)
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
			c.drawHunkHeaderRow(ws, f, v, r.X, y, rowW, ur.hunk, ur.hdrBase)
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

func (c *diffController) drawDiffSideBySide(ws *core.Workspace, f *review.File, r core.Rect, v *diffPaneView) {
	a := c.a
	rows := v.splitRows
	halfW := max(1, (r.W-2)/2)
	rightW := max(0, r.W-1-halfW-1)
	total := len(rows)
	c.syncDiffHunkScroll(v, total, r.H)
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
			c.drawHunkHeaderRow(ws, f, v, r.X, y, r.W-1, sr.hunk, sr.hdrBase)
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

func (c *diffController) refreshDiffAsync(ws *core.Workspace, v *diffPaneView) {
	a := c.a
	rev := workspaceReviewPort(ws)
	if ws == nil || rev == nil || v == nil || v.mutating {
		return
	}
	v.refreshSeq++
	seq := v.refreshSeq
	v.refreshing = true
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

func (c *diffController) toggleStageFileAsync(ws *core.Workspace, v *diffPaneView, f *review.File) {
	a := c.a
	rev := workspaceReviewPort(ws)
	if ws == nil || rev == nil || f == nil || v.mutating {
		return
	}
	if rev.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	gf, ok := rev.GitFileStatus(f.RelPath)
	if !ok {
		gf = gitservice.File{Path: f.RelPath, Index: " ", Worktree: "M"}
	}
	unstage := gf.Staged() && !gf.Changed()
	root := workspaceRootOf(a, ws)
	backend := a.gitStagingPort()
	if backend == nil {
		return
	}
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		var err error
		if unstage {
			err = backend.UnstageFile(ctx, root, gf)
		} else {
			err = backend.StageFile(ctx, root, gf)
		}
		if err == nil {
			_ = rev.RefreshFromGit(ctx)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				a.ToastError("Stage toggle failed: " + err.Error())
				return
			}
			if unstage {
				a.Toast("Unstaged " + f.RelPath)
			} else {
				a.Toast("Staged " + f.RelPath)
			}
		})
	})
}

func (c *diffController) stageOrUnstageAllAsync(ws *core.Workspace, v *diffPaneView, stage bool) {
	a := c.a
	rev := workspaceReviewPort(ws)
	if ws == nil || rev == nil || v.mutating {
		return
	}
	if rev.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	root := workspaceRootOf(a, ws)
	backend := a.gitStagingPort()
	if backend == nil {
		return
	}
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		var err error
		if stage {
			err = backend.StageAll(ctx, root)
		} else {
			err = backend.UnstageAll(ctx, root)
		}
		if err == nil {
			_ = rev.RefreshFromGit(ctx)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				a.ToastError("Git stage failed: " + err.Error())
				return
			}
			if stage {
				a.ToastSuccess("Staged all changes")
			} else {
				a.Toast("Unstaged all changes")
			}
		})
	})
}

func (c *diffController) stageHunkAsync(ws *core.Workspace, v *diffPaneView, f *review.File, hunkIdx int) {
	a := c.a
	rev := workspaceReviewPort(ws)
	if ws == nil || rev == nil || f == nil || v.mutating {
		return
	}
	if rev.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	gf, ok := rev.GitFileStatus(f.RelPath)
	if !ok || gf.Untracked() || !f.BaseExists || !f.CurrExists {
		// Untracked, newly created, or deleted files stage cleanly at file level.
		c.toggleStageFileAsync(ws, v, f)
		return
	}
	if hunkIdx < 0 || hunkIdx >= len(f.Hunks) {
		return
	}
	targetLine := f.Hunks[hunkIdx].CurrStartLine + 1
	root := workspaceRootOf(a, ws)
	relPath := f.RelPath
	backend := a.gitStagingPort()
	if backend == nil {
		return
	}
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
		defer cancel()
		var err error
		unstaged := false
		// Try matching an unstaged worktree hunk first; if none, try unstaging a staged hunk.
		hunks, hErr := backend.FileHunks(ctx, root, relPath, false)
		if hErr != nil {
			err = hErr
		} else if matched, found := matchGitHunkForLine(hunks, targetLine); found {
			err = backend.StageHunk(ctx, root, matched)
		} else {
			shunks, sErr := backend.FileHunks(ctx, root, relPath, true)
			if sErr != nil {
				err = sErr
			} else if matched, found := matchGitHunkForLine(shunks, targetLine); found {
				unstaged = true
				err = backend.UnstageHunk(ctx, root, matched)
			} else {
				err = fmt.Errorf("no matching git hunk at line %d (use s to stage whole file)", targetLine)
			}
		}
		if err == nil {
			_ = rev.RefreshFromGit(ctx)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				a.ToastError("Hunk stage failed: " + err.Error())
				return
			}
			if unstaged {
				a.Toast("Unstaged hunk")
			} else {
				a.Toast("Staged hunk")
			}
		})
	})
}
