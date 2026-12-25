package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
)

const ghTimeout = 20 * time.Second

// openBranchModal lists the local branches of the active task's repository.
// Selecting another branch asks before switching the task's checkout to it.
func (c *gitController) openBranchModal() {
	c.openBranchPicker(nil)
}

func (c *gitController) openBranchDropdown(anchor core.Rect) {
	c.openBranchPicker(&anchor)
}

func (ctrl *gitController) openBranchPicker(anchor *core.Rect) {
	a := ctrl.a
	wsInfo := workspaceBranchSummary(a, a.currentWorkspace())
	if wsInfo.WorkspaceID == 0 && wsInfo.Root == "" {
		return
	}
	root, wsID := wsInfo.Root, wsInfo.WorkspaceID
	backend := a.gitBranchPort()
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	ctrl.branchPickerSeq++
	seq := ctrl.branchPickerSeq
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		branches, err := backend.Branches(ctx, root)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if ctrl.branchPickerSeq != seq || a.modal != nil || a.formModal != nil {
				return
			}
			if curID, _ := wsListPort(a).ActiveWorkspaceTabID(); curID != wsID {
				return
			}
			if err != nil {
				a.Toast("Branches: " + err.Error())
				return
			}
			ctrl.showBranchPicker(wsID, root, branches, anchorCopy)
		})
	})
}

func (c *gitController) showBranchPicker(wsID int, root string, branches []gitservice.Branch, anchor *core.Rect) {
	a := c.a
	var items []ModalItem
	current := ""
	for _, b := range branches {
		if b.Remote {
			continue
		}
		b := b
		if b.Current {
			current = b.Name
		}
		detail := b.Hash
		if b.Subject != "" {
			detail += "  " + b.Subject
		}
		badge := ""
		switch {
		case b.Current:
			badge = "current"
		case b.Worktree != "":
			badge = "worktree"
		case b.Upstream != "":
			badge = b.Upstream
		}
		items = append(items, ModalItem{Label: b.Name, Detail: detail, Badge: badge, Action: func() {
			c.confirmSwitchBranch(wsID, root, b)
		}})
	}
	if len(items) == 0 {
		a.Toast("No local branches")
		return
	}
	if current != "" && c.checkoutBranch(root, "") != current {
		a.branchSyncPort().SetWorkspaceBranch(wsID, current)
	}
	// Keep the checked-out branch on top so the list opens on it.
	for i, it := range items {
		if it.Badge == "current" && i > 0 {
			copy(items[1:i+1], items[0:i])
			items[0] = it
			break
		}
	}
	// Append quick Git branch management actions at the bottom so existing index
	// assumptions for local branches stay intact while exposing creation & workbench.
	branchCount := len(items)
	vs := a.currentView()
	ws := vs.WS
	if ws != nil && vs.WSID == wsID {
		items = append(items,
			ModalItem{
				Label:  "+ New Branch…",
				Detail: "Create a new branch from HEAD in " + root,
				Badge:  "create",
				Action: func() { c.openCreateBranchModal(ws, "") },
			},
			ModalItem{
				Label:  "Manage Branches & History…",
				Detail: "Open the Git Workbench History/Branches tab",
				Badge:  "workbench",
				Action: func() {
					c.openHistoryView()
					if vs := a.currentView(); vs.ActivePaneID > 0 {
						if sum, ok := paneQueryPort(a).PaneSummary(vs.ActivePaneID); ok && sum.Kind == core.PaneDiff {
							v := a.diffView(vs.ActivePaneID)
							v.histSub = historySubBranches
							c.ensureGitHistory(ws, v)
						}
					}
				},
			},
		)
	}
	title := fmt.Sprintf("Local Branches (%d)", branchCount)
	a.modalCtrl.openModal(&Modal{
		Title:       title,
		Placeholder: "Filter branches…",
		Hint:        "On " + fallback(current, "detached HEAD") + " · Enter switches · Esc closes",
		Filterable:  true,
		Items:       items,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

// branchSwitchMessage describes the outcome of a branch switch. A switch can
// fail in git, leave the resulting branch unconfirmed, and fail to rebuild the
// Diff review independently, so each combination is reported as it is.
func branchSwitchMessage(target, branch string, issues int, err error) string {
	const retry = " (g in Diff retries)"
	incomplete := errors.Is(err, core.ErrSwitchIncomplete)
	unconfirmed := errors.Is(err, core.ErrCheckoutUnconfirmed)
	rebuildFailed := errors.Is(err, core.ErrReviewRebuild)
	switch {
	case incomplete && unconfirmed && rebuildFailed:
		return "Switch to " + target + " reported an error and the current branch could not be confirmed; old Diff baselines were cleared, rebuild failed" + retry + ": " + err.Error()
	case incomplete && unconfirmed:
		return "Switch to " + target + " reported an error and the current branch could not be confirmed; Diff baselines were rebuilt from the current HEAD: " + err.Error()
	case incomplete && rebuildFailed:
		return "Checkout changed to " + branch + ", but git reported an error (hook?) and the Diff review rebuild failed" + retry + ": " + err.Error()
	case incomplete:
		return "Checkout changed to " + branch + ", but git reported an error (hook?); Diff baselines were rebuilt: " + err.Error()
	case rebuildFailed:
		return "Switched to " + branch + ", but the Diff review rebuild failed" + retry + ": " + err.Error()
	case err != nil:
		return "Switch failed: " + err.Error()
	}
	msg := "Switched to " + branch
	if issues > 0 {
		msg += fmt.Sprintf(" · %d changed file(s) not reviewable, see Diff", issues)
	}
	return msg
}

// checkoutBranch returns the branch recorded for a task on root, or def.
func (c *gitController) checkoutBranch(root, def string) string {
	a := c.a
	q := wsListPort(a)
	if q == nil {
		return def
	}
	for _, st := range q.WorkspaceStatuses() {
		if sum := q.BranchSummary(st.WorkspaceID); sum.Root == root {
			return fallback(sum.Branch, def)
		}
	}
	return def
}

// reviewIssueCount counts files left out of the Diff review of the active task on root.
func (c *gitController) reviewIssueCount(root string) int {
	a := c.a
	if ws := a.currentWorkspace(); ws != nil && workspaceRootOf(a, ws) == root {
		if rev := workspaceReviewPort(ws); rev != nil {
			return len(rev.Issues())
		}
	}
	return 0
}

func (c *gitController) hasLoadingPR() bool {
	for _, st := range c.prStates {
		if st == nil {
			continue
		}
		for _, lc := range st.lists {
			if lc != nil && lc.loading {
				return true
			}
		}
		for _, d := range st.details {
			if d != nil && d.loading {
				return true
			}
		}
		for _, df := range st.diffs {
			if df != nil && df.loading {
				return true
			}
		}
	}
	return c.hasLoadingIssues() || c.hasLoadingHistory()
}

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func (c *gitController) confirmSwitchBranch(wsID int, root string, b gitservice.Branch) {
	a := c.a
	if b.Current {
		a.Toast("Already on " + b.Name)
		return
	}
	if b.Worktree != "" {
		a.Toast(b.Name + " is checked out in " + b.Worktree)
		return
	}
	name := b.Name
	a.modalCtrl.openConfirmModal("Switch Branch", "git switch "+name+" in "+root, "Switch to "+name, func() {
		// Freeze every task's review on this checkout before HEAD moves.
		finish, err := a.branchSyncPort().BeginBranchSwitch(root)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
			defer cancel()
			err := finish(ctx, name)
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				c.invalidatePRDetails(root)
				c.invalidateHistoryState(root)
				a.Toast(branchSwitchMessage(name, c.checkoutBranch(root, name), c.reviewIssueCount(root), err))
			})
		})
	})
}

const prPageSize = 30

// prDetail is one cached `gh pr view` result.
type prDetail struct {
	seq     uint64
	loading bool
	pr      *gitservice.PullRequest // nil with err == nil: the branch has no PR
	err     error
}

type prPatchRowsKey struct {
	fileIdx int
	palette Palette
	ascii   bool
}

// prDiffCache holds a parsed `gh pr diff` for one PR number along with cached
// syntax-highlighted rows per file so scrolling stays O(viewportH).
type prDiffCache struct {
	seq      uint64
	loading  bool
	raw      string
	files    []gitservice.ParsedPatchFile
	err      error
	rowCache map[prPatchRowsKey][]unifiedRow
}

// prListCache caches one `gh pr list --state <state>` bucket.
type prListCache struct {
	seq     uint64
	loading bool
	fetched bool
	limit   int
	search  string
	items   []gitservice.PRSummary
	err     error
}

type prRowsCacheKey struct {
	key       string
	detailSeq uint64
	branch    string
	width     int
	focused   bool
	palette   Palette
	ascii     bool
}

// prState caches gh pull request results per repository root; touched only on UI loop.
type prState struct {
	details map[string]*prDetail
	diffs   map[int]*prDiffCache
	lists   map[gitservice.PRState]*prListCache
}

// prKey identifies a pane's selection: an explicit PR number, or the PR of a branch.
func prKey(number int, branch string) string {
	if number > 0 {
		return fmt.Sprintf("#%d", number)
	}
	return "branch:" + branch
}

func (c *gitController) prStateFor(root string) *prState {
	if c.prStates == nil {
		c.prStates = map[string]*prState{}
	}
	st := c.prStates[root]
	if st == nil {
		st = &prState{
			details: map[string]*prDetail{},
			diffs:   map[int]*prDiffCache{},
			lists:   map[gitservice.PRState]*prListCache{},
		}
		c.prStates[root] = st
	}
	return st
}

func (st *prState) listFor(state gitservice.PRState) *prListCache {
	state = gitservice.NormalizePRState(state)
	if st.lists == nil {
		st.lists = map[gitservice.PRState]*prListCache{}
	}
	lc := st.lists[state]
	if lc == nil {
		lc = &prListCache{limit: prPageSize}
		st.lists[state] = lc
	}
	return lc
}

func (c *gitController) nextPRSeq() uint64 {
	c.prSeq++
	return c.prSeq
}

// invalidatePRDetails drops cached PR details & diffs for root (e.g. after branch switch or comment).
func (c *gitController) invalidatePRDetails(root string) {
	if st := c.prStates[root]; st != nil {
		st.details = map[string]*prDetail{}
		st.diffs = map[int]*prDiffCache{}
	}
}

// invalidateAllPRState drops cached PR details, diffs, and all state lists (e.g. after create/merge/close).
func (c *gitController) invalidateAllPRState(root string) {
	if st := c.prStates[root]; st != nil {
		st.details = map[string]*prDetail{}
		st.diffs = map[int]*prDiffCache{}
		st.lists = map[gitservice.PRState]*prListCache{}
	}
}

func (c *gitController) prSelection(ws *core.Workspace, v *diffPaneView) (string, *prDetail) {
	a := c.a
	key := prKey(v.prNumber, wsListPort(a).WorkspaceBranch(ws))
	return key, c.prStateFor(workspaceRootOf(a, ws)).details[key]
}

func (c *gitController) ensurePR(ws *core.Workspace, v *diffPaneView) {
	a := c.a
	if ws == nil || v == nil {
		return
	}
	root := workspaceRootOf(a, ws)
	st := c.prStateFor(root)
	state := gitservice.NormalizePRState(v.prState)
	v.prState = state
	lc := st.listFor(state)
	if (!lc.fetched && !lc.loading) || (lc.search != v.prSearchQuery && !lc.loading) {
		c.fetchPRListState(root, state, lc.limit, v.prSearchQuery)
	}
	if v.prAutoSelectFirst && lc.fetched {
		v.prAutoSelectFirst = false
		if len(lc.items) > 0 {
			v.prNumber = lc.items[0].Number
			v.prScroll = 0
			v.prDiffFileIdx = 0
			v.prDiffScroll = 0
			v.prRowsCacheValid = false
		}
	}
	if key, d := c.prSelection(ws, v); d == nil {
		c.fetchPRDetail(root, key, v.prNumber)
	}
}

func (c *gitController) fetchPRDetail(root, key string, number int) {
	a := c.a
	st := c.prStateFor(root)
	d := &prDetail{seq: c.nextPRSeq(), loading: true}
	st.details[key] = d
	seq := d.seq
	backend := a.gitPRPort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		pr, err := backend.ViewPullRequest(ctx, root, number)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.prStateFor(root).details[key]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading, cur.pr, cur.err = false, pr, err
		})
	})
}

func (c *gitController) fetchPRListState(root string, state gitservice.PRState, limit int, search string) {
	a := c.a
	state = gitservice.NormalizePRState(state)
	st := c.prStateFor(root)
	lc := st.listFor(state)
	lc.seq = c.nextPRSeq()
	lc.loading = true
	lc.limit = limit
	lc.search = search
	seq := lc.seq
	backend := a.gitPRPort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		list, err := backend.ListPullRequestsWithOptions(ctx, root, gitservice.PRListOptions{
			State:  state,
			Limit:  limit,
			Search: search,
		})
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.prStateFor(root).listFor(state)
			if cur.seq != seq {
				return
			}
			cur.loading, cur.fetched = false, true
			cur.items, cur.err = list, err
		})
	})
}

func (c *gitController) ensurePRDiff(root string, number int) *prDiffCache {
	a := c.a
	st := c.prStateFor(root)
	if df, ok := st.diffs[number]; ok {
		return df
	}
	df := &prDiffCache{seq: c.nextPRSeq(), loading: true}
	st.diffs[number] = df
	seq := df.seq
	backend := a.gitPRPort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		raw, err := backend.PullRequestDiff(ctx, root, number)
		var parsed []gitservice.ParsedPatchFile
		if err == nil {
			parsed = gitservice.ParseUnifiedDiff(raw)
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.prStateFor(root).diffs[number]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading = false
			cur.raw = raw
			cur.files = parsed
			cur.err = err
		})
	})
	return df
}

func (c *gitController) refreshPR(ws *core.Workspace, v *diffPaneView) {
	a := c.a
	root := workspaceRootOf(a, ws)
	state := gitservice.NormalizePRState(v.prState)
	key, d := c.prSelection(ws, v)
	if d != nil && d.pr != nil {
		delete(c.prStateFor(root).diffs, d.pr.Number)
	}
	c.fetchPRDetail(root, key, v.prNumber)
	lc := c.prStateFor(root).listFor(state)
	c.fetchPRListState(root, state, lc.limit, v.prSearchQuery)
}

func (c *gitController) selectPR(ws *core.Workspace, v *diffPaneView, number int) {
	v.prNumber = number
	v.prScroll = 0
	v.prDiffFileIdx = 0
	v.prDiffScroll = 0
	v.prRowsCacheValid = false
	c.ensurePR(ws, v)
}

// openPRView focuses the Diff pane and switches it to the PRs tab.
func (c *gitController) openPRView() {
	a := c.a
	p := a.focusKind(core.PaneDiff)
	ws := a.currentWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	v := a.diffView(a.paneDesc(p).ID)
	a.diffCtrl.setWorkbenchTab(ws, v, gitTabPRs)
}

// drawDiffTabs draws the 4-Tab Git Workbench switcher on the first inner row.
func (c *gitController) drawDiffTabs(ws *core.Workspace, r core.Rect, v *diffPaneView, changes int) {
	a := c.a
	a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}, a.styles.Surface)
	x := r.X
	tab := func(label string, active bool, onClick func()) {
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if active {
			st = a.styles.AccentPill
		}
		if x+displayWidth(label) > r.X+r.W {
			return
		}
		w := a.drawPill(x, r.Y, label, st)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, onClick)
		x += w + 1
	}

	changesLbl := " Changes "
	if changes > 0 {
		changesLbl = fmt.Sprintf(" Changes %d ", changes)
	}
	tab(changesLbl, v.tab == gitTabChanges, func() {
		a.diffCtrl.setWorkbenchTab(ws, v, gitTabChanges)
	})
	tab(" History ", v.tab == gitTabHistory, func() {
		a.diffCtrl.setWorkbenchTab(ws, v, gitTabHistory)
	})
	prLbl := " PRs "
	if _, d := c.prSelection(ws, v); d != nil && d.pr != nil {
		prLbl = fmt.Sprintf(" PR #%d ", d.pr.Number)
	}
	tab(prLbl, v.tab == gitTabPRs, func() {
		a.diffCtrl.setWorkbenchTab(ws, v, gitTabPRs)
	})
	issueLbl := " Issues "
	if v.issueNumber > 0 {
		issueLbl = fmt.Sprintf(" Issue #%d ", v.issueNumber)
	}
	tab(issueLbl, v.tab == gitTabIssues, func() {
		a.diffCtrl.setWorkbenchTab(ws, v, gitTabIssues)
	})

	if rest := r.X + r.W - x; rest > 6 {
		hint := "1-4 tabs"
		if rev := workspaceReviewPort(ws); rev != nil {
			if st := rev.GitStatus(); st.Ahead > 0 || st.Behind > 0 {
				if a.ascii {
					hint = fmt.Sprintf("+%d/-%d · 1-4", st.Ahead, st.Behind)
				} else {
					hint = fmt.Sprintf("↑%d ↓%d · 1-4", st.Ahead, st.Behind)
				}
			}
		}
		hw := min(rest-1, displayWidth(hint))
		a.put(r.X+r.W-hw-1, r.Y, hw, a.fit(a.cleanASCII(hint), hw), a.styles.Surface.Foreground(a.palette.Disabled))
	}
}

var prStateTabs = []struct {
	state gitservice.PRState
	label string
}{
	{gitservice.PRStateOpen, "Open"},
	{gitservice.PRStateMerged, "Merged"},
	{gitservice.PRStateClosed, "Closed"},
	{gitservice.PRStateAll, "All"},
}

func (c *gitController) drawPRView(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a := c.a
	a.fill(r, a.styles.Base)
	if r.W < 10 || r.H < 4 {
		return
	}
	c.ensurePR(ws, v)
	st := c.prStateFor(workspaceRootOf(a, ws))
	curState := gitservice.NormalizePRState(v.prState)
	lc := st.listFor(curState)

	// Row 0: State filter pills [Open | Merged | Closed | All] + search + [+ New PR]
	barR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(barR, a.styles.Raised)
	x := r.X + 1
	for _, item := range prStateTabs {
		stItem := item.state
		active := stItem == curState
		ps := a.styles.Raised.Foreground(a.palette.Muted)
		if active {
			ps = a.styles.AccentPill
		}
		lbl := " " + item.label + " "
		if x+displayWidth(lbl) > r.X+r.W-12 {
			break
		}
		w := a.drawPill(x, r.Y, lbl, ps)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() {
			c.switchPRStateFilter(ws, v, stItem)
		})
		x += w + 1
	}

	rx := r.X + r.W - 1
	newPRLbl := " +New PR "
	if nw := displayWidth(newPRLbl); rx-nw > x+4 {
		rx -= nw
		a.drawPill(rx, r.Y, newPRLbl, a.styles.Surface.Foreground(a.palette.Success))
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: nw, H: 1}, func() {
			c.openCreatePRModal(ws)
		})
		rx--
	}

	if v.prSearchOn && rx-x > 6 {
		pw := a.put(x, r.Y, rx-x, "/ ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.prSearchInput.Render(a, x+pw, r.Y, max(1, rx-x-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "search PRs (Enter)…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
	} else if v.prSearchQuery != "" && rx-x > 6 {
		a.put(x, r.Y, rx-x, a.fit("Query: "+v.prSearchQuery+" [Esc]", rx-x), a.styles.Raised.Foreground(a.palette.Accent))
	}

	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)
	hint := "f state · Tab pane · d diff · C new · x checkout · M merge · R review · a comment · X close/reopen · A agent · w web · # num · g refresh"
	if v.prSearchOn {
		hint = "Search PRs: type query · Enter run gh search · Esc clear"
	}
	a.put(hintR.X+1, hintR.Y, max(0, hintR.W-2), a.fit(a.cleanASCII(hint), max(0, hintR.W-2)), a.styles.Raised.Foreground(a.palette.Muted))

	if body.H < 2 {
		return
	}

	narrow := body.W < 72
	if narrow {
		if body.H >= 14 {
			listH := min(9, max(4, body.H/3))
			listR := core.Rect{X: body.X, Y: body.Y, W: body.W, H: listH}
			c.drawPRListPanel(ws, listR, lc, v, focused && v.prFocusList)
			g := a.glyphs()
			a.put(body.X, body.Y+listH, body.W, strings.Repeat(g.h, body.W), a.styles.Border)
			detailR := core.Rect{X: body.X, Y: body.Y + listH + 1, W: body.W, H: max(0, body.H-listH-1)}
			c.drawPRDetailPanel(ws, detailR, v, focused && !v.prFocusList, false)
			return
		}
		if v.prFocusList {
			c.drawPRListPanel(ws, body, lc, v, focused)
			return
		}
		c.drawPRDetailPanel(ws, body, v, focused, true)
		return
	}

	listW := min(46, max(28, body.W*38/100))
	listR := core.Rect{X: body.X, Y: body.Y, W: listW, H: body.H}
	c.drawPRListPanel(ws, listR, lc, v, focused && v.prFocusList)
	g := a.glyphs()
	for y := body.Y; y < body.Y+body.H; y++ {
		a.put(body.X+listW, y, 1, g.v, a.styles.Border)
	}
	detailR := core.Rect{X: body.X + listW + 1, Y: body.Y, W: body.W - listW - 1, H: body.H}
	c.drawPRDetailPanel(ws, detailR, v, focused && !v.prFocusList, false)
}
