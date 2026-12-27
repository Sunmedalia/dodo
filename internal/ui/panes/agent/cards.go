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
	targetID      string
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
	valid           bool
	width           int
	themeName       string
	rows            []transcriptRow
	diffView        *kit.DiffView
	diffStartRow    int
	diffHeight      int
	diffSearchLines []string
	tailRows        []transcriptRow
	totalHeight     int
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
	bg := th.Surface1
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	bodySt := fillSt.Bold(true)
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

	var rows []transcriptRow
	if idx > 0 {
		divChar := "─"
		if m.lastASCII {
			divChar = "-"
		}
		div := strings.Repeat(divChar, max(1, width-2))
		rows = append(rows, transcriptRow{
			itemIdx:  idx,
			itemID:   key,
			prefix:   " ",
			prefixW:  1,
			prefixSt: th.BaseStyle(),
			runs:     []styledSpan{{text: div, style: tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)}},
		})
	}
	rows = append(rows, transcriptRow{
		itemIdx:   idx,
		itemID:    key,
		prefix:    "▎ ",
		prefixW:   2,
		prefixSt:  railSt,
		fill:      true,
		fillSt:    fillSt,
		runs:      hdrRuns,
		plainText: hdrPlain,
	})

	for _, line := range render.WrapText(item.Text, contentW) {
		rows = append(rows, transcriptRow{
			itemIdx:   idx,
			itemID:    key,
			prefix:    "▎ ",
			prefixW:   2,
			prefixSt:  softRailSt,
			fill:      true,
			fillSt:    fillSt,
			runs:      []styledSpan{{text: line, style: bodySt}},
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
	streaming := !item.Finished && m.turnActive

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
	if streaming {
		tag := "  " + m.spinnerGlyph() + " streaming"
		hdrRuns = append(hdrRuns, styledSpan{text: tag, style: th.InfoStyle()})
		hdrPlain += tag
	}

	rows := []transcriptRow{{
		itemIdx:   idx,
		itemID:    key,
		targetID:  "msg:" + key,
		prefix:    " ",
		prefixW:   1,
		prefixSt:  baseSt,
		runs:      hdrRuns,
		plainText: hdrPlain,
	}}

	contentW := max(1, width-2)
	if item.Text == "" {
		if streaming {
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
			Streaming:        streaming,
			ShowCodeLineNums: true,
		}
		var codeBlocks []string
		if !streaming {
			codeBlocks = extractMarkdownCodeBlocks(item.Text)
		}
		mdLines := m.mdCache.RenderLines(key, item.Text, contentW, th, opts)
		for i := range mdLines {
			ln := mdLines[i]
			codeText := ""
			rowTarget := ""
			if !streaming && ln.CodeBlockNum > 0 && ln.CodeBlockNum <= len(codeBlocks) {
				codeText = codeBlocks[ln.CodeBlockNum-1]
				rowTarget = fmt.Sprintf("code:%s:%d", key, ln.CodeBlockNum-1)
			}
			rows = append(rows, transcriptRow{
				itemIdx:       idx,
				itemID:        key,
				targetID:      rowTarget,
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
	if m.isBridgedInsideCollapsedGroup(idx) {
		return cardLayout{valid: true, width: width, themeName: th.Name, totalHeight: 0}
	}
	thinkMode := m.effectiveThinkingDisplay()
	if thinkMode == "hidden" && !m.expandedItems[key] {
		return cardLayout{valid: true, width: width, themeName: th.Name, totalHeight: 0}
	}
	_, hasManual := m.expandedItems[key]
	expanded := m.isThinkingExpanded(idx, item)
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
	if dur := m.itemElapsedLabel(item); dur != "" {
		meta += " · " + dur
	}
	if !item.Finished && m.turnActive {
		meta = m.spinnerGlyph() + " reasoning…"
		if dur := m.itemElapsedLabel(item); dur != "" {
			meta += " · " + dur
		}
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
		targetID:   key,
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
	gStart, gEnd, grouped := m.exploratoryGroupRunAt(idx)
	var groupHeaderRows []transcriptRow
	inExpandedGroup := false
	isLastInGroup := false
	if grouped {
		gKey := explorationGroupKey(gStart, m.items[gStart])
		stats := m.explorationGroupStats(gStart, gEnd)
		counts := formatExplorationCounts(stats.reads, stats.searches, stats.checks)
		if counts == "" {
			counts = fmt.Sprintf("%d items", stats.explores)
		}
		railCol := th.Success
		if stats.running > 0 {
			railCol = th.Info
		}
		durPart := ""
		if dur := formatDurationMs(stats.totalMs); dur != "" {
			durPart = " · " + dur
		}
		if !m.expandedItems[gKey] {
			if idx > gStart {
				return cardLayout{valid: true, width: width, themeName: th.Name, totalHeight: 0}
			}
			lbl := "▸ Explored " + counts + durPart
			if stats.running > 0 {
				lbl = m.spinnerGlyph() + " Exploring " + counts + "…" + durPart
			}
			rows := []transcriptRow{{
				itemIdx:    gStart,
				itemID:     gKey,
				targetID:   gKey,
				prefix:     "▎ ",
				prefixW:    2,
				prefixSt:   tcell.StyleDefault.Foreground(railCol).Background(th.Surface0),
				runs:       []styledSpan{{text: lbl, style: th.MutedStyle()}},
				plainText:  lbl,
				toggleCard: true,
			}}
			subConn := "  ⎿ "
			if m.lastASCII {
				subConn = "  `- "
			}
			for _, at := range stats.activeTitles {
				txt := subConn + render.Truncate(at, max(12, width-6))
				rows = append(rows, transcriptRow{
					itemIdx:   gStart,
					itemID:    gKey,
					prefix:    "▎ ",
					prefixW:   2,
					prefixSt:  tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0),
					runs:      []styledSpan{{text: txt, style: th.MutedStyle()}},
					plainText: txt,
				})
			}
			rows = append(rows, spacerRow(gStart, gKey, th))
			return cardLayout{valid: true, width: width, themeName: th.Name, rows: rows, totalHeight: len(rows)}
		}

		// Expanded exploration group: keep clickable header at gStart so user can re-collapse.
		inExpandedGroup = true
		isLastInGroup = idx == gEnd
		if idx == gStart {
			lbl := "▾ Explored " + counts + durPart
			if stats.running > 0 {
				lbl = "▾ Exploring " + counts + "…" + durPart
			}
			groupHeaderRows = append(groupHeaderRows, transcriptRow{
				itemIdx:    gStart,
				itemID:     gKey,
				targetID:   gKey,
				prefix:     "▎ ",
				prefixW:    2,
				prefixSt:   tcell.StyleDefault.Foreground(railCol).Background(th.Surface0),
				runs:       []styledSpan{{text: lbl, style: th.MutedStyle()}},
				plainText:  lbl,
				toggleCard: true,
			})
		}
	}

	running := isToolRunning(item)
	stopped := isToolStopped(item)
	failed := isToolFailed(item)
	expanded, hasManual := m.isToolExpanded(idx, item)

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
	verbSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg).Bold(true)
	targetSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	if !th.NoColor && th.InlineCodeFG.Valid() && th.InlineCodeFG != tcell.ColorDefault {
		targetSt = tcell.StyleDefault.Foreground(th.InlineCodeFG).Background(bg)
	}
	tagSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)

	title := strings.TrimSpace(item.Title)
	toolName := strings.TrimSpace(item.ToolName)
	summary := strings.TrimSpace(item.Summary)
	if title == "" {
		if toolName != "" && summary != "" && !strings.EqualFold(toolName, summary) {
			title = toolName + " " + summary
		} else if toolName != "" {
			title = toolName
		} else if summary != "" {
			title = summary
		} else {
			title = "tool"
		}
	}

	baseTitle, addedStat, removedStat := splitToolDiffStats(title)
	if addedStat == "" && summary != "" {
		_, a2, r2 := splitToolDiffStats(summary)
		addedStat, removedStat = a2, r2
	}

	detail := item.Detail
	if detail == "" {
		detail = item.Text
	}
	isDiff := strings.TrimSpace(detail) != "" && (item.IsDiff || isUnifiedDiff(detail))
	showArgs := m.showToolArgs && strings.TrimSpace(item.Args) != "" && (!running || hasManual)
	var formattedArgs []formattedToolArgRow
	if expanded && showArgs {
		formattedArgs = formatToolArgsFiltered(item.ToolName, item.Args, isDiff, max(8, width-4), th)
	}
	hasDetail := strings.TrimSpace(detail) != "" || (m.showToolArgs && strings.TrimSpace(item.Args) != "")

	chevron := ""
	if hasDetail {
		if expanded {
			chevron = "▾ "
		} else {
			chevron = "▸ "
		}
	}

	hdrPrefix := "▎ "
	hdrPrefixW := 2
	hdrPrefixSt := railSt
	if inExpandedGroup {
		hdrPrefix = "  │ "
		if isLastInGroup && (!expanded || !hasDetail) {
			hdrPrefix = "  ╰ "
		}
		if m.lastASCII {
			hdrPrefix = "  | "
			if isLastInGroup && (!expanded || !hasDetail) {
				hdrPrefix = "  `- "
			}
		}
		hdrPrefixW = render.MeasureWidth(hdrPrefix)
		hdrPrefixSt = tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(bg)
	}

	hdrRuns := []styledSpan{{text: statusGlyph + " ", style: glyphSt}}
	hdrPlain := statusGlyph + " "

	availTitle := max(12, width-hdrPrefixW-16)
	if verb, target, ok := strings.Cut(baseTitle, " "); ok && target != "" {
		verbW := render.MeasureWidth(verb) + 1
		fittedTarget := fitMiddlePath(target, max(8, availTitle-verbW))
		hdrRuns = append(hdrRuns,
			styledSpan{text: verb + " ", style: verbSt},
			styledSpan{text: fittedTarget, style: targetSt},
		)
		hdrPlain += verb + " " + fittedTarget
	} else {
		fitted := render.Truncate(baseTitle, availTitle)
		hdrRuns = append(hdrRuns, styledSpan{text: fitted, style: verbSt})
		hdrPlain += fitted
	}

	hdrRuns, hdrPlain = appendDiffStatSpans(hdrRuns, hdrPlain, addedStat, removedStat, th, bg)

	inlineSummaryShown := false
	if summary != "" && !strings.EqualFold(summary, baseTitle) && !strings.EqualFold(summary, title) &&
		isExploratoryTool(item) && render.MeasureWidth(summary) <= 28 {
		sep := " · "
		if m.lastASCII {
			sep = " . "
		}
		hdrRuns = append(hdrRuns, styledSpan{text: sep + summary, style: tagSt})
		hdrPlain += sep + summary
		inlineSummaryShown = true
	}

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

	openPath := extractToolFilePath(title, summary, detail)
	rows := append(groupHeaderRows, transcriptRow{
		itemIdx:    idx,
		itemID:     key,
		targetID:   key,
		prefix:     hdrPrefix,
		prefixW:    hdrPrefixW,
		prefixSt:   hdrPrefixSt,
		fill:       true,
		fillSt:     fillSt,
		runs:       hdrRuns,
		plainText:  hdrPlain,
		toggleCard: true,
		openPath:   openPath,
	})

	if !expanded && summary != "" && !inlineSummaryShown &&
		!strings.EqualFold(summary, baseTitle) && !strings.EqualFold(summary, title) {
		conn := "  ⎿ "
		if m.lastASCII {
			conn = "  `- "
		}
		sumLine := render.Truncate(summary, max(8, width-hdrPrefixW-render.MeasureWidth(conn)))
		rows = append(rows, transcriptRow{
			itemIdx:   idx,
			itemID:    key,
			prefix:    conn,
			prefixW:   render.MeasureWidth(conn),
			prefixSt:  tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(bg),
			runs:      []styledSpan{{text: sumLine, style: tagSt}},
			plainText: sumLine,
		})
	}

	cl := cardLayout{
		valid:     true,
		width:     width,
		themeName: th.Name,
		rows:      rows,
	}

	if expanded && hasDetail {
		detailRail := tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(th.Surface0)
		detailPrefix := "│ "
		if inExpandedGroup {
			detailPrefix = "  │ "
			if m.lastASCII {
				detailPrefix = "  | "
			}
		} else if m.lastASCII {
			detailPrefix = "| "
		}
		detailPrefixW := render.MeasureWidth(detailPrefix)
		for _, ar := range formattedArgs {
			cl.rows = append(cl.rows, transcriptRow{
				itemIdx:   idx,
				itemID:    key,
				prefix:    detailPrefix,
				prefixW:   detailPrefixW,
				prefixSt:  detailRail,
				runs:      ar.runs,
				plainText: ar.plain,
			})
		}
		if strings.TrimSpace(detail) != "" {
			if isDiff {
				dv := m.getOrBuildToolDiff(key, openPath, detail)
				diffAvailW := max(1, width-2)
				wrappedDiff := wrappedUnifiedDiffLines(detail, diffAvailW, dv.ShowLineNumbers)
				diffRows := len(wrappedDiff)
				if diffRows == 0 {
					diffRows = dv.RowCount()
				}
				shown := min(diffRows, maxInlineDiffRows)
				cl.diffView = dv
				cl.diffStartRow = len(cl.rows)
				cl.diffHeight = shown
				if len(wrappedDiff) >= shown {
					cl.diffSearchLines = wrappedDiff[:shown]
				}
				if diffRows > shown {
					more := fmt.Sprintf("… +%d more diff lines", diffRows-shown)
					cl.tailRows = append(cl.tailRows, transcriptRow{
						itemIdx:   idx,
						itemID:    key,
						prefix:    detailPrefix,
						prefixW:   detailPrefixW,
						prefixSt:  tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0),
						runs:      []styledSpan{{text: more, style: th.MutedStyle()}},
						plainText: more,
					})
				}
			} else {
				detailW := max(1, width-detailPrefixW-1)
				detailSt := th.SecondaryStyle()
				if failed {
					detailSt = th.BaseStyle()
				}
				rawLines := strings.Split(strings.ReplaceAll(strings.TrimSpace(detail), "\r\n", "\n"), "\n")
				// Live running tool keeps a compact 6-line tail window unless manually expanded.
				if running && !hasManual && len(rawLines) > thinkingStreamPreviewLines {
					hidden := len(rawLines) - thinkingStreamPreviewLines
					notice := fmt.Sprintf("… +%d earlier lines", hidden)
					cl.rows = append(cl.rows, transcriptRow{
						itemIdx:   idx,
						itemID:    key,
						prefix:    detailPrefix,
						prefixW:   detailPrefixW,
						prefixSt:  detailRail,
						runs:      []styledSpan{{text: notice, style: th.MutedStyle()}},
						plainText: notice,
					})
					rawLines = rawLines[hidden:]
				}
				omitted := 0
				if len(rawLines) > toolDetailMaxPreviewLines {
					omitted = len(rawLines) - toolDetailHeadLines - toolDetailTailLines
					trimmed := make([]string, 0, toolDetailHeadLines+1+toolDetailTailLines)
					trimmed = append(trimmed, rawLines[:toolDetailHeadLines]...)
					trimmed = append(trimmed, fmt.Sprintf("… +%d more lines (press y in browse mode to copy full output)", omitted))
					trimmed = append(trimmed, rawLines[len(rawLines)-toolDetailTailLines:]...)
					rawLines = trimmed
				}
				for rIdx, raw := range rawLines {
					if omitted > 0 && rIdx == toolDetailHeadLines {
						cl.rows = append(cl.rows, transcriptRow{
							itemIdx:   idx,
							itemID:    key,
							prefix:    detailPrefix,
							prefixW:   detailPrefixW,
							prefixSt:  detailRail,
							runs:      []styledSpan{{text: render.Truncate(raw, detailW), style: th.MutedStyle()}},
							plainText: raw,
						})
						continue
					}
					for _, ln := range render.WrapText(raw, detailW) {
						cl.rows = append(cl.rows, transcriptRow{
							itemIdx:   idx,
							itemID:    key,
							prefix:    detailPrefix,
							prefixW:   detailPrefixW,
							prefixSt:  detailRail,
							runs:      []styledSpan{{text: ln, style: detailSt}},
							plainText: ln,
						})
					}
				}
			}
		}
	}

	if !inExpandedGroup || isLastInGroup {
		cl.tailRows = append(cl.tailRows, spacerRow(idx, key, th))
	}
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
		dv.WrapLines = true
		dv.SetUnifiedDiff(path, diffText)
		return dv
	}
	dv := kit.NewDiffView("agent-tool-diff:" + key)
	dv.Mode = kit.DiffModeUnified
	dv.ShowLineNumbers = true
	dv.ShowScrollbar = false
	dv.WrapLines = true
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

func extractToolFilePath(title, summary, detail string) string {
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
	for _, src := range []string{title, summary} {
		for _, tok := range strings.Fields(src) {
			clean := strings.Trim(tok, "`'\"(),:;")
			if clean == "" || strings.HasPrefix(clean, "http://") || strings.HasPrefix(clean, "https://") || strings.HasPrefix(clean, "-") {
				continue
			}
			if strings.Contains(clean, "/") {
				return clean
			}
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
