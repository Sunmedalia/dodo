package group

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/term/md"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type timelineHitAction struct {
	kind       string // "load_earlier" | "focus_round" | "msg_menu" | "sender_jump" | "open_file" | "open_tasks" | "retry_dispatch" | "stop_live" | "live_jump"
	msg        appport.GroupMessageSummary
	fileRef    appport.GroupFileRef
	dispatch   appport.GroupDispatch
	live       appport.GroupDispatchLive
	roundRef   string
	senderPane string
	senderName string
}

type tlRow struct {
	text         string
	mdLn         *md.RenderedLine
	style        tcell.Style
	leftBar      bool
	leftBarColor tcell.Color
	bgFill       bool
	bgColor      tcell.Color
	hit          *timelineHitAction
	rightBtnLbl  string
	rightBtnTone kit.BadgeTone
	rightBtnHit  *timelineHitAction
	chips        []appport.GroupFileRef
	senderChip   string
	senderHit    *timelineHitAction
}

func (m *Model) renderScopeBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}

	// Right-aligned policy mode pill + optional collapsed rail buttons.
	mode := strings.TrimSpace(m.activeGroup.Policy.DispatchMode)
	if mode == "" {
		mode = "parallel"
	}
	endX = m.drawBtn(c, endX, x, rect.Y, mode, kit.ToneNeutral, false, m.btnID("policy"), th, ctx)

	if !m.showMembersRail(rect.W) {
		offline, visible := m.memberVisibilityCounts()
		if offline > 0 {
			endX = m.drawBtn(c, endX-1, x, rect.Y, fmt.Sprintf("⚡Wake %d", offline), kit.ToneSuccess, false, m.btnID("wake"), th, ctx)
		}
		if visible > 0 {
			endX = m.drawBtn(c, endX-1, x, rect.Y, fmt.Sprintf("Hide %d", visible), kit.ToneNeutral, false, m.btnID("hide"), th, ctx)
		}
	}

	// Left-aligned scope chips: All | Key N | Tasks N | Decisions N | Round #N ×
	keyN, taskN := m.countTimelineCategories()
	drawLeft := func(label, id string, tone kit.BadgeTone, active bool) {
		w := kit.MeasureButton(label)
		if w <= 0 || x+w > endX {
			return
		}
		hovered := ctx.HasHover && layout.Rect{X: x, Y: rect.Y, W: w, H: 1}.Contains(ctx.HoverX, ctx.HoverY)
		kit.DrawButton(c, m.hits, x, rect.Y, w, kit.ButtonSpec{
			ID: id, Label: label, Tone: tone, Active: active, Hovered: hovered,
		}, th)
		x += w + 1
	}

	drawLeft("All", m.btnID("scope_all"), kit.ToneAccent, m.scope == scopeAll)
	keyLbl := "Key"
	if keyN > 0 {
		keyLbl = fmt.Sprintf("Key %d", keyN)
	}
	drawLeft(keyLbl, m.btnID("scope_key"), kit.ToneSuccess, m.scope == scopeKey)
	taskLbl := "Tasks"
	if taskN > 0 {
		taskLbl = fmt.Sprintf("Tasks %d", taskN)
	}
	drawLeft(taskLbl, m.btnID("scope_tasks"), kit.ToneInfo, m.scope == scopeTasks)

	if m.decisionsCount > 0 {
		drawLeft(fmt.Sprintf("Decisions %d", m.decisionsCount), m.btnID("decisions"), kit.ToneSuccess, false)
	}
	if m.focusedRoundRef != "" {
		rLbl := "Round " + m.focusedRoundRef + " ×"
		if m.focusedRound != nil && m.focusedRound.Root > 0 {
			rLbl = fmt.Sprintf("Round #%d ×", m.focusedRound.Root)
		}
		drawLeft(rLbl, m.btnID("clear_round"), kit.ToneWarning, true)
	}
}

func (m *Model) renderLoopGuardBanner(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	bg := th.Surface1
	st := tcell.StyleDefault.Foreground(th.Warning).Background(bg).Bold(true)
	c.Fill(rect, ' ', st)

	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	pending := m.activeGroup.LoopGuard.Pending
	if len(pending) > 1 {
		rx = m.drawBtn(c, rx, lx, rect.Y, "Select round…", kit.ToneWarning, true, m.btnID("paused_rounds"), th, ctx)
		c.DrawTextEllipsis(lx, rect.Y, max(1, rx-lx-1), fmt.Sprintf("⏸ Loop Guard paused (%d rounds)", len(pending)), st)
		return
	}
	rx = m.drawBtn(c, rx, lx, rect.Y, "Continue +3", kit.ToneWarning, true, m.btnID("continue"), th, ctx)
	reason := strings.TrimSpace(m.activeGroup.LoopGuard.PauseReason)
	if reason == "" {
		reason = "max agent hops reached"
	}
	prefix := "⏸ Paused"
	if len(pending) == 1 && pending[0].RoundSeq > 0 {
		prefix = fmt.Sprintf("⏸ Paused #%d", pending[0].RoundSeq)
	}
	c.DrawTextEllipsis(lx, rect.Y, max(1, rx-lx-1), prefix+" · "+reason, st)
}

func (m *Model) renderTimeline(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	if m.activeGroupID == "" {
		c.DrawTextEllipsis(rect.X+2, rect.Y+rect.H/2, max(1, rect.W-4), "No group channels yet · Type /new or press n to create a group", th.MutedStyle())
		return
	}

	contentW := max(1, rect.W-4)
	var rows []tlRow

	// 1. Upward pagination banner when more history exists.
	if m.hasMoreHistory && m.focusedRoundRef == "" && len(m.messages) > 0 && m.messages[0].GroupSeq > 1 {
		lbl := fmt.Sprintf("↑ Load earlier messages… (before #%d)", m.messages[0].GroupSeq)
		if m.loadingEarlier {
			lbl = "↑ Loading earlier messages…"
		}
		rows = append(rows, tlRow{
			text:   lbl,
			style:  tcell.StyleDefault.Foreground(th.Info).Background(th.Surface1).Bold(true),
			bgFill: true, bgColor: th.Surface1,
			hit: &timelineHitAction{kind: "load_earlier"},
		})
	}

	// 2. Render filtered timeline messages.
	msgRanges := make([][2]int, len(m.filtered))
	var prevRound int64
	for i, msg := range m.filtered {
		if msg.RoundSeq > 0 && msg.RoundSeq != prevRound {
			prevRound = msg.RoundSeq
			intentLbl := strings.TrimSpace(msg.Intent)
			if intentLbl == "" {
				intentLbl = "discussion"
			}
			ts := ""
			if !msg.CreatedAt.IsZero() {
				ts = " · " + msg.CreatedAt.Format("15:04")
			}
			divText := fmt.Sprintf("─── Round #%d · %s%s ───", msg.RoundSeq, intentLbl, ts)
			rows = append(rows, tlRow{
				text:  divText,
				style: th.MutedStyle(),
				hit:   &timelineHitAction{kind: "focus_round", roundRef: fmt.Sprintf("#%d", msg.RoundSeq)},
			})
		}
		startRow := len(rows)
		rows = m.appendMessageRows(rows, msg, i, contentW, th)
		endRow := len(rows)
		msgRanges[i] = [2]int{startRow, endRow}
	}

	// 3. Render live streaming GroupDispatchLive cards at bottom of timeline.
	rows = m.appendLiveDispatchRows(rows, contentW, th)

	if len(rows) == 0 {
		emptyTxt := "No messages yet · Mention @alias or run /discuss <topic>"
		if m.scope != scopeAll || m.filterSender != "" || m.searchQuery != "" {
			emptyTxt = "No messages match current filter · Press f or Esc to reset"
		}
		c.DrawTextEllipsis(rect.X+2, rect.Y+rect.H/2, max(1, rect.W-4), emptyTxt, th.MutedStyle())
		return
	}

	if m.ensureSelVisible {
		m.ensureSelVisible = false
		if m.selectedMsg >= 0 && m.selectedMsg < len(msgRanges) {
			rStart, rEnd := msgRanges[m.selectedMsg][0], msgRanges[m.selectedMsg][1]
			if rStart < m.timelineScroll {
				m.timelineScroll = rStart
			} else if rEnd > m.timelineScroll+rect.H {
				if rEnd-rStart <= rect.H {
					m.timelineScroll = rEnd - rect.H
				} else {
					m.timelineScroll = rStart
				}
			}
		}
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
		m.paintTimelineRow(c, layout.Rect{X: rect.X, Y: rect.Y + r, W: rect.W - 1, H: 1}, rows[idx], contentW, th, ctx, idx)
	}
	if len(rows) > rect.H && rect.W > 2 {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: rect.Y, W: 1, H: rect.H}
		c.DrawScrollbar(sbRect, len(rows), rect.H, m.timelineScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0), tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0))
	}
}

func (m *Model) appendMessageRows(rows []tlRow, msg appport.GroupMessageSummary, idx, contentW int, th theme.Theme) []tlRow {
	cat := classifyGroupMessage(msg)
	selected := m.focus == focusTimeline && idx == m.selectedMsg

	// Compact 1-line event rows for task receipts, council stages, callbacks, summary triggers, quiet system notices.
	if cat == msgCatTask || cat == msgCatCouncilStage || cat == msgCatCallback || cat == msgCatSummaryTrigger || cat == msgCatSystemQuiet {
		icon := "·"
		fg := th.TextMuted
		hit := &timelineHitAction{kind: "msg_menu", msg: msg}
		switch cat {
		case msgCatTask:
			icon = "⚙"
			fg = th.Info
			hit = &timelineHitAction{kind: "open_tasks", msg: msg}
		case msgCatCouncilStage:
			icon = "⚖"
			fg = th.Accent
		case msgCatCallback:
			icon = "↩"
			fg = th.Success
		}
		st := tcell.StyleDefault.Foreground(fg).Background(th.Surface0)
		if selected {
			st = th.SelectionStyle()
		}
		seqTag := ""
		if msg.GroupSeq > 0 {
			seqTag = fmt.Sprintf("#%d ", msg.GroupSeq)
		}
		firstLine := strings.SplitN(strings.TrimSpace(msg.Body), "\n", 2)[0]
		rows = append(rows, tlRow{
			text:  fmt.Sprintf("%s %s%s", icon, seqTag, firstLine),
			style: st,
			hit:   hit,
		})
		return rows
	}

	alias := msg.SenderAlias
	if alias == "" {
		alias = msg.SenderType
	}
	isHuman := strings.EqualFold(msg.SenderType, "human") || strings.EqualFold(msg.SenderType, "user")
	isAdmin := false
	senderPane := msg.SenderPaneUID
	for _, mem := range m.members {
		if strings.EqualFold(mem.Alias, alias) {
			isAdmin = mem.Admin
			if senderPane == "" {
				senderPane = mem.PaneUID
			}
			break
		}
	}

	senderChip := "@" + alias
	if isAdmin {
		senderChip += " ★"
	}
	if !isHuman && senderPane != "" {
		senderChip += " ▸"
	}

	var meta []string
	if msg.GroupSeq > 0 {
		meta = append(meta, fmt.Sprintf("#%d", msg.GroupSeq))
	} else if msg.Code != "" {
		meta = append(meta, msg.Code)
	}
	if msg.Intent != "" {
		meta = append(meta, "["+msg.Intent+"]")
	}
	if msg.ReplyToSeq > 0 {
		meta = append(meta, fmt.Sprintf("re #%d", msg.ReplyToSeq))
	} else if msg.ReplyToCode != "" {
		meta = append(meta, "↳ "+msg.ReplyToCode)
	}
	if !msg.CreatedAt.IsZero() {
		meta = append(meta, msg.CreatedAt.Format("15:04"))
	}

	cardBG := th.Surface0
	bgFill := false
	leftBar := true
	barColor := th.Accent
	hdrSt := th.AccentStyle().Bold(true)
	if isHuman {
		barColor = th.Info
		hdrSt = th.InfoStyle().Bold(true)
	}
	if cat == msgCatDecision {
		cardBG = th.Surface1
		bgFill = true
		barColor = th.Success
		hdrSt = tcell.StyleDefault.Foreground(th.Success).Background(cardBG).Bold(true)
	} else if cat == msgCatSummary {
		cardBG = th.Surface1
		bgFill = true
		barColor = th.Accent
		hdrSt = tcell.StyleDefault.Foreground(th.Accent).Background(cardBG).Bold(true)
	}
	if selected {
		hdrSt = th.SelectionStyle().Bold(true)
	}

	var senderHit *timelineHitAction
	if !isHuman && senderPane != "" {
		senderHit = &timelineHitAction{kind: "sender_jump", senderPane: senderPane, senderName: alias, msg: msg}
	}
	rows = append(rows, tlRow{
		text:         strings.Join(meta, "  "),
		style:        hdrSt,
		leftBar:      leftBar,
		leftBarColor: barColor,
		bgFill:       bgFill,
		bgColor:      cardBG,
		senderChip:   senderChip,
		senderHit:    senderHit,
		hit:          &timelineHitAction{kind: "msg_menu", msg: msg},
	})

	// Markdown body.
	itemID := fmt.Sprintf("%s:%d:%s", m.activeGroupID, msg.Seq, msg.Code)
	mdLines := m.mdCache.RenderLines(itemID, msg.Body, contentW, th, md.RenderOpts{AgentOutput: true})
	for j := range mdLines {
		ln := mdLines[j]
		rows = append(rows, tlRow{
			mdLn:         &ln,
			leftBar:      bgFill,
			leftBarColor: barColor,
			bgFill:       bgFill,
			bgColor:      cardBG,
		})
	}

	// Clickable @file:L1-L2 attachment chips.
	if len(msg.Attachments) > 0 {
		rows = append(rows, tlRow{
			chips:        msg.Attachments,
			leftBar:      bgFill,
			leftBarColor: barColor,
			bgFill:       bgFill,
			bgColor:      cardBG,
		})
	}

	// Historical dispatch outcomes attached to this message (failures w/ Retry + folded Passed/Cancelled).
	if disps := m.historyDisp[msg.Code]; len(disps) > 0 {
		rows = m.appendDispatchOutcomeRows(rows, msg, disps, th)
	}

	rows = append(rows, tlRow{text: "", style: th.BaseStyle()})
	return rows
}

func (m *Model) appendDispatchOutcomeRows(rows []tlRow, msg appport.GroupMessageSummary, disps []appport.GroupDispatch, th theme.Theme) []tlRow {
	var passed, cancelled []string
	// Track latest dispatch per (member, pane) so [Retry] only appears on latest attempt.
	latestByKey := make(map[string]string, len(disps))
	for _, d := range disps {
		latestByKey[d.MemberID+":"+d.PaneUID] = d.ID
	}
	for _, d := range disps {
		st := strings.ToLower(strings.TrimSpace(d.Status))
		switch {
		case isQuietDispatchOutcome(d):
			if st == "skipped" {
				passed = append(passed, "@"+d.MemberAlias)
			} else {
				cancelled = append(cancelled, "@"+d.MemberAlias)
			}
		case st == "failed" || st == "timeout":
			reason := strings.TrimSpace(d.ErrorText)
			if reason == "" {
				reason = st
			}
			r := tlRow{
				text:  fmt.Sprintf("✗ @%s %s: %s", d.MemberAlias, st, reason),
				style: tcell.StyleDefault.Foreground(th.Error).Background(th.Surface0),
			}
			isHumanTrigger := strings.EqualFold(msg.SenderType, "human") || strings.EqualFold(msg.SenderType, "user")
			if isHumanTrigger && latestByKey[d.MemberID+":"+d.PaneUID] == d.ID {
				dCopy := d
				r.rightBtnLbl = "Retry"
				r.rightBtnTone = kit.ToneWarning
				r.rightBtnHit = &timelineHitAction{kind: "retry_dispatch", dispatch: dCopy}
			}
			rows = append(rows, r)
		}
	}
	if len(passed) > 0 || len(cancelled) > 0 {
		var parts []string
		if len(passed) > 0 {
			parts = append(parts, "Passed: "+strings.Join(passed, ", "))
		}
		if len(cancelled) > 0 {
			parts = append(parts, "Cancelled (winner): "+strings.Join(cancelled, ", "))
		}
		rows = append(rows, tlRow{
			text:  "· " + strings.Join(parts, " · "),
			style: th.MutedStyle(),
		})
	}
	return rows
}

func (m *Model) appendLiveDispatchRows(rows []tlRow, contentW int, th theme.Theme) []tlRow {
	if len(m.liveStates) == 0 {
		return rows
	}
	spin := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}[m.liveTickIdx%10]
	now := m.lastNow
	if now.IsZero() {
		now = time.Now()
	}
	for _, ls := range m.liveStates {
		isPerm := ls.Status == "permission" || ls.Phase == "permission"
		barColor := th.Info
		if isPerm {
			barColor = th.Warning
		}
		elapsed := ""
		if !ls.StartedAt.IsZero() {
			d := now.Sub(ls.StartedAt).Truncate(time.Second)
			if d < 0 {
				d = 0
			}
			elapsed = " · " + d.String()
		}
		phase := ls.PhaseLabel
		if phase == "" {
			phase = ls.Phase
		}
		glyph := spin
		if isPerm {
			glyph = "⚠"
		}
		lsCopy := ls
		hdr := tlRow{
			senderChip:   fmt.Sprintf("%s @%s ▸", glyph, ls.MemberAlias),
			senderHit:    &timelineHitAction{kind: "live_jump", live: lsCopy},
			text:         phase + elapsed,
			style:        tcell.StyleDefault.Foreground(barColor).Background(th.Surface1).Bold(true),
			leftBar:      true,
			leftBarColor: barColor,
			bgFill:       true,
			bgColor:      th.Surface1,
		}
		if contentW >= 34 {
			hdr.rightBtnLbl = "Stop"
			hdr.rightBtnTone = kit.ToneError
			hdr.rightBtnHit = &timelineHitAction{kind: "stop_live", live: lsCopy}
		}
		rows = append(rows, hdr)

		// 6-line tail window for ThinkingPreview.
		if tp := strings.TrimSpace(ls.ThinkingPreview); tp != "" {
			wrapped := render.WrapText(tp, max(12, contentW-2))
			if len(wrapped) > 6 {
				wrapped = wrapped[len(wrapped)-6:]
			}
			for _, ln := range wrapped {
				rows = append(rows, tlRow{
					text:         "  " + ln,
					style:        tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface1),
					leftBar:      true,
					leftBarColor: barColor,
					bgFill:       true,
					bgColor:      th.Surface1,
				})
			}
		}
		if ts := strings.TrimSpace(ls.ToolSummary); ts != "" {
			rows = append(rows, tlRow{
				text:         "↳ " + ts,
				style:        tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.Surface1),
				leftBar:      true,
				leftBarColor: barColor,
				bgFill:       true,
				bgColor:      th.Surface1,
			})
		}
		if rp := strings.TrimSpace(ls.ReplyPreview); rp != "" {
			mdLines := m.mdCache.RenderLines("live:"+ls.DispatchID+":"+fmt.Sprintf("%d", len(rp)), rp, contentW, th, md.RenderOpts{AgentOutput: true})
			for j := range mdLines {
				ln := mdLines[j]
				rows = append(rows, tlRow{
					mdLn:         &ln,
					leftBar:      true,
					leftBarColor: barColor,
					bgFill:       true,
					bgColor:      th.Surface1,
				})
			}
		}
		if isPerm {
			pt := strings.TrimSpace(ls.PermissionText)
			if pt == "" {
				pt = "Approval required"
			}
			rows = append(rows, tlRow{
				text:         fmt.Sprintf("⚠ %s · Click to open @%s", pt, ls.MemberAlias),
				style:        tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface1).Bold(true),
				leftBar:      true,
				leftBarColor: th.Warning,
				bgFill:       true,
				bgColor:      th.Surface1,
				hit:          &timelineHitAction{kind: "live_jump", live: lsCopy},
			})
		}
		rows = append(rows, tlRow{text: "", style: th.BaseStyle()})
	}
	return rows
}

func (m *Model) paintTimelineRow(c *render.Canvas, rect layout.Rect, row tlRow, contentW int, th theme.Theme, ctx pane.Context, rowIdx int) {
	if row.bgFill {
		c.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(row.bgColor))
	}
	x := rect.X + 1
	endX := rect.X + rect.W
	if row.leftBar {
		barBG := th.Surface0
		if row.bgFill {
			barBG = row.bgColor
		}
		c.SetCell(rect.X, rect.Y, '┃', tcell.StyleDefault.Foreground(row.leftBarColor).Background(barBG).Bold(true))
		x = rect.X + 2
	}

	if row.rightBtnLbl != "" && row.rightBtnHit != nil {
		bw := kit.MeasureButton(row.rightBtnLbl)
		if endX-bw > x+4 {
			bx := endX - bw
			btnRect := layout.Rect{X: bx, Y: rect.Y, W: bw, H: 1}
			hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
			hitID := fmt.Sprintf("%s:tlbtn:%d", m.paneUID, rowIdx)
			kit.DrawButton(c, m.hits, bx, rect.Y, bw, kit.ButtonSpec{
				ID: hitID, Label: row.rightBtnLbl, Tone: row.rightBtnTone, Hovered: hovered, ZIndex: 20,
			}, th)
			m.hits.Add(render.HitTarget{Rect: btnRect, Kind: render.HitButton, ID: hitID, Data: *row.rightBtnHit, ZIndex: 22})
			endX = bx - 1
		}
	}

	if len(row.chips) > 0 {
		cx := x
		for ci, att := range row.chips {
			lbl := formatGroupFileRef(att)
			w := render.MeasureWidth(lbl) + 2
			if cx+w > endX {
				rem := fmt.Sprintf("+%d", len(row.chips)-ci)
				c.DrawText(cx, rect.Y, max(0, endX-cx), rem, th.MutedStyle())
				break
			}
			chipRect := layout.Rect{X: cx, Y: rect.Y, W: w, H: 1}
			st := tcell.StyleDefault.Foreground(th.Info).Background(th.Surface2)
			c.DrawText(cx, rect.Y, w, " "+lbl+" ", st)
			m.hits.Add(render.HitTarget{
				Rect:   chipRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:file:%d:%d", m.paneUID, rowIdx, ci),
				Data:   timelineHitAction{kind: "open_file", fileRef: att},
				ZIndex: 18,
			})
			cx += w + 1
		}
		return
	}

	if row.mdLn != nil {
		kit.DrawRenderedLine(c, layout.Rect{X: x, Y: rect.Y, W: min(contentW, max(1, endX-x)), H: 1}, *row.mdLn)
		return
	}

	if row.senderChip != "" {
		sw := c.DrawText(x, rect.Y, max(0, endX-x), row.senderChip, row.style)
		if row.senderHit != nil && sw > 0 {
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: x, Y: rect.Y, W: sw, H: 1},
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:sender:%d", m.paneUID, rowIdx),
				Data:   *row.senderHit,
				ZIndex: 18,
			})
		}
		x += sw + 2
		if row.text != "" && x < endX {
			metaSt := th.MutedStyle()
			if row.bgFill {
				metaSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(row.bgColor)
			}
			c.DrawTextEllipsis(x, rect.Y, endX-x, row.text, metaSt)
		}
		if row.hit != nil && x < endX {
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: x, Y: rect.Y, W: max(1, endX-x), H: 1},
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:tlrow:%d", m.paneUID, rowIdx),
				Data:   *row.hit,
				ZIndex: 15,
			})
		}
		return
	}

	if row.text != "" && x < endX {
		c.DrawTextEllipsis(x, rect.Y, endX-x, row.text, row.style)
	}
	if row.hit != nil {
		m.hits.Add(render.HitTarget{
			Rect:   layout.Rect{X: rect.X, Y: rect.Y, W: max(1, endX-rect.X), H: 1},
			Kind:   render.HitButton,
			ID:     fmt.Sprintf("%s:tlrow:%d", m.paneUID, rowIdx),
			Data:   *row.hit,
			ZIndex: 14,
		})
	}
}

func formatGroupFileRef(att appport.GroupFileRef) string {
	if att.StartLine > 0 && att.EndLine > att.StartLine {
		return fmt.Sprintf("@%s:L%d-L%d", att.Path, att.StartLine, att.EndLine)
	}
	if att.StartLine > 0 {
		return fmt.Sprintf("@%s:L%d", att.Path, att.StartLine)
	}
	return "@" + att.Path
}
