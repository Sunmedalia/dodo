package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func (c *agentController) drawAgentTranscript(r core.Rect, snap core.AgentSnapshot, v *agentPaneView, ag AgentPanePort) {
	a := c.a
	if len(snap.Items) == 0 {
		v.cache = nil
		v.groupCache = nil
		v.expanded = nil
		v.lastTotal = 0
		v.lastStart = 0
		v.transcriptRect = core.Rect{}
		v.transcriptLines = v.transcriptLines[:0]
		v.selected = ""
		v.blocks = nil
		v.scrollLines = 0
		a.drawAgentWelcome(r, snap, v, v.paneID)
		return
	}
	w := max(3, r.W-3)
	showTS := a.cfg.NativeAgent.UI.EffectiveShowTimestamps()
	thinkMode := c.effectiveThinkingDisplay(snap)
	dirtyStart := -1
	markDirty := func(lineIdx int) {
		if lineIdx < 0 {
			lineIdx = 0
		}
		if dirtyStart < 0 || lineIdx < dirtyStart {
			dirtyStart = lineIdx
		}
	}
	if v.cache == nil || v.cacheASCII != a.ascii || v.cacheTimestamps != showTS || v.cacheThinking != thinkMode {
		v.cache = map[string]cachedBlock{}
		v.groupCache = map[string]cachedExplorationGroup{}
		v.cacheWidth = w
		v.cachePalette = a.palette
		v.cacheASCII = a.ascii
		v.cacheTimestamps = showTS
		v.cacheThinking = thinkMode
		markDirty(0)
	} else if v.cacheWidth != w || v.cachePalette != a.palette {
		// Width or palette change: keep cached blocks so off-screen history
		// does not synchronously re-parse/re-wrap/re-highlight on resize or
		// live theme preview; only visible blocks re-render on demand below.
		v.cacheWidth = w
		v.cachePalette = a.palette
		markDirty(0)
	}
	if v.groupCache == nil {
		v.groupCache = map[string]cachedExplorationGroup{}
	}
	if v.expanded == nil {
		v.expanded = map[string]bool{}
	}
	v.blocks = v.blocks[:0]
	v.copyTargets = v.copyTargets[:0]
	blocks := v.scratchBlocks[:0]
	defer func() {
		clear(blocks[len(blocks):cap(blocks)])
		v.scratchBlocks = blocks
	}()
	total := 0
	estStart := max(0, v.lastTotal-r.H-v.scrollLines)
	estEnd := estStart + r.H

	lastAssistantID := ""
	if snap.TurnActive {
		for i := len(snap.Items) - 1; i >= 0; i-- {
			if snap.Items[i].Kind == core.ItemAssistant {
				lastAssistantID = snap.Items[i].ID
				break
			}
		}
	}

	prevKind := blockNone
	prevMultiLine := false
	spacerRow := []renderedLine{{text: "", style: a.styles.Base}}
	spacerPlain := []string{" "}
	addSpacer := func() {
		blocks = append(blocks, transcriptBlock{start: total, rows: spacerRow, plainLines: spacerPlain})
		total++
	}
	addTurnDivider := func() {
		addSpacer()
		ch := "─"
		if a.ascii {
			ch = "-"
		}
		divRow := renderedLine{text: strings.Repeat(ch, max(4, w)), style: a.styles.Border.Dim(true)}
		blocks = append(blocks, transcriptBlock{
			start:      total,
			rows:       []renderedLine{divRow},
			plainLines: []string{renderedLinePlainText(divRow)},
		})
		total++
		addSpacer()
	}
	add := func(id, itemID string, kind transcriptBlockKind, renderW int, groupChild, groupLast bool, rows []renderedLine, plainLines []string, skipSpacer bool) {
		if len(rows) == 0 {
			return
		}
		if !skipSpacer && needsSpacerBetween(prevKind, kind, prevMultiLine) {
			if kind == blockUser {
				addTurnDivider()
			} else {
				addSpacer()
			}
		}
		if id != "" {
			v.blocks = append(v.blocks, id)
		}
		blocks = append(blocks, transcriptBlock{
			id:         id,
			itemID:     itemID,
			renderW:    renderW,
			groupChild: groupChild,
			groupLast:  groupLast,
			start:      total,
			rows:       rows,
			plainLines: plainLines,
		})
		total += len(rows)
		prevKind = kind
		prevMultiLine = len(rows) > 1
	}
	renderItem := func(it core.TranscriptItem, streaming bool, itemW int, prev cachedBlock, hasPrev bool) cachedBlock {
		if it.Kind == core.ItemAssistant {
			var mdState *streamingMarkdownState
			if streaming {
				mdState = prev.mdState
				if !hasPrev || mdState == nil || prev.palette != a.palette || prev.width != itemW {
					mdState = &streamingMarkdownState{}
				}
			} else if hasPrev && prev.mdState != nil && prev.palette == a.palette && prev.width == itemW {
				mdState = prev.mdState
			}
			mdRows := a.renderMarkdownIncremental(it.Text, itemW, mdRenderOpts{
				AgentOutput:      true,
				Streaming:        streaming,
				ShowCodeLineNums: true,
			}, mdState)
			// Skip full-text fenced code block scanning during streaming (Copy pills
			// are hidden until the assistant finishes) and drop mdState once finalized
			// so long sessions don't retain multiple copies of rendered buffers.
			var codeBlocks []fencedCodeBlock
			var keptMDState *streamingMarkdownState
			if streaming {
				keptMDState = mdState
			} else {
				codeBlocks = extractAllCodeBlocks(it.Text)
			}
			return cachedBlock{
				item:       it,
				streaming:  streaming,
				width:      itemW,
				palette:    a.palette,
				rows:       mdRows,
				plainLines: buildPlainLines(mdRows),
				codeBlocks: codeBlocks,
				mdState:    keptMDState,
			}
		}
		dur := formatItemDuration(it, a.ascii)
		if it.Kind == core.ItemThinking {
			var thinkState *streamingThinkingState
			if !it.Finished {
				thinkState = prev.thinkState
				if !hasPrev || thinkState == nil || prev.palette != a.palette || prev.width != itemW {
					thinkState = &streamingThinkingState{}
				}
			} else if hasPrev && prev.thinkState != nil && prev.palette == a.palette && prev.width == itemW {
				thinkState = prev.thinkState
			}
			rows := c.renderThinkingRows(it, itemW, thinkMode, dur, thinkState)
			var keptThinkState *streamingThinkingState
			if !it.Finished {
				keptThinkState = thinkState
			}
			return cachedBlock{
				item:          it,
				streaming:     streaming,
				width:         itemW,
				palette:       a.palette,
				rows:          rows,
				plainLines:    buildPlainLines(rows),
				thinkState:    keptThinkState,
				lastAnimFrame: a.animFrame,
				lastDur:       dur,
			}
		}
		rows := c.transcriptRows(it, itemW, thinkMode, streaming)
		return cachedBlock{
			item:          it,
			streaming:     streaming,
			width:         itemW,
			palette:       a.palette,
			rows:          rows,
			plainLines:    buildPlainLines(rows),
			lastAnimFrame: a.animFrame,
			lastDur:       dur,
		}
	}
	if v.scratchSeenIDs == nil {
		v.scratchSeenIDs = make(map[string]struct{}, len(snap.Items))
	} else {
		clear(v.scratchSeenIDs)
	}
	seenIDs := v.scratchSeenIDs
	if v.scratchSeenGroups == nil {
		v.scratchSeenGroups = make(map[string]struct{})
	} else {
		clear(v.scratchSeenGroups)
	}
	seenGroups := v.scratchSeenGroups
	lastVisibleAnimating := false
	item := func(it core.TranscriptItem, inGroup bool, groupLast bool) {
		seenIDs[it.ID] = struct{}{}
		if it.Kind == core.ItemThinking && thinkMode == config.ThinkingDisplayHidden {
			return
		}
		id := ""
		if it.Kind == core.ItemToolCall || it.Kind == core.ItemThinking {
			id = it.ID
		}
		renderW := w
		if inGroup {
			renderW = max(4, w-groupChildIndentW)
		}
		streaming := it.Kind == core.ItemAssistant && lastAssistantID != "" && it.ID == lastAssistantID
		live := it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished)
		b, ok := v.cache[it.ID]
		staleVisual := ok && b.item == it && b.streaming == streaming && (b.palette != a.palette || b.width != renderW)
		deferRender := staleVisual && (total+len(b.rows) < estStart-12 || total > estEnd+12)
		switch {
		case ok && b.item == it && b.streaming == streaming && b.width == renderW && b.palette == a.palette:
			// Exact match: if this is a live running tool or unfinished thinking block,
			// only refresh header row 0 when spinner frame or elapsed duration changed,
			// keeping bodyRows 100% frozen without reflowing JSON/diffs/text.
			if live && len(b.rows) > 0 {
				dur := formatItemDuration(it, a.ascii)
				if b.lastAnimFrame != a.animFrame || b.lastDur != dur {
					b.rows[0] = c.renderLiveItemHeader(it, renderW, dur)
					if len(b.plainLines) == len(b.rows) {
						b.plainLines[0] = renderedLinePlainText(b.rows[0])
					} else {
						b.plainLines = buildPlainLines(b.rows)
					}
					b.lastAnimFrame = a.animFrame
					b.lastDur = dur
					v.cache[it.ID] = b
					markDirty(total)
				}
			}
		case deferRender:
			// Keep cached off-screen row count intact during theme/width changes;
			// visible blocks are refreshed immediately below if scrolled in.
		default:
			b = renderItem(it, streaming, renderW, b, ok)
			v.cache[it.ID] = b
			markDirty(total)
		}
		if len(b.rows) > 0 {
			lastVisibleAnimating = live || (it.Kind == core.ItemAssistant && streaming && strings.TrimSpace(it.Text) != "")
		}
		if it.Kind == core.ItemAssistant {
			if needsSpacerBetween(prevKind, blockAssistant, prevMultiLine) {
				addSpacer()
			}
			// Anchor the Assistant conclusion flush-left at col 0 with a crisp role badge
			// whenever separating from user input/process or when an agent name is known.
			if prevKind != blockAssistant && (prevKind != blockNone || snap.AgentName != "") {
				badge := "◆ "
				if a.ascii {
					badge = "* "
				}
				agentLbl := snap.AgentName
				if agentLbl == "" {
					agentLbl = "dodo"
				}
				hdrRow := newRunsLine(a.styles.Base, false,
					styledRun{text: badge, style: a.styles.Accent.Bold(true)},
					styledRun{text: agentLbl, style: a.styles.Base.Bold(true)},
				)
				blocks = append(blocks, transcriptBlock{
					start:      total,
					rows:       []renderedLine{hdrRow},
					plainLines: []string{renderedLinePlainText(hdrRow)},
				})
				total++
				addSpacer()
			}
			blockStart := total
			msgID := "msg:" + it.ID
			v.copyTargets = append(v.copyTargets, msgID)
			blocks = append(blocks, transcriptBlock{id: msgID, itemID: it.ID, renderW: renderW, start: blockStart, rows: b.rows, plainLines: b.plainLines})
			total += len(b.rows)
			prevKind = blockAssistant
			prevMultiLine = len(b.rows) > 1
			for rowIdx, row := range b.rows {
				if row.codeBlockNum > 0 {
					codeID := "code:" + it.ID + ":" + strconv.Itoa(row.codeBlockNum-1)
					v.copyTargets = append(v.copyTargets, codeID)
					blocks = append(blocks, transcriptBlock{id: codeID, start: blockStart + rowIdx})
				}
			}
			return
		}
		rows, plainLines := b.rows, b.plainLines
		if inGroup {
			rows, plainLines = c.indentGroupChildRows(rows, groupLast)
		}
		add(id, it.ID, blockKindForItem(it), renderW, inGroup, groupLast, rows, plainLines, inGroup)
	}
	for i := 0; i < len(snap.Items); {
		it := snap.Items[i]
		if exploration(it) {
			j, explores, reads, searches, running, ms, activeTitles := explorationGroupRange(snap.Items, i, thinkMode)
			if explores >= 2 {
				id := "group:" + it.ID
				seenGroups[id] = struct{}{}
				expanded := v.expanded[id]
				durLabel := formatDurationShort(ms)
				activeKey := strings.Join(activeTitles, "\n")
				cg, ok := v.groupCache[id]
				animCheck := cg.animFrame == a.animFrame
				if running == 0 {
					animCheck = true
				}
				if !ok || cg.explores != explores || cg.reads != reads || cg.searches != searches || cg.running != running || !animCheck || cg.durLabel != durLabel || cg.activeKey != activeKey || cg.expanded != expanded || (running > 0 && !expanded && cg.width != w) || cg.palette != a.palette || cg.ascii != a.ascii {
					checks := explores - reads - searches
					counts := formatExplorationCounts(reads, searches, checks)
					quietSt := c.processDimStyle()
					var headRuns []styledRun
					if running > 0 {
						headRuns = append(headRuns,
							styledRun{text: "  " + spinnerGlyph(a.animFrame, a.ascii) + " ", style: a.styles.Accent},
							styledRun{text: "Exploring", style: a.styles.Muted},
						)
					} else {
						dot := "  ● "
						if a.ascii {
							dot = "  * "
						}
						headRuns = append(headRuns,
							styledRun{text: dot, style: a.styles.Success},
							styledRun{text: "Explored", style: a.styles.Muted},
						)
					}
					if counts != "" {
						headRuns = append(headRuns,
							styledRun{text: "  " + counts, style: quietSt},
						)
					}
					if durLabel != "" {
						headRuns = append(headRuns,
							styledRun{text: a.dotSep() + durLabel, style: quietSt},
						)
					}
					headRow := newRunsLine(a.styles.Base, false, headRuns...)
					rows := []renderedLine{headRow}
					plain := []string{renderedLinePlainText(headRow)}
					if running > 0 && !expanded {
						for idx, at := range activeTitles {
							conn := "    ⎿ "
							if idx > 0 {
								conn = "      "
							}
							if a.ascii {
								conn = "    `- "
								if idx > 0 {
									conn = "       "
								}
							}
							subAvail := max(4, w-displayWidth(conn))
							subText := fitMiddlePath(at, subAvail, a.ascii)
							subRow := newRunsLine(a.styles.Base, false,
								styledRun{text: conn, style: a.styles.Border.Dim(true)},
								styledRun{text: subText, style: quietSt},
							)
							rows = append(rows, subRow)
							plain = append(plain, renderedLinePlainText(subRow))
						}
					}
					cg = cachedExplorationGroup{
						explores:  explores,
						reads:     reads,
						searches:  searches,
						running:   running,
						animFrame: a.animFrame,
						durLabel:  durLabel,
						activeKey: activeKey,
						expanded:  expanded,
						width:     w,
						palette:   a.palette,
						ascii:     a.ascii,
						rows:      rows,
						plainLine: plain,
					}
					v.groupCache[id] = cg
					markDirty(total)
				}
				lastVisibleAnimating = running > 0
				add(id, "", blockAction, w, false, false, cg.rows, cg.plainLine, false)
				if expanded {
					// Collect visible child items first so we know which one is last for tree connector.
					var visibleChildren []core.TranscriptItem
					for _, child := range snap.Items[i:j] {
						if child.Kind == core.ItemThinking && thinkMode == config.ThinkingDisplayHidden {
							continue
						}
						visibleChildren = append(visibleChildren, child)
					}
					for cIdx, child := range visibleChildren {
						item(child, true, cIdx == len(visibleChildren)-1)
					}
					if running > 0 {
						lastVisibleAnimating = true
					}
				}
				i = j
				continue
			}
		}
		item(it, false, false)
		i++
	}

	// Ephemeral inline working status pulse at bottom of transcript when a turn
	// is active and the last visible item is not already animating.
	if snap.TurnActive && len(snap.Permissions) == 0 && !lastVisibleAnimating {
		label := "Working…"
		if a.ascii {
			label = "Working..."
		}
		switch snap.State {
		case "verifying":
			label = "Verifying…"
			if a.ascii {
				label = "Verifying..."
			}
		case "thinking":
			label = "Thinking…"
			if a.ascii {
				label = "Thinking..."
			}
		}
		quietSt := c.processDimStyle()
		runs := []styledRun{
			{text: "  " + spinnerGlyph(a.animFrame, a.ascii) + " ", style: a.styles.Accent},
			{text: label, style: quietSt},
		}
		if !snap.TurnStartedAt.IsZero() {
			if sec := int(time.Since(snap.TurnStartedAt).Seconds()); sec >= 1 {
				elapsed := fmt.Sprintf("%ds", sec)
				if sec >= 60 {
					elapsed = fmt.Sprintf("%dm%02ds", sec/60, sec%60)
				}
				runs = append(runs, styledRun{text: " " + elapsed, style: quietSt})
			}
		}
		if w >= 32 {
			runs = append(runs,
				styledRun{text: a.dotSep() + "Esc to stop", style: quietSt},
			)
		}
		workRow := newRunsLine(a.styles.Base, false, runs...)
		if total > 0 {
			addSpacer()
		}
		workPlain := renderedLinePlainText(workRow)
		blocks = append(blocks, transcriptBlock{start: total, rows: []renderedLine{workRow}, plainLines: []string{workPlain}})
		total++
		markDirty(total - 1)
	}
	if len(v.cache) > len(seenIDs) {
		for k := range v.cache {
			if _, ok := seenIDs[k]; !ok {
				delete(v.cache, k)
				markDirty(0)
			}
		}
	}
	if len(v.groupCache) > len(seenGroups) {
		for k := range v.groupCache {
			if _, ok := seenGroups[k]; !ok {
				delete(v.groupCache, k)
				markDirty(0)
			}
		}
	}
	v.lastViewportH = r.H
	if v.anchorBlockID != "" {
		for _, b := range blocks {
			if b.id == v.anchorBlockID {
				desiredStart := b.start - v.anchorScreenY
				v.scrollLines = total - r.H - desiredStart
				break
			}
		}
		v.anchorBlockID = ""
	} else if v.scrollLines > 0 && v.lastTotal > 0 {
		v.scrollLines += total - v.lastTotal
	}
	v.lastTotal = total
	if v.jump {
		for _, b := range blocks {
			if b.id == v.selected {
				v.scrollLines = total - r.H - b.start + 1
				break
			}
		}
		v.jump = false
	}
	v.scrollLines = max(0, min(v.scrollLines, total-r.H))
	start := max(0, total-r.H-v.scrollLines)
	v.transcriptRect = core.Rect{X: r.X, Y: r.Y, W: max(1, r.W-1), H: r.H}
	v.lastStart = start
	v.lastViewportH = r.H
	// On-demand recolor/reflow any visible block whose cached palette or width lags.
	// Repeat to a fixed point because shortening a widened block near the bottom
	// shifts start upward and can pull earlier skipped blocks into view.
	for pass := 0; pass <= len(blocks); pass++ {
		refreshed := false
		for bi := 0; bi < len(blocks); bi++ {
			b := &blocks[bi]
			if len(b.rows) == 0 || b.itemID == "" || b.start >= start+r.H || b.start+len(b.rows) <= start {
				continue
			}
			rw := b.renderW
			if rw <= 0 {
				rw = w
			}
			if cb, ok := v.cache[b.itemID]; ok && (cb.palette != a.palette || cb.width != rw) {
				refreshed = true
				updated := renderItem(cb.item, cb.streaming, rw, cb, true)
				v.cache[b.itemID] = updated
				newRows, newPlain := updated.rows, updated.plainLines
				if b.groupChild {
					newRows, newPlain = c.indentGroupChildRows(newRows, b.groupLast)
				}
				delta := len(newRows) - len(b.rows)
				b.rows = newRows
				b.plainLines = newPlain
				if delta != 0 {
					total += delta
					v.lastTotal = total
					for bj := bi + 1; bj < len(blocks); bj++ {
						blocks[bj].start += delta
					}
					v.scrollLines = max(0, min(v.scrollLines, total-r.H))
					start = max(0, total-r.H-v.scrollLines)
					v.lastStart = start
				}
				if strings.HasPrefix(b.id, "msg:") {
					codePrefix := "code:" + b.itemID + ":"
					bj := bi + 1
					for ri, row := range newRows {
						if row.codeBlockNum <= 0 {
							continue
						}
						if bj < len(blocks) && len(blocks[bj].rows) == 0 && strings.HasPrefix(blocks[bj].id, codePrefix) {
							blocks[bj].start = b.start + ri
							bj++
						}
					}
				}
				markDirty(b.start)
			}
		}
		if !refreshed {
			break
		}
	}
	if len(v.transcriptLines) != total && dirtyStart < 0 {
		dirtyStart = 0
	}
	if dirtyStart >= 0 {
		if cap(v.transcriptLines) < total {
			next := make([]string, total)
			copy(next, v.transcriptLines[:min(len(v.transcriptLines), dirtyStart)])
			v.transcriptLines = next
		} else {
			v.transcriptLines = v.transcriptLines[:total]
		}
		for _, b := range blocks {
			if len(b.rows) == 0 || b.start+len(b.rows) <= dirtyStart {
				continue
			}
			if len(b.plainLines) == len(b.rows) {
				copy(v.transcriptLines[b.start:min(total, b.start+len(b.rows))], b.plainLines)
				continue
			}
			for i, line := range b.rows {
				idx := b.start + i
				if idx < 0 || idx >= total {
					continue
				}
				v.transcriptLines[idx] = renderedLinePlainText(line)
			}
		}
	}
	if v.blockRows == nil {
		v.blockRows = map[string]int{}
	} else {
		clear(v.blockRows)
	}
	v.visibleAssistantID = ""
	v.visibleCodeID = ""
	for _, b := range blocks {
		if len(b.rows) == 0 {
			// Virtual code-block anchor (for { / } navigation & visible-code tracking)
			if b.start >= start && b.start < start+r.H {
				v.blockRows[b.id] = b.start - start
				if strings.HasPrefix(b.id, "code:") {
					v.visibleCodeID = b.id
				}
			}
			continue
		}
		if b.start >= start+r.H {
			break
		}
		if b.start+len(b.rows) <= start {
			continue
		}
		if b.id != "" && b.start >= start && b.start < start+r.H {
			v.blockRows[b.id] = b.start - start
		}
		isAssistantBlock := strings.HasPrefix(b.id, "msg:")
		assistantItemID := strings.TrimPrefix(b.id, "msg:")
		var assistantCodeBlocks []fencedCodeBlock
		if isAssistantBlock {
			v.visibleAssistantID = assistantItemID
			if cb, ok := v.cache[assistantItemID]; ok {
				assistantCodeBlocks = cb.codeBlocks
			}
		}
		for i := max(0, start-b.start); i < len(b.rows) && b.start+i < start+r.H; i++ {
			line := b.rows[i]
			y := r.Y + b.start + i - start
			selectedHeader := false
			if i == 0 && b.id != "" {
				if a.focus == FocusAgentLog && v.selected == b.id {
					selectedHeader = true
					line.style = a.styles.Selection
					line.runs = nil
					line.spans = nil
					line.fill = true
				}
				if !isAssistantBlock {
					// Clicking a collapsible block header toggles in place without jumping the viewport.
					a.registerClickTarget(clickTarget{
						rect:  core.Rect{X: r.X + 1, Y: y, W: w, H: 1},
						kind:  clickActionToggleTranscriptBlock,
						id:    b.id,
						view:  v,
						agent: ag,
					})
				}
			}
			codeIdx := line.codeBlockNum - 1
			var codeID string
			if isAssistantBlock && codeIdx >= 0 {
				codeID = "code:" + assistantItemID + ":" + strconv.Itoa(codeIdx)
				if a.focus == FocusAgentLog && v.selected == codeID {
					selectedHeader = true
					line.style = a.styles.Selection
					line.runs = nil
					line.spans = nil
					line.fill = true
				}
			}
			bg := line.style.GetBackground()
			if selectedHeader || line.fill || bg == a.palette.Raised || bg == a.palette.Selection || bg == a.palette.Surface || bg == a.palette.CodeBG || bg == a.palette.DiffAddBG || bg == a.palette.DiffDelBG {
				if bg != a.palette.BG || selectedHeader {
					a.fill(core.Rect{X: r.X, Y: y, W: r.W - 1, H: 1}, line.style)
				}
			}
			a.drawRenderedLine(r.X+1, y, w, line)
			if isAssistantBlock && codeIdx >= 0 && codeIdx < len(assistantCodeBlocks) && w >= 24 && assistantItemID != lastAssistantID {
				cb := assistantCodeBlocks[codeIdx]
				if cb.code != "" {
					copyLbl := " Copy "
					cw := displayWidth(copyLbl)
					cx := r.X + 1 + w - cw
					a.drawPill(cx, y, copyLbl, a.styles.Raised.Foreground(a.palette.Muted))
					a.registerClickTarget(clickTarget{
						rect:  core.Rect{X: cx, Y: y, W: cw, H: 1},
						kind:  clickActionCopyCodeBlock,
						id:    cb.code,
						extra: cb.lang,
					})
				}
			}
		}
	}

	// Floating jump-to-bottom indicator when user has scrolled up into history.
	if v.scrollLines > 0 && r.H >= 4 && r.W >= 18 {
		arrow := "↓"
		if a.ascii {
			arrow = "v"
		}
		pillLbl := fmt.Sprintf(" %s %d below%sG ", arrow, v.scrollLines, a.dotSep())
		pillSt := a.styles.Raised.Foreground(a.palette.Muted).Bold(true)
		if snap.TurnActive {
			pillLbl = fmt.Sprintf(" %s Streaming%sG ", arrow, a.dotSep())
			pillSt = a.styles.Raised.Bold(true)
		}
		pw := displayWidth(pillLbl)
		if pw < r.W-2 {
			px := r.X + r.W - 2 - pw
			py := r.Y + r.H - 1
			a.drawPill(px, py, pillLbl, pillSt)
			a.registerClickTarget(clickTarget{
				rect: core.Rect{X: px, Y: py, W: pw, H: 1},
				kind: clickActionScrollTranscriptBottom,
				view: v,
			})
		}
	}

	maxOff := max(0, total-r.H)
	a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H, func(topOffset int) {
		v.scrollLines = max(0, min(maxOff, maxOff-topOffset))
	})
}
