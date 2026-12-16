package tui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type cachedBlock struct {
	item          core.TranscriptItem
	streaming     bool
	palette       Palette
	rows          []renderedLine
	codeBlocks    []fencedCodeBlock
	mdState       *streamingMarkdownState
	lastAnimFrame int
	lastDur       string
}

type transcriptBlock struct {
	id     string
	itemID string
	start  int
	rows   []renderedLine
}

func (v *agentPaneView) toggle(ag *core.AgentController, id string) {
	v.toggleWithJump(ag, id, true)
}

func (v *agentPaneView) toggleWithJump(ag *core.AgentController, id string, jump bool) {
	if id == "" || strings.HasPrefix(id, "code:") {
		return
	}
	if v.blockRows != nil {
		if screenRow, visible := v.blockRows[id]; visible {
			v.anchorBlockID = id
			v.anchorScreenY = screenRow
			// Already visible on screen: toggle cleanly in place without yanking to row 1.
			jump = false
		}
	}
	if strings.HasPrefix(id, "group:") {
		if v.expanded == nil {
			v.expanded = map[string]bool{}
		}
		v.expanded[id] = !v.expanded[id]
	} else {
		ag.ToggleItem(id)
	}
	v.selected = id
	if jump {
		v.jump = true
	}
}

func (v *agentPaneView) hasBlock(id string) bool {
	for _, b := range v.blocks {
		if b == id {
			return true
		}
	}
	return false
}

func (v *agentPaneView) selectCopyTarget(key string) {
	if len(v.copyTargets) == 0 {
		return
	}
	i := -1
	for k, id := range v.copyTargets {
		if id == v.selected {
			i = k
			break
		}
	}
	if i < 0 {
		i = len(v.copyTargets) - 1
	} else if key == "{" {
		i = max(0, i-1)
	} else {
		i = min(i+1, len(v.copyTargets)-1)
	}
	v.selected = v.copyTargets[i]
	v.jump = true
}

func (v *agentPaneView) selectBlock(key string) {
	if len(v.blocks) == 0 {
		return
	}
	i := -1
	for k, id := range v.blocks {
		if id == v.selected {
			i = k
			break
		}
	}
	if i < 0 {
		// Start from the most recent block regardless of [ or ] when nothing is selected yet.
		i = len(v.blocks) - 1
	} else if key == "[" {
		i = max(0, i-1)
	} else {
		i = min(i+1, len(v.blocks)-1)
	}
	v.selected = v.blocks[i]
	v.jump = true
}

const (
	thinkingStreamPreviewLines = 6
	toolDetailMaxPreviewLines  = 24
	toolDetailHeadLines        = 18
	toolDetailTailLines        = 4
)

func exploration(it core.TranscriptItem) bool {
	if it.Kind != core.ItemToolCall || it.ToolStatus != "done" {
		return false
	}
	switch it.ToolName {
	case "Read", "Glob", "Grep", "ListDir", "Outline":
		return true
	}
	return false
}

// explorationGroupRange computes the contiguous exploration group starting at
// items[start], bridging only over finished thinking blocks that are collapsed
// or hidden under thinkMode. Shared by both transcript rendering and copy/yank.
func explorationGroupRange(items []core.TranscriptItem, start int, thinkMode string) (end, explores, reads int, totalMs int64) {
	if start < 0 || start >= len(items) || !exploration(items[start]) {
		return start, 0, 0, 0
	}
	j := start
	lastExplore := start
	for j < len(items) {
		cur := items[j]
		if exploration(cur) {
			explores++
			if cur.ToolName == "Read" || cur.ToolName == "Outline" {
				reads++
			}
			totalMs += cur.DurationMs
			lastExplore = j
			j++
			continue
		}
		if cur.Kind == core.ItemThinking && cur.Finished && (cur.Collapsed || thinkMode == config.ThinkingDisplayHidden) {
			j++
			continue
		}
		break
	}
	return lastExplore + 1, explores, reads, totalMs
}

func (a *App) effectiveThinkingDisplay(snap core.AgentSnapshot) string {
	if snap.ThinkingDisplay != "" {
		return snap.ThinkingDisplay
	}
	return a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
}

func thinkingSummary(text string) string {
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(raw)
		s = strings.TrimLeft(s, "#>-*• ")
		s = strings.TrimSpace(s)
		if s != "" {
			return s
		}
	}
	return ""
}

func (a *App) drawAgentTranscript(r core.Rect, snap core.AgentSnapshot, v *agentPaneView, ag *core.AgentController) {
	if len(snap.Items) == 0 {
		v.cache = nil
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
	thinkMode := a.effectiveThinkingDisplay(snap)
	cacheMutated := false
	if v.cache == nil || v.cacheWidth != w || v.cacheASCII != a.ascii || v.cacheTimestamps != showTS || v.cacheThinking != thinkMode {
		v.cache = map[string]cachedBlock{}
		v.cacheWidth = w
		v.cachePalette = a.palette
		v.cacheASCII = a.ascii
		v.cacheTimestamps = showTS
		v.cacheThinking = thinkMode
		cacheMutated = true
	} else if v.cachePalette != a.palette {
		// Palette-only change (e.g. live theme preview): keep cached blocks so
		// off-screen history does not synchronously re-parse/re-highlight on
		// every arrow key; only visible blocks re-render on demand below.
		v.cachePalette = a.palette
		cacheMutated = true
	}
	if v.expanded == nil {
		v.expanded = map[string]bool{}
	}
	v.blocks = v.blocks[:0]
	v.copyTargets = v.copyTargets[:0]
	blocks := make([]transcriptBlock, 0, len(snap.Items))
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

	add := func(id, itemID string, rows []renderedLine) {
		if len(rows) == 0 {
			return
		}
		if id != "" {
			v.blocks = append(v.blocks, id)
		}
		blocks = append(blocks, transcriptBlock{id: id, itemID: itemID, start: total, rows: rows})
		total += len(rows)
	}
	renderItem := func(it core.TranscriptItem, streaming bool, prev cachedBlock, hasPrev bool) cachedBlock {
		if it.Kind == core.ItemAssistant {
			mdState := prev.mdState
			if !hasPrev || mdState == nil || prev.palette != a.palette {
				mdState = &streamingMarkdownState{}
			}
			mdRows := a.renderMarkdownIncremental(it.Text, w, mdRenderOpts{
				AgentOutput:      true,
				Streaming:        streaming,
				ShowCodeLineNums: true,
			}, mdState)
			rows := make([]renderedLine, 0, len(mdRows)+1)
			rows = append(rows, renderedLine{text: "", style: a.styles.Base})
			rows = append(rows, mdRows...)
			return cachedBlock{
				item:       it,
				streaming:  streaming,
				palette:    a.palette,
				rows:       rows,
				codeBlocks: extractAllCodeBlocks(it.Text),
				mdState:    mdState,
			}
		}
		dur := formatItemDuration(it, a.ascii)
		return cachedBlock{
			item:          it,
			streaming:     streaming,
			palette:       a.palette,
			rows:          a.transcriptRows(it, w, thinkMode, streaming),
			lastAnimFrame: a.animFrame,
			lastDur:       dur,
		}
	}
	seenIDs := make(map[string]struct{}, len(snap.Items))
	item := func(it core.TranscriptItem) {
		seenIDs[it.ID] = struct{}{}
		if it.Kind == core.ItemThinking && thinkMode == config.ThinkingDisplayHidden {
			return
		}
		id := ""
		if it.Kind == core.ItemToolCall || it.Kind == core.ItemThinking {
			id = it.ID
		}
		streaming := it.Kind == core.ItemAssistant && lastAssistantID != "" && it.ID == lastAssistantID
		live := it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished)
		b, ok := v.cache[it.ID]
		deferRecolor := ok && b.item == it && b.streaming == streaming && b.palette != a.palette &&
			(total+len(b.rows) < estStart-12 || total > estEnd+12)
		switch {
		case ok && b.item == it && b.streaming == streaming && b.palette == a.palette:
			// Exact match: if this is a live running tool or unfinished thinking block,
			// only refresh header row 0 when spinner frame or elapsed duration changed,
			// keeping bodyRows 100% frozen without reflowing JSON/diffs/text.
			if live && len(b.rows) > 0 {
				dur := formatItemDuration(it, a.ascii)
				if b.lastAnimFrame != a.animFrame || b.lastDur != dur {
					b.rows[0] = a.renderLiveItemHeader(it, w, dur)
					b.lastAnimFrame = a.animFrame
					b.lastDur = dur
					v.cache[it.ID] = b
					cacheMutated = true
				}
			}
		case deferRecolor:
			// Keep cached off-screen row count intact during theme switches;
			// visible blocks are recolored immediately below if scrolled in.
		default:
			b = renderItem(it, streaming, b, ok)
			v.cache[it.ID] = b
			cacheMutated = true
		}
		blockStart := total
		if it.Kind == core.ItemAssistant {
			msgID := "msg:" + it.ID
			v.copyTargets = append(v.copyTargets, msgID)
			blocks = append(blocks, transcriptBlock{id: msgID, itemID: it.ID, start: blockStart, rows: b.rows})
			total += len(b.rows)
			for rowIdx, row := range b.rows {
				if row.codeBlockNum > 0 {
					codeID := "code:" + it.ID + ":" + strconv.Itoa(row.codeBlockNum-1)
					v.copyTargets = append(v.copyTargets, codeID)
					blocks = append(blocks, transcriptBlock{id: codeID, start: blockStart + rowIdx})
				}
			}
			return
		}
		add(id, it.ID, b.rows)
	}
	for i := 0; i < len(snap.Items); {
		it := snap.Items[i]
		if exploration(it) {
			j, explores, reads, ms := explorationGroupRange(snap.Items, i, thinkMode)
			if explores >= 2 {
				id := "group:" + it.ID
				runs := []styledRun{
					{text: a.arrow(!v.expanded[id]) + " ", style: a.styles.Muted},
					{text: "Explored", style: a.styles.Base.Bold(true)},
				}
				timesMark := "×"
				if a.ascii {
					timesMark = "x"
				}
				if reads > 0 {
					runs = append(runs,
						styledRun{text: a.wideDotSep(), style: a.styles.Muted},
						styledRun{text: fmt.Sprintf("Read %s %d", timesMark, reads), style: a.styles.Base},
					)
				}
				if searches := explores - reads; searches > 0 {
					runs = append(runs,
						styledRun{text: a.wideDotSep(), style: a.styles.Muted},
						styledRun{text: fmt.Sprintf("Search %s %d", timesMark, searches), style: a.styles.Base},
					)
				}
				if ms > 0 {
					runs = append(runs,
						styledRun{text: a.wideDotSep(), style: a.styles.Muted},
						styledRun{text: fmt.Sprintf("%dms total", ms), style: a.styles.Muted},
					)
				}
				add(id, "", []renderedLine{newRunsLine(a.styles.Base, false, runs...)})
				cacheMutated = true
				if v.expanded[id] {
					for _, child := range snap.Items[i:j] {
						item(child)
					}
				}
				i = j
				continue
			}
		}
		item(it)
		i++
	}
	if len(v.cache) > len(seenIDs) {
		for k := range v.cache {
			if _, ok := seenIDs[k]; !ok {
				delete(v.cache, k)
				cacheMutated = true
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
	// On-demand recolor any visible block whose cached palette lags behind a.palette.
	for bi := 0; bi < len(blocks); bi++ {
		b := &blocks[bi]
		if len(b.rows) == 0 || b.itemID == "" || b.start >= start+r.H || b.start+len(b.rows) <= start {
			continue
		}
		if cb, ok := v.cache[b.itemID]; ok && cb.palette != a.palette {
			updated := renderItem(cb.item, cb.streaming, cb, true)
			v.cache[b.itemID] = updated
			delta := len(updated.rows) - len(b.rows)
			b.rows = updated.rows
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
			cacheMutated = true
		}
	}
	if cacheMutated || len(v.transcriptLines) != total {
		if cap(v.transcriptLines) < total {
			v.transcriptLines = make([]string, total)
		} else {
			v.transcriptLines = v.transcriptLines[:total]
		}
		for _, b := range blocks {
			for i, line := range b.rows {
				idx := b.start + i
				if idx < 0 || idx >= total {
					continue
				}
				txt := line.text
				if txt == "" && len(line.runs) > 0 {
					var sb strings.Builder
					for _, rn := range line.runs {
						sb.WriteString(rn.text)
					}
					txt = sb.String()
				}
				// Match the 1-cell left margin used by drawRenderedLine(r.X+1, ...).
				v.transcriptLines[idx] = " " + txt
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
					blockID := b.id
					a.registerClick(core.Rect{X: r.X + 1, Y: y, W: w, H: 1}, func() {
						// Clicking a collapsible block header toggles in place without jumping the viewport.
						v.toggleWithJump(ag, blockID, false)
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
					codeText := cb.code
					codeLang := cb.lang
					a.registerClick(core.Rect{X: cx, Y: y, W: cw, H: 1}, func() {
						lbl := "code block"
						if codeLang != "" {
							lbl = codeLang + " code block"
						}
						a.copyToClipboard(codeText, lbl)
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
			a.registerClick(core.Rect{X: px, Y: py, W: pw, H: 1}, func() {
				v.scrollLines = 0
				v.selected = ""
			})
		}
	}

	maxOff := max(0, total-r.H)
	a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, r.H, total, start, r.H, func(topOffset int) {
		v.scrollLines = max(0, min(maxOff, maxOff-topOffset))
	})
}

func (a *App) arrow(collapsed bool) string {
	if a.ascii {
		if collapsed {
			return ">"
		}
		return "v"
	}
	if collapsed {
		return "▸"
	}
	return "▾"
}

var toolDiffStatRe = regexp.MustCompile(`^(.*?)\s+(\+\d+)\s+([−-]\d+)\s*$`)

func formatItemDuration(it core.TranscriptItem, ascii bool) string {
	ms := it.DurationMs
	if it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished && !it.CreatedAt.IsZero()) {
		ms = time.Since(it.CreatedAt).Milliseconds()
	}
	if ms <= 0 {
		return ""
	}
	d := time.Duration(ms) * time.Millisecond
	if d >= time.Second {
		d = d.Round(100 * time.Millisecond)
	}
	sep := "  ·  "
	if ascii {
		sep = "  |  "
	}
	return sep + d.String()
}

func (a *App) renderLiveItemHeader(it core.TranscriptItem, w int, dur string) renderedLine {
	switch it.Kind {
	case core.ItemThinking:
		return a.renderThinkingHeaderLine(it, w, dur)
	case core.ItemToolCall:
		return a.renderToolItemHeaderLine(it, w, dur)
	default:
		return renderedLine{}
	}
}

func (a *App) renderThinkingHeaderLine(it core.TranscriptItem, w int, dur string) renderedLine {
	headerSt := a.styles.Muted
	var header string
	if !it.Finished {
		spin := spinnerGlyph(a.animFrame, a.ascii)
		header = a.arrow(it.Collapsed) + " " + spin + " Thinking" + dur
		headerSt = a.styles.Muted.Bold(true)
	} else {
		header = a.arrow(it.Collapsed) + " Thinking" + dur
		if it.Collapsed {
			if sum := thinkingSummary(it.Text); sum != "" {
				sep := "  ·  "
				if a.ascii {
					sep = "  |  "
				}
				rem := w - displayWidth(header) - displayWidth(sep)
				if rem >= 8 {
					header += sep + fitLabelASCII(sum, rem, a.ascii)
				}
			}
		}
	}
	return renderedLine{text: fitLabelASCII(header, w, a.ascii), style: headerSt}
}

func (a *App) renderToolItemHeaderLine(it core.TranscriptItem, w int, dur string) renderedLine {
	icon, st := "✓", a.styles.Success
	if a.ascii {
		icon = "ok"
	}
	switch it.ToolStatus {
	case "running":
		icon, st = spinnerGlyph(a.animFrame, a.ascii), a.styles.Accent
	case "failed":
		icon, st = "!", a.styles.Danger
	case "stopped":
		icon, st = "-", a.styles.Muted
	}
	title := it.Title
	if title == "" {
		title = it.ToolName
	}
	if displayWidth(dur) > w/2 {
		dur = ""
	}
	prefix := a.arrow(it.Collapsed) + " " + icon + " "
	return a.renderToolHeaderLine(prefix, title, dur, w, st)
}

func (a *App) transcriptRows(it core.TranscriptItem, w int, thinkMode string, streaming bool) []renderedLine {
	var rows []renderedLine
	add := func(text string, st tcell.Style) { rows = append(rows, renderedLine{text: text, style: st}) }
	wrap := func(text, prefix string, st tcell.Style) {
		for _, line := range wrapWordText(text, max(1, w-displayWidth(prefix))) {
			add(prefix+line, st)
		}
	}
	dur := formatItemDuration(it, a.ascii)
	switch it.Kind {
	case core.ItemUser:
		add("", a.styles.Base)
		rail := "▎ "
		if a.ascii {
			rail = "> "
		}
		tsStr := ""
		if a.cfg.NativeAgent.UI.EffectiveShowTimestamps() && !it.CreatedAt.IsZero() && w >= 48 {
			tsStr = it.CreatedAt.Format("15:04") + "  "
		}
		firstPrefW := displayWidth(rail + tsStr)
		contPad := strings.Repeat(" ", displayWidth(tsStr))
		wrapped := wrapWordText(it.Text, max(1, w-firstPrefW))
		railSt := a.styles.Raised.Foreground(a.palette.Muted).Bold(true)
		tsSt := a.styles.Raised.Foreground(a.palette.Muted)
		bodySt := a.styles.Raised.Bold(true)
		for idx, line := range wrapped {
			if idx == 0 {
				var runs []styledRun
				runs = append(runs, styledRun{text: rail, style: railSt})
				if tsStr != "" {
					runs = append(runs, styledRun{text: tsStr, style: tsSt})
				}
				runs = append(runs, styledRun{text: line, style: bodySt})
				rows = append(rows, newRunsLine(a.styles.Raised, true, runs...))
			} else {
				rows = append(rows, newRunsLine(a.styles.Raised, true,
					styledRun{text: rail, style: railSt},
					styledRun{text: contPad + line, style: bodySt},
				))
			}
		}
	case core.ItemAssistant:
		add("", a.styles.Base)
		rows = append(rows, a.renderMarkdown(it.Text, w, mdRenderOpts{
			AgentOutput:      true,
			Streaming:        streaming,
			ShowCodeLineNums: true,
		})...)
	case core.ItemThinking:
		bar := "│ "
		if a.ascii {
			bar = "| "
		}
		rows = append(rows, a.renderThinkingHeaderLine(it, w, dur))
		if !it.Collapsed && strings.TrimSpace(it.Text) != "" {
			bodyLines := wrapWordText(strings.TrimSpace(it.Text), max(1, w-displayWidth(bar)))
			// During live streaming in stream_collapse mode (unless manually expanded),
			// keep a compact 6-line tail window so long chains don't flood the viewport.
			if !it.Finished && !it.Manual && thinkMode == config.ThinkingDisplayStreamCollapse && len(bodyLines) > thinkingStreamPreviewLines {
				hiddenCount := len(bodyLines) - thinkingStreamPreviewLines
				ellipsis := "…"
				if a.ascii {
					ellipsis = "..."
				}
				rows = append(rows, newRunsLine(a.styles.Muted, false,
					styledRun{text: bar, style: a.styles.Muted},
					styledRun{text: fmt.Sprintf("%s +%d earlier lines", ellipsis, hiddenCount), style: a.styles.Muted},
				))
				bodyLines = bodyLines[hiddenCount:]
			}
			bodySt := a.styles.Muted
			for _, bl := range bodyLines {
				rows = append(rows, newRunsLine(bodySt, false,
					styledRun{text: bar, style: a.styles.Muted},
					styledRun{text: bl, style: bodySt},
				))
			}
		}
	case core.ItemToolCall:
		rows = append(rows, a.renderToolItemHeaderLine(it, w, dur))
		if !it.Collapsed {
			rows = append(rows, a.renderToolBodyRows(it, w)...)
		}
	case core.ItemSystem:
		pfx := "· "
		if a.ascii {
			pfx = "* "
		}
		wrap(it.Text, pfx, a.styles.Muted)
	case core.ItemError:
		for _, line := range wrapWordText(it.Text, max(1, w-2)) {
			rows = append(rows, newRunsLine(a.styles.Base, false,
				styledRun{text: "! ", style: a.styles.Danger.Bold(true)},
				styledRun{text: line, style: a.styles.Base}))
		}
	}
	return rows
}

func (a *App) renderToolHeaderLine(prefix, title, dur string, w int, st tcell.Style) renderedLine {
	baseTitle := title
	addedStat, removedStat := "", ""
	if m := toolDiffStatRe.FindStringSubmatch(title); len(m) == 4 {
		baseTitle = m[1]
		addedStat = m[2]
		removedStat = m[3]
	}
	statText := ""
	if addedStat != "" {
		statText = "  " + addedStat + " " + removedStat
	}
	avail := max(1, w-displayWidth(prefix)-displayWidth(statText)-displayWidth(dur))
	fitted := fitLabelASCII(baseTitle, avail, a.ascii)

	runs := []styledRun{{text: prefix, style: st}}
	// Keep the tool name neutral and highlight its target (path, pattern).
	if verb, target, ok := strings.Cut(fitted, " "); ok && target != "" && !a.palette.NoColor {
		runs = append(runs,
			styledRun{text: verb + " ", style: a.styles.Base},
			styledRun{text: target, style: a.styles.Base.Foreground(a.palette.InlineCodeFG)},
		)
	} else {
		runs = append(runs, styledRun{text: fitted, style: a.styles.Base})
	}
	if addedStat != "" {
		runs = append(runs,
			styledRun{text: "  " + addedStat, style: a.styles.Success.Bold(true)},
			styledRun{text: " " + removedStat, style: a.styles.Danger.Bold(true)},
		)
	}
	if dur != "" {
		runs = append(runs, styledRun{text: dur, style: a.styles.Muted})
	}
	return newRunsLine(a.styles.Base, false, runs...)
}

// Only the change marker needs color, even when the line wraps.
func (a *App) agentDiffRuns(line string, base tcell.Style) []styledRun {
	if len(line) == 0 || (line[0] != '+' && line[0] != '-') {
		return []styledRun{{text: line, style: base}}
	}
	marker := a.styles.Success
	if line[0] == '-' {
		marker = a.styles.Danger
	}
	return []styledRun{
		{text: line[:1], style: marker.Background(base.GetBackground()).Bold(true)},
		{text: line[1:], style: base},
	}
}

type toolBodyEntry struct {
	runs []styledRun
	base tcell.Style
}

func (a *App) renderToolBodyRows(it core.TranscriptItem, w int) []renderedLine {
	railMid, railEnd := "  │ ", "  ╰ "
	if a.ascii {
		railMid, railEnd = "  | ", "  `-"
	}
	railW := displayWidth(railMid)
	bodyW := max(4, w-railW)

	var entries []toolBodyEntry

	if it.Args != "" && (it.ToolStatus != "running" || it.Manual) {
		for _, argLine := range a.formatToolArgs(it.Args, bodyW) {
			entries = append(entries, argLine)
		}
	}

	if detail := strings.TrimSpace(it.Detail); detail != "" {
		rawLines := strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n")
		omitted := 0
		if len(rawLines) > toolDetailMaxPreviewLines {
			omitted = len(rawLines) - toolDetailHeadLines - toolDetailTailLines
			trimmed := make([]string, 0, toolDetailHeadLines+1+toolDetailTailLines)
			trimmed = append(trimmed, rawLines[:toolDetailHeadLines]...)
			ellipsis := "…"
			if a.ascii {
				ellipsis = "..."
			}
			trimmed = append(trimmed, fmt.Sprintf("%s +%d more lines (press y in Scroll mode to copy full output)", ellipsis, omitted))
			trimmed = append(trimmed, rawLines[len(rawLines)-toolDetailTailLines:]...)
			rawLines = trimmed
		}
		isDiffBlock := looksLikeUnifiedDiff(rawLines)
		for idx, raw := range rawLines {
			if omitted > 0 && idx == toolDetailHeadLines {
				entries = append(entries, toolBodyEntry{
					runs: []styledRun{{text: fitLabel(raw, bodyW), style: a.styles.Muted}},
					base: a.styles.Muted,
				})
				continue
			}
			lineSt := a.styles.Muted
			change := false
			if isDiffBlock {
				switch {
				case strings.HasPrefix(raw, "+++"), strings.HasPrefix(raw, "---"), strings.HasPrefix(raw, "@@"):
					lineSt = a.styles.Muted.Bold(true)
				case strings.HasPrefix(raw, "+"), strings.HasPrefix(raw, "-"):
					lineSt = a.styles.Base
					change = true
				}
			}
			var wrapped []string
			if isDiffBlock {
				wrapped = wrapText(expandTabs(raw, 2), bodyW)
			} else {
				wrapped = wrapWordText(raw, bodyW)
			}
			for i, wl := range wrapped {
				runs := []styledRun{{text: wl, style: lineSt}}
				if change && i == 0 {
					runs = a.agentDiffRuns(wl, lineSt)
				}
				entries = append(entries, toolBodyEntry{
					runs: runs,
					base: lineSt,
				})
			}
		}
	}

	if len(entries) == 0 {
		return nil
	}
	rows := make([]renderedLine, 0, len(entries))
	for i, ent := range entries {
		rail := railMid
		if i == len(entries)-1 {
			rail = railEnd
		}
		railSt := a.styles.Border
		full := make([]styledRun, 0, 1+len(ent.runs))
		full = append(full, styledRun{text: rail, style: railSt})
		full = append(full, ent.runs...)
		rows = append(rows, newRunsLine(ent.base, false, full...))
	}
	return rows
}

func looksLikeUnifiedDiff(lines []string) bool {
	hasHunk, hasPlus, hasMinus := false, false, false
	for _, l := range lines {
		if strings.HasPrefix(l, "@@ ") {
			hasHunk = true
		} else if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") {
			hasPlus = true
		} else if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") {
			hasMinus = true
		}
	}
	return hasHunk || (hasPlus && hasMinus)
}

func (a *App) formatToolArgs(raw string, bodyW int) []toolBodyEntry {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	var obj map[string]any
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &obj) == nil && len(obj) > 0 {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var out []toolBodyEntry
		for _, k := range keys {
			val := formatCompactJSONValue(obj[k], 160, a.ascii)
			keyPart := k + ": "
			keyW := displayWidth(keyPart)
			valLines := wrapWordText(val, max(4, bodyW-keyW))
			for idx, vl := range valLines {
				if idx == 0 {
					out = append(out, toolBodyEntry{
						runs: []styledRun{
							{text: keyPart, style: a.styles.Base},
							{text: vl, style: a.styles.Muted},
						},
						base: a.styles.Muted,
					})
				} else {
					out = append(out, toolBodyEntry{
						runs: []styledRun{
							{text: strings.Repeat(" ", keyW) + vl, style: a.styles.Muted},
						},
						base: a.styles.Muted,
					})
				}
			}
		}
		return out
	}
	var out []toolBodyEntry
	for _, wl := range wrapWordText(trimmed, bodyW) {
		out = append(out, toolBodyEntry{
			runs: []styledRun{{text: wl, style: a.styles.Muted}},
			base: a.styles.Muted,
		})
	}
	return out
}

func formatCompactJSONValue(v any, maxChars int, ascii bool) string {
	nlMark, ell := "↵", "…"
	if ascii {
		nlMark, ell = "\\n", "..."
	}
	switch tv := v.(type) {
	case string:
		s := strings.ReplaceAll(strings.ReplaceAll(tv, "\r\n", "\n"), "\n", nlMark)
		if len([]rune(s)) > maxChars {
			return string([]rune(s)[:maxChars]) + ell
		}
		return s
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		s := string(b)
		if len([]rune(s)) > maxChars {
			return string([]rune(s)[:maxChars]) + ell
		}
		return s
	}
}
