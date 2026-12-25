package grouporch

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/core/agentctrl"
	"dodo/internal/group"
	"dodo/internal/textutil"
)

// MarkedGroupReply extracts a completed BEGIN-<id>..END-<id> reply body for
// sandboxed external CLIs (Codex/AGY), returning "" unless cleanly closed.
func MarkedGroupReply(id, before, after string) string {
	body, complete := ParseMarkedGroupReply(id, before, after)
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

// ParseMarkedGroupReply extracts the body between BEGIN-<id> and END-<id> and
// reports whether the closing marker was observed.
func ParseMarkedGroupReply(id, before, after string) (string, bool) {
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

// ParseMarkedGroupPass recognizes an explicit PASS-<dispatch> opt-out marker
// from sandboxed Codex/AGY turns. If BEGIN-<dispatch> appears in the same
// output, the reply takes precedence and this returns ok=false.
func ParseMarkedGroupPass(id, before, after string) (reason string, ok bool) {
	return parseMarkedGroupPassMode(id, before, after, false)
}

// ParseMarkedGroupPassComplete waits until Codex shows an idle composer prompt
// after the PASS marker so live streaming output never truncates the reason
// or unlocks the pane before Codex finishes its turn.
func ParseMarkedGroupPassComplete(id, before, after string) (reason string, ok bool) {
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
	if MarkedGroupReply(id, before, text) != "" {
		return true
	}
	_, ok := ParseMarkedGroupPass(id, before, text)
	return ok
}

func (d *Dispatcher) updateGroupPreview(uid, id, body string) {
	d.mu.Lock()
	entry, ok := d.pendingCtx[uid]
	changed := ok && entry.dispatchID == id && entry.preview != body
	if changed {
		entry.preview = body
		d.pendingCtx[uid] = entry
	}
	d.mu.Unlock()
	if changed && d.svc != nil && d.svc.rt != nil {
		d.svc.rt.EmitStreamPaint()
	}
}

func (d *Dispatcher) updateGroupActivity(uid, id, activity string) {
	d.mu.Lock()
	entry, ok := d.pendingCtx[uid]
	changed := ok && entry.dispatchID == id && entry.activity != activity
	if changed {
		entry.activity = activity
		d.pendingCtx[uid] = entry
	}
	d.mu.Unlock()
	if changed && d.svc != nil && d.svc.rt != nil {
		d.svc.rt.EmitStreamPaint()
	}
}

// ExtractExternalLiveActivity extracts the most recent meaningful progress or
// thinking status line emitted after the group prompt boundary, excluding
// echoed prompt text, terminal chrome, composer prompts, and delivery markers.
func ExtractExternalLiveActivity(dispID, agentID, before, after string) string {
	_ = agentID
	cleanAfter := strings.ReplaceAll(ansiEscapeRe.ReplaceAllString(after, ""), "\r\n", "\n")
	if cleanAfter == "" {
		return ""
	}
	cleanBefore := strings.ReplaceAll(ansiEscapeRe.ReplaceAllString(before, ""), "\r\n", "\n")
	if cleanAfter == cleanBefore {
		return ""
	}
	useBeforeTail := false
	if idx := strings.LastIndex(cleanAfter, "</group_context>"); idx >= 0 {
		cleanAfter = cleanAfter[idx+len("</group_context>"):]
	} else if dispID != "" {
		if idx := strings.LastIndex(cleanAfter, `dispatch="`+dispID+`"`); idx >= 0 {
			rest := cleanAfter[idx:]
			if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
				cleanAfter = rest[nl+1:]
			} else {
				return ""
			}
		} else if cleanBefore != "" && strings.HasPrefix(cleanAfter, cleanBefore) {
			cleanAfter = cleanAfter[len(cleanBefore):]
		} else {
			useBeforeTail = true
		}
	} else if cleanBefore != "" && strings.HasPrefix(cleanAfter, cleanBefore) {
		cleanAfter = cleanAfter[len(cleanBefore):]
	} else {
		useBeforeTail = true
	}

	var beforeTail map[string]bool
	if useBeforeTail && cleanBefore != "" {
		beforeLines := strings.Split(cleanBefore, "\n")
		beforeTail = make(map[string]bool, 25)
		for i := len(beforeLines) - 1; i >= 0 && len(beforeTail) < 25; i-- {
			if bl := strings.TrimSpace(beforeLines[i]); bl != "" {
				beforeTail[bl] = true
			}
		}
	}

	lines := strings.Split(cleanAfter, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		raw := strings.TrimSpace(lines[i])
		if raw == "" {
			continue
		}
		if beforeTail != nil && beforeTail[raw] {
			continue
		}
		if isChromeOrDividerLine(raw) || isBarePromptLine(raw) {
			continue
		}
		if strings.HasPrefix(raw, "›") || strings.HasPrefix(raw, "❯") {
			continue
		}
		low := strings.ToLower(raw)
		if strings.Contains(low, "esc to interrupt") ||
			strings.Contains(low, "? for shortcuts") ||
			strings.Contains(low, "context left") ||
			strings.Contains(low, "% left") ||
			strings.Contains(low, "[pasted content") ||
			strings.Contains(low, "shift+tab") ||
			strings.Contains(low, "ctrl+c to") ||
			strings.Contains(low, "esc to cancel") ||
			strings.Contains(low, "enter to confirm") ||
			strings.Contains(low, "enter to select") ||
			strings.Contains(raw, "BEGIN-gdsp_") ||
			strings.Contains(raw, "END-gdsp_") ||
			strings.Contains(raw, "PASS-gdsp_") ||
			strings.Contains(raw, "<group_context") ||
			strings.Contains(raw, "</group_context>") ||
			strings.Contains(raw, "Dodo captures your final answer") ||
			strings.Contains(raw, "instead of BEGIN/END") {
			continue
		}
		trimmed := strings.TrimLeft(raw, "•●⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◦·-*│┃ ")
		trimmed = strings.Join(strings.Fields(trimmed), " ")
		if trimmed == "" || len([]rune(trimmed)) < 2 {
			continue
		}
		rs := []rune(trimmed)
		if len(rs) > 120 {
			return string(rs[:119]) + "…"
		}
		return trimmed
	}
	return ""
}

// GroupDispatchLive is a transient, read-only snapshot of an in-flight group
// dispatch (native agent or external CLI) for rendering live thinking, tool,
// streaming reply, and permission cards in the group chat timeline.
type GroupDispatchLive struct {
	DispatchID      string
	MemberID        string
	MemberAlias     string
	AgentID         string
	PaneUID         string
	TriggerMsgCode  string
	Status          string // queued | delivering | working | permission
	Phase           string // queued | delivering | thinking | tool | writing | permission
	PhaseLabel      string
	ThinkingPreview string
	ToolSummary     string
	ReplyPreview    string
	PermissionText  string
	StartedAt       time.Time
}

func firstNonEmpty(values ...string) string {
	return textutil.FirstNonEmptyTrimmed(values...)
}

func formatLiveToolSummary(act agentctrl.NativeTurnActivity) string {
	var parts []string
	if act.ActiveTool != "" {
		parts = append(parts, act.ActiveTool)
	}
	var counts []string
	if act.Reads == 1 {
		counts = append(counts, "1 file")
	} else if act.Reads > 1 {
		counts = append(counts, fmt.Sprintf("%d files", act.Reads))
	}
	if act.Searches == 1 {
		counts = append(counts, "1 search")
	} else if act.Searches > 1 {
		counts = append(counts, fmt.Sprintf("%d searches", act.Searches))
	}
	if len(counts) == 0 && act.CompletedTools > 0 {
		if act.CompletedTools == 1 {
			counts = append(counts, "1 tool")
		} else {
			counts = append(counts, fmt.Sprintf("%d tools", act.CompletedTools))
		}
	}
	if len(counts) > 0 {
		parts = append(parts, strings.Join(counts, ", "))
	}
	return strings.Join(parts, " · ")
}

// GroupDispatchLiveState returns transient live telemetry for an active dispatch.
// Locks are strictly acquired and released sequentially to eliminate lock-order inversions.
func (s *Service) GroupDispatchLiveState(dispatch group.Dispatch) GroupDispatchLive {
	live := GroupDispatchLive{
		DispatchID:     dispatch.ID,
		MemberID:       dispatch.MemberID,
		MemberAlias:    dispatch.MemberAlias,
		PaneUID:        dispatch.PaneUID,
		TriggerMsgCode: dispatch.TriggerMsgCode,
		Status:         dispatch.Status,
		StartedAt:      dispatch.StartedAt,
	}
	if live.StartedAt.IsZero() {
		live.StartedAt = dispatch.CreatedAt
	}
	if s == nil || s.panes == nil {
		live.Phase = "thinking"
		live.PhaseLabel = "Thinking…"
		return live
	}

	// 1. Read dispatcher pointer under s.state.mu.
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()

	// 2. Read pending preview/activity under d.mu.
	var entry pendingCtxEntry
	var hasEntry bool
	if d != nil {
		d.mu.Lock()
		if e, ok := d.pendingCtx[dispatch.PaneUID]; ok && e.dispatchID == dispatch.ID {
			entry = e
			hasEntry = true
		}
		d.mu.Unlock()
	}

	// 3. Resolve pane controller & copied external/detected status via PaneHost.
	var kind PaneKind
	var agentCtrl *agentctrl.AgentController
	var extCopy *ExternalAgentInfo
	var detBlocked bool
	var detPrompt string
	if strings.TrimSpace(dispatch.PaneUID) != "" {
		if info, ok := s.panes.ResolvePane(dispatch.PaneUID); ok {
			kind = info.Kind
			agentCtrl = info.Agent
			if info.External != nil {
				c := *info.External
				extCopy = &c
				live.AgentID = c.Agent
			}
			if info.Detected != nil {
				if live.AgentID == "" {
					live.AgentID = info.Detected.Agent
				}
				detBlocked = info.Detected.ScreenBlocked
				detPrompt = info.Detected.PromptLine
			}
		}
	}

	// 4. Query native AgentController outside all host/dispatcher locks.
	var nativeAct agentctrl.NativeTurnActivity
	isNative := kind == PaneKindAgent && agentCtrl != nil
	if isNative {
		nativeAct = agentCtrl.LiveTurnActivity()
		if live.StartedAt.IsZero() && !nativeAct.StartedAt.IsZero() {
			live.StartedAt = nativeAct.StartedAt
		}
	}

	switch dispatch.Status {
	case group.DispatchQueued:
		live.Phase = "queued"
		live.PhaseLabel = "Queued"
		return live
	case group.DispatchDelivering:
		live.Phase = "delivering"
		live.PhaseLabel = "Delivering…"
		return live
	}

	if isNative {
		live.ToolSummary = formatLiveToolSummary(nativeAct)
		if dispatch.Status == group.DispatchPermission || nativeAct.PermissionTitle != "" {
			live.Phase = "permission"
			live.PhaseLabel = "Needs approval"
			live.PermissionText = firstNonEmpty(nativeAct.PermissionTitle, nativeAct.PermissionTool, nativeAct.PermissionDetail, dispatch.ErrorText, "Waiting for approval")
			return live
		}
		if strings.TrimSpace(nativeAct.StreamingReply) != "" {
			live.Phase = "writing"
			live.PhaseLabel = "Writing…"
			live.ReplyPreview = nativeAct.StreamingReply
			live.ThinkingPreview = nativeAct.ThinkingText
			return live
		}
		if nativeAct.ActiveTool != "" {
			live.Phase = "tool"
			live.PhaseLabel = nativeAct.ActiveTool
			live.ThinkingPreview = nativeAct.ThinkingText
			return live
		}
		if nativeAct.ThinkingActive || strings.TrimSpace(nativeAct.ThinkingText) != "" {
			live.Phase = "thinking"
			live.PhaseLabel = "Thinking…"
			live.ThinkingPreview = nativeAct.ThinkingText
			return live
		}
		live.Phase = "thinking"
		if nativeAct.State == "verifying" {
			live.PhaseLabel = "Verifying…"
		} else {
			live.PhaseLabel = "Thinking…"
		}
		return live
	}

	// External CLI / terminal / unbound member.
	if hasEntry {
		live.ReplyPreview = entry.preview
	}
	extMsg := ""
	extTool := ""
	extState := ""
	if extCopy != nil {
		extMsg = strings.TrimSpace(extCopy.Message)
		extTool = strings.TrimSpace(extCopy.Tool)
		extState = extCopy.State
	}
	if dispatch.Status == group.DispatchPermission || extState == "permission" || (detBlocked && strings.TrimSpace(live.ReplyPreview) == "") {
		live.Phase = "permission"
		live.PhaseLabel = "Needs approval"
		live.PermissionText = firstNonEmpty(dispatch.ErrorText, detPrompt, extMsg, "Waiting for approval")
		return live
	}
	if strings.TrimSpace(live.ReplyPreview) != "" {
		live.Phase = "writing"
		live.PhaseLabel = "Writing…"
		return live
	}
	if extTool != "" {
		live.Phase = "tool"
		live.PhaseLabel = extTool
		live.ToolSummary = extTool
		if hasEntry {
			live.ThinkingPreview = firstNonEmpty(entry.activity, extMsg)
		} else {
			live.ThinkingPreview = extMsg
		}
		return live
	}
	if hasEntry && strings.TrimSpace(entry.activity) != "" {
		live.Phase = "thinking"
		live.PhaseLabel = "Thinking…"
		live.ThinkingPreview = entry.activity
		return live
	}
	if extMsg != "" {
		live.Phase = "thinking"
		live.PhaseLabel = "Thinking…"
		live.ThinkingPreview = extMsg
		return live
	}
	live.Phase = "thinking"
	live.PhaseLabel = "Thinking…"
	return live
}

// GroupReplyPreview is transient. It is never stored, sent to peers, or used
// as the parent of a reply. Cancellation removes it with the pending turn.
func (s *Service) GroupReplyPreview(dispatch group.Dispatch) string {
	if s == nil {
		return ""
	}
	s.state.mu.Lock()
	d := s.state.dispatcher
	s.state.mu.Unlock()
	if d != nil {
		d.mu.Lock()
		if entry, ok := d.pendingCtx[dispatch.PaneUID]; ok && entry.dispatchID == dispatch.ID {
			preview := entry.preview
			d.mu.Unlock()
			return preview
		}
		d.mu.Unlock()
	}
	return ""
}
