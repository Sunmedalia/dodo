package group

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/tui/md"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// View renders the multi-agent Group chat pane (top bar, timeline + collapsible
// members rail, composer, autocomplete popup, and active modal).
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
	bottomY := bounds.Y + bounds.H

	// Top header bar.
	m.renderHeader(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx)
	y++
	if bottomY-y >= 4 {
		canvas.DrawHLine(bounds.X, y, bounds.W, '─', th.RuleStyle())
		y++
	}
	if (m.filterSender != "" || m.searchQuery != "" || m.noticeText != "") && bottomY-y >= 4 {
		m.renderStatusStrip(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th)
		y++
	}

	// Bottom composer area.
	compH := 3
	if bottomY-y <= 5 {
		compH = 1
	} else {
		lines := max(1, min(6, len(render.WrapText(m.composer.DisplayText(), max(1, bounds.W-6)))))
		compH = min(lines+2, max(3, (bottomY-y)/3))
	}
	compRect := layout.Rect{X: bounds.X, Y: bottomY - compH, W: bounds.W, H: compH}
	m.composerRect = compRect
	bottomY = compRect.Y

	if m.replyToCode != "" && bottomY-y >= 2 {
		repRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		cSt := tcell.StyleDefault.Foreground(th.Info).Background(th.PopupBG())
		canvas.Fill(repRect, ' ', cSt)
		canvas.DrawTextEllipsis(repRect.X+1, repRect.Y, max(1, repRect.W-2), "↳ Replying to "+m.replyToCode+" (Esc to cancel)", cSt)
		bottomY--
	}

	m.renderComposer(canvas, compRect, th, ctx)

	// Center body: timeline + optional collapsible right members rail.
	bodyRect := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: max(0, bottomY-y)}
	if bodyRect.H > 0 {
		if m.showMembersRail(bodyRect.W) {
			railW := max(22, min(30, bodyRect.W*28/100))
			tlW := bodyRect.W - railW - 1
			m.timelineRect = layout.Rect{X: bodyRect.X, Y: bodyRect.Y, W: tlW, H: bodyRect.H}
			divX := bodyRect.X + tlW
			m.membersRect = layout.Rect{X: divX + 1, Y: bodyRect.Y, W: railW, H: bodyRect.H}
			m.renderTimeline(canvas, m.timelineRect, th)
			canvas.DrawVLine(divX, bodyRect.Y, bodyRect.H, '│', th.DividerStyle(false))
			m.renderMembersRail(canvas, m.membersRect, th, ctx)
		} else {
			m.timelineRect = bodyRect
			m.membersRect = layout.Rect{}
			m.renderTimeline(canvas, bodyRect, th)
		}
	}

	if m.popupOpen && len(m.popupItems) > 0 {
		m.renderAutocompletePopup(canvas, bounds, compRect.Y, th)
	}

	switch m.activeModal {
	case modalSwitchGroup, modalAddMember:
		if m.picker != nil {
			m.picker.Focused = ctx.Focused
			m.picker.RenderModal(canvas, m.hits, th)
		}
	case modalCreateGroup, modalEditTopic:
		if m.formModal != nil {
			m.formModal.Render(canvas, m.hits, th)
		}
	case modalConfirmClear, modalConfirmDelete:
		if m.confirmModal != nil {
			m.confirmModal.Render(canvas, m.hits, th)
		}
	}
}

func (m *Model) renderHeader(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	if rx <= lx {
		return
	}

	rx = m.drawBtn(c, rx, lx, rect.Y, "Members", kit.ToneNeutral, m.showMembersRail(rect.W), m.btnID("members"), th, ctx)
	if m.activeGroupID != "" {
		rx = m.drawBtn(c, rx-1, lx, rect.Y, "Stop", kit.ToneWarning, false, m.btnID("stop"), th, ctx)
		rx = m.drawBtn(c, rx-1, lx, rect.Y, "Wake", kit.ToneSuccess, false, m.btnID("wake"), th, ctx)
		rx = m.drawBtn(c, rx-1, lx, rect.Y, "+Member", kit.ToneAccent, false, m.btnID("add_member"), th, ctx)
	}
	rx = m.drawBtn(c, rx-1, lx, rect.Y, "Groups ▾", kit.ToneInfo, false, m.btnID("switch"), th, ctx)

	title := "No Group"
	if m.activeGroup.Name != "" {
		title = "#" + m.activeGroup.Name
		if m.activeGroup.Topic != "" {
			title += " · " + m.activeGroup.Topic
		}
	} else if m.loading && !m.hasLoaded {
		title = "Groups · loading…"
	}
	if rx-lx > 4 {
		c.DrawTextEllipsis(lx, rect.Y, rx-lx-1, title, th.PanelStyle().Bold(true))
	}
}

func (m *Model) renderStatusStrip(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)
	var parts []string
	if m.filterSender != "" {
		parts = append(parts, "filter:@"+m.filterSender)
	}
	if m.searchQuery != "" {
		parts = append(parts, fmt.Sprintf("search:%q (%d)", m.searchQuery, len(m.filtered)))
	}
	if m.noticeText != "" {
		parts = append(parts, m.noticeText)
	}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), strings.Join(parts, "  ·  "), st.Foreground(kit.ToneColor(m.noticeTone, th)))
}

func (m *Model) renderTimeline(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	if m.activeGroupID == "" {
		c.DrawTextEllipsis(rect.X+2, rect.Y+rect.H/2, max(1, rect.W-4), "No group channels yet · Type /new or press n to create a group", th.MutedStyle())
		return
	}
	if len(m.filtered) == 0 {
		c.DrawTextEllipsis(rect.X+2, rect.Y+rect.H/2, max(1, rect.W-4), "No messages yet · Mention @alias or run /discuss <topic>", th.MutedStyle())
		return
	}

	contentW := max(1, rect.W-3)
	type tlLine struct {
		text  string
		mdLn  *md.RenderedLine
		style tcell.Style
		isHdr bool
	}
	var rows []tlLine
	for i, msg := range m.filtered {
		alias := msg.SenderAlias
		if alias == "" {
			alias = msg.SenderType
		}
		hdr := fmt.Sprintf("▎ @%s", alias)
		if msg.Code != "" {
			hdr += "  " + msg.Code
		}
		if msg.Intent != "" {
			hdr += "  [" + msg.Intent + "]"
		}
		if msg.ReplyToCode != "" {
			hdr += "  ↳ " + msg.ReplyToCode
		}
		if !msg.CreatedAt.IsZero() {
			hdr += "  " + msg.CreatedAt.Format("15:04")
		}
		hdrSt := th.AccentStyle()
		if msg.SenderType == "user" {
			hdrSt = th.InfoStyle().Bold(true)
		}
		if m.focus == focusTimeline && i == m.selectedMsg {
			hdrSt = th.SelectionStyle().Bold(true)
		}
		rows = append(rows, tlLine{text: hdr, style: hdrSt, isHdr: true})

		itemID := fmt.Sprintf("%s:%d:%s", m.activeGroupID, msg.Seq, msg.Code)
		mdLines := m.mdCache.RenderLines(itemID, msg.Body, contentW, th, md.RenderOpts{AgentOutput: true})
		for j := range mdLines {
			ln := mdLines[j]
			rows = append(rows, tlLine{mdLn: &ln})
		}
		rows = append(rows, tlLine{text: "", style: th.BaseStyle()})
	}

	maxOff := max(0, len(rows)-rect.H)
	if m.followBottom {
		m.timelineScroll = maxOff
	} else {
		if m.timelineScroll < 0 {
			m.timelineScroll = 0
		}
		if m.timelineScroll > maxOff {
			m.timelineScroll = maxOff
			m.followBottom = true
		}
	}

	for r := 0; r < rect.H; r++ {
		idx := m.timelineScroll + r
		if idx >= len(rows) {
			break
		}
		ln := rows[idx]
		sy := rect.Y + r
		if ln.mdLn != nil {
			kit.DrawRenderedLine(c, layout.Rect{X: rect.X + 2, Y: sy, W: contentW, H: 1}, *ln.mdLn)
		} else if ln.text != "" {
			c.DrawTextEllipsis(rect.X+1, sy, max(1, rect.W-2), ln.text, ln.style)
		}
	}
	if len(rows) > rect.H && rect.W > 2 {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: rect.Y, W: 1, H: rect.H}
		c.DrawScrollbar(sbRect, len(rows), rect.H, m.timelineScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0), tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0))
	}
}

func (m *Model) renderMembersRail(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	hdrSt := th.PanelStyle().Foreground(th.TextMuted).Bold(true)
	if m.focus == focusMembers {
		hdrSt = th.PanelStyle().Foreground(th.Accent).Bold(true)
	}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), fmt.Sprintf("Members (%d)", len(m.members)), hdrSt)
	if rect.H < 2 {
		return
	}
	c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
	listRect := layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
	if len(m.members) == 0 {
		c.DrawTextEllipsis(listRect.X+1, listRect.Y, max(1, listRect.W-2), "Press a to add agent", th.MutedStyle())
		return
	}
	m.memberList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.members) {
			return
		}
		mem := m.members[idx]
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderMemberRow(rc, itemRect, mem, selected && m.focus == focusMembers, hovered, th)
	})
}

func (m *Model) renderMemberRow(c *render.Canvas, rect layout.Rect, mem appport.GroupMemberSummary, selected, hovered bool, th theme.Theme) {
	bg := th.Surface0
	st := th.PanelStyle()
	if selected {
		bg = th.SurfaceAccent
		st = th.SelectionStyle()
	} else if hovered {
		bg = th.Surface2
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', st)

	dotColor := th.TextMuted
	switch strings.ToLower(strings.TrimSpace(mem.Status)) {
	case "online", "ready", "idle":
		dotColor = th.Success
	case "busy", "running", "working", "thinking":
		dotColor = th.Info
	case "waiting", "permission":
		dotColor = th.Warning
	case "error":
		dotColor = th.Error
	}
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	x += c.DrawText(x, rect.Y, max(0, endX-x), "● ", tcell.StyleDefault.Foreground(dotColor).Background(bg))
	label := "@" + mem.Alias
	if mem.Role != "" {
		label += " · " + mem.Role
	} else if mem.AgentID != "" {
		label += " · " + mem.AgentID
	}
	if x < endX {
		c.DrawTextEllipsis(x, rect.Y, endX-x, label, st)
	}
}

func (m *Model) renderComposer(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	editorRect := rect
	if rect.W >= 6 && rect.H >= 3 {
		active := ctx.Focused && m.focus == focusComposer && m.activeModal == modalNone
		editorRect = c.DrawBox(rect, render.BoxOptions{
			Border:       render.BorderRounded,
			Focused:      active,
			BorderStyle:  th.UnfocusedBorderStyle(),
			FocusedStyle: th.FocusedBorderStyle(),
			Fill:         true,
			FillStyle:    th.BaseStyle(),
		})
	}
	if editorRect.W <= 0 || editorRect.H <= 0 {
		return
	}
	m.composer.Focused = ctx.Focused && m.focus == focusComposer && m.activeModal == modalNone
	m.composer.Render(c.Sub(editorRect), m.hits, editorRect, th)
}

func (m *Model) renderAutocompletePopup(c *render.Canvas, bounds layout.Rect, anchorY int, th theme.Theme) {
	if anchorY <= bounds.Y+2 || bounds.W < 20 {
		return
	}
	rows := min(len(m.popupItems), min(6, anchorY-bounds.Y-2))
	if rows < 1 {
		return
	}
	boxH := rows + 2
	boxW := min(bounds.W-2, 52)
	boxRect := layout.Rect{X: bounds.X + 1, Y: anchorY - boxH, W: boxW, H: boxH}
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	title := "@ Mentions"
	if m.popupKind == '/' {
		title = "/ Group Commands"
	}
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:       render.BorderRounded,
		Focused:      true,
		BorderStyle:  tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		FocusedStyle: tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		Fill:         true,
		FillStyle:    fillSt,
		Title:        title,
		TitleStyle:   tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true),
	})
	start := 0
	if m.popupSelected >= inner.H {
		start = m.popupSelected - inner.H + 1
	}
	for r := 0; r < inner.H && start+r < len(m.popupItems); r++ {
		idx := start + r
		it := m.popupItems[idx]
		sel := idx == m.popupSelected
		rowRect := layout.Rect{X: inner.X, Y: inner.Y + r, W: inner.W, H: 1}
		st := fillSt
		detSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		if sel {
			st = th.SelectionStyle()
			detSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.SurfaceAccent)
		}
		c.Fill(rowRect, ' ', st)
		used := c.DrawText(inner.X+1, inner.Y+r, max(1, inner.W-2), it.label, st.Bold(true))
		if rem := inner.W - 3 - used; rem > 4 && it.detail != "" {
			c.DrawTextEllipsis(inner.X+2+used, inner.Y+r, rem, it.detail, detSt)
		}
		m.hits.Add(render.HitTarget{
			Rect:   rowRect,
			Kind:   render.HitButton,
			ID:     fmt.Sprintf("%s:popup:%d", m.paneUID, idx),
			Index:  idx,
			Data:   idx,
			ZIndex: 60,
		})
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
