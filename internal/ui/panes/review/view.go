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

	// Row 0: compact header toolbar.
	m.renderHeader(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th)
	curY++
	remH--
	if remH <= 0 {
		return
	}

	// Optional 1-row inline search bar.
	if (m.searchEditing || m.searchQuery != "") && remH >= 2 {
		m.renderSearchBar(canvas, layout.Rect{X: bounds.X, Y: curY, W: bounds.W, H: 1}, th, ctx.Focused)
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
	if len(m.files) == 0 {
		m.renderEmptyState(canvas, bodyRect, th, "")
		return
	}

	if m.isQueueVisible(bodyRect.W) {
		queueW := clampInt(bodyRect.W*28/100, 24, 36)
		if queueW > bodyRect.W-16 {
			queueW = max(16, bodyRect.W/3)
		}
		queueRect := layout.Rect{X: bodyRect.X, Y: bodyRect.Y, W: queueW, H: bodyRect.H}
		divX := bodyRect.X + queueW
		diffRect := layout.Rect{X: divX + 1, Y: bodyRect.Y, W: bodyRect.W - queueW - 1, H: bodyRect.H}

		m.renderFileQueue(canvas, queueRect, th)
		canvas.DrawVLine(divX, bodyRect.Y, bodyRect.H, '│', th.DividerStyle(false))
		m.renderDiffBody(canvas, diffRect, th)
		return
	}

	m.renderDiffBody(canvas, bodyRect, th)
}

func (m *Model) renderHeader(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	barSt := th.PanelStyle()
	c.Fill(rect, ' ', barSt)

	leftX := rect.X + 1
	rightEdge := rect.X + rect.W - 1
	if rightEdge <= leftX {
		return
	}

	// Right-aligned interactive control pills.
	modeLabel := "UNIFIED"
	modeTone := kit.ToneNeutral
	if m.diffView.Mode == kit.DiffModeSplit {
		modeLabel = "SPLIT"
		modeTone = kit.ToneAccent
	}
	rightEdge = m.drawHeaderButton(c, rightEdge, leftX, rect.Y, modeLabel, modeTone, m.btnID("mode"), th)

	if len(m.files) > 0 && rightEdge-leftX >= 20 {
		qLabel := "FILES"
		qTone := kit.ToneNeutral
		if m.isQueueVisible(rect.W) {
			qTone = kit.ToneInfo
		}
		rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, qLabel, qTone, m.btnID("queue"), th)
	}
	if _, ok := m.SelectedFile(); ok && rightEdge-leftX >= 42 {
		rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "[e] Ctx", kit.ToneNeutral, m.btnID("expand"), th)
		rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "[r] Rej", kit.ToneError, m.btnID("reject_file"), th)
		rightEdge = m.drawHeaderButton(c, rightEdge-1, leftX, rect.Y, "[a] Acc", kit.ToneSuccess, m.btnID("accept_file"), th)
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
	used := kit.DrawBadge(c, leftX, rect.Y, avail, glyph+" "+statusLbl, statusTone, th)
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
	id string,
	th theme.Theme,
) int {
	w := kit.MeasureBadge(label)
	if w <= 0 || rightEdge-w < minX {
		return rightEdge
	}
	x := rightEdge - w
	drawn := kit.DrawBadge(c, x, y, w, label, tone, th)
	if drawn > 0 {
		m.hits.Add(render.HitTarget{
			Rect: layout.Rect{X: x, Y: y, W: drawn, H: 1},
			Kind: render.HitButton,
			ID:   id,
		})
	}
	return x
}

func (m *Model) renderSearchBar(c *render.Canvas, rect layout.Rect, th theme.Theme, focused bool) {
	st := th.ElevatedStyle()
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
	st := th.ElevatedStyle()
	c.Fill(rect, ' ', st)

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}

	badge := "INFO"
	switch m.bannerTone {
	case kit.ToneSuccess:
		badge = "OK"
	case kit.ToneWarning:
		badge = "STALE"
		if !m.bannerStale {
			badge = "WARN"
		}
	case kit.ToneError:
		badge = "ERR"
	}

	bw := kit.DrawBadge(c, x, rect.Y, endX-x, badge, m.bannerTone, th)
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

func (m *Model) renderFileQueue(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	panelSt := th.PanelStyle()
	c.Fill(rect, ' ', panelSt)
	if rect.H <= 0 || rect.W <= 0 {
		return
	}

	// Sub-header row inside queue.
	listRect := rect
	if rect.H >= 3 {
		sub := fmt.Sprintf("Files (%d) · %d pending", len(m.files), m.pendingCount())
		c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), sub, panelSt.Foreground(th.TextMuted).Bold(true))
		c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface1))
		listRect = layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
	}

	m.fileList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.files) {
			return
		}
		m.renderFileQueueRow(rc, itemRect, m.files[idx], selected, th)
	})
}

func (m *Model) renderFileQueueRow(c *render.Canvas, rect layout.Rect, f appport.ReviewFileSummary, selected bool, th theme.Theme) {
	rowBG := th.Surface1
	rowSt := th.PanelStyle()
	if selected {
		rowBG = th.SurfaceAccent
		rowSt = th.SelectionStyle()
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
		return
	}
	if m.diffView.RowCount() == 0 {
		f, ok := m.SelectedFile()
		sub := ""
		if ok {
			_, lbl := statusBadge(f.Status)
			sub = fmt.Sprintf("%s · %s", displayPath(f), lbl)
		}
		if m.pendingCount() == 0 {
			m.renderEmptyState(c, rect, th, sub)
		} else {
			m.renderCenteredMessage(c, rect, th, "No diff hunks for "+displayPath(f), sub)
		}
		return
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
