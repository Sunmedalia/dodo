package agentctrl

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"dodo/internal/agentport"
	"dodo/internal/review"
)

// replayHistoryLocked populates transcript items from backend-projected history items.
func (t *transcriptStore) replayHistoryLocked(history []AgentHistoryItem, root string, showToolArgs bool) {
	toolIdxByCallID := make(map[string]int)
	for _, h := range history {
		switch h.Kind {
		case "user":
			if strings.TrimSpace(h.Text) != "" {
				t.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: h.Text, CreatedAt: h.CreatedAt})
			}
		case "thinking":
			if h.Text != "" {
				t.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: h.Text, Finished: true, Collapsed: true, CreatedAt: h.CreatedAt})
			}
		case "assistant":
			if h.Text != "" {
				t.appendItemLocked(TranscriptItem{Kind: ItemAssistant, Text: h.Text, Finished: true, CreatedAt: h.CreatedAt})
			}
		case "system", "checkpoint":
			if strings.TrimSpace(h.Text) != "" {
				t.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: h.Text, CreatedAt: h.CreatedAt})
			}
		case "tool_use":
			args := ""
			if showToolArgs && len(h.RawInput) > 0 {
				args = boundedDetail(string(h.RawInput))
			}
			title := FormatToolTitleFromInput(h.ToolName, h.RawInput, root)
			idx := len(t.items)
			t.appendItemLocked(TranscriptItem{
				Kind:       ItemToolCall,
				ID:         h.ToolCallID,
				ToolName:   h.ToolName,
				Title:      title,
				Args:       args,
				ToolStatus: "done",
				Collapsed:  true,
				CreatedAt:  h.CreatedAt,
			})
			if h.ToolCallID != "" {
				toolIdxByCallID[h.ToolCallID] = idx
			}
		case "tool_result":
			st := "done"
			if h.IsError {
				st = "failed"
			}
			toolName := h.ToolName
			if idx, ok := toolIdxByCallID[h.ToolCallID]; ok && idx < len(t.items) {
				if toolName == "" {
					toolName = t.items[idx].ToolName
				}
				summary, cleanDetail := SummarizeToolResult(toolName, h.Text, "", nil, h.IsError)
				t.items[idx].ToolStatus = st
				t.items[idx].Summary = summary
				t.items[idx].Detail = boundedDetail(cleanDetail)
				if h.IsError {
					t.items[idx].Collapsed = false
				}
				t.markItemsDirtyLocked()
			} else {
				title := toolName
				if title == "" {
					title = "Tool"
				}
				summary, cleanDetail := SummarizeToolResult(toolName, h.Text, "", nil, h.IsError)
				t.appendItemLocked(TranscriptItem{
					Kind:       ItemToolCall,
					ID:         h.ToolCallID,
					ToolName:   toolName,
					Title:      NormalizeToolTitle(toolName, title, nil, root, h.IsError),
					Summary:    summary,
					Detail:     boundedDetail(cleanDetail),
					ToolStatus: st,
					Collapsed:  !h.IsError,
					CreatedAt:  h.CreatedAt,
				})
			}
		}
	}
}

func renderPlainTextSnapshot(snap AgentSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Agent: %s", snap.AgentName)
	if snap.Model != "" {
		fmt.Fprintf(&b, " (%s)", snap.Model)
	}
	if snap.Mode != "" {
		fmt.Fprintf(&b, " [%s]", snap.Mode)
	}
	fmt.Fprintf(&b, " state=%s\n", snap.State)
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemUser:
			fmt.Fprintf(&b, "\n> %s\n", it.Text)
		case ItemAssistant:
			fmt.Fprintf(&b, "\n%s\n", it.Text)
		case ItemToolCall:
			lbl := it.Title
			if lbl == "" {
				lbl = it.ToolName
			}
			fmt.Fprintf(&b, "[tool:%s %s]\n", lbl, it.ToolStatus)
		case ItemSystem:
			fmt.Fprintf(&b, "-- %s\n", it.Text)
		case ItemError:
			fmt.Fprintf(&b, "ERROR: %s\n", it.Text)
		}
	}
	for _, p := range snap.Permissions {
		fmt.Fprintf(&b, "\n[PENDING PERMISSION %s] %s\n", p.ID, p.Title)
	}
	return b.String()
}

func boundedDetail(text string) string {
	const limit = 16 * 1024
	if len(text) <= limit {
		return strings.ToValidUTF8(text, "")
	}
	i, j := limit/2, len(text)-limit/2
	for i > 0 && !utf8.RuneStart(text[i]) {
		i--
	}
	for j < len(text) && !utf8.RuneStart(text[j]) {
		j++
	}
	return strings.ToValidUTF8(text[:i]+"\n… truncated …\n"+text[j:], "")
}

// formatToolDiffPreview renders a compact, bounded unified diff from structured
// tool FileDiffs using review.ComputeDiff so the TUI transcript displays colored
// +/- inline previews.
func formatToolDiffPreview(root string, diffs []agentport.FileDiff, maxLines int) (string, int) {
	if len(diffs) == 0 {
		return "", 0
	}
	if maxLines <= 0 {
		maxLines = 80
	}
	lines := make([]string, 0, min(maxLines, 32))
	truncated := 0
	appendLine := func(s string) bool {
		if len(lines) >= maxLines {
			truncated++
			return false
		}
		lines = append(lines, s)
		return true
	}
	for _, d := range diffs {
		res := review.ComputeDiff(d.OldText, d.NewText, 2)
		if len(res.Hunks) == 0 {
			continue
		}
		label := filepath.ToSlash(d.Path)
		if root != "" {
			if rel, err := filepath.Rel(root, d.Path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
				label = filepath.ToSlash(rel)
			}
		}
		if len(diffs) > 1 {
			oldHdr := "--- a/" + label
			if !d.OldExists {
				oldHdr = "--- /dev/null"
			}
			appendLine(oldHdr)
			appendLine("+++ b/" + label)
		}
		for _, h := range res.Hunks {
			oldCount := max(0, h.DisplayOldHi-h.DisplayOldLo)
			oldStart := h.DisplayOldLo + 1
			if oldCount == 0 {
				oldStart = 0
			}
			newCount := max(0, h.DisplayNewHi-h.DisplayNewLo)
			newStart := h.DisplayNewLo + 1
			if newCount == 0 {
				newStart = 0
			}
			appendLine(fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount))

			var remBuf, addBuf []string
			flushChanges := func() {
				for _, r := range remBuf {
					appendLine("-" + r)
				}
				for _, a := range addBuf {
					appendLine("+" + a)
				}
				remBuf = remBuf[:0]
				addBuf = addBuf[:0]
			}
			for _, row := range h.Rows {
				if row.Removed || row.Added {
					if row.Removed {
						remBuf = append(remBuf, row.OldLine)
					}
					if row.Added {
						addBuf = append(addBuf, row.NewLine)
					}
					continue
				}
				flushChanges()
				appendLine(" " + row.NewLine)
			}
			flushChanges()
		}
	}
	if len(lines) == 0 {
		return "", 0
	}
	if truncated > 0 {
		lines = append(lines, fmt.Sprintf("... (+%d more diff lines)", truncated))
	}
	return strings.Join(lines, "\n"), len(lines)
}
