package files

import (
	"fmt"
	"path"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// View renders the responsive workspace Files Explorer (left tree/search +
// right syntax-highlighted CodeView when width >= 80, or clean single-column
// tree/preview toggle when narrow).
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

	if m.isNarrow(bounds.W) {
		m.leftRect = bounds
		m.rightRect = bounds
		if m.narrowPreview {
			m.renderPreviewColumn(canvas, bounds, th, ctx, true)
			return
		}
		m.renderLeftColumn(canvas, bounds, th, ctx)
		return
	}

	leftW := clampInt(bounds.W*32/100, 24, 42)
	if leftW > bounds.W-20 {
		leftW = max(18, bounds.W/3)
	}
	m.leftRect = layout.Rect{X: bounds.X, Y: bounds.Y, W: leftW, H: bounds.H}
	divX := bounds.X + leftW
	m.rightRect = layout.Rect{X: divX + 1, Y: bounds.Y, W: bounds.W - leftW - 1, H: bounds.H}

	m.renderLeftColumn(canvas, m.leftRect, th, ctx)
	canvas.DrawVLine(divX, bounds.Y, bounds.H, '│', th.DividerStyle(false))
	m.renderPreviewColumn(canvas, m.rightRect, th, ctx, false)
}

func (m *Model) renderLeftColumn(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	panelSt := th.PanelStyle()
	c.Fill(rect, ' ', panelSt)
	if rect.W <= 0 || rect.H <= 0 {
		return
	}

	curY := rect.Y
	remH := rect.H

	// Row 0: left column header with quick Filter / Search buttons.
	m.renderLeftHeader(c, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th, ctx)
	curY++
	remH--
	if remH <= 0 {
		return
	}

	// Optional inline Filter or Ripgrep Search input row.
	if (m.inputMode == inputFilter || m.inputMode == inputSearch || m.filterQuery != "" || m.showingSearch) && remH >= 2 {
		m.renderInputBar(c, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th, ctx.Focused)
		curY++
		remH--
	}

	// Subtle divider below header/input.
	if remH >= 2 {
		c.DrawHLine(rect.X, curY, rect.W, '─', th.RuleStyle())
		curY++
		remH--
	}

	// In narrow tree/search mode (no preview column), surface inline notices here.
	if m.isNarrow(rect.W) && !m.narrowPreview && m.noticeText != "" && remH >= 2 {
		m.renderNoticeRow(c, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th)
		curY++
		remH--
	}

	// Optional tree truncation indicator footer.
	showTruncFooter := !m.showingSearch && m.tree.Truncated && remH >= 3
	if showTruncFooter {
		remH--
	}

	listRect := layout.Rect{X: rect.X, Y: curY, W: rect.W, H: remH}
	if m.showingSearch {
		m.renderSearchResults(c, listRect, th, ctx)
		return
	}
	m.renderTreeList(c, listRect, th, ctx)
	if showTruncFooter {
		c.DrawTextEllipsis(rect.X+1, curY+remH, max(1, rect.W-2), "… list truncated (f to filter)", th.PanelStyle().Foreground(th.TextMuted))
	}
}

func (m *Model) renderLeftHeader(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	barSt := th.PanelStyle()
	c.Fill(rect, ' ', barSt)

	leftX := rect.X + 1
	rightEdge := rect.X + rect.W - 1
	if rightEdge <= leftX {
		return
	}

	searchActive := m.showingSearch || m.inputMode == inputSearch
	rightEdge = m.drawButton(c, rightEdge, leftX, rect.Y, "Grep", kit.ToneAccent, searchActive, m.btnID("search"), th, ctx)

	filterActive := m.filterQuery != "" || m.inputMode == inputFilter
	rightEdge = m.drawButton(c, rightEdge-1, leftX, rect.Y, "Filter", kit.ToneInfo, filterActive, m.btnID("filter"), th, ctx)

	title := fmt.Sprintf("Files (%d)", len(m.tree.Entries))
	if m.tree.Truncated && !m.showingSearch {
		title = fmt.Sprintf("Files (%d+)", len(m.tree.Entries))
	}
	if m.showingSearch {
		title = fmt.Sprintf("Hits (%d)", len(m.searchResult.Hits))
	} else if m.loadingTree && !m.hasTree {
		title = "Files…"
	}
	titleSt := barSt.Bold(true)
	if m.focus == focusTree {
		titleSt = titleSt.Foreground(th.Accent)
	}
	if avail := rightEdge - leftX - 1; avail > 0 {
		c.DrawTextEllipsis(leftX, rect.Y, avail, title, titleSt)
	}
}

func (m *Model) renderInputBar(c *render.Canvas, rect layout.Rect, th theme.Theme, focused bool) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}

	var badge string
	var tone kit.BadgeTone
	var value string
	var placeholder string
	editing := m.inputMode != inputNone

	switch {
	case m.inputMode == inputSearch || (m.inputMode == inputNone && m.showingSearch):
		badge = "GREP"
		tone = kit.ToneAccent
		placeholder = "Search workspace…"
		if m.inputMode == inputSearch {
			value = m.input.Value()
		} else {
			value = m.searchQuery
		}
	default:
		badge = "FILTER"
		tone = kit.ToneInfo
		placeholder = "Filter files…"
		if m.inputMode == inputFilter {
			value = m.input.Value()
		} else {
			value = m.filterQuery
		}
	}

	bw := kit.DrawStatusChip(c, x, rect.Y, endX-x, "/", badge, tone, th)
	x += bw + 1

	if m.showingSearch && !editing && endX-x > 3 {
		c.SetCell(endX-1, rect.Y, '×', st.Foreground(th.TextMuted))
		m.hits.Add(render.HitTarget{
			Rect: layout.Rect{X: endX - 1, Y: rect.Y, W: 1, H: 1},
			Kind: render.HitButton,
			ID:   m.btnID("clear_search"),
		})
		endX -= 2
	}

	avail := endX - x
	if avail <= 0 {
		return
	}
	if value == "" {
		c.DrawTextEllipsis(x, rect.Y, avail, placeholder, st.Foreground(th.TextMuted))
		if editing && focused {
			c.SetIMEAnchor(x, rect.Y)
		}
		return
	}
	c.DrawTextEllipsis(x, rect.Y, avail, value, st)
	if editing && focused {
		cursorCol := render.MeasureWidth(string(m.input.Runes()[:m.input.Cursor()]))
		c.SetIMEAnchor(x+min(cursorCol, avail-1), rect.Y)
	}
}

func (m *Model) renderTreeList(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	if len(m.tree.Entries) == 0 {
		msg := "No files in workspace"
		if m.loadingTree && !m.hasTree {
			msg = "Loading file tree…"
		} else if m.filterQuery != "" {
			msg = fmt.Sprintf("No files match %q", m.filterQuery)
		}
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), msg, th.PanelStyle().Foreground(th.TextMuted))
		return
	}

	m.treeList.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.tree.Entries) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderTreeRow(rc, itemRect, m.tree.Entries[idx], selected, hovered, th)
	})
}

func (m *Model) renderTreeRow(c *render.Canvas, rect layout.Rect, ent appport.FilesTreeEntry, selected, hovered bool, th theme.Theme) {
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

	indentCols := min(ent.Depth, 8) * 2
	if indentCols > 0 && x+indentCols < endX-2 {
		x += indentCols
	}

	glyph, iconColor := entryIcon(ent, m.isDirExpanded(ent), th)
	iconSt := tcell.StyleDefault.Foreground(iconColor).Background(rowBG)
	if ent.Dir {
		iconSt = iconSt.Bold(true)
	}
	x += c.DrawText(x, rect.Y, endX-x, glyph+" ", iconSt)
	if x >= endX {
		return
	}

	nameSt := rowSt
	if ent.Dir && !selected {
		nameSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG).Bold(true)
	}
	label := entryLabel(ent)
	if m.filterQuery != "" && !ent.Dir {
		if rel := strings.TrimSpace(entryKey(ent)); rel != "" && strings.Contains(rel, "/") {
			dir := path.Dir(rel)
			base := path.Base(rel)
			used := c.DrawTextEllipsis(x, rect.Y, endX-x, base, nameSt)
			if x+used+3 < endX && dir != "." && dir != "" {
				pSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
				c.DrawText(x+used, rect.Y, 3, " · ", pSt)
				dirAvail := endX - (x + used + 3)
				c.DrawText(x+used+3, rect.Y, dirAvail, truncateLeftPath(dir, dirAvail), pSt)
			}
			return
		}
	}
	c.DrawTextEllipsis(x, rect.Y, endX-x, label, nameSt)
}

func truncateLeftPath(p string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if render.MeasureWidth(p) <= maxW {
		return p
	}
	if maxW <= 1 {
		return "…"
	}
	r := []rune(p)
	tail := ""
	for i := len(r) - 1; i >= 0; i-- {
		cand := string(r[i:])
		if render.MeasureWidth("…"+cand) > maxW {
			break
		}
		tail = cand
	}
	return "…" + tail
}

func (m *Model) renderSearchResults(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	if len(m.searchResult.Hits) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No workspace matches", th.PanelStyle().Foreground(th.TextMuted))
		return
	}

	m.searchList.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.searchResult.Hits) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderSearchHitRow(rc, itemRect, m.searchResult.Hits[idx], selected, hovered, th)
	})
}

func (m *Model) renderSearchHitRow(c *render.Canvas, rect layout.Rect, h appport.FileSearchHit, selected, hovered bool, th theme.Theme) {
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

	loc := fmt.Sprintf("%s:%d", hitPath(h), h.Line)
	locSt := tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(selected)
	avail := endX - x
	snippet := strings.TrimSpace(h.Text)
	if snippet == "" || avail <= render.MeasureWidth(loc)+3 {
		c.DrawTextEllipsis(x, rect.Y, avail, loc, locSt)
		return
	}
	x += c.DrawText(x, rect.Y, avail, loc, locSt)
	if x+1 < endX {
		c.SetCell(x, rect.Y, ' ', rowSt)
		x++
	}
	if x < endX {
		snipSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
		if selected {
			snipSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG)
		}
		c.DrawTextEllipsis(x, rect.Y, endX-x, snippet, snipSt)
	}
}

func (m *Model) renderPreviewColumn(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context, narrow bool) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	c.Fill(rect, ' ', th.BaseStyle())

	curY := rect.Y
	remH := rect.H

	// Row 0: preview metadata & action bar.
	m.renderPreviewHeader(c, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th, ctx, narrow)
	curY++
	remH--
	if remH <= 0 {
		return
	}

	if remH >= 3 {
		c.DrawHLine(rect.X, curY, rect.W, '─', th.RuleStyle())
		curY++
		remH--
	}

	// Optional inline in-file Find bar.
	if (m.inputMode == inputPreviewSearch || m.previewSearchQuery != "") && remH >= 2 {
		m.renderPreviewSearchBar(c, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th, ctx.Focused)
		curY++
		remH--
	}

	// Optional large/truncated file notice banner.
	if m.previewLoaded && !m.preview.Binary && m.preview.Truncated && remH >= 2 {
		m.renderTruncatedNotice(c, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th)
		curY++
		remH--
	}

	// Optional transient notice banner (e.g. copied path or error).
	if m.noticeText != "" && remH >= 2 {
		m.renderNoticeRow(c, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th)
		curY++
		remH--
	}

	bodyRect := layout.Rect{X: rect.X, Y: curY, W: rect.W, H: remH}
	switch {
	case m.previewErr != "":
		m.renderCenteredPreviewNotice(c, bodyRect, th, "Unable to preview file", m.previewErr, th.ErrorStyle().Bold(true))
	case m.previewLoading && !m.previewLoaded:
		m.renderCenteredPreviewNotice(c, bodyRect, th, "Loading file preview…", "", th.MutedStyle())
	case !m.previewLoaded:
		m.renderCenteredPreviewNotice(c, bodyRect, th, "Select a file to preview", "Press Enter on any file or F to search workspace", th.SecondaryStyle())
	case m.preview.Binary:
		detail := fmt.Sprintf("%s · %s", previewDisplayPath(m.preview), formatBytes(m.preview.Size))
		m.renderCenteredPreviewNotice(c, bodyRect, th, "Binary file — preview unavailable", detail, th.WarningStyle().Bold(true))
	case m.showingRenderedMarkdown():
		m.mdView.Render(c, m.hits, bodyRect, th)
	default:
		m.codeView.Render(c, m.hits, bodyRect, th)
	}
}

func (m *Model) renderPreviewHeader(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context, narrow bool) {
	barSt := th.PanelStyle()
	c.Fill(rect, ' ', barSt)

	leftX := rect.X + 1
	rightEdge := rect.X + rect.W - 1
	if rightEdge <= leftX {
		return
	}

	if narrow {
		bw := min(kit.MeasureButton("← Files"), rightEdge-leftX)
		btnRect := layout.Rect{X: leftX, Y: rect.Y, W: bw, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		drawn := kit.DrawButton(c, m.hits, leftX, rect.Y, rightEdge-leftX, kit.ButtonSpec{
			ID:      m.btnID("back"),
			Label:   "← Files",
			Tone:    kit.ToneNeutral,
			Hovered: hovered,
		}, th)
		if drawn > 0 {
			leftX += drawn + 1
		}
	}

	// Right-aligned preview action buttons & quiet metadata chips.
	if m.previewLoaded {
		rightEdge = m.drawButton(c, rightEdge, leftX, rect.Y, "y:Copy", kit.ToneNeutral, false, m.btnID("copy"), th, ctx)
		if !m.preview.Binary {
			rightEdge = m.drawButton(c, rightEdge-1, leftX, rect.Y, "@Agent", kit.ToneAccent, false, m.btnID("send_agent"), th, ctx)
			if isMarkdownFile(previewDisplayPath(m.preview)) {
				toggleLabel := "Raw ⇄"
				if m.markdownRaw {
					toggleLabel = "Preview ⇄"
				}
				rightEdge = m.drawButton(c, rightEdge-1, leftX, rect.Y, toggleLabel, kit.ToneInfo, !m.markdownRaw, m.btnID("md_toggle"), th, ctx)
			}
		}
		if m.preview.Binary {
			rightEdge = m.drawStaticChip(c, rightEdge-1, leftX, rect.Y, "BINARY", kit.ToneWarning, th)
		} else {
			if m.preview.Truncated {
				rightEdge = m.drawStaticChip(c, rightEdge-1, leftX, rect.Y, "TRUNCATED", kit.ToneWarning, th)
			}
			if !m.showingRenderedMarkdown() {
				if s, e, ok := m.codeView.SelectedRange(); ok {
					selLbl := fmt.Sprintf("L%d", s)
					if e > s {
						selLbl = fmt.Sprintf("L%d-%d", s, e)
					}
					rightEdge = m.drawStaticChip(c, rightEdge-1, leftX, rect.Y, selLbl, kit.ToneAccent, th)
				}
				if m.codeView.WrapLines {
					rightEdge = m.drawStaticChip(c, rightEdge-1, leftX, rect.Y, "WRAP", kit.ToneInfo, th)
				} else if m.codeView.ScrollX > 0 {
					rightEdge = m.drawStaticChip(c, rightEdge-1, leftX, rect.Y, fmt.Sprintf("+%d", m.codeView.ScrollX), kit.ToneInfo, th)
				}
			}
		}
		if m.preview.Language != "" {
			rightEdge = m.drawStaticChip(c, rightEdge-1, leftX, rect.Y, m.preview.Language, kit.ToneInfo, th)
		}
	}

	avail := rightEdge - leftX - 1
	if avail <= 0 {
		return
	}
	if !m.previewLoaded {
		c.DrawTextEllipsis(leftX, rect.Y, avail, "Preview", barSt.Foreground(th.TextMuted))
		return
	}

	label := previewDisplayPath(m.preview)
	if m.previewJumpLine > 0 {
		label = fmt.Sprintf("%s:%d", label, m.previewJumpLine)
	}
	if m.preview.TotalLines > 0 {
		label = fmt.Sprintf("%s (%d lines)", label, m.preview.TotalLines)
	}
	titleSt := barSt.Bold(true)
	if !narrow && m.focus == focusPreview {
		titleSt = titleSt.Foreground(th.Accent)
	}
	drawnW := c.DrawTextEllipsis(leftX, rect.Y, avail, label, titleSt)
	if drawnW > 0 {
		m.hits.Add(render.HitTarget{
			Rect: layout.Rect{X: leftX, Y: rect.Y, W: drawnW, H: 1},
			Kind: render.HitButton,
			ID:   m.btnID("copy"),
		})
	}
}

func (m *Model) renderPreviewSearchBar(c *render.Canvas, rect layout.Rect, th theme.Theme, focused bool) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}

	bw := kit.DrawStatusChip(c, x, rect.Y, endX-x, "/", "FIND", kit.ToneAccent, th)
	x += bw + 1

	editing := m.inputMode == inputPreviewSearch
	if !editing && endX-x > 3 {
		c.SetCell(endX-1, rect.Y, '×', st.Foreground(th.TextMuted))
		m.hits.Add(render.HitTarget{
			Rect: layout.Rect{X: endX - 1, Y: rect.Y, W: 1, H: 1},
			Kind: render.HitButton,
			ID:   m.btnID("clear_preview_search"),
		})
		endX -= 2
	}

	val := m.previewSearchQuery
	if editing {
		val = m.input.Value()
	}

	stat := ""
	if val != "" {
		matchCount := m.codeView.MatchCount()
		activeIdx := m.codeView.ActiveMatchIndex()
		if m.showingRenderedMarkdown() {
			matchCount = m.mdView.MatchCount()
			activeIdx = m.mdView.ActiveMatchIndex()
		}
		if matchCount > 0 {
			stat = fmt.Sprintf(" %d/%d", activeIdx+1, matchCount)
		} else {
			stat = " 0/0"
		}
	}
	statW := render.MeasureWidth(stat)
	if statW > 0 && endX-x > statW+4 {
		c.DrawText(endX-statW, rect.Y, statW, stat, st.Foreground(th.TextMuted))
		endX -= statW + 1
	}

	avail := endX - x
	if avail <= 0 {
		return
	}
	if val == "" {
		c.DrawTextEllipsis(x, rect.Y, avail, "Find in file…", st.Foreground(th.TextMuted))
		if editing && focused {
			c.SetIMEAnchor(x, rect.Y)
		}
		return
	}
	c.DrawTextEllipsis(x, rect.Y, avail, val, st)
	if editing && focused {
		cursorCol := render.MeasureWidth(string(m.input.Runes()[:m.input.Cursor()]))
		c.SetIMEAnchor(x+min(cursorCol, avail-1), rect.Y)
	}
}

func (m *Model) renderTruncatedNotice(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}
	bw := kit.DrawStatusChip(c, x, rect.Y, endX-x, "⚠", "LARGE FILE", kit.ToneWarning, th)
	x += bw + 1
	if x < endX {
		start := max(1, m.preview.StartLine)
		end := start + max(0, len(m.preview.Lines)-1)
		var msg string
		switch {
		case m.preview.Size > defaultPreviewMaxBytes && start == 1 && len(m.preview.Lines) >= m.preview.TotalLines:
			msg = fmt.Sprintf("Preview truncated at %s (%d lines loaded · %s file)", formatBytes(defaultPreviewMaxBytes), len(m.preview.Lines), formatBytes(m.preview.Size))
		case start > 1 || len(m.preview.Lines) < m.preview.TotalLines:
			msg = fmt.Sprintf("Preview truncated (L%d-%d of %d+ lines · %s)", start, end, m.preview.TotalLines, formatBytes(m.preview.Size))
		default:
			msg = fmt.Sprintf("Preview truncated (%d lines loaded · %s)", len(m.preview.Lines), formatBytes(m.preview.Size))
		}
		c.DrawTextEllipsis(x, rect.Y, endX-x, msg, st.Foreground(th.Warning))
	}
}

func (m *Model) renderNoticeRow(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}
	icon := "●"
	if m.noticeTone == kit.ToneSuccess {
		icon = "✓"
	} else if m.noticeTone == kit.ToneWarning {
		icon = "⚠"
	} else if m.noticeTone == kit.ToneError {
		icon = "✗"
	}
	kit.DrawStatusChip(c, x, rect.Y, endX-x, icon, m.noticeText, m.noticeTone, th)
}

func (m *Model) renderCenteredPreviewNotice(c *render.Canvas, rect layout.Rect, th theme.Theme, title, subtitle string, titleSt tcell.Style) {
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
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
		c.DrawTextEllipsis(sx, midY+1, rect.W, subtitle, th.MutedStyle())
	}
}

func (m *Model) drawButton(c *render.Canvas, rightEdge, minX, y int, label string, tone kit.BadgeTone, active bool, id string, th theme.Theme, ctx pane.Context) int {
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

func (m *Model) drawStaticChip(c *render.Canvas, rightEdge, minX, y int, label string, tone kit.BadgeTone, th theme.Theme) int {
	tag := "[" + label + "]"
	w := render.MeasureWidth(tag)
	if w <= 0 || rightEdge-w < minX {
		return rightEdge
	}
	x := rightEdge - w
	st := th.MutedStyle()
	if tone == kit.ToneWarning || tone == kit.ToneError {
		st = th.StatusChipStyle(kit.ToneColor(tone, th))
	}
	c.DrawText(x, y, w, tag, st)
	return x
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
