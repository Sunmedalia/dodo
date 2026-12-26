package inbox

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

// View renders the shared Inbox pane (filter bar, optional search/notice bar,
// responsive message list + detail preview, and compose/confirm overlays).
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

	y := bounds.Y
	remH := bounds.H

	// Row 0: filter tabs + quick action buttons.
	m.renderTopBar(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx)
	y++
	remH--
	if remH <= 0 {
		return
	}

	if remH >= 4 {
		canvas.DrawHLine(bounds.X, y, bounds.W, '─', th.RuleStyle())
		y++
		remH--
	}

	if (m.searchEditing || m.searchQuery != "") && remH >= 2 {
		m.renderSearchBar(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx.Focused)
		y++
		remH--
	}

	if m.noticeText != "" && remH >= 2 {
		m.renderNoticeBar(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th)
		y++
		remH--
	}

	body := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: remH}
	if m.isNarrow(body.W) {
		m.leftRect = body
		m.rightRect = body
		if m.narrowDetail {
			m.renderDetail(canvas, body, th, ctx, true)
		} else {
			m.renderList(canvas, body, th, ctx)
		}
	} else {
		leftW := max(26, min(44, body.W*40/100))
		if leftW > body.W-20 {
			leftW = max(18, body.W/2)
		}
		m.leftRect = layout.Rect{X: body.X, Y: body.Y, W: leftW, H: body.H}
		divX := body.X + leftW
		m.rightRect = layout.Rect{X: divX + 1, Y: body.Y, W: body.W - leftW - 1, H: body.H}
		m.renderList(canvas, m.leftRect, th, ctx)
		canvas.DrawVLine(divX, body.Y, body.H, '│', th.DividerStyle(false))
		m.renderDetail(canvas, m.rightRect, th, ctx, false)
	}

	if m.composeModal != nil {
		m.composeModal.Render(canvas, m.hits, th)
	}
	if m.confirmModal != nil {
		m.confirmModal.Render(canvas, m.hits, th)
	}
}

func (m *Model) renderTopBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	leftX := rect.X + 1
	rightEdge := rect.X + rect.W - 1
	if rightEdge <= leftX {
		return
	}

	// Right action buttons.
	rightEdge = m.drawBtn(c, rightEdge, leftX, rect.Y, "n:New", kit.ToneAccent, false, m.btnID("new"), th, ctx)
	if m.unread > 0 {
		rightEdge = m.drawBtn(c, rightEdge-1, leftX, rect.Y, "A:ReadAll", kit.ToneSuccess, false, m.btnID("ack_all"), th, ctx)
	}

	// Left filter category chips.
	x := leftX
	for _, fc := range filterCategories {
		if x >= rightEdge-2 {
			break
		}
		label := fc.label
		if fc.cat == catUnread && m.unread > 0 {
			label = fmt.Sprintf("Unread(%d)", m.unread)
		}
		active := m.category == fc.cat
		w := kit.MeasureButton(label)
		if x+w > rightEdge {
			break
		}
		btnRect := layout.Rect{X: x, Y: rect.Y, W: w, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		drawn := kit.DrawButton(c, m.hits, x, rect.Y, w, kit.ButtonSpec{
			ID:      fmt.Sprintf("%s:cat:%d", m.paneUID, fc.cat),
			Label:   label,
			Tone:    kit.ToneAccent,
			Active:  active,
			Hovered: hovered,
			Data:    fc.cat,
		}, th)
		x += drawn + 1
	}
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
	x += kit.DrawStatusChip(c, x, rect.Y, endX-x, "/", "SEARCH", kit.ToneAccent, th) + 1
	val := m.searchQuery
	if m.searchEditing {
		val = string(m.searchRunes)
	}
	avail := endX - x
	if avail <= 0 {
		return
	}
	if val == "" {
		c.DrawTextEllipsis(x, rect.Y, avail, "Filter inbox messages…", st.Foreground(th.TextMuted))
		if m.searchEditing && focused {
			c.SetIMEAnchor(x, rect.Y)
		}
		return
	}
	c.DrawTextEllipsis(x, rect.Y, avail, val, st)
	if m.searchEditing && focused {
		curCol := render.MeasureWidth(string(m.searchRunes[:m.searchCursor]))
		c.SetIMEAnchor(x+min(curCol, avail-1), rect.Y)
	}
}

func (m *Model) renderNoticeBar(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)
	kit.DrawStatusChip(c, rect.X+1, rect.Y, max(1, rect.W-2), "●", m.noticeText, m.noticeTone, th)
}

func (m *Model) renderList(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	if len(m.filtered) == 0 {
		msg := "Inbox is empty"
		if m.loading && !m.hasLoaded {
			msg = "Loading inbox…"
		} else if m.searchQuery != "" {
			msg = fmt.Sprintf("No messages matching %q", m.searchQuery)
		}
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), msg, th.MutedStyle())
		return
	}
	m.list.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.filtered) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderListRow(rc, itemRect, m.filtered[idx], selected, hovered, th)
	})
}

func (m *Model) renderListRow(c *render.Canvas, rect layout.Rect, msg appport.InboxMessage, selected, hovered bool, th theme.Theme) {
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

	// Unread indicator dot.
	if x < endX {
		if isUnreadMessage(msg) {
			c.DrawText(x, rect.Y, 2, "● ", tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		} else {
			c.DrawText(x, rect.Y, 2, "  ", rowSt)
		}
		x += 2
	}

	// Right-aligned age.
	age := formatAge(msg.Timestamp)
	if age != "" && endX-x > len(age)+6 {
		ax := endX - len(age) - 1
		c.DrawText(ax, rect.Y, len(age), age, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
		endX = ax - 1
	}

	if x >= endX {
		return
	}

	sender := strings.TrimSpace(msg.From)
	if sender == "" {
		sender = "system"
	}
	title := strings.TrimSpace(msg.Title)
	if title == "" {
		title = strings.TrimSpace(strings.Split(msg.Body, "\n")[0])
	}
	label := sender
	if title != "" {
		label += " · " + title
	}
	st := rowSt
	if isUnreadMessage(msg) {
		st = st.Bold(true)
	}
	c.DrawTextEllipsis(x, rect.Y, endX-x, label, st)
}

func (m *Model) renderDetail(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context, narrow bool) {
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	cur, ok := m.selectedMessage()
	if !ok {
		c.DrawTextEllipsis(rect.X+2, rect.Y+rect.H/2, max(1, rect.W-4), "Select a message to inspect · Press n to compose", th.MutedStyle())
		return
	}

	y := rect.Y
	endY := rect.Y + rect.H

	// Detail action bar.
	barRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
	c.Fill(barRect, ' ', th.PanelStyle())
	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	if narrow {
		bw := kit.DrawButton(c, m.hits, lx, y, max(1, rx-lx), kit.ButtonSpec{ID: m.btnID("back"), Label: "← List", Tone: kit.ToneNeutral}, th)
		lx += bw + 1
	}
	rx = m.drawBtn(c, rx, lx, y, "d:Del", kit.ToneError, false, m.btnID("delete"), th, ctx)
	ackLbl := "a:Read"
	if !isUnreadMessage(cur) {
		ackLbl = "a:Unread"
	}
	rx = m.drawBtn(c, rx-1, lx, y, ackLbl, kit.ToneNeutral, false, m.btnID("ack_one"), th, ctx)
	rx = m.drawBtn(c, rx-1, lx, y, "r:Reply", kit.ToneAccent, false, m.btnID("reply"), th, ctx)
	if cur.PaneRef != "" || cur.FilePath != "" {
		rx = m.drawBtn(c, rx-1, lx, y, "o:Jump", kit.ToneInfo, false, m.btnID("jump"), th, ctx)
	}
	if d := m.deliveries[cur.ID]; d != nil && d.State != "delivered" && d.State != "" {
		rx = m.drawBtn(c, rx-1, lx, y, "R:Retry", kit.ToneWarning, false, m.btnID("retry"), th, ctx)
	}
	hdr := cur.Title
	if hdr == "" {
		hdr = "(no subject)"
	}
	if cur.Code != "" {
		hdr = cur.Code + " · " + hdr
	}
	if rx-lx > 4 {
		c.DrawTextEllipsis(lx, y, rx-lx-1, hdr, th.PanelStyle().Bold(true))
	}
	y++
	if y >= endY {
		return
	}

	// Metadata lines.
	meta := fmt.Sprintf("From: %s", cur.From)
	if cur.To != "" {
		meta += " → " + cur.To
	}
	if cur.Kind != "" {
		meta += "  [" + cur.Kind + "]"
	}
	if cur.PaneRef != "" {
		meta += "  pane:" + cur.PaneRef
	}
	c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), meta, th.SecondaryStyle())
	y++
	if y >= endY {
		return
	}

	if cur.ReplyToCode != "" || cur.SupersedesCode != "" || cur.SupersededByCode != "" || cur.Expired {
		var threadParts []string
		if cur.ReplyToCode != "" {
			threadParts = append(threadParts, "reply-to:"+cur.ReplyToCode)
		}
		if cur.SupersedesCode != "" {
			threadParts = append(threadParts, "supersedes:"+cur.SupersedesCode)
		}
		if cur.SupersededByCode != "" {
			threadParts = append(threadParts, "superseded-by:"+cur.SupersededByCode)
		}
		if cur.Expired {
			threadParts = append(threadParts, "EXPIRED "+cur.ExpiredReason)
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), strings.Join(threadParts, " · "), th.WarningStyle())
		y++
	}
	if d := m.deliveries[cur.ID]; d != nil && y < endY {
		dLine := fmt.Sprintf("Delivery: %s (attempts=%d)", d.State, d.Attempts)
		if d.LastError != "" {
			dLine += " · " + d.LastError
		}
		st := th.MutedStyle()
		if d.LastError != "" {
			st = th.ErrorStyle()
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), dLine, st)
		y++
	}
	if y < endY {
		c.DrawHLine(rect.X, y, rect.W, '─', th.RuleStyle())
		y++
	}
	if y >= endY {
		return
	}

	// Scrollable wrapped body.
	bodyH := endY - y
	bodyW := max(1, rect.W-3)
	bodyText := strings.TrimSpace(cur.Body)
	if bodyText == "" {
		bodyText = "(empty message)"
	}
	lines := render.WrapText(bodyText, bodyW)
	maxOff := max(0, len(lines)-bodyH)
	if m.detailScroll > maxOff {
		m.detailScroll = maxOff
	}
	if m.detailScroll < 0 {
		m.detailScroll = 0
	}
	for row := 0; row < bodyH; row++ {
		idx := m.detailScroll + row
		if idx >= len(lines) {
			break
		}
		c.DrawTextEllipsis(rect.X+1, y+row, bodyW, lines[idx], th.BaseStyle())
	}
	if len(lines) > bodyH && rect.W > 2 {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: y, W: 1, H: bodyH}
		c.DrawScrollbar(sbRect, len(lines), bodyH, m.detailScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0), tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0))
	}
}

func (m *Model) drawBtn(c *render.Canvas, rightEdge, minX, y int, label string, tone kit.BadgeTone, active bool, id string, th theme.Theme, ctx pane.Context) int {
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
