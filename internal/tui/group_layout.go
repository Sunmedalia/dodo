package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

const (
	groupRailDefaultWidth  = 30
	groupRailMinWidth      = 22
	groupRailMaxWidth      = 56
	groupRailMinChatWidth  = 34
	groupRailAutoMinWidth  = 108
	groupRailHideThreshold = 10
)

func groupRailMaxForPane(paneW int) int {
	lim := min(groupRailMaxWidth, paneW-groupRailMinChatWidth, (paneW*45)/100)
	if lim < groupRailMinWidth {
		return 0
	}
	return lim
}

func groupRailCanOpen(paneW int) bool {
	return groupRailMaxForPane(paneW) >= groupRailMinWidth
}

func resolvedGroupRailWidth(paneW int, v *groupPaneView) int {
	if !groupRailCanOpen(paneW) {
		return 0
	}
	wantOpen := paneW >= groupRailAutoMinWidth
	if v != nil && v.railManual {
		wantOpen = v.railOpen
	} else if v != nil && !v.railOpen {
		wantOpen = false
	}
	if !wantOpen {
		return 0
	}
	want := groupRailDefaultWidth
	if v != nil && v.railWidth > 0 {
		want = v.railWidth
	}
	return max(groupRailMinWidth, min(groupRailMaxForPane(paneW), want))
}

func toggleGroupRail(v *groupPaneView) {
	if v == nil {
		return
	}
	if v.railRect.W > 0 {
		v.railOpen = false
		v.railFilterFocus = false
	} else {
		v.railOpen = true
		if v.railWidth > 0 && v.railWidth < groupRailMinWidth {
			v.railWidth = groupRailDefaultWidth
		}
	}
	v.railManual = true
}

type groupRailDividerHit struct {
	paneID int
	rect   core.Rect
	bounds core.Rect
}

type groupLayout struct {
	scope, topic, members core.Rect
	log, activity, pause  core.Rect
	input, footer         core.Rect
	lines                 []string
	cursorRow, cursorCol  int
}

// Measure the composer at chat width, reserving a row each for the log,
// scope, draft preview and (when paused) the Loop Guard controls.
func layoutGroup(inner core.Rect, v *groupPaneView, g group.Group, busy bool) groupLayout {
	var l groupLayout
	chat := inner
	if railW := resolvedGroupRailWidth(inner.W, v); railW > 0 {
		chat.W -= railW
		l.members = core.Rect{X: chat.X + chat.W, Y: chat.Y, W: railW, H: chat.H}
	}
	row := func(y int) core.Rect { return core.Rect{X: chat.X, Y: y, W: chat.W, H: 1} }
	l.scope = row(chat.Y)
	top, bottom := chat.Y+1, chat.Y+chat.H-1
	l.footer = row(bottom)
	// Place status controls above the input so that the preview stays
	// adjacent to the draft and autocomplete cannot cover the controls.
	reserved := 0
	if g.LoopGuard.Paused {
		reserved++
	}
	if l.members.W == 0 && !(v != nil && v.railManual && !v.railOpen && groupRailCanOpen(inner.W)) && bottom-top-reserved >= 3 {
		l.members = row(top)
		top++
	}
	showActivity := l.members.H <= 1 && busy && bottom-top-reserved >= 3
	if showActivity {
		reserved++
	}
	const groupMaxInputRows = 15
	l.lines, l.cursorRow, l.cursorCol = wrapComposerLines(v.input, v.cursor, max(1, chat.W-4))
	available := bottom - top - reserved - 1
	h := max(1, min(len(l.lines), available))
	if available >= 3 {
		h = 2 + min(groupMaxInputRows, max(1, len(l.lines)), max(1, available-2))
	}
	l.input = core.Rect{X: chat.X, Y: bottom - h, W: chat.W, H: h}
	bottom = l.input.Y
	if g.LoopGuard.Paused {
		bottom--
		l.pause = row(bottom)
	}
	if showActivity {
		bottom--
		l.activity = row(bottom)
	}
	if g.Topic != "" && !(g.Name == group.DefaultGroupName && g.Topic == "Default agent group channel") && bottom-top >= 5 {
		l.topic = row(top)
		top++
	}
	l.log = core.Rect{X: chat.X, Y: top, W: chat.W, H: bottom - top}
	return l
}

type groupTimelineFilter uint8

const (
	groupFilterAll groupTimelineFilter = iota
	groupFilterKey
	groupFilterTasks
)

func (f groupTimelineFilter) label() string {
	switch f {
	case groupFilterKey:
		return "Key"
	case groupFilterTasks:
		return "Tasks"
	default:
		return "All"
	}
}

func (f groupTimelineFilter) next() groupTimelineFilter {
	switch f {
	case groupFilterAll:
		return groupFilterKey
	case groupFilterKey:
		return groupFilterTasks
	default:
		return groupFilterAll
	}
}

func (ctrl *groupController) drawGroupScope(r core.Rect, v *groupPaneView, g group.Group, rows []groupMemberRow, membersRect core.Rect, paneW int) {
	a := ctrl.a
	a.fill(r, a.styles.Surface)
	base := a.styles.Surface
	muted := base.Foreground(a.palette.Muted)
	x, end := r.X+1, r.X+r.W-1

	if membersRect.H <= 1 && groupRailCanOpen(paneW) {
		toggleLabel := " ◨ "
		if a.ascii {
			toggleLabel = " [|] "
		}
		if membersRect.H == 0 {
			full := fmt.Sprintf(" ◨ Members %d ", len(rows))
			short := fmt.Sprintf(" ◨ %d ", len(rows))
			if a.ascii {
				full = fmt.Sprintf(" [|] Members %d ", len(rows))
				short = fmt.Sprintf(" [|] %d ", len(rows))
			}
			if end-x >= displayWidth(full)+12 {
				toggleLabel = full
			} else if end-x >= displayWidth(short)+6 {
				toggleLabel = short
			}
		}
		tw := displayWidth(toggleLabel)
		if end-x >= tw {
			hasPerm := false
			hasActive := false
			for _, m := range rows {
				if m.Status == group.DispatchPermission {
					hasPerm = true
				} else if m.needsAttention() {
					hasActive = true
				}
			}
			toggleSt := base.Foreground(a.palette.Muted)
			if membersRect.H == 0 {
				toggleSt = base.Foreground(a.palette.Accent)
			}
			if hasPerm {
				toggleSt = base.Foreground(a.palette.Warning).Bold(true)
			} else if hasActive {
				toggleSt = base.Foreground(a.palette.Info).Bold(true)
			}
			tx := end - tw
			a.put(tx, r.Y, tw, toggleLabel, toggleSt)
			tRect := core.Rect{X: tx, Y: r.Y, W: tw, H: 1}
			a.registerClick(tRect, func() { toggleGroupRail(v) })
			a.registerRightClick(tRect, func() { ctrl.openGroupMembers(g.ID) })
			end = tx - 1
		}
		if membersRect.H == 0 {
			if offline := countOfflineGroupMembers(rows); offline > 0 || a.groupWaking[g.ID] {
				wLabel := fmt.Sprintf(" ⚡ Wake %d ", offline)
				if a.ascii {
					wLabel = fmt.Sprintf(" * Wake %d ", offline)
				}
				if a.groupWaking[g.ID] {
					wLabel = fmt.Sprintf(" %s Waking… ", spinnerGlyph(a.animFrame, a.ascii))
					if a.ascii {
						wLabel = fmt.Sprintf(" %s Waking... ", spinnerGlyph(a.animFrame, a.ascii))
					}
				}
				ww := displayWidth(wLabel)
				if end-x >= ww+10 {
					wx := end - ww
					a.put(wx, r.Y, ww, wLabel, base.Foreground(a.palette.Accent).Bold(true))
					a.registerClick(core.Rect{X: wx, Y: r.Y, W: ww, H: 1}, func() { ctrl.wakeGroupMembers(g.ID, nil) })
					end = wx - 1
				}
			}
			if visible := countVisibleGroupMembers(rows); visible > 0 {
				hLabel := fmt.Sprintf(" Hide %d ", visible)
				hw := displayWidth(hLabel)
				if end-x >= hw+10 {
					hx := end - hw
					a.put(hx, r.Y, hw, hLabel, base.Foreground(a.palette.Info).Bold(true))
					a.registerClick(core.Rect{X: hx, Y: r.Y, W: hw, H: 1}, func() { ctrl.hideGroupMembers(g.ID, nil) })
					end = hx - 1
				}
			}
		}
	}

	if v != nil && v.decisionCount > 0 {
		dLabel := fmt.Sprintf("Decisions %d", v.decisionCount)
		if end-x < len(dLabel)+14 {
			dLabel = fmt.Sprintf("Dec %d", v.decisionCount)
		}
		if end-x >= len(dLabel)+10 {
			dx := end - len(dLabel)
			a.put(dx, r.Y, len(dLabel), dLabel, base.Foreground(a.palette.Success).Bold(true))
			a.registerClick(core.Rect{X: dx, Y: r.Y, W: len(dLabel), H: 1}, func() {
				a.modalCtrl.openGroupDecisionsModal(v)
			})
			end = dx - 2
		}
	}

	// Reserve mode only tentatively; draw it after left items so key round
	// progress and filter chips always take priority on medium widths.
	mode := g.Policy.DispatchMode

	label := "All messages"
	round := v.round
	avail := end - x
	if round != nil {
		if v.roundRef != "" {
			closeMark := "×"
			if a.ascii {
				closeMark = "x"
			}
			label = fmt.Sprintf("Round #%d %s", round.Root, closeMark)
			if avail < displayWidth(label)+6 {
				label = fmt.Sprintf("Round #%d", round.Root)
			}
		} else if avail >= 92 {
			label += fmt.Sprintf("  %s  Latest #%d", a.caretRight(), round.Root)
		} else if avail >= 52 {
			label = fmt.Sprintf("All  %s  Latest #%d", a.caretRight(), round.Root)
		} else {
			label = fmt.Sprintf("All  %s  #%d", a.caretRight(), round.Root)
		}
	} else if avail < 44 {
		label = "All"
	}

	if r.W < 64 && r.W >= 24 && end > x {
		name := a.fit("#"+g.Name, min(16, r.W/3))
		x += a.put(x, r.Y, end-x, name+"  ", base.Foreground(a.palette.FG).Bold(true))
	}
	if end > x {
		scopeW := a.put(x, r.Y, end-x, a.fit(label, end-x), base.Foreground(a.palette.Accent).Bold(true))
		if scopeW > 0 {
			scopeRect := core.Rect{X: x, Y: r.Y, W: scopeW, H: 1}
			if round != nil && len(round.Messages) > 0 {
				ref := round.Messages[0].Code
				a.registerClick(scopeRect, func() {
					if v.roundRef == "" {
						v.roundRef = ref
					} else {
						v.roundRef = ""
					}
					v.scrollLines = 0
				})
				a.registerRightClick(scopeRect, func() {
					a.modalCtrl.openGroupRoundPickerModal(v)
				})
			} else {
				a.registerClick(scopeRect, func() {
					a.modalCtrl.openGroupRoundPickerModal(v)
				})
			}
		}
		x += scopeW
	}

	// Inline clickable filter chips (All | Key | Tasks).
	if v != nil && end-x >= 17 {
		sep := " │ "
		if a.ascii {
			sep = " | "
		}
		if end-x < 24 {
			sep = " "
		}
		keyLabel := "Key"
		if v.keyCount > 0 && end-x >= 44 {
			keyLabel = fmt.Sprintf("Key %d", v.keyCount)
		}
		tasksLabel := "Tasks"
		if v.taskCount > 0 && end-x >= 50 {
			tasksLabel = fmt.Sprintf("Tasks %d", v.taskCount)
		}
		chips := []struct {
			filter groupTimelineFilter
			text   string
		}{
			{groupFilterAll, "All"},
			{groupFilterKey, keyLabel},
			{groupFilterTasks, tasksLabel},
		}
		needW := displayWidth(sep)
		for i, c := range chips {
			if i > 0 {
				needW += 1
			}
			needW += displayWidth(c.text)
		}
		if end-x < needW {
			sep = " "
			needW = 1
			for i, c := range chips {
				if i > 0 {
					needW += 1
				}
				needW += displayWidth(c.text)
			}
		}
		if end-x >= needW {
			x += a.put(x, r.Y, end-x, sep, base.Foreground(a.palette.Border))
			for i, c := range chips {
				if i > 0 {
					x++
				}
				cw := displayWidth(c.text)
				if x+cw > end {
					break
				}
				st := muted
				if v.timelineFilter == c.filter {
					st = a.styles.ActiveTab
				}
				a.put(x, r.Y, cw, c.text, st)
				f := c.filter
				a.registerClick(core.Rect{X: x, Y: r.Y, W: cw, H: 1}, func() {
					v.timelineFilter = f
					v.scrollLines = 0
				})
				x += cw
			}
		}
	}

	if round != nil && end > x {
		total := len(round.Dispatches)
		if total > 0 {
			count := fmt.Sprintf("%d/%d", round.Replied, total)
			if r.W >= 58 {
				count += " replied"
			}
			part := "  " + count
			if end-x >= len(part) {
				x += a.put(x, r.Y, end-x, part, base.Foreground(a.palette.FG))
			}
		}
		if round.Failed > 0 {
			failed := fmt.Sprintf("  !%d", round.Failed)
			if r.W >= 70 {
				failed = fmt.Sprintf("  %d unsuccessful", round.Failed)
			}
			if end-x >= len(failed) {
				x += a.put(x, r.Y, end-x, failed, base.Foreground(a.palette.Danger).Bold(true))
			}
		}
		if elapsed := roundElapsedDuration(round, time.Now()); elapsed > 0 || round.Active > 0 {
			dur := "  " + elapsed.String()
			if end-x >= len(dur) {
				x += a.put(x, r.Y, end-x, dur, muted)
			}
		}
		budget := fmt.Sprintf("  Budget %d/%d", total, round.Budget)
		if total > 0 && end-x >= len(budget) {
			x += a.put(x, r.Y, end-x, budget, muted)
		}
	}

	if mode != "" && end-x >= len(mode)+2 {
		mx := end - len(mode)
		a.put(mx, r.Y, len(mode), mode, muted)
		a.registerClick(core.Rect{X: mx, Y: r.Y, W: len(mode), H: 1}, func() {
			a.modalCtrl.openGroupPolicyModal(g.ID)
		})
	}
}

func roundElapsedDuration(r *group.Round, now time.Time) time.Duration {
	if r == nil || len(r.Messages) == 0 {
		return 0
	}
	start := r.Messages[0].CreatedAt
	if start.IsZero() {
		return 0
	}
	end := start
	if r.Active > 0 {
		end = now
	} else {
		for _, m := range r.Messages {
			if m.CreatedAt.After(end) {
				end = m.CreatedAt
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

func (c *groupController) drawGroupPause(r core.Rect, g group.Group, v *groupPaneView) {
	a := c.a
	a.fill(r, a.styles.WarningPill)
	var rounds []string
	seen := make(map[int64]bool)
	for _, pending := range g.LoopGuard.Pending {
		if !seen[pending.RoundSeq] {
			seen[pending.RoundSeq] = true
			rounds = append(rounds, strconv.FormatInt(pending.RoundSeq, 10))
		}
	}
	w := r.W - 2
	if len(rounds) > 1 {
		a.put(r.X+1, r.Y, w, a.fit("Paused"+a.dotSep()+"Select round "+strings.Join(rounds, ", "), w), a.styles.WarningPill)
		a.registerClick(r, func() {
			items := make([]ModalItem, 0, len(rounds))
			for _, ref := range rounds {
				items = append(items, ModalItem{Label: "Round #" + ref, Detail: "Focus to review and resume", Action: func() {
					v.roundRef = ref
					v.scrollLines = 0
				}})
			}
			a.modalCtrl.openModal(&Modal{mouseSelect: true, Title: "Paused rounds", Items: items, Hint: "Enter focus   Esc cancel"})
		})
		return
	}
	// Bind the action to the displayed round. An empty reference would
	// resume whichever round is paused when the click reaches the engine.
	if len(rounds) == 0 {
		a.put(r.X+1, r.Y, w, a.fit("Paused"+a.dotSep()+g.LoopGuard.PauseReason, w), a.styles.WarningPill)
		return
	}
	ref := g.LoopGuard.Pending[0].TriggerMsgCode
	if ref == "" {
		ref = rounds[0]
	}
	label := "Paused #" + rounds[0]
	btn := fmt.Sprintf("Continue +%d", group.DefaultMaxHops)
	if w < len(btn)+len(label)+1 {
		btn = "Resume"
	}
	bx := r.X + r.W - 1 - len(btn)
	if g.LoopGuard.PauseReason != "" {
		label += a.dotSep() + g.LoopGuard.PauseReason
	}
	a.put(r.X+1, r.Y, w-len(btn)-1, a.fit(label, w-len(btn)-1), a.styles.WarningPill)
	a.put(bx, r.Y, len(btn), btn, a.styles.Selection.Bold(true))
	a.registerClick(core.Rect{X: bx, Y: r.Y, W: len(btn), H: 1}, func() { c.groupContinue(g.ID, ref, group.DefaultMaxHops) })
}
