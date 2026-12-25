package tui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (c *agentController) arrow(collapsed bool) string {
	a := c.a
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

var (
	toolDiffStatRe = regexp.MustCompile(`^(.*?)\s+\(?(\+\d+)\s+([−-]\d+)\)?\s*$`)
	diffHunkHdrRe  = regexp.MustCompile(`^@@\s+-(\d+)(?:,(\d+))?\s+\+(\d+)(?:,(\d+))?\s+@@`)
)

func formatDurationShort(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	d := time.Duration(ms) * time.Millisecond
	if d < time.Minute {
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

func formatItemDuration(it core.TranscriptItem, ascii bool) string {
	ms := it.DurationMs
	if it.ToolStatus == "running" || (it.Kind == core.ItemThinking && !it.Finished && !it.CreatedAt.IsZero()) {
		ms = time.Since(it.CreatedAt).Milliseconds()
	}
	short := formatDurationShort(ms)
	if short == "" {
		return ""
	}
	sep := " · "
	if ascii {
		sep = " | "
	}
	return sep + short
}

func fitMiddlePath(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	if displayWidth(s) <= maxW {
		return s
	}
	ell := "…"
	if ascii {
		ell = "..."
	}
	// Preserve first directory segment and filename when s is a slash path without spaces.
	if strings.Contains(s, "/") && !strings.ContainsRune(s, ' ') {
		parts := strings.Split(s, "/")
		if len(parts) >= 2 {
			base := parts[len(parts)-1]
			first := parts[0]
			if first == "" && len(parts) >= 3 {
				first = "/" + parts[1]
			}
			mid := ell + "/"
			cand := first + "/" + mid + base
			if displayWidth(cand) <= maxW {
				return cand
			}
			// Try without leading segment if needed: …/basename
			cand2 := mid + base
			if displayWidth(cand2) <= maxW {
				return cand2
			}
			// Keep only the tail of base so the file extension stays visible with one leading ellipsis.
			ellW := displayWidth(ell)
			if maxW > ellW+2 {
				return ell + tailByDisplayWidth(base, maxW-ellW)
			}
		}
	}
	return fitLabelASCII(s, maxW, ascii)
}

func tailByDisplayWidth(s string, maxW int) string {
	if maxW <= 0 || displayWidth(s) <= maxW {
		return s
	}
	runes := []rune(s)
	w := 0
	start := len(runes)
	for start > 0 {
		rw := displayWidth(string(runes[start-1]))
		if w+rw > maxW {
			break
		}
		w += rw
		start--
	}
	return string(runes[start:])
}

func (c *agentController) renderLiveItemHeader(it core.TranscriptItem, w int, dur string) renderedLine {
	switch it.Kind {
	case core.ItemThinking:
		return c.renderThinkingHeaderLine(it, w, dur)
	case core.ItemToolCall:
		return c.renderToolItemHeaderLine(it, w, dur)
	default:
		return renderedLine{}
	}
}

func (c *agentController) processDimStyle() tcell.Style {
	a := c.a
	if a.palette.NoColor {
		return a.styles.Base.Dim(true)
	}
	return a.styles.Base.Foreground(a.palette.Disabled).Dim(true)
}

func (c *agentController) renderThinkingHeaderLine(it core.TranscriptItem, w int, dur string) renderedLine {
	a := c.a
	dimSt := c.processDimStyle()
	if !it.Finished {
		spin := spinnerGlyph(a.animFrame, a.ascii)
		text := fitLabelASCII("  "+spin+" Thinking"+dur, w, a.ascii)
		return newRunsLine(dimSt, false,
			styledRun{text: "  " + spin + " ", style: a.styles.Muted},
			styledRun{text: fitLabelASCII("Thinking"+dur, max(1, w-4), a.ascii), style: dimSt},
		).withText(text)
	}
	ms := it.DurationMs
	durShort := formatDurationShort(ms)
	baseLabel := "Thought"
	if durShort != "" {
		baseLabel = "Thought for " + durShort
	}
	var header string
	if it.Collapsed {
		dot := "  ◌ "
		if a.ascii {
			dot = "  ~ "
		}
		header = dot + baseLabel
		if sum := thinkingSummary(it.Text); sum != "" {
			sep := a.dotSep()
			rem := w - displayWidth(header) - displayWidth(sep)
			if rem >= 8 {
				header += sep + fitLabelASCII(sum, rem, a.ascii)
			}
		}
	} else {
		header = "  " + c.arrow(false) + " " + baseLabel
	}
	return renderedLine{text: fitLabelASCII(header, w, a.ascii), style: dimSt}
}

func (c *agentController) renderToolItemHeaderLine(it core.TranscriptItem, w int, dur string) renderedLine {
	a := c.a
	icon, st := "  ● ", a.styles.Success
	if a.ascii {
		icon = "  * "
	}
	switch it.ToolStatus {
	case "running":
		icon, st = "  "+spinnerGlyph(a.animFrame, a.ascii)+" ", a.styles.Accent
	case "failed":
		icon, st = "  ✗ ", a.styles.Danger
		if a.ascii {
			icon = "  ! "
		}
	case "stopped":
		icon, st = "  ○ ", a.styles.Muted
		if a.ascii {
			icon = "  o "
		}
	}
	title := it.Title
	if title == "" {
		title = it.ToolName
	}
	if displayWidth(dur) > w/2 {
		dur = ""
	}
	inlineSummary := ""
	if it.Collapsed && it.ToolStatus == "done" && exploration(it) && strings.TrimSpace(it.Summary) != "" && displayWidth(it.Summary) <= 36 {
		// Avoid duplicating counts already in Grep's title, e.g. "Grep foo (3 files)".
		if !(it.ToolName == "Grep" && strings.Contains(title, " file")) {
			inlineSummary = strings.TrimSpace(it.Summary)
		}
	}
	return c.renderToolHeaderLine(icon, title, inlineSummary, dur, w, st)
}

func (c *agentController) transcriptRows(it core.TranscriptItem, w int, thinkMode string, streaming bool) []renderedLine {
	a := c.a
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
		firstRail := "┃ ❯ "
		contRail := "┃   "
		if a.ascii {
			firstRail = "| > "
			contRail = "|   "
		}
		railW := displayWidth(firstRail)
		tsStr := ""
		if a.cfg.NativeAgent.UI.EffectiveShowTimestamps() && !it.CreatedAt.IsZero() && w >= 48 {
			tsStr = it.CreatedAt.Format("15:04")
		}
		tsW := displayWidth(tsStr)
		rowBG := a.styles.Raised
		railSt := rowBG.Foreground(a.palette.Accent).Bold(true)
		tsSt := rowBG.Foreground(a.palette.Disabled)
		bodySt := rowBG.Foreground(a.palette.FG).Bold(true)
		// Wrap only row 0 to leave room for the right-aligned timestamp;
		// continuation lines use the full transcript width.
		fullW := max(1, w-railW)
		firstW := fullW
		if tsStr != "" && fullW-tsW-2 >= 16 {
			firstW = fullW - tsW - 2
		} else {
			tsStr = ""
			tsW = 0
		}
		wrapped := wrapWordText(it.Text, fullW)
		if tsStr != "" && len(wrapped) > 0 && displayWidth(wrapped[0]) > firstW {
			var rewrapped []string
			for pIdx, para := range strings.Split(strings.ReplaceAll(it.Text, "\r\n", "\n"), "\n") {
				if pIdx == 0 {
					if para == "" {
						rewrapped = append(rewrapped, "")
						continue
					}
					for _, lineRuns := range wrapStyledRuns([]styledRun{{text: expandTabs(para, 2)}}, firstW, fullW) {
						var sb strings.Builder
						for _, rn := range lineRuns {
							sb.WriteString(rn.text)
						}
						rewrapped = append(rewrapped, sb.String())
					}
				} else {
					rewrapped = append(rewrapped, wrapWordText(para, fullW)...)
				}
			}
			wrapped = rewrapped
		}
		for idx, line := range wrapped {
			if idx == 0 {
				if tsStr != "" {
					gap := max(2, w-railW-displayWidth(line)-tsW)
					rows = append(rows, newRunsLine(rowBG, true,
						styledRun{text: firstRail, style: railSt},
						styledRun{text: line, style: bodySt},
						styledRun{text: strings.Repeat(" ", gap), style: rowBG},
						styledRun{text: tsStr, style: tsSt},
					))
				} else {
					rows = append(rows, newRunsLine(rowBG, true,
						styledRun{text: firstRail, style: railSt},
						styledRun{text: line, style: bodySt},
					))
				}
			} else {
				rows = append(rows, newRunsLine(rowBG, true,
					styledRun{text: contRail, style: railSt},
					styledRun{text: line, style: bodySt},
				))
			}
		}
	case core.ItemAssistant:
		rows = append(rows, a.renderMarkdown(it.Text, w, mdRenderOpts{
			AgentOutput:      true,
			Streaming:        streaming,
			ShowCodeLineNums: true,
		})...)
	case core.ItemThinking:
		rows = append(rows, c.renderThinkingRows(it, w, thinkMode, dur, nil)...)
	case core.ItemToolCall:
		rows = append(rows, c.renderToolItemHeaderLine(it, w, dur))
		if it.Collapsed {
			if it.ToolStatus != "done" || !exploration(it) || displayWidth(strings.TrimSpace(it.Summary)) > 36 {
				if sum := strings.TrimSpace(it.Summary); sum != "" {
					conn := "    ⎿ "
					if a.ascii {
						conn = "    `- "
					}
					sumSt := c.processDimStyle()
					if it.ToolStatus == "failed" {
						sumSt = a.styles.Danger
					}
					rows = append(rows, newRunsLine(a.styles.Base, false,
						styledRun{text: conn, style: a.styles.Border.Dim(true)},
						styledRun{text: fitLabelASCII(sum, max(4, w-displayWidth(conn)), a.ascii), style: sumSt},
					))
				}
			}
		} else {
			rows = append(rows, c.renderToolBodyRows(it, w)...)
		}
	case core.ItemSystem:
		pfx := "· "
		if a.ascii {
			pfx = "* "
		}
		wrap(it.Text, pfx, a.styles.Muted)
	case core.ItemError:
		pfx := "✗ "
		if a.ascii {
			pfx = "! "
		}
		for _, line := range wrapWordText(it.Text, max(1, w-displayWidth(pfx))) {
			rows = append(rows, newRunsLine(a.styles.Base, false,
				styledRun{text: pfx, style: a.styles.Danger.Bold(true)},
				styledRun{text: line, style: a.styles.Base}))
		}
	}
	return rows
}

func (c *agentController) renderThinkingRows(it core.TranscriptItem, w int, thinkMode, dur string, state *streamingThinkingState) []renderedLine {
	a := c.a
	bar := "    ┆ "
	if a.ascii {
		bar = "    | "
	}
	dimSt := c.processDimStyle()
	rows := []renderedLine{c.renderThinkingHeaderLine(it, w, dur)}
	if !it.Collapsed && strings.TrimSpace(it.Text) != "" {
		bodyLines := wrapThinkingIncremental(it.Text, max(1, w-displayWidth(bar)), state)
		// During live streaming in stream_collapse mode (unless manually expanded),
		// keep a compact 6-line tail window so long chains don't flood the viewport.
		if !it.Finished && !it.Manual && thinkMode == config.ThinkingDisplayStreamCollapse && len(bodyLines) > thinkingStreamPreviewLines {
			hiddenCount := len(bodyLines) - thinkingStreamPreviewLines
			ellipsis := "…"
			if a.ascii {
				ellipsis = "..."
			}
			rows = append(rows, newRunsLine(dimSt, false,
				styledRun{text: bar, style: a.styles.Border.Dim(true)},
				styledRun{text: fmt.Sprintf("%s +%d earlier lines", ellipsis, hiddenCount), style: dimSt},
			))
			bodyLines = bodyLines[hiddenCount:]
		}
		bodySt := dimSt.Italic(true)
		for _, bl := range bodyLines {
			rows = append(rows, newRunsLine(bodySt, false,
				styledRun{text: bar, style: a.styles.Border.Dim(true)},
				styledRun{text: bl, style: bodySt},
			))
		}
	}
	return rows
}

func (c *agentController) renderToolHeaderLine(prefix, title, inlineSummary, dur string, w int, st tcell.Style) renderedLine {
	a := c.a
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
	sumText := ""
	if inlineSummary != "" {
		cand := a.dotSep() + inlineSummary
		if displayWidth(prefix)+displayWidth(statText)+displayWidth(dur)+displayWidth(cand)+12 <= w {
			sumText = cand
		}
	}
	avail := max(1, w-displayWidth(prefix)-displayWidth(statText)-displayWidth(sumText)-displayWidth(dur))

	runs := []styledRun{{text: prefix, style: st}}
	isFailed := st.GetForeground() == a.palette.Danger && !a.palette.NoColor
	verbSt := a.styles.Muted
	if isFailed || (a.palette.NoColor && strings.Contains(prefix, "!")) {
		verbSt = a.styles.Base.Bold(true)
	}
	// Quiet muted verb for normal process rows; bold neutral verb on failures so errors stand out.
	if verb, target, ok := strings.Cut(baseTitle, " "); ok && target != "" && displayWidth(verb)+1 < avail {
		verbAvail := displayWidth(verb) + 1
		targetAvail := max(1, avail-verbAvail)
		fittedTarget := fitMiddlePath(target, targetAvail, a.ascii)
		targetSt := a.styles.Muted
		if !a.palette.NoColor {
			targetSt = a.styles.Base.Foreground(a.palette.InlineCodeFG)
		} else if isFailed {
			targetSt = a.styles.Base
		}
		runs = append(runs,
			styledRun{text: verb + " ", style: verbSt},
			styledRun{text: fittedTarget, style: targetSt},
		)
	} else {
		runs = append(runs, styledRun{text: fitLabelASCII(baseTitle, avail, a.ascii), style: verbSt})
	}
	if addedStat != "" {
		runs = append(runs,
			styledRun{text: "  " + addedStat, style: a.styles.Success.Bold(true)},
			styledRun{text: " " + removedStat, style: a.styles.Danger.Bold(true)},
		)
	}
	quietSt := c.processDimStyle()
	if sumText != "" {
		runs = append(runs, styledRun{text: sumText, style: quietSt})
	}
	if dur != "" {
		runs = append(runs, styledRun{text: dur, style: quietSt})
	}
	return newRunsLine(a.styles.Base, false, runs...)
}

// Only the change marker needs color, even when the line wraps.
func (c *agentController) agentDiffRuns(line string, base tcell.Style) []styledRun {
	a := c.a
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

func redundantArgKeys(toolName string, isDiff bool) map[string]bool {
	switch toolName {
	case "Edit", "MultiEdit", "Write":
		keys := map[string]bool{"file_path": true, "path": true, "content": true}
		if isDiff || toolName == "Edit" || toolName == "MultiEdit" {
			keys["old_string"] = true
			keys["new_string"] = true
			keys["edits"] = true
		}
		return keys
	case "Bash", "Exec", "PowerShell":
		return map[string]bool{"command": true, "program": true, "args": true, "script": true}
	case "Read", "FileInfo", "ListDir", "Outline":
		return map[string]bool{"file_path": true, "path": true}
	case "ReadMany":
		return map[string]bool{"files": true, "paths": true}
	case "Grep", "Glob":
		return map[string]bool{"pattern": true}
	}
	return nil
}

func (c *agentController) renderInlineDiffRows(rawLines []string, w int) []renderedLine {
	a := c.a
	firstConn, contConn := "    ⎿ ", "      "
	if a.ascii {
		firstConn, contConn = "    `- ", "       "
	}
	connW := displayWidth(firstConn)
	contentW := max(6, w-connW)

	type parsedDiffRow struct {
		kind    byte // 'f' file header, 's' hunk separator, 'c' context, '+' add, '-' del, 'n' notice
		oldLine int
		newLine int
		text    string
	}

	var parsed []parsedDiffRow
	oldCur, newCur := 0, 0
	maxNum := 0
	seenHunk := false

	for _, raw := range rawLines {
		if m := diffHunkHdrRe.FindStringSubmatch(raw); len(m) == 5 {
			oStart, _ := strconv.Atoi(m[1])
			nStart, _ := strconv.Atoi(m[3])
			oldCur, newCur = oStart, nStart
			if oldCur > maxNum {
				maxNum = oldCur
			}
			if newCur > maxNum {
				maxNum = newCur
			}
			if seenHunk {
				sep := "···"
				if a.ascii {
					sep = "..."
				}
				parsed = append(parsed, parsedDiffRow{kind: 's', text: sep})
			}
			seenHunk = true
			continue
		}
		if strings.HasPrefix(raw, "--- ") {
			continue
		}
		if strings.HasPrefix(raw, "+++ ") {
			lbl := strings.TrimSpace(strings.TrimPrefix(raw, "+++ "))
			lbl = strings.TrimPrefix(lbl, "b/")
			if lbl != "" && lbl != "/dev/null" {
				parsed = append(parsed, parsedDiffRow{kind: 'f', text: lbl})
			}
			continue
		}
		if strings.HasPrefix(raw, "... (+") || strings.HasPrefix(raw, "… +") {
			parsed = append(parsed, parsedDiffRow{kind: 'n', text: raw})
			continue
		}
		if strings.HasPrefix(raw, "-") {
			ln := 0
			if seenHunk {
				ln = oldCur
				oldCur++
			}
			if ln > maxNum {
				maxNum = ln
			}
			parsed = append(parsed, parsedDiffRow{kind: '-', oldLine: ln, text: expandTabs(raw[1:], 2)})
			continue
		}
		if strings.HasPrefix(raw, "+") {
			ln := 0
			if seenHunk {
				ln = newCur
				newCur++
			}
			if ln > maxNum {
				maxNum = ln
			}
			parsed = append(parsed, parsedDiffRow{kind: '+', newLine: ln, text: expandTabs(raw[1:], 2)})
			continue
		}
		txt := raw
		if strings.HasPrefix(raw, " ") {
			txt = raw[1:]
		}
		ln := 0
		if seenHunk {
			ln = newCur
			if ln <= 0 {
				ln = oldCur
			}
			if oldCur > 0 {
				oldCur++
			}
			if newCur > 0 {
				newCur++
			}
		}
		if ln > maxNum {
			maxNum = ln
		}
		parsed = append(parsed, parsedDiffRow{kind: 'c', oldLine: ln, newLine: ln, text: expandTabs(txt, 2)})
	}

	omitted := 0
	if len(parsed) > toolDetailMaxPreviewLines {
		omitted = len(parsed) - toolDetailHeadLines - toolDetailTailLines
		trimmed := make([]parsedDiffRow, 0, toolDetailHeadLines+1+toolDetailTailLines)
		trimmed = append(trimmed, parsed[:toolDetailHeadLines]...)
		ellipsis := "…"
		if a.ascii {
			ellipsis = "..."
		}
		trimmed = append(trimmed, parsedDiffRow{
			kind: 'n',
			text: fmt.Sprintf("%s +%d more lines (press y in Scroll mode to copy full output)", ellipsis, omitted),
		})
		trimmed = append(trimmed, parsed[len(parsed)-toolDetailTailLines:]...)
		parsed = trimmed
	}

	numW := max(2, len(strconv.Itoa(max(1, maxNum))))
	gutterW := numW + 1 // "<num> "
	codeAvail := max(4, contentW-gutterW-2)

	addLineSt := a.styles.Base
	delLineSt := a.styles.Base
	addSignSt := a.styles.Success.Bold(true)
	delSignSt := a.styles.Danger.Bold(true)
	addNumSt := a.styles.Muted
	delNumSt := a.styles.Muted
	if !a.palette.NoColor {
		addLineSt = tcell.StyleDefault.Background(a.palette.DiffAddBG).Foreground(a.palette.DiffAddFG)
		delLineSt = tcell.StyleDefault.Background(a.palette.DiffDelBG).Foreground(a.palette.DiffDelFG)
		addSignSt = addLineSt.Foreground(a.palette.Success).Bold(true)
		delSignSt = delLineSt.Foreground(a.palette.Danger).Bold(true)
		addNumSt = addLineSt.Foreground(a.palette.Disabled)
		delNumSt = delLineSt.Foreground(a.palette.Disabled)
	}

	rows := make([]renderedLine, 0, len(parsed))
	for i, pr := range parsed {
		conn := contConn
		if i == 0 {
			conn = firstConn
		}
		switch pr.kind {
		case 'f':
			rows = append(rows, newRunsLine(a.styles.Base, false,
				styledRun{text: conn, style: a.styles.Border},
				styledRun{text: fitMiddlePath(pr.text, contentW, a.ascii), style: a.styles.Muted.Bold(true)},
			))
		case 's', 'n':
			rows = append(rows, newRunsLine(a.styles.Base, false,
				styledRun{text: conn, style: a.styles.Border},
				styledRun{text: fitLabelASCII(pr.text, contentW, a.ascii), style: a.styles.Muted},
			))
		case '+', '-':
			isAdd := pr.kind == '+'
			lineSt, signSt, numSt := delLineSt, delSignSt, delNumSt
			sign := "- "
			ln := pr.oldLine
			if isAdd {
				lineSt, signSt, numSt = addLineSt, addSignSt, addNumSt
				sign = "+ "
				ln = pr.newLine
			}
			wrapped := wrapText(pr.text, codeAvail)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for wIdx, seg := range wrapped {
				rowConn := contConn
				if i == 0 && wIdx == 0 {
					rowConn = firstConn
				}
				gutter := strings.Repeat(" ", gutterW)
				rowSign := "  "
				if wIdx == 0 {
					if ln > 0 {
						gutter = fmt.Sprintf("%*d ", numW, ln)
					}
					rowSign = sign
				}
				pad := max(0, codeAvail-displayWidth(seg))
				if a.palette.NoColor || lineSt.GetBackground() == a.palette.BG {
					pad = 0
				}
				rows = append(rows, newRunsLine(a.styles.Base, false,
					styledRun{text: rowConn, style: a.styles.Border},
					styledRun{text: gutter, style: numSt},
					styledRun{text: rowSign, style: signSt},
					styledRun{text: seg + strings.Repeat(" ", pad), style: lineSt},
				))
			}
		default:
			wrapped := wrapText(pr.text, codeAvail)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for wIdx, seg := range wrapped {
				rowConn := contConn
				if i == 0 && wIdx == 0 {
					rowConn = firstConn
				}
				gutter := strings.Repeat(" ", gutterW)
				if wIdx == 0 && pr.newLine > 0 {
					gutter = fmt.Sprintf("%*d ", numW, pr.newLine)
				}
				rows = append(rows, newRunsLine(a.styles.Base, false,
					styledRun{text: rowConn, style: a.styles.Border},
					styledRun{text: gutter, style: a.styles.Muted},
					styledRun{text: "  ", style: a.styles.Muted},
					styledRun{text: seg, style: a.styles.Muted},
				))
			}
		}
	}
	return rows
}
