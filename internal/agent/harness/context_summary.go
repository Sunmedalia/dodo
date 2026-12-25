package harness

import (
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/agent/llm"
	"dodo/internal/textutil"
)

func estimateSingleMessageTokens(m llm.Message) int {
	return llm.EstimateMessageTokens(m)
}

// SelectCompactionSplit chooses splitIdx in [1..len(msgs)] such that msgs[:splitIdx]
// is summarized into the compaction handoff and msgs[splitIdx:] is preserved verbatim.
// It always respects tool_use/tool_result pairing (never starting the preserved tail
// on an orphaned RoleTool message) and guarantees forward progress.
func SelectCompactionSplit(msgs []llm.Message, tailTokenBudget int) int {
	n := len(msgs)
	if n <= 1 {
		return n
	}
	if tailTokenBudget <= 0 {
		return n
	}
	// Walk backward keeping recent messages within tailTokenBudget, but always
	// compact at least half the history (or at least 1 message for short histories).
	minCompact := 1
	if n >= 6 {
		minCompact = max(2, n/2)
	}
	splitIdx := n
	used := 0
	for i := n - 1; i >= minCompact; i-- {
		tok := estimateSingleMessageTokens(msgs[i])
		if splitIdx < n && used+tok > tailTokenBudget {
			break
		}
		used += tok
		splitIdx = i
	}
	// Never leave an orphaned RoleTool at the start of the preserved tail.
	for splitIdx < n && msgs[splitIdx].Role == llm.RoleTool {
		if splitIdx-1 >= minCompact && msgs[splitIdx-1].Role == llm.RoleAssistant {
			splitIdx--
			break
		}
		splitIdx++
	}
	// Avoid starting the preserved tail with a lone RoleAssistant containing only
	// tool_use without a matching user turn if we can cleanly step past or before it;
	// RoleAssistant following NodeCompaction (RoleUser) is valid as long as its
	// paired RoleTool is kept in the tail (which the loop above already ensures).
	if splitIdx < 1 {
		splitIdx = 1
	}
	if splitIdx > n {
		splitIdx = n
	}
	return splitIdx
}

// BuildCompactionTranscript formats messages into a bounded UTF-8-safe transcript
// that retains both the opening goal/handoff prefix and the most recent activity.
func BuildCompactionTranscript(msgs []llm.Message, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = 64 * 1024
	}
	var transcript strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&transcript, "[%s]\n", strings.ToUpper(string(m.Role)))
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				txt := p.Text
				if len(txt) > 4000 {
					txt = safeUTF8Prefix(txt, 2500) + "\n… [truncated] …\n" + safeUTF8Suffix(txt, 1200)
				}
				transcript.WriteString(txt)
				transcript.WriteByte('\n')
			case "image":
				mime := p.MimeType
				if mime == "" {
					mime = "image"
				}
				fmt.Fprintf(&transcript, "[Attached image (%s)]\n", mime)
			case "tool_use":
				args := summarizeToolInput(p.Input, 400)
				fmt.Fprintf(&transcript, "-> call %s(%s)\n", p.ToolName, args)
			case "tool_result":
				txt := p.Text
				if len(txt) > 900 {
					txt = safeUTF8Prefix(txt, 500) + "\n…\n" + safeUTF8Suffix(txt, 300)
				}
				if len(p.Images) > 0 {
					fmt.Fprintf(&transcript, "<- result %s (err=%v, images=%d): %s\n", p.ToolName, p.IsError, len(p.Images), txt)
				} else {
					fmt.Fprintf(&transcript, "<- result %s (err=%v): %s\n", p.ToolName, p.IsError, txt)
				}
			}
		}
		transcript.WriteByte('\n')
	}
	return limitCompactionTranscript(transcript.String(), maxBytes)
}

func limitCompactionTranscript(raw string, maxBytes int) string {
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return raw
	}
	const sep = "\n\n... [middle transcript omitted for compaction budget] ...\n\n"
	if maxBytes <= len(sep)+32 {
		// Even under very tight budgets, preserve opening goal + recent tail.
		headCap := max(1, maxBytes/3)
		tailCap := maxBytes - headCap - 5
		if tailCap <= 0 {
			return safeUTF8Prefix(raw, maxBytes)
		}
		return safeUTF8Prefix(raw, headCap) + "\n...\n" + safeUTF8Suffix(raw, tailCap)
	}
	// Preserve opening 20-25% (initial User Goal / prior handoff) + latest ~75% (recent work).
	headCap := maxBytes / 5
	if headCap < 64 {
		headCap = maxBytes / 4
	}
	tailCap := maxBytes - headCap - len(sep)
	if tailCap < 64 {
		headCap = (maxBytes - len(sep)) / 3
		tailCap = maxBytes - len(sep) - headCap
	}
	return safeUTF8Prefix(raw, headCap) + sep + safeUTF8Suffix(raw, tailCap)
}

// BuildExtractiveFallbackSummary builds a deterministic 6-section handoff summary
// without calling an LLM, used as a resilient safety net if LLM summarization fails
// during emergency overflow recovery.
func BuildExtractiveFallbackSummary(msgs []llm.Message, focus string) string {
	var userGoal string
	var latestUser string
	var filesMentioned []string
	seenFile := map[string]bool{}
	var recentTools []string
	var recentErrors []string

	for _, m := range msgs {
		switch m.Role {
		case llm.RoleUser:
			for i := len(m.Parts) - 1; i >= 0; i-- {
				if m.Parts[i].Type == "text" && strings.TrimSpace(m.Parts[i].Text) != "" && !isRuntimeStateUpdateText(m.Parts[i].Text) {
					t := strings.TrimSpace(m.Parts[i].Text)
					if userGoal == "" {
						userGoal = safeUTF8Prefix(t, 400)
					}
					latestUser = safeUTF8Prefix(t, 400)
					break
				}
			}
		case llm.RoleAssistant:
			for _, p := range m.Parts {
				if p.Type == "tool_use" {
					entry := p.ToolName
					if len(p.Input) > 0 {
						// Parse full JSON before truncating so tools whose large payload fields
						// (e.g. Write "content" or MultiEdit "edits") precede "file_path" never
						// lose their file path in extractive summaries.
						if fp := extractToolFilePath(p.Input); fp != "" && !seenFile[fp] && len(filesMentioned) < 20 {
							seenFile[fp] = true
							filesMentioned = append(filesMentioned, fp)
						}
						entry += "(" + summarizeToolInput(p.Input, 140) + ")"
					}
					recentTools = append(recentTools, entry)
				}
			}
		case llm.RoleTool:
			for _, p := range m.Parts {
				if p.Type == "tool_result" && p.IsError && strings.TrimSpace(p.Text) != "" {
					line, _, _ := strings.Cut(strings.TrimSpace(p.Text), "\n")
					recentErrors = append(recentErrors, p.ToolName+": "+safeUTF8Prefix(line, 180))
				}
			}
		}
	}
	if len(recentTools) > 12 {
		recentTools = recentTools[len(recentTools)-12:]
	}
	if len(recentErrors) > 5 {
		recentErrors = recentErrors[len(recentErrors)-5:]
	}

	var sb strings.Builder
	sb.WriteString("## 1. User Goal\n")
	if userGoal != "" {
		sb.WriteString(userGoal + "\n")
	} else {
		sb.WriteString("(continued session)\n")
	}
	if focus != "" {
		fmt.Fprintf(&sb, "Compaction focus: %s\n", focus)
	}
	sb.WriteString("\n## 2. Key Files & Symbols Discovered\n")
	if len(filesMentioned) > 0 {
		for _, f := range filesMentioned {
			fmt.Fprintf(&sb, "- `%s`\n", f)
		}
	} else {
		sb.WriteString("- (re-inspect workspace files as needed)\n")
	}
	sb.WriteString("\n## 3. Completed Changes\n")
	if len(recentTools) > 0 {
		for _, t := range recentTools {
			fmt.Fprintf(&sb, "- %s\n", t)
		}
	} else {
		sb.WriteString("- (no tool actions recorded before compaction)\n")
	}
	sb.WriteString("\n## 4. Verification & Diagnostics Status\n")
	if len(recentErrors) > 0 {
		for _, e := range recentErrors {
			fmt.Fprintf(&sb, "- Error: %s\n", e)
		}
	} else {
		sb.WriteString("- No recent tool errors captured; re-run diagnostics/tests after edits.\n")
	}
	sb.WriteString("\n## 5. Active Constraints & Decisions\n- Generated via deterministic extractive fallback to recover context capacity.\n")
	sb.WriteString("\n## 6. Immediate Next Steps\n")
	if latestUser != "" && latestUser != userGoal {
		fmt.Fprintf(&sb, "- Address latest user instruction: %s\n", latestUser)
	} else {
		sb.WriteString("- Continue from preserved recent messages.\n")
	}
	return sb.String()
}

func extractToolFilePath(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	for _, k := range []string{"file_path", "path"} {
		if v, ok := obj[k].(string); ok {
			if v = strings.TrimSpace(v); v != "" {
				return v
			}
		}
	}
	return ""
}

// summarizeToolInput preserves high-signal locator keys (file_path, path, command,
// pattern, query, action, name) ahead of bulky payload fields before truncating.
func summarizeToolInput(raw json.RawMessage, maxBytes int) string {
	s := strings.TrimSpace(string(raw))
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil && len(obj) > 0 {
		var head []string
		for _, k := range []string{"file_path", "path", "command", "pattern", "query", "action", "name", "server"} {
			if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
				head = append(head, fmt.Sprintf("%s=%q", k, safeUTF8Prefix(strings.TrimSpace(v), 120)))
			}
		}
		if len(head) > 0 {
			prefix := strings.Join(head, ", ")
			if len(prefix) >= maxBytes {
				return safeUTF8Prefix(prefix, maxBytes) + "…"
			}
			rem := maxBytes - len(prefix) - 4
			if rem >= 24 {
				return prefix + " | " + safeUTF8Prefix(s, rem) + "…"
			}
			return prefix + " …"
		}
	}
	return safeUTF8Prefix(s, maxBytes) + "…"
}

func safeUTF8Prefix(s string, maxBytes int) string {
	return textutil.SafeUTF8Prefix(s, maxBytes)
}

func safeUTF8Suffix(s string, maxBytes int) string {
	return textutil.SafeUTF8Suffix(s, maxBytes)
}

const compactionSystemPrompt = `You are a Context Compaction Specialist for a coding agent harness.
Summarize the earlier conversation history so the agent can seamlessly continue without losing critical engineering state.
Output strictly in this structured 6-section Markdown format (be concise, exact, and preserve exact file paths, line numbers, symbol names, user decisions, and unresolved errors):

## 1. User Goal
## 2. Key Files & Symbols Discovered
## 3. Completed Changes
## 4. Verification & Diagnostics Status
## 5. Active Constraints & Decisions
## 6. Immediate Next Steps`
