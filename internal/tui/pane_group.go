package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
)

var groupSlashCmds = []slashCmd{
	{"/round", "Focus a discussion (/round [seq|code], /round all to return)"},
	{"/retry", "Retry only a failed member after confirmation (/retry @alias [seq|code])"},
	{"/summarize", "Ask one agent to summarize (/summarize @alias [seq|code])"},
	{"/decision", "Record a decision without waking members"},
	{"/task", "Start a new worktree task after confirmation (/task @alias instructions)"},
	{"/tasks", "Review worker progress, results and decisions"},
	{"/add", "Add a recognized agent or running pane to this group"},
	{"/remove", "Remove a member (/remove @alias)"},
	{"/members", "List group members and live status"},
	{"/new", "Create a new group (/new <name> [topic])"},
	{"/switch", "Switch to another group"},
	{"/topic", "Set group topic (/topic <text>)"},
	{"/continue", "Resume Loop Guard pause (/continue [hops])"},
	{"/stop", "Cancel active dispatches (/stop [@alias])"},
	{"/policy", "Configure routing & Loop Guard policy"},
	{"/export", "Export group conversation to Markdown (/export [path])"},
	{"/clear", "Clear group history and reset Loop Guard"},
	{"/help", "Show group chat shortcuts & commands"},
}

type groupACItem struct {
	label  string
	detail string
	insert string
	isFile bool
}

type groupPaneView struct {
	paneID      int
	groupID     string
	returnTabID int
	membersOpen bool

	drafts map[string]groupDraft
	groupDraft
	inputRect     core.Rect
	logRect       core.Rect
	acMode        string
	acStart       int
	acItems       []groupACItem
	acIdx         int
	acRect        core.Rect
	lastTotal     int
	lastViewH     int
	round         *group.Round
	renderW       int
	renderPalette Palette
	rendered      map[string][]renderedLine
}

type groupDraft struct {
	roundRef    string
	scrollLines int
	input       []rune
	cursor      int
	history     []string
	histIdx     int
	histDraft   string
}

func (v *groupPaneView) bind(id string) {
	if v.groupID == id {
		return
	}
	if v.drafts == nil {
		v.drafts = make(map[string]groupDraft)
	}
	if v.groupID != "" {
		v.drafts[v.groupID] = v.groupDraft
	}
	draft, ok := v.drafts[id]
	if !ok {
		draft.histIdx = -1
	}
	*v = groupPaneView{paneID: v.paneID, returnTabID: v.returnTabID, groupID: id, groupDraft: draft, drafts: v.drafts, membersOpen: v.membersOpen}
}

func newGroupPaneView() *groupPaneView {
	return &groupPaneView{groupDraft: groupDraft{histIdx: -1}}
}

func (a *App) groupView(paneID int) *groupPaneView {
	v, ok := a.groupViews[paneID]
	if !ok {
		v = newGroupPaneView()
		v.paneID = paneID
		a.groupViews[paneID] = v
	}
	return v
}

func (a *App) openGroupPane() {
	a.openGroupPaneWithID("")
}

func (a *App) openGroupPaneWithID(groupID string) {
	if a.mgr == nil {
		return
	}
	var g group.Group
	if strings.TrimSpace(groupID) != "" {
		if eng, err := a.mgr.GroupEngine(); err == nil {
			if found, gerr := eng.Store().GetGroup(groupID); gerr == nil {
				g = found
			}
		}
	}

	wsID, tabID := a.viewScope()
	p, targetTabID, prevTabID, _ := a.mgr.FocusOrOpenTabWithKindIn(wsID, tabID, core.PaneGroup, !a.viewOverride)
	if a.viewOverride && targetTabID > 0 {
		a.viewTabID = targetTabID
	}
	if p != nil {
		v := a.groupView(p.ID)
		if prevTabID != 0 {
			v.returnTabID = prevTabID
		}
		if g.ID == "" {
			if id := a.mgr.GroupPaneID(p.ID); id != "" {
				if eng, err := a.mgr.GroupEngine(); err == nil {
					g, _ = eng.Store().GetGroup(id)
				}
			}
			if g.ID == "" {
				g, _ = a.mgr.EnsureDefaultGroup()
			}
		}
		if g.ID != "" {
			v.bind(g.ID)
			a.mgr.BindGroupPane(p.ID, g.ID, "#"+g.Name)
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) resolvePaneGroup(p *core.Pane, v *groupPaneView) (group.Group, []group.Member, []group.Dispatch, []group.Message, error) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return group.Group{}, nil, nil, nil, err
	}
	gid := strings.TrimSpace(v.groupID)
	if gid == "" {
		gid = a.mgr.GroupPaneID(p.ID)
	}
	var g group.Group
	if gid != "" {
		g, err = eng.Store().GetGroup(gid)
	}
	if gid == "" || err != nil {
		g, err = a.mgr.EnsureDefaultGroup()
		if err != nil {
			return group.Group{}, nil, nil, nil, err
		}
	}
	v.bind(g.ID)
	if a.mgr.GroupPaneID(p.ID) != g.ID {
		a.mgr.BindGroupPane(p.ID, g.ID, "#"+g.Name)
	}
	members, err := a.mgr.GroupMembers(g.ID)
	if err != nil {
		return g, nil, nil, nil, err
	}
	active, err := eng.Store().ActiveDispatches(g.ID)
	if err != nil {
		return g, nil, nil, nil, err
	}
	v.round = nil
	if r, rerr := eng.Store().Round(g.ID, v.roundRef); rerr == nil {
		v.round = &r
		if v.roundRef != "" {
			g.LoopGuard = r.LoopGuard
			g.Policy.DispatchMode = r.Mode
			active = nil
			for _, d := range r.Dispatches {
				if !group.IsTerminalDispatchStatus(d.Status) {
					active = append(active, d)
				}
			}
			return g, members, active, r.Messages, nil
		}
	} else if v.roundRef != "" {
		v.roundRef = ""
		a.Toast("Discussion unavailable; showing all messages")
	}
	msgs, err := eng.Store().ListMessages(g.ID, 0, 120)
	if err != nil {
		return g, nil, nil, nil, err
	}
	return g, members, active, msgs, nil
}

func (a *App) groupAliasColor(alias string) tcell.Color {
	switch strings.ToLower(alias) {
	case "human":
		return a.palette.FG
	case "system":
		return a.palette.Muted
	case "dodo":
		return a.palette.Accent
	case "claude":
		return a.palette.Warning
	case "codex":
		return a.palette.Success
	case "gemini", "agy":
		return a.palette.Info
	}
	palette := []tcell.Color{a.palette.Accent, a.palette.Info, a.palette.Success, a.palette.Warning}
	sum := 0
	for i := 0; i < len(alias); i++ {
		sum += int(alias[i])
	}
	return palette[sum%len(palette)]
}

func (a *App) groupMemberGlyph(status string) (string, tcell.Color) {
	switch status {
	case "working", "delivering":
		if a.ascii {
			return "*", a.palette.Info
		}
		return "◐", a.palette.Info
	case "queued":
		if a.ascii {
			return "~", a.palette.Muted
		}
		return "◔", a.palette.Muted
	case "permission":
		if a.ascii {
			return "!", a.palette.Warning
		}
		return "⚠", a.palette.Warning
	case "error", "offline":
		if a.ascii {
			return "x", a.palette.Danger
		}
		return "✕", a.palette.Danger
	default:
		if a.ascii {
			return "o", a.palette.Success
		}
		return "●", a.palette.Success
	}
}

func (a *App) drawGroupPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	if p == nil || a.mgr == nil {
		return
	}
	v := a.groupView(p.ID)
	g, members, active, msgs, err := a.resolvePaneGroup(p, v)
	title := "◆ Group"
	if a.ascii {
		title = "* Group"
	}
	badge, badgeSt := "", a.styles.Muted
	if err == nil {
		title = fmt.Sprintf("%s #%s (%d)", "◆", g.Name, len(members))
		if a.ascii {
			title = fmt.Sprintf("* #%s (%d)", g.Name, len(members))
		}
		hasPerm := false
		hasWork := false
		for _, d := range active {
			if d.Status == group.DispatchPermission {
				hasPerm = true
			} else if d.Status == group.DispatchWorking || d.Status == group.DispatchDelivering || d.Status == group.DispatchQueued {
				hasWork = true
			}
		}
		switch {
		case hasPerm:
			badge, badgeSt = a.statusChip("permission", "perm")
		case hasWork:
			badge, badgeSt = a.statusChip("running", fmt.Sprintf("working(%d)", len(active)))
		case g.LoopGuard.Paused:
			badge = "paused"
			badgeSt = a.styles.WarningPill
		default:
			badge, badgeSt = a.statusChip("idle", "ready")
		}
	}

	inner := a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, true, p.ID, a.paneAttentionFor(p.ID))
	if inner.W < 10 || inner.H < 5 {
		return
	}
	if err != nil {
		a.put(inner.X+1, inner.Y+1, inner.W-2, a.fit("Group error: "+err.Error(), inner.W-2), a.styles.Danger)
		return
	}

	// 1. Member bar (1 row; collapsible pill on narrow terminals < 72 cols).
	curY := inner.Y
	a.fill(core.Rect{X: inner.X, Y: curY, W: inner.W, H: 1}, a.styles.Surface)
	mx := inner.X + 1
	maxX := inner.X + inner.W - 1
	if inner.W < 72 && !v.membersOpen {
		lbl := fmt.Sprintf(" Members: %d ▾ ", len(members))
		w := a.drawPill(mx, curY, lbl, a.styles.Raised.Foreground(a.palette.FG))
		a.registerClick(core.Rect{X: mx, Y: curY, W: w, H: 1}, func() { v.membersOpen = !v.membersOpen })
		mx += w + 1
	} else {
		for _, mem := range members {
			m := mem
			glyph, col := a.groupMemberGlyph(m.Status)
			lbl := fmt.Sprintf(" %s @%s ", glyph, m.Alias)
			lw := displayWidth(lbl)
			if mx+lw+10 > maxX {
				break
			}
			st := a.styles.Raised.Foreground(col)
			w := a.drawPill(mx, curY, lbl, st)
			rect := core.Rect{X: mx, Y: curY, W: w, H: 1}
			a.registerClick(rect, func() { a.jumpToGroupMember(m) })
			a.registerRightClick(rect, func() { a.openGroupMemberMenu(rect, g.ID, m) })
			mx += w + 1
		}
	}
	// Right-aligned action pills: [+ Add] [Policy] [▾]
	rx := maxX
	swLabel := " ▾ # "
	swW := displayWidth(swLabel)
	if rx-swW >= mx {
		rx -= swW
		a.drawPill(rx, curY, swLabel, a.styles.Raised.Foreground(a.palette.FG))
		a.registerClick(core.Rect{X: rx, Y: curY, W: swW, H: 1}, func() { a.openGroupSwitcherModal(p.ID) })
		rx--
	}
	polLabel := " Policy "
	polW := displayWidth(polLabel)
	if rx-polW >= mx {
		rx -= polW
		a.drawPill(rx, curY, polLabel, a.styles.Raised.Foreground(a.palette.Muted))
		a.registerClick(core.Rect{X: rx, Y: curY, W: polW, H: 1}, func() { a.openGroupPolicyModal(g.ID) })
		rx--
	}
	addLabel := " + Add "
	addW := displayWidth(addLabel)
	if rx-addW >= mx {
		rx -= addW
		a.drawPill(rx, curY, addLabel, a.styles.AccentPill)
		a.registerClick(core.Rect{X: rx, Y: curY, W: addW, H: 1}, func() { a.openGroupAddMemberModal(g.ID) })
	}
	curY++

	// Optional topic line
	if g.Topic != "" && inner.H >= 8 {
		a.put(inner.X+1, curY, inner.W-2, a.fit(g.Topic, inner.W-2), a.styles.Muted)
		curY++
	}
	div := "─"
	if a.ascii {
		div = "-"
	}
	a.put(inner.X, curY, inner.W, strings.Repeat(div, inner.W), a.styles.Border)
	curY++

	// Footer & composer sizing.
	footerH := 1
	composerLines := 1
	if len(v.input) > 0 {
		if strings.ContainsRune(string(v.input), '\n') {
			composerLines = min(4, strings.Count(string(v.input), "\n")+1)
		}
	}
	pauseBannerH := 0
	if g.LoopGuard.Paused {
		pauseBannerH = 1
	}
	composerBorderH := composerLines + 2
	logH := max(1, inner.Y+inner.H-curY-pauseBannerH-composerBorderH-footerH)
	v.logRect = core.Rect{X: inner.X, Y: curY, W: inner.W, H: logH}

	// 2. Message Timeline
	type lineItem struct {
		text  string
		style tcell.Style
		runs  []styledRun
		click func()
	}
	var rows []lineItem
	bodyW := max(12, inner.W-4)
	if v.renderW != bodyW || v.renderPalette != a.palette || len(v.rendered) > 240 || v.rendered == nil {
		v.rendered = make(map[string][]renderedLine)
		v.renderW = bodyW
		v.renderPalette = a.palette
	}
	if len(msgs) == 0 {
		rows = append(rows, lineItem{text: "Welcome to #" + g.Name + "!", style: a.styles.Base.Bold(true)})
		rows = append(rows, lineItem{text: "Click [+ Add] or type /add to invite agents (running panes, built-in dodo, or installed CLIs).", style: a.styles.Muted})
		rows = append(rows, lineItem{text: "Use @alias or @all to invoke members. Use /round to focus a discussion.", style: a.styles.Muted})
	} else {
		for _, msg := range msgs {
			m := msg
			ts := m.CreatedAt.Local().Format("15:04")
			nameCol := a.groupAliasColor(m.SenderAlias)
			header := fmt.Sprintf("%s  @%s", ts, m.SenderAlias)
			if m.SenderType == group.SenderHuman {
				header = fmt.Sprintf("%s  human", ts)
			} else if m.SenderType == group.SenderSystem {
				header = fmt.Sprintf("%s  system", ts)
			}
			header += fmt.Sprintf("  #%d", m.GroupSeq)
			if m.Intent != "" {
				header += "  [" + m.Intent + "]"
			}
			if len(m.Mentions) > 0 && m.Intent != "decision" && (m.SenderType == group.SenderHuman || m.Intent == "handoff") {
				var tags []string
				for _, t := range m.Mentions {
					tags = append(tags, "@"+t)
				}
				header += " " + a.arrowRight() + " " + strings.Join(tags, " ")
			}
			if m.ReplyToCode != "" {
				header += fmt.Sprintf("  ↩ #%d", m.ReplyToSeq)
			}
			meta := ""
			if m.CaptureSource != "" && m.CaptureSource != group.CaptureHuman && m.CaptureSource != group.CaptureSystem {
				meta = "  (" + m.CaptureSource + ")"
			}
			var jumpFn func()
			if m.SenderType == group.SenderAgent && m.SenderPaneUID != "" {
				uid := m.SenderPaneUID
				jumpFn = func() { a.focusPaneByUID(uid) }
				meta += "  [Jump]"
			}
			hSt := a.styles.Base.Foreground(nameCol).Bold(true)
			if m.SenderType == group.SenderSystem {
				hSt = a.styles.Muted
			}
			rows = append(rows, lineItem{text: header + meta, style: hSt, click: jumpFn})

			rendered, ok := v.rendered[m.Code]
			if !ok {
				rendered = a.renderSimpleMarkdown(m.Body, bodyW)
				v.rendered[m.Code] = rendered
			}
			if len(rendered) == 0 {
				for _, ln := range wrapText(m.Body, bodyW) {
					rows = append(rows, lineItem{text: "  " + ln, style: a.styles.Base})
				}
			} else {
				for _, rl := range rendered {
					rows = append(rows, lineItem{text: "  " + rl.text, style: rl.style, runs: rl.runs})
				}
			}
			rows = append(rows, lineItem{text: "", style: a.styles.Base})
		}
	}

	if v.round != nil {
		for _, d := range v.round.Dispatches {
			if group.IsTerminalDispatchStatus(d.Status) && d.Status != group.DispatchReplied {
				rows = append(rows, lineItem{text: fmt.Sprintf("#%d · @%s %s · %s", d.TriggerMsgSeq, d.MemberAlias, d.Status, d.ErrorText), style: a.styles.Danger})
			}
		}
	}
	// Active dispatch progress rows.
	for _, d := range active {
		disp := d
		glyph, col := a.groupMemberGlyph(disp.Status)
		elapsed := ""
		if !disp.StartedAt.IsZero() {
			elapsed = fmt.Sprintf(" · %.1fs", time.Since(disp.StartedAt).Seconds())
		}
		txt := fmt.Sprintf("%s @%s  %s%s", glyph, disp.MemberAlias, disp.Status, elapsed)
		if disp.Status == group.DispatchPermission {
			txt += "  [Jump to approve]"
		}
		uid := disp.PaneUID
		var fn func()
		if uid != "" {
			fn = func() { a.focusPaneByUID(uid) }
		}
		rows = append(rows, lineItem{text: txt, style: a.styles.Base.Foreground(col), click: fn})
	}

	v.lastTotal = len(rows)
	v.lastViewH = logH
	maxScroll := max(0, len(rows)-logH)
	if v.scrollLines > maxScroll {
		v.scrollLines = maxScroll
	}
	start := max(0, len(rows)-logH-v.scrollLines)
	end := min(len(rows), start+logH)
	for i := start; i < end; i++ {
		ry := curY + (i - start)
		item := rows[i]
		if len(item.runs) > 0 {
			cx := inner.X + 3
			for _, run := range item.runs {
				w := displayWidth(run.text)
				if cx+w > inner.X+inner.W-1 {
					w = inner.X + inner.W - 1 - cx
				}
				if w <= 0 {
					break
				}
				a.put(cx, ry, w, a.fit(run.text, w), run.style)
				cx += w
			}
		} else {
			a.put(inner.X+1, ry, inner.W-2, a.fit(item.text, inner.W-2), item.style)
		}
		if item.click != nil {
			a.registerClick(core.Rect{X: inner.X + 1, Y: ry, W: inner.W - 2, H: 1}, item.click)
		}
	}
	curY += logH

	// 3. Loop Guard Pause Banner
	if g.LoopGuard.Paused {
		a.fill(core.Rect{X: inner.X, Y: curY, W: inner.W, H: 1}, a.styles.WarningPill)
		msg := fmt.Sprintf(" ⏸ Loop Guard paused (%s) ", g.LoopGuard.PauseReason)
		var rounds []string
		seen := make(map[int64]bool)
		for _, pending := range g.LoopGuard.Pending {
			if !seen[pending.RoundSeq] {
				seen[pending.RoundSeq] = true
				rounds = append(rounds, strconv.FormatInt(pending.RoundSeq, 10))
			}
		}
		if len(rounds) > 1 {
			msg = " ⏸ Select /round <number> to resume · paused rounds " + strings.Join(rounds, ", ")
			a.put(inner.X+1, curY, inner.W-2, a.fit(msg, inner.W-2), a.styles.WarningPill)
		} else {
			a.put(inner.X+1, curY, inner.W-16, a.fit(msg, inner.W-16), a.styles.WarningPill)
			btn := " [Continue +3] "
			bw := displayWidth(btn)
			bx := inner.X + inner.W - bw - 1
			a.put(bx, curY, bw, btn, a.styles.Selection.Bold(true))
			a.registerClick(core.Rect{X: bx, Y: curY, W: bw, H: 1}, func() { a.groupContinue(g.ID, v.roundRef, group.DefaultMaxHops) })
		}
		curY++
	}

	// 4. Composer
	compRect := core.Rect{X: inner.X, Y: curY, W: inner.W, H: composerBorderH}
	v.inputRect = compRect
	inputInner := a.drawPaneFrame(compRect, "", "", a.styles.Muted, focused && a.focus == FocusGroupInput, 0)
	inputLines, curRow, curCol := wrapComposerLines(v.input, v.cursor, max(1, inputInner.W-2))
	if len(inputLines) == 0 {
		inputLines = []string{""}
	}
	vStart := max(0, len(inputLines)-inputInner.H)
	if curRow < vStart {
		vStart = curRow
	}
	if len(v.input) == 0 {
		placeholder := "Message @all or @member…  (/round, /summarize, /stop)"
		a.put(inputInner.X+2, inputInner.Y, inputInner.W-2, a.fit(placeholder, inputInner.W-2), a.styles.Muted)
		a.put(inputInner.X, inputInner.Y, 2, "> ", a.styles.Base.Foreground(a.palette.Accent).Bold(true))
	} else {
		for row := 0; row < inputInner.H && vStart+row < len(inputLines); row++ {
			prefix := "  "
			if vStart+row == 0 {
				prefix = "> "
			}
			a.put(inputInner.X, inputInner.Y+row, 2, prefix, a.styles.Base.Foreground(a.palette.Accent).Bold(true))
			a.put(inputInner.X+2, inputInner.Y+row, inputInner.W-2, a.fit(inputLines[vStart+row], inputInner.W-2), a.styles.Base)
		}
	}
	if focused && a.focus == FocusGroupInput && a.modal == nil && a.formModal == nil && a.screen != nil {
		sy := inputInner.Y + max(0, curRow-vStart)
		sx := min(inputInner.X+inputInner.W-1, inputInner.X+2+curCol)
		a.screen.ShowCursor(sx, sy)
	}
	a.registerClick(compRect, func() {
		a.focus = FocusGroupInput
		a.syncTerminalFocus()
	})
	curY += composerBorderH

	// 5. Footer bar
	footer := fmt.Sprintf(" %s · %d parallel · %d dispatches/round · /policy", g.Policy.DispatchMode, g.Policy.MaxParallelAgents, g.Policy.MaxDispatchesPerRound)
	if v.round != nil {
		scope := "Latest"
		if v.roundRef != "" {
			scope = "Focused"
		}
		footer = fmt.Sprintf(" %s · %s · %s", scope, v.round.Status(), g.Policy.DispatchMode)
		ref := v.round.Messages[0].Code
		a.registerClick(core.Rect{X: inner.X, Y: curY, W: inner.W, H: 1}, func() {
			if v.roundRef == "" {
				v.roundRef = ref
			} else {
				v.roundRef = ""
			}
			v.scrollLines = 0
		})
	}
	if draft := strings.TrimSpace(string(v.input)); draft != "" && !strings.HasPrefix(draft, "/") {
		parsed := group.ParseMentions(draft, members, "human")
		targets := parsed.Targets
		if len(targets) == 0 && !g.Policy.RequireMention {
			targets = members
		}
		if len(targets) > 0 {
			var labels []string
			for _, m := range targets {
				label := "@" + m.Alias
				if m.Status != "" && m.Status != "idle" {
					label += " (" + m.Status + ")"
				}
				labels = append(labels, label)
			}
			footer = " Send to " + strings.Join(labels, ", ") + " · " + g.Policy.DispatchMode
		} else {
			footer = " Note only · no agents will be invoked"
		}
		if len(parsed.UnknownMentions) > 0 {
			footer = " Unknown @" + strings.Join(parsed.UnknownMentions, ", @") + " ·" + footer
		}
	}
	a.fill(core.Rect{X: inner.X, Y: curY, W: inner.W, H: 1}, a.styles.Surface)
	a.put(inner.X, curY, inner.W, a.fit(footer, inner.W), a.styles.Muted)

	// 6. Autocomplete popup above composer
	if focused && a.focus == FocusGroupInput && v.acMode != "" && len(v.acItems) > 0 {
		a.drawGroupAutocomplete(compRect, v)
	} else {
		v.acRect = core.Rect{}
	}
}

func (a *App) drawGroupAutocomplete(compRect core.Rect, v *groupPaneView) {
	maxItems := min(10, len(v.acItems))
	h := maxItems + 2
	w := min(compRect.W, 64)
	y := compRect.Y - h
	if y < 1 {
		y = 1
	}
	popR := core.Rect{X: compRect.X, Y: y, W: w, H: h}
	v.acRect = popR
	inner := a.drawPaneFrame(popR, "Complete ("+v.acMode+")", "", a.styles.Muted, true, 0)
	start := 0
	if v.acIdx >= maxItems {
		start = v.acIdx - maxItems + 1
	}
	for i := 0; i < maxItems && start+i < len(v.acItems); i++ {
		idx := start + i
		it := v.acItems[idx]
		st := a.styles.Base
		if idx == v.acIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, st)
		}
		line := it.label
		if it.detail != "" {
			line += "  " + it.detail
		}
		a.put(inner.X, inner.Y+i, inner.W, a.fit(line, inner.W), st)
		capturedIdx := idx
		a.registerClick(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, func() {
			v.acIdx = capturedIdx
			a.acceptGroupAutocomplete(v)
		})
	}
}

func (a *App) updateGroupAutocomplete(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	v.acMode = ""
	v.acItems = nil
	v.acIdx = 0
	v.acRect = core.Rect{}
	if v.cursor < 0 || v.cursor > len(v.input) {
		return
	}
	before := string(v.input[:v.cursor])
	if before == "" {
		return
	}
	// Slash command autocomplete at start of input.
	if strings.HasPrefix(before, "/") && !strings.ContainsAny(before, " \t\n") {
		q := strings.ToLower(before[1:])
		for _, c := range groupSlashCmds {
			if q == "" || strings.Contains(strings.ToLower(c.name), q) {
				v.acItems = append(v.acItems, groupACItem{
					label:  fmt.Sprintf("%-11s", c.name),
					detail: c.desc,
					insert: c.name + " ",
				})
			}
		}
		if len(v.acItems) > 0 {
			v.acMode = "/"
			v.acStart = 0
		}
		return
	}
	// Dual @ autocomplete: group members first (@all + aliases), then workspace files.
	idx := strings.LastIndex(before, "@")
	if idx < 0 || (idx > 0 && !strings.ContainsAny(before[idx-1:idx], " \t\n")) {
		return
	}
	token := before[idx+1:]
	if strings.ContainsAny(token, " \t\n") {
		return
	}
	lowTok := strings.ToLower(token)
	fileOnly := strings.ContainsAny(token, `/\.`)

	if !fileOnly {
		if lowTok == "" || strings.Contains("all", lowTok) {
			v.acItems = append(v.acItems, groupACItem{
				label:  "@all",
				detail: "mention all group members",
				insert: "@all ",
			})
		}
		if eng, err := a.mgr.GroupEngine(); err == nil && v.groupID != "" {
			if members, merr := eng.Store().ListMembers(v.groupID); merr == nil {
				for _, m := range members {
					if lowTok != "" && !strings.Contains(strings.ToLower(m.Alias), lowTok) && !strings.Contains(strings.ToLower(m.AgentID), lowTok) {
						continue
					}
					v.acItems = append(v.acItems, groupACItem{
						label:  "@" + m.Alias,
						detail: m.AgentID + " (" + m.Source + ")",
						insert: "@" + m.Alias + " ",
					})
				}
			}
		}
	}

	if ws != nil && ws.Files != nil {
		type scored struct {
			path  string
			score int
		}
		var files []scored
		for _, f := range ws.Files.AllFiles() {
			if token == "" {
				files = append(files, scored{path: f, score: a.fileMRUBoost(ws.Root, f)})
				continue
			}
			if res := fuzzyScore(token, f, true); res.matched {
				files = append(files, scored{path: f, score: res.score + a.fileMRUBoost(ws.Root, f)})
			}
		}
		sort.SliceStable(files, func(i, j int) bool { return files[i].score > files[j].score })
		limit := 12
		if len(files) < limit {
			limit = len(files)
		}
		for _, f := range files[:limit] {
			v.acItems = append(v.acItems, groupACItem{
				label:  "@" + f.path,
				detail: "file",
				insert: mentionPath(f.path) + " ",
				isFile: true,
			})
		}
	}

	if len(v.acItems) > 0 {
		v.acMode = "@"
		v.acStart = len([]rune(before[:idx]))
	}
}

func (a *App) acceptGroupAutocomplete(v *groupPaneView) {
	if v.acIdx < 0 || v.acIdx >= len(v.acItems) || v.acStart < 0 || v.acStart > v.cursor || v.cursor > len(v.input) {
		v.acMode = ""
		v.acItems = nil
		v.acRect = core.Rect{}
		return
	}
	rep := []rune(v.acItems[v.acIdx].insert)
	out := make([]rune, 0, len(v.input)+len(rep))
	out = append(out, v.input[:v.acStart]...)
	out = append(out, rep...)
	out = append(out, v.input[v.cursor:]...)
	v.input = out
	v.cursor = v.acStart + len(rep)
	v.acMode = ""
	v.acItems = nil
	v.acRect = core.Rect{}
}

func (a *App) handleGroupKey(e *tcell.EventKey, name string) {
	vs := a.currentView()
	if vs.WS == nil || vs.ActivePane == nil || vs.ActivePane.Kind != core.PaneGroup {
		return
	}
	p := vs.ActivePane
	v := a.groupView(p.ID)

	if a.focus == FocusGroupLog {
		switch name {
		case "tab", "i", "enter":
			a.focus = FocusGroupInput
		case "up", "k":
			v.scrollLines++
		case "down", "j":
			v.scrollLines = max(0, v.scrollLines-1)
		case "pageup":
			v.scrollLines += max(1, v.lastViewH-2)
		case "pagedown":
			v.scrollLines = max(0, v.scrollLines-max(1, v.lastViewH-2))
		case "g":
			v.scrollLines = max(0, v.lastTotal-v.lastViewH)
		case "shift+g":
			v.scrollLines = 0
		case "a":
			a.openGroupAddMemberModal(v.groupID)
		case "p":
			a.openGroupPolicyModal(v.groupID)
		case "s":
			a.openGroupSwitcherModal(p.ID)
		case "escape":
			if v.returnTabID != 0 {
				a.switchWorkspaceTab(vs.WSID, v.returnTabID)
			}
		}
		return
	}

	// Autocomplete navigation takes precedence when open.
	if v.acMode != "" && len(v.acItems) > 0 {
		switch name {
		case "up":
			v.acIdx--
			if v.acIdx < 0 {
				v.acIdx = len(v.acItems) - 1
			}
			return
		case "down":
			v.acIdx = (v.acIdx + 1) % len(v.acItems)
			return
		case "tab", "enter":
			a.acceptGroupAutocomplete(v)
			return
		case "escape":
			v.acMode = ""
			v.acItems = nil
			v.acRect = core.Rect{}
			return
		}
	}

	switch name {
	case "tab":
		a.focus = FocusGroupLog
		return
	case "escape":
		if len(v.input) > 0 {
			v.input = nil
			v.cursor = 0
			return
		}
		a.focus = FocusGroupLog
		return
	case "ctrl+c":
		if len(v.input) > 0 {
			v.input = nil
			v.cursor = 0
			return
		}
		a.groupStop(v.groupID, v.roundRef, "")
		return
	case "shift+enter", "alt+enter", "ctrl+j":
		v.input = append(v.input[:v.cursor], append([]rune{'\n'}, v.input[v.cursor:]...)...)
		v.cursor++
		return
	case "enter":
		a.submitGroupInput(vs.WS, p, v)
		return
	case "left":
		if v.cursor > 0 {
			v.cursor--
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "right":
		if v.cursor < len(v.input) {
			v.cursor++
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "home", "ctrl+a":
		v.cursor = 0
		return
	case "end", "ctrl+e":
		v.cursor = len(v.input)
		return
	case "backspace":
		if v.cursor > 0 {
			v.input = append(v.input[:v.cursor-1], v.input[v.cursor:]...)
			v.cursor--
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "delete":
		if v.cursor < len(v.input) {
			v.input = append(v.input[:v.cursor], v.input[v.cursor+1:]...)
		}
		a.updateGroupAutocomplete(vs.WS, p, v)
		return
	case "up":
		if len(v.history) > 0 {
			if v.histIdx < 0 {
				v.histDraft = string(v.input)
				v.histIdx = len(v.history) - 1
			} else if v.histIdx > 0 {
				v.histIdx--
			}
			v.input = []rune(v.history[v.histIdx])
			v.cursor = len(v.input)
		}
		return
	case "down":
		if v.histIdx >= 0 {
			if v.histIdx < len(v.history)-1 {
				v.histIdx++
				v.input = []rune(v.history[v.histIdx])
			} else {
				v.histIdx = -1
				v.input = []rune(v.histDraft)
			}
			v.cursor = len(v.input)
		}
		return
	case "pageup":
		v.scrollLines += max(1, v.lastViewH-2)
		return
	case "pagedown":
		v.scrollLines = max(0, v.scrollLines-max(1, v.lastViewH-2))
		return
	}

	if e != nil && e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		rs := []rune(e.Str())
		if len(rs) > 0 {
			out := make([]rune, 0, len(v.input)+len(rs))
			out = append(out, v.input[:v.cursor]...)
			out = append(out, rs...)
			out = append(out, v.input[v.cursor:]...)
			v.input = out
			v.cursor += len(rs)
			a.updateGroupAutocomplete(vs.WS, p, v)
		}
	}
}

func (a *App) submitGroupInput(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	raw := strings.TrimSpace(string(v.input))
	if raw == "" {
		return
	}
	v.history = append(v.history, raw)
	v.histIdx = -1
	v.histDraft = ""
	v.input = nil
	v.cursor = 0
	v.acMode = ""
	v.acItems = nil
	v.acRect = core.Rect{}
	v.scrollLines = 0

	if strings.HasPrefix(raw, "/") {
		fields := strings.Fields(raw)
		cmd := strings.ToLower(fields[0])
		arg := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))
		a.handleGroupSlashCmd(p, v, cmd, arg)
		return
	}

	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	res, err := eng.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderHuman,
		Body:       raw,
		ReplyToRef: v.roundRef,
	})
	if err != nil {
		v.input = []rune(raw)
		v.cursor = len(v.input)
		a.Toast("Send failed: " + err.Error())
		return
	}
	if len(res.UnknownMentions) > 0 {
		a.Toast("Unknown @mention: @" + strings.Join(res.UnknownMentions, ", @"))
	} else if len(res.Dispatches) > 0 {
		a.Toast(fmt.Sprintf("Dispatched to %d member(s)", len(res.Dispatches)))
	}
}

func (a *App) handleGroupSlashCmd(p *core.Pane, v *groupPaneView, cmd, arg string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	switch cmd {
	case "/round":
		if arg == "all" {
			v.roundRef = ""
			v.scrollLines = 0
			return
		}
		r, err := eng.Store().Round(v.groupID, arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		v.roundRef = r.Messages[0].Code
		v.scrollLines = 0
		a.Toast(r.Status() + " · /round all to return")
	case "/retry", "/summarize":
		fields := strings.Fields(arg)
		if len(fields) < 1 || len(fields) > 2 {
			a.Toast("Usage: " + cmd + " @alias [seq|code]")
			return
		}
		ref := v.roundRef
		if len(fields) == 2 {
			ref = fields[1]
		}
		if cmd == "/retry" {
			a.confirmGroupRetry(eng, v.groupID, ref, fields[0])
			return
		}
		if _, err := eng.Summarize(v.groupID, ref, fields[0]); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Requested summary from @" + group.NormalizeAlias(fields[0]))
	case "/decision":
		if arg == "" {
			a.Toast("Usage: /decision <agreed outcome>")
			return
		}
		r, err := eng.Store().Round(v.groupID, v.roundRef)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		if _, err := eng.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: r.Messages[0].Code, Body: arg, SenderType: group.SenderHuman, Intent: "decision"}); err != nil {
			a.Toast(err.Error())
		}
	case "/task":
		a.confirmGroupTask(eng, v.groupID, v.roundRef, arg)
	case "/tasks":
		a.openTasks()
	case "/add":
		a.openGroupAddMemberModal(v.groupID)
	case "/remove", "/kick":
		if arg == "" {
			a.Toast("Usage: /remove @alias")
			return
		}
		a.confirmRemoveGroupMember(v.groupID, arg)
	case "/members":
		members, _ := eng.Store().ListMembers(v.groupID)
		if len(members) == 0 {
			a.Toast("No members yet — use /add")
			return
		}
		var names []string
		for _, m := range members {
			names = append(names, "@"+m.Alias+"("+m.AgentID+")")
		}
		a.Toast(strings.Join(names, " · "))
	case "/new":
		fields := strings.Fields(arg)
		if len(fields) == 0 {
			a.openGroupCreateModal(p.ID)
			return
		}
		topic := strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
		g, err := eng.Store().CreateGroup(fields[0], topic, 0, group.DefaultPolicy())
		if err != nil {
			a.Toast(err.Error())
			return
		}
		v.bind(g.ID)
		a.mgr.BindGroupPane(p.ID, g.ID, "#"+g.Name)
		a.Toast("Created #" + g.Name)
	case "/switch":
		a.openGroupSwitcherModal(p.ID)
	case "/topic":
		if arg == "" {
			a.Toast("Usage: /topic <text>")
			return
		}
		if _, err := eng.Store().UpdateGroupTopic(v.groupID, arg); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Topic updated")
	case "/continue", "/resume":
		hops := group.DefaultMaxHops
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n > 0 {
			hops = n
		}
		a.groupContinue(v.groupID, v.roundRef, hops)
	case "/stop", "/cancel":
		a.groupStop(v.groupID, v.roundRef, arg)
	case "/policy":
		a.openGroupPolicyModal(v.groupID)
	case "/export":
		md, err := eng.Store().ExportMarkdown(v.groupID)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		out := strings.TrimSpace(arg)
		if out == "" {
			out = "group-export.md"
		}
		if !filepath.IsAbs(out) {
			if ws := a.currentWorkspace(); ws != nil && ws.Root != "" {
				out = filepath.Join(ws.Root, out)
			}
		}
		save := func() {
			if err := os.WriteFile(out, []byte(md), 0600); err != nil {
				a.Toast(err.Error())
				return
			}
			a.Toast("Exported to " + out)
		}
		if _, err := os.Lstat(out); err == nil {
			a.openConfirmModal("Replace existing export?", out, "Replace", save)
		} else {
			save()
		}
	case "/clear":
		id := v.groupID
		a.openConfirmModal("Clear this group?", "Cancel dispatches and delete all messages.", "Clear history", func() {
			if _, err := a.mgr.StopGroupDispatches(id, ""); err != nil {
				a.Toast(err.Error())
				return
			}
			if err := eng.Store().ClearMessages(id); err != nil {
				a.Toast(err.Error())
				return
			}
			a.Toast("Cleared group history")
		})
	case "/help":
		a.Toast("/round · /retry · /summarize · /decision · /task · /tasks · /add · /switch · /stop · /policy · /export · /clear")
	default:
		a.Toast("Unknown group command: " + cmd)
	}
}

func (a *App) groupContinue(groupID, roundRef string, hops int) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return
	}
	res, err := eng.ContinueRound(groupID, roundRef, hops)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Resumed (%d dispatch(es))", len(res.Dispatches)))
}

func (a *App) groupStop(groupID, roundRef, alias string) {
	cancelled, err := a.mgr.StopRoundDispatches(groupID, roundRef, alias)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Stopped %d dispatch(es)", len(cancelled)))
}

func (a *App) jumpToGroupMember(m group.Member) {
	if m.PaneUID == "" {
		a.Toast("@" + m.Alias + " has no bound pane")
		return
	}
	a.focusPaneByUID(m.PaneUID)
}

func (a *App) focusPaneByUID(uid string) bool {
	if a.mgr == nil || strings.TrimSpace(uid) == "" {
		return false
	}
	from := a.currentView()
	id := a.mgr.WorkerPaneID(uid)
	if id == 0 {
		a.Toast("Member pane is offline or closed")
		return false
	}
	if a.focusPaneByID(id, false) {
		a.rememberNotificationJump(from, id)
		return true
	}
	return false
}
