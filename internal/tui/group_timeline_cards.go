package tui

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
)

func (c *groupController) buildGroupLiveBodyRows(live core.GroupDispatchLive, bodyW int) []renderedLine {
	a := c.a
	dimSt := a.agentCtrl.processDimStyle()
	var rows []renderedLine
	if live.Phase == "permission" {
		msg := strings.TrimSpace(live.PermissionText)
		if msg == "" {
			msg = "Waiting for approval"
		}
		label := fmt.Sprintf("⚠ %s  ·  Click to open @%s", msg, live.MemberAlias)
		if a.ascii {
			label = fmt.Sprintf("! %s  -  Click to open @%s", msg, live.MemberAlias)
		}
		st := a.styles.WarningPill
		rows = append(rows, renderedLine{text: a.fit(label, bodyW), style: st, fill: true})
		return rows
	}

	if strings.TrimSpace(live.ReplyPreview) != "" {
		if live.ToolSummary != "" {
			dot := "◌ "
			if a.ascii {
				dot = "~ "
			}
			rows = append(rows, renderedLine{text: a.fit(dot+live.ToolSummary, bodyW), style: dimSt})
		}
		streamRows := a.agentCtrl.transcriptRows(core.TranscriptItem{Kind: core.ItemAssistant, Text: live.ReplyPreview}, bodyW, "", true)
		rows = append(rows, streamRows...)
		return rows
	}

	// Thinking / Tool / Delivering / Queued states.
	if tp := strings.TrimSpace(live.ThinkingPreview); tp != "" {
		wrapped := wrapWordText(tp, max(1, bodyW-2))
		const maxThinkLines = 4
		truncated := false
		if len(wrapped) > maxThinkLines {
			wrapped = wrapped[len(wrapped)-maxThinkLines:]
			truncated = true
		}
		for i, line := range wrapped {
			prefix := "  "
			if i == 0 && truncated {
				prefix = "… "
				if a.ascii {
					prefix = ". "
				}
			}
			rows = append(rows, renderedLine{text: a.fit(prefix+line, bodyW), style: dimSt})
		}
	}
	if ts := strings.TrimSpace(live.ToolSummary); ts != "" {
		prefix := "↳ "
		if a.ascii {
			prefix = "-> "
		}
		rows = append(rows, renderedLine{text: a.fit(prefix+ts, bodyW), style: a.styles.Info})
	}
	if len(rows) == 0 {
		waitText := ""
		switch live.Phase {
		case "queued":
			waitText = "Waiting in queue…"
		case "delivering":
			waitText = fmt.Sprintf("Delivering prompt to @%s…", live.MemberAlias)
		default:
			waitText = fmt.Sprintf("Waiting for @%s… · click @%s to inspect pane", live.MemberAlias, live.MemberAlias)
		}
		rows = append(rows, renderedLine{text: a.fit(a.cleanASCII(waitText), bodyW), style: dimSt})
	}
	return rows
}

func (c *groupController) drawGroupLiveCard(r core.Rect, y, bodyW int, g group.Group, v *groupPaneView, b groupMessageBlock) {
	a := c.a
	live := b.live
	d := b.liveDispatch
	aliasCol := c.groupAliasColor(live.MemberAlias)
	rowW := max(0, r.W-2)

	if y >= r.Y && y < r.Y+r.H {
		bg := a.styles.Base
		if live.Phase == "permission" {
			bg = a.styles.Surface
			a.fill(core.Rect{X: r.X + 1, Y: y, W: rowW, H: 1}, bg)
		}
		glyph := spinnerGlyph(a.animFrame, a.ascii)
		glyphSt := bg.Foreground(a.palette.Info)
		phaseSt := bg.Foreground(a.palette.Info)
		switch live.Phase {
		case "permission":
			glyph = "⚠"
			if a.ascii {
				glyph = "!"
			}
			glyphSt = bg.Foreground(a.palette.Warning).Bold(true)
			phaseSt = bg.Foreground(a.palette.Warning).Bold(true)
		case "queued":
			glyph = "◔"
			if a.ascii {
				glyph = "~"
			}
			glyphSt = bg.Foreground(a.palette.Muted)
			phaseSt = bg.Foreground(a.palette.Muted)
		case "delivering":
			glyphSt = bg.Foreground(a.palette.Muted)
			phaseSt = bg.Foreground(a.palette.Muted)
		case "thinking":
			glyphSt = bg.Foreground(a.palette.Accent)
			phaseSt = bg.Foreground(a.palette.Accent)
		case "writing":
			glyphSt = bg.Foreground(a.palette.Success)
			phaseSt = bg.Foreground(a.palette.Success)
		}

		// Right-aligned elapsed timer + optional Stop button.
		endX := r.X + 1 + rowW
		if rowW >= 36 && live.Phase != "permission" {
			stopLbl := "[Stop]"
			sw := displayWidth(stopLbl)
			sx := endX - sw
			a.put(sx, y, sw, stopLbl, bg.Foreground(a.palette.Muted))
			a.registerClick(core.Rect{X: sx, Y: y, W: sw, H: 1}, func() {
				c.groupStop(g.ID, v.roundRef, d.MemberAlias)
			})
			endX = sx - 2
		}
		if elapsed := formatLiveElapsed(live.StartedAt); elapsed != "" && endX-(r.X+1) > len(elapsed)+10 {
			ew := len(elapsed)
			endX -= ew
			a.put(endX, y, ew, elapsed, bg.Foreground(a.palette.Muted))
			endX -= 2
		}

		x := r.X + 1
		x += a.put(x, y, max(0, endX-x), glyph+" ", glyphSt)
		aliasStr := "@" + live.MemberAlias
		aw := a.put(x, y, max(0, endX-x), a.fit(aliasStr, max(0, endX-x)), bg.Foreground(aliasCol).Bold(true))
		if d.PaneUID != "" && aw > 0 {
			a.registerClick(core.Rect{X: x, Y: y, W: aw, H: 1}, func() { c.focusPaneByUID(d.PaneUID) })
		}
		x += aw
		phaseText := a.cleanASCII(live.PhaseLabel)
		if endX-x > 3 && phaseText != "" {
			a.put(x, y, max(0, endX-x), a.fit("  "+phaseText, max(0, endX-x)), phaseSt)
		}
	}

	y++
	rail := a.glyphs().v
	railSt := a.styles.Base.Foreground(aliasCol)
	if live.Phase == "permission" {
		rail = "┃"
		if a.ascii {
			rail = "|"
		}
		railSt = a.styles.Base.Foreground(a.palette.Warning).Bold(true)
	} else if live.Phase == "thinking" || live.Phase == "queued" || live.Phase == "delivering" {
		railSt = a.styles.Base.Foreground(aliasCol).Dim(true)
	}
	for i := max(0, r.Y-y); i < len(b.body) && y+i < r.Y+r.H; i++ {
		line := b.body[i]
		a.put(r.X+1, y+i, 1, rail, railSt)
		if line.fill {
			a.fill(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, line.style)
		}
		a.drawRenderedLine(r.X+3, y+i, bodyW, line)
		if d.PaneUID != "" && live.Phase == "permission" {
			a.registerClick(core.Rect{X: r.X + 1, Y: y + i, W: rowW, H: 1}, func() { c.focusPaneByUID(d.PaneUID) })
		}
	}
}

func (c *groupController) drawGroupRoundDivider(r core.Rect, v *groupPaneView, div groupRoundDivider) {
	a := c.a
	if r.W <= 4 {
		return
	}
	h := "─"
	if a.ascii {
		h = "-"
	}
	label := fmt.Sprintf(" Round #%d", div.roundSeq)
	if div.intent != "" && div.intent != "handoff" {
		label += a.dotSep() + div.intent
	}
	if !div.ts.IsZero() && r.W >= 40 {
		label += a.dotSep() + div.ts.Local().Format("15:04")
	}
	label += " "
	lw := displayWidth(label)
	leadW := 3
	if r.W < lw+leadW+2 {
		leadW = 0
	}
	tailW := max(0, r.W-leadW-lw)
	x := r.X
	if leadW > 0 {
		x += a.put(x, r.Y, leadW, strings.Repeat(h, leadW), a.styles.Border)
	}
	x += a.put(x, r.Y, max(0, r.X+r.W-x), a.fit(label, max(0, r.X+r.W-x)), a.styles.Muted)
	if tailW > 0 && x < r.X+r.W {
		a.put(x, r.Y, tailW, strings.Repeat(h, tailW), a.styles.Border)
	}
	seqStr := strconv.FormatInt(div.roundSeq, 10)
	a.registerClick(r, func() {
		c.focusGroupRound(v, seqStr, false)
	})
}

func (c *groupController) drawGroupCompactEventRow(r core.Rect, v *groupPaneView, kind groupMessageKind, m group.Message) {
	a := c.a
	if r.W <= 0 {
		return
	}
	msgCopy := m
	openMenu := func() { c.openGroupMessageMenu(v, r, msgCopy) }
	a.registerRightClick(r, openMenu)

	meta := fmt.Sprintf("#%d", m.GroupSeq)
	mw := displayWidth(meta)
	textW := max(0, r.W-mw-2)

	bodyLine := strings.Join(strings.Fields(m.Body), " ")
	var icon, text string
	st := a.styles.Muted
	iconSt := a.styles.Muted
	switch kind {
	case msgKindSummaryTrigger:
		icon = "◈ "
		if a.ascii {
			icon = "* "
		}
		target := ""
		if len(m.Mentions) > 0 {
			target = " → @" + strings.Join(m.Mentions, " @")
			if a.ascii {
				target = " -> @" + strings.Join(m.Mentions, " @")
			}
		}
		text = "Summary requested" + target
		iconSt = a.styles.Accent
	case msgKindTask:
		low := strings.ToLower(bodyLine)
		switch {
		case strings.Contains(low, "succeeded"):
			icon, iconSt = "✓ ", a.styles.Success.Bold(true)
			if a.ascii {
				icon = "+ "
			}
			st = a.styles.Success
		case strings.Contains(low, "failed") || strings.Contains(low, "cancelled") || strings.Contains(low, "error"):
			icon, iconSt = "✗ ", a.styles.Danger.Bold(true)
			if a.ascii {
				icon = "x "
			}
			st = a.styles.Danger
		case strings.Contains(low, "blocked") || strings.Contains(low, "unconfirmed"):
			icon, iconSt = "⚠ ", a.styles.Warning.Bold(true)
			if a.ascii {
				icon = "! "
			}
			st = a.styles.Warning
		default:
			icon, iconSt = "⚙ ", a.styles.Info
			if a.ascii {
				icon = "* "
			}
			st = a.styles.Base.Foreground(a.palette.Info)
		}
		text = bodyLine
		a.registerClick(r, func() { a.modalCtrl.openTasks() })
	case msgKindCouncilStage:
		icon = "◆ "
		if a.ascii {
			icon = "* "
		}
		iconSt = a.styles.Accent
		text = "Council" + a.dotSep() + bodyLine
	case msgKindCallback:
		icon = "↩ "
		if a.ascii {
			icon = "<- "
		}
		iconSt = a.styles.Info
		if strings.HasPrefix(strings.ToLower(bodyLine), "goal ") {
			icon = "◎ "
			if a.ascii {
				icon = "* "
			}
			iconSt = a.styles.Success.Bold(true)
			st = a.styles.Success
		} else {
			st = a.styles.Muted
		}
		text = bodyLine
	default:
		icon = "· "
		if a.ascii {
			icon = "- "
		}
		text = bodyLine
	}

	iw := a.put(r.X, r.Y, textW, icon, iconSt)
	a.put(r.X+iw, r.Y, max(0, textW-iw), a.fit(text, max(0, textW-iw)), st)
	if r.W >= mw+6 {
		mx := r.X + r.W - mw
		a.put(mx, r.Y, mw, meta, a.styles.Muted)
		a.registerClick(core.Rect{X: mx, Y: r.Y, W: mw, H: 1}, openMenu)
	}
}

func (c *groupController) drawGroupFoldedQuietOutcomes(r core.Rect, outcomes []group.Dispatch) {
	a := c.a
	if r.W <= 0 || len(outcomes) == 0 {
		return
	}
	var passed, cancelled []string
	winner := ""
	for _, d := range outcomes {
		if d.Status == group.DispatchSkipped {
			passed = append(passed, "@"+d.MemberAlias)
		} else {
			cancelled = append(cancelled, "@"+d.MemberAlias)
			if winner == "" && isWinnerCancelledError(d.ErrorText) {
				winner = d.ErrorText
			}
		}
	}
	prefix := "· "
	if a.ascii {
		prefix = "- "
	}
	var parts []string
	if len(passed) > 0 {
		parts = append(parts, "Passed: "+strings.Join(passed, ", "))
	}
	if len(cancelled) > 0 {
		entry := "Cancelled: " + strings.Join(cancelled, ", ")
		if winner != "" {
			entry += " (" + winner + ")"
		}
		parts = append(parts, entry)
	}
	a.put(r.X, r.Y, r.W, a.fit(prefix+strings.Join(parts, a.dotSep()), r.W), a.styles.Muted)
}

func (c *groupController) drawGroupMessageHeader(r core.Rect, v *groupPaneView, m group.Message) {
	c.drawGroupMessageHeaderStyled(r, v, m, classifyGroupMessage(m, nil), false, false)
}

func (c *groupController) drawGroupMessageHeaderStyled(r core.Rect, v *groupPaneView, m group.Message, kind groupMessageKind, isAdmin bool, onSurface bool) {
	a := c.a
	msgCopy := m
	openMenu := func() { c.openGroupMessageMenu(v, r, msgCopy) }
	// Register right-click across the full header row for message actions.
	a.registerRightClick(r, openMenu)

	baseSt := a.styles.Base
	mutedSt := a.styles.Muted
	if onSurface {
		baseSt = a.styles.Surface
		mutedSt = a.styles.Surface.Foreground(a.palette.Muted)
	}

	name, style := "@"+m.SenderAlias, baseSt.Foreground(c.groupAliasColor(m.SenderAlias)).Bold(true)
	switch m.SenderType {
	case group.SenderHuman:
		humanName := strings.TrimSpace(m.SenderAlias)
		if humanName == "" {
			humanName = a.cfg.EffectiveUserName()
		}
		name, style = humanName, baseSt.Foreground(a.palette.Accent).Bold(true)
		if kind == msgKindDecision {
			style = baseSt.Foreground(a.palette.Success).Bold(true)
		}
	case group.SenderSystem:
		name, style = "System", mutedSt
	case group.SenderAgent:
		if isAdmin {
			star := " ★"
			if a.ascii {
				star = " *"
			}
			name += star
		}
		if m.SenderPaneUID != "" {
			name += " " + a.caretRight()
		}
	}

	badgeText := ""
	badgeSt := baseSt.Foreground(a.palette.Info)
	switch {
	case m.Intent == "decision" || kind == msgKindDecision:
		badgeText = "★ decision"
		if a.ascii {
			badgeText = "* decision"
		}
		badgeSt = baseSt.Foreground(a.palette.Success).Bold(true)
	case m.Intent == "summary" || kind == msgKindSummary:
		badgeText = "◈ summary"
		if a.ascii {
			badgeText = "* summary"
		}
		badgeSt = baseSt.Foreground(a.palette.Accent).Bold(true)
	case m.Intent == group.IntentCritique || kind == msgKindCritiqueReply:
		badgeText = "⚑ critique"
		if a.ascii {
			badgeText = "! critique"
		}
		badgeSt = baseSt.Foreground(a.palette.Warning).Bold(true)
	case m.Intent == group.IntentCouncil:
		badgeText = "◆ council"
		if a.ascii {
			badgeText = "* council"
		}
		badgeSt = baseSt.Foreground(a.palette.Accent).Bold(true)
	case m.Intent == group.IntentGoal || kind == msgKindGoal:
		badgeText = "◎ goal"
		if a.ascii {
			badgeText = "* goal"
		}
		badgeSt = baseSt.Foreground(a.palette.Success).Bold(true)
	case m.Intent == group.IntentCallback:
		badgeText = "↩ report-back"
		if a.ascii {
			badgeText = "<- report-back"
		}
		badgeSt = baseSt.Foreground(a.palette.Info)
	case m.Intent == group.IntentAny:
		badgeText = "⚡ any"
		if a.ascii {
			badgeText = "~ any"
		}
		badgeSt = baseSt.Foreground(a.palette.Accent).Bold(true)
	case m.Intent == "discuss":
		badgeText = "→ discuss"
		if a.ascii {
			badgeText = "-> discuss"
		}
		badgeSt = baseSt.Foreground(a.palette.Info).Bold(true)
	case m.Intent == "handoff":
		badgeText = "↳ handoff"
		if a.ascii {
			badgeText = "-> handoff"
		}
		badgeSt = baseSt.Foreground(a.palette.Info)
	case m.Intent != "":
		badgeText = m.Intent
	}

	meta := fmt.Sprintf("#%d", m.GroupSeq)
	room := r.W - displayWidth(name) - 4
	if badgeText != "" {
		room -= displayWidth(badgeText) + 2
	}
	if room >= len(meta)+7 {
		meta += "  " + m.CreatedAt.Local().Format("15:04")
	}
	if m.ReplyToCode != "" {
		ref := fmt.Sprintf("re #%d  ", m.ReplyToSeq)
		if room >= len(meta)+len(ref) {
			meta = ref + meta
		}
	}
	end := r.X + r.W
	if room >= displayWidth(meta) {
		mw := displayWidth(meta)
		end -= mw
		a.put(end, r.Y, mw, meta, mutedSt)
		a.registerClick(core.Rect{X: end, Y: r.Y, W: mw, H: 1}, openMenu)
		end -= 2
	}
	nw := a.put(r.X, r.Y, max(0, end-r.X), a.fit(name, max(0, end-r.X)), style)
	if m.SenderType == group.SenderAgent && m.SenderPaneUID != "" && nw > 0 {
		a.registerClick(core.Rect{X: r.X, Y: r.Y, W: nw, H: 1}, func() { c.focusPaneByUID(m.SenderPaneUID) })
	}
	x := r.X + nw
	if badgeText != "" && end-x > 3 {
		x += a.put(x, r.Y, end-x, a.fit("  "+badgeText, end-x), badgeSt)
	}
	if len(m.Mentions) > 0 && m.Intent != "decision" && (m.SenderType == group.SenderHuman || m.Intent == "handoff") && end-x > 5 {
		text := "  " + a.arrowRight() + " @" + strings.Join(m.Mentions, " @")
		a.put(x, r.Y, end-x, a.fit(text, end-x), mutedSt)
	}
}
