package tui

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

type groupMessageKind uint8

const (
	msgKindHuman groupMessageKind = iota
	msgKindAgent
	msgKindDecision
	msgKindSummary
	msgKindSummaryTrigger
	msgKindCritiqueReply
	msgKindTask
	msgKindCouncilStage
	msgKindCallback
	msgKindGoal
	msgKindSystemQuiet
)

type groupMessageBlock struct {
	kind          groupMessageKind
	msg           group.Message
	top           int
	isDivider     bool
	roundDivider  *groupRoundDivider
	isLive        bool
	live          core.GroupDispatchLive
	liveDispatch  group.Dispatch
	body          []renderedLine
	attRows       int
	realErrors    []group.Dispatch
	quietOutcomes []group.Dispatch
	foldedQuiet   bool
	admin         bool
}

type groupRoundDivider struct {
	roundSeq int64
	intent   string
	ts       time.Time
}

func classifyGroupMessage(m group.Message, intentByCode map[string]string) groupMessageKind {
	parentIntent := intentByCode[m.ReplyToCode]
	switch m.SenderType {
	case group.SenderHuman:
		switch m.Intent {
		case "decision":
			return msgKindDecision
		case "summary":
			return msgKindSummaryTrigger
		case group.IntentGoal:
			return msgKindGoal
		default:
			return msgKindHuman
		}
	case group.SenderSystem:
		switch m.Intent {
		case "task":
			return msgKindTask
		case group.IntentCouncil:
			return msgKindCouncilStage
		case group.IntentCallback, group.IntentGoal:
			return msgKindCallback
		default:
			return msgKindSystemQuiet
		}
	default:
		if parentIntent == "summary" {
			return msgKindSummary
		}
		if parentIntent == group.IntentCritique {
			return msgKindCritiqueReply
		}
		return msgKindAgent
	}
}

func countGroupTimelineCategories(msgs []group.Message) (keyCount, taskCount int) {
	if len(msgs) == 0 {
		return 0, 0
	}
	intentByCode := make(map[string]string, len(msgs))
	for _, m := range msgs {
		intentByCode[m.Code] = m.Intent
	}
	for _, m := range msgs {
		switch classifyGroupMessage(m, intentByCode) {
		case msgKindDecision, msgKindSummary:
			keyCount++
		case msgKindTask, msgKindCouncilStage:
			taskCount++
		}
	}
	return keyCount, taskCount
}

func isWinnerCancelledError(errText string) bool {
	return strings.HasPrefix(errText, "answered by @") ||
		strings.HasPrefix(errText, "claimed by @") ||
		strings.HasPrefix(errText, "already handled by @")
}

func isQuietDispatchOutcome(d group.Dispatch) bool {
	return d.Status == group.DispatchSkipped || (d.Status == group.DispatchCancelled && isWinnerCancelledError(d.ErrorText))
}

func formatLiveElapsed(started time.Time) string {
	if started.IsZero() {
		return ""
	}
	d := max(time.Duration(0), time.Since(started)).Truncate(time.Second)
	if d < time.Second {
		return ""
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func (a *App) collectTimelineActiveDispatches(v *groupPaneView, g group.Group) []group.Dispatch {
	seen := make(map[string]bool)
	var out []group.Dispatch
	add := func(list []group.Dispatch) {
		for _, d := range list {
			if group.IsTerminalDispatchStatus(d.Status) || seen[d.ID] {
				continue
			}
			if d.GroupID != "" && g.ID != "" && d.GroupID != g.ID {
				continue
			}
			seen[d.ID] = true
			out = append(out, d)
		}
	}
	add(v.activeDispatches)
	add(v.timelineDispatches)
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := memberPriority(out[i].Status), memberPriority(out[j].Status)
		if pi != pj {
			return pi < pj
		}
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (a *App) drawGroupTimeline(v *groupPaneView, g group.Group, msgs []group.Message, members []group.Member) {
	r := v.logRect
	bodyW := max(1, r.W-4)
	if v.renderW != bodyW || v.renderPalette != a.palette || v.renderASCII != a.ascii || len(v.rendered) > max(480, len(msgs)*2) || v.rendered == nil {
		v.rendered = make(map[string][]renderedLine)
		v.renderW, v.renderPalette, v.renderASCII = bodyW, a.palette, a.ascii
	}
	v.lastViewH = r.H

	activeDisps := a.collectTimelineActiveDispatches(v, g)

	// Build intent/admin lookup maps across the loaded messages.
	intentByCode := make(map[string]string, len(msgs))
	adminByAlias := make(map[string]bool, len(members))
	for _, mem := range members {
		if mem.Admin {
			adminByAlias[strings.ToLower(mem.Alias)] = true
		}
	}
	keyRounds := make(map[int64]bool)
	keyCount, taskCount := 0, 0
	for _, m := range msgs {
		intentByCode[m.Code] = m.Intent
	}
	kinds := make([]groupMessageKind, len(msgs))
	for i, m := range msgs {
		k := classifyGroupMessage(m, intentByCode)
		kinds[i] = k
		switch k {
		case msgKindDecision, msgKindSummary:
			keyCount++
			if m.RoundSeq > 0 {
				keyRounds[m.RoundSeq] = true
			}
		case msgKindTask, msgKindCouncilStage, msgKindCallback:
			taskCount++
		}
	}
	v.keyCount = keyCount
	v.taskCount = taskCount

	if len(msgs) == 0 && len(activeDisps) == 0 {
		v.lastTotal, v.scrollLines, v.anchorScroll = 0, 0, 0
		a.drawGroupWelcome(r, g, members)
		return
	}

	// Filter messages if a semantic filter chip (Key / Tasks) is active.
	filtered := make([]group.Message, 0, len(msgs))
	filteredKinds := make([]groupMessageKind, 0, len(msgs))
	for i, m := range msgs {
		k := kinds[i]
		keep := true
		switch v.timelineFilter {
		case groupFilterKey:
			isKeyRoot := m.RoundSeq > 0 && m.GroupSeq == m.RoundSeq && keyRounds[m.RoundSeq]
			keep = k == msgKindDecision || k == msgKindSummary || isKeyRoot
		case groupFilterTasks:
			keep = k == msgKindTask || k == msgKindCouncilStage || k == msgKindCallback || k == msgKindGoal || m.Intent == group.IntentCouncil
		}
		if keep {
			filtered = append(filtered, m)
			filteredKinds = append(filteredKinds, k)
		}
	}

	showLive := v.timelineFilter != groupFilterTasks && len(activeDisps) > 0
	if len(msgs) > 0 && len(filtered) == 0 && !showLive {
		v.lastTotal, v.scrollLines, v.anchorScroll = 0, 0, 0
		a.drawGroupEmptyFilter(r, v)
		return
	}

	realErrors := make(map[string][]group.Dispatch)
	quietOutcomes := make(map[string][]group.Dispatch)
	// Match the scope of group.checkRetry even when rounds interleave.
	type attemptKey struct {
		round        int64
		member, pane string
	}
	rounds := make(map[string]int64, len(msgs))
	for _, m := range msgs {
		rounds[m.Code] = m.RoundSeq
	}
	last := make(map[attemptKey]string)
	for _, d := range v.timelineDispatches {
		last[attemptKey{rounds[d.TriggerMsgCode], d.MemberID, d.PaneUID}] = d.ID
		if !group.IsTerminalDispatchStatus(d.Status) || d.Status == group.DispatchReplied {
			continue
		}
		if isQuietDispatchOutcome(d) {
			quietOutcomes[d.TriggerMsgCode] = append(quietOutcomes[d.TriggerMsgCode], d)
		} else {
			realErrors[d.TriggerMsgCode] = append(realErrors[d.TriggerMsgCode], d)
		}
	}

	// Only lay out blocks here. Headers, hit targets and cell styles are
	// produced for the visible rows, even for a very long Markdown reply.
	showLoadEarlier := v.roundRef == "" && v.hasMoreHistory && v.timelineFilter == groupFilterAll
	blocks := make([]groupMessageBlock, 0, len(filtered)+len(activeDisps)+4)
	total, anchor := 0, -1
	if showLoadEarlier {
		total = 1
	}

	var prevRoundSeq int64
	for i, m := range filtered {
		k := filteredKinds[i]
		isCompact := k == msgKindSummaryTrigger || k == msgKindTask || k == msgKindCouncilStage || k == msgKindCallback || k == msgKindSystemQuiet

		// Cross-round visual divider in All-messages view.
		if v.roundRef == "" && m.RoundSeq > 0 && prevRoundSeq > 0 && m.RoundSeq != prevRoundSeq {
			if total > 0 && !(showLoadEarlier && total == 1) {
				total++
			}
			divIntent := ""
			if m.GroupSeq == m.RoundSeq {
				divIntent = m.Intent
			}
			blocks = append(blocks, groupMessageBlock{
				isDivider: true,
				top:       total,
				roundDivider: &groupRoundDivider{
					roundSeq: m.RoundSeq,
					intent:   divIntent,
					ts:       m.CreatedAt,
				},
			})
			total++
		}
		if m.RoundSeq > 0 {
			prevRoundSeq = m.RoundSeq
		}

		if total > 0 && !(showLoadEarlier && total == 1) && !isCompact {
			total++
		}

		if isCompact {
			b := groupMessageBlock{
				kind:  k,
				msg:   m,
				top:   total,
				admin: adminByAlias[strings.ToLower(m.SenderAlias)],
			}
			blocks = append(blocks, b)
			if ((v.scrollLines > 0 && v.scrollLines == v.anchorScroll) || v.forceAnchor) && v.anchorCode == m.Code {
				anchor = max(0, total+min(v.anchorOffset, 1))
			}
			total += 1
			continue
		}

		body, ok := v.rendered[m.Code]
		if !ok {
			switch m.SenderType {
			case group.SenderHuman:
				// The header already carries the timestamp.
				body = a.transcriptRows(core.TranscriptItem{Kind: core.ItemUser, Text: m.Body}, bodyW, "", false)
			case group.SenderAgent:
				body = a.transcriptRows(core.TranscriptItem{Kind: core.ItemAssistant, Text: m.Body}, bodyW, "", false)
			default:
				body = a.renderSimpleMarkdown(m.Body, bodyW)
			}
			v.rendered[m.Code] = body
		}
		attRows := 0
		if len(m.Attachments) > 0 {
			attRows = 1
		}
		errs := realErrors[m.Code]
		quiets := quietOutcomes[m.Code]
		folded := len(quiets) >= 2
		outcomeRows := len(errs)
		if folded {
			outcomeRows++
		} else {
			outcomeRows += len(quiets)
		}
		b := groupMessageBlock{
			kind:          k,
			msg:           m,
			top:           total,
			body:          body,
			attRows:       attRows,
			realErrors:    errs,
			quietOutcomes: quiets,
			foldedQuiet:   folded,
			admin:         adminByAlias[strings.ToLower(m.SenderAlias)],
		}
		blocks = append(blocks, b)
		if ((v.scrollLines > 0 && v.scrollLines == v.anchorScroll) || v.forceAnchor) && v.anchorCode == m.Code {
			anchor = max(0, total+min(v.anchorOffset, len(body)+b.attRows+outcomeRows+1))
		}
		total += 1 + len(body) + b.attRows + outcomeRows
	}

	// Live in-flight cards for ALL active (non-terminal) dispatches.
	// They never enter v.rendered or expose copy/reply actions.
	if showLive {
		for _, d := range activeDisps {
			var live core.GroupDispatchLive
			if a.mgr != nil {
				live = a.mgr.GroupDispatchLiveState(d)
			} else {
				live = core.GroupDispatchLive{
					DispatchID:  d.ID,
					MemberID:    d.MemberID,
					MemberAlias: d.MemberAlias,
					PaneUID:     d.PaneUID,
					Status:      d.Status,
					Phase:       "thinking",
					PhaseLabel:  "Thinking…",
					StartedAt:   d.StartedAt,
				}
			}
			body := a.buildGroupLiveBodyRows(live, bodyW)
			if total > 0 && !(showLoadEarlier && total == 1) {
				total++
			}
			blocks = append(blocks, groupMessageBlock{
				msg:          group.Message{Code: d.ID, SenderAlias: d.MemberAlias, SenderType: group.SenderAgent},
				top:          total,
				isLive:       true,
				live:         live,
				liveDispatch: d,
				body:         body,
			})
			total += 1 + len(body)
		}
	}

	v.lastTotal = total
	maxScroll := max(0, total-r.H)
	if anchor >= 0 {
		v.scrollLines = maxScroll - anchor
	}
	v.forceAnchor = false
	v.scrollLines = min(maxScroll, max(0, v.scrollLines))
	start := maxScroll - v.scrollLines
	v.anchorCode, v.anchorScroll = "", v.scrollLines

	if showLoadEarlier && start == 0 && r.H > 0 {
		btnLabel := "↑ Load earlier messages..."
		if a.ascii {
			btnLabel = "^ Load earlier messages..."
		}
		if v.lastEarliestSeq > 1 {
			btnLabel += fmt.Sprintf(" (before #%d)", v.lastEarliestSeq)
		}
		rowRect := core.Rect{X: r.X + 1, Y: r.Y, W: max(0, r.W-2), H: 1}
		a.fill(rowRect, a.styles.Surface)
		a.put(rowRect.X+1, rowRect.Y, max(0, rowRect.W-2), a.fit(btnLabel, max(0, rowRect.W-2)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(rowRect, func() {
			a.loadEarlierGroupMessages(v)
		})
	}

	for _, b := range blocks {
		if b.top >= start+r.H {
			break
		}
		if !b.isDivider && !b.isLive && b.top <= start {
			v.anchorCode, v.anchorOffset = b.msg.Code, start-b.top
		}
		y := r.Y + b.top - start
		if b.isDivider {
			if y >= r.Y && y < r.Y+r.H && b.roundDivider != nil {
				a.drawGroupRoundDivider(core.Rect{X: r.X + 1, Y: y, W: max(0, r.W-2), H: 1}, v, *b.roundDivider)
			}
			continue
		}
		if b.isLive {
			if y+len(b.body) < r.Y {
				continue
			}
			a.drawGroupLiveCard(r, y, bodyW, g, v, b)
			continue
		}
		if b.kind == msgKindSummaryTrigger || b.kind == msgKindTask || b.kind == msgKindCouncilStage || b.kind == msgKindCallback || b.kind == msgKindSystemQuiet {
			if y >= r.Y && y < r.Y+r.H {
				a.drawGroupCompactEventRow(core.Rect{X: r.X + 1, Y: y, W: max(0, r.W-2), H: 1}, v, b.kind, b.msg)
			}
			continue
		}

		outcomeRows := len(b.realErrors)
		if b.foldedQuiet {
			outcomeRows++
		} else {
			outcomeRows += len(b.quietOutcomes)
		}
		if y+len(b.body)+b.attRows+outcomeRows < r.Y {
			continue
		}

		// Tier 1 highlight styling for Decision cards and Summary headers.
		isDecision := b.kind == msgKindDecision
		isSummary := b.kind == msgKindSummary
		rowW := max(0, r.W-2)
		if y >= r.Y && y < r.Y+r.H {
			if isDecision || isSummary {
				a.fill(core.Rect{X: r.X + 1, Y: y, W: rowW, H: 1}, a.styles.Surface)
			}
			hdrX := r.X + 1
			hdrW := rowW
			if isDecision || isSummary {
				rail := "┃"
				if a.ascii {
					rail = "|"
				}
				railCol := a.palette.Success
				if isSummary {
					railCol = a.palette.Accent
				}
				a.put(r.X+1, y, 1, rail, a.styles.Surface.Foreground(railCol).Bold(true))
				hdrX = r.X + 3
				hdrW = max(0, rowW-2)
			}
			a.drawGroupMessageHeaderStyled(core.Rect{X: hdrX, Y: y, W: hdrW, H: 1}, v, b.msg, b.kind, b.admin, isDecision || isSummary)
		}
		y++
		bar := a.styles.Base.Foreground(a.groupAliasColor(b.msg.SenderAlias))
		if isDecision {
			bar = a.styles.Surface.Foreground(a.palette.Success).Bold(true)
		} else if isSummary {
			bar = a.styles.Base.Foreground(a.palette.Accent).Bold(true)
		}
		for i := max(0, r.Y-y); i < len(b.body) && y+i < r.Y+r.H; i++ {
			line := b.body[i]
			if isDecision {
				a.fill(core.Rect{X: r.X + 1, Y: y + i, W: rowW, H: 1}, a.styles.Surface)
				rail := "┃"
				if a.ascii {
					rail = "|"
				}
				a.put(r.X+1, y+i, 1, rail, bar)
				text := line.text
				if text == "" && len(line.runs) > 0 {
					var sb strings.Builder
					for _, rn := range line.runs {
						sb.WriteString(rn.text)
					}
					text = sb.String()
				}
				text = strings.TrimPrefix(text, "┃ ❯ ")
				text = strings.TrimPrefix(text, "┃   ")
				text = strings.TrimPrefix(text, "| > ")
				text = strings.TrimPrefix(text, "|   ")
				a.put(r.X+3, y+i, bodyW, a.fit(text, bodyW), a.styles.Surface.Foreground(a.palette.FG))
				continue
			}
			if b.msg.SenderType == group.SenderAgent {
				rail := a.glyphs().v
				if isSummary {
					rail = "┃"
					if a.ascii {
						rail = "|"
					}
				}
				a.put(r.X+1, y+i, 1, rail, bar)
			}
			if line.fill {
				a.fill(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, line.style)
			}
			a.drawRenderedLine(r.X+3, y+i, bodyW, line)
		}
		y += len(b.body)
		if b.attRows > 0 {
			if y >= r.Y && y < r.Y+r.H {
				if b.msg.SenderType == group.SenderAgent {
					a.put(r.X+1, y, 1, a.glyphs().v, bar)
				}
				a.drawGroupAttachments(core.Rect{X: r.X + 3, Y: y, W: bodyW, H: 1}, b.msg.Attachments)
			}
			y += b.attRows
		}
		for i, d := range b.realErrors {
			if y+i < r.Y || y+i >= r.Y+r.H {
				continue
			}
			latest := last[attemptKey{b.msg.RoundSeq, d.MemberID, d.PaneUID}] == d.ID
			retry := b.msg.SenderType == group.SenderHuman && latest && (d.Status == group.DispatchFailed || d.Status == group.DispatchTimeout)
			a.drawGroupFailure(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, b.msg, d, retry)
		}
		y += len(b.realErrors)
		if b.foldedQuiet {
			if y >= r.Y && y < r.Y+r.H {
				a.drawGroupFoldedQuietOutcomes(core.Rect{X: r.X + 3, Y: y, W: bodyW, H: 1}, b.quietOutcomes)
			}
		} else {
			for i, d := range b.quietOutcomes {
				if y+i < r.Y || y+i >= r.Y+r.H {
					continue
				}
				a.drawGroupFailure(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, b.msg, d, false)
			}
		}
	}
	if v.anchorCode == "" && showLoadEarlier && start == 0 && len(blocks) > 0 {
		for _, b := range blocks {
			if !b.isDivider && !b.isLive {
				// Pin the top "Load earlier messages..." banner when scrolled to row 0.
				v.anchorCode = b.msg.Code
				v.anchorOffset = -1
				break
			}
		}
	}
	a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H, func(top int) {
		v.scrollLines = maxScroll - top
	})
}

func (a *App) buildGroupLiveBodyRows(live core.GroupDispatchLive, bodyW int) []renderedLine {
	dimSt := a.processDimStyle()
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
		streamRows := a.transcriptRows(core.TranscriptItem{Kind: core.ItemAssistant, Text: live.ReplyPreview}, bodyW, "", true)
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

func (a *App) drawGroupLiveCard(r core.Rect, y, bodyW int, g group.Group, v *groupPaneView, b groupMessageBlock) {
	live := b.live
	d := b.liveDispatch
	aliasCol := a.groupAliasColor(live.MemberAlias)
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
				a.groupStop(g.ID, v.roundRef, d.MemberAlias)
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
			a.registerClick(core.Rect{X: x, Y: y, W: aw, H: 1}, func() { a.focusPaneByUID(d.PaneUID) })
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
			a.registerClick(core.Rect{X: r.X + 1, Y: y + i, W: rowW, H: 1}, func() { a.focusPaneByUID(d.PaneUID) })
		}
	}
}

func (a *App) drawGroupRoundDivider(r core.Rect, v *groupPaneView, div groupRoundDivider) {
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
		a.focusGroupRound(v, seqStr, false)
	})
}

func (a *App) drawGroupCompactEventRow(r core.Rect, v *groupPaneView, kind groupMessageKind, m group.Message) {
	if r.W <= 0 {
		return
	}
	msgCopy := m
	openMenu := func() { a.openGroupMessageMenu(v, r, msgCopy) }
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
		a.registerClick(r, func() { a.openTasks() })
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

func (a *App) drawGroupFoldedQuietOutcomes(r core.Rect, outcomes []group.Dispatch) {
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

func (a *App) drawGroupMessageHeader(r core.Rect, v *groupPaneView, m group.Message) {
	a.drawGroupMessageHeaderStyled(r, v, m, classifyGroupMessage(m, nil), false, false)
}

func (a *App) drawGroupMessageHeaderStyled(r core.Rect, v *groupPaneView, m group.Message, kind groupMessageKind, isAdmin bool, onSurface bool) {
	msgCopy := m
	openMenu := func() { a.openGroupMessageMenu(v, r, msgCopy) }
	// Register right-click across the full header row for message actions.
	a.registerRightClick(r, openMenu)

	baseSt := a.styles.Base
	mutedSt := a.styles.Muted
	if onSurface {
		baseSt = a.styles.Surface
		mutedSt = a.styles.Surface.Foreground(a.palette.Muted)
	}

	name, style := "@"+m.SenderAlias, baseSt.Foreground(a.groupAliasColor(m.SenderAlias)).Bold(true)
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
		a.registerClick(core.Rect{X: r.X, Y: r.Y, W: nw, H: 1}, func() { a.focusPaneByUID(m.SenderPaneUID) })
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

func (a *App) drawGroupEmptyFilter(r core.Rect, v *groupPaneView) {
	w := max(0, r.W-4)
	x := r.X + 2
	y := r.Y + max(0, (r.H-3)/3)
	title := "No key conclusions yet"
	hint := "Pin decisions with /decision or summarize a round with /summarize."
	if v.timelineFilter == groupFilterTasks {
		title = "No task or council events yet"
		hint = "Start a worker with /task @alias or run a /council review."
	}
	a.put(x, y, w, a.fit(title, w), a.styles.Accent.Bold(true))
	if y+1 < r.Y+r.H {
		a.put(x, y+1, w, a.fit(hint, w), a.styles.Muted)
	}
	if y+3 < r.Y+r.H {
		btn := "[Show all messages]"
		bw := a.put(x, y+3, w, a.fit(btn, w), a.styles.Accent.Bold(true))
		a.registerClick(core.Rect{X: x, Y: y + 3, W: bw, H: 1}, func() {
			v.timelineFilter = groupFilterAll
			v.scrollLines = 0
		})
	}
}

func (a *App) drawGroupAttachments(r core.Rect, refs []group.FileRef) {
	if r.W <= 0 || len(refs) == 0 {
		return
	}
	x := r.X
	end := r.X + r.W
	for i, ref := range refs {
		if x >= end {
			break
		}
		label := formatGroupFileRef(ref)
		avail := end - x
		lw := displayWidth(label)
		remaining := len(refs) - i - 1
		more := ""
		if remaining > 0 {
			more = fmt.Sprintf(" +%d", remaining)
		}
		if i > 0 && lw > avail {
			overflow := fmt.Sprintf("+%d", len(refs)-i)
			if displayWidth(overflow) <= avail {
				a.put(x, r.Y, avail, overflow, a.styles.Muted)
			}
			break
		}
		fitW := avail
		if remaining > 0 && lw+2+displayWidth(overflowCountLabel(remaining)) > avail && i > 0 {
			overflow := overflowCountLabel(len(refs) - i)
			if displayWidth(overflow) <= avail {
				a.put(x, r.Y, avail, overflow, a.styles.Muted)
			}
			break
		}
		if i == 0 && remaining > 0 && lw+displayWidth(more) > avail && avail > displayWidth(more)+4 {
			fitW = avail - displayWidth(more)
		}
		drawn := a.fit(label, fitW)
		n := a.put(x, r.Y, fitW, drawn, a.styles.Info)
		captured := ref
		a.registerClick(core.Rect{X: x, Y: r.Y, W: n, H: 1}, func() {
			a.openGroupFileRef(captured)
		})
		x += n
		if i == 0 && remaining > 0 && lw+displayWidth(more) > avail {
			if end-x >= displayWidth(more) {
				a.put(x, r.Y, end-x, more, a.styles.Muted)
			}
			break
		}
		if remaining > 0 {
			x += 2
		}
	}
}

func overflowCountLabel(n int) string {
	return fmt.Sprintf("+%d", n)
}

func formatGroupFileRef(ref group.FileRef) string {
	if ref.StartLine > 0 && ref.EndLine > ref.StartLine {
		return fmt.Sprintf("@%s:L%d-L%d", ref.Path, ref.StartLine, ref.EndLine)
	}
	if ref.StartLine > 0 {
		return fmt.Sprintf("@%s:L%d", ref.Path, ref.StartLine)
	}
	return "@" + ref.Path
}

func resolveGroupFileRef(wsRoot, raw string) (relSlash string, exists bool, safe bool) {
	wsRoot = strings.TrimSpace(wsRoot)
	raw = strings.TrimSpace(raw)
	if wsRoot == "" || raw == "" || strings.ContainsRune(raw, 0) {
		return "", false, false
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) || filepath.IsAbs(raw) || stdpath.IsAbs(raw) {
		return "", false, false
	}
	slashRaw := strings.ReplaceAll(raw, `\`, "/")
	for _, seg := range strings.Split(slashRaw, "/") {
		if seg == ".." {
			return "", false, false
		}
	}
	if !filepath.IsLocal(filepath.FromSlash(slashRaw)) {
		return "", false, false
	}
	cleanSlash := stdpath.Clean(slashRaw)
	if cleanSlash == "." || cleanSlash == ".." || strings.HasPrefix(cleanSlash, "../") {
		return "", false, false
	}
	rootCanon, err := filepath.EvalSymlinks(wsRoot)
	if err != nil {
		return "", false, false
	}
	// Check intermediate path components for broken/escaping symlinks too.
	cur := rootCanon
	for _, seg := range strings.Split(cleanSlash, "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		if linfo, lerr := os.Lstat(cur); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			resolvedLink, serr := filepath.EvalSymlinks(cur)
			if serr != nil {
				return "", false, false
			}
			relLink, rerr := filepath.Rel(rootCanon, resolvedLink)
			if rerr != nil || relLink == ".." || strings.HasPrefix(relLink, ".."+string(filepath.Separator)) {
				return "", false, false
			}
		}
	}
	joined := filepath.Join(rootCanon, filepath.FromSlash(cleanSlash))
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		if linfo, lerr := os.Lstat(joined); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return "", false, false
		}
		return cleanSlash, false, true
	}
	rel, err := filepath.Rel(rootCanon, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return filepath.ToSlash(rel), false, true
	}
	return filepath.ToSlash(rel), true, true
}

func (a *App) openGroupFileRef(ref group.FileRef) {
	ws := a.currentWorkspace()
	if ws == nil {
		a.Toast("Workspace unavailable")
		return
	}
	rel, exists, safe := resolveGroupFileRef(ws.Root, ref.Path)
	if !safe {
		a.Toast("Invalid file reference: " + ref.Path)
		return
	}
	if !exists {
		a.Toast("File not found: " + ref.Path)
		return
	}
	fp := a.focusKind(core.PaneFiles)
	if fp == nil {
		a.Toast("Files preview unavailable")
		return
	}
	fc := paneFilesCtrl(ws, fp)
	if fc == nil {
		a.Toast("Files preview unavailable")
		return
	}
	fv := a.filesView(fp.ID)
	a.focus = FocusFiles
	a.recordMRUFile(ws.Root, rel)
	targetLine := 0
	if ref.StartLine > 0 {
		targetLine = ref.StartLine - 1
	}
	a.openFileAsync(fc, fp.ID, rel, func() {
		if fc.Snapshot().LoadErr != "" {
			return
		}
		fv.syncOpenedFile(rel)
		fv.focusTree = false
		fv.codeLine = targetLine
		fv.codeScroll = max(0, targetLine-3)
		fv.followCode = true
		fv.horizScroll = 0
		fv.selAnchor = -1
		if ref.StartLine > 0 && isMarkdownFile(rel) {
			fv.mdRawMode = true
		}
	})
}

func (a *App) drawGroupFailure(r core.Rect, m group.Message, d group.Dispatch, retry bool) {
	w := r.W
	if retry && w >= 20 {
		w -= 8
		btn := core.Rect{X: r.X + w + 1, Y: r.Y, W: 7, H: 1}
		a.put(btn.X, btn.Y, btn.W, "[Retry]", a.styles.Accent.Bold(true))
		a.registerClick(btn, func() {
			eng, err := a.mgr.GroupEngine()
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.confirmGroupDispatchRetry(eng, m, d)
		})
	}
	if d.Status == group.DispatchSkipped {
		prefix := "· "
		if a.ascii {
			prefix = "- "
		}
		label := prefix + "@" + d.MemberAlias + " passed"
		if d.ErrorText != "" {
			label += a.dotSep() + d.ErrorText
		}
		a.put(r.X, r.Y, w, a.fit(label, w), a.styles.Muted)
		return
	}
	st := a.styles.Danger
	prefix := "! "
	if d.Status == group.DispatchCancelled {
		st = a.styles.Muted
		if isWinnerCancelledError(d.ErrorText) {
			prefix = "· "
			if a.ascii {
				prefix = "- "
			}
		}
	}
	label := prefix + "@" + d.MemberAlias + " " + d.Status
	if d.ErrorText != "" {
		label += a.dotSep() + d.ErrorText
	}
	a.put(r.X, r.Y, w, a.fit(label, w), st)
}

func (a *App) drawGroupWelcome(r core.Rect, g group.Group, members []group.Member) {
	w := max(0, r.W-4)
	x := r.X + 2
	mode := g.Policy.DispatchMode
	if mode == "" {
		mode = group.DispatchModeParallel
	}
	title, hint := "Invite your first agent", "Use /add to launch Dodo, Claude, Codex, Gemini or attach a running pane."
	action := func() { a.openGroupAddMemberModal(g.ID) }
	var examples []string
	if len(members) > 0 {
		title = "Start a discussion"
		hint = "Mention @" + members[0].Alias + " or @all to send a request."
		action = nil
		examples = []string{
			"@" + members[0].Alias + " review current changes",
			"/discuss @a @b compare approaches",
			"/council  ·  /decision  ·  /help for all commands",
		}
	}

	header := "#" + g.Name + a.dotSep() + mode
	lines := wrapText(hint, w)
	blockH := 2 + len(lines) + len(examples)
	if len(examples) > 0 {
		blockH++
	}
	y := r.Y + max(0, (r.H-blockH)/3)
	if y < r.Y+r.H && g.Name != "" {
		a.put(x, y, w, a.fit(header, w), a.styles.Muted)
		y++
	}
	if y < r.Y+r.H {
		n := a.put(x, y, w, a.fit(title, w), a.styles.Accent.Bold(true))
		if action != nil && n > 0 {
			a.registerClick(core.Rect{X: x, Y: y, W: n, H: 1}, action)
		}
		y++
	}
	for _, line := range lines {
		if y >= r.Y+r.H {
			break
		}
		a.put(x, y, w, line, a.styles.Muted)
		y++
	}
	if len(examples) > 0 {
		y++
		for _, ex := range examples {
			if y >= r.Y+r.H {
				break
			}
			a.put(x, y, w, a.fit("  · "+a.cleanASCII(ex), w), a.styles.Muted)
			y++
		}
		offline := 0
		for _, m := range members {
			if m.Status == "offline" || m.PaneRef == "" {
				offline++
			}
		}
		if (offline > 0 || a.groupWaking[g.ID]) && y+1 < r.Y+r.H {
			y++
			mark := "⚡"
			if a.ascii {
				mark = "*"
			}
			btn := fmt.Sprintf("[%s Wake all %d offline member(s)]", mark, offline)
			if a.groupWaking[g.ID] {
				btn = fmt.Sprintf("[%s Waking offline member(s)…]", spinnerGlyph(a.animFrame, a.ascii))
				if a.ascii {
					btn = fmt.Sprintf("[%s Waking offline member(s)...]", spinnerGlyph(a.animFrame, a.ascii))
				}
			}
			bw := a.put(x, y, w, a.fit(btn, w), a.styles.Accent.Bold(true))
			a.registerClick(core.Rect{X: x, Y: y, W: bw, H: 1}, func() { a.wakeGroupMembers(g.ID, nil) })
		}
	} else if y+1 < r.Y+r.H {
		y++
		btn := "[+ Add member]"
		bw := a.put(x, y, w, a.fit(btn, w), a.styles.Accent.Bold(true))
		a.registerClick(core.Rect{X: x, Y: y, W: bw, H: 1}, action)
	}
}
