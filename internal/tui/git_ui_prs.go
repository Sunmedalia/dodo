package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

func (c *gitController) switchPRStateFilter(ws *core.Workspace, v *diffPaneView, state gitservice.PRState) {
	state = gitservice.NormalizePRState(state)
	if v.prState == state {
		return
	}
	v.prState = state
	v.prListIdx = 0
	v.prListScroll = 0
	v.prShowDiff = false
	v.prAutoSelectFirst = true
	c.ensurePR(ws, v)
}

func (c *gitController) prStateGlyph(state string, isDraft bool) (string, tcell.Style) {
	a := c.a
	st := strings.ToUpper(state)
	switch {
	case isDraft && st == "OPEN":
		if a.ascii {
			return "D", a.styles.Muted
		}
		return "◌", a.styles.Muted
	case st == "MERGED":
		if a.ascii {
			return "M", a.styles.Info
		}
		return "⊕", a.styles.Info
	case st == "CLOSED":
		if a.ascii {
			return "X", a.styles.Danger
		}
		return "⊗", a.styles.Danger
	default:
		if a.ascii {
			return "O", a.styles.Success
		}
		return "●", a.styles.Success
	}
}

func (c *gitController) drawPRListPanel(ws *core.Workspace, r core.Rect, lc *prListCache, v *diffPaneView, focused bool) {
	a := c.a
	v.prListRect = r
	a.fill(r, a.styles.Surface)
	if r.W < 6 || r.H < 2 {
		return
	}
	branch := a.workspaceQueryPort().WorkspaceBranch(ws)
	curState := strings.ToUpper(string(gitservice.NormalizePRState(v.prState)))
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	title := fmt.Sprintf("%s PULL REQUESTS (%d)", curState, len(lc.items))
	if lc.fetched && len(lc.items) >= lc.limit {
		title = fmt.Sprintf("%s PULL REQUESTS (newest %d)", curState, len(lc.items))
	}
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(title, max(0, r.W-2)), hdrSt)

	muted := a.styles.Surface.Foreground(a.palette.Muted)
	if lc.err != nil && !lc.loading {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), a.fit(a.warnGlyph()+" "+lc.err.Error(), max(0, r.W-2)), a.styles.Warning)
		return
	}
	if !lc.fetched {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), spinnerGlyph(a.animFrame, a.ascii)+" Loading pull requests"+a.ellipsis(), muted)
		return
	}
	if len(lc.items) == 0 {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), fmt.Sprintf("No %s pull requests.", strings.ToLower(curState)), muted)
		return
	}

	_, activeDetail := c.prSelection(ws, v)
	activeNum := v.prNumber
	if activeDetail != nil && activeDetail.pr != nil {
		activeNum = activeDetail.pr.Number
	}

	// Use compact 1-row entries when stacked vertically, rich 2-row cards when tall.
	listH := max(1, r.H-1)
	perItem := 2
	if listH <= 8 {
		perItem = 1
	}
	visibleItems := max(1, listH/perItem)
	if v.prListIdx >= len(lc.items) {
		v.prListIdx = len(lc.items) - 1
	}
	if v.prListIdx < 0 {
		v.prListIdx = 0
	}
	if !v.prListManualScroll {
		if v.prListIdx < v.prListScroll {
			v.prListScroll = v.prListIdx
		}
		if v.prListIdx >= v.prListScroll+visibleItems {
			v.prListScroll = v.prListIdx - visibleItems + 1
		}
	}
	maxScr := max(0, len(lc.items)-visibleItems)
	if v.prListScroll > maxScr {
		v.prListScroll = maxScr
	}

	contentW := max(1, r.W-1)
	y := r.Y + 1
	for i := v.prListScroll; i < len(lc.items) && y < r.Y+r.H; i++ {
		s := lc.items[i]
		selected := (i == v.prListIdx && focused) || s.Number == activeNum
		rowSt := a.styles.Surface
		metaSt := muted
		if selected {
			rowSt = a.styles.Selection.Bold(true)
			metaSt = a.styles.Selection.Foreground(a.palette.Muted)
			h := min(perItem, r.Y+r.H-y)
			a.fill(core.Rect{X: r.X, Y: y, W: contentW, H: h}, rowSt)
		}
		glyph, gSt := c.prStateGlyph(s.State, s.IsDraft)
		if selected {
			gSt = rowSt.Foreground(gSt.GetForeground()).Bold(true)
		}
		px := r.X + 1
		px += a.put(px, y, 2, glyph+" ", gSt)
		headLine := fmt.Sprintf("#%d %s", s.Number, s.Title)
		a.put(px, y, max(0, r.X+contentW-px), a.fit(headLine, max(0, r.X+contentW-px)), rowSt)

		if perItem > 1 && y+1 < r.Y+r.H {
			meta := "  " + s.HeadRef
			if s.BaseRef != "" {
				meta += a.arrowRight() + s.BaseRef
			}
			meta += a.dotSep() + "@" + s.Author
			if s.ReviewDecision == "APPROVED" {
				if a.ascii {
					meta += a.dotSep() + "+ok"
				} else {
					meta += a.dotSep() + "✓"
				}
			} else if s.ReviewDecision == "CHANGES_REQUESTED" {
				if a.ascii {
					meta += a.dotSep() + "!chg"
				} else {
					meta += a.dotSep() + "✗"
				}
			}
			if s.HeadRef == branch && branch != "" {
				meta += a.dotSep() + "branch"
			}
			a.put(r.X+1, y+1, max(0, contentW-1), a.fit(meta, max(0, contentW-1)), metaSt)
		}

		capturedIdx := i
		capturedNum := s.Number
		a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: min(perItem, r.Y+r.H-y)}, func() {
			v.prListIdx = capturedIdx
			v.prFocusList = false
			c.selectPR(ws, v, capturedNum)
		})
		y += perItem
	}

	if y < r.Y+r.H {
		if lc.loading {
			a.put(r.X+1, y, contentW-1, spinnerGlyph(a.animFrame, a.ascii)+" loading"+a.ellipsis(), muted)
		} else if len(lc.items) >= lc.limit {
			moreLbl := fmt.Sprintf("  %s Load %d more (m)", a.ellipsis(), prPageSize)
			a.put(r.X+1, y, contentW-1, a.fit(moreLbl, contentW-1), a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: 1}, func() {
				c.fetchPRListState(workspaceRootOf(a, ws), gitservice.NormalizePRState(v.prState), lc.limit+prPageSize, v.prSearchQuery)
			})
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y+1, listH, len(lc.items), v.prListScroll, visibleItems)
}

func (c *gitController) drawPRDetailPanel(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool, narrow bool) {
	a := c.a
	v.prDetailRect = r
	a.fill(r, a.styles.Base)
	if r.W < 8 || r.H < 3 {
		return
	}
	branch := a.workspaceQueryPort().WorkspaceBranch(ws)
	key, d := c.prSelection(ws, v)

	// Sub-header action bar for PR detail
	hdrR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	x := r.X + 1
	if narrow {
		back := " " + a.arrowLeft() + " PRs "
		bw := a.drawPill(x, r.Y, back, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, func() { v.prFocusList = true })
		x += bw + 1
	}

	var activePR *gitservice.PullRequest
	if d != nil {
		activePR = d.pr
	}
	if activePR != nil {
		pill := func(lbl string, st tcell.Style, click func()) {
			pw := displayWidth(lbl)
			if x+pw > r.X+r.W-1 {
				return
			}
			a.drawPill(x, r.Y, lbl, st)
			a.registerClick(core.Rect{X: x, Y: r.Y, W: pw, H: 1}, click)
			x += pw + 1
		}
		ovSt := a.styles.Surface.Foreground(a.palette.Muted)
		dfSt := a.styles.Surface.Foreground(a.palette.Muted)
		if !v.prShowDiff {
			ovSt = a.styles.AccentPill
		} else {
			dfSt = a.styles.AccentPill
		}
		pill(" Overview ", ovSt, func() { v.prShowDiff = false })
		pill(fmt.Sprintf(" Files(%d) ", activePR.ChangedFiles), dfSt, func() {
			v.prShowDiff = true
			c.ensurePRDiff(workspaceRootOf(a, ws), activePR.Number)
		})
		pill(" Checkout ", a.styles.Surface.Foreground(a.palette.Info), func() {
			c.checkoutPRAsync(ws, activePR.Number)
		})
		if strings.EqualFold(activePR.State, "OPEN") {
			pill(" Merge ", a.styles.Surface.Foreground(a.palette.Success).Bold(true), func() {
				c.openMergePRModal(ws, activePR)
			})
			pill(" Review ", a.styles.Surface.Foreground(a.palette.Accent), func() {
				c.openReviewPRModal(ws, activePR)
			})
		}
		pill(" Comment ", a.styles.Surface.Foreground(a.palette.Muted), func() {
			c.openCommentPRModal(ws, activePR)
		})
		pill(" "+a.arrowRight()+"Agent ", a.styles.Surface.Foreground(a.palette.Info).Bold(true), func() {
			c.sendPRToAgent(activePR)
		})
	} else {
		lbl := "Current branch: " + fallback(branch, "(detached)")
		if v.prNumber > 0 {
			lbl = fmt.Sprintf("Pull Request #%d", v.prNumber)
		}
		a.put(x, r.Y, max(0, r.X+r.W-x-1), a.fit(lbl, max(0, r.X+r.W-x-1)), a.styles.Raised.Foreground(a.palette.Muted))
	}

	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-1)}
	if bodyR.H <= 0 {
		return
	}

	// PR Files / Diff sub-view
	if v.prShowDiff && activePR != nil {
		c.drawPRDiffSubView(ws, bodyR, activePR, v)
		return
	}

	w := max(4, bodyR.W-3)
	loading := d == nil || d.loading
	cacheKey := prRowsCacheKey{
		key:     key,
		branch:  branch,
		width:   w,
		focused: focused,
		palette: a.palette,
		ascii:   a.ascii,
	}
	if d != nil {
		cacheKey.detailSeq = d.seq
	}

	var rows []richDetailRow
	if !loading && v.prRowsCacheValid && v.prRowsCacheKey == cacheKey {
		rows = v.prCachedRows
	} else {
		rows = c.buildPRDetailRows(ws, v, d, branch, w, focused)
		if !loading {
			v.prRowsCacheKey = cacheKey
			v.prCachedRows = rows
			v.prRowsCacheValid = true
		} else {
			v.prRowsCacheValid = false
		}
	}

	total := len(rows)
	if v.prScroll > max(0, total-bodyR.H) {
		v.prScroll = max(0, total-bodyR.H)
	}
	if v.prScroll < 0 {
		v.prScroll = 0
	}
	for i := 0; i < min(bodyR.H, total-v.prScroll); i++ {
		row := rows[v.prScroll+i]
		y := bodyR.Y + i
		a.drawRenderedLine(bodyR.X+1, y, w, row.line)
		if row.click != nil {
			a.registerClick(core.Rect{X: bodyR.X, Y: y, W: max(0, bodyR.W-1), H: 1}, row.click)
		}
	}
	a.drawScrollbar(bodyR.X+bodyR.W-1, bodyR.Y, bodyR.H, total, v.prScroll, bodyR.H)
}

func (ctrl *gitController) buildPRDetailRows(ws *core.Workspace, v *diffPaneView, d *prDetail, branch string, w int, focused bool) []richDetailRow {
	a := ctrl.a
	var rows []richDetailRow
	addText := func(text string, style tcell.Style, click func()) {
		rows = append(rows, richDetailRow{line: renderedLine{text: text, style: style}, click: click})
	}
	addWrapped := func(text string, style tcell.Style) {
		for _, ln := range wrapText(text, w) {
			addText(ln, style, nil)
		}
	}
	addMarkdown := func(md string) {
		for _, rl := range a.renderMarkdown(md, max(4, w-2), mdRenderOpts{ShowCodeLineNums: false}) {
			rows = append(rows, richDetailRow{line: rl})
		}
	}

	base := a.styles.Base
	muted := base.Foreground(a.palette.Muted)
	header := base.Foreground(a.palette.Muted).Bold(true)
	if focused {
		header = base.Foreground(a.palette.Accent).Bold(true)
	}

	if v.prNumber != 0 {
		addText(a.arrowLeft()+" Back to current branch PR (c)", base.Foreground(a.palette.Accent), func() {
			ctrl.selectPR(ws, v, 0)
		})
	}

	switch {
	case d == nil || d.loading:
		what := "this branch's pull request"
		if v.prNumber > 0 {
			what = fmt.Sprintf("pull request #%d", v.prNumber)
		}
		addText(spinnerGlyph(a.animFrame, a.ascii)+" Loading "+what+" via gh"+a.ellipsis(), muted, nil)
		return rows
	case d.err != nil:
		addWrapped(a.warnGlyph()+" "+d.err.Error(), a.styles.Warning)
		addText("Requires the GitHub CLI: install gh and run `gh auth login`.", muted, nil)
		return rows
	case d.pr == nil:
		addText("No pull request for branch "+fallback(branch, "(detached)")+".", muted, nil)
		addText("Select a PR from the list, or press C to create one.", muted, nil)
		return rows
	}

	pr := d.pr
	addWrapped(fmt.Sprintf("#%d  %s", pr.Number, pr.Title), base.Foreground(a.palette.Accent).Bold(true))

	state := strings.ToUpper(pr.State)
	stateSt := a.styles.Success
	switch {
	case pr.IsDraft && state == "OPEN":
		state, stateSt = "DRAFT", muted
	case state == "MERGED":
		stateSt = base.Foreground(a.palette.Info)
	case state == "CLOSED":
		stateSt = a.styles.Danger
	}
	meta := state + "  @" + pr.Author
	if pr.MergedAt != "" {
		if t, err := time.Parse(time.RFC3339, pr.MergedAt); err == nil {
			meta += a.dotSep() + "merged " + t.Local().Format("2006-01-02 15:04")
		}
	} else if t, err := time.Parse(time.RFC3339, pr.UpdatedAt); err == nil {
		meta += a.dotSep() + "updated " + t.Local().Format("2006-01-02 15:04")
	}
	addText(meta, stateSt.Bold(true), nil)
	addText(pr.HeadRef+" "+a.arrowRight()+" "+pr.BaseRef, base, nil)
	addText(fmt.Sprintf("+%d -%d%s%d files%s%d comments", pr.Additions, pr.Deletions, a.dotSep(), pr.ChangedFiles, a.dotSep(), pr.Comments), base.Foreground(a.palette.Info), nil)
	if len(pr.Labels) > 0 {
		addWrapped("Labels: "+strings.Join(pr.Labels, ", "), muted)
	}
	if len(pr.Assignees) > 0 {
		addWrapped("Assignees: @"+strings.Join(pr.Assignees, ", @"), muted)
	}

	reviewTxt := humanEnum(pr.ReviewDecision, "no decision")
	reviewSt := muted
	switch pr.ReviewDecision {
	case "APPROVED":
		reviewSt = a.styles.Success
	case "CHANGES_REQUESTED":
		reviewSt = a.styles.Danger
	case "REVIEW_REQUIRED":
		reviewSt = a.styles.Warning
	}
	addText("Review: "+reviewTxt+"   Merge: "+humanEnum(pr.Mergeable, "unknown"), reviewSt, nil)

	// Checks
	if len(pr.Checks) > 0 {
		pass, fail, pend := 0, 0, 0
		for _, c := range pr.Checks {
			switch c.State() {
			case "pass":
				pass++
			case "fail":
				fail++
			case "pending":
				pend++
			}
		}
		addText("", base, nil)
		if a.ascii {
			addText(fmt.Sprintf("CHECKS  +%d  x%d  *%d", pass, fail, pend), header, nil)
		} else {
			addText(fmt.Sprintf("CHECKS  ✓%d  ✗%d  ●%d", pass, fail, pend), header, nil)
		}
		for _, c := range pr.Checks {
			glyph, st := "●", a.styles.Warning
			switch c.State() {
			case "pass":
				glyph, st = "✓", a.styles.Success
			case "fail":
				glyph, st = "✗", a.styles.Danger
			case "skip":
				glyph, st = "–", muted
			}
			if a.ascii {
				glyph = map[string]string{"✓": "+", "✗": "x", "●": "*", "–": "-"}[glyph]
			}
			addText("  "+glyph+" "+c.Name, st, nil)
		}
	}

	// Reviewers
	if len(pr.Reviews) > 0 {
		latest := map[string]string{}
		var order []string
		for _, rv := range pr.Reviews {
			if _, ok := latest[rv.Author]; !ok {
				order = append(order, rv.Author)
			}
			if rv.State != "COMMENTED" || latest[rv.Author] == "" {
				latest[rv.Author] = rv.State
			}
		}
		addText("", base, nil)
		addText(fmt.Sprintf("REVIEWERS (%d)", len(order)), header, nil)
		for _, who := range order {
			st := muted
			switch latest[who] {
			case "APPROVED":
				st = a.styles.Success
			case "CHANGES_REQUESTED":
				st = a.styles.Danger
			}
			addText("  @"+who+"  "+humanEnum(latest[who], ""), st, nil)
		}
	}

	// Description (Markdown)
	addText("", base, nil)
	addText("DESCRIPTION", header, nil)
	if strings.TrimSpace(pr.Body) == "" {
		addText("  (no description)", muted, nil)
	} else {
		addMarkdown(strings.TrimSpace(pr.Body))
	}

	// Comments thread (Markdown)
	if len(pr.CommentList) > 0 {
		addText("", base, nil)
		addText(fmt.Sprintf("COMMENTS (%d)", len(pr.CommentList)), header, nil)
		for _, cm := range pr.CommentList {
			ts := ""
			if t, err := time.Parse(time.RFC3339, cm.CreatedAt); err == nil {
				ts = a.dotSep() + t.Local().Format("2006-01-02 15:04")
			}
			addText("@"+fallback(cm.Author, "user")+ts, base.Foreground(a.palette.Info).Bold(true), nil)
			if strings.TrimSpace(cm.Body) != "" {
				addMarkdown(strings.TrimSpace(cm.Body))
			}
			addText("", base, nil)
		}
	}

	if pr.URL != "" {
		addText("", base, nil)
		addText(pr.URL, base.Foreground(a.palette.Info).Underline(true), nil)
	}
	return rows
}

func (c *gitController) drawPRDiffSubView(ws *core.Workspace, r core.Rect, pr *gitservice.PullRequest, v *diffPaneView) {
	a := c.a
	df := c.ensurePRDiff(workspaceRootOf(a, ws), pr.Number)
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if df.loading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+fmt.Sprintf(" Loading diff for PR #%d", pr.Number)+a.ellipsis(), muted)
		return
	}
	if df.err != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+df.err.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	if len(df.files) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No diff available for this pull request.", muted)
		return
	}
	if v.prDiffFileIdx >= len(df.files) {
		v.prDiffFileIdx = len(df.files) - 1
	}
	if v.prDiffFileIdx < 0 {
		v.prDiffFileIdx = 0
	}

	// Top strip lists PR changed files (compact 3-6 rows), bottom renders syntax-highlighted patch.
	if r.H < 2 {
		return
	}
	filesH := min(r.H, min(max(2, len(df.files)+1), max(3, r.H/3)))
	filesR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: filesH}
	a.fill(filesR, a.styles.Surface)
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(fmt.Sprintf("PR #%d CHANGED FILES (%d)  [n/N switch file]", pr.Number, len(df.files)), max(0, r.W-2)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))

	bodyFilesH := max(1, filesH-1)
	fileStart := max(0, min(v.prDiffFileIdx, len(df.files)-bodyFilesH))
	for row := 0; row < min(bodyFilesH, len(df.files)-fileStart); row++ {
		idx := fileStart + row
		pf := df.files[idx]
		fy := r.Y + 1 + row
		rowR := core.Rect{X: r.X, Y: fy, W: max(1, r.W-1), H: 1}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if idx == v.prDiffFileIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		stat := fmt.Sprintf("+%d/-%d", pf.Additions, pf.Deletions)
		line := fmt.Sprintf(" %s  %s", pf.Status, pf.DisplayPath())
		sw := displayWidth(stat)
		if r.W > sw+10 {
			a.put(r.X+1, fy, max(0, r.W-sw-3), a.fit(line, max(0, r.W-sw-3)), st)
			a.put(r.X+r.W-sw-2, fy, sw, stat, st.Foreground(a.palette.Info))
		} else {
			a.put(r.X+1, fy, max(0, r.W-2), a.fit(line, max(0, r.W-2)), st)
		}
		fi := idx
		a.registerClick(rowR, func() {
			v.prDiffFileIdx = fi
			v.prDiffScroll = 0
		})
	}

	diffY := r.Y + filesH
	diffR := core.Rect{X: r.X, Y: diffY, W: r.W, H: max(0, r.Y+r.H-diffY)}
	if diffR.H < 2 {
		return
	}
	g := a.glyphs()
	a.put(diffR.X, diffR.Y, diffR.W, strings.Repeat(g.h, diffR.W), a.styles.Border)
	contentR := core.Rect{X: diffR.X, Y: diffR.Y + 1, W: diffR.W, H: diffR.H - 1}
	c.drawParsedPatchFile(contentR, df, v.prDiffFileIdx, &v.prDiffScroll)
}

func (c *gitController) drawParsedPatchFile(r core.Rect, df *prDiffCache, fileIdx int, scroll *int) {
	a := c.a
	if r.H <= 0 || r.W < 6 || df == nil || fileIdx < 0 || fileIdx >= len(df.files) {
		return
	}
	pf := df.files[fileIdx]
	if pf.Binary {
		a.put(r.X+2, r.Y, max(0, r.W-4), "Binary file diff.", a.styles.Base.Foreground(a.palette.Muted))
		return
	}
	cacheKey := prPatchRowsKey{fileIdx: fileIdx, palette: a.palette, ascii: a.ascii}
	rows, ok := df.rowCache[cacheKey]
	if !ok {
		maxNum := 1
		totalLines := 0
		for _, h := range pf.Hunks {
			totalLines += len(h.Lines)
			for _, ln := range h.Lines {
				if ln.OldNum > maxNum {
					maxNum = ln.OldNum
				}
				if ln.NewNum > maxNum {
					maxNum = ln.NewNum
				}
			}
		}
		numW := max(4, len(strconv.Itoa(maxNum)))
		blank := strings.Repeat(" ", numW)
		path := pf.DisplayPath()

		// Batch-highlight all hunk lines of this file in a single lexer pass.
		var sb strings.Builder
		for _, h := range pf.Hunks {
			for _, ln := range h.Lines {
				sb.WriteString(ln.Text)
				sb.WriteByte('\n')
			}
		}
		synLines := syntax.HighlightLines(path, sb.String())

		rows = make([]unifiedRow, 0, totalLines+len(pf.Hunks))
		lineIdx := 0
		for hi, h := range pf.Hunks {
			rows = append(rows, unifiedRow{isHdr: true, hunk: hi, hdrBase: h.Header})
			for _, ln := range h.Lines {
				var syn []syntax.Span
				if lineIdx < len(synLines) {
					syn = synLines[lineIdx]
				}
				lineIdx++
				switch ln.Kind {
				case gitservice.PatchLineDel:
					rows = append(rows, unifiedRow{
						gutter:   fmt.Sprintf("%*d %s - ", numW, ln.OldNum, blank),
						gutterSt: a.styles.DiffDel,
						baseSt:   a.styles.DiffDel,
						codeRuns: a.diffCtrl.buildDiffCodeRuns(ln.Text, syn, nil, a.styles.DiffDel, tcell.ColorDefault),
					})
				case gitservice.PatchLineAdd:
					rows = append(rows, unifiedRow{
						gutter:   fmt.Sprintf("%s %*d + ", blank, numW, ln.NewNum),
						gutterSt: a.styles.DiffAdd,
						baseSt:   a.styles.DiffAdd,
						codeRuns: a.diffCtrl.buildDiffCodeRuns(ln.Text, syn, nil, a.styles.DiffAdd, tcell.ColorDefault),
					})
				default:
					rows = append(rows, unifiedRow{
						gutter:   fmt.Sprintf("%*d %*d   ", numW, ln.OldNum, numW, ln.NewNum),
						gutterSt: a.styles.Base.Foreground(a.palette.Disabled),
						baseSt:   a.styles.Base,
						codeRuns: a.diffCtrl.buildDiffCodeRuns(ln.Text, syn, nil, a.styles.Base, tcell.ColorDefault),
					})
				}
			}
		}
		if df.rowCache == nil {
			df.rowCache = map[prPatchRowsKey][]unifiedRow{}
		}
		if len(df.rowCache) >= 32 {
			df.rowCache = map[prPatchRowsKey][]unifiedRow{}
		}
		df.rowCache[cacheKey] = rows
	}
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
