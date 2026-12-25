package tui

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/core"
	"dodo/internal/inbox"
	"github.com/gdamore/tcell/v3"
)

func (c *inboxController) drawInboxListView(paneID int, v *inboxPaneView, all []inbox.Message, unread int, inner core.Rect, focused bool) {
	a := c.a
	v.detailRect = core.Rect{}
	g := a.glyphs()
	y := inner.Y

	// Row 0: Filter tabs (left) + Quick action pills (right).
	toolbarR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
	a.fill(toolbarR, a.styles.Surface)

	rx := inner.X + inner.W - 1
	drawRightAction := func(label string, st tcell.Style, fn func()) {
		w := displayWidth(label)
		if w <= 0 || rx-w < inner.X+14 {
			return
		}
		rx -= w
		a.drawPill(rx, y, label, st)
		a.registerClick(core.Rect{X: rx, Y: y, W: w, H: 1}, func() {
			a.focusPane(paneID)
			a.SyncFocusWithActivePane()
			fn()
		})
		rx--
	}
	if len(all) > 0 {
		clearLbl := " × Clear "
		if a.ascii {
			clearLbl = " x Clear "
		}
		drawRightAction(clearLbl, a.styles.Raised.Foreground(a.palette.Muted), c.confirmClearInbox)
	}
	if unread > 0 {
		ackLbl := " ✓ Ack All "
		if a.ascii {
			ackLbl = " ok Ack All "
		}
		drawRightAction(ackLbl, a.styles.Raised.Foreground(a.palette.Success), func() {
			n := a.inboxPort().Ack("human", 0, nil)
			a.Toast(fmt.Sprintf("Marked %d inbox message(s) read", n))
		})
	}
	drawRightAction(" + Send ", a.styles.AccentPill, func() {
		c.startInboxCompose(v, "")
	})

	fx := inner.X + 1
	for _, fk := range inboxFilterKinds {
		lbl := " " + fk.label + " "
		if fk.key == "unread" && unread > 0 {
			lbl = fmt.Sprintf(" Unread (%d) ", unread)
		}
		w := displayWidth(lbl)
		if fx+w > rx {
			break
		}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if v.filterKind == fk.key {
			st = a.styles.Selection.Bold(true)
		}
		a.drawPill(fx, y, lbl, st)
		key := fk.key
		a.registerClick(core.Rect{X: fx, Y: y, W: w, H: 1}, func() {
			a.focusPane(paneID)
			a.SyncFocusWithActivePane()
			v.filterKind = key
			v.selected = 0
			v.selectedID = 0
			v.scroll = 0
		})
		fx += w + 1
	}
	y++

	filtered := filterInboxMessages(all, v.filterKind, v.search)

	// Optional search bar.
	if (v.searching || v.search != "") && y < inner.Y+inner.H-2 {
		searchR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		a.fill(searchR, a.styles.Raised)
		prefix := " / "
		a.put(inner.X, y, 3, prefix, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		countLbl := fmt.Sprintf(" %d match ", len(filtered))
		if len(filtered) != 1 {
			countLbl = fmt.Sprintf(" %d matches ", len(filtered))
		}
		cw := displayWidth(countLbl)
		if inner.W > cw+10 {
			a.put(inner.X+inner.W-cw, y, cw, countLbl, a.styles.Raised.Foreground(a.palette.Muted))
		} else {
			cw = 0
		}
		qW := max(1, inner.W-3-cw)
		v.searchInput.SyncFrom(v.search)
		cx := v.searchInput.Render(
			a,
			inner.X+3, y, qW,
			a.styles.Raised.Foreground(a.palette.FG),
			a.styles.Raised.Foreground(a.palette.Muted),
			"Search sender, title, body, event, workspace"+a.ellipsis(),
			false,
		)
		if focused && v.searching && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, y)
		}
		y++
	}

	// Hairline divider below toolbar.
	if y < inner.Y+inner.H-2 {
		a.put(inner.X, y, inner.W, strings.Repeat(g.h, inner.W), a.styles.Border)
		y++
	}

	// Reserve bottom hint line + optional inline compose box.
	bottomY := inner.Y + inner.H - 1
	composeH := 0
	if v.composing && bottomY-y >= 5 {
		composeH = 3
	}
	listBottom := bottomY - composeH
	listH := max(0, listBottom-y)
	v.listRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: listH}

	if len(filtered) == 0 {
		if listH >= 2 {
			msg := "Inbox is empty"
			sub := "Hook alerts (PermissionRequest, Stop, Error) & cross-harness messages appear here."
			if len(all) > 0 {
				msg = "No messages match the current filter"
				sub = "Press f to cycle filters or Esc to clear search."
			}
			a.put(inner.X+2, y+1, max(0, inner.W-4), fitLabel(msg, max(0, inner.W-4)), a.styles.Base.Foreground(a.palette.FG).Bold(true))
			if listH >= 3 {
				a.put(inner.X+2, y+2, max(0, inner.W-4), fitLabel(sub, max(0, inner.W-4)), a.styles.Muted)
			}
			if listH >= 5 {
				btnY := y + 4
				if len(all) > 0 {
					lbl := " Show All Messages "
					bw := a.drawPill(inner.X+2, btnY, lbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
					a.registerClick(core.Rect{X: inner.X + 2, Y: btnY, W: bw, H: 1}, func() {
						v.filterKind = ""
						v.search = ""
						v.searching = false
						v.selected = 0
						v.selectedID = 0
						v.scroll = 0
					})
				} else {
					lbl := " + Send a Message "
					bw := a.drawPill(inner.X+2, btnY, lbl, a.styles.AccentPill)
					a.registerClick(core.Rect{X: inner.X + 2, Y: btnY, W: bw, H: 1}, func() {
						c.startInboxCompose(v, "")
					})
				}
			}
		}
	} else {
		rowH := 2
		if listH < 4 {
			rowH = 1
		}
		visibleRows := max(1, listH/rowH)
		v.syncSelection(filtered)
		if v.selected < v.scroll {
			v.scroll = v.selected
		}
		if v.selected >= v.scroll+visibleRows {
			v.scroll = v.selected - visibleRows + 1
		}
		maxScroll := max(0, len(filtered)-visibleRows)
		if v.scroll > maxScroll {
			v.scroll = maxScroll
		}
		if v.scroll < 0 {
			v.scroll = 0
		}

		needSB := len(filtered) > visibleRows
		contentW := inner.W
		if needSB {
			contentW = max(8, inner.W-1)
		}

		curY := y
		for idx := v.scroll; idx < len(filtered) && curY+rowH <= listBottom; idx++ {
			m := filtered[idx]
			isSel := idx == v.selected
			isUnread := !m.IsReadBy("human")
			rowRect := core.Rect{X: inner.X, Y: curY, W: contentW, H: rowH}

			baseSt := a.styles.Base
			if isSel && focused {
				baseSt = a.styles.Selection
			} else if isSel {
				baseSt = a.styles.Raised
			}
			a.fill(rowRect, baseSt)

			if isSel {
				bar := "┃"
				if a.ascii {
					bar = ">"
				}
				a.put(inner.X, curY, 1, bar, baseSt.Foreground(a.palette.Accent).Bold(true))
				if rowH > 1 {
					a.put(inner.X, curY+1, 1, bar, baseSt.Foreground(a.palette.Accent))
				}
			}

			// Right side of line 1: timestamp + kind/new badge.
			kindColor := c.inboxKindColor(m.Kind)
			tsStr := formatInboxTime(m.Timestamp)
			kindTag := m.Kind
			if kindTag == "" {
				kindTag = "msg"
			}
			rightText := kindTag
			if isUnread {
				rightText = "NEW" + a.dotSep() + kindTag
			}
			if tsStr != "" {
				rightText += "  " + tsStr
			}
			rightW := displayWidth(rightText) + 1
			if rightW < contentW/2 {
				rightSt := baseSt.Foreground(a.palette.Muted)
				if isUnread {
					rightSt = baseSt.Foreground(kindColor).Bold(true)
				}
				a.put(inner.X+contentW-rightW, curY, rightW, rightText, rightSt)
			} else {
				rightW = 0
			}

			// Left side of line 1: unread dot + kind icon + [route] + summary.
			cx := inner.X + 2
			line1End := inner.X + contentW - rightW - 1
			if isUnread {
				dot := "● "
				if a.ascii {
					dot = "* "
				}
				cx += a.put(cx, curY, max(0, line1End-cx), dot, baseSt.Foreground(kindColor).Bold(true))
			} else {
				cx += 2
			}
			iconStr := a.modalCtrl.inboxKindIcon(m.Kind) + " "
			cx += a.put(cx, curY, max(0, line1End-cx), iconStr, baseSt.Foreground(kindColor).Bold(true))

			idDisplay := m.DisplayID()
			idShortened := false
			if contentW < 56 && len(idDisplay) > 10 {
				idDisplay = idDisplay[:10]
				idShortened = true
			}
			idTag := idDisplay + " "
			cx += a.put(cx, curY, max(0, line1End-cx), idTag, baseSt.Foreground(a.palette.Muted).Bold(isUnread))

			routeStr := "[" + c.inboxRouteDisplay(m) + "] "
			cx += a.put(cx, curY, max(0, line1End-cx), routeStr, baseSt.Foreground(a.palette.Accent).Bold(true))

			sumSt := baseSt.Foreground(a.palette.FG)
			if isUnread || isSel {
				sumSt = sumSt.Bold(true)
			}
			if rem := line1End - cx; rem > 0 {
				a.put(cx, curY, rem, a.fit(m.Summary(), rem), sumSt)
			}

			// Line 2: preview snippet + metadata (reply-to / workspace / pane ref / event).
			if rowH > 1 {
				var meta []string
				if idShortened {
					meta = append(meta, m.DisplayID())
				}
				if rd := m.ReplyDisplayID(); rd != "" {
					replyArrow := "↪ "
					if a.ascii {
						replyArrow = "-> "
					}
					meta = append(meta, replyArrow+rd)
				}
				if sd := m.SupersedesDisplayID(); sd != "" {
					meta = append(meta, "replaces "+sd)
				}
				if m.Event != "" {
					meta = append(meta, m.Event)
				}
				if m.Workspace != "" {
					meta = append(meta, m.Workspace)
				}
				if pLbl := c.inboxPaneLabel(m); pLbl != "" {
					meta = append(meta, "["+pLbl+"]")
				}
				if m.FilePath != "" {
					meta = append(meta, m.FilePath)
				}
				bodyPreview := strings.TrimSpace(m.Body)
				if bodyPreview != "" && bodyPreview != strings.TrimSpace(m.Title) {
					bodyPreview = strings.Join(strings.Fields(bodyPreview), " ")
					meta = append(meta, bodyPreview)
				}
				subText := strings.Join(meta, a.dotSep())
				subSt := baseSt.Foreground(a.palette.Muted)
				a.put(inner.X+4, curY+1, max(0, contentW-5), a.fit(subText, max(0, contentW-5)), subSt)
			}

			rowIdx := idx
			msgCopy := m
			a.registerClick(rowRect, func() {
				a.focusPane(paneID)
				a.SyncFocusWithActivePane()
				v.selected = rowIdx
				v.selectedID = msgCopy.ID
				c.openInboxDetail(v, msgCopy)
			})
			curY += rowH
		}

		if needSB {
			filteredSnap := filtered
			visSnap := visibleRows
			a.drawInteractiveScrollbar(inner.X+inner.W-1, y, listH, len(filtered), v.scroll, visibleRows, func(topOffset int) {
				v.scroll = max(0, min(maxScroll, topOffset))
				if len(filteredSnap) > 0 {
					if v.selected < v.scroll {
						v.setSelectedIndex(filteredSnap, v.scroll)
					} else if v.selected >= v.scroll+visSnap {
						v.setSelectedIndex(filteredSnap, v.scroll+visSnap-1)
					}
				}
			})
		}
	}

	if composeH > 0 {
		c.drawInboxComposeBar(v, core.Rect{X: inner.X, Y: listBottom, W: inner.W, H: composeH}, focused)
	}

	hint := "Enter open · n send · r reply · m read/unread · d del · o pane · a ack all · / search · Esc close"
	if v.composing {
		hint = "Enter send · Esc cancel · prefix @agent for direct delivery"
	} else if v.searching {
		hint = "Type to filter · Enter keep · Esc clear"
	}
	a.put(inner.X+1, bottomY, max(0, inner.W-2), a.fit(a.cleanASCII(hint), max(0, inner.W-2)), a.styles.Muted)
}

func (c *inboxController) drawInboxDetailView(paneID int, v *inboxPaneView, all []inbox.Message, msg inbox.Message, inner core.Rect, focused bool) {
	a := c.a
	v.listRect = core.Rect{}
	g := a.glyphs()
	y := inner.Y

	// Row 0: Navigation bar with clickable Back + kind/read pill + Prev/Next buttons.
	navR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
	a.fill(navR, a.styles.Surface)

	backLbl := " ← Back "
	if a.ascii {
		backLbl = " <- Back "
	}
	bw := a.drawPill(inner.X+1, y, backLbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
	a.registerClick(core.Rect{X: inner.X + 1, Y: y, W: bw, H: 1}, func() {
		a.focusPane(paneID)
		a.SyncFocusWithActivePane()
		v.detailID = 0
		v.detailScroll = 0
	})

	// Locate current index in newest-first list for Prev/Next stepping.
	curIdx := -1
	for i, m := range all {
		if m.ID == msg.ID {
			curIdx = i
			break
		}
	}

	rx := inner.X + inner.W - 1
	if len(all) > 1 && curIdx >= 0 {
		nextLbl := " Next › "
		prevLbl := " ‹ Prev "
		if a.ascii {
			nextLbl = " Next > "
			prevLbl = " < Prev "
		}
		nw := displayWidth(nextLbl)
		pw := displayWidth(prevLbl)
		if rx-nw-pw-3 > inner.X+bw+16 {
			rx -= nw
			nst := a.styles.Raised.Foreground(a.palette.FG)
			if curIdx+1 >= len(all) {
				nst = a.styles.Surface.Foreground(a.palette.Disabled)
			}
			a.drawPill(rx, y, nextLbl, nst)
			if curIdx+1 < len(all) {
				nextMsg := all[curIdx+1]
				a.registerClick(core.Rect{X: rx, Y: y, W: nw, H: 1}, func() {
					c.openInboxDetail(v, nextMsg)
				})
			}
			rx -= pw + 1
			pst := a.styles.Raised.Foreground(a.palette.FG)
			if curIdx <= 0 {
				pst = a.styles.Surface.Foreground(a.palette.Disabled)
			}
			a.drawPill(rx, y, prevLbl, pst)
			if curIdx > 0 {
				prevMsg := all[curIdx-1]
				a.registerClick(core.Rect{X: rx, Y: y, W: pw, H: 1}, func() {
					c.openInboxDetail(v, prevMsg)
				})
			}
			rx--
		}
	}

	// Kind pill + position indicator in nav bar.
	kindColor := c.inboxKindColor(msg.Kind)
	kindTag := msg.Kind
	if kindTag == "" {
		kindTag = "message"
	}
	kindPill := fmt.Sprintf(" %s %s ", a.modalCtrl.inboxKindIcon(msg.Kind), kindTag)
	kx := inner.X + 1 + bw + 2
	if kx+displayWidth(kindPill) < rx {
		kx += a.drawPill(kx, y, kindPill, a.styles.Surface.Foreground(kindColor).Bold(true)) + 1
	}
	if ip := a.inboxPort(); ip != nil {
		if del, ok := ip.DeliveryStatus(msg.DisplayID()); ok && del.State != "" {
			delColor := a.palette.Muted
			switch del.State {
			case core.DeliveryScheduleFailed:
				delColor = a.palette.Danger
			case core.DeliveryScheduled:
				delColor = a.palette.Info
			case core.DeliveryCompleted:
				delColor = a.palette.Success
			}
			delPill := fmt.Sprintf(" %s ", del.State)
			if kx+displayWidth(delPill) < rx {
				kx += a.drawPill(kx, y, delPill, a.styles.Surface.Foreground(delColor).Bold(del.State == core.DeliveryScheduleFailed)) + 1
			}
		}
	}
	if curIdx >= 0 {
		posLbl := fmt.Sprintf("%s (%d/%d)", msg.DisplayID(), curIdx+1, len(all))
		if rem := rx - kx; rem > 2 {
			a.put(kx, y, rem, fitLabel(posLbl, rem), a.styles.Surface.Foreground(a.palette.Muted))
		}
	}
	y++

	// Metadata card (compact 2-3 lines on Surface background).
	toText := "All harnesses (broadcast)"
	if !msg.IsBroadcast() {
		toText = "@" + c.inboxParticipantLabel(msg.To)
	}
	timeText := ""
	if !msg.Timestamp.IsZero() {
		timeText = msg.Timestamp.Local().Format("2006-01-02 15:04:05")
	}
	var metaLines []string
	lineA := fmt.Sprintf("ID: %s   From: %s   To: %s", msg.DisplayID(), c.inboxParticipantLabel(msg.From), toText)
	if rd := msg.ReplyDisplayID(); rd != "" {
		lineA += "   ReplyTo: " + rd
	}
	if timeText != "" {
		lineA += "   Time: " + timeText
	}
	metaLines = append(metaLines, lineA)

	var details []string
	if msg.Event != "" {
		details = append(details, "Event: "+msg.Event)
	}
	if msg.Workspace != "" {
		details = append(details, "Workspace: "+msg.Workspace)
	}
	if pLbl := c.inboxPaneLabel(msg); pLbl != "" {
		details = append(details, "Pane: "+pLbl)
	}
	if msg.FilePath != "" {
		details = append(details, "File: "+msg.FilePath)
	}
	if len(msg.ReadBy) > 0 {
		readers := make([]string, 0, len(msg.ReadBy))
		for reader := range msg.ReadBy {
			readers = append(readers, c.inboxParticipantLabel(reader))
		}
		sort.Strings(readers)
		details = append(details, "Read by: "+strings.Join(readers, ", "))
	}
	if len(details) > 0 {
		metaLines = append(metaLines, strings.Join(details, a.dotSep()))
	}

	if y+len(metaLines)+2 < inner.Y+inner.H {
		metaR := core.Rect{X: inner.X, Y: y, W: inner.W, H: len(metaLines)}
		a.fill(metaR, a.styles.Raised)
		for i, ml := range metaLines {
			a.put(inner.X+2, y+i, max(0, inner.W-4), a.fit(a.cleanASCII(ml), max(0, inner.W-4)), a.styles.Raised.Foreground(a.palette.Muted))
		}
		y += len(metaLines)
		a.put(inner.X, y, inner.W, strings.Repeat(g.h, inner.W), a.styles.Border)
		y++
	}

	// Reserve bottom hint line + action bar + optional compose box.
	bottomY := inner.Y + inner.H - 1
	actionBarH := 0
	if bottomY-y >= 4 {
		actionBarH = 2 // hairline + pill bar
	}
	composeH := 0
	if v.composing && bottomY-actionBarH-y >= 5 {
		composeH = 3
	}
	bodyBottom := bottomY - actionBarH - composeH
	bodyH := max(0, bodyBottom-y)
	v.detailRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: bodyH}

	// Build styled detail lines (Title + full wrapped Body, never truncated).
	type detailLine struct {
		text  string
		style tcell.Style
	}
	bodyW := max(8, inner.W-5)
	var lines []detailLine
	titleStr := strings.TrimSpace(msg.Title)
	bodyStr := strings.TrimSpace(msg.Body)
	if titleStr == "" {
		titleStr = msg.Summary()
	}
	for _, wl := range wrapWordText(titleStr, bodyW) {
		lines = append(lines, detailLine{text: wl, style: a.styles.Base.Foreground(a.palette.FG).Bold(true)})
	}
	if bodyStr != "" && bodyStr != titleStr {
		lines = append(lines, detailLine{text: "", style: a.styles.Base})
		for _, wl := range wrapWordText(bodyStr, bodyW) {
			lines = append(lines, detailLine{text: wl, style: a.styles.Base.Foreground(a.palette.FG)})
		}
	} else if bodyStr == "" {
		lines = append(lines, detailLine{text: "", style: a.styles.Base})
		lines = append(lines, detailLine{text: "(No additional message body)", style: a.styles.Muted})
	}

	maxScroll := max(0, len(lines)-bodyH)
	if v.detailScroll > maxScroll {
		v.detailScroll = maxScroll
	}
	if v.detailScroll < 0 {
		v.detailScroll = 0
	}

	for row := 0; row < bodyH; row++ {
		idx := v.detailScroll + row
		if idx >= len(lines) {
			break
		}
		a.put(inner.X+2, y+row, bodyW, lines[idx].text, lines[idx].style)
	}
	if len(lines) > bodyH && bodyH > 0 {
		a.drawInteractiveScrollbar(inner.X+inner.W-1, y, bodyH, len(lines), v.detailScroll, bodyH, func(topOffset int) {
			v.detailScroll = max(0, min(maxScroll, topOffset))
		})
	}

	if composeH > 0 {
		c.drawInboxComposeBar(v, core.Rect{X: inner.X, Y: bodyBottom, W: inner.W, H: composeH}, focused)
	}

	if actionBarH > 0 {
		ay := bottomY - actionBarH
		a.put(inner.X, ay, inner.W, strings.Repeat(g.h, inner.W), a.styles.Border)
		ay++
		a.fill(core.Rect{X: inner.X, Y: ay, W: inner.W, H: 1}, a.styles.Surface)
		ax := inner.X + 1
		drawBtn := func(lbl string, st tcell.Style, fn func()) {
			w := displayWidth(lbl)
			if ax+w > inner.X+inner.W-1 {
				return
			}
			a.drawPill(ax, ay, lbl, st)
			a.registerClick(core.Rect{X: ax, Y: ay, W: w, H: 1}, func() {
				a.focusPane(paneID)
				a.SyncFocusWithActivePane()
				fn()
			})
			ax += w + 1
		}
		if msg.PaneID > 0 {
			pLbl := c.inboxPaneLabel(msg)
			drawBtn(" g Jump "+pLbl+" ", a.styles.AccentPill, func() {
				c.jumpToInboxPane(msg)
			})
		}
		if sender := inbox.NormalizeRecipient(msg.From); sender != "" && sender != "human" {
			drawBtn(" r Reply @"+sender+" ", a.styles.Raised.Foreground(a.palette.Accent).Bold(true), func() {
				c.startInboxComposeReply(v, msg.From, msg.ID)
			})
		}
		readLbl := " m Unread "
		if !msg.IsReadBy("human") {
			readLbl = " m Read "
		}
		drawBtn(readLbl, a.styles.Raised.Foreground(a.palette.FG), func() {
			c.toggleInboxMessageRead(msg)
		})
		drawBtn(" y Copy ", a.styles.Raised.Foreground(a.palette.FG), func() {
			c.copyInboxMessage(msg)
		})
		drawBtn(" d Del ", a.styles.Raised.Foreground(a.palette.Danger), func() {
			c.deleteInboxMessage(v, msg)
		})
		drawBtn(" n New ", a.styles.Raised.Foreground(a.palette.FG), func() {
			c.startInboxCompose(v, "")
		})
	}

	hint := "j/k scroll · g pane · r reply · m read/unread · d del · y copy · [/] prev/next · Esc back"
	if v.composing {
		hint = "Enter send · Esc cancel · prefix @agent for direct delivery"
	}
	a.put(inner.X+1, bottomY, max(0, inner.W-2), a.fit(a.cleanASCII(hint), max(0, inner.W-2)), a.styles.Muted)
}
