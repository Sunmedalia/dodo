package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

const diffAsyncTimeout = 15 * time.Second

// gitWorkbenchTab selects the active top-level view inside the Git/Diff workbench pane.
type gitWorkbenchTab uint8

const (
	gitTabChanges gitWorkbenchTab = iota
	gitTabHistory
	gitTabPRs
	gitTabIssues
)

// gitHistorySubTab selects the active sub-view inside the History tab.
type gitHistorySubTab uint8

const (
	historySubCommits gitHistorySubTab = iota
	historySubBranches
	historySubStashes
)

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

	wrap    bool
	palette Palette
	ascii   bool
}

type diffPaneView struct {
	tab gitWorkbenchTab

	// Changes tab state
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
	manualSplit    bool
	focusFiles     bool // true = left file list focused, false = right diff content focused
	filterActive   bool
	filterInput    TextInput
	filterQuery    string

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

	// History tab state
	histSub             gitHistorySubTab
	histFocus           int // 0=left list (commits/branches/stashes), 1=commit files, 2=commit diff
	histCommitIdx       int
	histCommitScr       int
	histCommitManualScr bool
	histFileIdx         int
	histFileScr         int
	histFileManualScr   bool
	histDiffScr         int
	histBranchIdx       int
	histBranchScr       int
	histBranchManualScr bool
	histStashIdx        int
	histStashScr        int
	histStashManualScr  bool
	histFilterOn        bool
	histFilterInput     TextInput
	histFilterQuery     string
	histListRect        core.Rect
	histFilesRect       core.Rect
	histDiffRect        core.Rect

	// Pull Requests tab state
	prState            gitservice.PRState // open | merged | closed | all
	prSearchOn         bool
	prSearchInput      TextInput
	prSearchQuery      string
	prFocusList        bool // true = left PR list focused, false = right PR detail focused
	prListIdx          int
	prListScroll       int
	prListManualScroll bool
	prScroll           int
	prNumber           int // 0 = PR of the workspace's current branch
	prAutoSelectFirst  bool
	prShowDiff         bool
	prDiffFileIdx      int
	prDiffScroll       int
	prListRect         core.Rect
	prDetailRect       core.Rect
	prRowsCacheKey     prRowsCacheKey
	prRowsCacheValid   bool
	prCachedRows       []richDetailRow

	// Issues tab state
	issueState            gitservice.IssueState // open | closed | all
	issueSearchOn         bool
	issueSearchInput      TextInput
	issueSearchQuery      string
	issueFocusList        bool
	issueListIdx          int
	issueListScroll       int
	issueListManualScroll bool
	issueNumber           int
	issueScroll           int
	issueListRect         core.Rect
	issueDetailRect       core.Rect
	issueRowsCacheKey     issueRowsCacheKey
	issueRowsCacheValid   bool
	issueCachedRows       []richDetailRow
}

// richDetailRow represents one rendered line inside PR / Issue detail views,
// supporting both styled plain text and pre-rendered Markdown lines.
type richDetailRow struct {
	line  renderedLine
	click func()
}

func (c *diffController) drawDiffPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a := c.a
	rev := workspaceReviewPort(ws)
	if ws == nil || p == nil || rev == nil {
		return
	}
	paneID := a.paneDesc(p).ID
	v := a.diffView(paneID)
	files := rev.Files()
	sum := rev.Summary()

	diffMark := "Δ"
	if a.ascii {
		diffMark = "G"
	}
	title := diffMark + " Git"
	badge := "clean"
	badgeSt := a.styles.Muted
	switch v.tab {
	case gitTabChanges:
		if v.refreshing || rev.Reloading() {
			badge = spinnerGlyph(a.animFrame, a.ascii) + " refreshing"
			badgeSt = a.styles.Accent.Bold(true)
		} else if sum.PendingFiles > 0 {
			title = fmt.Sprintf("%s Git · Changes (%d)", diffMark, sum.PendingFiles)
			badge = fmt.Sprintf("+%d -%d", sum.Added, sum.Removed)
			badgeSt = a.styles.Success
		}
	case gitTabHistory:
		title = diffMark + " Git · History"
		switch v.histSub {
		case historySubCommits:
			badge = "commits"
		case historySubBranches:
			badge = "branches"
		case historySubStashes:
			badge = "stashes"
		}
		badgeSt = a.styles.Info
	case gitTabPRs:
		title = diffMark + " Git · PRs"
		st := gitservice.NormalizePRState(v.prState)
		badge = strings.ToUpper(string(st))
		badgeSt = a.styles.Info
	case gitTabIssues:
		title = diffMark + " Git · Issues"
		st := gitservice.NormalizeIssueState(v.issueState)
		badge = strings.ToUpper(string(st))
		badgeSt = a.styles.Info
	}

	inner := a.drawWorkbenchPaneFrame(r, title, badge, badgeSt, focused, true, paneID)
	if inner.W < 8 || inner.H < 4 {
		return
	}
	a.gitCtrl.drawDiffTabs(ws, core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}, v, len(files))
	inner = core.Rect{X: inner.X, Y: inner.Y + 1, W: inner.W, H: inner.H - 1}

	// Reset per-frame mouse hitboxes before dispatching to active tab.
	v.fileRect = core.Rect{}
	v.diffRect = core.Rect{}
	v.histListRect = core.Rect{}
	v.histFilesRect = core.Rect{}
	v.histDiffRect = core.Rect{}
	v.prListRect = core.Rect{}
	v.prDetailRect = core.Rect{}
	v.issueListRect = core.Rect{}
	v.issueDetailRect = core.Rect{}

	switch v.tab {
	case gitTabHistory:
		a.gitCtrl.drawGitHistoryTab(ws, inner, v, focused)
		return
	case gitTabPRs:
		a.gitCtrl.drawPRView(ws, inner, v, focused)
		return
	case gitTabIssues:
		a.gitCtrl.drawIssuesView(ws, inner, v, focused)
		return
	}

	// Tab 1: Changes (Diff Review + Local Git Staging & Sync)
	c.drawChangesTab(ws, inner, files, v, focused)
}

func (c *diffController) drawChangesTab(ws *core.Workspace, r core.Rect, allFiles []*review.File, v *diffPaneView, focused bool) {
	a := c.a
	if r.W < 8 || r.H < 4 {
		return
	}
	// Action toolbar row: Filter + Staging/Commit/Sync pills.
	c.drawChangesToolbar(ws, core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, allFiles, v, focused)
	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}

	defer func() {
		hint := "j/k scroll · n/N hunk · v split · w wrap · a/r accept/reject · u undo · s/S stage · c commit · f/P sync · o open · / filter"
		if v.filterActive {
			hint = "Filter files: type query · Enter apply · Esc clear"
		}
		a.fill(hintR, a.styles.Raised)
		a.put(hintR.X+1, hintR.Y, max(0, hintR.W-2), a.fit(a.cleanASCII(hint), max(0, hintR.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
	}()

	if body.H < 2 {
		return
	}
	rev := workspaceReviewPort(ws)
	if rev != nil && rev.Reloading() {
		a.fill(body, a.styles.Base)
		a.put(body.X+2, body.Y+1, max(0, body.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Branch switch in progress: reloading the review baseline"+a.ellipsis(), a.styles.Muted)
		a.put(body.X+2, body.Y+2, max(0, body.W-4), "Accept / Reject are disabled until it finishes.", a.styles.Muted)
		return
	}
	if rev != nil {
		if issues := rev.Issues(); len(issues) > 0 {
			body = a.gitCtrl.drawReviewIssues(body, issues)
		}
	}

	files := filterReviewFiles(allFiles, v.filterQuery)
	if len(files) == 0 {
		a.fill(body, a.styles.Base)
		if len(allFiles) > 0 && v.filterQuery != "" {
			a.put(body.X+2, body.Y+1, max(0, body.W-4), fmt.Sprintf("No changed files match %q.", v.filterQuery), a.styles.Muted)
			a.put(body.X+2, body.Y+2, max(0, body.W-4), "Press Esc or / to clear the filter.", a.styles.Muted)
			return
		}
		a.put(body.X+2, body.Y+1, max(0, body.W-4), "Working tree clean — no pending changes to review.", a.styles.Muted)
		a.put(body.X+2, body.Y+2, max(0, body.W-4), "Press g to refresh from git, 2 for History, 3 (or p) for PRs, 4 (or i) for Issues.", a.styles.Muted)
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

	narrow := body.W < 48
	if narrow {
		if v.focusFiles {
			c.drawDiffFileList(ws, body, files, v, focused)
			return
		}
		c.drawDiffContent(ws, body, curFile, len(files), v, focused, true)
		return
	}

	listW := min(30, max(20, body.W/3))
	listR := core.Rect{X: body.X, Y: body.Y, W: listW, H: body.H}
	c.drawDiffFileList(ws, listR, files, v, focused && v.focusFiles)
	g := a.glyphs()
	for y := body.Y; y < body.Y+body.H; y++ {
		a.put(body.X+listW, y, 1, g.v, a.styles.Border)
	}
	diffR := core.Rect{X: body.X + listW + 1, Y: body.Y, W: body.W - listW - 1, H: body.H}
	c.drawDiffContent(ws, diffR, curFile, len(files), v, focused && !v.focusFiles, false)
}

func (c *diffController) drawChangesToolbar(ws *core.Workspace, r core.Rect, allFiles []*review.File, v *diffPaneView, focused bool) {
	a := c.a
	a.fill(r, a.styles.Raised)
	if r.W < 8 {
		return
	}
	var st gitservice.Status
	if rev := workspaceReviewPort(ws); rev != nil {
		st = rev.GitStatus()
	}
	stagedCount, unstagedCount := 0, 0
	for _, gf := range st.Files {
		if gf.Staged() {
			stagedCount++
		}
		if gf.Changed() {
			unstagedCount++
		}
	}

	x := r.X + 1
	rightEdge := r.X + r.W - 1

	// Right-aligned action pills so they stay accessible even when filter is active.
	type actionPill struct {
		label string
		style tcell.Style
		click func()
	}
	pushLbl := " Push "
	if st.Ahead > 0 {
		if a.ascii {
			pushLbl = fmt.Sprintf(" Push +%d ", st.Ahead)
		} else {
			pushLbl = fmt.Sprintf(" Push ↑%d ", st.Ahead)
		}
	}
	pullLbl := " Pull "
	if st.Behind > 0 {
		if a.ascii {
			pullLbl = fmt.Sprintf(" Pull -%d ", st.Behind)
		} else {
			pullLbl = fmt.Sprintf(" Pull ↓%d ", st.Behind)
		}
	}
	commitSt := a.styles.Surface.Foreground(a.palette.Muted)
	commitLbl := " Commit "
	if stagedCount > 0 {
		commitSt = a.styles.AccentPill
		commitLbl = fmt.Sprintf(" Commit(%d) ", stagedCount)
	}
	pills := []actionPill{
		{label: pushLbl, style: a.styles.Surface.Foreground(a.palette.Info), click: func() { a.gitCtrl.runGitSyncOp(ws, "push") }},
		{label: pullLbl, style: a.styles.Surface.Foreground(a.palette.Info), click: func() { a.gitCtrl.runGitSyncOp(ws, "pull") }},
		{label: " Fetch ", style: a.styles.Surface.Foreground(a.palette.Muted), click: func() { a.gitCtrl.runGitSyncOp(ws, "fetch") }},
		{label: " Stash ", style: a.styles.Surface.Foreground(a.palette.Muted), click: func() { a.gitCtrl.openStashPushModal(ws) }},
		{label: commitLbl, style: commitSt, click: func() { a.gitCtrl.openCommitModal(ws) }},
	}
	if unstagedCount > 0 {
		pills = append(pills, actionPill{
			label: " +StageAll ",
			style: a.styles.Surface.Foreground(a.palette.Success),
			click: func() { c.stageOrUnstageAllAsync(ws, v, true) },
		})
	} else if stagedCount > 0 {
		pills = append(pills, actionPill{
			label: " -UnstageAll ",
			style: a.styles.Surface.Foreground(a.palette.Warning),
			click: func() { c.stageOrUnstageAllAsync(ws, v, false) },
		})
	}

	rx := rightEdge
	minLeft := 14
	for _, p := range pills {
		pw := displayWidth(p.label)
		if rx-pw < x+minLeft {
			break
		}
		rx -= pw
		a.drawPill(rx, r.Y, p.label, p.style)
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, p.click)
		rx--
	}

	leftAvail := max(0, rx-x)
	if leftAvail <= 2 {
		return
	}
	if v.filterActive {
		pfx := "/ "
		pw := a.put(x, r.Y, leftAvail, pfx, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.filterInput.Render(a, x+pw, r.Y, max(1, leftAvail-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "filter changed files…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
		return
	}
	if v.filterQuery != "" {
		lbl := fmt.Sprintf("Filter: %s (%d/%d) [Esc]", v.filterQuery, len(filterReviewFiles(allFiles, v.filterQuery)), len(allFiles))
		a.put(x, r.Y, leftAvail, a.fit(lbl, leftAvail), a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: leftAvail, H: 1}, func() {
			v.filterActive = true
			v.filterInput.SetValue(v.filterQuery)
		})
		return
	}
	summary := fmt.Sprintf("Staged %d · Unstaged %d", stagedCount, unstagedCount)
	if st.Upstream != "" && (st.Ahead > 0 || st.Behind > 0) {
		if a.ascii {
			summary += fmt.Sprintf(" · +%d/-%d", st.Ahead, st.Behind)
		} else {
			summary += fmt.Sprintf(" · ↑%d ↓%d", st.Ahead, st.Behind)
		}
	}
	a.put(x, r.Y, leftAvail, a.fit(a.cleanASCII(summary), leftAvail), a.styles.Raised.Foreground(a.palette.Muted))
}

func filterReviewFiles(files []*review.File, query string) []*review.File {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return files
	}
	out := make([]*review.File, 0, len(files))
	for _, f := range files {
		if strings.Contains(strings.ToLower(f.RelPath), q) {
			out = append(out, f)
		}
	}
	return out
}

func gitStatusBadge(gf gitservice.File, ok bool) (string, string) {
	if !ok {
		return "  ", ""
	}
	if gf.Conflicted() {
		return "U!", "danger"
	}
	if gf.Untracked() {
		return "? ", "muted"
	}
	idx := gf.Index
	wt := gf.Worktree
	if idx == "" || idx == " " {
		idx = " "
	}
	if wt == "" || wt == " " {
		wt = " "
	}
	code := idx + wt
	switch {
	case gf.Staged() && !gf.Changed():
		return code, "staged"
	case gf.Staged() && gf.Changed():
		return code, "both"
	case wt == "D":
		return code, "danger"
	default:
		return code, "unstaged"
	}
}

func (c *diffController) drawDiffFileList(ws *core.Workspace, r core.Rect, files []*review.File, v *diffPaneView, focused bool) {
	a := c.a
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

	rev := workspaceReviewPort(ws)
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

		var gf gitservice.File
		var hasGF bool
		if rev != nil {
			gf, hasGF = rev.GitFileStatus(f.RelPath)
		}
		code, kind := gitStatusBadge(gf, hasGF)
		badgeSt := st
		switch kind {
		case "staged":
			badgeSt = st.Foreground(a.palette.Success).Bold(true)
		case "both":
			badgeSt = st.Foreground(a.palette.Info).Bold(true)
		case "unstaged":
			badgeSt = st.Foreground(a.palette.Warning)
		case "danger":
			badgeSt = st.Foreground(a.palette.Danger).Bold(true)
		}

		px := r.X + 1
		if hasGF && contentW >= 10 {
			px += a.put(px, y, 3, code+" ", badgeSt)
		}
		stat := fmt.Sprintf("+%d/-%d", f.Added, f.Removed)
		sw := displayWidth(stat)
		remW := r.X + contentW - px
		if remW >= sw+6 {
			avail := max(2, remW-sw-2)
			a.put(px, y, avail, a.filesCtrl.fitFilePath(f.RelPath, avail), st)
			a.put(r.X+contentW-sw-1, y, sw, stat, st.Foreground(a.palette.Info))
		} else if remW > 1 {
			a.put(px, y, remW-1, a.filesCtrl.fitFilePath(f.RelPath, remW-1), st)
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

func (c *diffController) drawDiffContent(ws *core.Workspace, r core.Rect, f *review.File, fileCount int, v *diffPaneView, focused bool, narrow bool) {
	a := c.a
	v.diffRect = r
	if r.W < 6 || r.H < 3 {
		return
	}
	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	effectiveSplit := v.splitAt(bodyR.W)

	// Header line with clickable [← Files] pill, file path, stage toggle, and effective view mode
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

	// Right-side file quick action pills: [Stage/Unstage] [Split/Unified] [Open]
	rx := r.X + r.W
	if rev := workspaceReviewPort(ws); rev != nil {
		if gf, ok := rev.GitFileStatus(f.RelPath); ok {
			stLbl := " Stage "
			stStyle := a.styles.Surface.Foreground(a.palette.Success)
			if gf.Staged() && !gf.Changed() {
				stLbl = " Unstage "
				stStyle = a.styles.Surface.Foreground(a.palette.Warning)
			}
			pw := displayWidth(stLbl)
			if rx-pw > x+10 {
				rx -= pw
				a.drawPill(rx, r.Y, stLbl, stStyle)
				fileCopy := f
				a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
					c.toggleStageFileAsync(ws, v, fileCopy)
				})
				rx--
			}
		}
	}
	modeLbl := "Unified"
	if effectiveSplit {
		modeLbl = "Split"
	}
	modePill := " " + modeLbl + " "
	if mw := displayWidth(modePill); rx-mw > x+8 {
		rx -= mw
		a.drawPill(rx, r.Y, modePill, a.styles.Surface.Foreground(a.palette.Info))
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: mw, H: 1}, func() {
			v.sideBySide = !v.splitAt(v.diffRect.W)
			v.manualSplit = true
			v.rowsValid = false
		})
		rx--
	}

	extraMode := ""
	if v.wrap {
		extraMode = a.dotSep() + "Wrap"
	} else if v.horizScroll > 0 {
		extraMode = fmt.Sprintf("%s+%d", a.dotSep(), v.horizScroll)
	}
	hdr := fmt.Sprintf("%s (%d hunks%s%s)", f.RelPath, len(f.Hunks), extraMode, "")
	if avail := rx - x; avail > 2 {
		if displayWidth(hdr) > avail {
			hdr = a.filesCtrl.fitFilePath(f.RelPath, avail)
		}
		a.put(x, r.Y, avail, hdr, a.styles.Raised.Bold(true))
	}

	if bodyR.H <= 0 {
		return
	}
	c.ensureDiffRowsCache(bodyR.W, f, v, effectiveSplit)

	if effectiveSplit {
		c.drawDiffSideBySide(ws, f, bodyR, v)
		return
	}
	c.drawDiffUnified(ws, f, bodyR, v)
}
