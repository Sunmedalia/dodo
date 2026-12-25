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
func (a *App) openBranchModal() {
	a.openBranchPicker(nil)
}

func (a *App) openBranchDropdown(anchor core.Rect) {
	a.openBranchPicker(&anchor)
}

func (a *App) openBranchPicker(anchor *core.Rect) {
	ws := a.currentWorkspace()
	if ws == nil {
		return
	}
	root, wsID := ws.Root, ws.ID
	backend := a.gitBranchPort()
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	a.branchPickerSeq++
	seq := a.branchPickerSeq
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		branches, err := backend.Branches(ctx, root)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.branchPickerSeq != seq || a.modal != nil || a.formModal != nil {
				return
			}
			curWS := a.workspaceQueryPort().ActiveWorkspace()
			if curWS == nil || curWS.ID != wsID {
				return
			}
			if err != nil {
				a.Toast("Branches: " + err.Error())
				return
			}
			a.showBranchPicker(wsID, root, branches, anchorCopy)
		})
	})
}

func (a *App) showBranchPicker(wsID int, root string, branches []gitservice.Branch, anchor *core.Rect) {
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
			a.confirmSwitchBranch(wsID, root, b)
		}})
	}
	if len(items) == 0 {
		a.Toast("No local branches")
		return
	}
	if current != "" && a.checkoutBranch(root, "") != current {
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
	ws := a.currentWorkspace()
	if ws != nil && ws.ID == wsID {
		items = append(items,
			ModalItem{
				Label:  "+ New Branch…",
				Detail: "Create a new branch from HEAD in " + root,
				Badge:  "create",
				Action: func() { a.openCreateBranchModal(ws, "") },
			},
			ModalItem{
				Label:  "Manage Branches & History…",
				Detail: "Open the Git Workbench History/Branches tab",
				Badge:  "workbench",
				Action: func() {
					a.openHistoryView()
					if p := a.currentPane(); p != nil && p.Kind == core.PaneDiff {
						v := a.diffView(p.ID)
						v.histSub = historySubBranches
						a.ensureGitHistory(ws, v)
					}
				},
			},
		)
	}
	title := fmt.Sprintf("Local Branches (%d)", branchCount)
	a.openModal(&Modal{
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
func (a *App) checkoutBranch(root, def string) string {
	for _, ws := range a.workspaceQueryPort().Workspaces() {
		if ws.Root == root {
			return fallback(a.workspaceQueryPort().WorkspaceBranch(ws), def)
		}
	}
	return def
}

// reviewIssueCount counts files left out of the Diff review of the active task on root.
func (a *App) reviewIssueCount(root string) int {
	if ws := a.currentWorkspace(); ws != nil && ws.Root == root {
		if rev := workspaceReviewPort(ws); rev != nil {
			return len(rev.Issues())
		}
	}
	return 0
}

func (a *App) hasLoadingPR() bool {
	for _, st := range a.prStates {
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
	return a.hasLoadingIssues() || a.hasLoadingHistory()
}

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func (a *App) confirmSwitchBranch(wsID int, root string, b gitservice.Branch) {
	if b.Current {
		a.Toast("Already on " + b.Name)
		return
	}
	if b.Worktree != "" {
		a.Toast(b.Name + " is checked out in " + b.Worktree)
		return
	}
	name := b.Name
	a.openConfirmModal("Switch Branch", "git switch "+name+" in "+root, "Switch to "+name, func() {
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
				a.invalidatePRDetails(root)
				a.invalidateHistoryState(root)
				a.Toast(branchSwitchMessage(name, a.checkoutBranch(root, name), a.reviewIssueCount(root), err))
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

func (a *App) prStateFor(root string) *prState {
	if a.prStates == nil {
		a.prStates = map[string]*prState{}
	}
	st := a.prStates[root]
	if st == nil {
		st = &prState{
			details: map[string]*prDetail{},
			diffs:   map[int]*prDiffCache{},
			lists:   map[gitservice.PRState]*prListCache{},
		}
		a.prStates[root] = st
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

func (a *App) nextPRSeq() uint64 {
	a.prSeq++
	return a.prSeq
}

// invalidatePRDetails drops cached PR details & diffs for root (e.g. after branch switch or comment).
func (a *App) invalidatePRDetails(root string) {
	if st := a.prStates[root]; st != nil {
		st.details = map[string]*prDetail{}
		st.diffs = map[int]*prDiffCache{}
	}
}

// invalidateAllPRState drops cached PR details, diffs, and all state lists (e.g. after create/merge/close).
func (a *App) invalidateAllPRState(root string) {
	if st := a.prStates[root]; st != nil {
		st.details = map[string]*prDetail{}
		st.diffs = map[int]*prDiffCache{}
		st.lists = map[gitservice.PRState]*prListCache{}
	}
}

func (a *App) prSelection(ws *core.Workspace, v *diffPaneView) (string, *prDetail) {
	key := prKey(v.prNumber, a.workspaceQueryPort().WorkspaceBranch(ws))
	return key, a.prStateFor(ws.Root).details[key]
}

func (a *App) ensurePR(ws *core.Workspace, v *diffPaneView) {
	if ws == nil || v == nil {
		return
	}
	st := a.prStateFor(ws.Root)
	state := gitservice.NormalizePRState(v.prState)
	v.prState = state
	lc := st.listFor(state)
	if (!lc.fetched && !lc.loading) || (lc.search != v.prSearchQuery && !lc.loading) {
		a.fetchPRListState(ws.Root, state, lc.limit, v.prSearchQuery)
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
	if key, d := a.prSelection(ws, v); d == nil {
		a.fetchPRDetail(ws.Root, key, v.prNumber)
	}
}

func (a *App) fetchPRDetail(root, key string, number int) {
	st := a.prStateFor(root)
	d := &prDetail{seq: a.nextPRSeq(), loading: true}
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
			cur := a.prStateFor(root).details[key]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading, cur.pr, cur.err = false, pr, err
		})
	})
}

func (a *App) fetchPRListState(root string, state gitservice.PRState, limit int, search string) {
	state = gitservice.NormalizePRState(state)
	st := a.prStateFor(root)
	lc := st.listFor(state)
	lc.seq = a.nextPRSeq()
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
			cur := a.prStateFor(root).listFor(state)
			if cur.seq != seq {
				return
			}
			cur.loading, cur.fetched = false, true
			cur.items, cur.err = list, err
		})
	})
}

func (a *App) ensurePRDiff(root string, number int) *prDiffCache {
	st := a.prStateFor(root)
	if df, ok := st.diffs[number]; ok {
		return df
	}
	df := &prDiffCache{seq: a.nextPRSeq(), loading: true}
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
			cur := a.prStateFor(root).diffs[number]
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

func (a *App) refreshPR(ws *core.Workspace, v *diffPaneView) {
	state := gitservice.NormalizePRState(v.prState)
	key, d := a.prSelection(ws, v)
	if d != nil && d.pr != nil {
		delete(a.prStateFor(ws.Root).diffs, d.pr.Number)
	}
	a.fetchPRDetail(ws.Root, key, v.prNumber)
	lc := a.prStateFor(ws.Root).listFor(state)
	a.fetchPRListState(ws.Root, state, lc.limit, v.prSearchQuery)
}

func (a *App) selectPR(ws *core.Workspace, v *diffPaneView, number int) {
	v.prNumber = number
	v.prScroll = 0
	v.prDiffFileIdx = 0
	v.prDiffScroll = 0
	v.prRowsCacheValid = false
	a.ensurePR(ws, v)
}

// openPRView focuses the Diff pane and switches it to the PRs tab.
func (a *App) openPRView() {
	p := a.focusKind(core.PaneDiff)
	ws := a.currentWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	v := a.diffView(p.ID)
	a.setWorkbenchTab(ws, v, gitTabPRs)
}

// drawDiffTabs draws the 4-Tab Git Workbench switcher on the first inner row.
func (a *App) drawDiffTabs(ws *core.Workspace, r core.Rect, v *diffPaneView, changes int) {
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
		a.setWorkbenchTab(ws, v, gitTabChanges)
	})
	tab(" History ", v.tab == gitTabHistory, func() {
		a.setWorkbenchTab(ws, v, gitTabHistory)
	})
	prLbl := " PRs "
	if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
		prLbl = fmt.Sprintf(" PR #%d ", d.pr.Number)
	}
	tab(prLbl, v.tab == gitTabPRs, func() {
		a.setWorkbenchTab(ws, v, gitTabPRs)
	})
	issueLbl := " Issues "
	if v.issueNumber > 0 {
		issueLbl = fmt.Sprintf(" Issue #%d ", v.issueNumber)
	}
	tab(issueLbl, v.tab == gitTabIssues, func() {
		a.setWorkbenchTab(ws, v, gitTabIssues)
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

func (a *App) drawPRView(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a.fill(r, a.styles.Base)
	if r.W < 10 || r.H < 4 {
		return
	}
	a.ensurePR(ws, v)
	st := a.prStateFor(ws.Root)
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
			a.switchPRStateFilter(ws, v, stItem)
		})
		x += w + 1
	}

	rx := r.X + r.W - 1
	newPRLbl := " +New PR "
	if nw := displayWidth(newPRLbl); rx-nw > x+4 {
		rx -= nw
		a.drawPill(rx, r.Y, newPRLbl, a.styles.Surface.Foreground(a.palette.Success))
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: nw, H: 1}, func() {
			a.openCreatePRModal(ws)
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
			a.drawPRListPanel(ws, listR, lc, v, focused && v.prFocusList)
			g := a.glyphs()
			a.put(body.X, body.Y+listH, body.W, strings.Repeat(g.h, body.W), a.styles.Border)
			detailR := core.Rect{X: body.X, Y: body.Y + listH + 1, W: body.W, H: max(0, body.H-listH-1)}
			a.drawPRDetailPanel(ws, detailR, v, focused && !v.prFocusList, false)
			return
		}
		if v.prFocusList {
			a.drawPRListPanel(ws, body, lc, v, focused)
			return
		}
		a.drawPRDetailPanel(ws, body, v, focused, true)
		return
	}

	listW := min(46, max(28, body.W*38/100))
	listR := core.Rect{X: body.X, Y: body.Y, W: listW, H: body.H}
	a.drawPRListPanel(ws, listR, lc, v, focused && v.prFocusList)
	g := a.glyphs()
	for y := body.Y; y < body.Y+body.H; y++ {
		a.put(body.X+listW, y, 1, g.v, a.styles.Border)
	}
	detailR := core.Rect{X: body.X + listW + 1, Y: body.Y, W: body.W - listW - 1, H: body.H}
	a.drawPRDetailPanel(ws, detailR, v, focused && !v.prFocusList, false)
}
