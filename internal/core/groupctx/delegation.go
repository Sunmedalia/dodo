package groupctx

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"

	"dodo/internal/group"
)

// DelegationReportContext renders a coordinator callback report summarizing all
// delegated peer replies and worker tasks within budget.
func DelegationReportContext(_ group.Group, batch *group.DelegationBatch, items []group.DelegationItem, r group.Round, _ group.Member, marked bool, budget int) string {
	if batch == nil || budget <= 0 {
		return ""
	}
	msgByCode := make(map[string]group.Message, len(r.Messages))
	msgBySeq := make(map[int64]group.Message, len(r.Messages))
	var rootMsg *group.Message
	for i := range r.Messages {
		m := &r.Messages[i]
		msgByCode[m.Code] = *m
		msgBySeq[m.GroupSeq] = *m
		if m.GroupSeq == r.Root {
			rootMsg = m
		}
	}
	dispByID := make(map[string]group.Dispatch, len(r.Dispatches))
	for _, d := range r.Dispatches {
		dispByID[d.ID] = d
	}

	var b strings.Builder
	fmt.Fprintf(&b, "<delegation_report batch=\"%s\" wave=\"%d/%d\">\n", html.EscapeString(batch.ID), batch.Wave, batch.MaxWaves)
	closeTag := "Review the reported results: verify files, diffs, or tests and look for gaps. If follow-up or fixes are needed, delegate the next wave. If everything is verified complete, deliver the final consolidated summary WITHOUT delegating (pass handoff_to: [] or omit --handoff).\n</delegation_report>\n"
	if marked {
		closeTag = "Review the reported results: verify files, diffs, or tests and look for gaps. If follow-up or fixes are needed, delegate the next wave by mentioning @alias/@all in your BEGIN/END reply. If everything is verified complete, deliver the final consolidated summary WITHOUT bare @alias/@all mentions (omit @ or wrap in backticks like `@alias`).\n</delegation_report>\n"
	}
	remaining := budget - b.Len() - len(closeTag)
	if remaining < 64 {
		b.WriteString(closeTag)
		return b.String()
	}

	if rootMsg != nil {
		rootLimit := min(512, remaining/4)
		rootOpen := fmt.Sprintf("Round objective (#%d): ", rootMsg.GroupSeq)
		if rootLimit > len(rootOpen)+16 {
			b.WriteString(rootOpen)
			b.WriteString(EscapedBody(rootMsg.Body, rootLimit-len(rootOpen)))
			b.WriteString("\n")
			remaining = budget - b.Len() - len(closeTag)
		}
	}

	type renderedEntry struct {
		summary string
		tag     string
		open    string
		close   string
		rawBody string
	}
	entries := make([]renderedEntry, 0, len(items))
	for _, it := range items {
		if it.TaskID != "" {
			st := it.ItemStatus
			if st == "" {
				st = "pending"
			}
			e := renderedEntry{
				summary: fmt.Sprintf("- task %s (%s): %s", it.TaskID, it.MemberAlias, st),
			}
			if it.ResultMsgCode != "" {
				if m, ok := msgByCode[it.ResultMsgCode]; ok {
					e.tag = "task_result"
					e.open = fmt.Sprintf("<task_result task=\"%s\" code=\"%s\" untrusted=\"true\">\n", html.EscapeString(it.TaskID), html.EscapeString(m.Code))
					e.close = "\n</task_result>\n"
					e.rawBody = m.Body
				}
			}
			entries = append(entries, e)
			continue
		}
		d, ok := dispByID[it.DispatchID]
		if !ok {
			entries = append(entries, renderedEntry{
				summary: fmt.Sprintf("- @%s: unknown (dispatch %s)", it.MemberAlias, it.DispatchID),
			})
			continue
		}
		switch d.Status {
		case group.DispatchReplied:
			e := renderedEntry{
				summary: fmt.Sprintf("- @%s: replied (#%d)", d.MemberAlias, d.ReplyMsgSeq),
			}
			var m group.Message
			var hasMsg bool
			if d.ReplyMsgSeq > 0 {
				m, hasMsg = msgBySeq[d.ReplyMsgSeq]
			}
			if !hasMsg {
				for i := len(r.Messages) - 1; i >= 0; i-- {
					cand := r.Messages[i]
					if cand.ReplyToCode == batch.TriggerMsgCode && cand.SenderType == group.SenderAgent && cand.SenderAlias == d.MemberAlias {
						m = cand
						hasMsg = true
						break
					}
				}
			}
			if hasMsg {
				e.tag = "peer_message"
				e.open = fmt.Sprintf("<peer_message seq=\"%d\" code=\"%s\" from=\"@%s\" untrusted=\"true\">\n", m.GroupSeq, html.EscapeString(m.Code), html.EscapeString(m.SenderAlias))
				e.close = "\n</peer_message>\n"
				e.rawBody = m.Body
			}
			entries = append(entries, e)
		case group.DispatchSkipped:
			reason := ""
			if strings.TrimSpace(d.ErrorText) != "" {
				reason = " (" + html.EscapeString(d.ErrorText) + ")"
			}
			entries = append(entries, renderedEntry{
				summary: fmt.Sprintf("- @%s: skipped%s", d.MemberAlias, reason),
			})
		case group.DispatchFailed:
			reason := ""
			if strings.TrimSpace(d.ErrorText) != "" {
				reason = " (" + html.EscapeString(d.ErrorText) + ")"
			}
			entries = append(entries, renderedEntry{
				summary: fmt.Sprintf("- @%s: failed%s", d.MemberAlias, reason),
			})
		case group.DispatchTimeout:
			entries = append(entries, renderedEntry{
				summary: fmt.Sprintf("- @%s: timeout", d.MemberAlias),
			})
		default:
			entries = append(entries, renderedEntry{
				summary: fmt.Sprintf("- @%s: %s", d.MemberAlias, d.Status),
			})
		}
	}

	b.WriteString("Delegated outcomes:\n")
	for _, e := range entries {
		b.WriteString(e.summary)
		b.WriteString("\n")
	}
	remaining = budget - b.Len() - len(closeTag)

	bodyCount := 0
	for _, e := range entries {
		if e.tag != "" {
			bodyCount++
		}
	}
	if bodyCount > 0 && remaining > 0 {
		left := bodyCount
		for _, e := range entries {
			if e.tag == "" {
				continue
			}
			share := remaining / left
			limit := share - len(e.open) - len(e.close)
			if limit >= 24 {
				body := EscapedBody(e.rawBody, limit)
				entry := e.open + body + e.close
				if len(entry) <= remaining {
					b.WriteString(entry)
					remaining -= len(entry)
				}
			}
			left--
		}
	}
	b.WriteString(closeTag)
	return b.String()
}

// ANSIEscapeRe matches ANSI CSI escape sequences for stripping terminal output.
var ANSIEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// IsChromeOrDividerLine reports whether line consists predominantly of terminal
// box-drawing or divider characters.
func IsChromeOrDividerLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	chromeChars := 0
	total := 0
	for _, r := range t {
		total++
		switch r {
		case '─', '━', '═', '│', '┃', '╭', '╮', '╰', '╯', '┌', '┐', '└', '┘', '├', '┤', '┬', '┴', '┼', '░', '▒', '▓', '▀', '▄', '█', '-', '=', '_':
			chromeChars++
		}
	}
	return total >= 3 && chromeChars*10 >= total*7
}

// IsBarePromptLine reports whether a trimmed line is a bare interactive shell prompt.
func IsBarePromptLine(t string) bool {
	return t == ">" || t == "❯" || t == "$" || t == "%" || t == ">>>"
}

// ExtractPTYReplyDelta extracts and cleans the newly appended assistant output
// between beforeText and afterText, stripping ANSI sequences, echoed trigger
// lines, and terminal box-drawing chrome.
func ExtractPTYReplyDelta(beforeText, afterText, triggerLine string, maxCaptureBytes int) string {
	cleanAfter := ANSIEscapeRe.ReplaceAllString(afterText, "")
	afterLines := strings.Split(strings.ReplaceAll(cleanAfter, "\r\n", "\n"), "\n")
	// Never publish history, the roster or the submitted envelope as a
	// response. A missing or ambiguous echo is a failed capture.
	trigTrim := strings.TrimSpace(triggerLine)
	if trigTrim == "" || strings.Contains(beforeText, trigTrim) {
		return ""
	}
	startIdx := -1
	for i, line := range afterLines {
		if strings.Contains(line, trigTrim) {
			if startIdx >= 0 {
				return ""
			}
			startIdx = i + 1
		}
	}
	if startIdx < 0 {
		return ""
	}
	var out []string
	for i := startIdx; i < len(afterLines); i++ {
		line := strings.TrimRight(afterLines[i], " \t")
		t := strings.TrimSpace(line)
		if t != "" && trigTrim != "" && (strings.Contains(t, trigTrim) || (len(trigTrim) > 40 && strings.Contains(t, trigTrim[:40]))) {
			continue
		}
		if IsChromeOrDividerLine(line) || IsBarePromptLine(t) {
			continue
		}
		out = append(out, line)
	}

	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}

	joined := strings.Join(out, "\n")
	if maxCaptureBytes > 0 && len(joined) > maxCaptureBytes {
		joined = strings.ToValidUTF8(joined[len(joined)-maxCaptureBytes:], "")
		if !utf8.ValidString(joined) {
			joined = strings.ToValidUTF8(joined, "")
		}
	}
	return strings.TrimSpace(joined)
}
