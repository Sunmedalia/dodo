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

func (m *Model) appendMessageRows(rows []tlRow, msg appport.GroupMessageSummary, idx, contentW int, intentByCode map[string]string, th theme.Theme, ctx pane.Context) []tlRow {
	cat := classifyGroupMessage(msg, intentByCode)
	selected := m.focus == focusTimeline && idx == m.selectedMsg

	// Compact 1-line event rows for task receipts, council stages, callbacks, summary triggers, quiet system notices.
	if cat == msgCatTask || cat == msgCatCouncilStage || cat == msgCatCallback || cat == msgCatSummaryTrigger || cat == msgCatSystemQuiet {
		icon := uiGlyph(ctx, "·", "-")
		fg := th.TextMuted
		hit := &timelineHitAction{kind: "msg_menu", msg: msg, msgIdx: idx}
		bodyLine := strings.Join(strings.Fields(msg.Body), " ")
		displayText := bodyLine
		switch cat {
		case msgCatSummaryTrigger:
			icon = uiGlyph(ctx, "◈", "#")
			fg = th.Accent
			target := ""
			if len(msg.Mentions) > 0 {
				target = " " + uiGlyph(ctx, "→", "->") + " @" + strings.Join(msg.Mentions, " @")
			}
			displayText = "Summary requested" + target
		case msgCatTask:
			low := strings.ToLower(bodyLine)
			switch {
			case strings.Contains(low, "succeeded"):
				icon, fg = uiGlyph(ctx, "✓", "+"), th.Success
			case strings.Contains(low, "failed") || strings.Contains(low, "cancelled") || strings.Contains(low, "error"):
				icon, fg = uiGlyph(ctx, "✗", "x"), th.Error
			case strings.Contains(low, "blocked") || strings.Contains(low, "unconfirmed"):
				icon, fg = uiGlyph(ctx, "⚠", "!"), th.Warning
			default:
				icon, fg = uiGlyph(ctx, "⚙", "*"), th.Info
			}
			hit = &timelineHitAction{kind: "open_tasks", msg: msg, msgIdx: idx}
		case msgCatCouncilStage:
			icon = uiGlyph(ctx, "◆", "*")
			fg = th.Accent
			displayText = "Council · " + bodyLine
		case msgCatCallback:
			if strings.HasPrefix(strings.ToLower(bodyLine), "goal ") {
				icon = uiGlyph(ctx, "◎", "o")
				fg = th.Success
			} else {
				icon = uiGlyph(ctx, "↩", "<")
				fg = th.Info
			}
		}
		st := tcell.StyleDefault.Foreground(fg).Background(th.Surface0)
		if selected {
			st = th.SelectionStyle()
		}
		seqTag := ""
		if msg.GroupSeq > 0 {
			seqTag = fmt.Sprintf("#%d", msg.GroupSeq)
		}
		rows = append(rows, tlRow{
			msgIdx:    idx,
			dotGlyph:  icon,
			dotColor:  fg,
			text:      displayText,
			rightMeta: seqTag,
			style:     st,
			hit:       hit,
		})
		return rows
	}

	isHuman := isHumanSenderType(msg.SenderType)
	alias := strings.TrimSpace(msg.SenderAlias)
	if alias == "" {
		if isHuman && strings.TrimSpace(ctx.UserName) != "" {
			alias = strings.TrimSpace(ctx.UserName)
		} else if isHuman {
			alias = "you"
		} else {
			alias = msg.SenderType
		}
	}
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

	var senderChip string
	if isHuman {
		senderChip = alias
	} else {
		senderChip = "@" + alias
		if isAdmin {
			senderChip += " " + uiGlyph(ctx, "★", "*")
		}
		if senderPane != "" {
			senderChip += " " + uiGlyph(ctx, "▸", ">")
		}
	}

	var meta []string
	if msg.ReplyToSeq > 0 {
		meta = append(meta, fmt.Sprintf("re #%d", msg.ReplyToSeq))
	} else if msg.ReplyToCode != "" {
		meta = append(meta, uiGlyph(ctx, "↳ ", "-> ")+msg.ReplyToCode)
	}
	if msg.GroupSeq > 0 {
		meta = append(meta, fmt.Sprintf("#%d", msg.GroupSeq))
	} else if msg.Code != "" {
		meta = append(meta, msg.Code)
	}
	if !msg.CreatedAt.IsZero() {
		meta = append(meta, msg.CreatedAt.Format("15:04"))
	}

	cardBG := th.Surface0
	bgFill := false
	aliasCol := m.aliasColor(alias, msg.SenderType, th)
	barColor := aliasCol
	hdrSt := tcell.StyleDefault.Foreground(aliasCol).Background(cardBG).Bold(true)

	// Consistent vertical spine geometry:
	// - Human messages: Accent ▎ spine on header + body (anchors conversation turns)
	// - Agent messages: colored ● dot at spineX on header directly aligned above │ body spine
	// - Decision / Summary: thick ┃ spine + subtle cardTintBG surface fill
	hdrLeftBar := isHuman
	hdrLeftRune := uiRune(ctx, '▎', '|')
	hdrDot := ""
	if !isHuman && !strings.EqualFold(msg.SenderType, "system") {
		hdrDot = uiGlyph(ctx, "●", "*")
	}
	bodyRail := isHuman || (!strings.EqualFold(msg.SenderType, "system"))
	bodyRailRune := uiRune(ctx, '│', '|')
	if isHuman {
		bodyRailRune = uiRune(ctx, '▎', '|')
	}

	if cat == msgCatDecision {
		cardBG = cardTintBG(th)
		bgFill = true
		hdrLeftBar = true
		hdrDot = ""
		hdrLeftRune = uiRune(ctx, '┃', '|')
		bodyRail = true
		bodyRailRune = uiRune(ctx, '┃', '|')
		barColor = th.Success
		hdrSt = tcell.StyleDefault.Foreground(th.Success).Background(cardBG).Bold(true)
	} else if cat == msgCatSummary {
		cardBG = cardTintBG(th)
		bgFill = true
		hdrLeftBar = true
		hdrDot = ""
		hdrLeftRune = uiRune(ctx, '┃', '|')
		bodyRail = true
		bodyRailRune = uiRune(ctx, '┃', '|')
		barColor = th.Accent
		hdrSt = tcell.StyleDefault.Foreground(th.Accent).Background(cardBG).Bold(true)
	}
	if selected {
		hdrSt = th.SelectionStyle().Bold(true)
		hdrLeftBar = true
		hdrDot = ""
		hdrLeftRune = uiRune(ctx, '▌', '>')
		bodyRail = true
		bodyRailRune = uiRune(ctx, '▌', '>')
		barColor = th.Accent
	}

	badgeText := ""
	badgeSt := tcell.StyleDefault.Foreground(th.Info).Background(cardBG)
	intentLow := strings.ToLower(strings.TrimSpace(msg.Intent))
	switch {
	case intentLow == "decision" || cat == msgCatDecision:
		badgeText = uiGlyph(ctx, "★ decision", "* decision")
		badgeSt = tcell.StyleDefault.Foreground(th.Success).Background(cardBG).Bold(true)
	case intentLow == "summary" || cat == msgCatSummary:
		badgeText = uiGlyph(ctx, "◈ summary", "# summary")
		badgeSt = tcell.StyleDefault.Foreground(th.Accent).Background(cardBG).Bold(true)
	case intentLow == "critique" || cat == msgCatCritiqueReply:
		badgeText = uiGlyph(ctx, "⚑ critique", "! critique")
		badgeSt = tcell.StyleDefault.Foreground(th.Warning).Background(cardBG).Bold(true)
	case intentLow == "council":
		badgeText = uiGlyph(ctx, "◆ council", "* council")
		badgeSt = tcell.StyleDefault.Foreground(th.Accent).Background(cardBG).Bold(true)
	case intentLow == "goal" || cat == msgCatGoal:
		badgeText = uiGlyph(ctx, "◎ goal", "o goal")
		badgeSt = tcell.StyleDefault.Foreground(th.Success).Background(cardBG).Bold(true)
	case intentLow == "callback":
		badgeText = uiGlyph(ctx, "↩ report-back", "<- report-back")
		badgeSt = tcell.StyleDefault.Foreground(th.Info).Background(cardBG)
	case intentLow == "any":
		badgeText = uiGlyph(ctx, "⚡ any", "> any")
		badgeSt = tcell.StyleDefault.Foreground(th.Accent).Background(cardBG).Bold(true)
	case intentLow == "discuss":
		badgeText = uiGlyph(ctx, "→ discuss", "-> discuss")
		badgeSt = tcell.StyleDefault.Foreground(th.Info).Background(cardBG).Bold(true)
	case intentLow == "handoff":
		badgeText = uiGlyph(ctx, "↳ handoff", "-> handoff")
		badgeSt = tcell.StyleDefault.Foreground(th.Info).Background(cardBG)
	case intentLow != "":
		badgeText = intentLow
	}
	if selected {
		badgeSt = badgeSt.Background(th.SurfaceAccent)
	}

	mentionsText := ""
	if len(msg.Mentions) > 0 && intentLow != "decision" && (isHuman || intentLow == "handoff") {
		mentionsText = uiGlyph(ctx, "→ ", "-> ") + "@" + strings.Join(msg.Mentions, " @")
	}

	var senderHit *timelineHitAction
	if !isHuman && senderPane != "" {
		senderHit = &timelineHitAction{kind: "sender_jump", senderPane: senderPane, senderName: alias, msg: msg, msgIdx: idx}
	}
	hdrBG := cardBG
	hdrFill := bgFill
	if selected {
		hdrBG = th.SurfaceAccent
		hdrFill = true
	}
	rows = append(rows, tlRow{
		msgIdx:       idx,
		style:        hdrSt,
		dotGlyph:     hdrDot,
		dotColor:     aliasCol,
		leftBar:      hdrLeftBar,
		leftBarRune:  hdrLeftRune,
		leftBarColor: barColor,
		bgFill:       hdrFill,
		bgColor:      hdrBG,
		senderChip:   senderChip,
		senderHit:    senderHit,
		badgeText:    badgeText,
		badgeStyle:   badgeSt,
		mentionsText: mentionsText,
		rightMeta:    strings.Join(meta, "  "),
		hit:          &timelineHitAction{kind: "msg_menu", msg: msg, msgIdx: idx},
	})

	itemID := fmt.Sprintf("%s:%d:%s", m.activeGroupID, msg.Seq, msg.Code)
	mdLines := m.mdCache.RenderLines(itemID, msg.Body, contentW, th, md.RenderOpts{AgentOutput: true})
	for j := range mdLines {
		ln := mdLines[j]
		rows = append(rows, tlRow{
			msgIdx:       idx,
			mdLn:         &ln,
			leftBar:      bodyRail,
			leftBarRune:  bodyRailRune,
			leftBarColor: barColor,
			bgFill:       bgFill,
			bgColor:      cardBG,
		})
	}

	// Clickable @file:L1-L2 attachment chips.
	if len(msg.Attachments) > 0 {
		rows = append(rows, tlRow{
			msgIdx:       idx,
			chips:        msg.Attachments,
			leftBar:      bodyRail,
			leftBarRune:  bodyRailRune,
			leftBarColor: barColor,
			bgFill:       bgFill,
			bgColor:      cardBG,
		})
	}

	// Historical dispatch outcomes attached to this message (failures w/ Retry + folded Passed/Cancelled).
	if disps := m.historyDisp[msg.Code]; len(disps) > 0 {
		rows = m.appendDispatchOutcomeRows(rows, msg, idx, disps, th, ctx)
	}

	rows = append(rows, tlRow{msgIdx: -1, text: "", style: th.BaseStyle()})
	return rows
}

func (m *Model) appendDispatchOutcomeRows(rows []tlRow, msg appport.GroupMessageSummary, idx int, disps []appport.GroupDispatch, th theme.Theme, ctx pane.Context) []tlRow {
	var passed, cancelled []string
	latestByKey := make(map[string]string, len(disps))
	for _, d := range disps {
		latestByKey[d.MemberID+":"+d.PaneUID] = d.ID
	}
	errGlyph := uiGlyph(ctx, "✗", "x")
	for _, d := range disps {
		st := strings.ToLower(strings.TrimSpace(d.Status))
		switch {
		case isQuietDispatchOutcome(d):
			if st == "skipped" || st == "passed" {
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
				msgIdx: idx,
				text:   fmt.Sprintf("%s @%s %s: %s", errGlyph, d.MemberAlias, st, reason),
				style:  tcell.StyleDefault.Foreground(th.Error).Background(th.Surface0),
			}
			isHumanTrigger := strings.EqualFold(msg.SenderType, "human") || strings.EqualFold(msg.SenderType, "user")
			if isHumanTrigger && latestByKey[d.MemberID+":"+d.PaneUID] == d.ID {
				dCopy := d
				r.rightBtnLbl = "Retry"
				r.rightBtnTone = kit.ToneWarning
				r.rightBtnHit = &timelineHitAction{kind: "retry_dispatch", dispatch: dCopy, msgIdx: idx}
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
			msgIdx: idx,
			text:   uiGlyph(ctx, "· ", "- ") + strings.Join(parts, " · "),
			style:  th.MutedStyle(),
		})
	}
	return rows
}

func (m *Model) appendLiveDispatchRows(rows []tlRow, contentW int, th theme.Theme, ctx pane.Context) []tlRow {
	liveList := make([]appport.GroupDispatchLive, 0, len(m.liveStates)+len(m.dispatches))
	seen := make(map[string]bool, len(m.liveStates))
	for _, ls := range m.liveStates {
		seen[ls.DispatchID] = true
		liveList = append(liveList, ls)
	}
	for _, d := range m.dispatches {
		if isTerminalDispatch(d.Status) || seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		phase := strings.ToLower(strings.TrimSpace(d.Status))
		phaseLbl := "Thinking…"
		switch phase {
		case "queued":
			phaseLbl = "Queued"
		case "delivering":
			phaseLbl = "Delivering…"
		case "permission":
			phaseLbl = "Waiting approval"
		default:
			phase = "thinking"
		}
		liveList = append(liveList, appport.GroupDispatchLive{
			DispatchID:     d.ID,
			MemberID:       d.MemberID,
			MemberAlias:    d.MemberAlias,
			PaneUID:        d.PaneUID,
			TriggerMsgCode: d.TriggerMsgCode,
			Status:         d.Status,
			Phase:          phase,
			PhaseLabel:     phaseLbl,
			StartedAt:      d.StartedAt,
		})
	}
	if len(liveList) == 0 {
		return rows
	}

	tint := cardTintBG(th)
	spin := spinGlyph(ctx, m.liveTickIdx)
	now := m.lastNow
	if now.IsZero() {
		now = time.Now()
	}
	multiLive := len(liveList) > 1
	for _, ls := range liveList {
		isPerm := ls.Status == "permission" || ls.Phase == "permission"
		aliasCol := m.aliasColor(ls.MemberAlias, "agent", th)
		barColor := aliasCol
		railRune := uiRune(ctx, '│', '|')
		if isPerm {
			barColor = th.Warning
			railRune = uiRune(ctx, '┃', '|')
		}
		elapsed := formatLiveElapsed(ls.StartedAt, now)
		phase := ls.PhaseLabel
		if phase == "" {
			phase = ls.Phase
		}
		glyph := spin
		if isPerm {
			glyph = uiGlyph(ctx, "⚠", "!")
		} else if ls.Phase == "queued" {
			glyph = uiGlyph(ctx, "◔", "o")
		}
		lsCopy := ls
		hdr := tlRow{
			msgIdx:       -1,
			senderChip:   fmt.Sprintf("%s @%s %s", glyph, ls.MemberAlias, uiGlyph(ctx, "▸", ">")),
			senderHit:    &timelineHitAction{kind: "live_jump", live: lsCopy, msgIdx: -1},
			text:         phase,
			rightMeta:    elapsed,
			style:        tcell.StyleDefault.Foreground(barColor).Background(tint).Bold(true),
			leftBar:      true,
			leftBarRune:  railRune,
			leftBarColor: barColor,
			bgFill:       true,
			bgColor:      tint,
		}
		if contentW >= 34 && !isPerm {
			hdr.rightBtnLbl = "Stop"
			hdr.rightBtnTone = kit.ToneError
			hdr.rightBtnHit = &timelineHitAction{kind: "stop_live", live: lsCopy, msgIdx: -1}
		}
		rows = append(rows, hdr)

		bodyAdded := false
		if isPerm {
			pt := strings.TrimSpace(ls.PermissionText)
			if pt == "" {
				pt = "Waiting for approval"
			}
			rows = append(rows, tlRow{
				msgIdx:       -1,
				text:         fmt.Sprintf("%s %s · click to open @%s", uiGlyph(ctx, "⚠", "!"), pt, ls.MemberAlias),
				style:        tcell.StyleDefault.Foreground(th.Warning).Background(tint).Bold(true),
				leftBar:      true,
				leftBarRune:  uiRune(ctx, '┃', '|'),
				leftBarColor: th.Warning,
				bgFill:       true,
				bgColor:      tint,
				hit:          &timelineHitAction{kind: "live_jump", live: lsCopy, msgIdx: -1},
			})
			bodyAdded = true
		}

		rp := strings.TrimSpace(ls.ReplyPreview)
		// Show concise 3-line thinking tail only while reply has not started streaming yet.
		if rp == "" {
			if tp := strings.TrimSpace(ls.ThinkingPreview); tp != "" {
				wrapped := render.WrapText(tp, max(12, contentW-2))
				if len(wrapped) > 3 {
					wrapped = wrapped[len(wrapped)-3:]
				}
				for _, ln := range wrapped {
					rows = append(rows, tlRow{
						msgIdx:       -1,
						text:         ln,
						style:        tcell.StyleDefault.Foreground(th.TextMuted).Background(tint),
						leftBar:      true,
						leftBarRune:  railRune,
						leftBarColor: barColor,
						bgFill:       true,
						bgColor:      tint,
					})
				}
				bodyAdded = true
			}
		}
		if ts := strings.TrimSpace(ls.ToolSummary); ts != "" {
			rows = append(rows, tlRow{
				msgIdx:       -1,
				text:         uiGlyph(ctx, "↳ ", "-> ") + ts,
				style:        tcell.StyleDefault.Foreground(th.Info).Background(tint),
				leftBar:      true,
				leftBarRune:  railRune,
				leftBarColor: barColor,
				bgFill:       true,
				bgColor:      tint,
			})
			bodyAdded = true
		}
		if rp != "" {
			mdLines := m.mdCache.RenderLines("live:"+ls.DispatchID+":"+fmt.Sprintf("%d", len(rp)), rp, contentW, th, md.RenderOpts{AgentOutput: true})
			if multiLive && len(mdLines) > 8 {
				mdLines = mdLines[len(mdLines)-8:]
			}
			for j := range mdLines {
				ln := mdLines[j]
				rows = append(rows, tlRow{
					msgIdx:       -1,
					mdLn:         &ln,
					leftBar:      true,
					leftBarRune:  railRune,
					leftBarColor: barColor,
					bgFill:       true,
					bgColor:      tint,
				})
			}
			bodyAdded = true
		}
		if !bodyAdded {
			waitText := fmt.Sprintf("Waiting for @%s… · click to inspect pane", ls.MemberAlias)
			switch ls.Phase {
			case "queued":
				waitText = "Waiting in queue…"
			case "delivering":
				waitText = fmt.Sprintf("Delivering prompt to @%s…", ls.MemberAlias)
			}
			rows = append(rows, tlRow{
				msgIdx:       -1,
				text:         waitText,
				style:        tcell.StyleDefault.Foreground(th.TextMuted).Background(tint),
				leftBar:      true,
				leftBarRune:  railRune,
				leftBarColor: barColor,
				bgFill:       true,
				bgColor:      tint,
				hit:          &timelineHitAction{kind: "live_jump", live: lsCopy, msgIdx: -1},
			})
		}
		rows = append(rows, tlRow{msgIdx: -1, text: "", style: th.BaseStyle()})
	}
	return rows
}

func (m *Model) paintTimelineRow(c *render.Canvas, rect layout.Rect, row tlRow, contentW int, th theme.Theme, ctx pane.Context, rowIdx int) {
	spineX := rect.X + 1
	x := rect.X + 3
	endX := rect.X + rect.W
	if rect.W <= 4 {
		spineX = rect.X
		x = rect.X + 1
	}

	if row.bgFill {
		fillRect := layout.Rect{X: spineX, Y: rect.Y, W: max(1, endX-spineX), H: 1}
		c.Fill(fillRect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(row.bgColor))
	}

	rowBG := th.Surface0
	if row.bgFill {
		rowBG = row.bgColor
	}

	if row.leftBar {
		barCh := row.leftBarRune
		if barCh == 0 {
			barCh = uiRune(ctx, '┃', '|')
		}
		c.SetCell(spineX, rect.Y, barCh, tcell.StyleDefault.Foreground(row.leftBarColor).Background(rowBG).Bold(barCh == '┃' || barCh == '▌'))
	} else if row.dotGlyph != "" {
		c.DrawText(spineX, rect.Y, 1, row.dotGlyph, tcell.StyleDefault.Foreground(row.dotColor).Background(rowBG).Bold(true))
	}

	// Full-width subtle hairline for round dividers.
	if row.fullRule {
		tx := spineX
		hovered := ctx.HasHover && rect.Contains(ctx.HoverX, ctx.HoverY)
		st := row.style
		if hovered {
			st = th.AccentStyle()
		}
		tw := c.DrawTextEllipsis(tx, rect.Y, max(1, endX-tx), row.text, st)
		if tx+tw+1 < endX {
			c.DrawHLine(tx+tw+1, rect.Y, endX-(tx+tw+1), uiRune(ctx, '─', '-'), th.RuleStyle())
		}
		if row.hit != nil {
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: spineX, Y: rect.Y, W: max(1, endX-spineX), H: 1},
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:tlrow:%d", m.paneUID, rowIdx),
				Data:   *row.hit,
				ZIndex: 14,
			})
		}
		return
	}

	if row.rightBtnLbl != "" && row.rightBtnHit != nil {
		bw := kit.MeasureButton(row.rightBtnLbl)
		if endX-bw > x+4 {
			bx := endX - bw
			btnRect := layout.Rect{X: bx, Y: rect.Y, W: bw, H: 1}
			hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
			hitID := fmt.Sprintf("%s:tlbtn:%d", m.paneUID, rowIdx)
			kit.DrawButton(c, m.hits, bx, rect.Y, bw, kit.ButtonSpec{
				ID: hitID, Label: row.rightBtnLbl, Tone: row.rightBtnTone, Hovered: hovered, ZIndex: 22, Data: *row.rightBtnHit,
			}, th)
			endX = bx - 1
		}
	}

	if row.rightMeta != "" {
		mw := render.MeasureWidth(row.rightMeta)
		if endX-mw > x+6 {
			mx := endX - mw
			metaSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
			c.DrawText(mx, rect.Y, mw, row.rightMeta, metaSt)
			if row.hit != nil {
				m.hits.Add(render.HitTarget{
					Rect:   layout.Rect{X: mx, Y: rect.Y, W: mw, H: 1},
					Kind:   render.HitButton,
					ID:     fmt.Sprintf("%s:tlmeta:%d", m.paneUID, rowIdx),
					Data:   *row.hit,
					ZIndex: 17,
				})
			}
			endX = mx - 2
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
			chipBG := th.Surface2
			if ctx.HasHover && chipRect.Contains(ctx.HoverX, ctx.HoverY) {
				chipBG = th.SurfaceAccent
			}
			st := tcell.StyleDefault.Foreground(th.Info).Background(chipBG)
			c.DrawText(cx, rect.Y, w, " "+lbl+" ", st)
			m.hits.Add(render.HitTarget{
				Rect:   chipRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:file:%d:%d", m.paneUID, rowIdx, ci),
				Data:   timelineHitAction{kind: "open_file", fileRef: att, msgIdx: row.msgIdx},
				ZIndex: 18,
			})
			cx += w + 1
		}
		return
	}

	if row.mdLn != nil {
		mdRect := layout.Rect{X: x, Y: rect.Y, W: min(contentW, max(1, endX-x)), H: 1}
		if row.bgFill {
			kit.DrawRenderedLineOnBG(c, mdRect, *row.mdLn, th.Surface0, rowBG)
		} else {
			kit.DrawRenderedLine(c, mdRect, *row.mdLn)
		}
		if row.msgIdx >= 0 {
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: rect.X, Y: rect.Y, W: max(1, endX-rect.X), H: 1},
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:tlsel:%d", m.paneUID, rowIdx),
				Data:   timelineHitAction{kind: "select_msg", msgIdx: row.msgIdx},
				ZIndex: 12,
			})
		}
		return
	}

	if row.senderChip != "" {
		if row.hit != nil && endX > rect.X {
			m.hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: rect.X, Y: rect.Y, W: max(1, endX-rect.X), H: 1},
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:tlrow:%d", m.paneUID, rowIdx),
				Data:   *row.hit,
				ZIndex: 15,
			})
		}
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
		if row.badgeText != "" && x < endX {
			bw := c.DrawText(x, rect.Y, endX-x, row.badgeText, row.badgeStyle)
			x += bw + 2
		}
		if row.mentionsText != "" && x < endX {
			metaSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
			mw := c.DrawTextEllipsis(x, rect.Y, endX-x, row.mentionsText, metaSt)
			x += mw + 2
		}
		if row.text != "" && x < endX {
			metaSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
			c.DrawTextEllipsis(x, rect.Y, endX-x, row.text, metaSt)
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
	} else if row.msgIdx >= 0 {
		m.hits.Add(render.HitTarget{
			Rect:   layout.Rect{X: rect.X, Y: rect.Y, W: max(1, endX-rect.X), H: 1},
			Kind:   render.HitButton,
			ID:     fmt.Sprintf("%s:tlsel:%d", m.paneUID, rowIdx),
			Data:   timelineHitAction{kind: "select_msg", msgIdx: row.msgIdx},
			ZIndex: 12,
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
