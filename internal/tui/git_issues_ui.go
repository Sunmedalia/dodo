package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

const issuePageSize = 30

type issueDetail struct {
	seq     uint64
	loading bool
	issue   *gitservice.Issue
	err     error
}

type issueListCache struct {
	seq     uint64
	loading bool
	fetched bool
	limit   int
	search  string
	items   []gitservice.IssueSummary
	err     error
}

type issueRowsCacheKey struct {
	number    int
	detailSeq uint64
	width     int
	focused   bool
	palette   Palette
	ascii     bool
}

type issueState struct {
	details map[int]*issueDetail
	lists   map[gitservice.IssueState]*issueListCache
}

var issueStateTabs = []struct {
	state gitservice.IssueState
	label string
}{
	{gitservice.IssueStateOpen, "Open"},
	{gitservice.IssueStateClosed, "Closed"},
	{gitservice.IssueStateAll, "All"},
}

func (c *gitController) issueStateFor(root string) *issueState {
	if c.issueStates == nil {
		c.issueStates = map[string]*issueState{}
	}
	st := c.issueStates[root]
	if st == nil {
		st = &issueState{
			details: map[int]*issueDetail{},
			lists:   map[gitservice.IssueState]*issueListCache{},
		}
		c.issueStates[root] = st
	}
	return st
}

func (st *issueState) listFor(state gitservice.IssueState) *issueListCache {
	state = gitservice.NormalizeIssueState(state)
	if st.lists == nil {
		st.lists = map[gitservice.IssueState]*issueListCache{}
	}
	lc := st.lists[state]
	if lc == nil {
		lc = &issueListCache{limit: issuePageSize}
		st.lists[state] = lc
	}
	return lc
}

func (c *gitController) invalidateIssueDetails(root string) {
	if st := c.issueStates[root]; st != nil {
		st.details = map[int]*issueDetail{}
	}
}

func (c *gitController) invalidateAllIssueState(root string) {
	if st := c.issueStates[root]; st != nil {
		st.details = map[int]*issueDetail{}
		st.lists = map[gitservice.IssueState]*issueListCache{}
	}
}

func (c *gitController) hasLoadingIssues() bool {
	for _, st := range c.issueStates {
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
	}
	return false
}

// openIssuesView focuses the Git workbench pane and switches it to the Issues tab.
func (c *gitController) openIssuesView() {
	a := c.a
	p := a.focusKind(core.PaneDiff)
	ws := a.currentWorkspace()
	if p == nil || ws == nil {
		return
	}
	a.SyncFocusWithActivePane()
	v := a.diffView(a.paneDesc(p).ID)
	a.diffCtrl.setWorkbenchTab(ws, v, gitTabIssues)
}

func (c *gitController) ensureIssues(ws *core.Workspace, v *diffPaneView) {
	a := c.a
	if ws == nil || v == nil {
		return
	}
	root := workspaceRootOf(a, ws)
	st := c.issueStateFor(root)
	curState := gitservice.NormalizeIssueState(v.issueState)
	v.issueState = curState
	lc := st.listFor(curState)
	if (!lc.fetched && !lc.loading) || (lc.search != v.issueSearchQuery && !lc.loading) {
		c.fetchIssueList(root, curState, lc.limit, v.issueSearchQuery)
	}
	if v.issueNumber == 0 && lc.fetched && len(lc.items) > 0 {
		v.issueNumber = lc.items[0].Number
	}
	if v.issueNumber > 0 {
		if d := st.details[v.issueNumber]; d == nil {
			c.fetchIssueDetail(root, v.issueNumber)
		}
	}
}

func (c *gitController) fetchIssueList(root string, state gitservice.IssueState, limit int, search string) {
	a := c.a
	state = gitservice.NormalizeIssueState(state)
	st := c.issueStateFor(root)
	lc := st.listFor(state)
	lc.seq = c.nextPRSeq()
	lc.loading = true
	lc.limit = limit
	lc.search = search
	seq := lc.seq
	backend := a.gitIssuePort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		items, err := backend.ListIssues(ctx, root, gitservice.IssueListOptions{
			State:  state,
			Limit:  limit,
			Search: search,
		})
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.issueStateFor(root).listFor(state)
			if cur.seq != seq {
				return
			}
			cur.loading, cur.fetched = false, true
			cur.items, cur.err = items, err
		})
	})
}

func (c *gitController) fetchIssueDetail(root string, number int) {
	a := c.a
	if number <= 0 {
		return
	}
	st := c.issueStateFor(root)
	d := &issueDetail{seq: c.nextPRSeq(), loading: true}
	st.details[number] = d
	seq := d.seq
	backend := a.gitIssuePort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		iss, err := backend.ViewIssue(ctx, root, number)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			cur := c.issueStateFor(root).details[number]
			if cur == nil || cur.seq != seq {
				return
			}
			cur.loading, cur.issue, cur.err = false, iss, err
		})
	})
}

func (c *gitController) selectIssue(ws *core.Workspace, v *diffPaneView, number int) {
	v.issueNumber = number
	v.issueScroll = 0
	v.issueRowsCacheValid = false
	c.ensureIssues(ws, v)
}

func (c *gitController) switchIssueStateFilter(ws *core.Workspace, v *diffPaneView, state gitservice.IssueState) {
	state = gitservice.NormalizeIssueState(state)
	if v.issueState == state {
		return
	}
	v.issueState = state
	v.issueListIdx = 0
	v.issueListScroll = 0
	v.issueNumber = 0
	c.ensureIssues(ws, v)
}

func (c *gitController) drawIssuesView(ws *core.Workspace, r core.Rect, v *diffPaneView, focused bool) {
	a := c.a
	a.fill(r, a.styles.Base)
	if r.W < 10 || r.H < 4 {
		return
	}
	c.ensureIssues(ws, v)
	st := c.issueStateFor(workspaceRootOf(a, ws))
	curState := gitservice.NormalizeIssueState(v.issueState)
	lc := st.listFor(curState)

	// Row 0: State filter pills [Open | Closed | All] + search + [+ New Issue]
	barR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(barR, a.styles.Raised)
	x := r.X + 1
	for _, item := range issueStateTabs {
		stItem := item.state
		ps := a.styles.Raised.Foreground(a.palette.Muted)
		if stItem == curState {
			ps = a.styles.AccentPill
		}
		lbl := " " + item.label + " "
		if x+displayWidth(lbl) > r.X+r.W-14 {
			break
		}
		w := a.drawPill(x, r.Y, lbl, ps)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() {
			c.switchIssueStateFilter(ws, v, stItem)
		})
		x += w + 1
	}

	rx := r.X + r.W - 1
	newLbl := " +New Issue "
	if nw := displayWidth(newLbl); rx-nw > x+4 {
		rx -= nw
		a.drawPill(rx, r.Y, newLbl, a.styles.Surface.Foreground(a.palette.Success))
		a.registerClick(core.Rect{X: rx, Y: r.Y, W: nw, H: 1}, func() {
			c.openCreateIssueModal(ws)
		})
		rx--
	}

	if v.issueSearchOn && rx-x > 6 {
		pw := a.put(x, r.Y, rx-x, "/ ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		cx := v.issueSearchInput.Render(a, x+pw, r.Y, max(1, rx-x-pw), a.styles.Raised, a.styles.Raised.Foreground(a.palette.Disabled), "search issues (Enter)…", false)
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.screen.ShowCursor(cx, r.Y)
		}
	} else if v.issueSearchQuery != "" && rx-x > 6 {
		a.put(x, r.Y, rx-x, a.fit("Query: "+v.issueSearchQuery+" [Esc]", rx-x), a.styles.Raised.Foreground(a.palette.Accent))
	}

	body := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}
	hintR := core.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}
	a.fill(hintR, a.styles.Raised)
	hint := "f state · Tab pane · C new · a comment · X close/reopen · A send to agent · w web · y copy url · # num · / search · g refresh"
	if v.issueSearchOn {
		hint = "Search issues: type query · Enter run gh search · Esc clear"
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
			c.drawIssueListPanel(ws, listR, lc, v, focused && v.issueFocusList)
			g := a.glyphs()
			a.put(body.X, body.Y+listH, body.W, strings.Repeat(g.h, body.W), a.styles.Border)
			detailR := core.Rect{X: body.X, Y: body.Y + listH + 1, W: body.W, H: max(0, body.H-listH-1)}
			c.drawIssueDetailPanel(ws, detailR, st, v, focused && !v.issueFocusList, false)
			return
		}
		if v.issueFocusList {
			c.drawIssueListPanel(ws, body, lc, v, focused)
			return
		}
		c.drawIssueDetailPanel(ws, body, st, v, focused, true)
		return
	}

	listW := min(46, max(28, body.W*38/100))
	listR := core.Rect{X: body.X, Y: body.Y, W: listW, H: body.H}
	c.drawIssueListPanel(ws, listR, lc, v, focused && v.issueFocusList)
	g := a.glyphs()
	for y := body.Y; y < body.Y+body.H; y++ {
		a.put(body.X+listW, y, 1, g.v, a.styles.Border)
	}
	detailR := core.Rect{X: body.X + listW + 1, Y: body.Y, W: body.W - listW - 1, H: body.H}
	c.drawIssueDetailPanel(ws, detailR, st, v, focused && !v.issueFocusList, false)
}

func (c *gitController) issueStateGlyph(state string) (string, tcell.Style) {
	a := c.a
	if strings.EqualFold(state, "CLOSED") {
		if a.ascii {
			return "C", a.styles.Info
		}
		return "✓", a.styles.Info
	}
	if a.ascii {
		return "O", a.styles.Success
	}
	return "●", a.styles.Success
}

func (c *gitController) drawIssueListPanel(ws *core.Workspace, r core.Rect, lc *issueListCache, v *diffPaneView, focused bool) {
	a := c.a
	v.issueListRect = r
	a.fill(r, a.styles.Surface)
	if r.W < 6 || r.H < 2 {
		return
	}
	curState := strings.ToUpper(string(gitservice.NormalizeIssueState(v.issueState)))
	hdrSt := a.styles.Surface.Foreground(a.palette.Muted).Bold(true)
	if focused {
		hdrSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	}
	title := fmt.Sprintf("%s ISSUES (%d)", curState, len(lc.items))
	if lc.fetched && len(lc.items) >= lc.limit {
		title = fmt.Sprintf("%s ISSUES (newest %d)", curState, len(lc.items))
	}
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(title, max(0, r.W-2)), hdrSt)

	muted := a.styles.Surface.Foreground(a.palette.Muted)
	if lc.err != nil && !lc.loading {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), a.fit(a.warnGlyph()+" "+lc.err.Error(), max(0, r.W-2)), a.styles.Warning)
		return
	}
	if !lc.fetched {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), spinnerGlyph(a.animFrame, a.ascii)+" Loading issues"+a.ellipsis(), muted)
		return
	}
	if len(lc.items) == 0 {
		a.put(r.X+1, r.Y+1, max(0, r.W-2), fmt.Sprintf("No %s issues.", strings.ToLower(curState)), muted)
		return
	}

	listH := max(1, r.H-1)
	perItem := 2
	if listH <= 8 {
		perItem = 1
	}
	visibleItems := max(1, listH/perItem)
	if v.issueListIdx >= len(lc.items) {
		v.issueListIdx = len(lc.items) - 1
	}
	if v.issueListIdx < 0 {
		v.issueListIdx = 0
	}
	if !v.issueListManualScroll {
		if v.issueListIdx < v.issueListScroll {
			v.issueListScroll = v.issueListIdx
		}
		if v.issueListIdx >= v.issueListScroll+visibleItems {
			v.issueListScroll = v.issueListIdx - visibleItems + 1
		}
	}
	maxScr := max(0, len(lc.items)-visibleItems)
	if v.issueListScroll > maxScr {
		v.issueListScroll = maxScr
	}

	contentW := max(1, r.W-1)
	y := r.Y + 1
	for i := v.issueListScroll; i < len(lc.items) && y < r.Y+r.H; i++ {
		s := lc.items[i]
		selected := (i == v.issueListIdx && focused) || s.Number == v.issueNumber
		rowSt := a.styles.Surface
		metaSt := muted
		if selected {
			rowSt = a.styles.Selection.Bold(true)
			metaSt = a.styles.Selection.Foreground(a.palette.Muted)
			h := min(perItem, r.Y+r.H-y)
			a.fill(core.Rect{X: r.X, Y: y, W: contentW, H: h}, rowSt)
		}
		glyph, gSt := c.issueStateGlyph(s.State)
		if selected {
			gSt = rowSt.Foreground(gSt.GetForeground()).Bold(true)
		}
		px := r.X + 1
		px += a.put(px, y, 2, glyph+" ", gSt)
		a.put(px, y, max(0, r.X+contentW-px), a.fit(fmt.Sprintf("#%d %s", s.Number, s.Title), max(0, r.X+contentW-px)), rowSt)

		if perItem > 1 && y+1 < r.Y+r.H {
			var parts []string
			parts = append(parts, "@"+fallback(s.Author, "user"))
			if len(s.Labels) > 0 {
				var lnames []string
				for _, l := range s.Labels {
					lnames = append(lnames, "["+l.Name+"]")
					if len(lnames) >= 2 {
						break
					}
				}
				parts = append(parts, strings.Join(lnames, " "))
			}
			if s.Comments > 0 {
				parts = append(parts, fmt.Sprintf("%d cmt", s.Comments))
			}
			meta := "  " + strings.Join(parts, a.dotSep())
			a.put(r.X+1, y+1, max(0, contentW-1), a.fit(meta, max(0, contentW-1)), metaSt)
		}

		capturedIdx := i
		capturedNum := s.Number
		a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: min(perItem, r.Y+r.H-y)}, func() {
			v.issueListIdx = capturedIdx
			v.issueFocusList = false
			c.selectIssue(ws, v, capturedNum)
		})
		y += perItem
	}

	if y < r.Y+r.H {
		if lc.loading {
			a.put(r.X+1, y, contentW-1, spinnerGlyph(a.animFrame, a.ascii)+" loading"+a.ellipsis(), muted)
		} else if len(lc.items) >= lc.limit {
			moreLbl := fmt.Sprintf("  %s Load %d more (m)", a.ellipsis(), issuePageSize)
			a.put(r.X+1, y, contentW-1, a.fit(moreLbl, contentW-1), a.styles.Surface.Foreground(a.palette.Accent))
			a.registerClick(core.Rect{X: r.X, Y: y, W: contentW, H: 1}, func() {
				c.fetchIssueList(workspaceRootOf(a, ws), gitservice.NormalizeIssueState(v.issueState), lc.limit+issuePageSize, v.issueSearchQuery)
			})
		}
	}
	a.drawScrollbar(r.X+r.W-1, r.Y+1, listH, len(lc.items), v.issueListScroll, visibleItems)
}
