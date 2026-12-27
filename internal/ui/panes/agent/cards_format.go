package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

const (
	thinkingStreamPreviewLines = 6
	toolDetailMaxPreviewLines  = 24
	toolDetailHeadLines        = 18
	toolDetailTailLines        = 4
)

var (
	toolDiffStatRe = regexp.MustCompile(`^(.*?)\s+\(?(\+\d+)\s+([−-]\d+)\)?\s*$`)
	diffHunkHdrRe  = regexp.MustCompile(`^@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@`)
)

func isToolStopped(item appport.TranscriptItem) bool {
	st := strings.ToLower(strings.TrimSpace(item.ToolStatus))
	return st == "stopped" || st == "canceled" || st == "cancelled"
}

func isToolFailed(item appport.TranscriptItem) bool {
	st := strings.ToLower(strings.TrimSpace(item.ToolStatus))
	return st == "failed" || st == "error" || st == "denied" || st == "rejected"
}

func isExploratoryTool(item appport.TranscriptItem) bool {
	if item.Kind != "tool" || isToolFailed(item) || isToolStopped(item) {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(item.ToolName))
	switch name {
	case "read", "read_file", "readmany", "read_many", "view_file",
		"fileinfo", "file_info", "grep", "grep_search", "glob",
		"find_by_name", "list_dir", "listdir", "outline", "search",
		"git", "mcp_tool_search", "web_search", "websearch", "web_fetch", "webfetch":
		return true
	}
	return strings.HasPrefix(name, "read_") ||
		strings.HasPrefix(name, "list_") ||
		strings.HasPrefix(name, "grep") ||
		strings.HasPrefix(name, "web_")
}

func isReadExplorationTool(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	switch low {
	case "read", "read_file", "readmany", "read_many", "view_file", "fileinfo", "file_info", "outline":
		return true
	}
	return strings.HasPrefix(low, "read_")
}

func isSearchExplorationTool(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	switch low {
	case "glob", "grep", "grep_search", "find_by_name", "list_dir", "listdir", "search",
		"mcp_tool_search", "web_search", "websearch", "web_fetch", "webfetch":
		return true
	}
	return strings.HasPrefix(low, "list_") || strings.HasPrefix(low, "grep") || strings.HasPrefix(low, "web_")
}

func formatExplorationCounts(reads, searches, checks int) string {
	var parts []string
	if reads > 0 {
		if reads == 1 {
			parts = append(parts, "1 file")
		} else {
			parts = append(parts, fmt.Sprintf("%d files", reads))
		}
	}
	if searches > 0 {
		if searches == 1 {
			parts = append(parts, "1 search")
		} else {
			parts = append(parts, fmt.Sprintf("%d searches", searches))
		}
	}
	if checks > 0 {
		if checks == 1 {
			parts = append(parts, "1 check")
		} else {
			parts = append(parts, fmt.Sprintf("%d checks", checks))
		}
	}
	return strings.Join(parts, ", ")
}

func (m *Model) effectiveThinkingDisplay() string {
	mode := strings.ToLower(strings.TrimSpace(m.depth.thinkingDisplay))
	if mode == "" {
		return "stream_collapse"
	}
	return mode
}

func (m *Model) isThinkingExpanded(idx int, item appport.TranscriptItem) bool {
	key := itemKey(idx, item)
	if exp, hasManual := m.expandedItems[key]; hasManual {
		return exp
	}
	thinkMode := m.effectiveThinkingDisplay()
	switch thinkMode {
	case "expanded":
		return true
	case "hidden", "collapsed":
		return false
	case "stream_collapse":
		if !item.Finished && m.turnActive {
			return true
		}
		return !item.Collapsed
	default:
		return !item.Collapsed
	}
}

func (m *Model) isToolExpanded(idx int, item appport.TranscriptItem) (expanded bool, hasManual bool) {
	key := itemKey(idx, item)
	if exp, ok := m.expandedItems[key]; ok {
		return exp, true
	}
	return !item.Collapsed, false
}

func (m *Model) isBridgedThinking(idx int) bool {
	if idx < 0 || idx >= len(m.items) {
		return false
	}
	it := m.items[idx]
	if it.Kind != "thinking" || !it.Finished {
		return false
	}
	if m.effectiveThinkingDisplay() == "hidden" && !m.expandedItems[itemKey(idx, it)] {
		return true
	}
	return !m.isThinkingExpanded(idx, it)
}

func (m *Model) exploratoryGroupRunAt(idx int) (start, end int, grouped bool) {
	if idx < 0 || idx >= len(m.items) || !isExploratoryTool(m.items[idx]) {
		return idx, idx, false
	}
	s := idx
	for s > 0 {
		if isExploratoryTool(m.items[s-1]) {
			s--
			continue
		}
		if m.isBridgedThinking(s - 1) {
			probe := s - 1
			for probe > 0 && m.isBridgedThinking(probe-1) {
				probe--
			}
			if probe > 0 && isExploratoryTool(m.items[probe-1]) {
				s = probe - 1
				continue
			}
		}
		break
	}
	e := idx
	for e+1 < len(m.items) {
		if isExploratoryTool(m.items[e+1]) {
			e++
			continue
		}
		if m.isBridgedThinking(e + 1) {
			probe := e + 1
			for probe+1 < len(m.items) && m.isBridgedThinking(probe+1) {
				probe++
			}
			if probe+1 < len(m.items) && isExploratoryTool(m.items[probe+1]) {
				e = probe + 1
				continue
			}
		}
		break
	}
	explores := 0
	for i := s; i <= e; i++ {
		if isExploratoryTool(m.items[i]) {
			explores++
		}
	}
	if explores < 2 {
		return idx, idx, false
	}
	return s, e, true
}

func (m *Model) isBridgedInsideCollapsedGroup(idx int) bool {
	if !m.isBridgedThinking(idx) {
		return false
	}
	prev := idx - 1
	for prev >= 0 && m.isBridgedThinking(prev) {
		prev--
	}
	if prev < 0 || !isExploratoryTool(m.items[prev]) {
		return false
	}
	gs, ge, grouped := m.exploratoryGroupRunAt(prev)
	if !grouped || idx <= gs || idx >= ge {
		return false
	}
	gKey := explorationGroupKey(gs, m.items[gs])
	return !m.expandedItems[gKey]
}

type explorationGroupSummary struct {
	explores     int
	reads        int
	searches     int
	checks       int
	running      int
	totalMs      int64
	activeTitles []string
}

func (m *Model) explorationGroupStats(start, end int) explorationGroupSummary {
	var st explorationGroupSummary
	now := m.nowTime()
	for i := start; i <= end && i < len(m.items); i++ {
		cur := m.items[i]
		if !isExploratoryTool(cur) {
			continue
		}
		st.explores++
		if isReadExplorationTool(cur.ToolName) {
			st.reads++
		} else if isSearchExplorationTool(cur.ToolName) {
			st.searches++
		} else {
			st.checks++
		}
		if isToolRunning(cur) {
			st.running++
			if !cur.CreatedAt.IsZero() {
				if ms := now.Sub(cur.CreatedAt).Milliseconds(); ms > 0 {
					st.totalMs += ms
				}
			}
			if len(st.activeTitles) < 2 {
				t := strings.TrimSpace(cur.Title)
				if t == "" {
					t = strings.TrimSpace(cur.ToolName)
				}
				st.activeTitles = append(st.activeTitles, t)
			}
		} else {
			st.totalMs += cur.DurationMs
		}
	}
	return st
}

func redundantArgKeys(toolName string, isDiff bool) map[string]bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "edit", "multiedit", "multi_edit", "write", "write_file":
		keys := map[string]bool{"file_path": true, "path": true, "content": true}
		if isDiff || strings.Contains(strings.ToLower(toolName), "edit") {
			keys["old_string"] = true
			keys["new_string"] = true
			keys["edits"] = true
		}
		return keys
	case "bash", "exec", "execute", "powershell":
		return map[string]bool{"command": true, "program": true, "args": true, "script": true}
	case "read", "read_file", "fileinfo", "file_info", "listdir", "list_dir", "outline":
		return map[string]bool{"file_path": true, "path": true}
	case "readmany", "read_many":
		return map[string]bool{"files": true, "paths": true}
	case "grep", "grep_search", "glob", "find_by_name":
		return map[string]bool{"pattern": true}
	}
	return nil
}

func formatCompactJSONValue(v any, maxChars int) string {
	switch tv := v.(type) {
	case string:
		s := strings.ReplaceAll(strings.ReplaceAll(tv, "\r\n", "\n"), "\n", "↵")
		if utf8.RuneCountInString(s) > maxChars {
			return string([]rune(s)[:maxChars]) + "…"
		}
		return s
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		s := string(b)
		if utf8.RuneCountInString(s) > maxChars {
			return string([]rune(s)[:maxChars]) + "…"
		}
		return s
	}
}

type formattedToolArgRow struct {
	runs  []styledSpan
	plain string
}

func formatToolArgsFiltered(toolName, raw string, isDiff bool, bodyW int, th theme.Theme) []formattedToolArgRow {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	skip := redundantArgKeys(toolName, isDiff)
	keySt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface0)
	valSt := th.MutedStyle()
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
		var out []formattedToolArgRow
		for _, k := range keys {
			val := formatCompactJSONValue(obj[k], 160)
			keyPart := k + ": "
			keyW := render.MeasureWidth(keyPart)
			valLines := render.WrapText(val, max(4, bodyW-keyW))
			for i, vl := range valLines {
				if i == 0 {
					out = append(out, formattedToolArgRow{
						runs: []styledSpan{
							{text: keyPart, style: keySt},
							{text: vl, style: valSt},
						},
						plain: keyPart + vl,
					})
				} else {
					pad := strings.Repeat(" ", keyW)
					out = append(out, formattedToolArgRow{
						runs:  []styledSpan{{text: pad + vl, style: valSt}},
						plain: pad + vl,
					})
				}
			}
		}
		return out
	}
	var out []formattedToolArgRow
	for _, wl := range render.WrapText(trimmed, max(4, bodyW)) {
		out = append(out, formattedToolArgRow{
			runs:  []styledSpan{{text: wl, style: valSt}},
			plain: wl,
		})
	}
	return out
}

// wrappedUnifiedDiffLines mirrors kit.DiffView's wrapped unified row layout so
// buildToolCard reserves exact wrapped height and transcript search indexes
// every visible diff row.
func wrappedUnifiedDiffLines(diffText string, availW int, showLineNumbers bool) []string {
	if strings.TrimSpace(diffText) == "" {
		return nil
	}
	rawLines := strings.Split(strings.ReplaceAll(diffText, "\r\n", "\n"), "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	type parsedLine struct {
		isHeader bool
		text     string
	}
	parsed := make([]parsedLine, 0, len(rawLines))
	oldNum, newNum, maxNum := 0, 0, 1
	inHunk := false
	for _, ln := range rawLines {
		switch {
		case strings.HasPrefix(ln, "diff --git "), strings.HasPrefix(ln, "index "),
			strings.HasPrefix(ln, "--- "), strings.HasPrefix(ln, "+++ "),
			strings.HasPrefix(ln, "new file "), strings.HasPrefix(ln, "deleted file "),
			strings.HasPrefix(ln, "old mode "), strings.HasPrefix(ln, "new mode "),
			strings.HasPrefix(ln, "rename from "), strings.HasPrefix(ln, "rename to "),
			strings.HasPrefix(ln, "Binary files "):
			inHunk = false
			parsed = append(parsed, parsedLine{isHeader: true, text: ln})
		case strings.HasPrefix(ln, "@@ "):
			inHunk = true
			if m := diffHunkHdrRe.FindStringSubmatch(ln); len(m) == 3 {
				oldNum, _ = strconv.Atoi(m[1])
				newNum, _ = strconv.Atoi(m[2])
				if oldNum > maxNum {
					maxNum = oldNum
				}
				if newNum > maxNum {
					maxNum = newNum
				}
			}
			parsed = append(parsed, parsedLine{isHeader: true, text: ln})
		case inHunk && strings.HasPrefix(ln, "+"):
			newNum++
			if newNum > maxNum {
				maxNum = newNum
			}
			parsed = append(parsed, parsedLine{text: ln[1:]})
		case inHunk && strings.HasPrefix(ln, "-"):
			oldNum++
			if oldNum > maxNum {
				maxNum = oldNum
			}
			parsed = append(parsed, parsedLine{text: ln[1:]})
		case inHunk && strings.HasPrefix(ln, " "):
			oldNum++
			newNum++
			if oldNum > maxNum {
				maxNum = oldNum
			}
			if newNum > maxNum {
				maxNum = newNum
			}
			parsed = append(parsed, parsedLine{text: ln[1:]})
		case strings.HasPrefix(ln, `\ No newline`):
			parsed = append(parsed, parsedLine{isHeader: true, text: ln})
		default:
			parsed = append(parsed, parsedLine{text: ln})
		}
	}
	numDigits := len(strconv.Itoa(max(1, maxNum)))
	showNums := showLineNumbers && availW > numDigits*2+6
	gutterW := 2
	if showNums {
		gutterW += numDigits*2 + 2
	}
	codeW := max(1, availW-gutterW)

	out := make([]string, 0, len(parsed))
	for _, pl := range parsed {
		if pl.isHeader || pl.text == "" {
			out = append(out, pl.text)
			continue
		}
		expanded := strings.ReplaceAll(pl.text, "\t", "    ")
		col := 0
		var cur strings.Builder
		g := uniseg.NewGraphemes(expanded)
		for g.Next() {
			s := g.Str()
			w := render.GraphemeWidth(s)
			if w <= 0 {
				cur.WriteString(s)
				continue
			}
			if col > 0 && col+w > codeW {
				out = append(out, cur.String())
				cur.Reset()
				col = 0
			}
			cur.WriteString(s)
			col += w
		}
		out = append(out, cur.String())
	}
	return out
}

func formatLiveElapsed(createdAt time.Time, now time.Time) string {
	if createdAt.IsZero() {
		return ""
	}
	d := now.Sub(createdAt)
	if d <= 0 {
		return ""
	}
	return formatDurationMs(d.Milliseconds())
}

func explorationGroupKey(start int, item appport.TranscriptItem) string {
	return "group:" + itemKey(start, item)
}

func tailByDisplayWidth(s string, maxW int) string {
	if maxW <= 0 || s == "" {
		return ""
	}
	runes := []rune(s)
	w := 0
	cut := len(runes)
	for cut > 0 {
		rw := render.MeasureWidth(string(runes[cut-1]))
		if w+rw > maxW {
			break
		}
		w += rw
		cut--
	}
	return string(runes[cut:])
}

func fitMiddlePath(s string, maxW int) string {
	if maxW <= 0 || render.MeasureWidth(s) <= maxW {
		return s
	}
	if strings.Contains(s, "/") && !strings.ContainsRune(s, ' ') {
		parts := strings.Split(s, "/")
		if len(parts) >= 2 {
			base := parts[len(parts)-1]
			first := parts[0]
			if first == "" && len(parts) >= 3 {
				first = "/" + parts[1]
			}
			cand := first + "/…/" + base
			if render.MeasureWidth(cand) <= maxW {
				return cand
			}
			cand2 := "…/" + base
			if render.MeasureWidth(cand2) <= maxW {
				return cand2
			}
			if maxW > 3 {
				return "…" + tailByDisplayWidth(base, maxW-1)
			}
		}
	}
	return render.Truncate(s, maxW)
}

func splitToolDiffStats(summary string) (base, added, removed string) {
	m := toolDiffStatRe.FindStringSubmatch(strings.TrimSpace(summary))
	if len(m) == 4 {
		return strings.TrimSpace(m[1]), m[2], m[3]
	}
	return summary, "", ""
}

func appendDiffStatSpans(runs []styledSpan, plain, added, removed string, th theme.Theme, bg tcell.Color) ([]styledSpan, string) {
	if added == "" || removed == "" {
		return runs, plain
	}
	addSt := tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
	delSt := tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true)
	runs = append(runs,
		styledSpan{text: "  " + added, style: addSt},
		styledSpan{text: " " + removed, style: delSt},
	)
	return runs, plain + "  " + added + " " + removed
}

func compactToolArgs(args string, maxLen int) string {
	oneLine := strings.Join(strings.Fields(strings.TrimSpace(args)), " ")
	if oneLine == "" {
		return ""
	}
	if utf8.RuneCountInString(oneLine) <= maxLen {
		return oneLine
	}
	return render.Truncate(oneLine, maxLen)
}
