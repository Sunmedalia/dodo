package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/syntax"
)

const historyPageSize = 50

type commitDiffRowsKey struct {
	split   bool
	palette Palette
	ascii   bool
}

type commitCompareCache struct {
	seq     uint64
	loading bool
	comp    gitservice.Comparison
	file    *review.File
	err     error

	synReady      bool
	oldSynLines   [][]syntax.Span
	newSynLines   [][]syntax.Span
	rowsCached    bool
	rowsKey       commitDiffRowsKey
	cachedSplit   []splitDiffRow
	cachedUnified []unifiedRow
}

type gitHistoryState struct {
	commitsSeq     uint64
	commitsLoading bool
	commitsFetched bool
	commitsLimit   int
	commits        []gitservice.Revision
	commitsErr     error

	branchesSeq     uint64
	branchesLoading bool
	branchesFetched bool
	branches        []gitservice.Branch
	mergeInProgress bool
	branchesErr     error

	stashesSeq     uint64
	stashesLoading bool
	stashesFetched bool
	stashes        []gitservice.StashEntry
	stashesErr     error

	comparisons map[string]*commitCompareCache
}

func (c *gitController) historyStateFor(root string) *gitHistoryState {
	if c.historyStates == nil {
		c.historyStates = map[string]*gitHistoryState{}
	}
	st := c.historyStates[root]
	if st == nil {
		st = &gitHistoryState{
			commitsLimit: historyPageSize,
			comparisons:  map[string]*commitCompareCache{},
		}
		c.historyStates[root] = st
	}
	return st
}

func (c *gitController) invalidateHistoryState(root string) {
	if st := c.historyStates[root]; st != nil {
		st.commitsSeq++
		st.commitsLoading = false
		st.commitsFetched = false
		st.branchesSeq++
		st.branchesLoading = false
		st.branchesFetched = false
		st.stashesSeq++
		st.stashesLoading = false
		st.stashesFetched = false
		clear(st.comparisons)
	}
}

func (ctrl *gitController) hasLoadingHistory() bool {
	for _, st := range ctrl.historyStates {
		if st == nil {
			continue
		}
		if st.commitsLoading || st.branchesLoading || st.stashesLoading {
			return true
		}
		for _, c := range st.comparisons {
			if c != nil && c.loading {
				return true
			}
		}
	}
	return false
}

func (c *gitController) ensureGitHistory(ws *core.Workspace, v *diffPaneView) {
	a := c.a
	if ws == nil {
		return
	}
	root := workspaceRootOf(a, ws)
	st := c.historyStateFor(root)
	switch v.histSub {
	case historySubCommits:
		if !st.commitsFetched && !st.commitsLoading {
			c.fetchGitCommits(root, st.commitsLimit)
		}
	case historySubBranches:
		if !st.branchesFetched && !st.branchesLoading {
			c.fetchGitBranchesForTab(root)
		}
	case historySubStashes:
		if !st.stashesFetched && !st.stashesLoading {
			c.fetchGitStashes(root)
		}
	}
}

func (c *gitController) fetchGitCommits(root string, limit int) {
	a := c.a
	st := c.historyStateFor(root)
	st.commitsSeq = c.nextPRSeq()
	st.commitsLoading = true
	st.commitsLimit = limit
	seq := st.commitsSeq
	backend := a.gitHistoryPort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
		defer cancel()
		revs, err := backend.Log(ctx, root, "", limit)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.historyStateFor(root)
			if cur.commitsSeq != seq {
				return
			}
			cur.commitsLoading = false
			cur.commitsFetched = true
			cur.commits = revs
			cur.commitsErr = err
		})
	})
}

func (c *gitController) fetchGitBranchesForTab(root string) {
	a := c.a
	st := c.historyStateFor(root)
	st.branchesSeq = c.nextPRSeq()
	st.branchesLoading = true
	seq := st.branchesSeq
	backend := a.gitBranchPort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		branches, err := backend.Branches(ctx, root)
		merging := backend.MergeInProgress(ctx, root)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.historyStateFor(root)
			if cur.branchesSeq != seq {
				return
			}
			cur.branchesLoading = false
			cur.branchesFetched = true
			cur.branches = branches
			cur.mergeInProgress = merging
			cur.branchesErr = err
		})
	})
}

func (c *gitController) fetchGitStashes(root string) {
	a := c.a
	st := c.historyStateFor(root)
	st.stashesSeq = c.nextPRSeq()
	st.stashesLoading = true
	seq := st.stashesSeq
	backend := a.gitHistoryPort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		entries, err := backend.ListStashes(ctx, root)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.historyStateFor(root)
			if cur.stashesSeq != seq {
				return
			}
			cur.stashesLoading = false
			cur.stashesFetched = true
			cur.stashes = entries
			cur.stashesErr = err
		})
	})
}

func (ctrl *gitController) ensureCommitComparison(root, hash string, cf gitservice.CommitFile) *commitCompareCache {
	a := ctrl.a
	st := ctrl.historyStateFor(root)
	key := hash + "\x00" + cf.Path
	if c, ok := st.comparisons[key]; ok {
		return c
	}
	if len(st.comparisons) > 48 {
		st.comparisons = map[string]*commitCompareCache{}
	}
	c := &commitCompareCache{seq: ctrl.nextPRSeq(), loading: true}
	st.comparisons[key] = c
	seq := c.seq
	backend := a.gitHistoryPort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
		defer cancel()
		comp, err := backend.CompareRevision(ctx, root, hash, cf)
		var rf *review.File
		if err == nil && !comp.Binary {
			rf = review.NewFile(cf.Path, cf.Path, comp.Old, cf.Status != "A", comp.New, cf.Status != "D", review.SourceWorkspaceGit, "git")
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := ctrl.historyStateFor(root).comparisons[key]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading = false
			cur.comp = comp
			cur.file = rf
			cur.err = err
		})
	})
	return c
}

// openHistoryView focuses the Git workbench pane and switches it to the History tab.
func (c *gitController) openHistoryView() {
	a := c.a
	p := a.focusKind(core.PaneDiff)
	ws := a.currentWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	v := a.diffView(a.paneDesc(p).ID)
	a.diffCtrl.setWorkbenchTab(ws, v, gitTabHistory)
}

func (c *gitController) drawGitHistoryTab(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a := c.a
	a.fill(r, a.styles.Base)
	if r.W < 10 || r.H < 4 {
		return
	}
	c.ensureGitHistory(ws, v)
	st := c.historyStateFor(workspaceRootOf(a, ws))

	// Sub-tab bar: Commits | Branches | Stashes + Filter + Actions
	barR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(barR, a.styles.Raised)
	x := r.X + 1
	subPill := func(label string, active bool, onClick func()) {
		ps := a.styles.Raised.Foreground(a.palette.Muted)
		if active {
			ps = a.styles.AccentPill
		}
		if x+displayWidth(label) > r.X+r.W-2 {
			return
		}
		w := a.drawPill(x, r.Y, label, ps)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, onClick)
		x += w + 1
	}
	subPill(" Commits ", v.histSub == historySubCommits, func() {
		v.histSub = historySubCommits
		v.histFocus = 0
		c.ensureGitHistory(ws, v)
	})
	subPill(" Branches ", v.histSub == historySubBranches, func() {
		v.histSub = historySubBranches
		v.histFocus = 0
		c.ensureGitHistory(ws, v)
	})
	subPill(" Stashes ", v.histSub == historySubStashes, func() {
		v.histSub = historySubStashes
		v.histFocus = 0
		c.ensureGitHistory(ws, v)
	})

	// Right-aligned quick action for the active sub-tab
	rx := r.X + r.W - 1
	switch v.histSub {
	case historySubBranches:
		lbl := " +New Branch "
		if pw := displayWidth(lbl); rx-pw > x+4 {
			rx -= pw
			a.drawPill(rx, r.Y, lbl, a.styles.Surface.Foreground(a.palette.Success))
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
				c.openCreateBranchModal(ws, "")
			})
			rx--
		}
		if st.mergeInProgress {
			abLbl := " Abort Merge "
			if pw := displayWidth(abLbl); rx-pw > x+4 {
				rx -= pw
				a.drawPill(rx, r.Y, abLbl, a.styles.WarningPill)
				a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
					c.confirmAbortMerge(ws)
				})
				rx--
			}
		}
	case historySubStashes:
		lbl := " +Stash Push "
		if pw := displayWidth(lbl); rx-pw > x+4 {
			rx -= pw
			a.drawPill(rx, r.Y, lbl, a.styles.Surface.Foreground(a.palette.Success))
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: pw, H: 1}, func() {
				c.openStashPushModal(ws)
			})
			rx--
		}
	}

	if v.histFilterOn && rx-x > 6 {
		pw := a.put(x, r.Y, rx-x, "/ ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.histFilterInput.Render(a, x+pw, r.Y, max(1, rx-x-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "filter…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
	} else if v.histFilterQuery != "" && rx-x > 6 {
		a.put(x, r.Y, rx-x, a.fit("Filter: "+v.histFilterQuery+" [Esc]", rx-x), a.styles.Raised.Foreground(a.palette.Accent))
	}

	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)

	var hint string
	switch v.histSub {
	case historySubCommits:
		c.drawHistoryCommits(ws, body, st, v, focused)
		hint = "j/k nav · Tab switch pane · v split · m load more · / filter · b branches · z stashes · g refresh"
	case historySubBranches:
		c.drawHistoryBranches(ws, body, st, v, focused)
		hint = "Enter switch · n new · r rename · d delete · m merge · / filter · h commits · z stashes · g refresh"
	case historySubStashes:
		c.drawHistoryStashes(ws, body, st, v, focused)
		hint = "n push · p pop · a apply · d drop · h commits · b branches · g refresh"
	}
	if v.histFilterOn {
		hint = "Filter: type query · Enter apply · Esc clear"
	}
	a.put(hintR.X+1, hintR.Y, max(0, hintR.W-2), a.fit(a.cleanASCII(hint), max(0, hintR.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
}

func filterCommits(revs []gitservice.Revision, query string) []gitservice.Revision {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return revs
	}
	var out []gitservice.Revision
	for _, rv := range revs {
		if strings.Contains(strings.ToLower(rv.Hash), q) ||
			strings.Contains(strings.ToLower(rv.Subject), q) ||
			strings.Contains(strings.ToLower(rv.Author), q) ||
			strings.Contains(strings.ToLower(rv.Refs), q) {
			out = append(out, rv)
		}
	}
	return out
}

func (c *gitController) drawHistoryCommits(ws *core.Workspace, r core.Rect, st *gitHistoryState, v *diffPaneView, focused bool) {
	a := c.a
	if r.W < 8 || r.H < 3 {
		return
	}
	muted := a.styles.Base.Foreground(a.palette.Muted)
	if !st.commitsFetched && st.commitsLoading {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading commit history"+a.ellipsis(), muted)
		return
	}
	if st.commitsErr != nil {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), a.fit(a.warnGlyph()+" "+st.commitsErr.Error(), max(0, r.W-4)), a.styles.Warning)
		return
	}
	commits := filterCommits(st.commits, v.histFilterQuery)
	if len(commits) == 0 {
		a.put(r.X+2, r.Y+1, max(0, r.W-4), "No commits found.", muted)
		return
	}
	if v.histCommitIdx >= len(commits) {
		v.histCommitIdx = len(commits) - 1
	}
	if v.histCommitIdx < 0 {
		v.histCommitIdx = 0
	}

	narrow := r.W < 64
	if narrow && v.histFocus > 0 {
		c.drawCommitDetail(ws, r, commits[v.histCommitIdx], v, focused, true)
		return
	}
	leftW := r.W
	if !narrow {
		leftW = min(44, max(28, r.W*2/5))
	}
	listR := core.Rect{X: r.X, Y: r.Y, W: leftW, H: r.H}
	v.histListRect = listR
	a.fill(listR, a.styles.Surface)

	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused && v.histFocus == 0 {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	a.put(listR.X+1, listR.Y, max(0, listR.W-2), a.fit(fmt.Sprintf("COMMITS (%d)", len(commits)), max(0, listR.W-2)), hdrSt)

	rowsH := max(0, listR.H-1)
	if !v.histCommitManualScr {
		if v.histCommitIdx < v.histCommitScr {
			v.histCommitScr = v.histCommitIdx
		}
		if rowsH > 0 && v.histCommitIdx >= v.histCommitScr+rowsH {
			v.histCommitScr = v.histCommitIdx - rowsH + 1
		}
	}
	maxScr := max(0, len(commits)-rowsH)
	if v.histCommitScr > maxScr {
		v.histCommitScr = maxScr
	}

	contentW := max(1, listR.W-1)
	for row := 0; row < min(rowsH, len(commits)-v.histCommitScr); row++ {
		idx := v.histCommitScr + row
		rv := commits[idx]
		y := listR.Y + 1 + row
		rowR := core.Rect{X: listR.X, Y: y, W: contentW, H: 1}
		rowSt := a.styles.Surface
		hashSt := a.styles.Surface.Foreground(a.palette.Warning)
		if idx == v.histCommitIdx {
			rowSt = a.styles.Selection.Bold(true)
			hashSt = a.styles.Selection.Foreground(a.palette.Accent).Bold(true)
			a.fill(rowR, rowSt)
		}
		shortHash := rv.Hash[:min(7, len(rv.Hash))]
		px := listR.X + 1
		px += a.put(px, y, 8, shortHash+" ", hashSt)
		if rv.Refs != "" && contentW > 24 {
			refTag := "(" + a.fit(rv.Refs, min(16, contentW/3)) + ") "
			px += a.put(px, y, max(0, listR.X+contentW-px), refTag, rowSt.Foreground(a.palette.Info))
		}
		rem := max(0, listR.X+contentW-px-1)
		if rem > 0 {
			a.put(px, y, rem, a.fit(rv.Subject, rem), rowSt)
		}
		ci := idx
		a.registerClick(rowR, func() {
			if v.histCommitIdx != ci {
				v.histCommitIdx = ci
				v.histFileIdx = 0
				v.histFileScr = 0
				v.histDiffScr = 0
			}
			v.histFocus = 1
		})
	}
	a.drawScrollbar(listR.X+listR.W-1, listR.Y+1, rowsH, len(commits), v.histCommitScr, rowsH)

	if !narrow {
		g := a.glyphs()
		for y := r.Y; y < r.Y+r.H; y++ {
			a.put(r.X+leftW, y, 1, g.v, a.styles.Border)
		}
		detailR := core.Rect{X: r.X + leftW + 1, Y: r.Y, W: r.W - leftW - 1, H: r.H}
		c.drawCommitDetail(ws, detailR, commits[v.histCommitIdx], v, focused, false)
	}
}
