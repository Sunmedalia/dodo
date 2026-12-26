package group

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// View renders the multi-agent Group chat pane: header, scope bar, timeline +
// collapsible draggable right rail, loop guard / activity strips, composer +
// live routing preview, autocomplete popup, and active modals/menus.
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

	// 1. Top header bar.
	m.renderHeader(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx)
	y++

	// 2. Scope & controls bar (All | Key | Tasks, Decisions, Round pill, Mode, collapsed rail triggers).
	if m.activeGroupID != "" && bottomY-y >= 6 {
		m.renderScopeBar(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx)
		y++
	}
	if bottomY-y >= 4 {
		canvas.DrawHLine(bounds.X, y, bounds.W, '─', th.RuleStyle())
		y++
	}
	if (m.filterSender != "" || m.searchQuery != "" || m.noticeText != "") && bottomY-y >= 5 {
		m.renderStatusStrip(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th)
		y++
	}

	// 3. Bottom routing preview strip + composer.
	showPreview := bottomY-y >= 6
	if showPreview {
		bottomY--
		m.renderRoutingPreview(canvas, layout.Rect{X: bounds.X, Y: bottomY, W: bounds.W, H: 1}, th)
	}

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

	// Loop Guard pause banner above composer.
	if m.activeGroup.LoopGuard.Paused && bottomY-y >= 2 {
		pauseRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		m.renderLoopGuardBanner(canvas, pauseRect, th, ctx)
		bottomY--
	}

	// Inline active-member activity strip when rail is hidden and members are busy/permission.
	showRail := m.showMembersRail(bounds.W)
	if !showRail && m.hasActiveMembers() && bottomY-y >= 2 {
		actRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		m.renderInlineActivityStrip(canvas, actRect, th, ctx)
		bottomY--
	}

	m.renderComposer(canvas, compRect, th, ctx)

	// 4. Center body: timeline + optional collapsible & draggable right rail.
	bodyRect := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: max(0, bottomY-y)}
	if bodyRect.H > 0 {
		if showRail {
			railW := m.computeRailWidth(bodyRect.W)
			tlW := bodyRect.W - railW - 1
			m.timelineRect = layout.Rect{X: bodyRect.X, Y: bodyRect.Y, W: tlW, H: bodyRect.H}
			divX := bodyRect.X + tlW
			m.railDivX = divX
			m.membersRect = layout.Rect{X: divX + 1, Y: bodyRect.Y, W: railW, H: bodyRect.H}
			m.renderTimeline(canvas, m.timelineRect, th, ctx)
			divSt := th.DividerStyle(m.draggingRail)
			canvas.DrawVLine(divX, bodyRect.Y, bodyRect.H, '│', divSt)
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: divX, Y: bodyRect.Y, W: 1, H: bodyRect.H},
				Kind:   render.HitDivider,
				ID:     m.btnID("rail_div"),
				ZIndex: 12,
			})
			m.renderMembersRail(canvas, m.membersRect, th, ctx)
		} else {
			m.timelineRect = bodyRect
			m.membersRect = layout.Rect{}
			m.railDivX = -1
			m.renderTimeline(canvas, bodyRect, th, ctx)
		}
	}

	// 5. Autocomplete popup above composer.
	if m.popupOpen && len(m.popupItems) > 0 && m.activeModal == modalNone {
		m.renderAutocompletePopup(canvas, bounds, compRect.Y, th)
	}

	// 6. Active modal or context menu.
	m.renderActiveModal(canvas, th, ctx)
}

func (m *Model) renderActiveModal(canvas *render.Canvas, th theme.Theme, ctx pane.Context) {
	switch m.activeModal {
	case modalNone:
		return
	case modalContextMenu:
		if m.contextMenu != nil {
			m.contextMenu.Render(canvas, m.hits, th)
		}
	case modalSwitchGroup, modalAddMember, modalSearch, modalRounds, modalDecisions,
		modalPresets, modalSummarize, modalRetryPicker, modalRemovePicker, modalAdminPicker,
		modalPausedRounds, modalHelp:
		if m.picker != nil {
			m.picker.Focused = ctx.Focused
			m.picker.RenderModal(canvas, m.hits, th)
		}
	case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember,
		modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision:
		if m.formModal != nil {
			m.formModal.Render(canvas, m.hits, th)
		}
	case modalConfirmClear, modalConfirmArchive, modalConfirmDelete,
		modalConfirmRemoveMember, modalConfirmRetryDispatch, modalConfirmExportOverwrite:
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
		if m.activeGroup.Archived {
			title += " [archived]"
		}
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

func (m *Model) renderRoutingPreview(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	c.Fill(rect, ' ', th.PanelStyle())
	txt, tone := m.groupRoutingPreview(rect.W)
	fg := th.TextMuted
	if tone != kit.ToneNeutral {
		fg = kit.ToneColor(tone, th)
	}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), txt, tcell.StyleDefault.Foreground(fg).Background(th.Surface0))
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
	rows := min(len(m.popupItems), min(8, anchorY-bounds.Y-2))
	if rows < 1 {
		return
	}
	boxH := rows + 2
	boxW := min(bounds.W-2, 62)
	boxRect := layout.Rect{X: bounds.X + 1, Y: anchorY - boxH, W: boxW, H: boxH}
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	title := "@ Mentions & Files"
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

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "group"
	}
	return prefix + ":btn:" + name
}
