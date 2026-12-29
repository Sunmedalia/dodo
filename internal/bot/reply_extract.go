package bot

import (
	"regexp"
	"strings"
)

var (
	ansiCSIRE     = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	ansiOSCRE     = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	ansiEscRE     = regexp.MustCompile(`\x1b[@-Z\\-_]`)
	pastedPillRE  = regexp.MustCompile(`(?i)^\[pasted\s+(?:text|content|\d+\s+(?:lines?|chars?))[^\]]*\]$`)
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
	// Strip persistent trailing chrome lines shared by before and after first so
	// an unfamiliar status footer never pins the anchor to len(aLines).
	bTrim, aTrim := stripSharedTrailingFooter(bLines, aLines)
	if len(aTrim) == 0 {
		return ""
	}
	if len(bTrim) == 0 {
		return strings.TrimSpace(strings.Join(aTrim, "\n"))
	}
	idx := findAnchorEndIndex(bTrim, aTrim)
	if idx >= len(aTrim) {
		return ""
	}
	if idx < 0 {
		return strings.TrimSpace(strings.Join(aTrim, "\n"))
	}
	return strings.TrimSpace(strings.Join(aTrim[idx:], "\n"))
}

// ExtractHarnessReply extracts a clean Markdown reply from a backing CLI
// harness PTY screen capture given the pre-send capture and submitted prompt.
func ExtractHarnessReply(before, after, prompt string) string {
	bLines := stripTUIChrome(splitNonEmptyTrimmedEdges(CleanTerminalText(before)))
	aLines := stripTUIChrome(splitNonEmptyTrimmedEdges(CleanTerminalText(after)))
	if len(aLines) == 0 {
		return ""
	}
	if len(bLines) > 0 && slicesEqualTrimmed(bLines, aLines) {
		return ""
	}

	bWork, aWork := stripSharedChromeEdges(bLines, aLines, prompt)
	if len(aWork) == 0 {
		return ""
	}

	var candidate []string
	if len(bWork) > 0 {
		if idx := findAnchorEndIndex(bWork, aWork); idx >= 0 {
			if idx >= len(aWork) {
				return ""
			}
			candidate = aWork[idx:]
		}
	}
	if candidate == nil {
		// Alt-Screen redraws can drop prior body lines while keeping a top banner.
		// Strip shared leading headers, then look for an echoed prompt marker.
		_, aLeadStripped := stripSharedLeadingHeader(bWork, aWork)
		if pIdx := findPromptBoundaryInLines(aLeadStripped, prompt); pIdx >= 0 {
			candidate = aLeadStripped[pIdx:]
		} else {
			candidate = aLeadStripped
		}
	}

	candidate = stripEchoedPrompt(candidate, prompt)
	candidate = trimBlankLines(candidate)
	if len(candidate) == 0 {
		return ""
	}
	return normalizeLeadMarkdown(candidate)
}

// ExtractLiveActivity returns the latest concise non-chrome activity or status
// line emitted after before/prompt while a harness is working before reply text
// has started streaming.
func ExtractLiveActivity(before, after, prompt string) string {
	cleanAfter := CleanTerminalText(after)
	if strings.TrimSpace(cleanAfter) == "" {
		return ""
	}
	bLines := splitNonEmptyTrimmedEdges(CleanTerminalText(before))
	aLines := splitNonEmptyTrimmedEdges(cleanAfter)
	if len(aLines) == 0 || slicesEqualTrimmed(bLines, aLines) {
		return ""
	}
	bTailSet := make(map[string]bool, min(len(bLines), 24))
	for i := len(bLines) - 1; i >= 0 && len(bTailSet) < 24; i-- {
		if t := strings.TrimSpace(bLines[i]); t != "" {
			bTailSet[t] = true
		}
	}
	aWork := aLines
	if pIdx := findPromptBoundaryInLines(aLines, prompt); pIdx >= 0 && pIdx+1 < len(aLines) {
		aWork = aLines[pIdx+1:]
	}
	for i := len(aWork) - 1; i >= 0; i-- {
		raw := strings.TrimSpace(aWork[i])
		if raw == "" || bTailSet[raw] {
			continue
		}
		if isBoxBorderOrRule(raw) || isBarePromptLine(raw) {
			continue
		}
		low := strings.ToLower(raw)
		if strings.Contains(low, "? for shortcuts") ||
			strings.Contains(low, "context left") ||
			strings.Contains(low, "% left") ||
			strings.Contains(low, "shift+tab") ||
			strings.Contains(low, "type your message") ||
			strings.Contains(low, "ask anything") ||
			strings.Contains(low, "send a message") ||
			strings.Contains(raw, "<dodo_bot_context>") ||
			strings.Contains(raw, "</dodo_bot_context>") ||
			pastedPillRE.MatchString(strings.TrimSpace(strings.TrimLeft(raw, ">›❯│•● "))) {
			continue
		}
		cleaned := strings.TrimSpace(strings.TrimLeft(raw, "•●⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◐◓◑◒◦·-*│┃ "))
		cleaned = strings.Join(strings.Fields(cleaned), " ")
		if len([]rune(cleaned)) < 2 {
			continue
		}
		rs := []rune(cleaned)
		if len(rs) > 96 {
			return string(rs[:95]) + "…"
		}
		return cleaned
	}
	return ""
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
	if isBarePromptLine(trimmed) {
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
		"ctrl+c to interrupt",
		"esc to cancel",
		"press esc",
		"bypass permissions on",
		"accept edits on",
		"shift+tab to cycle",
		"shift+tab",
		"context left",
		"% left",
		"tab switch",
		"ctrl+p",
		"no sandbox",
		"enter to send",
		"ctrl+c to",
		"type your message",
		"ask anything",
		"send a message",
		"working (",
		"thinking…",
		"thinking...",
		"generating…",
		"generating...",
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

func isBarePromptLine(trimmed string) bool {
	switch trimmed {
	case ">", "›", "❯", "$", "%", ">>", ">>>", "┃", "│":
		return true
	}
	return false
}

func slicesEqualTrimmed(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if strings.TrimSpace(a[i]) != strings.TrimSpace(b[i]) {
			return false
		}
	}
	return true
}

func stripSharedTrailingFooter(before, after []string) ([]string, []string) {
	if len(before) == 0 || len(after) == 0 || slicesEqualTrimmed(before, after) {
		return before, after
	}
	shared := 0
	maxShared := min(min(len(before), len(after)), 8)
	for shared < maxShared {
		if strings.TrimSpace(before[len(before)-1-shared]) != strings.TrimSpace(after[len(after)-1-shared]) {
			break
		}
		shared++
	}
	if shared == 0 {
		return before, after
	}
	for k := 1; k <= shared; k++ {
		bRem := trimBlankLines(before[:len(before)-k])
		aRem := trimBlankLines(after[:len(after)-k])
		if len(aRem) == 0 {
			continue
		}
		if len(bRem) == 0 {
			return nil, aRem
		}
		if idx := findAnchorEndIndex(bRem, aRem); idx >= 0 && idx < len(aRem) {
			return bRem, aRem
		}
	}
	return before, after
}

// stripSharedChromeEdges strips persistent unknown footer lines from before and
// after ONLY when doing so reveals new content above the shared footer (or
// anchors cleanly before the inserted reply), preventing identical-word replies
// like "ok" from being over-stripped.
func stripSharedChromeEdges(before, after []string, prompt string) ([]string, []string) {
	if len(before) == 0 || len(after) == 0 || slicesEqualTrimmed(before, after) {
		return before, after
	}
	shared := 0
	maxShared := min(min(len(before), len(after)), 8)
	for shared < maxShared {
		if strings.TrimSpace(before[len(before)-1-shared]) != strings.TrimSpace(after[len(after)-1-shared]) {
			break
		}
		shared++
	}
	if shared == 0 {
		return before, after
	}
	// If the full before matches inside after AND leaves lines after it, keep intact.
	if idx := findAnchorEndIndex(before, after); idx >= 0 && idx < len(after) {
		return before, after
	}
	for k := 1; k <= shared; k++ {
		bRem := trimBlankLines(before[:len(before)-k])
		aRem := trimBlankLines(after[:len(after)-k])
		if len(aRem) == 0 {
			continue
		}
		if len(bRem) == 0 {
			if findPromptBoundaryInLines(aRem, prompt) >= 0 || len(aRem) > 0 {
				return nil, aRem
			}
			continue
		}
		if idx := findAnchorEndIndex(bRem, aRem); idx >= 0 && idx < len(aRem) {
			return bRem, aRem
		}
		if findPromptBoundaryInLines(aRem, prompt) >= 0 {
			return bRem, aRem
		}
	}
	return before, after
}

func stripSharedLeadingHeader(before, after []string) ([]string, []string) {
	if len(before) == 0 || len(after) == 0 {
		return before, after
	}
	k := 0
	maxLead := min(min(len(before), len(after)), 6)
	for k < maxLead {
		if strings.TrimSpace(before[k]) != strings.TrimSpace(after[k]) {
			break
		}
		k++
	}
	if k == 0 || k >= len(after) {
		return before, after
	}
	return before[k:], after[k:]
}

func cleanPromptFirstLine(prompt string) string {
	pClean := strings.TrimSpace(CleanTerminalText(prompt))
	if endTag := "</dodo_bot_context>"; strings.Contains(pClean, endTag) {
		if idx := strings.Index(pClean, endTag); idx >= 0 {
			pClean = strings.TrimSpace(pClean[idx+len(endTag):])
		}
	}
	pLines := splitNonEmptyTrimmedEdges(pClean)
	if len(pLines) == 0 {
		return ""
	}
	return strings.TrimSpace(pLines[0])
}

func findPromptBoundaryInLines(lines []string, prompt string) int {
	for i, ln := range lines {
		if strings.Contains(ln, "</dodo_bot_context>") {
			return i
		}
	}
	first := cleanPromptFirstLine(prompt)
	limit := min(len(lines), 16)
	for i := 0; i < limit; i++ {
		stripped := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(lines[i]), ">›❯│┃•● "))
		if pastedPillRE.MatchString(stripped) {
			return i
		}
		if first != "" && (stripped == first || strings.HasPrefix(stripped, first)) {
			return i
		}
	}
	return -1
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
	// Skip leading folded paste placeholders (e.g. Claude/Codex [Pasted text #1 +5 lines]).
	for len(lines) > 0 {
		stripped := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(lines[0]), ">›❯│┃•● "))
		if pastedPillRE.MatchString(stripped) {
			lines = trimBlankLines(lines[1:])
			continue
		}
		break
	}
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
		strippedTop := strings.TrimSpace(strings.TrimLeft(top, ">›❯│┃•● "))
		if first != "" && (strippedTop == first || strings.HasPrefix(strippedTop, first)) {
			// Skip matching prompt lines at the top of the captured diff.
			skip := 1
			for skip < len(lines) && skip < len(pLines) {
				cand := strings.TrimSpace(strings.TrimLeft(lines[skip], "│┃ "))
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
