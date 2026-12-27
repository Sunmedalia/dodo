package group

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

// cardTintBG returns a subtle elevated tint for high-signal cards and banners.
// On transparent themes (Surface0 == Surface1 == ColorDefault), it steps up to
// Surface2 so elevated surfaces remain visibly distinct from the base canvas.
func cardTintBG(th theme.Theme) tcell.Color {
	if th.Surface1 != th.Surface0 && th.Surface1 != tcell.ColorDefault {
		return th.Surface1
	}
	return th.Surface2
}

func uiGlyph(ctx pane.Context, unicode, ascii string) string {
	if ctx.ASCII {
		return ascii
	}
	return unicode
}

func uiRune(ctx pane.Context, u, a rune) rune {
	if ctx.ASCII {
		return a
	}
	return u
}

func spinGlyph(ctx pane.Context, idx int) string {
	if ctx.ASCII {
		frames := []string{"|", "/", "-", `\`}
		return frames[idx%len(frames)]
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[idx%len(frames)]
}

func (m *Model) hasActiveDispatches() bool {
	if len(m.liveStates) > 0 {
		return true
	}
	for _, d := range m.dispatches {
		if !isTerminalDispatch(d.Status) {
			return true
		}
	}
	return false
}

func (m *Model) isDefaultChannelTopic() bool {
	t := strings.TrimSpace(m.activeGroup.Topic)
	if t == "" {
		return true
	}
	return strings.EqualFold(m.activeGroup.Name, "general") && t == "Default agent group channel"
}

func (m *Model) hasActiveFilterBar() bool {
	if m.activeGroupID == "" {
		return false
	}
	return m.focusedRoundRef != "" || m.scope != scopeAll || m.filterSender != "" || m.searchQuery != ""
}

func (m *Model) activeNotice() (string, kit.BadgeTone) {
	if strings.TrimSpace(m.noticeText) == "" {
		return "", kit.ToneNeutral
	}
	if !m.noticeExpiresAt.IsZero() && !m.lastNow.IsZero() && m.lastNow.After(m.noticeExpiresAt) {
		return "", kit.ToneNeutral
	}
	return m.noticeText, m.noticeTone
}

// View renders the multi-agent Group chat pane in a calm, Agent-aligned layout:
// 1-row channel header + conditional filter strip, timeline + unified Members rail,
// conditional status/reply strips, bordered composer, and a compact footer control bar.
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
	if m.mdCache != nil {
		m.mdCache.ASCII = ctx.ASCII
	}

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
	showRail := m.showMembersRail(bounds.W)
	if !showRail && m.focus == focusMembers {
		m.focus = focusTimeline
		m.railFilterFocus = false
	}

	// 1. Calm 1-row top header bar.
	m.renderHeader(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, showRail, th, ctx)
	y++

	// Hairline divider separating header from content.
	if bottomY-y >= 4 {
		canvas.DrawHLine(bounds.X, y, bounds.W, uiRune(ctx, '─', '-'), th.RuleStyle())
		y++
	}

	// 2. Conditional active filter / focused-round bar (0 rows at rest).
	if m.hasActiveFilterBar() && bottomY-y >= 6 {
		m.renderActiveFilterBar(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx)
		y++
	}

	// 3. Bottom Agent-style footer control & routing bar.
	footerH := 0
	if bottomY-y >= 5 {
		footerH = 1
		if bounds.W < 64 && bottomY-y >= 9 {
			footerH = 2
		}
	}
	if footerH > 0 {
		footerRect := layout.Rect{X: bounds.X, Y: bottomY - footerH, W: bounds.W, H: footerH}
		m.renderFooterBar(canvas, footerRect, th, ctx)
		bottomY = footerRect.Y
	}

	// 4. Rounded bordered multiline composer.
	var compRect layout.Rect
	if bottomY > y {
		compH := 3
		if bottomY-y <= 4 {
			compH = 1
		} else {
			lines := max(1, min(15, len(render.WrapText(m.composer.DisplayText(), max(1, bounds.W-6)))))
			compH = min(lines+2, max(3, (bottomY-y)/2))
		}
		compRect = layout.Rect{X: bounds.X, Y: bottomY - compH, W: bounds.W, H: compH}
		m.composerRect = compRect
		bottomY = compRect.Y
	} else {
		m.composerRect = layout.Rect{}
	}

	// Conditional reply-to strip with clickable [×] cancel.
	if m.replyToCode != "" && bottomY-y >= 2 {
		repRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		m.renderReplyBanner(canvas, repRect, th, ctx)
		bottomY--
	}

	// Conditional Loop Guard pause banner.
	if m.activeGroup.LoopGuard.Paused && bottomY-y >= 2 {
		pauseRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		m.renderLoopGuardBanner(canvas, pauseRect, th, ctx)
		bottomY--
	}

	// Conditional inline active-member strip when rail is hidden and members are active/approval.
	if !showRail && m.hasActiveMembers() && bottomY-y >= 2 {
		actRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		m.renderInlineActivityStrip(canvas, actRect, th, ctx)
		bottomY--
	}

	if compRect.H > 0 {
		m.renderComposer(canvas, compRect, th, ctx)
	}

	// 5. Center body: timeline + optional collapsible & draggable unified Members rail.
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
			divSt := th.DividerStyle(m.draggingRail || m.focus == focusMembers)
			canvas.DrawVLine(divX, bodyRect.Y, bodyRect.H, uiRune(ctx, '│', '|'), divSt)
			if bodyRect.H >= 5 {
				canvas.SetCell(divX, bodyRect.Y+bodyRect.H/2, uiRune(ctx, '⋮', ':'), th.MutedStyle())
			}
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

	// 6. Autocomplete popup or folded-paste hover bubble above composer.
	if m.popupOpen && m.focus == focusComposer && len(m.popupItems) > 0 && m.activeModal == modalNone && compRect.H > 0 {
		m.renderAutocompletePopup(canvas, bounds, compRect.Y, th, ctx)
	} else if m.activeModal == modalNone {
		m.composer.RenderPasteHoverBubble(canvas, ctx.HasHover, ctx.HoverX, ctx.HoverY, bounds, th)
	}

	// 7. Active modal or context menu.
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
		modalPausedRounds, modalHelp, modalManageMembers, modalHistory:
		if m.picker != nil {
			m.picker.Focused = ctx.Focused
			m.picker.RenderModal(canvas, m.hits, th)
		}
	case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember,
		modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision, modalPasteEdit:
		if m.formModal != nil {
			m.formModal.Render(canvas, m.hits, th)
		}
	case modalConfirmClear, modalConfirmArchive, modalConfirmDelete,
		modalConfirmRemoveMember, modalConfirmRetryDispatch, modalConfirmExportOverwrite, modalConfirmTask:
		if m.confirmModal != nil {
			m.confirmModal.Render(canvas, m.hits, th)
		}
	}
}

func (m *Model) renderHeader(c *render.Canvas, rect layout.Rect, showRail bool, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	if rx <= lx {
		return
	}

	// Right controls (alert-by-exception): [Wake N] [Stop] [⋯] [◨ N]
	railGlyph := uiGlyph(ctx, "◨", "|")
	railLabel := railGlyph
	railTone := kit.ToneNeutral
	if !showRail {
		permN, activeN := m.rosterAttentionCounts()
		switch {
		case permN > 0:
			railLabel = fmt.Sprintf("%s %s%d", railGlyph, uiGlyph(ctx, "⚠", "!"), permN)
			railTone = kit.ToneWarning
		case activeN > 0:
			railLabel = fmt.Sprintf("%s %s%d", railGlyph, uiGlyph(ctx, "●", "*"), activeN)
			railTone = kit.ToneInfo
		case len(m.members) > 0:
			railLabel = fmt.Sprintf("%s %d", railGlyph, len(m.members))
		}
	}
	rx = m.drawAccentAwareBtn(c, rx, lx, rect.Y, railLabel, railTone, showRail, m.btnID("members"), th, ctx)

	if m.activeGroupID != "" {
		rx = m.drawBtn(c, rx-1, lx, rect.Y, uiGlyph(ctx, "⋯", "..."), kit.ToneNeutral, false, m.btnID("more"), th, ctx)
		if m.hasActiveDispatches() {
			rx = m.drawAccentAwareBtn(c, rx-1, lx, rect.Y, "Stop", kit.ToneWarning, false, m.btnID("stop"), th, ctx)
		}
		if !showRail {
			offline, _ := m.memberVisibilityCounts()
			waking := m.wakingGroups[m.activeGroupID]
			if offline > 0 || waking {
				wLbl := fmt.Sprintf("%sWake %d", uiGlyph(ctx, "⚡", ">"), offline)
				if waking {
					wLbl = spinGlyph(ctx, m.liveTickIdx) + " Waking…"
				}
				rx = m.drawAccentAwareBtn(c, rx-1, lx, rect.Y, wLbl, kit.ToneSuccess, false, m.btnID("wake"), th, ctx)
			}
		}
	}

	// Left side: clickable #group ▾ switcher + optional [archived] + focus badge + quiet topic.
	caret := uiGlyph(ctx, "▾", "v")
	switchLbl := "Groups " + caret
	if m.activeGroup.Name != "" {
		switchLbl = "#" + m.activeGroup.Name + " " + caret
	} else if m.loading && !m.hasLoaded {
		switchLbl = "Groups · loading…"
	}
	swW := min(max(4, rx-lx), kit.MeasureButton(switchLbl))
	if swW > 0 && lx < rx {
		swRect := layout.Rect{X: lx, Y: rect.Y, W: swW, H: 1}
		hovered := ctx.HasHover && swRect.Contains(ctx.HoverX, ctx.HoverY)
		st := th.BaseStyle().Bold(true)
		if hovered {
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2).Bold(true)
		}
		drawn := c.DrawTextEllipsis(lx, rect.Y, swW, " "+switchLbl+" ", st)
		m.hits.Add(render.HitTarget{
			Rect:   layout.Rect{X: lx, Y: rect.Y, W: drawn, H: 1},
			Kind:   render.HitButton,
			ID:     m.btnID("switch"),
			ZIndex: 15,
		})
		lx += drawn + 1
	}

	if m.activeGroup.Archived && lx+10 < rx {
		aw := c.DrawTextEllipsis(lx, rect.Y, rx-lx, "[archived]", th.MutedStyle())
		lx += aw + 1
	}

	if m.focus != focusComposer && lx+10 < rx {
		modeTag := "Timeline"
		if m.focus == focusMembers {
			modeTag = "Members"
		}
		pill := " " + modeTag + " "
		pw := render.MeasureWidth(pill)
		if lx+pw < rx {
			c.DrawText(lx, rect.Y, pw, pill, th.SelectionStyle())
			lx += pw + 1
		}
	}

	if m.activeGroupID != "" && !m.isDefaultChannelTopic() && lx+10 < rx {
		topic := strings.TrimSpace(m.activeGroup.Topic)
		avail := rx - lx - 1
		if avail >= 8 {
			tRect := layout.Rect{X: lx, Y: rect.Y, W: min(avail, render.MeasureWidth(topic)), H: 1}
			tSt := th.MutedStyle()
			if ctx.HasHover && tRect.Contains(ctx.HoverX, ctx.HoverY) {
				tSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
			}
			tw := c.DrawTextEllipsis(lx, rect.Y, avail, topic, tSt)
			if tw > 0 {
				m.hits.Add(render.HitTarget{
					Rect:   layout.Rect{X: lx, Y: rect.Y, W: tw, H: 1},
					Kind:   render.HitButton,
					ID:     m.btnID("topic"),
					ZIndex: 14,
				})
			}
		}
	}
}

func (m *Model) renderActiveFilterBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	bg := cardTintBG(th)
	baseSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	c.Fill(rect, ' ', baseSt)

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	closeX := uiGlyph(ctx, "×", "x")

	drawChip := func(label, id string, tone kit.BadgeTone) {
		if label == "" || x >= endX {
			return
		}
		text := " " + label + " " + closeX + " "
		w := min(render.MeasureWidth(text), endX-x)
		if w <= 2 {
			return
		}
		chipRect := layout.Rect{X: x, Y: rect.Y, W: w, H: 1}
		fg := th.TextPrimary
		if tone != kit.ToneNeutral {
			fg = kit.ToneColor(tone, th)
		}
		chipBG := bg
		if ctx.HasHover && chipRect.Contains(ctx.HoverX, ctx.HoverY) {
			chipBG = th.SurfaceAccent
		}
		c.DrawTextEllipsis(x, rect.Y, w, text, tcell.StyleDefault.Foreground(fg).Background(chipBG).Bold(tone != kit.ToneNeutral))
		m.hits.Add(render.HitTarget{
			Rect:   chipRect,
			Kind:   render.HitButton,
			ID:     id,
			ZIndex: 16,
		})
		x += w + 1
	}

	if m.focusedRoundRef != "" {
		rLbl := "Round " + m.focusedRoundRef
		if m.focusedRound != nil && m.focusedRound.Root > 0 {
			rLbl = fmt.Sprintf("Round #%d", m.focusedRound.Root)
		}
		drawChip(uiGlyph(ctx, "◎ ", "* ")+rLbl, m.btnID("clear_round"), kit.ToneWarning)
		if m.focusedRound != nil && x < endX {
			if tel := m.formatRoundTelemetry(m.focusedRound, endX-x); tel != "" {
				tw := c.DrawTextEllipsis(x, rect.Y, endX-x, tel, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
				x += tw + 2
			}
		}
	}
	if m.scope != scopeAll {
		drawChip("Scope: "+m.scope.label(), m.btnID("clear_scope"), kit.ToneAccent)
	}
	if m.filterSender != "" {
		drawChip("filter:@"+m.filterSender, m.btnID("clear_filter"), kit.ToneInfo)
	}
	if m.searchQuery != "" {
		drawChip(fmt.Sprintf("search:%q (%d)", m.searchQuery, len(m.filtered)), m.btnID("clear_search"), kit.ToneInfo)
	}
}

func (m *Model) formatRoundTelemetry(round *appport.GroupRound, maxW int) string {
	if round == nil || maxW < 6 {
		return ""
	}
	var parts []string
	total := len(round.Dispatches)
	if total > 0 {
		if maxW >= 24 {
			parts = append(parts, fmt.Sprintf("%d/%d replied", round.Replied, total))
		} else {
			parts = append(parts, fmt.Sprintf("%d/%d", round.Replied, total))
		}
	}
	if round.Failed > 0 {
		parts = append(parts, fmt.Sprintf("!%d failed", round.Failed))
	}
	if el := roundElapsedDuration(round, m.lastNow); el > 0 || round.Active > 0 {
		parts = append(parts, el.String())
	}
	if total > 0 && round.Budget > 0 && maxW >= 34 {
		parts = append(parts, fmt.Sprintf("Budget %d/%d", total, round.Budget))
	}
	return strings.Join(parts, " · ")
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
		ZIndex:  15,
	}, th)
	return x
}

// drawAccentAwareBtn renders a calm header button whose rest foreground carries
// semantic tone color only for alert-by-exception controls (Stop / Wake / Perm).
func (m *Model) drawAccentAwareBtn(c *render.Canvas, rightEdge, minX, y int, label string, tone kit.BadgeTone, active bool, id string, th theme.Theme, ctx pane.Context) int {
	if tone == kit.ToneNeutral || active {
		return m.drawBtn(c, rightEdge, minX, y, label, tone, active, id, th, ctx)
	}
	w := kit.MeasureButton(label)
	if w <= 0 || rightEdge-w < minX {
		return rightEdge
	}
	x := rightEdge - w
	btnRect := layout.Rect{X: x, Y: y, W: w, H: 1}
	hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
	bg := th.Surface0
	if hovered {
		bg = th.Surface2
	}
	st := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(bg).Bold(true)
	c.DrawText(x, y, w, " "+label+" ", st)
	m.hits.Add(render.HitTarget{
		Rect:   btnRect,
		Kind:   render.HitButton,
		ID:     id,
		ZIndex: 15,
	})
	return x
}

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "group"
	}
	return prefix + ":btn:" + name
}
