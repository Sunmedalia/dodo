package core

import (
	"strings"

	"dodo/internal/group"
)

// Codex and AGY may run in a sandbox. Only collect the explicitly
// delimited answer for this dispatch, never the terminal's surrounding text.
func markedGroupReply(id, before, after string) string {
	body, complete := parseMarkedGroupReply(id, before, after)
	if !complete {
		return ""
	}
	return body
}

func hasCodexFooter(lines []string) bool {
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "›") || strings.Contains(line, "esc to interrupt") {
			return true
		}
	}
	return false
}

func hasCodexIdlePrompt(lines []string) bool {
	sawPrompt := false
	for _, line := range lines {
		if strings.Contains(line, "esc to interrupt") {
			return false
		}
		if strings.HasPrefix(strings.TrimSpace(line), "›") {
			sawPrompt = true
		}
	}
	return sawPrompt
}

func stripMarkedPromptEcho(id, after string) (string, bool) {
	start, pass := "BEGIN-"+id, "PASS-"+id
	clean := strings.ReplaceAll(ansiEscapeRe.ReplaceAllString(after, ""), "\r\n", "\n")
	if tag := `dispatch="` + id + `"`; strings.Contains(clean, tag) {
		if idx := strings.Index(clean, tag); idx >= 0 {
			rest := clean[idx:]
			if endTag := strings.Index(rest, "</group_context>"); endTag >= 0 {
				clean = rest[endTag+len("</group_context>"):]
			} else {
				// Codex may collapse a long echoed prompt or wrap </group_context>.
				// Jump to an assistant bullet marker line when present, or skip the
				// dispatch header line if no prompt instruction text leaked into rest.
				found := false
				offset := 0
				for _, line := range strings.SplitAfter(rest, "\n") {
					trimmed := strings.TrimSpace(line)
					if strings.HasPrefix(trimmed, "• ") || strings.HasPrefix(trimmed, "● ") {
						label := strings.Trim(trimmed, " │┃●•><▸·`*")
						if label == start || label == pass || strings.HasPrefix(label, pass+":") || strings.HasPrefix(label, pass+" ") {
							clean = rest[offset:]
							found = true
							break
						}
					}
					offset += len(line)
				}
				if !found {
					if !strings.Contains(rest, "Dodo captures your final answer") &&
						!strings.Contains(rest, "alone first") &&
						!strings.Contains(rest, "alone last") &&
						!strings.Contains(rest, "instead of BEGIN/END") &&
						!strings.Contains(rest, pass+": <") {
						if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
							clean = rest[nl+1:]
							found = true
						}
					}
				}
				if !found {
					return "", false
				}
			}
		}
	} else if endTag := strings.LastIndex(clean, "</group_context>"); endTag >= 0 {
		// Even when the opening dispatch="<id>" line scrolled off-screen, trim
		// everything through the closing </group_context> prompt boundary.
		clean = clean[endTag+len("</group_context>"):]
	}
	return clean, true
}

func parseMarkedGroupReply(id, before, after string) (string, bool) {
	start, end := "BEGIN-"+id, "END-"+id
	if id == "" || strings.Contains(before, start) || !strings.Contains(after, start) {
		return "", false
	}
	clean, ok := stripMarkedPromptEcho(id, after)
	if !ok {
		return "", false
	}
	var lines []string
	opened, closed := false, false
	codexBullet := false
	for _, line := range strings.Split(clean, "\n") {
		label := strings.Trim(strings.TrimSpace(line), " │┃●•><▸·`*")
		switch label {
		case start:
			if opened {
				// Codex can move an unfinished frame into scrollback while
				// repainting. Only restart after visible UI chrome. Two
				// completed replies or nested markers remain ambiguous.
				if closed || !hasCodexFooter(lines) {
					return "", false
				}
				lines = lines[:0]
			}
			opened = true
			codexBullet = strings.HasPrefix(strings.TrimSpace(line), "• ")
		case end:
			if !opened || closed {
				return "", false
			}
			closed = true
		default:
			if opened && !closed {
				if codexBullet {
					line = strings.TrimPrefix(line, "  ")
				}
				lines = append(lines, line)
			}
		}
	}
	if !closed {
		// A live screen also contains the spinner, input box and footer.
		// Only show the part above them while the answer is incomplete.
		for i, line := range lines {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "›") || strings.Contains(t, "esc to interrupt") || isChromeOrDividerLine(t) {
				lines = lines[:i]
				break
			}
		}
	}
	body := strings.TrimSpace(strings.Join(lines, "\n"))
	if body == "" || len(body) > group.MaxMessageBytes || strings.Contains(body, "</group_context>") {
		return "", false
	}
	return body, closed
}

// parseMarkedGroupPass recognizes an explicit PASS-<dispatch> opt-out marker
// from sandboxed Codex/AGY turns. If BEGIN-<dispatch> appears in the same
// output, the reply takes precedence and this returns ok=false.
func parseMarkedGroupPass(id, before, after string) (reason string, ok bool) {
	return parseMarkedGroupPassMode(id, before, after, false)
}

// parseMarkedGroupPassComplete waits until Codex shows an idle composer prompt
// after the PASS marker so live streaming output never truncates the reason
// or unlocks the pane before Codex finishes its turn.
func parseMarkedGroupPassComplete(id, before, after string) (reason string, ok bool) {
	return parseMarkedGroupPassMode(id, before, after, true)
}

func parseMarkedGroupPassMode(id, before, after string, requireIdleFooter bool) (reason string, ok bool) {
	pass := "PASS-" + id
	start := "BEGIN-" + id
	if id == "" || strings.Contains(before, pass) || !strings.Contains(after, pass) {
		return "", false
	}
	clean, stripped := stripMarkedPromptEcho(id, after)
	if !stripped || !strings.Contains(clean, pass) {
		return "", false
	}
	lines := strings.Split(clean, "\n")
	matched := false
	matchIdx := -1
	for i, line := range lines {
		label := strings.Trim(strings.TrimSpace(line), " │┃●•><▸·`*")
		if label == start {
			// A reply block always wins over a pass marker in the same turn.
			return "", false
		}
		if matched {
			continue
		}
		switch {
		case label == pass:
			// Guard against wrapped prompt echo where "on its own line" follows on the next line.
			wrappedEcho := false
			for j := i + 1; j < len(lines); j++ {
				nxt := strings.TrimSpace(lines[j])
				if nxt == "" {
					continue
				}
				if strings.HasPrefix(nxt, "on its own line") {
					wrappedEcho = true
				}
				break
			}
			if wrappedEcho {
				continue
			}
			matched = true
			matchIdx = i
			reason = ""
		case strings.HasPrefix(label, pass+":") || strings.HasPrefix(label, pass+" "):
			cand := strings.TrimSpace(strings.TrimPrefix(label[len(pass):], ":"))
			if strings.Contains(cand, "instead of BEGIN/END") ||
				strings.Contains(cand, "on its own line") ||
				strings.Contains(cand, "</group_context>") ||
				strings.Contains(cand, "<short reason>") ||
				strings.Contains(cand, "<reason>") {
				continue
			}
			matched = true
			matchIdx = i
			reason = cand
		}
	}
	if !matched {
		return "", false
	}
	if requireIdleFooter && !hasCodexIdlePrompt(lines[matchIdx+1:]) {
		return "", false
	}
	if len(reason) > 240 {
		reason = truncateUTF8(reason, 240)
	}
	return reason, true
}

func hasMarkedGroupOutcome(id, before, text string) bool {
	if markedGroupReply(id, before, text) != "" {
		return true
	}
	_, ok := parseMarkedGroupPass(id, before, text)
	return ok
}

func (d *groupDispatcher) updateGroupPreview(uid, id, body string) {
	d.mu.Lock()
	entry, ok := d.pendingCtx[uid]
	changed := ok && entry.dispatchID == id && entry.preview != body
	if changed {
		entry.preview = body
		d.pendingCtx[uid] = entry
	}
	d.mu.Unlock()
	if changed {
		d.mgr.emitStreamPaint()
	}
}

// GroupReplyPreview is transient. It is never stored, sent to peers, or used
// as the parent of a reply. Cancellation removes it with the pending turn.
func (m *WorkspaceManager) GroupReplyPreview(dispatch group.Dispatch) string {
	m.groups.mu.Lock()
	d := m.groups.dispatcher
	m.groups.mu.Unlock()
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if entry, ok := d.pendingCtx[dispatch.PaneUID]; ok && entry.dispatchID == dispatch.ID {
		return entry.preview
	}
	return ""
}
