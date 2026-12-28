package bot

import (
	"regexp"
	"strings"
)

var (
	ansiCSIRE = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	ansiOSCRE = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	ansiEscRE = regexp.MustCompile(`\x1b[@-Z\\-_]`)
)

// CleanTerminalText strips ANSI/OSC control sequences, resolves single-line CR
// redraws, and normalizes line endings to LF.
func CleanTerminalText(raw string) string {
	if raw == "" {
		return ""
	}
	s := ansiOSCRE.ReplaceAllString(raw, "")
	s = ansiCSIRE.ReplaceAllString(s, "")
	s = ansiEscRE.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")

	// Resolve stray carriage returns within a line (e.g. progress spinners).
	rawLines := strings.Split(s, "\n")
	for i, ln := range rawLines {
		if idx := strings.LastIndexByte(ln, '\r'); idx >= 0 {
			ln = ln[idx+1:]
		}
		rawLines[i] = strings.TrimRight(ln, " \t")
	}
	return strings.Join(rawLines, "\n")
}

// ComputeDeltaText computes newly appended terminal output in after relative to
// before, handling both un-scrolled appends (including an inline shell prompt
// suffix on the last line of before) and scrolled terminal buffers via
// anchor line alignment.
func ComputeDeltaText(before, after string) string {
	cleanAfter := CleanTerminalText(after)
	if strings.TrimSpace(cleanAfter) == "" {
		return ""
	}
	cleanBefore := CleanTerminalText(before)
	if strings.TrimSpace(cleanBefore) == "" {
		return strings.TrimSpace(cleanAfter)
	}

	bLines := splitNonEmptyTrimmedEdges(cleanBefore)
	aLines := splitNonEmptyTrimmedEdges(cleanAfter)
	if len(bLines) == 0 {
		return strings.TrimSpace(strings.Join(aLines, "\n"))
	}

	// Fast path 1: un-scrolled prefix match from line 0.
	if strings.TrimSpace(bLines[0]) == strings.TrimSpace(aLines[0]) ||
		(len(bLines) == 1 && strings.HasPrefix(strings.TrimSpace(aLines[0]), strings.TrimSpace(bLines[0]))) {
		k := 0
		for k < len(bLines) && k < len(aLines) {
			if strings.TrimSpace(bLines[k]) != strings.TrimSpace(aLines[k]) {
				break
			}
			k++
		}
		if k == len(bLines) {
			if k >= len(aLines) {
				return ""
			}
			return strings.TrimSpace(strings.Join(aLines[k:], "\n"))
		}
		if k == len(bLines)-1 && k < len(aLines) {
			lastB := strings.TrimSpace(bLines[k])
			candA := strings.TrimSpace(aLines[k])
			if lastB != "" && strings.HasPrefix(candA, lastB) {
				remFirst := strings.TrimLeft(candA[len(lastB):], " \t")
				var out []string
				if remFirst != "" {
					out = append(out, remFirst)
				}
				out = append(out, aLines[k+1:]...)
				return strings.TrimSpace(strings.Join(out, "\n"))
			}
		}
	}

	// Fast path 2: scrolled viewport anchor search.
	idx := findAnchorEndIndex(bLines, aLines)
	if idx >= len(aLines) {
		return ""
	}
	if idx < 0 {
		return strings.TrimSpace(strings.Join(aLines, "\n"))
	}
	return strings.TrimSpace(strings.Join(aLines[idx:], "\n"))
}

// ExtractHarnessReply extracts a clean Markdown reply from a backing CLI
// harness PTY screen capture given the pre-send capture and submitted prompt.
func ExtractHarnessReply(before, after, prompt string) string {
	bLines := stripTUIChrome(splitNonEmptyTrimmedEdges(CleanTerminalText(before)))
	aLines := stripTUIChrome(splitNonEmptyTrimmedEdges(CleanTerminalText(after)))
	if len(aLines) == 0 {
		return ""
	}

	startIdx := 0
	if len(bLines) > 0 {
		if idx := findAnchorEndIndex(bLines, aLines); idx >= 0 {
			startIdx = idx
		}
	}
	if startIdx >= len(aLines) {
		return ""
	}
	candidate := aLines[startIdx:]
	candidate = stripEchoedPrompt(candidate, prompt)
	candidate = trimBlankLines(candidate)
	if len(candidate) == 0 {
		return ""
	}
	return normalizeLeadMarkdown(candidate)
}

func splitNonEmptyTrimmedEdges(s string) []string {
	return trimBlankLines(strings.Split(s, "\n"))
}

func trimBlankLines(lines []string) []string {
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return nil
	}
	out := make([]string, end-start)
	copy(out, lines[start:end])
	return out
}

// findAnchorEndIndex aligns the tail of before inside after (handling scrolled
// terminal viewports) and returns the index in after immediately following the match.
func findAnchorEndIndex(before, after []string) int {
	if len(before) == 0 || len(after) == 0 {
		return -1
	}
	// Try matching trailing windows of before (largest down to 1 non-empty anchor).
	maxWin := min(len(before), len(after))
	for win := maxWin; win >= 1; win-- {
		tail := before[len(before)-win:]
		hasContent := false
		for _, ln := range tail {
			if strings.TrimSpace(ln) != "" {
				hasContent = true
				break
			}
		}
		if !hasContent {
			continue
		}
		for pos := len(after) - win; pos >= 0; pos-- {
			matched := true
			for j := 0; j < win; j++ {
				if strings.TrimSpace(after[pos+j]) != strings.TrimSpace(tail[j]) {
					matched = false
					break
				}
			}
			if matched {
				return pos + win
			}
		}
	}
	return -1
}

// stripTUIChrome removes trailing TUI input boxes, dividers, shortcut footers,
// and spinner/progress status lines common in Claude Code, Codex, Gemini CLI,
// OpenCode, Droid, AGY, and Pi.
func stripTUIChrome(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	end := len(lines)
	for end > 0 {
		t := strings.TrimSpace(lines[end-1])
		if t == "" || isTUIChromeLine(t) {
			end--
			continue
		}
		break
	}
	if end == 0 {
		return nil
	}
	return lines[:end]
}

func isTUIChromeLine(trimmed string) bool {
	if trimmed == "" {
		return true
	}
	// Prompt / empty composer lines
	switch trimmed {
	case ">", "›", "❯", "$", "%", ">>", ">>>":
		return true
	}
	if isBoxBorderOrRule(trimmed) {
		return true
	}
	low := strings.ToLower(trimmed)
	chromeFragments := []string{
		"? for shortcuts",
		"esc to interrupt",
		"ctrl+c to cancel",
		"bypass permissions on",
		"accept edits on",
		"shift+tab to cycle",
		"context left",
		"type your message",
		"ask anything",
		"send a message",
	}
	for _, frag := range chromeFragments {
		if strings.Contains(low, frag) {
			return true
		}
	}
	// Trailing spinner indicators
	spinners := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏", "◐", "◓", "◑", "◒"}
	for _, sp := range spinners {
		if strings.HasPrefix(trimmed, sp) && len(trimmed) < 80 {
			return true
		}
	}
	return false
}

func isBoxBorderOrRule(trimmed string) bool {
	if len(trimmed) < 2 {
		return false
	}
	boxRunes := 0
	total := 0
	for _, r := range trimmed {
		total++
		switch r {
		case '─', '━', '═', '│', '┃', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘', '├', '┤', '┬', '┴', '┼', '-', '=', ' ':
			boxRunes++
		}
	}
	if boxRunes == total && (strings.ContainsRune(trimmed, '─') || strings.ContainsRune(trimmed, '━') || strings.ContainsRune(trimmed, '═') || strings.Count(trimmed, "-") >= 4) {
		return true
	}
	if strings.HasPrefix(trimmed, "│") && strings.HasSuffix(trimmed, "│") {
		inner := strings.TrimSpace(strings.Trim(trimmed, "│"))
		if inner == "" || inner == ">" || inner == "›" || inner == "❯" || strings.HasPrefix(inner, "> ") || strings.HasPrefix(inner, "› ") || strings.HasPrefix(inner, "❯ ") {
			return true
		}
	}
	return false
}

func stripEchoedPrompt(lines []string, prompt string) []string {
	if len(lines) == 0 {
		return nil
	}
	// Drop enclosed <dodo_bot_context>...</dodo_bot_context> block if echoed.
	for i, ln := range lines {
		if strings.Contains(ln, "</dodo_bot_context>") {
			lines = lines[i+1:]
			break
		}
	}
	lines = trimBlankLines(lines)
	if len(lines) == 0 {
		return nil
	}
	pClean := strings.TrimSpace(CleanTerminalText(prompt))
	if endTag := "</dodo_bot_context>"; strings.Contains(pClean, endTag) {
		if idx := strings.Index(pClean, endTag); idx >= 0 {
			pClean = strings.TrimSpace(pClean[idx+len(endTag):])
		}
	}
	if pClean == "" {
		return lines
	}
	pLines := splitNonEmptyTrimmedEdges(pClean)
	if len(pLines) > 0 {
		first := strings.TrimSpace(pLines[0])
		top := strings.TrimSpace(lines[0])
		strippedTop := strings.TrimSpace(strings.TrimLeft(top, ">›❯│•● "))
		if first != "" && (strippedTop == first || strings.HasPrefix(strippedTop, first)) {
			// Skip matching prompt lines at the top of the captured diff.
			skip := 1
			for skip < len(lines) && skip < len(pLines) {
				cand := strings.TrimSpace(strings.TrimLeft(lines[skip], "│ "))
				if cand == strings.TrimSpace(pLines[skip]) {
					skip++
					continue
				}
				break
			}
			lines = lines[skip:]
		}
	}
	return lines
}

func normalizeLeadMarkdown(lines []string) string {
	out := make([]string, len(lines))
	copy(out, lines)
	for i, ln := range out {
		t := strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(t, "● "):
			if i == 0 {
				out[i] = strings.TrimPrefix(t, "● ")
			} else {
				out[i] = "- " + strings.TrimPrefix(t, "● ")
			}
		case strings.HasPrefix(t, "• "):
			if i == 0 {
				out[i] = strings.TrimPrefix(t, "• ")
			} else {
				out[i] = "- " + strings.TrimPrefix(t, "• ")
			}
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
