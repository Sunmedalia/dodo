package tui

import (
	"fmt"
	"sort"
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

func (c *groupController) collectTimelineActiveDispatches(v *groupPaneView, g group.Group) []group.Dispatch {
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

func (c *groupController) drawGroupTimeline(v *groupPaneView, g group.Group, msgs []group.Message, members []group.Member) {
	a := c.a
	r := v.logRect
	bodyW := max(1, r.W-4)
	if v.renderW != bodyW || v.renderPalette != a.palette || v.renderASCII != a.ascii || len(v.rendered) > max(480, len(msgs)*2) || v.rendered == nil {
		v.rendered = make(map[string][]renderedLine)
		v.renderW, v.renderPalette, v.renderASCII = bodyW, a.palette, a.ascii
	}
	v.lastViewH = r.H

	activeDisps := c.collectTimelineActiveDispatches(v, g)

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
		c.drawGroupWelcome(r, g, members)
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
		c.drawGroupEmptyFilter(r, v)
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
				body = a.agentCtrl.transcriptRows(core.TranscriptItem{Kind: core.ItemUser, Text: m.Body}, bodyW, "", false)
			case group.SenderAgent:
				body = a.agentCtrl.transcriptRows(core.TranscriptItem{Kind: core.ItemAssistant, Text: m.Body}, bodyW, "", false)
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
			if gd := a.groupDispatchPort(); gd != nil {
				live = gd.GroupDispatchLiveState(d)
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
			body := c.buildGroupLiveBodyRows(live, bodyW)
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
			c.loadEarlierGroupMessages(v)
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
				c.drawGroupRoundDivider(core.Rect{X: r.X + 1, Y: y, W: max(0, r.W-2), H: 1}, v, *b.roundDivider)
			}
			continue
		}
		if b.isLive {
			if y+len(b.body) < r.Y {
				continue
			}
			c.drawGroupLiveCard(r, y, bodyW, g, v, b)
			continue
		}
		if b.kind == msgKindSummaryTrigger || b.kind == msgKindTask || b.kind == msgKindCouncilStage || b.kind == msgKindCallback || b.kind == msgKindSystemQuiet {
			if y >= r.Y && y < r.Y+r.H {
				c.drawGroupCompactEventRow(core.Rect{X: r.X + 1, Y: y, W: max(0, r.W-2), H: 1}, v, b.kind, b.msg)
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
			c.drawGroupMessageHeaderStyled(core.Rect{X: hdrX, Y: y, W: hdrW, H: 1}, v, b.msg, b.kind, b.admin, isDecision || isSummary)
		}
		y++
		bar := a.styles.Base.Foreground(c.groupAliasColor(b.msg.SenderAlias))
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
				c.drawGroupAttachments(core.Rect{X: r.X + 3, Y: y, W: bodyW, H: 1}, b.msg.Attachments)
			}
			y += b.attRows
		}
		for i, d := range b.realErrors {
			if y+i < r.Y || y+i >= r.Y+r.H {
				continue
			}
			latest := last[attemptKey{b.msg.RoundSeq, d.MemberID, d.PaneUID}] == d.ID
			retry := b.msg.SenderType == group.SenderHuman && latest && (d.Status == group.DispatchFailed || d.Status == group.DispatchTimeout)
			c.drawGroupFailure(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, b.msg, d, retry)
		}
		y += len(b.realErrors)
		if b.foldedQuiet {
			if y >= r.Y && y < r.Y+r.H {
				c.drawGroupFoldedQuietOutcomes(core.Rect{X: r.X + 3, Y: y, W: bodyW, H: 1}, b.quietOutcomes)
			}
		} else {
			for i, d := range b.quietOutcomes {
				if y+i < r.Y || y+i >= r.Y+r.H {
					continue
				}
				c.drawGroupFailure(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, b.msg, d, false)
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
