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
	leftBarRune  rune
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
	badgeText    string
	badgeStyle   tcell.Style
	mentionsText string
	rightMeta    string
}

func (m *Model) aliasColor(alias, senderType string, th theme.Theme) tcell.Color {
	if isHumanSenderType(senderType) {
		return th.Accent
	}
	if strings.EqualFold(senderType, "system") {
		return th.TextMuted
	}
	switch strings.ToLower(strings.TrimSpace(alias)) {
	case "human":
		return th.TextPrimary
	case "system":
		return th.TextMuted
	case "dodo":
		return th.Accent
	case "claude":
		return th.Warning
	case "codex":
		return th.Success
	case "gemini", "agy":
		return th.Info
	}
	palette := []tcell.Color{th.Accent, th.Info, th.Success, th.Warning}
	sum := 0
	for i := 0; i < len(alias); i++ {
		sum += int(alias[i])
	}
	return palette[sum%len(palette)]
}

func formatLiveElapsed(started, now time.Time) string {
	if started.IsZero() {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	d := now.Sub(started).Truncate(time.Second)
	if d < time.Second {
		return ""
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func roundElapsedDuration(r *appport.GroupRound, now time.Time) time.Duration {
	if r == nil || len(r.Messages) == 0 {
		return 0
	}
	start := r.Messages[0].CreatedAt
	if start.IsZero() {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	end := start
	if r.Active > 0 {
		end = now
	} else {
		for _, msg := range r.Messages {
			if msg.CreatedAt.After(end) {
				end = msg.CreatedAt
			}
		}
		for _, d := range r.Dispatches {
			if d.FinishedAt.After(end) {
				end = d.FinishedAt
			}
		}
	}
	if end.Before(start) {
		return 0
	}
	return end.Sub(start).Truncate(time.Second)
}

func (m *Model) activeRoundSummary() *appport.GroupRound {
	if m.focusedRound != nil && m.focusedRoundRef != "" {
		return m.focusedRound
	}
	return m.latestRound
}

func (m *Model) renderScopeBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}

	// Right-aligned policy mode pill + optional collapsed rail buttons + Decisions badge.
	mode := strings.TrimSpace(m.activeGroup.Policy.DispatchMode)
	if mode == "" {
		mode = "parallel"
	}
	endX = m.drawBtn(c, endX, x, rect.Y, mode, kit.ToneNeutral, false, m.btnID("policy"), th, ctx)

	if !m.showMembersRail(rect.W) {
		offline, visible := m.memberVisibilityCounts()
		waking := m.wakingGroups[m.activeGroupID]
		if offline > 0 || waking {
			wLbl := fmt.Sprintf("⚡Wake %d", offline)
			if waking {
				spin := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}[m.liveTickIdx%10]
				wLbl = spin + " Waking…"
			}
			endX = m.drawBtn(c, endX-1, x, rect.Y, wLbl, kit.ToneSuccess, false, m.btnID("wake"), th, ctx)
		}
		if visible > 0 {
			endX = m.drawBtn(c, endX-1, x, rect.Y, fmt.Sprintf("Hide %d", visible), kit.ToneNeutral, false, m.btnID("hide"), th, ctx)
		}
	}
	if m.decisionsCount > 0 {
		dLbl := fmt.Sprintf("Decisions %d", m.decisionsCount)
		if endX-x < 52 {
			dLbl = fmt.Sprintf("Dec %d", m.decisionsCount)
		}
		endX = m.drawBtn(c, endX-1, x, rect.Y, dLbl, kit.ToneSuccess, false, m.btnID("decisions"), th, ctx)
	}

	// Left-aligned round selector ("All messages ▸ Latest #N" or "Round #N ×").
	round := m.activeRoundSummary()
	roundLbl := "All messages"
	roundTone := kit.ToneAccent
	roundActive := m.focusedRoundRef != ""
	if m.focusedRoundRef != "" {
		roundTone = kit.ToneWarning
		if round != nil && round.Root > 0 {
			roundLbl = fmt.Sprintf("Round #%d ×", round.Root)
		} else {
			roundLbl = "Round " + m.focusedRoundRef + " ×"
		}
	} else if round != nil && round.Root > 0 {
		if endX-x >= 84 {
			roundLbl = fmt.Sprintf("All messages ▸ Latest #%d", round.Root)
		} else if endX-x >= 52 {
			roundLbl = fmt.Sprintf("All ▸ Latest #%d", round.Root)
		} else {
			roundLbl = fmt.Sprintf("All ▸ #%d", round.Root)
		}
	} else if endX-x < 44 {
		roundLbl = "All"
	}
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

	drawLeft(roundLbl, m.btnID("scope_round"), roundTone, roundActive)

	// Scope filter chips: All | Key N | Tasks N.
	keyN, taskN := m.countTimelineCategories()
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

	// Inline round telemetry: X/Y replied, !N failed, elapsed, Budget X/Y.
	if round != nil && x < endX {
		total := len(round.Dispatches)
		if total > 0 {
			part := fmt.Sprintf(" %d/%d", round.Replied, total)
			if rect.W >= 72 {
				part += " replied"
			}
			pw := render.MeasureWidth(part)
			if x+pw < endX {
				c.DrawText(x, rect.Y, pw, part, th.PanelStyle())
				x += pw + 1
			}
		}
		if round.Failed > 0 {
			fPart := fmt.Sprintf("!%d", round.Failed)
			if rect.W >= 88 {
				fPart = fmt.Sprintf("%d failed", round.Failed)
			}
			fw := render.MeasureWidth(fPart)
			if x+fw < endX {
				c.DrawText(x, rect.Y, fw, fPart, tcell.StyleDefault.Foreground(th.Error).Background(th.Surface0).Bold(true))
				x += fw + 1
			}
		}
		if el := roundElapsedDuration(round, m.lastNow); el > 0 || round.Active > 0 {
			dPart := el.String()
			dw := render.MeasureWidth(dPart)
			if x+dw < endX {
				c.DrawText(x, rect.Y, dw, dPart, th.MutedStyle())
				x += dw + 1
			}
		}
		if total > 0 && round.Budget > 0 {
			bPart := fmt.Sprintf("Budget %d/%d", total, round.Budget)
			bw := render.MeasureWidth(bPart)
			if x+bw < endX {
				c.DrawText(x, rect.Y, bw, bPart, th.MutedStyle())
			}
		}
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
	m.timelineScrollbarRect = layout.Rect{}
	m.lastTimelineTotal = 0
	m.lastTimelineViewH = rect.H
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	if m.activeGroupID == "" {
		c.DrawTextEllipsis(rect.X+2, rect.Y+rect.H/2, max(1, rect.W-4), "No group channels yet · Type /new or press n to create a group", th.MutedStyle())
		return
	}

	contentW := max(1, rect.W-4)
	intentByCode := buildIntentMap(m.activeMessagesSource())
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
		rows = m.appendMessageRows(rows, msg, i, contentW, intentByCode, th, ctx)
		endRow := len(rows)
		msgRanges[i] = [2]int{startRow, endRow}
	}

	// 3. Render live streaming GroupDispatchLive cards (plus non-terminal dispatch fallbacks).
	if m.scope != scopeTasks {
		rows = m.appendLiveDispatchRows(rows, contentW, th)
	}

	if len(rows) == 0 {
		if len(m.activeMessagesSource()) == 0 {
			m.renderGroupWelcome(c, rect, th, ctx)
		} else {
			m.renderGroupEmptyFilter(c, rect, th, ctx)
		}
		return
	}

	// Exact row-offset preservation on upward pagination.
	if m.restoreAnchor && m.anchorMsgCode != "" {
		for i, msg := range m.filtered {
			if msg.Code == m.anchorMsgCode && i < len(msgRanges) {
				m.timelineScroll = max(0, msgRanges[i][0]+m.anchorRowDelta)
				break
			}
		}
		m.restoreAnchor = false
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

	m.lastTimelineTotal = len(rows)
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

	// Record current top visible message & row delta for future upward pagination.
	m.anchorMsgCode = ""
	m.anchorRowDelta = 0
	for i, rg := range msgRanges {
		if rg[1] > m.timelineScroll {
			m.anchorMsgCode = m.filtered[i].Code
			m.anchorRowDelta = m.timelineScroll - rg[0]
			break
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
		m.timelineScrollbarRect = sbRect
		c.DrawScrollbar(sbRect, len(rows), rect.H, m.timelineScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0), tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0))
		m.hits.Add(render.HitTarget{Rect: sbRect, Kind: render.HitScrollTrack, ID: m.btnID("tl_scroll"), ZIndex: 20})
	}
}

func (m *Model) renderGroupWelcome(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	w := max(1, rect.W-4)
	x := rect.X + 2
	mode := strings.TrimSpace(m.activeGroup.Policy.DispatchMode)
	if mode == "" {
		mode = "parallel"
	}
	title := "Invite your first agent"
	hint := "Use /add to launch Dodo, Claude, Codex, Gemini or attach a running pane."
	var examples []string
	if len(m.members) > 0 {
		title = "Start a discussion"
		hint = "Mention @" + m.members[0].Alias + " or @all to send a request."
		examples = []string{
			"@" + m.members[0].Alias + " review current changes",
			"/discuss @a @b compare approaches",
			"/council  ·  /decision  ·  /help for all commands",
		}
	}
	lines := render.WrapText(hint, w)
	blockH := 2 + len(lines) + len(examples) + 2
	y := rect.Y + max(0, (rect.H-blockH)/3)
	if y < rect.Y+rect.H && m.activeGroup.Name != "" {
		c.DrawTextEllipsis(x, y, w, "#"+m.activeGroup.Name+" · "+mode, th.MutedStyle())
		y++
	}
	if y < rect.Y+rect.H {
		c.DrawTextEllipsis(x, y, w, title, th.AccentStyle().Bold(true))
		y++
	}
	for _, ln := range lines {
		if y >= rect.Y+rect.H {
			break
		}
		c.DrawTextEllipsis(x, y, w, ln, th.MutedStyle())
		y++
	}
	if len(examples) > 0 {
		y++
		for _, ex := range examples {
			if y >= rect.Y+rect.H {
				break
			}
			c.DrawTextEllipsis(x, y, w, "  · "+ex, th.MutedStyle())
			y++
		}
		offline, _ := m.memberVisibilityCounts()
		waking := m.wakingGroups[m.activeGroupID]
		if (offline > 0 || waking) && y+1 < rect.Y+rect.H {
			y++
			lbl := fmt.Sprintf("⚡ Wake all %d offline member(s)", offline)
			if waking {
				spin := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}[m.liveTickIdx%10]
				lbl = spin + " Waking offline member(s)…"
			}
			bw := kit.MeasureButton(lbl)
			kit.DrawButton(c, m.hits, x, y, min(w, bw), kit.ButtonSpec{
				ID: m.btnID("welcome_wake"), Label: lbl, Tone: kit.ToneAccent,
			}, th)
		}
	} else if y+1 < rect.Y+rect.H {
		y++
		lbl := "+ Add member"
		bw := kit.MeasureButton(lbl)
		kit.DrawButton(c, m.hits, x, y, min(w, bw), kit.ButtonSpec{
			ID: m.btnID("welcome_add"), Label: lbl, Tone: kit.ToneAccent,
		}, th)
	}
	_ = ctx
}

func (m *Model) renderGroupEmptyFilter(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	w := max(1, rect.W-4)
	x := rect.X + 2
	y := rect.Y + max(0, (rect.H-4)/3)
	title := "No messages match current filter"
	hint := "Reset filter or search to show all group messages."
	switch m.scope {
	case scopeKey:
		title = "No key conclusions yet"
		hint = "Pin decisions with /decision or summarize a round with /summarize."
	case scopeTasks:
		title = "No task or council events yet"
		hint = "Start a worker with /task @alias or run a /council review."
	}
	c.DrawTextEllipsis(x, y, w, title, th.AccentStyle().Bold(true))
	if y+1 < rect.Y+rect.H {
		c.DrawTextEllipsis(x, y+1, w, hint, th.MutedStyle())
	}
	if y+3 < rect.Y+rect.H {
		lbl := "Show all messages"
		bw := kit.MeasureButton(lbl)
		kit.DrawButton(c, m.hits, x, y+3, min(w, bw), kit.ButtonSpec{
			ID: m.btnID("empty_reset"), Label: lbl, Tone: kit.ToneAccent,
		}, th)
	}
	_ = ctx
}
