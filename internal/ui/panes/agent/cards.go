package agent

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/term/md"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

const (
	maxInlineDiffRows   = 40
	maxInlineDetailRows = 48
)

type styledSpan struct {
	text  string
	style tcell.Style
}

type transcriptRow struct {
	itemIdx       int
	itemID        string
	prefix        string
	prefixW       int
	prefixSt      tcell.Style
	fill          bool
	fillSt        tcell.Style
	mdLine        *md.RenderedLine
	runs          []styledSpan
	plainText     string
	toggleCard    bool
	openPath      string
	codeBlockText string
}

type cardLayout struct {
	valid        bool
	width        int
	themeName    string
	rows         []transcriptRow
	diffView     *kit.DiffView
	diffStartRow int
	diffHeight   int
	tailRows     []transcriptRow
	totalHeight  int
}

func (c cardLayout) height() int {
	if c.valid && c.totalHeight == 0 {
		return 0
	}
	if c.totalHeight < 1 {
		return 1
	}
	return c.totalHeight
}

func (m *Model) buildCardLayout(idx, width int, th theme.Theme) cardLayout {
	item := m.items[idx]
	key := itemKey(idx, item)
	switch item.Kind {
	case "user":
		return m.buildUserCard(idx, key, item, width, th)
	case "assistant":
		return m.buildAssistantCard(idx, key, item, width, th)
	case "thinking":
		return m.buildThinkingCard(idx, key, item, width, th)
	case "tool":
		return m.buildToolCard(idx, key, item, width, th)
	case "error":
		return m.buildBannerCard(idx, key, item, width, th, true)
	default:
		return m.buildBannerCard(idx, key, item, width, th, false)
	}
}

func (m *Model) buildUserCard(idx int, key string, item appport.TranscriptItem, width int, th theme.Theme) cardLayout {
	bg := th.Surface0
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	railSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
	softRailSt := tcell.StyleDefault.Foreground(th.AccentSoft).Background(bg)
	labelSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
	timeSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)

	contentW := max(1, width-3)
	hdrRuns := []styledSpan{{text: "You", style: labelSt}}
	hdrPlain := "You"
	if (!m.ecoLoaded || m.showTimestamps) && !item.CreatedAt.IsZero() {
		ts := "  " + item.CreatedAt.Format("15:04")
		hdrRuns = append(hdrRuns, styledSpan{text: ts, style: timeSt})
		hdrPlain += ts
	}

	rows := []transcriptRow{{
		itemIdx:   idx,
		itemID:    key,
		prefix:    "▎ ",
		prefixW:   2,
		prefixSt:  railSt,
		fill:      true,
		fillSt:    fillSt,
		runs:      hdrRuns,
		plainText: hdrPlain,
	}}

	for _, line := range render.WrapText(item.Text, contentW) {
		rows = append(rows, transcriptRow{
			itemIdx:   idx,
			itemID:    key,
			prefix:    "▎ ",
			prefixW:   2,
			prefixSt:  softRailSt,
			fill:      true,
			fillSt:    fillSt,
			runs:      []styledSpan{{text: line, style: fillSt}},
			plainText: line,
		})
	}
	rows = append(rows, spacerRow(idx, key, th))

	return cardLayout{
		valid:       true,
		width:       width,
		themeName:   th.Name,
		rows:        rows,
		totalHeight: len(rows),
	}
}

func (m *Model) buildAssistantCard(idx int, key string, item appport.TranscriptItem, width int, th theme.Theme) cardLayout {
	baseSt := th.BaseStyle()
	dotSt := tcell.StyleDefault.Foreground(th.Info).Background(th.Surface0).Bold(true)
	lblSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.Surface0).Bold(true)
	mutedSt := th.MutedStyle()

	label := "Assistant"
	if m.model != "" {
		label = "Assistant · " + m.model
	}
	hdrRuns := []styledSpan{
		{text: "● ", style: dotSt},
		{text: label, style: lblSt},
	}
	hdrPlain := "● " + label
	if (!m.ecoLoaded || m.showTimestamps) && !item.CreatedAt.IsZero() {
		ts := "  " + item.CreatedAt.Format("15:04")
		hdrRuns = append(hdrRuns, styledSpan{text: ts, style: mutedSt})
		hdrPlain += ts
	}
	if !item.Finished && m.turnActive {
		tag := "  " + m.spinnerGlyph() + " streaming"
		hdrRuns = append(hdrRuns, styledSpan{text: tag, style: th.InfoStyle()})
		hdrPlain += tag
	}

	rows := []transcriptRow{{
		itemIdx:   idx,
		itemID:    key,
		prefix:    " ",
		prefixW:   1,
		prefixSt:  baseSt,
		runs:      hdrRuns,
		plainText: hdrPlain,
	}}

	contentW := max(1, width-2)
	if item.Text == "" {
		if !item.Finished {
			rows = append(rows, transcriptRow{
				itemIdx:   idx,
				itemID:    key,
				prefix:    "  ",
				prefixW:   2,
				prefixSt:  baseSt,
				runs:      []styledSpan{{text: "▍", style: th.AccentStyle()}},
				plainText: "▍",
			})
		}
	} else {
		opts := md.RenderOpts{
			AgentOutput:      true,
			Streaming:        !item.Finished,
			ShowCodeLineNums: true,
		}
		codeBlocks := extractMarkdownCodeBlocks(item.Text)
		mdLines := m.mdCache.RenderLines(key, item.Text, contentW, th, opts)
		for i := range mdLines {
			ln := mdLines[i]
			codeText := ""
			if ln.CodeBlockNum > 0 && ln.CodeBlockNum <= len(codeBlocks) {
				codeText = codeBlocks[ln.CodeBlockNum-1]
			}
			rows = append(rows, transcriptRow{
				itemIdx:       idx,
				itemID:        key,
				prefix:        "  ",
				prefixW:       2,
				prefixSt:      baseSt,
				mdLine:        &ln,
				plainText:     ln.Text,
				codeBlockText: codeText,
			})
		}
	}
	rows = append(rows, spacerRow(idx, key, th))

	return cardLayout{
		valid:       true,
		width:       width,
		themeName:   th.Name,
		rows:        rows,
		totalHeight: len(rows),
	}
}

func (m *Model) buildThinkingCard(idx int, key string, item appport.TranscriptItem, width int, th theme.Theme) cardLayout {
	if m.depth.thinkingDisplay == "hidden" && !m.expandedItems[key] {
		return cardLayout{valid: true, width: width, themeName: th.Name, totalHeight: 0}
	}
	thinkMode := strings.ToLower(strings.TrimSpace(m.depth.thinkingDisplay))
	if thinkMode == "" {
		thinkMode = "stream_collapse"
	}
	expanded, hasManual := m.expandedItems[key]
	if !hasManual {
		switch {
		case thinkMode == "expanded":
			expanded = true
		case thinkMode == "stream_collapse" && !item.Finished && m.turnActive:
			expanded = true
		}
	}
	railSt := tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(th.Surface0)
	hdrSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0).Bold(true)
	bodySt := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0).Italic(true)

	chevron := "▸ "
	if expanded {
		chevron = "▾ "
	}
	lineCount := countNonEmptyLines(item.Text)
	meta := fmt.Sprintf("(%d lines)", lineCount)
	if lineCount == 1 {
		meta = "(1 line)"
	}
	if dur := formatDurationMs(item.DurationMs); dur != "" {
		meta += " · " + dur
	}
	if !item.Finished && m.turnActive {
		meta = m.spinnerGlyph() + " reasoning…"
	}
	preview := ""
	if !expanded {
		if first := firstLinePreview(item.Text, max(12, width-28)); first != "" {
			preview = "  " + first
		}
	}

	hdrRuns := []styledSpan{
		{text: chevron + "Thinking ", style: hdrSt},
		{text: meta, style: th.MutedStyle()},
	}
	hdrPlain := chevron + "Thinking " + meta
	if preview != "" {
		hdrRuns = append(hdrRuns, styledSpan{text: preview, style: bodySt})
		hdrPlain += preview
	}

	rows := []transcriptRow{{
		itemIdx:    idx,
		itemID:     key,
		prefix:     "┆ ",
		prefixW:    2,
		prefixSt:   railSt,
		runs:       hdrRuns,
		plainText:  hdrPlain,
		toggleCard: true,
	}}

	if expanded && strings.TrimSpace(item.Text) != "" {
		contentW := max(1, width-3)
		wrapped := render.WrapText(item.Text, contentW)
		if !hasManual && !item.Finished && m.turnActive && thinkMode == "stream_collapse" && len(wrapped) > thinkingStreamPreviewLines {
			hiddenCount := len(wrapped) - thinkingStreamPreviewLines
			rows = append(rows, transcriptRow{
				itemIdx:   idx,
				itemID:    key,
				prefix:    "┆ ",
				prefixW:   2,
				prefixSt:  railSt,
				runs:      []styledSpan{{text: fmt.Sprintf("… +%d earlier lines", hiddenCount), style: th.MutedStyle()}},
				plainText: fmt.Sprintf("… +%d earlier lines", hiddenCount),
			})
			wrapped = wrapped[hiddenCount:]
		}
		for _, ln := range wrapped {
			rows = append(rows, transcriptRow{
				itemIdx:   idx,
				itemID:    key,
				prefix:    "┆ ",
				prefixW:   2,
				prefixSt:  railSt,
				runs:      []styledSpan{{text: ln, style: bodySt}},
				plainText: ln,
			})
		}
	}
	rows = append(rows, spacerRow(idx, key, th))

	return cardLayout{
		valid:       true,
		width:       width,
		themeName:   th.Name,
		rows:        rows,
		totalHeight: len(rows),
	}
}

func (m *Model) buildToolCard(idx int, key string, item appport.TranscriptItem, width int, th theme.Theme) cardLayout {
	if gStart, gEnd, grouped := m.exploratoryGroupRunAt(idx); grouped {
		gKey := explorationGroupKey(gStart, m.items[gStart])
		if !m.expandedItems[gKey] {
			if idx > gStart {
				return cardLayout{valid: true, width: width, themeName: th.Name, totalHeight: 0}
			}
			count := gEnd - gStart + 1
			var totalMs int64
			anyRunning := false
			for i := gStart; i <= gEnd; i++ {
				totalMs += m.items[i].DurationMs
				if isToolRunning(m.items[i]) {
					anyRunning = true
				}
			}
			lbl := fmt.Sprintf("▸ Explored %d files/searches", count)
			railCol := th.Success
			if anyRunning {
				lbl = fmt.Sprintf("%s Exploring %d files/searches…", m.spinnerGlyph(), count)
				railCol = th.Info
			}
			if dur := formatDurationMs(totalMs); dur != "" {
				lbl += " · " + dur
			}
			row := transcriptRow{
				itemIdx:    gStart,
				itemID:     gKey,
				prefix:     "▎ ",
				prefixW:    2,
				prefixSt:   tcell.StyleDefault.Foreground(railCol).Background(th.Surface0),
				runs:       []styledSpan{{text: lbl, style: th.MutedStyle()}},
				plainText:  lbl,
				toggleCard: true,
			}
			return cardLayout{valid: true, width: width, themeName: th.Name, rows: []transcriptRow{row}, totalHeight: 1}
		}
	}

	running := isToolRunning(item)
	stopped := isToolStopped(item)
	failed := isToolFailed(item)
	expanded := m.expandedItems[key]

	bg := th.Surface0
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)

	statusCol := th.Success
	statusGlyph := "✓"
	if running {
		statusCol = th.Info
		statusGlyph = m.spinnerGlyph()
	} else if stopped {
		statusCol = th.TextMuted
		statusGlyph = "○"
	} else if failed {
		statusCol = th.Error
		statusGlyph = "✗"
	}

	railSt := tcell.StyleDefault.Foreground(statusCol).Background(bg).Bold(true)
	glyphSt := tcell.StyleDefault.Foreground(statusCol).Background(bg).Bold(true)
	nameSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg).Bold(true)
	sumSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	tagSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)

	toolName := strings.TrimSpace(item.ToolName)
	if toolName == "" {
		toolName = strings.TrimSpace(item.Title)
	}
	if toolName == "" {
		toolName = "tool"
	}

	summary := strings.TrimSpace(item.Summary)
	if summary == "" && item.Title != "" && item.Title != toolName {
		summary = strings.TrimSpace(item.Title)
	}
	if summary == "" && item.Text != "" {
		summary = firstLinePreview(item.Text, max(16, width-len(toolName)-14))
	}

	baseSum, addedStat, removedStat := splitToolDiffStats(summary)
	if baseSum != "" && strings.Contains(baseSum, "/") && !strings.ContainsRune(baseSum, ' ') {
		avail := max(12, width-render.MeasureWidth(toolName)-18)
		baseSum = fitMiddlePath(baseSum, avail)
	}

	detail := item.Detail
	if detail == "" {
		detail = item.Text
	}
	showArgs := m.showToolArgs && strings.TrimSpace(item.Args) != ""
	hasDetail := strings.TrimSpace(detail) != "" || showArgs
	isDiff := strings.TrimSpace(detail) != "" && isUnifiedDiff(detail)

	chevron := ""
	if hasDetail {
		if expanded {
			chevron = "▾ "
		} else {
			chevron = "▸ "
		}
	}

	hdrRuns := []styledSpan{
		{text: statusGlyph + " ", style: glyphSt},
		{text: toolName, style: nameSt},
	}
	hdrPlain := statusGlyph + " " + toolName
	if baseSum != "" {
		hdrRuns = append(hdrRuns, styledSpan{text: "  " + baseSum, style: sumSt})
		hdrPlain += "  " + baseSum
	}
	hdrRuns, hdrPlain = appendDiffStatSpans(hdrRuns, hdrPlain, addedStat, removedStat, th, bg)
	if dur := m.itemElapsedLabel(item); dur != "" {
		hdrRuns = append(hdrRuns, styledSpan{text: "  " + dur, style: tagSt})
		hdrPlain += "  " + dur
	}
	if chevron != "" {
		hint := "  " + chevron
		if isDiff && !expanded {
			hint += "diff"
		}
		hdrRuns = append(hdrRuns, styledSpan{text: hint, style: tagSt})
		hdrPlain += hint
	}

	openPath := extractToolFilePath(summary, detail)
	rows := []transcriptRow{{
		itemIdx:    idx,
		itemID:     key,
		prefix:     "▎ ",
		prefixW:    2,
		prefixSt:   railSt,
		fill:       true,
		fillSt:     fillSt,
		runs:       hdrRuns,
		plainText:  hdrPlain,
		toggleCard: true,
		openPath:   openPath,
	}}

	cl := cardLayout{
		valid:     true,
		width:     width,
		themeName: th.Name,
		rows:      rows,
	}

	if expanded && hasDetail {
		detailRail := tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(th.Surface0)
		if showArgs {
			argLine := "args: " + compactToolArgs(item.Args, max(24, width-12))
			cl.rows = append(cl.rows, transcriptRow{
				itemIdx:   idx,
				itemID:    key,
				prefix:    "│ ",
				prefixW:   2,
				prefixSt:  detailRail,
				runs:      []styledSpan{{text: argLine, style: th.MutedStyle()}},
				plainText: argLine,
			})
		}
		if strings.TrimSpace(detail) != "" {
			if isDiff {
				dv := m.getOrBuildToolDiff(key, openPath, detail)
				diffRows := dv.RowCount()
				shown := min(diffRows, maxInlineDiffRows)
				cl.diffView = dv
				cl.diffStartRow = len(cl.rows)
				cl.diffHeight = shown
				if diffRows > shown {
					more := fmt.Sprintf("… +%d more diff lines", diffRows-shown)
					cl.tailRows = append(cl.tailRows, transcriptRow{
						itemIdx:   idx,
						itemID:    key,
						prefix:    "│ ",
						prefixW:   2,
						prefixSt:  tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0),
						runs:      []styledSpan{{text: more, style: th.MutedStyle()}},
						plainText: more,
					})
				}
			} else {
				detailW := max(1, width-3)
				detailSt := th.SecondaryStyle()
				wrapped := render.WrapText(detail, detailW)
				limit := min(len(wrapped), maxInlineDetailRows)
				for _, ln := range wrapped[:limit] {
					cl.rows = append(cl.rows, transcriptRow{
						itemIdx:   idx,
						itemID:    key,
						prefix:    "│ ",
						prefixW:   2,
						prefixSt:  detailRail,
						runs:      []styledSpan{{text: ln, style: detailSt}},
						plainText: ln,
					})
				}
				if len(wrapped) > limit {
					more := fmt.Sprintf("… +%d more lines", len(wrapped)-limit)
					cl.rows = append(cl.rows, transcriptRow{
						itemIdx:   idx,
						itemID:    key,
						prefix:    "│ ",
						prefixW:   2,
						prefixSt:  detailRail,
						runs:      []styledSpan{{text: more, style: th.MutedStyle()}},
						plainText: more,
					})
				}
			}
		}
	}

	cl.tailRows = append(cl.tailRows, spacerRow(idx, key, th))
	cl.totalHeight = len(cl.rows) + cl.diffHeight + len(cl.tailRows)
	return cl
}

func (m *Model) buildBannerCard(idx int, key string, item appport.TranscriptItem, width int, th theme.Theme, isErr bool) cardLayout {
	bg := th.Surface0
	accent := th.Info
	icon := "ℹ "
	label := "System"
	if isErr {
		accent = th.Error
		icon = "✗ "
		label = "Error"
	}
	if item.Title != "" {
		label = item.Title
	}
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	railSt := tcell.StyleDefault.Foreground(accent).Background(bg).Bold(true)
	textSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	if isErr {
		textSt = tcell.StyleDefault.Foreground(th.Error).Background(bg)
	}

	contentW := max(1, width-3)
	text := strings.TrimSpace(item.Text)
	if text == "" {
		text = strings.TrimSpace(item.Summary)
	}
	wrapped := render.WrapText(text, contentW)

	rows := make([]transcriptRow, 0, len(wrapped)+2)
	rows = append(rows, transcriptRow{
		itemIdx:   idx,
		itemID:    key,
		prefix:    "▎ ",
		prefixW:   2,
		prefixSt:  railSt,
		fill:      true,
		fillSt:    fillSt,
		runs:      []styledSpan{{text: icon + label, style: railSt}},
		plainText: icon + label,
	})
	for _, ln := range wrapped {
		rows = append(rows, transcriptRow{
			itemIdx:   idx,
			itemID:    key,
			prefix:    "▎ ",
			prefixW:   2,
			prefixSt:  railSt,
			fill:      true,
			fillSt:    fillSt,
			runs:      []styledSpan{{text: ln, style: textSt}},
			plainText: ln,
		})
	}
	rows = append(rows, spacerRow(idx, key, th))

	return cardLayout{
		valid:       true,
		width:       width,
		themeName:   th.Name,
		rows:        rows,
		totalHeight: len(rows),
	}
}

func spacerRow(idx int, key string, th theme.Theme) transcriptRow {
	return transcriptRow{
		itemIdx:  idx,
		itemID:   key,
		prefixSt: th.BaseStyle(),
	}
}

func (m *Model) getOrBuildToolDiff(key, path, diffText string) *kit.DiffView {
	if dv, ok := m.toolDiffs[key]; ok {
		dv.SetUnifiedDiff(path, diffText)
		return dv
	}
	dv := kit.NewDiffView("agent-tool-diff:" + key)
	dv.Mode = kit.DiffModeUnified
	dv.ShowLineNumbers = true
	dv.ShowScrollbar = false
	dv.SetUnifiedDiff(path, diffText)
	m.toolDiffs[key] = dv
	return dv
}

func isUnifiedDiff(text string) bool {
	if text == "" {
		return false
	}
	hasMinus := false
	hasPlus := false
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, "diff --git ") || strings.HasPrefix(ln, "@@ ") {
			return true
		}
		if strings.HasPrefix(ln, "--- ") {
			hasMinus = true
		}
		if strings.HasPrefix(ln, "+++ ") {
			hasPlus = true
		}
		if hasMinus && hasPlus {
			return true
		}
	}
	return false
}

func extractToolFilePath(summary, detail string) string {
	for _, ln := range strings.Split(detail, "\n") {
		if strings.HasPrefix(ln, "+++ ") {
			p := strings.TrimSpace(strings.TrimPrefix(ln, "+++ "))
			if idx := strings.IndexByte(p, '\t'); idx >= 0 {
				p = p[:idx]
			}
			p = strings.TrimPrefix(p, "b/")
			if p != "" && p != "/dev/null" {
				return p
			}
		}
	}
	for _, tok := range strings.Fields(summary) {
		clean := strings.Trim(tok, "`'\"(),:;")
		if strings.Contains(clean, "/") && !strings.HasPrefix(clean, "http") {
			return clean
		}
	}
	return ""
}

// extractMarkdownCodeBlocks extracts fenced code block bodies in document order
// matching internal/tui/md's 1-based CodeBlockNum sequence.
func extractMarkdownCodeBlocks(src string) []string {
	if !strings.Contains(src, "```") && !strings.Contains(src, "~~~") {
		return nil
	}
	norm := strings.ReplaceAll(src, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	var blocks []string
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	var cur []string
	for _, raw := range lines {
		trimmed := strings.TrimLeft(raw, " \t")
		if !inFence {
			if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
				ch := trimmed[0]
				cnt := 0
				for cnt < len(trimmed) && trimmed[cnt] == ch {
					cnt++
				}
				if cnt >= 3 {
					inFence = true
					fenceChar = ch
					fenceLen = cnt
					cur = cur[:0]
					continue
				}
			}
			continue
		}
		if len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
			cnt := 0
			for cnt < len(trimmed) && trimmed[cnt] == fenceChar {
				cnt++
			}
			if cnt >= fenceLen && strings.TrimSpace(trimmed[cnt:]) == "" {
				blocks = append(blocks, strings.Join(cur, "\n"))
				inFence = false
				continue
			}
		}
		cur = append(cur, raw)
	}
	if inFence {
		blocks = append(blocks, strings.Join(cur, "\n"))
	}
	return blocks
}

func countNonEmptyLines(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	trimmed := strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	return strings.Count(trimmed, "\n") + 1
}

func firstLinePreview(text string, maxW int) string {
	for _, ln := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(ln)
		if t != "" {
			return render.Truncate(t, maxW)
		}
	}
	return ""
}
