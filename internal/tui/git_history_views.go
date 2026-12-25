package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

func (c *gitController) drawCommitDetail(ws *core.Workspace, r core.Rect, rv gitservice.Revision, v *diffPaneView, focused bool, narrow bool) {
	a := c.a
	if r.W < 8 || r.H < 4 {
		return
	}
	a.fill(r, a.styles.Base)
	y := r.Y
	x := r.X + 1
	w := max(1, r.W-2)

	// Commit header
	hdrR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	hx := r.X + 1
	if narrow {
		back := " " + a.arrowLeft() + " Commits "
		bw := a.drawPill(hx, y, back, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: hx, Y: y, W: bw, H: 1}, func() { v.histFocus = 0 })
		hx += bw + 1
	}
	shortHash := rv.Hash[:min(9, len(rv.Hash))]
	a.put(hx, y, max(0, r.X+r.W-hx-1), a.fit(shortHash+"  "+rv.Subject, max(0, r.X+r.W-hx-1)), a.styles.Raised.Bold(true))
	y++

	meta := fmt.Sprintf("%s · %s", rv.Author, fallback(rv.Date, rv.Age))
	if rv.Refs != "" {
		meta += " · " + rv.Refs
	}
	a.put(x, y, w, a.fit(a.cleanASCII(meta), w), a.styles.Base.Foreground(a.palette.Muted))
	y++

	// Changed files list (capped at ~30% of height and never exceeding remaining rows)
	availH := max(1, r.Y+r.H-y)
	filesH := min(availH, min(max(2, len(rv.Files)+1), max(3, (r.H-2)/3)))
	filesR := core.Rect{X: r.X, Y: y, W: r.W, H: filesH}
	v.histFilesRect = filesR
	a.fill(filesR, a.styles.Surface)
	fHdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused && v.histFocus == 1 {
		fHdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(x, y, w, a.fit(fmt.Sprintf("CHANGED FILES (%d)", len(rv.Files)), w), fHdrSt)

	if len(rv.Files) == 0 {
		a.put(x, y+1, w, "(no file changes)", a.styles.Surface.Foreground(a.palette.Muted))
		return
	}
	if v.histFileIdx >= len(rv.Files) {
		v.histFileIdx = len(rv.Files) - 1
	}
	if v.histFileIdx < 0 {
		v.histFileIdx = 0
	}
	listBodyH := max(1, filesH-1)
	if !v.histFileManualScr {
		if v.histFileIdx < v.histFileScr {
			v.histFileScr = v.histFileIdx
		}
		if v.histFileIdx >= v.histFileScr+listBodyH {
			v.histFileScr = v.histFileIdx - listBodyH + 1
		}
	}
	maxFileScr := max(0, len(rv.Files)-listBodyH)
	if v.histFileScr > maxFileScr {
		v.histFileScr = maxFileScr
	}
	for row := 0; row < min(listBodyH, len(rv.Files)-v.histFileScr); row++ {
		idx := v.histFileScr + row
		cf := rv.Files[idx]
		fy := y + 1 + row
		rowR := core.Rect{X: r.X, Y: fy, W: max(1, r.W-1), H: 1}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if idx == v.histFileIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		statSt := st.Foreground(a.palette.Warning)
		switch cf.Status {
		case "A":
			statSt = st.Foreground(a.palette.Success).Bold(true)
		case "D":
			statSt = st.Foreground(a.palette.Danger).Bold(true)
		case "R":
			statSt = st.Foreground(a.palette.Info).Bold(true)
		}
		px := r.X + 1
		px += a.put(px, fy, 3, cf.Status+"  ", statSt)
		lbl := cf.Path
		if cf.OldPath != "" {
			lbl = cf.OldPath + " " + a.arrowRight() + " " + cf.Path
		}
		a.put(px, fy, max(0, r.X+r.W-1-px), a.fit(lbl, max(0, r.X+r.W-1-px)), st)
		fi := idx
		a.registerClick(rowR, func() {
			if v.histFileIdx != fi {
				v.histFileIdx = fi
				v.histDiffScr = 0
			}
			v.histFocus = 2
		})
	}
	a.drawScrollbar(r.X+r.W-1, y+1, listBodyH, len(rv.Files), v.histFileScr, listBodyH)

	// Diff area below files
	diffY := y + filesH
	diffR := core.Rect{X: r.X, Y: diffY, W: r.W, H: max(0, r.Y+r.H-diffY)}
	v.histDiffRect = diffR
	if diffR.H < 2 {
		return
	}
	g := a.glyphs()
	a.put(diffR.X, diffR.Y, diffR.W, strings.Repeat(g.h, diffR.W), a.styles.Border)
	contentR := core.Rect{X: diffR.X, Y: diffR.Y + 1, W: diffR.W, H: diffR.H - 1}
	if contentR.H <= 0 {
		return
	}

	cf := rv.Files[v.histFileIdx]
	cc := c.ensureCommitComparison(workspaceRootOf(a, ws), rv.Hash, cf)
	if cc.loading {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading diff for "+cf.Path+a.ellipsis(), a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	if cc.err != nil {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), a.fit(a.warnGlyph()+" "+cc.err.Error(), max(0, contentR.W-4)), a.styles.Warning)
		return
	}
	if cc.comp.Binary {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), "Binary file diff cannot be rendered as text.", a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	if cc.file == nil || len(cc.file.Hunks) == 0 {
		a.put(contentR.X+2, contentR.Y, max(0, contentR.W-4), "(no textual diff in this file)", a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	c.drawReadOnlyReviewFileDiff(contentR, cc, &v.histDiffScr, v.sideBySide)
}

// drawReadOnlyReviewFileDiff renders a syntax-highlighted unified or split diff
// for a historical commit file without Accept/Reject controls, caching syntax
// spans and built rows per (split, palette, ascii) so redraws stay O(viewportH).
func (c *gitController) drawReadOnlyReviewFileDiff(r core.Rect, cc *commitCompareCache, scroll *int, wantSplit bool) {
	a := c.a
	f := cc.file
	split := wantSplit && r.W >= 44
	key := commitDiffRowsKey{split: split, palette: a.palette, ascii: a.ascii}

	if !cc.rowsCached || cc.rowsKey != key {
		if !cc.synReady {
			cc.oldSynLines = syntax.HighlightLines(f.RelPath, f.BaseText)
			cc.newSynLines = syntax.HighlightLines(f.RelPath, f.CurrText)
			cc.synReady = true
		}
		synAt := func(lines [][]syntax.Span, n int) []syntax.Span {
			if n <= 0 || n-1 >= len(lines) {
				return nil
			}
			return lines[n-1]
		}
		numW := max(4, len(fmt.Sprintf("%d", diffMaxLineNum(f))))
		blank := strings.Repeat(" ", numW)
		if split {
			rows := make([]splitDiffRow, 0, len(f.Hunks)*8)
			for hi, h := range f.Hunks {
				rows = append(rows, splitDiffRow{
					isHdr:   true,
					hunk:    hi,
					hdrBase: fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.BaseStartLine+1, h.BaseLineCount, h.CurrStartLine+1, h.CurrLineCount),
				})
				for _, dr := range h.Rows {
					sr := splitDiffRow{
						hunk:          hi,
						leftSt:        a.styles.Base,
						rightSt:       a.styles.Base,
						leftGutterSt:  a.styles.Base.Foreground(a.palette.Disabled),
						rightGutterSt: a.styles.Base.Foreground(a.palette.Disabled),
					}
					if dr.OldNum > 0 {
						sr.leftGutter = fmt.Sprintf("%*d ", numW, dr.OldNum)
						if dr.Removed {
							sr.leftSt = a.styles.DiffDel
							sr.leftGutterSt = a.styles.DiffDel
							sr.leftRuns = a.diffCtrl.buildDiffCodeRuns(dr.OldLine, synAt(cc.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG)
						} else {
							sr.leftRuns = a.diffCtrl.buildDiffCodeRuns(dr.OldLine, synAt(cc.oldSynLines, dr.OldNum), nil, a.styles.Base, tcell.ColorDefault)
						}
					}
					if dr.NewNum > 0 {
						sr.rightGutter = fmt.Sprintf("%*d ", numW, dr.NewNum)
						if dr.Added {
							sr.rightSt = a.styles.DiffAdd
							sr.rightGutterSt = a.styles.DiffAdd
							sr.rightRuns = a.diffCtrl.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG)
						} else {
							sr.rightRuns = a.diffCtrl.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault)
						}
					}
					rows = append(rows, sr)
				}
			}
			cc.cachedSplit = rows
			cc.cachedUnified = nil
		} else {
			rows := make([]unifiedRow, 0, len(f.Hunks)*8)
			for hi, h := range f.Hunks {
				rows = append(rows, unifiedRow{
					isHdr:   true,
					hunk:    hi,
					hdrBase: fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.BaseStartLine+1, h.BaseLineCount, h.CurrStartLine+1, h.CurrLineCount),
				})
				for _, dr := range h.Rows {
					if dr.Removed {
						rows = append(rows, unifiedRow{
							gutter:   fmt.Sprintf("%*d %s - ", numW, dr.OldNum, blank),
							gutterSt: a.styles.DiffDel,
							baseSt:   a.styles.DiffDel,
							codeRuns: a.diffCtrl.buildDiffCodeRuns(dr.OldLine, synAt(cc.oldSynLines, dr.OldNum), dr.OldSpans, a.styles.DiffDel, a.palette.DiffDelWordBG),
						})
					}
					if dr.Added {
						rows = append(rows, unifiedRow{
							gutter:   fmt.Sprintf("%s %*d + ", blank, numW, dr.NewNum),
							gutterSt: a.styles.DiffAdd,
							baseSt:   a.styles.DiffAdd,
							codeRuns: a.diffCtrl.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), dr.NewSpans, a.styles.DiffAdd, a.palette.DiffAddWordBG),
						})
					}
					if !dr.Removed && !dr.Added {
						rows = append(rows, unifiedRow{
							gutter:   fmt.Sprintf("%*d %*d   ", numW, dr.OldNum, numW, dr.NewNum),
							gutterSt: a.styles.Base.Foreground(a.palette.Disabled),
							baseSt:   a.styles.Base,
							codeRuns: a.diffCtrl.buildDiffCodeRuns(dr.NewLine, synAt(cc.newSynLines, dr.NewNum), nil, a.styles.Base, tcell.ColorDefault),
						})
					}
				}
			}
			cc.cachedUnified = rows
			cc.cachedSplit = nil
		}
		cc.rowsKey = key
		cc.rowsCached = true
	}

	if split {
		rows := cc.cachedSplit
		maxScr := max(0, len(rows)-r.H)
		if *scroll > maxScr {
			*scroll = maxScr
		}
		if *scroll < 0 {
			*scroll = 0
		}
		halfW := max(1, (r.W-2)/2)
		rightW := max(0, r.W-1-halfW-1)
		g := a.glyphs()
		for row := 0; row < min(r.H, len(rows)-*scroll); row++ {
			sr := rows[*scroll+row]
			y := r.Y + row
			if sr.isHdr {
				st := a.styles.Surface.Foreground(a.palette.Info)
				a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, st)
				a.put(r.X+1, y, max(0, r.W-2), a.fit(sr.hdrBase, max(0, r.W-2)), st)
				continue
			}
			a.fill(core.Rect{X: r.X, Y: y, W: halfW, H: 1}, sr.leftSt)
			if sr.leftGutter != "" {
				lgw := a.put(r.X, y, halfW, sr.leftGutter, sr.leftGutterSt)
				if cw := max(0, halfW-lgw); cw > 0 && len(sr.leftRuns) > 0 {
					a.drawStyledRunsSlice(r.X+lgw, y, cw, 0, sr.leftRuns, sr.leftSt.Foreground(a.palette.Muted))
				}
			}
			a.put(r.X+halfW, y, 1, g.v, a.styles.Border)
			a.fill(core.Rect{X: r.X + halfW + 1, Y: y, W: rightW, H: 1}, sr.rightSt)
			if sr.rightGutter != "" && rightW > 0 {
				rgw := a.put(r.X+halfW+1, y, rightW, sr.rightGutter, sr.rightGutterSt)
				if cw := max(0, rightW-rgw); cw > 0 && len(sr.rightRuns) > 0 {
					a.drawStyledRunsSlice(r.X+halfW+1+rgw, y, cw, 0, sr.rightRuns, sr.rightSt.Foreground(a.palette.Muted))
				}
			}
		}
		a.drawScrollbar(r.X+r.W-1, r.Y, r.H, len(rows), *scroll, r.H)
		return
	}

	rows := cc.cachedUnified
	maxScr := max(0, len(rows)-r.H)
	if *scroll > maxScr {
		*scroll = maxScr
	}
	if *scroll < 0 {
		*scroll = 0
	}
	rowW := max(0, r.W-1)
	for row := 0; row < min(r.H, len(rows)-*scroll); row++ {
		ur := rows[*scroll+row]
		y := r.Y + row
		if ur.isHdr {
			st := a.styles.Surface.Foreground(a.palette.Info)
			a.fill(core.Rect{X: r.X, Y: y, W: rowW, H: 1}, st)
			a.put(r.X+1, y, max(0, rowW-1), a.fit(ur.hdrBase, max(0, rowW-1)), st)
			continue
		}
		a.fill(core.Rect{X: r.X, Y: y, W: rowW, H: 1}, ur.baseSt)
		gw := a.put(r.X, y, rowW, ur.gutter, ur.gutterSt)
		if cw := max(0, rowW-gw); cw > 0 && len(ur.codeRuns) > 0 {
			a.drawStyledRunsSlice(r.X+gw, y, cw, 0, ur.codeRuns, ur.baseSt.Foreground(a.palette.Muted))
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, r.H, len(rows), *scroll, r.H)
}

func filterBranches(branches []gitservice.Branch, query string) []gitservice.Branch {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return branches
	}
	var out []gitservice.Branch
	for _, b := range branches {
		if strings.Contains(strings.ToLower(b.Name), q) || strings.Contains(strings.ToLower(b.Subject), q) {
			out = append(out, b)
		}
	}
	return out
}

func (c *gitController) drawHistoryBranches(ws *core.Workspace, r core.Rect, st *gitHistoryState, v *diffPaneView, focused bool) {
	a := c.a
	v.histListRect = r
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if !st.branchesFetched && st.branchesLoading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading branches"+a.ellipsis(), muted)
		return
	}
	if st.branchesErr != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+st.branchesErr.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	branches := filterBranches(st.branches, v.histFilterQuery)
	if len(branches) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No branches found.", muted)
		return
	}
	if v.histBranchIdx >= len(branches) {
		v.histBranchIdx = len(branches) - 1
	}
	if v.histBranchIdx < 0 {
		v.histBranchIdx = 0
	}
	rowsH := max(1, r.H)
	if !v.histBranchManualScr {
		if v.histBranchIdx < v.histBranchScr {
			v.histBranchScr = v.histBranchIdx
		}
		if v.histBranchIdx >= v.histBranchScr+rowsH {
			v.histBranchScr = v.histBranchIdx - rowsH + 1
		}
	}
	maxBranchScr := max(0, len(branches)-rowsH)
	if v.histBranchScr > maxBranchScr {
		v.histBranchScr = maxBranchScr
	}
	rowW := max(1, r.W-1)
	for row := 0; row < min(rowsH, len(branches)-v.histBranchScr); row++ {
		idx := v.histBranchScr + row
		b := branches[idx]
		y := r.Y + row
		rowR := core.Rect{X: r.X, Y: y, W: rowW, H: 1}
		rowSt := a.styles.Base
		if idx == v.histBranchIdx {
			rowSt = a.styles.Selection.Bold(true)
			a.fill(rowR, rowSt)
		}
		prefix := "  "
		if b.Current {
			prefix = "* "
			rowSt = rowSt.Foreground(a.palette.Success).Bold(true)
		} else if b.Remote {
			prefix = "R "
		}
		badge := ""
		switch {
		case b.Current:
			badge = "current"
		case b.Worktree != "":
			badge = "worktree"
		case b.Remote:
			badge = "remote"
		case b.Upstream != "":
			badge = b.Upstream
		}
		line := fmt.Sprintf("%s%-24s  %s  %s", prefix, b.Name, b.Hash, b.Subject)
		if badge != "" && rowW > 30 {
			badgeFit := a.fit(badge, max(4, rowW/3))
			bw := displayWidth(badgeFit) + 2
			if bw+10 < rowW {
				a.put(r.X+1, y, max(0, rowW-bw-2), a.fit(line, max(0, rowW-bw-2)), rowSt)
				a.put(r.X+rowW-bw, y, bw, "["+badgeFit+"]", rowSt.Foreground(a.palette.Info))
			} else {
				a.put(r.X+1, y, max(0, rowW-2), a.fit(line, max(0, rowW-2)), rowSt)
			}
		} else {
			a.put(r.X+1, y, max(0, rowW-2), a.fit(line, max(0, rowW-2)), rowSt)
		}
		bi := idx
		branchCopy := b
		a.registerClick(rowR, func() {
			if v.histBranchIdx == bi && !branchCopy.Remote && !branchCopy.Current {
				wsInfo := workspaceBranchSummary(a, ws)
				c.confirmSwitchBranch(wsInfo.WorkspaceID, wsInfo.Root, branchCopy)
			}
			v.histBranchIdx = bi
		})
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, rowsH, len(branches), v.histBranchScr, rowsH)
}

func (c *gitController) drawHistoryStashes(ws *core.Workspace, r core.Rect, st *gitHistoryState, v *diffPaneView, focused bool) {
	a := c.a
	v.histListRect = r
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if !st.stashesFetched && st.stashesLoading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading stashes"+a.ellipsis(), muted)
		return
	}
	if st.stashesErr != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+st.stashesErr.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	if len(st.stashes) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No stashes saved. Press n to stash tracked working-tree changes.", muted)
		return
	}
	if v.histStashIdx >= len(st.stashes) {
		v.histStashIdx = len(st.stashes) - 1
	}
	if v.histStashIdx < 0 {
		v.histStashIdx = 0
	}
	rowsH := max(1, r.H)
	if !v.histStashManualScr {
		if v.histStashIdx < v.histStashScr {
			v.histStashScr = v.histStashIdx
		}
		if v.histStashIdx >= v.histStashScr+rowsH {
			v.histStashScr = v.histStashIdx - rowsH + 1
		}
	}
	maxStashScr := max(0, len(st.stashes)-rowsH)
	if v.histStashScr > maxStashScr {
		v.histStashScr = maxStashScr
	}
	rowW := max(1, r.W-1)
	for row := 0; row < min(rowsH, len(st.stashes)-v.histStashScr); row++ {
		idx := v.histStashScr + row
		se := st.stashes[idx]
		y := r.Y + row
		rowR := core.Rect{X: r.X, Y: y, W: rowW, H: 1}
		rowSt := a.styles.Base
		if idx == v.histStashIdx {
			rowSt = a.styles.Selection.Bold(true)
			a.fill(rowR, rowSt)
		}
		line := fmt.Sprintf("  %-12s  %s", se.Ref, se.Message)
		a.put(r.X+1, y, max(0, rowW-2), a.fit(line, max(0, rowW-2)), rowSt)
		si := idx
		a.registerClick(rowR, func() { v.histStashIdx = si })
	}
	a.drawScrollbar(r.X+r.W-1, r.Y, rowsH, len(st.stashes), v.histStashScr, rowsH)
}
