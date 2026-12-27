package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// View renders the diff review pane (header toolbar, optional search/feedback
// bars, responsive left file queue, and syntax-highlighted kit.DiffView).
func (m *Model) View(canvas *render.Canvas, hits *render.HitMap, ctx pane.Context) {
	if m == nil || canvas == nil {
		return
	}
	bounds := canvas.Bounds()
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	m.lastWidth = bounds.W
	m.lastHeight = bounds.H

	th := ctx.Theme
	if th.Name == "" {
		th = theme.DarkTheme()
	}

	m.hits.Clear()
	defer func() {
		if hits == nil {
			return
		}
		for _, t := range m.hits.Targets() {
			hits.Add(t)
		}
	}()

	canvas.Fill(bounds, ' ', th.BaseStyle())

	curY := bounds.Y
	remH := bounds.H

	// Optional Git workbench tab bar when GitPort is wired.
	if m.gitPort != nil && remH >= 4 {
		m.renderGitWorkbenchTabs(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th, ctx)
		curY++
		remH--
	}

	// Row 0: compact header toolbar + subtle hairline when height permits.
	if m.activeTab == tabReview {
		m.renderHeader(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th, ctx)
		curY++
		remH--
		if remH <= 0 {
			return
		}
	}
	if remH >= 4 {
		canvas.DrawHLine(bounds.X, curY, bounds.W, '─', th.RuleStyle())
		curY++
		remH--
	}

	// Optional 1-row inline search / filter bar.
	if m.activeTab == tabReview && (m.queueFilterEditing || m.queueFilterQuery != "") && remH >= 2 {
		renderInlineFilterBar(canvas, m.hits, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, "Filter Files: ", "type filename… (Enter:done Esc:clear)", m.queueFilterInput, m.queueFilterEditing, m.queueFilterQuery, ctx.Focused, m.btnID("queue_filter_clear"), th)
		curY++
		remH--
	} else if m.activeTab == tabGitChanges && (m.changesFilterEditing || m.changesFilterQuery != "") && remH >= 2 {
		renderInlineFilterBar(canvas, m.hits, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, "Filter Changes: ", "type filename… (Enter:done Esc:clear)", m.changesFilterInput, m.changesFilterEditing, m.changesFilterQuery, ctx.Focused, m.btnID("changes_filter_clear"), th)
		curY++
		remH--
	} else if m.activeTab == tabGitHistory && (m.historyFilterEditing || m.historyFilterQuery != "") && remH >= 2 {
		renderInlineFilterBar(canvas, m.hits, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, "Filter History: ", "hash, subject, author, branch, stash…", m.historyFilterInput, m.historyFilterEditing, m.historyFilterQuery, ctx.Focused, m.btnID("history_filter_clear"), th)
		curY++
		remH--
	} else if m.activeTab == tabGitPRs && (m.gitExt.prSearchEditing || m.gitExt.prSearchQuery != "") && remH >= 2 {
		renderInlineFilterBar(canvas, m.hits, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, "PR Search: ", "query github PRs… (Enter:search Esc:clear)", m.gitExt.prSearchInput, m.gitExt.prSearchEditing, m.gitExt.prSearchQuery, ctx.Focused, m.btnID("pr_search_clear"), th)
		curY++
		remH--
	} else if m.activeTab == tabGitIssues && (m.gitExt.issueSearchEditing || m.gitExt.issueSearchQuery != "") && remH >= 2 {
		renderInlineFilterBar(canvas, m.hits, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, "Issue Search: ", "query github issues… (Enter:search Esc:clear)", m.gitExt.issueSearchInput, m.gitExt.issueSearchEditing, m.gitExt.issueSearchQuery, ctx.Focused, m.btnID("issue_search_clear"), th)
		curY++
		remH--
	}
	if (m.searchEditing || m.searchQuery != "") && remH >= 2 {
		m.renderSearchBar(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th, ctx.Focused)
		curY++
		remH--
	}

	// Review issues warning bar or Merge-in-progress warning bar.
	if m.activeTab == tabReview && len(m.snapshot.Issues) > 0 && remH >= 2 {
		m.renderIssuesBar(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th, ctx)
		curY++
		remH--
	} else if (m.activeTab == tabGitChanges || m.activeTab == tabGitHistory) && m.gitStatus.MergeInProgress && remH >= 2 {
		m.renderMergeInProgressBar(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th, ctx)
		curY++
		remH--
	}

	// Optional 1-row error / stale-precondition / action feedback banner.
	if m.bannerText != "" && remH >= 2 {
		m.renderBanner(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th)
		curY++
		remH--
	}

	bodyRect := layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: remH}
	m.diffView.HasHover = ctx.HasHover
	m.diffView.HoverX = ctx.HoverX
	m.diffView.HoverY = ctx.HoverY

	switch m.activeTab {
	case tabGitChanges:
		m.renderGitChangesBody(canvas, bodyRect, th, ctx)
	case tabGitHistory:
		m.renderGitHistoryBody(canvas, bodyRect, th, ctx)
	case tabGitPRs:
		m.renderGitPRsBody(canvas, bodyRect, th, ctx)
	case tabGitIssues:
		m.renderGitIssuesBody(canvas, bodyRect, th, ctx)
	default:
		if m.snapshot.Reloading {
			m.renderCenteredMessage(canvas, bodyRect, th, "⟳ Reloading review baselines after checkout…", "Decisions are paused briefly while baselines update")
		} else if len(m.files) == 0 {
			if m.queueFilterQuery != "" && len(m.allFiles) > 0 {
				m.renderCenteredMessage(canvas, bodyRect, th, fmt.Sprintf("No review files matching %q", m.queueFilterQuery), "Press Esc to clear filter")
			} else {
				m.renderEmptyState(canvas, bodyRect, th, "")
			}
		} else if m.isQueueVisible(bodyRect.W) {
			if bodyRect.W < 36 {
				if m.focus == focusQueue {
					m.renderFileQueue(canvas, bodyRect, th, ctx)
				} else {
					m.renderDiffBody(canvas, bodyRect, th)
				}
			} else {
				queueW := clampInt(bodyRect.W*28/100, 14, 36)
				if queueW > bodyRect.W-16 {
					queueW = max(12, bodyRect.W/3)
				}
				queueRect := layout.Rect{X: bodyRect.X, Y: bodyRect.Y, W: queueW, H: bodyRect.H}
				divX := bodyRect.X + queueW
				diffRect := layout.Rect{X: divX + 1, Y: bodyRect.Y, W: bodyRect.W - queueW - 1, H: bodyRect.H}

				m.renderFileQueue(canvas, queueRect, th, ctx)
				canvas.DrawVLine(divX, bodyRect.Y, bodyRect.H, '│', th.DividerStyle(false))
				m.renderDiffBody(canvas, diffRect, th)
			}
		} else {
			m.renderDiffBody(canvas, bodyRect, th)
		}
	}

	switch m.gitModal {
	case gitModalCommit, gitModalNewBranch, gitModalRenameBranch:
		if m.gitForm != nil {
			m.gitForm.Render(canvas, m.hits, th)
		}
	default:
		if m.gitModal != gitModalNone && m.gitConfirm != nil {
			m.gitConfirm.Render(canvas, m.hits, th)
		}
	}
	m.renderGitExtModals(canvas, th)
}

func (m *Model) renderHeader(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	barSt := th.PanelStyle()
	c.Fill(rect, ' ', barSt)

	leftX := rect.X + 1
	rightEdge := rect.X + rect.W - 1
	if rightEdge <= leftX {
		return
	}

	// Right-aligned quiet hoverable control buttons.
	modeLabel := "UNIFIED"
	modeActive := false
	if m.diffView.Mode == kit.DiffModeSplit {
		modeLabel = "SPLIT"
		modeActive = true
	}
	rightEdge = m.drawHeaderButton(c, rightEdge, leftX, rect.Y, modeLabel, kit.ToneAccent, modeActive, m.btnID("mode"), th, ctx)

	if len(m.allFiles) > 0 && rightEdge-leftX >= 20 {
		if rect.W < 36 && m.focus == focusDiff {
			rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "← Files", kit.ToneInfo, false, m.btnID("focus_queue"), th, ctx)
		} else {
			rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "FILES", kit.ToneInfo, m.isQueueVisible(rect.W), m.btnID("queue"), th, ctx)
		}
	}
	if _, ok := m.SelectedFile(); ok && rightEdge-leftX >= 42 {
		rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "[e] Ctx", kit.ToneNeutral, false, m.btnID("expand"), th, ctx)
		rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "[R] Rej", kit.ToneError, false, m.btnID("reject_file"), th, ctx)
		rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "[A] Acc", kit.ToneSuccess, false, m.btnID("accept_file"), th, ctx)
	}

	avail := rightEdge - leftX - 1
	if avail <= 0 {
		return
	}

	f, ok := m.SelectedFile()
	if !ok {
		title := "Review"
		if m.loading && !m.hasLoaded {
			title = "Review · loading…"
		} else {
			title = "Review · All changes reviewed ✓"
		}
		c.DrawTextEllipsis(leftX, rect.Y, avail, title, barSt.Bold(true))
		return
	}

	glyph, statusLbl := statusBadge(f.Status)
	statusTone := kit.ToneWarning
	if statusLbl == "accepted" {
		statusTone = kit.ToneSuccess
	} else if statusLbl == "rejected" {
		statusTone = kit.ToneError
	}
	used := kit.DrawStatusChip(c, leftX, rect.Y, avail, glyph, statusLbl, statusTone, th)
	if used < avail {
		used++
	}

	// File index + path.
	pathLabel := displayPath(f)
	if len(m.files) > 1 {
		pathLabel = fmt.Sprintf("[%d/%d] %s", m.selected+1, len(m.files), pathLabel)
	}

	// Reserve space for +added/-removed and hunk counter.
	statsText := fmt.Sprintf("+%d -%d", f.Added, f.Removed)
	hunkText := ""
	if hc := m.diffView.HunkCount(); hc > 0 {
		cur := max(0, m.diffView.CurrentHunk())
		hunkText = fmt.Sprintf("Hunk %d/%d", cur+1, hc)
	}
	metaReserve := render.MeasureWidth(statsText) + 2
	if hunkText != "" {
		metaReserve += render.MeasureWidth(hunkText) + 2
	}

	pathBudget := avail - used
	if pathBudget > metaReserve+10 {
		pathBudget -= metaReserve
	} else {
		metaReserve = 0
	}

	if pathBudget > 0 {
		used += c.DrawTextEllipsis(leftX+used, rect.Y, pathBudget, pathLabel, barSt.Bold(true))
	}

	if metaReserve > 0 && used+2 < avail {
		used += 2
		addStr := fmt.Sprintf("+%d", f.Added)
		delStr := fmt.Sprintf("-%d", f.Removed)
		addSt := barSt.Foreground(th.Success).Bold(true)
		delSt := barSt.Foreground(th.Error).Bold(true)
		used += c.DrawText(leftX+used, rect.Y, avail-used, addStr, addSt)
		if used+1 < avail {
			used++
			used += c.DrawText(leftX+used, rect.Y, avail-used, delStr, delSt)
		}
		if hunkText != "" && used+2 < avail {
			used += 2
			c.DrawTextEllipsis(leftX+used, rect.Y, avail-used, hunkText, barSt.Foreground(th.TextMuted))
		}
	}
}

func (m *Model) drawHeaderButton(
	c *render.Canvas,
	rightEdge, minX, y int,
	label string,
	tone kit.BadgeTone,
	active bool,
	id string,
	th theme.Theme,
	ctx pane.Context,
) int {
	w := kit.MeasureButton(label)
	if w <= 0 || rightEdge-w < minX {
		return rightEdge
	}
	x := rightEdge - w
	btnRect := layout.Rect{X: x, Y: y, W: w, H: 1}
	hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
	kit.DrawButton(c, m.hits, x, y, w, kit.ButtonSpec{
		ID:      id,
		Label:   label,
		Tone:    tone,
		Hovered: hovered,
		Active:  active,
	}, th)
	return x
}

func (m *Model) renderSearchBar(c *render.Canvas, rect layout.Rect, th theme.Theme, focused bool) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}

	promptSt := st.Foreground(th.Accent).Bold(true)
	x += c.DrawText(x, rect.Y, endX-x, "/ ", promptSt)

	// Right-aligned match counter.
	countText := ""
	if m.searchQuery != "" {
		n := m.diffView.MatchCount()
		if n == 0 {
			countText = "0 matches"
		} else {
			countText = fmt.Sprintf("%d matches (n/N)", n)
		}
	} else if m.searchEditing {
		countText = "Enter: find  Esc: cancel"
	}
	if countText != "" {
		cw := render.MeasureWidth(countText)
		if endX-x > cw+4 {
			countSt := st.Foreground(th.TextMuted)
			if m.searchQuery != "" && m.diffView.MatchCount() == 0 {
				countSt = st.Foreground(th.Warning)
			}
			c.DrawText(endX-cw, rect.Y, cw, countText, countSt)
			endX -= cw + 2
		}
	}

	avail := endX - x
	if avail <= 0 {
		return
	}
	query := m.searchQuery
	if m.searchEditing {
		query = m.searchInput.Value()
	}
	if query == "" {
		c.DrawTextEllipsis(x, rect.Y, avail, "Search diff…", st.Foreground(th.TextMuted))
		if m.searchEditing && focused {
			c.SetIMEAnchor(x, rect.Y)
		}
		return
	}
	c.DrawTextEllipsis(x, rect.Y, avail, query, st)
	if m.searchEditing && focused {
		cursorCol := render.MeasureWidth(string(m.searchInput.Runes()[:m.searchInput.Cursor()]))
		c.SetIMEAnchor(x+min(cursorCol, avail-1), rect.Y)
	}
}

func (m *Model) renderBanner(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}

	icon := "●"
	badge := "INFO"
	switch m.bannerTone {
	case kit.ToneSuccess:
		icon, badge = "✓", "OK"
	case kit.ToneWarning:
		icon, badge = "⚠", "STALE"
		if !m.bannerStale {
			badge = "WARN"
		}
	case kit.ToneError:
		icon, badge = "✗", "ERR"
	}

	bw := kit.DrawStatusChip(c, x, rect.Y, endX-x, icon, badge, m.bannerTone, th)
	x += bw + 1

	// Right-aligned dismiss icon.
	if endX-x > 4 {
		c.SetCell(endX-1, rect.Y, '×', st.Foreground(th.TextMuted))
		m.hits.Add(render.HitTarget{
			Rect: layout.Rect{X: endX - 1, Y: rect.Y, W: 1, H: 1},
			Kind: render.HitButton,
			ID:   m.btnID("dismiss_banner"),
		})
		endX -= 2
	}

	if x < endX {
		msgSt := st
		if m.bannerTone == kit.ToneError {
			msgSt = st.Foreground(th.Error)
		} else if m.bannerTone == kit.ToneWarning {
			msgSt = st.Foreground(th.Warning)
		}
		c.DrawTextEllipsis(x, rect.Y, endX-x, m.bannerText, msgSt)
	}
}

func (m *Model) renderFileQueue(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	panelSt := th.PanelStyle()
	c.Fill(rect, ' ', panelSt)
	if rect.H <= 0 || rect.W <= 0 {
		return
	}

	// Sub-header row inside queue.
	listRect := rect
	if rect.H >= 3 {
		sub := fmt.Sprintf("Files (%d) · %d pending", len(m.files), m.pendingCount())
		subSt := panelSt.Foreground(th.TextMuted).Bold(true)
		if m.focus == focusQueue {
			subSt = panelSt.Foreground(th.Accent).Bold(true)
		}
		c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), sub, subSt)
		c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
		listRect = layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
	}

	m.fileList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.files) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderFileQueueRow(rc, itemRect, m.files[idx], selected, hovered, th)
	})
}

func (m *Model) renderFileQueueRow(c *render.Canvas, rect layout.Rect, f appport.ReviewFileSummary, selected, hovered bool, th theme.Theme) {
	rowBG := th.Surface0
	rowSt := th.PanelStyle()
	switch {
	case selected:
		rowBG = th.SurfaceAccent
		rowSt = th.SelectionStyle()
	case hovered:
		rowBG = th.Surface2
		rowSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', rowSt)

	x := rect.X
	endX := rect.X + rect.W
	if selected {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
	} else {
		c.SetCell(x, rect.Y, ' ', rowSt)
	}
	x++
	if x >= endX {
		return
	}

	glyph, statusLbl := statusBadge(f.Status)
	glyphColor := th.Warning
	if statusLbl == "accepted" {
		glyphColor = th.Success
	} else if statusLbl == "rejected" {
		glyphColor = th.Error
	}
	glyphSt := tcell.StyleDefault.Foreground(glyphColor).Background(rowBG).Bold(true)
	x += c.DrawText(x, rect.Y, endX-x, glyph+" ", glyphSt)
	if x >= endX {
		return
	}

	// Reserve right-aligned +added/-removed counters.
	addStr := fmt.Sprintf("+%d", f.Added)
	delStr := fmt.Sprintf("-%d", f.Removed)
	statsW := len(addStr) + 1 + len(delStr)
	rightLimit := endX
	if rightLimit-x > statsW+4 {
		sx := rightLimit - statsW - 1
		c.DrawText(sx, rect.Y, len(addStr), addStr, tcell.StyleDefault.Foreground(th.Success).Background(rowBG))
		c.DrawText(sx+len(addStr)+1, rect.Y, len(delStr), delStr, tcell.StyleDefault.Foreground(th.Error).Background(rowBG))
		rightLimit = sx - 1
	}

	if rightLimit > x {
		nameSt := rowSt
		if selected {
			nameSt = nameSt.Bold(true)
		}
		c.DrawTextEllipsis(x, rect.Y, rightLimit-x, displayPath(f), nameSt)
	}
}

func (m *Model) renderDiffBody(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	if rect.W <= 0 || rect.H <= 0 {
		m.lastDiffRect = layout.Rect{}
		return
	}
	m.lastDiffRect = rect
	if m.activeTab == tabGitHistory && m.gitExt.commitDiffBinary {
		m.renderCenteredMessage(c, rect, th, "Binary file diff cannot be rendered as text.", "")
		return
	}
	if m.activeTab == tabGitChanges && m.gitDiffBinary {
		m.renderCenteredMessage(c, rect, th, "Binary file diff cannot be rendered as text.", "")
		return
	}
	if m.diffView.RowCount() == 0 {
		switch m.activeTab {
		case tabGitChanges:
			if f, ok := m.selectedGitFile(); ok {
				scope := "unstaged"
				if m.effectiveChangesStaged(f) {
					scope = "staged"
				}
				m.renderCenteredMessage(c, rect, th, "No diff hunks for "+formatGitDisplayPath(f), fmt.Sprintf("Scope: %s · press d to toggle scope", scope))
				return
			}
			m.renderCenteredMessage(c, rect, th, "No file selected", "Select a changed file to inspect its diff")
			return
		case tabGitHistory:
			m.renderCenteredMessage(c, rect, th, "No diff content for this file", "")
			return
		case tabGitPRs:
			m.renderCenteredMessage(c, rect, th, "No diff changes in this pull request", "Press d or Esc to return to PR details")
			return
		default:
			f, ok := m.SelectedFile()
			if ok {
				_, lbl := statusBadge(f.Status)
				sub := fmt.Sprintf("%s · %s", displayPath(f), lbl)
				m.renderCenteredMessage(c, rect, th, "No diff hunks for "+displayPath(f), sub)
				return
			}
			m.renderEmptyState(c, rect, th, "")
			return
		}
	}
	switch m.activeTab {
	case tabReview:
		m.diffView.ShowHunkActions = true
		m.diffView.HunkActionButtons = nil
	case tabGitChanges:
		m.diffView.ShowHunkActions = (m.gitAdv() != nil)
		if m.diffView.ShowHunkActions {
			if f, ok := m.selectedGitFile(); ok && m.effectiveChangesStaged(f) {
				m.diffView.HunkActionButtons = []kit.DiffHunkButtonSpec{
					{Label: "S:Unstage", Action: "unstage_hunk", Tone: kit.ToneWarning},
				}
			} else {
				m.diffView.HunkActionButtons = []kit.DiffHunkButtonSpec{
					{Label: "S:Stage", Action: "stage_hunk", Tone: kit.ToneSuccess},
				}
			}
		} else {
			m.diffView.HunkActionButtons = nil
		}
	default:
		m.diffView.ShowHunkActions = false
		m.diffView.HunkActionButtons = nil
	}
	m.diffView.Render(c, m.hits, rect, th)
}

func (m *Model) renderEmptyState(c *render.Canvas, rect layout.Rect, th theme.Theme, detail string) {
	if m.loading && !m.hasLoaded {
		m.renderCenteredMessage(c, rect, th, "Loading workspace reviews…", "")
		return
	}
	sub := detail
	if sub == "" {
		sub = "Modified files will appear here automatically."
	}
	m.renderCenteredMessage(c, rect, th, "All changes reviewed ✓", sub)
}

func (m *Model) renderCenteredMessage(c *render.Canvas, rect layout.Rect, th theme.Theme, title, subtitle string) {
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	titleSt := th.SuccessStyle().Bold(true)
	if !strings.Contains(title, "✓") {
		titleSt = th.SecondaryStyle().Bold(true)
	}
	subSt := th.MutedStyle()

	midY := rect.Y + rect.H/2
	if subtitle != "" && rect.H >= 3 {
		midY--
	}

	tw := render.MeasureWidth(title)
	tx := rect.X + max(0, (rect.W-min(tw, rect.W))/2)
	c.DrawTextEllipsis(tx, midY, rect.W, title, titleSt)

	if subtitle != "" && midY+1 < rect.Y+rect.H {
		sw := render.MeasureWidth(subtitle)
		sx := rect.X + max(0, (rect.W-min(sw, rect.W))/2)
		c.DrawTextEllipsis(sx, midY+1, rect.W, subtitle, subSt)
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (m *Model) renderIssuesBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}
	bw := kit.DrawStatusChip(c, x, rect.Y, endX-x, "⚠", fmt.Sprintf("%d EXCLUDED", len(m.snapshot.Issues)), kit.ToneWarning, th)
	x += bw + 1
	rx := m.drawHeaderButton(c, endX, x, rect.Y, "g:Retry", kit.ToneAccent, false, m.btnID("retry_issues"), th, ctx)
	if rx > x+2 {
		iss := m.snapshot.Issues[0]
		txt := iss.Reason
		if iss.Path != "" {
			txt = iss.Path + ": " + iss.Reason
		}
		c.DrawTextEllipsis(x, rect.Y, rx-x-1, txt, st.Foreground(th.Warning))
	}
}

func (m *Model) renderMergeInProgressBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}
	bw := kit.DrawStatusChip(c, x, rect.Y, endX-x, "⚠", "MERGE IN PROGRESS", kit.ToneError, th)
	x += bw + 1
	rx := m.drawHeaderButton(c, endX, x, rect.Y, "A:Abort Merge", kit.ToneError, false, m.btnID("git_abort_merge"), th, ctx)
	if rx > x+2 {
		c.DrawTextEllipsis(x, rect.Y, rx-x-1, "Resolve conflicts or abort merge", st.Foreground(th.Warning))
	}
}
