package inbox

import (
	"fmt"
	"sort"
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
	m.detailScrollRect = layout.Rect{}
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
	if len(m.messages) > 0 {
		rightEdge = m.drawBtn(c, rightEdge, leftX, rect.Y, "× Clear", kit.ToneError, false, m.btnID("clear"), th, ctx) - 1
	}
	rightEdge = m.drawBtn(c, rightEdge, leftX, rect.Y, "n:New", kit.ToneAccent, false, m.btnID("new"), th, ctx)
	scopeLbl := "w:This WS"
	if m.allWorkspaces {
		scopeLbl = "w:All WS"
	}
	rightEdge = m.drawBtn(c, rightEdge-1, leftX, rect.Y, scopeLbl, kit.ToneNeutral, !m.allWorkspaces, m.btnID("scope"), th, ctx)
	if m.unread > 0 {
		rightEdge = m.drawBtn(c, rightEdge-1, leftX, rect.Y, "A:ReadAll", kit.ToneSuccess, false, m.btnID("ack_all"), th, ctx)
	}
	if m.truncated {
		truncLbl := fmt.Sprintf("latest %d/%d", len(m.messages), m.total)
		tw := render.MeasureWidth(truncLbl)
		if rightEdge-tw-2 > leftX+18 {
			rightEdge -= tw + 1
			c.DrawText(rightEdge, rect.Y, tw, truncLbl, th.MutedStyle())
		}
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
	countLbl := fmt.Sprintf("%d matches", len(m.filtered))
	if len(m.filtered) == 1 {
		countLbl = "1 match"
	}
	cw := render.MeasureWidth(countLbl)
	if endX-x > cw+10 {
		c.DrawText(endX-cw, rect.Y, cw, countLbl, st.Foreground(th.TextMuted))
		endX -= cw + 2
	}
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
		} else if m.category != catAll {
			msg = "No messages in this filter"
		}
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), msg, th.MutedStyle())
		if rect.H >= 4 && (!m.loading || m.hasLoaded) {
			bx := rect.X + 1
			by := rect.Y + 3
			if m.category != catAll || m.searchQuery != "" {
				w := kit.DrawButton(c, m.hits, bx, by, max(1, rect.W-2), kit.ButtonSpec{
					ID:    m.btnID("show_all"),
					Label: "Show All Messages",
					Tone:  kit.ToneAccent,
				}, th)
				bx += w + 1
			}
			if bx < rect.X+rect.W-4 {
				kit.DrawButton(c, m.hits, bx, by, max(1, rect.X+rect.W-1-bx), kit.ButtonSpec{
					ID:    m.btnID("new"),
					Label: "+ Send a Message",
					Tone:  kit.ToneNeutral,
				}, th)
			}
		}
		return
	}
	rowH := 1
	if rect.H >= 12 && rect.W >= 30 {
		rowH = 2
	}
	m.list.RowHeight = rowH
	m.list.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.filtered) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderListRow(rc, itemRect, m.filtered[idx], selected, hovered, th, ctx)
	})
}

func inboxKindIcon(kind string, ascii bool) (string, kit.BadgeTone) {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch {
	case strings.Contains(k, "perm") || strings.Contains(k, "approval"):
		if ascii {
			return "!", kit.ToneWarning
		}
		return "⚠", kit.ToneWarning
	case strings.Contains(k, "err") || strings.Contains(k, "fail"):
		if ascii {
			return "x", kit.ToneError
		}
		return "✗", kit.ToneError
	case strings.Contains(k, "done") || strings.Contains(k, "complete"):
		if ascii {
			return "+", kit.ToneSuccess
		}
		return "✓", kit.ToneSuccess
	default:
		if ascii {
			return "@", kit.ToneInfo
		}
		return "✉", kit.ToneInfo
	}
}

func (m *Model) renderListRow(c *render.Canvas, rect layout.Rect, msg appport.InboxMessage, selected, hovered bool, th theme.Theme, ctx pane.Context) {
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
		if rect.H > 1 {
			c.SetCell(x, rect.Y+1, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG))
		}
	} else {
		c.SetCell(x, rect.Y, ' ', rowSt)
	}
	x++

	// Kind icon + unread NEW tag.
	unread := isUnreadMessage(msg)
	glyph, tone := inboxKindIcon(msg.Kind, ctx.ASCII)
	if x+2 < endX {
		icSt := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(rowBG).Bold(unread)
		c.DrawText(x, rect.Y, 2, glyph+" ", icSt)
		x += 2
	}

	// Right-aligned age & NEW marker.
	age := formatAge(msg.Timestamp)
	if age != "" && endX-x > len(age)+6 {
		ax := endX - len(age) - 1
		c.DrawText(ax, rect.Y, len(age), age, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
		endX = ax - 1
	}
	if unread && endX-x > 10 {
		nx := endX - 4
		c.DrawText(nx, rect.Y, 3, "NEW", tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		endX = nx - 1
	}

	sender := displayParticipant(msg.From, ctx.UserName)
	route := sender
	if to := strings.TrimSpace(msg.To); to != "" && to != "*" {
		route += " →@" + displayParticipant(to, ctx.UserName)
	}
	if msg.Code != "" && endX-x > render.MeasureWidth(msg.Code)+len(route)+4 {
		route = msg.Code + " " + route
	}
	st := rowSt
	if unread {
		st = st.Bold(true)
	}
	if rect.H == 1 {
		title := strings.TrimSpace(msg.Title)
		if title == "" {
			title = strings.TrimSpace(strings.Split(msg.Body, "\n")[0])
		}
		label := route
		if title != "" {
			label += " · " + title
		}
		if x < endX {
			c.DrawTextEllipsis(x, rect.Y, endX-x, label, st)
		}
		return
	}
	if x < endX {
		c.DrawTextEllipsis(x, rect.Y, endX-x, route, st)
	}
	// Row 2: summary / non-duplicate body preview + metadata tags.
	var metaParts []string
	titleTrim := strings.TrimSpace(msg.Title)
	if titleTrim != "" {
		metaParts = append(metaParts, titleTrim)
	}
	if msg.ReplyToCode != "" {
		metaParts = append(metaParts, "↪ "+msg.ReplyToCode)
	}
	if msg.SupersedesCode != "" {
		metaParts = append(metaParts, "replaces "+msg.SupersedesCode)
	}
	if msg.Event != "" {
		metaParts = append(metaParts, msg.Event)
	}
	if msg.Workspace != "" {
		metaParts = append(metaParts, msg.Workspace)
	}
	if msg.PaneRef != "" {
		metaParts = append(metaParts, "["+msg.PaneRef+"]")
	} else if msg.PaneTag != "" {
		metaParts = append(metaParts, "["+msg.PaneTag+"]")
	}
	if msg.FilePath != "" {
		metaParts = append(metaParts, msg.FilePath)
	}
	if bodyTrim := strings.TrimSpace(msg.Body); bodyTrim != "" && bodyTrim != titleTrim {
		firstLine := strings.TrimSpace(strings.Split(bodyTrim, "\n")[0])
		if firstLine != "" && firstLine != titleTrim {
			metaParts = append(metaParts, firstLine)
		}
	}
	if preview := strings.Join(metaParts, " · "); preview != "" && rect.X+3 < rect.X+rect.W-1 {
		c.DrawTextEllipsis(rect.X+3, rect.Y+1, rect.W-4, preview, tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG))
	}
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
	rx = m.drawBtn(c, rx-1, lx, y, "y:Copy", kit.ToneNeutral, false, m.btnID("copy"), th, ctx)
	ackLbl := "a:Read"
	if !isUnreadMessage(cur) {
		ackLbl = "a:Unread"
	}
	rx = m.drawBtn(c, rx-1, lx, y, ackLbl, kit.ToneNeutral, false, m.btnID("ack_one"), th, ctx)
	rx = m.drawBtn(c, rx-1, lx, y, "r:Reply", kit.ToneAccent, false, m.btnID("reply"), th, ctx)
	if cur.FilePath != "" {
		rx = m.drawBtn(c, rx-1, lx, y, "F:File", kit.ToneInfo, false, m.btnID("open_file"), th, ctx)
	}
	if cur.PaneRef != "" || cur.PaneID > 0 || cur.PaneTag != "" || cur.FilePath != "" {
		rx = m.drawBtn(c, rx-1, lx, y, "o:Jump", kit.ToneInfo, false, m.btnID("jump"), th, ctx)
	}
	if m.canRetryDelivery(cur.ID) {
		rx = m.drawBtn(c, rx-1, lx, y, "R:Retry", kit.ToneWarning, false, m.btnID("retry"), th, ctx)
	}
	if len(m.filtered) > 1 {
		rx = m.drawBtn(c, rx-1, lx, y, "Next ›", kit.ToneNeutral, false, m.btnID("next"), th, ctx)
		rx = m.drawBtn(c, rx-1, lx, y, "‹ Prev", kit.ToneNeutral, false, m.btnID("prev"), th, ctx)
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

	// Metadata line 1: route, kind, event, timestamp.
	fromDisp := displayParticipant(cur.From, ctx.UserName)
	toDisp := "all (broadcast)"
	if cur.To != "" && cur.To != "*" {
		toDisp = displayParticipant(cur.To, ctx.UserName)
	}
	meta := fmt.Sprintf("From: %s → %s", fromDisp, toDisp)
	if cur.Kind != "" {
		meta += "  [" + cur.Kind + "]"
	}
	if cur.Event != "" {
		meta += "  ev:" + cur.Event
	}
	if !cur.Timestamp.IsZero() {
		meta += "  " + cur.Timestamp.Local().Format("2006-01-02 15:04:05")
	}
	c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), meta, th.SecondaryStyle())
	y++
	if y >= endY {
		return
	}

	// Metadata line 2: workspace, pane, file, sorted read receipts.
	var meta2 []string
	if cur.Workspace != "" {
		meta2 = append(meta2, "ws:"+cur.Workspace)
	}
	if cur.PaneRef != "" {
		meta2 = append(meta2, "pane:"+cur.PaneRef)
	} else if cur.PaneTag != "" {
		meta2 = append(meta2, "pane:"+cur.PaneTag)
	}
	if cur.FilePath != "" {
		meta2 = append(meta2, "file:"+cur.FilePath)
	}
	if len(cur.ReadBy) > 0 {
		readers := make([]string, 0, len(cur.ReadBy))
		for r := range cur.ReadBy {
			readers = append(readers, displayParticipant(r, ctx.UserName))
		}
		sort.Strings(readers)
		meta2 = append(meta2, "Read by: "+strings.Join(readers, ", "))
	}
	if len(meta2) > 0 && y < endY {
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), strings.Join(meta2, " · "), th.MutedStyle())
		y++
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

	// Scrollable wrapped title + body (deduplicating when Body == Title).
	bodyH := endY - y
	bodyW := max(1, rect.W-3)
	titleStr := strings.TrimSpace(cur.Title)
	bodyText := strings.TrimSpace(cur.Body)
	var lines []string
	titleLines := 0
	if titleStr != "" {
		wrappedTitle := render.WrapText(titleStr, bodyW)
		lines = append(lines, wrappedTitle...)
		titleLines = len(wrappedTitle)
	}
	if bodyText != "" && bodyText != titleStr {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, render.WrapText(bodyText, bodyW)...)
	} else if len(lines) == 0 {
		lines = append(lines, "(empty message)")
	}
	m.detailTotalLines = len(lines)
	m.detailViewH = bodyH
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
		st := th.BaseStyle()
		if idx < titleLines {
			st = st.Bold(true)
		}
		c.DrawTextEllipsis(rect.X+1, y+row, bodyW, lines[idx], st)
	}
	if len(lines) > bodyH && rect.W > 2 {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: y, W: 1, H: bodyH}
		m.detailScrollRect = sbRect
		c.DrawScrollbar(sbRect, len(lines), bodyH, m.detailScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0), tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0))
	} else {
		m.detailScrollRect = layout.Rect{}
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
