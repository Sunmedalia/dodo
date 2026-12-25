package tui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"dodo/internal/core"
)

func (c *agentController) renderToolBodyRows(it core.TranscriptItem, w int) []renderedLine {
	a := c.a
	firstConn, contConn := "    ⎿ ", "      "
	railMid, railEnd := "    │ ", "    ╰ "
	if a.ascii {
		firstConn, contConn = "    `- ", "       "
		railMid, railEnd = "    | ", "    `- "
	}
	bodyW := max(4, w-displayWidth(firstConn))

	var entries []toolBodyEntry

	if it.Args != "" && (it.ToolStatus != "running" || it.Manual) {
		for _, argLine := range c.formatToolArgsFiltered(it.ToolName, it.Args, it.IsDiff, bodyW) {
			entries = append(entries, argLine)
		}
	}

	if detail := strings.TrimSpace(it.Detail); detail != "" {
		rawLines := strings.Split(strings.ReplaceAll(detail, "\r\n", "\n"), "\n")
		isDiff := it.IsDiff || hasUnifiedDiffHunk(rawLines)
		if len(entries) == 0 && isDiff {
			return c.renderInlineDiffRows(rawLines, w)
		}
		if isDiff {
			rows := make([]renderedLine, 0, len(entries)+len(rawLines))
			for i, ent := range entries {
				pfx := contConn
				if i == 0 {
					pfx = firstConn
				}
				full := make([]styledRun, 0, 1+len(ent.runs))
				full = append(full, styledRun{text: pfx, style: a.styles.Border})
				full = append(full, ent.runs...)
				rows = append(rows, newRunsLine(a.styles.Base, false, full...))
			}
			diffRows := c.renderInlineDiffRows(rawLines, w)
			// Switch row 0 of diff to continuation indent since args already used ⎿.
			if len(diffRows) > 0 && len(diffRows[0].runs) > 0 && diffRows[0].runs[0].text == firstConn {
				diffRows[0].runs[0].text = contConn
				diffRows[0] = newRunsLine(diffRows[0].style, diffRows[0].fill, diffRows[0].runs...)
			}
			return append(rows, diffRows...)
		}

		// Live running Bash/Exec keeps a compact 6-line tail window.
		if it.ToolStatus == "running" && !it.Manual && len(rawLines) > thinkingStreamPreviewLines {
			hidden := len(rawLines) - thinkingStreamPreviewLines
			ellipsis := "…"
			if a.ascii {
				ellipsis = "..."
			}
			entries = append(entries, toolBodyEntry{
				runs: []styledRun{{text: fmt.Sprintf("%s +%d earlier lines", ellipsis, hidden), style: a.styles.Muted}},
				base: a.styles.Muted,
			})
			rawLines = rawLines[hidden:]
		}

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
		for idx, raw := range rawLines {
			if omitted > 0 && idx == toolDetailHeadLines {
				entries = append(entries, toolBodyEntry{
					runs: []styledRun{{text: fitLabel(raw, bodyW), style: a.styles.Muted}},
					base: a.styles.Muted,
				})
				continue
			}
			lineSt := a.styles.Muted
			if it.ToolStatus == "failed" {
				lineSt = a.styles.Base
			}
			for _, wl := range wrapWordText(raw, bodyW) {
				entries = append(entries, toolBodyEntry{
					runs: []styledRun{{text: wl, style: lineSt}},
					base: lineSt,
				})
			}
		}
	}

	if len(entries) == 0 {
		return nil
	}
	useRail := len(entries) > 8
	rows := make([]renderedLine, 0, len(entries))
	for i, ent := range entries {
		rail := contConn
		if useRail {
			rail = railMid
			if i == len(entries)-1 {
				rail = railEnd
			}
		} else if i == 0 {
			rail = firstConn
		}
		full := make([]styledRun, 0, 1+len(ent.runs))
		full = append(full, styledRun{text: rail, style: a.styles.Border})
		full = append(full, ent.runs...)
		rows = append(rows, newRunsLine(a.styles.Base, false, full...))
	}
	return rows
}

func hasUnifiedDiffHunk(lines []string) bool {
	for _, l := range lines {
		if diffHunkHdrRe.MatchString(l) {
			return true
		}
	}
	return false
}

func (c *agentController) formatToolArgsFiltered(toolName, raw string, isDiff bool, bodyW int) []toolBodyEntry {
	a := c.a
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	skip := redundantArgKeys(toolName, isDiff)
	var obj map[string]any
	if strings.HasPrefix(trimmed, "{") && json.Unmarshal([]byte(trimmed), &obj) == nil && len(obj) > 0 {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			if skip[k] {
				continue
			}
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			return nil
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
