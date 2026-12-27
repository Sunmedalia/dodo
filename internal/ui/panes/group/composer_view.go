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

func (m *Model) renderFooterBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 2 || rect.H <= 0 {
		return
	}
	left := rect.X + 2
	right := rect.X + rect.W - 2
	if rect.W < 16 {
		left = rect.X
		right = rect.X + rect.W
	}
	if left >= right {
		return
	}

	caret := " " + uiGlyph(ctx, "▾", "v")
	dotSep := " · "

	// Right-aligned dynamic status: routing preview > active notice > quiet round summary.
	rightText, rightTone := m.footerRightStatus(max(12, (right-left)/2), ctx)
	leftLimit := right
	statusY := rect.Y
	if rect.H > 1 {
		statusY = rect.Y + 1
	} else if rightText != "" {
		rw := min(render.MeasureWidth(rightText), max(12, (right-left)*45/100))
		if right-rw-2 > left+18 {
			sx := right - rw
			fg := th.TextMuted
			if rightTone != kit.ToneNeutral {
				fg = kit.ToneColor(rightTone, th)
			}
			c.DrawTextEllipsis(sx, statusY, rw, rightText, tcell.StyleDefault.Foreground(fg).Background(th.Surface0).Bold(rightTone == kit.ToneWarning || rightTone == kit.ToneError))
			leftLimit = sx - 2
		}
	}

	fx := left
	drawInline := func(id, label string, baseSt tcell.Style, active bool) bool {
		if label == "" || fx >= leftLimit {
			return false
		}
		avail := leftLimit - fx
		w := min(render.MeasureWidth(label), avail)
		if w <= 0 {
			return false
		}
		seg := layout.Rect{X: fx, Y: rect.Y, W: w, H: 1}
		hovered := ctx.HasHover && seg.Contains(ctx.HoverX, ctx.HoverY)
		st := baseSt
		switch {
		case active:
			st = th.SelectionStyle()
		case hovered:
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
		}
		drawn := c.DrawTextEllipsis(fx, rect.Y, avail, label, st)
		if drawn <= 0 {
			return false
		}
		m.hits.Add(render.HitTarget{
			Rect:   layout.Rect{X: fx, Y: rect.Y, W: drawn, H: 1},
			Kind:   render.HitButton,
			ID:     id,
			ZIndex: 15,
		})
		fx += drawn
		return true
	}
	drawSep := func() {
		if fx+3 < leftLimit {
			fx += c.DrawText(fx, rect.Y, leftLimit-fx, dotSep, th.MutedStyle())
		}
	}

	if m.activeGroupID != "" {
		// 1. Dispatch mode quick switcher ("parallel ▾").
		mode := strings.TrimSpace(m.activeGroup.Policy.DispatchMode)
		if mode == "" {
			mode = "parallel"
		}
		modeSt := th.SecondaryStyle()
		if mode == "independent" {
			modeSt = tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0).Bold(true)
		}
		drawInline(m.btnID("mode_menu"), mode+caret, modeSt, false)

		// 2. Quiet inline scope tabs ("All  Key 1  Tasks").
		keyN, taskN := m.countTimelineCategories()
		drawSep()
		drawInline(m.btnID("scope_all"), "All", th.MutedStyle(), m.scope == scopeAll)
		if fx+2 < leftLimit {
			fx += 2
		} else {
			fx = leftLimit
		}
		keyLbl := "Key"
		if keyN > 0 {
			keyLbl = fmt.Sprintf("Key %d", keyN)
		}
		keySt := th.MutedStyle()
		if keyN > 0 {
			keySt = tcell.StyleDefault.Foreground(th.Success).Background(th.Surface0)
		}
		drawInline(m.btnID("scope_key"), keyLbl, keySt, m.scope == scopeKey)
		if fx+2 < leftLimit {
			fx += 2
		} else {
			fx = leftLimit
		}
		taskLbl := "Tasks"
		if taskN > 0 {
			taskLbl = fmt.Sprintf("Tasks %d", taskN)
		}
		taskSt := th.MutedStyle()
		if taskN > 0 {
			taskSt = tcell.StyleDefault.Foreground(th.Info).Background(th.Surface0)
		}
		drawInline(m.btnID("scope_tasks"), taskLbl, taskSt, m.scope == scopeTasks)

		// 3. Round switcher ("Latest #N ▾" / "Round #N ▾" / "Rounds ▾").
		round := m.activeRoundSummary()
		roundLbl := "Rounds" + caret
		roundSt := th.MutedStyle()
		if m.focusedRoundRef != "" {
			if round != nil && round.Root > 0 {
				roundLbl = fmt.Sprintf("Round #%d%s", round.Root, caret)
			} else {
				roundLbl = "Round " + m.focusedRoundRef + caret
			}
			roundSt = tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0).Bold(true)
		} else if round != nil && round.Root > 0 {
			roundLbl = fmt.Sprintf("Latest #%d%s", round.Root, caret)
		}
		if fx+render.MeasureWidth(dotSep+roundLbl) <= leftLimit {
			drawSep()
			drawInline(m.btnID("scope_round"), roundLbl, roundSt, false)
		}

		// 4. Conditional Decisions counter (alert-by-exception: hidden when 0).
		if m.decisionsCount > 0 {
			decLbl := fmt.Sprintf("Decisions %d", m.decisionsCount)
			if leftLimit-fx < render.MeasureWidth(dotSep+decLbl) {
				decLbl = fmt.Sprintf("Dec %d", m.decisionsCount)
			}
			if fx+render.MeasureWidth(dotSep+decLbl) <= leftLimit {
				drawSep()
				drawInline(m.btnID("decisions"), decLbl, tcell.StyleDefault.Foreground(th.Success).Background(th.Surface0), false)
			}
		}
	}

	// Narrow 2-row footer: render live routing/notice on row 2.
	if rect.H > 1 && rightText != "" {
		fg := th.TextMuted
		if rightTone != kit.ToneNeutral {
			fg = kit.ToneColor(rightTone, th)
		}
		c.DrawTextEllipsis(left, statusY, max(1, right-left), rightText, tcell.StyleDefault.Foreground(fg).Background(th.Surface0))
	}
}

func (m *Model) footerRightStatus(availW int, ctx pane.Context) (string, kit.BadgeTone) {
	if txt, tone := m.groupRoutingPreview(availW, ctx.ASCII); txt != "" {
		return txt, tone
	}
	if txt, tone := m.activeNotice(); txt != "" {
		return txt, tone
	}
	if m.focusedRoundRef == "" && m.latestRound != nil && len(m.latestRound.Dispatches) > 0 {
		tel := m.formatRoundTelemetry(m.latestRound, availW)
		if m.latestRound.Failed > 0 {
			return tel, kit.ToneError
		}
		return tel, kit.ToneNeutral
	}
	return "", kit.ToneNeutral
}

func (m *Model) renderReplyBanner(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	bg := cardTintBG(th)
	st := tcell.StyleDefault.Foreground(th.Info).Background(bg)
	c.Fill(rect, ' ', st)

	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	closeLbl := " " + uiGlyph(ctx, "×", "x") + " "
	cw := render.MeasureWidth(closeLbl)
	if rx-cw > lx+8 {
		cx := rx - cw
		cRect := layout.Rect{X: cx, Y: rect.Y, W: cw, H: 1}
		cSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		if ctx.HasHover && cRect.Contains(ctx.HoverX, ctx.HoverY) {
			cSt = tcell.StyleDefault.Foreground(th.Error).Background(th.SurfaceAccent).Bold(true)
		}
		c.DrawText(cx, rect.Y, cw, closeLbl, cSt)
		m.hits.Add(render.HitTarget{
			Rect:   cRect,
			Kind:   render.HitButton,
			ID:     m.btnID("reply_cancel"),
			ZIndex: 18,
		})
		rx = cx - 1
	}

	target := m.replyToCode
	if msg := m.messageByCode(m.replyToCode); msg != nil {
		if msg.GroupSeq > 0 && msg.SenderAlias != "" {
			target = fmt.Sprintf("#%d (@%s)", msg.GroupSeq, msg.SenderAlias)
		} else if msg.GroupSeq > 0 {
			target = fmt.Sprintf("#%d", msg.GroupSeq)
		}
	}
	lbl := uiGlyph(ctx, "↳ ", "-> ") + "Replying to " + target
	c.DrawTextEllipsis(lx, rect.Y, max(1, rx-lx), lbl, st.Bold(true))
}

func (m *Model) renderComposer(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	editorRect := rect
	if rect.W >= 6 && rect.H >= 3 {
		active := ctx.Focused && m.focus == focusComposer && m.activeModal == modalNone
		border := render.BorderRounded
		if ctx.ASCII {
			border = render.BorderASCII
		}
		boxTitle := ""
		titleSt := th.MutedStyle()
		switch {
		case m.focus == focusTimeline && m.activeModal == modalNone:
			boxTitle = "Timeline · press i to write"
		case m.focus == focusMembers && m.activeModal == modalNone:
			boxTitle = "Members · press i to write"
		case m.focusedRoundRef != "":
			if m.focusedRound != nil && m.focusedRound.Root > 0 {
				boxTitle = fmt.Sprintf("Round #%d", m.focusedRound.Root)
			} else {
				boxTitle = "Round " + m.focusedRoundRef
			}
			titleSt = tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0).Bold(true)
		}
		editorRect = c.DrawBox(rect, render.BoxOptions{
			Border:       border,
			Focused:      active,
			BorderStyle:  th.UnfocusedBorderStyle(),
			FocusedStyle: th.FocusedBorderStyle(),
			Fill:         true,
			FillStyle:    th.BaseStyle(),
			Title:        boxTitle,
			TitleStyle:   titleSt,
		})
	}
	if editorRect.W <= 0 || editorRect.H <= 0 {
		return
	}
	m.composer.Prompt = uiGlyph(ctx, "› ", "> ")
	if len(m.members) == 0 && m.activeGroupID != "" {
		m.composer.Placeholder = "Use /add to invite agents, or write a note"
	} else if m.focusedRoundRef != "" {
		if m.focusedRound != nil && m.focusedRound.Root > 0 {
			m.composer.Placeholder = fmt.Sprintf("Follow up in Round #%d (@member or @all) · / commands", m.focusedRound.Root)
		} else {
			m.composer.Placeholder = fmt.Sprintf("Follow up in Round %s (@member or @all) · / commands", m.focusedRoundRef)
		}
	} else {
		m.composer.Placeholder = "Message @member or @all · @file · /help…"
	}
	m.composer.Focused = ctx.Focused && m.focus == focusComposer && m.activeModal == modalNone
	m.composer.Render(c.Sub(editorRect), m.hits, editorRect, th)
}

func (m *Model) renderAutocompletePopup(c *render.Canvas, bounds layout.Rect, anchorY int, th theme.Theme, ctx pane.Context) {
	if anchorY <= bounds.Y+2 || bounds.W < 20 {
		return
	}
	rows := min(len(m.popupItems), min(14, anchorY-bounds.Y-2))
	if rows < 1 {
		return
	}
	selectableTotal, selectablePos := 0, 0
	for i, it := range m.popupItems {
		if it.section {
			continue
		}
		selectableTotal++
		if i == m.popupSelected {
			selectablePos = selectableTotal
		}
	}
	boxH := rows + 2
	boxW := min(bounds.W-2, 70)
	boxRect := layout.Rect{X: bounds.X + 1, Y: anchorY - boxH, W: boxW, H: boxH}
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	title := fmt.Sprintf("Complete (@) %d/%d", selectablePos, selectableTotal)
	if m.popupKind == '/' {
		title = fmt.Sprintf("Complete (/) %d/%d", selectablePos, selectableTotal)
	}
	border := render.BorderRounded
	if ctx.ASCII {
		border = render.BorderASCII
	}
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:       border,
		Focused:      true,
		BorderStyle:  tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		FocusedStyle: tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		Fill:         true,
		FillStyle:    fillSt,
		Title:        title,
		TitleStyle:   tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true),
	})
	m.hits.Add(render.HitTarget{
		Rect:   boxRect,
		Kind:   render.HitModal,
		ID:     m.btnID("popup_box"),
		ZIndex: 59,
	})
	start := 0
	if m.popupSelected >= inner.H {
		start = m.popupSelected - inner.H + 1
	}
	if inner.H > 1 && start > 0 && start == m.popupSelected && m.popupItems[start-1].section {
		start--
	}
	secPrefix := uiGlyph(ctx, "── ", "-- ")
	for r := 0; r < inner.H && start+r < len(m.popupItems); r++ {
		idx := start + r
		it := m.popupItems[idx]
		rowRect := layout.Rect{X: inner.X, Y: inner.Y + r, W: inner.W, H: 1}
		if it.section {
			c.Fill(rowRect, ' ', fillSt)
			c.DrawTextEllipsis(inner.X+1, inner.Y+r, max(1, inner.W-2), secPrefix+it.label, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
			continue
		}
		sel := idx == m.popupSelected
		st := fillSt
		detSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		hiSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		if sel {
			st = th.SelectionStyle()
			detSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.SurfaceAccent)
			hiSt = tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent).Bold(true)
		}
		c.Fill(rowRect, ' ', st)
		endX := inner.X + inner.W - 1
		if it.category != "" && inner.W >= 46 {
			cw := render.MeasureWidth(it.category)
			cx := endX - cw
			if cx > inner.X+18 {
				c.DrawText(cx, inner.Y+r, cw, it.category, detSt)
				endX = cx - 2
			}
		}
		used := drawHighlightedLabel(c, inner.X+1, inner.Y+r, max(1, endX-(inner.X+1)), it.label, it.matches, st.Bold(true), hiSt)
		if rem := endX - (inner.X + 2 + used); rem > 4 && it.detail != "" {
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

func drawHighlightedLabel(c *render.Canvas, x, y, maxW int, text string, matches []int, baseSt, hiSt tcell.Style) int {
	if len(matches) == 0 {
		return c.DrawText(x, y, maxW, text, baseSt)
	}
	hi := make(map[int]bool, len(matches))
	for _, pos := range matches {
		hi[pos] = true
	}
	col := 0
	for i, r := range []rune(text) {
		if col >= maxW {
			break
		}
		st := baseSt
		if hi[i] {
			st = hiSt
		}
		w := c.DrawText(x+col, y, maxW-col, string(r), st)
		if w <= 0 {
			break
		}
		col += w
	}
	return col
}
