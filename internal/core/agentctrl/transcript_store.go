package agentctrl

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"dodo/internal/config"
)

// transcriptStore owns the conversation transcript items, immutable snapshot
// caching, streaming text/thinking deltas, tool call lookup/tracking, collapse
// toggles, summaries, diff annotations, and history replay.
//
// All *Locked methods require the caller to hold t.ctrl.mu (RLock for read-only
// helpers, Lock for mutators).
type transcriptStore struct {
	ctrl      *AgentController
	items     []TranscriptItem
	itemsVer  uint64
	itemsSnap atomic.Pointer[cachedItemsSnap]
	itemSeq   int
	watchers  changeWatchHub
}

func (t *transcriptStore) init(ctrl *AgentController) {
	t.ctrl = ctrl
}

func (t *transcriptStore) markItemsDirtyLocked() {
	t.itemsVer++
}

func (t *transcriptStore) lenLocked() int {
	return len(t.items)
}

func (t *transcriptStore) hasItemsLocked() bool {
	return len(t.items) > 0
}

func (t *transcriptStore) clearLocked() {
	t.items = nil
	t.markItemsDirtyLocked()
}

func (t *transcriptStore) replaceItemsLocked(items []TranscriptItem) {
	t.items = append([]TranscriptItem(nil), items...)
	t.markItemsDirtyLocked()
}

func (t *transcriptStore) appendItemLocked(it TranscriptItem) {
	t.itemSeq++
	if it.ID == "" {
		it.ID = fmt.Sprintf("msg-%d", t.itemSeq)
	}
	t.items = append(t.items, it)
	t.markItemsDirtyLocked()
}

func (t *transcriptStore) appendSystemLocked(msg string) {
	t.appendItemLocked(TranscriptItem{
		Kind:      ItemSystem,
		Text:      msg,
		CreatedAt: time.Now(),
	})
}

func (t *transcriptStore) appendErrorLocked(msg string) {
	t.appendItemLocked(TranscriptItem{
		Kind:      ItemError,
		Text:      msg,
		CreatedAt: time.Now(),
	})
}

func (t *transcriptStore) appendDeltaLocked(kind ItemKind, text, stepID string) {
	if text == "" {
		return
	}
	if n := len(t.items); n > 0 && t.items[n-1].Kind == kind && t.items[n-1].StepID == stepID && !t.items[n-1].Finished {
		t.items[n-1].Text += text
		t.markItemsDirtyLocked()
		return
	}
	t.appendItemLocked(TranscriptItem{
		Kind:      kind,
		StepID:    stepID,
		Text:      text,
		Collapsed: kind == ItemThinking,
		CreatedAt: time.Now(),
	})
}

func (t *transcriptStore) startThinkingLocked(stepID string, ui config.AgentUIConfig) {
	if n := len(t.items); n == 0 || t.items[n-1].Kind != ItemThinking || t.items[n-1].Finished {
		t.appendItemLocked(TranscriptItem{
			Kind:      ItemThinking,
			StepID:    stepID,
			Collapsed: ui.EffectiveThinkingDisplay() == config.ThinkingDisplayCollapsed,
			CreatedAt: time.Now(),
		})
	}
}

func (t *transcriptStore) appendThinkingDeltaLocked(text, stepID string, ui config.AgentUIConfig) {
	if text == "" {
		return
	}
	t.appendDeltaLocked(ItemThinking, text, stepID)
	if n := len(t.items); n > 0 && t.items[n-1].Kind == ItemThinking && !t.items[n-1].Manual {
		nextCollapsed := ui.EffectiveThinkingDisplay() == config.ThinkingDisplayCollapsed
		if t.items[n-1].Collapsed != nextCollapsed {
			t.items[n-1].Collapsed = nextCollapsed
			t.markItemsDirtyLocked()
		}
	}
}

func (t *transcriptStore) finishThinkingEventLocked(stepID string, durMs int64, redacted bool, ui config.AgentUIConfig) {
	found := false
	for i := len(t.items) - 1; i >= 0; i-- {
		it := &t.items[i]
		if it.Kind == ItemThinking && !it.Finished {
			found = true
			it.Finished = true
			it.DurationMs = durMs
			if !it.Manual {
				it.Collapsed = ui.EffectiveThinkingDisplay() != config.ThinkingDisplayExpanded
			}
			if redacted {
				if strings.TrimSpace(it.Text) == "" {
					it.Text = "[Encrypted reasoning (redacted)]"
				}
				if !it.Manual {
					it.Collapsed = true
				}
			}
			t.markItemsDirtyLocked()
			break
		}
	}
	if !found && redacted {
		t.appendItemLocked(TranscriptItem{
			Kind:       ItemThinking,
			StepID:     stepID,
			Text:       "[Encrypted reasoning (redacted)]",
			Finished:   true,
			DurationMs: durMs,
			Collapsed:  true,
			CreatedAt:  time.Now(),
		})
	}
}

func (t *transcriptStore) finishOpenThinkingLocked(ui config.AgentUIConfig) {
	changed := false
	for i := range t.items {
		it := &t.items[i]
		if it.Kind == ItemThinking && !it.Finished {
			it.Finished = true
			if it.DurationMs == 0 && !it.CreatedAt.IsZero() {
				it.DurationMs = time.Since(it.CreatedAt).Milliseconds()
			}
			if !it.Manual {
				it.Collapsed = ui.EffectiveThinkingDisplay() != config.ThinkingDisplayExpanded
			}
			changed = true
		}
	}
	if changed {
		t.markItemsDirtyLocked()
	}
}

func (t *transcriptStore) finishOpenAssistantLocked(fromIdx int) {
	for i := len(t.items) - 1; i >= fromIdx; i-- {
		if t.items[i].Kind == ItemAssistant && !t.items[i].Finished {
			t.items[i].Finished = true
			t.markItemsDirtyLocked()
		}
	}
}

func (t *transcriptStore) finalizeTurnItemsLocked(ui config.AgentUIConfig) {
	t.finishOpenThinkingLocked(ui)
	for i := range t.items {
		it := &t.items[i]
		if it.Kind == ItemAssistant && !it.Finished {
			it.Finished = true
			t.markItemsDirtyLocked()
		}
		if it.ToolStatus == "running" {
			it.ToolStatus = "stopped"
			t.markItemsDirtyLocked()
		}
	}
}

func (t *transcriptStore) latestAssistantReplyLocked(fromIdx int) string {
	for i := len(t.items) - 1; i >= fromIdx; i-- {
		if t.items[i].Kind == ItemAssistant && strings.TrimSpace(t.items[i].Text) != "" {
			return t.items[i].Text
		}
	}
	return ""
}

func (t *transcriptStore) resetStepLocked(messageID string) {
	if messageID == "" {
		return
	}
	kept := t.items[:0]
	for _, it := range t.items {
		if it.StepID == messageID {
			continue
		}
		kept = append(kept, it)
	}
	t.items = kept
	t.markItemsDirtyLocked()
}

func (t *transcriptStore) upsertToolCallLocked(id, name, title, status, detail string, durMs int64) *TranscriptItem {
	for i := len(t.items) - 1; i >= 0; i-- {
		if t.items[i].Kind == ItemToolCall && t.items[i].ID == id && id != "" {
			if title != "" {
				t.items[i].Title = title
			}
			if name != "" {
				t.items[i].ToolName = name
			}
			if status != "" {
				t.items[i].ToolStatus = status
			}
			if detail != "" {
				t.items[i].Detail = detail
			}
			if durMs > 0 {
				t.items[i].DurationMs = durMs
			}
			t.markItemsDirtyLocked()
			return &t.items[i]
		}
	}
	t.appendItemLocked(TranscriptItem{
		ID:         id,
		Kind:       ItemToolCall,
		ToolName:   name,
		Title:      title,
		ToolStatus: status,
		Detail:     detail,
		DurationMs: durMs,
		Collapsed:  true,
		CreatedAt:  time.Now(),
	})
	return &t.items[len(t.items)-1]
}

func (t *transcriptStore) handleSubagentStartLocked(sessionSeq int, ev AgentBackendEvent) {
	subKey := fmt.Sprintf("%d/sub/%s", sessionSeq, ev.SubagentID)
	title := strings.SplitN(ev.Text, "\n", 2)[0]
	t.upsertToolCallLocked(subKey, "agent", "Agent · "+ev.SubagentRole+" · "+title, "running", boundedDetail(ev.Text), 0)
}

func (t *transcriptStore) handleSubagentDoneLocked(sessionSeq int, ev AgentBackendEvent) {
	subKey := fmt.Sprintf("%d/sub/%s", sessionSeq, ev.SubagentID)
	status := "done"
	if ev.IsError {
		status = "failed"
	}
	label := ""
	switch ev.SubagentStatus {
	case "cancelled", "partial", "budget_exceeded":
		status = "stopped"
		label = strings.ReplaceAll(ev.SubagentStatus, "_", " ")
	case "failed":
		status = "failed"
	}
	it := t.upsertToolCallLocked(subKey, "agent", "", status, boundedDetail(ev.Text), 0)
	if label != "" {
		it.Title = "[" + label + "] " + it.Title
	}
	it.DurationMs = time.Since(it.CreatedAt).Milliseconds()
	if ev.IsError && !it.Manual {
		it.Collapsed = false
	}
}

func (t *transcriptStore) handleToolStartLocked(toolKey, root string, ev AgentBackendEvent) {
	title := ev.Title
	if ev.TurnID != "" || len(ev.RawInput) > 0 {
		title = NormalizeToolTitle(ev.ToolName, ev.Title, ev.RawInput, root, false)
	} else if title == "" {
		title = ev.ToolName
	}
	it := t.upsertToolCallLocked(toolKey, ev.ToolName, title, "running", "", 0)
	it.StepID = ev.MessageID
}

func (t *transcriptStore) handleToolUpdateLocked(toolKey, root string, ui config.AgentUIConfig, ev AgentBackendEvent) {
	title := NormalizeToolTitle(ev.ToolName, ev.Title, ev.RawInput, root, false)
	it := t.upsertToolCallLocked(toolKey, ev.ToolName, title, "running", boundedDetail(ev.TermTail), ev.DurationMs)
	if ui.EffectiveShowToolArgs() && len(ev.RawInput) > 0 {
		it.Args = boundedDetail(string(ev.RawInput))
	}
	if ev.TermTail != "" && !it.Manual {
		it.Collapsed = false
	}
}

func (t *transcriptStore) handleToolDoneLocked(toolKey, root string, ui config.AgentUIConfig, ev AgentBackendEvent) {
	st := "done"
	if ev.IsError || ev.Status == "failed" {
		st = "failed"
	}
	isErr := st == "failed"
	if ev.TurnID != "" || len(ev.RawInput) > 0 || len(ev.Diffs) > 0 || ev.TermTail != "" {
		title := NormalizeToolTitle(ev.ToolName, ev.Title, ev.RawInput, root, isErr)
		summary, cleanDetail := SummarizeToolResult(ev.ToolName, ev.Text, ev.TermTail, ev.Diffs, isErr)
		detail := boundedDetail(cleanDetail)
		isDiff := false
		diffLines := 0
		if len(ev.Diffs) > 0 && !isErr {
			if !strings.Contains(title, "(+") && !strings.Contains(title, "  +") {
				totalAdd, totalRem := 0, 0
				for _, d := range ev.Diffs {
					totalAdd += d.Added
					totalRem += d.Removed
				}
				title += fmt.Sprintf("  +%d −%d", totalAdd, totalRem)
			}
			if preview, nLines := formatToolDiffPreview(root, ev.Diffs, 80); preview != "" {
				detail = boundedDetail(preview)
				isDiff = true
				diffLines = nLines
			}
		}
		it := t.upsertToolCallLocked(toolKey, ev.ToolName, title, st, detail, ev.DurationMs)
		it.Summary = summary
		it.IsDiff = isDiff
		it.Finished = true
		if ui.EffectiveShowToolArgs() && len(ev.RawInput) > 0 {
			it.Args = boundedDetail(string(ev.RawInput))
		}
		if !it.Manual {
			it.Collapsed = !isErr && !(diffLines > 0 && diffLines <= 14)
		}
		return
	}
	detail := ev.Detail
	if detail == "" {
		detail = ev.Text
	}
	detail = boundedDetail(detail)
	it := t.upsertToolCallLocked(toolKey, ev.ToolName, ev.Title, st, detail, ev.DurationMs)
	it.Finished = true
	it.Summary = ev.Title
	if !it.Manual {
		it.Collapsed = !isErr
	}
}

func (t *transcriptStore) applyThinkingDisplayLocked(mode string) {
	for i := range t.items {
		it := &t.items[i]
		if it.Kind != ItemThinking || it.Manual {
			continue
		}
		if it.Finished {
			it.Collapsed = mode != config.ThinkingDisplayExpanded
		} else {
			it.Collapsed = mode == config.ThinkingDisplayCollapsed
		}
	}
	t.markItemsDirtyLocked()
}

// SetThinkingDisplay updates thinking display policy and refreshes non-manual items.
func (t *transcriptStore) SetThinkingDisplay(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !config.ValidThinkingDisplay(mode) {
		return fmt.Errorf("invalid thinking display %q (expected stream_collapse|expanded|collapsed|hidden)", mode)
	}
	if mode == "" {
		mode = config.ThinkingDisplayStreamCollapse
	}
	t.ctrl.mu.Lock()
	t.ctrl.sessionConfig.cfg.NativeAgent.UI.ThinkingDisplay = mode
	t.applyThinkingDisplayLocked(mode)
	t.ctrl.mu.Unlock()
	t.ctrl.emitNotify()
	return nil
}

// ToggleLatestThinking toggles the most recent thinking block, falling back to the last tool item.
func (t *transcriptStore) ToggleLatestThinking() bool {
	t.ctrl.mu.Lock()
	toggled := false
	for i := len(t.items) - 1; i >= 0; i-- {
		if t.items[i].Kind == ItemThinking {
			t.items[i].Manual = true
			t.items[i].Collapsed = !t.items[i].Collapsed
			toggled = true
			break
		}
	}
	if !toggled {
		for i := len(t.items) - 1; i >= 0; i-- {
			if t.items[i].Kind == ItemToolCall {
				t.items[i].Manual = true
				t.items[i].Collapsed = !t.items[i].Collapsed
				toggled = true
				break
			}
		}
	}
	if toggled {
		t.markItemsDirtyLocked()
	}
	t.ctrl.mu.Unlock()
	if toggled {
		t.ctrl.emitNotify()
	}
	return toggled
}

// ToggleAllThinking expands all thinking blocks if any are collapsed, otherwise collapses all.
func (t *transcriptStore) ToggleAllThinking() (expanded bool, count int) {
	t.ctrl.mu.Lock()
	anyCollapsed := false
	for _, it := range t.items {
		if it.Kind == ItemThinking {
			count++
			if it.Collapsed {
				anyCollapsed = true
			}
		}
	}
	if count > 0 {
		expanded = anyCollapsed
		for i := range t.items {
			if t.items[i].Kind == ItemThinking {
				t.items[i].Manual = true
				t.items[i].Collapsed = !expanded
			}
		}
		t.markItemsDirtyLocked()
	}
	t.ctrl.mu.Unlock()
	if count > 0 {
		t.ctrl.emitNotify()
	}
	return expanded, count
}

// ToggleItem toggles collapse state for the matching thinking or tool call item.
func (t *transcriptStore) ToggleItem(id string) {
	t.ctrl.mu.Lock()
	for i := len(t.items) - 1; i >= 0; i-- {
		if (id == "" || t.items[i].ID == id) && (t.items[i].Kind == ItemThinking || t.items[i].Kind == ItemToolCall) {
			t.items[i].Manual = true
			t.items[i].Collapsed = !t.items[i].Collapsed
			t.markItemsDirtyLocked()
			break
		}
	}
	t.ctrl.mu.Unlock()
	t.ctrl.emitNotify()
}

// AppendSystem appends a system status item to the transcript and notifies listeners.
func (t *transcriptStore) AppendSystem(msg string) {
	t.ctrl.mu.Lock()
	t.appendSystemLocked(msg)
	t.ctrl.mu.Unlock()
	t.ctrl.emitNotify()
}

// snapshotItemsLocked returns an immutable, capacity-capped slice of transcript
// items, reusing the cached snapshot whenever itemsVer and slice contents match.
func (t *transcriptStore) snapshotItemsLocked() []TranscriptItem {
	var srcPtr *TranscriptItem
	var lastItem TranscriptItem
	if n := len(t.items); n > 0 {
		srcPtr = &t.items[0]
		lastItem = t.items[n-1]
	}
	if cached := t.itemsSnap.Load(); cached != nil &&
		cached.ver == t.itemsVer &&
		len(cached.items) == len(t.items) &&
		cached.srcPtr == srcPtr &&
		(len(t.items) == 0 || cached.lastItem == lastItem) {
		return cached.items
	}
	var items []TranscriptItem
	if len(t.items) > 0 {
		items = make([]TranscriptItem, len(t.items))
		copy(items, t.items)
		items = items[:len(items):len(items)]
	}
	t.itemsSnap.Store(&cachedItemsSnap{
		ver:      t.itemsVer,
		srcPtr:   srcPtr,
		lastItem: lastItem,
		items:    items,
	})
	return items
}

func (t *transcriptStore) scanLiveTurnActivityLocked(out *NativeTurnActivity) {
	hasReply := false
	hasThinking := false
	for i := len(t.items) - 1; i >= 0; i-- {
		it := t.items[i]
		if it.Kind == ItemUser {
			break
		}
		switch it.Kind {
		case ItemAssistant:
			if !hasReply && strings.TrimSpace(it.Text) != "" {
				out.StreamingReply = it.Text
				hasReply = true
			}
		case ItemThinking:
			if !hasThinking {
				hasThinking = true
				out.ThinkingActive = !it.Finished
				out.ThinkingDoneMs = it.DurationMs
				out.ThinkingText = tailUTF8(strings.TrimSpace(it.Text), 1200)
			} else if !it.Finished {
				out.ThinkingActive = true
			}
		case ItemToolCall:
			if it.ToolStatus == "running" || !it.Finished {
				if out.ActiveTool == "" {
					if title := compactActivityLabel(it.Title); title != "" {
						out.ActiveTool = title
					} else if tool := compactActivityLabel(it.ToolName); tool != "" {
						out.ActiveTool = tool
					}
				}
			} else {
				out.CompletedTools++
				switch it.ToolName {
				case "Read", "ReadMany", "FileInfo", "Outline":
					out.Reads++
				case "Glob", "Grep", "ListDir", "web_search", "web_fetch":
					out.Searches++
				}
			}
		}
	}
}

func (t *transcriptStore) activeToolSummaryLocked() string {
	for i := len(t.items) - 1; i >= 0; i-- {
		it := t.items[i]
		if it.Kind == ItemUser {
			break
		}
		if it.Kind == ItemToolCall && (it.ToolStatus == "running" || !it.Finished) {
			if tool := compactActivityLabel(it.ToolName); tool != "" {
				return tool
			}
			if title := compactActivityLabel(it.Title); title != "" {
				return title
			}
		}
	}
	for i := len(t.items) - 1; i >= 0; i-- {
		it := t.items[i]
		if it.Kind == ItemUser {
			break
		}
		if it.Kind == ItemThinking && !it.Finished {
			return "Thinking"
		}
		if it.Kind == ItemAssistant && !it.Finished {
			return "Writing"
		}
	}
	return ""
}
