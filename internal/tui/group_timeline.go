package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
)

type groupMessageBlock struct {
	msg      group.Message
	top      int
	body     []renderedLine
	failures []group.Dispatch
}

func (a *App) drawGroupTimeline(v *groupPaneView, g group.Group, msgs []group.Message, members []group.Member) {
	r := v.logRect
	bodyW := r.W - 4
	if v.renderW != bodyW || v.renderPalette != a.palette || v.renderASCII != a.ascii || len(v.rendered) > 240 || v.rendered == nil {
		v.rendered = make(map[string][]renderedLine)
		v.renderW, v.renderPalette, v.renderASCII = bodyW, a.palette, a.ascii
	}
	v.lastViewH = r.H
	if len(msgs) == 0 {
		v.lastTotal, v.scrollLines, v.anchorScroll = 0, 0, 0
		a.drawGroupWelcome(r, g, members)
		return
	}

	failures := make(map[string][]group.Dispatch)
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
		if group.IsTerminalDispatchStatus(d.Status) && d.Status != group.DispatchReplied {
			failures[d.TriggerMsgCode] = append(failures[d.TriggerMsgCode], d)
		}
	}
	// Only lay out blocks here. Headers, hit targets and cell styles are
	// produced for the visible rows, even for a very long Markdown reply.
	blocks := make([]groupMessageBlock, 0, len(msgs))
	total, anchor := 0, -1
	for _, m := range msgs {
		if total > 0 && m.SenderType != group.SenderSystem {
			total++
		}
		body, ok := v.rendered[m.Code]
		if !ok {
			body = a.renderSimpleMarkdown(m.Body, bodyW)
			v.rendered[m.Code] = body
		}
		b := groupMessageBlock{msg: m, top: total, body: body, failures: failures[m.Code]}
		blocks = append(blocks, b)
		if v.scrollLines > 0 && v.scrollLines == v.anchorScroll && v.anchorCode == m.Code {
			anchor = total + min(v.anchorOffset, len(body)+len(b.failures)+1)
		}
		total += 1 + len(body) + len(b.failures)
	}
	v.lastTotal = total
	maxScroll := max(0, total-r.H)
	if anchor >= 0 {
		v.scrollLines = maxScroll - anchor
	}
	v.scrollLines = min(maxScroll, max(0, v.scrollLines))
	start := maxScroll - v.scrollLines
	v.anchorCode, v.anchorScroll = "", v.scrollLines
	for _, b := range blocks {
		if b.top >= start+r.H {
			break
		}
		if b.top <= start {
			v.anchorCode, v.anchorOffset = b.msg.Code, start-b.top
		}
		y := r.Y + b.top - start
		if y+len(b.body)+len(b.failures) < r.Y {
			continue
		}
		if y >= r.Y {
			a.drawGroupMessageHeader(core.Rect{X: r.X + 1, Y: y, W: r.W - 2, H: 1}, b.msg)
		}
		y++
		bar := a.styles.Base.Foreground(a.groupAliasColor(b.msg.SenderAlias))
		for i := max(0, r.Y-y); i < len(b.body) && y+i < r.Y+r.H; i++ {
			line := b.body[i]
			if b.msg.SenderType == group.SenderAgent {
				a.put(r.X+1, y+i, 1, a.glyphs().v, bar)
			}
			if line.fill {
				a.fill(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, line.style)
			}
			a.drawRenderedLine(r.X+3, y+i, bodyW, line)
		}
		y += len(b.body)
		for i, d := range b.failures {
			if y+i < r.Y || y+i >= r.Y+r.H {
				continue
			}
			latest := last[attemptKey{b.msg.RoundSeq, d.MemberID, d.PaneUID}] == d.ID
			retry := b.msg.SenderType == group.SenderHuman && latest && (d.Status == group.DispatchFailed || d.Status == group.DispatchTimeout)
			a.drawGroupFailure(core.Rect{X: r.X + 3, Y: y + i, W: bodyW, H: 1}, b.msg, d, retry)
		}
	}
	a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H, func(top int) {
		v.scrollLines = maxScroll - top
	})
}

func (a *App) drawGroupMessageHeader(r core.Rect, m group.Message) {
	name, style := "@"+m.SenderAlias, a.styles.Base.Foreground(a.groupAliasColor(m.SenderAlias)).Bold(true)
	switch m.SenderType {
	case group.SenderHuman:
		name, style = "You", a.styles.Base.Bold(true)
	case group.SenderSystem:
		name, style = "System", a.styles.Muted
	case group.SenderAgent:
		if m.SenderPaneUID != "" {
			name += " " + a.caretRight()
			a.registerClick(r, func() { a.focusPaneByUID(m.SenderPaneUID) })
		}
	}
	meta := fmt.Sprintf("#%d", m.GroupSeq)
	room := r.W - displayWidth(name) - 4
	if m.Intent != "" {
		room -= len(m.Intent) + 2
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
	if m.SenderType == group.SenderAgent && m.CaptureSource != "" {
		src := strings.ReplaceAll(m.CaptureSource, "_", " ")
		if m.CaptureSource == group.CaptureCLIReply {
			src = "CLI"
		}
		if room >= displayWidth(meta)+displayWidth(src)+2 {
			meta = src + "  " + meta
		}
	}
	end := r.X + r.W
	if room >= displayWidth(meta) {
		end -= displayWidth(meta)
		a.put(end, r.Y, displayWidth(meta), meta, a.styles.Muted)
		end -= 2
	}
	x := r.X + a.put(r.X, r.Y, end-r.X, a.fit(name, end-r.X), style)
	if m.Intent != "" {
		st := a.styles.Info
		if m.Intent == "decision" {
			st = a.styles.Success.Bold(true)
		}
		x += a.put(x, r.Y, end-x, "  "+m.Intent, st)
	}
	if len(m.Mentions) > 0 && m.Intent != "decision" && (m.SenderType == group.SenderHuman || m.Intent == "handoff") && end-x > 5 {
		text := "  " + a.arrowRight() + " @" + strings.Join(m.Mentions, " @")
		a.put(x, r.Y, end-x, a.fit(text, end-x), a.styles.Muted)
	}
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
	st := a.styles.Danger
	if d.Status == group.DispatchCancelled {
		st = a.styles.Muted
	}
	label := "! @" + d.MemberAlias + " " + d.Status
	if d.ErrorText != "" {
		label += a.dotSep() + d.ErrorText
	}
	a.put(r.X, r.Y, w, a.fit(label, w), st)
}

func (a *App) drawGroupWelcome(r core.Rect, g group.Group, members []group.Member) {
	title, hint := "Invite your first agent", "Use /add to attach a pane or launch an agent."
	action := func() { a.openGroupAddMemberModal(g.ID) }
	if len(members) > 0 {
		title = "Start a discussion"
		hint = "Mention @" + members[0].Alias + " or @all to send a request."
		action = nil
	}
	w := r.W - 4
	lines := wrapText(hint, w)
	y := r.Y + max(0, (r.H-len(lines)-1)/3)
	x := r.X + 2
	n := a.put(x, y, w, a.fit(title, w), a.styles.Accent.Bold(true))
	a.registerClick(core.Rect{X: x, Y: y, W: n, H: 1}, action)
	for _, line := range lines {
		y++
		if y >= r.Y+r.H {
			break
		}
		a.put(x, y, w, line, a.styles.Muted)
	}
}
