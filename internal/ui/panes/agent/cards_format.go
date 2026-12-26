package agent

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

const thinkingStreamPreviewLines = 6

var toolDiffStatRe = regexp.MustCompile(`^(.*?)\s+\(?(\+\d+)\s+([−-]\d+)\)?\s*$`)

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
		"mcp_tool_search", "web_search", "websearch", "web_fetch", "webfetch":
		return true
	}
	return strings.HasPrefix(name, "read_") ||
		strings.HasPrefix(name, "list_") ||
		strings.HasPrefix(name, "grep") ||
		strings.HasPrefix(name, "web_")
}

func (m *Model) exploratoryGroupRunAt(idx int) (start, end int, grouped bool) {
	if idx < 0 || idx >= len(m.items) || !isExploratoryTool(m.items[idx]) {
		return idx, idx, false
	}
	s := idx
	for s > 0 && isExploratoryTool(m.items[s-1]) {
		s--
	}
	e := idx
	for e+1 < len(m.items) && isExploratoryTool(m.items[e+1]) {
		e++
	}
	if e-s+1 < 2 {
		return idx, idx, false
	}
	return s, e, true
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
