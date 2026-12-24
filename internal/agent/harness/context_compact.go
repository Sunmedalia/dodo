package harness

import (
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/agent/llm"
	"dodo/internal/textutil"
)

var protectedEnvelopeTags = []string{
	"human_message",
	"peer_message",
	"system_message",
	"delegation_report",
}

func protectedTagRanges(s string) [][2]int {
	var ranges [][2]int
	pos := 0
	for pos < len(s) {
		bestStart := -1
		bestTag := ""
		bestOpenEnd := -1
		for _, tag := range protectedEnvelopeTags {
			prefix := "<" + tag
			searchFrom := pos
			for {
				idx := strings.Index(s[searchFrom:], prefix)
				if idx < 0 {
					break
				}
				cand := searchFrom + idx
				afterIdx := cand + len(prefix)
				if afterIdx >= len(s) {
					break
				}
				ch := s[afterIdx]
				if ch != '>' && ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
					searchFrom = afterIdx
					continue
				}
				gt := findTagGT(s, afterIdx)
				if gt < 0 {
					break
				}
				if bestStart < 0 || cand < bestStart {
					bestStart = cand
					bestTag = tag
					bestOpenEnd = gt + 1
				}
				break
			}
		}
		if bestStart < 0 {
			break
		}
		closeTag := "</" + bestTag + ">"
		if closeRel := strings.Index(s[bestOpenEnd:], closeTag); closeRel >= 0 {
			end := bestOpenEnd + closeRel + len(closeTag)
			ranges = append(ranges, [2]int{bestStart, end})
			pos = end
		} else {
			ranges = append(ranges, [2]int{bestStart, len(s)})
			break
		}
	}
	return ranges
}

func overlapsProtectedRange(start, end int, ranges [][2]int) bool {
	for _, r := range ranges {
		if start < r[1] && end > r[0] {
			return true
		}
	}
	return false
}

func findTagOpenClose(s string, startFrom int, tagName string) (start, openEnd, end int, ok bool) {
	prefix := "<" + tagName
	closeTag := "</" + tagName + ">"
	pos := startFrom
	for pos < len(s) {
		idx := strings.Index(s[pos:], prefix)
		if idx < 0 {
			return 0, 0, 0, false
		}
		cand := pos + idx
		afterIdx := cand + len(prefix)
		if afterIdx >= len(s) {
			return 0, 0, 0, false
		}
		ch := s[afterIdx]
		if ch != '>' && ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
			pos = afterIdx
			continue
		}
		gt := findTagGT(s, afterIdx)
		if gt < 0 {
			return 0, 0, 0, false
		}
		openEnd = gt + 1
		closeRel := strings.Index(s[openEnd:], closeTag)
		if closeRel < 0 {
			return 0, 0, 0, false
		}
		return cand, openEnd, openEnd + closeRel + len(closeTag), true
	}
	return 0, 0, 0, false
}

func extractFilePathAttr(tag string) string {
	for i := 0; i < len(tag); i++ {
		if tag[i] == '"' || tag[i] == '\'' {
			q := tag[i]
			i++
			for i < len(tag) && tag[i] != q {
				i++
			}
			continue
		}
		if i+5 <= len(tag) && tag[i:i+5] == "path=" && (i == 0 || tag[i-1] == ' ' || tag[i-1] == '\t' || tag[i-1] == '\n' || tag[i-1] == '\r') {
			j := i + 5
			if j < len(tag) && (tag[j] == '"' || tag[j] == '\'') {
				q := tag[j]
				j++
				k := strings.IndexByte(tag[j:], q)
				if k >= 0 {
					return strings.TrimSpace(tag[j : j+k])
				}
			}
		}
	}
	return ""
}

func findTagGT(s string, afterTagName int) int {
	var quote byte
	for i := afterTagName; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '>' {
			return i
		}
	}
	return -1
}

func extractReferencedFilePaths(block string) []string {
	var paths []string
	seen := make(map[string]bool)
	pos := 0
	for pos < len(block) {
		idx := strings.Index(block[pos:], "<file")
		if idx < 0 {
			break
		}
		cand := pos + idx
		after := cand + len("<file")
		if after >= len(block) {
			break
		}
		ch := block[after]
		if ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r' {
			pos = after
			continue
		}
		gt := findTagGT(block, after)
		if gt < 0 {
			break
		}
		tag := block[cand : gt+1]
		if p := extractFilePathAttr(tag); p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
		if gt > cand && block[gt-1] == '/' {
			pos = gt + 1
		} else if closeRel := strings.Index(block[gt+1:], "</file>"); closeRel >= 0 {
			pos = gt + 1 + closeRel + len("</file>")
		} else {
			pos = gt + 1
		}
	}
	return paths
}

func replaceXMLBlocksOutsideProtected(s, tagName string, replFn func(block, inner string) string) (string, int) {
	ranges := protectedTagRanges(s)
	var out strings.Builder
	cursor := 0
	count := 0
	pos := 0
	for pos < len(s) {
		start, openEnd, end, ok := findTagOpenClose(s, pos, tagName)
		if !ok {
			break
		}
		if overlapsProtectedRange(start, end, ranges) {
			pos = openEnd
			continue
		}
		out.WriteString(s[cursor:start])
		out.WriteString(replFn(s[start:end], s[openEnd:end-len("</"+tagName+">")]))
		cursor = end
		pos = end
		count++
	}
	if count == 0 {
		return s, 0
	}
	out.WriteString(s[cursor:])
	return out.String(), count
}

func pruneRelatedFilesBlocks(s string) (string, int) {
	const header = "[Potentially related files, verify with Read]"
	if !strings.Contains(s, header) {
		return s, 0
	}
	ranges := protectedTagRanges(s)
	var out strings.Builder
	cursor := 0
	count := 0
	pos := 0
	for pos < len(s) {
		idx := strings.Index(s[pos:], header)
		if idx < 0 {
			break
		}
		start := pos + idx
		// Only match header at start of string or start of a line.
		if start > 0 && s[start-1] != '\n' {
			pos = start + len(header)
			continue
		}
		end := findRelatedFilesBlockEnd(s, start+len(header), ranges)
		if overlapsProtectedRange(start, end, ranges) {
			pos = start + len(header)
			continue
		}
		out.WriteString(s[cursor:start])
		out.WriteString(prunedRelatedFilesHint)
		cursor = end
		pos = end
		count++
	}
	if count == 0 {
		return s, 0
	}
	out.WriteString(s[cursor:])
	return out.String(), count
}

func findRelatedFilesBlockEnd(s string, afterHeader int, ranges [][2]int) int {
	cur := afterHeader
	if cur < len(s) && s[cur] == '\r' {
		cur++
	}
	if cur < len(s) && s[cur] == '\n' {
		cur++
	} else if cur == len(s) {
		return cur
	}
	for cur < len(s) {
		// Stop before any protected XML boundary or XML tag line.
		for _, r := range ranges {
			if cur >= r[0] && cur < r[1] {
				if cur > 0 && s[cur-1] == '\n' {
					return cur - 1
				}
				return cur
			}
		}
		nlRel := strings.IndexByte(s[cur:], '\n')
		lineEnd := len(s)
		if nlRel >= 0 {
			lineEnd = cur + nlRel
		}
		line := strings.TrimSpace(s[cur:lineEnd])
		if line == "" || strings.HasPrefix(line, "<") {
			if cur > afterHeader && s[cur-1] == '\n' {
				return cur - 1
			}
			return cur
		}
		if nlRel < 0 {
			return len(s)
		}
		cur = lineEnd + 1
	}
	return len(s)
}

func hasLaterGroupTag(messages []llm.Message, fromIdx int, tagName string) bool {
	needle := "<" + tagName
	for k := fromIdx; k < len(messages); k++ {
		if messages[k].Role != llm.RoleUser {
			continue
		}
		for _, p := range messages[k].Parts {
			if p.Type != "text" && p.Type != "" {
				continue
			}
			if !strings.Contains(p.Text, "<group_context ") || !strings.Contains(p.Text, needle) {
				continue
			}
			ranges := protectedTagRanges(p.Text)
			pos := 0
			for pos < len(p.Text) {
				start, openEnd, end, ok := findTagOpenClose(p.Text, pos, tagName)
				if !ok {
					break
				}
				if !overlapsProtectedRange(start, end, ranges) {
					return true
				}
				pos = openEnd
			}
		}
	}
	return false
}

func hasLaterGroupDecisions(messages []llm.Message, fromIdx int) bool {
	return hasLaterGroupTag(messages, fromIdx, "group_decisions")
}

func hasLaterGroupRoundSummaries(messages []llm.Message, fromIdx int) bool {
	return hasLaterGroupTag(messages, fromIdx, "group_round_summaries")
}

func microCompactMessageAt(i int, messages []llm.Message) (llm.Message, int, bool) {
	m := messages[i]
	switch m.Role {
	case llm.RoleTool:
		var newParts []llm.ContentPart
		compacted := 0
		for j, p := range m.Parts {
			if p.Type == "tool_result" && (len(p.Text) > microCompactMinBytes || len(p.Images) > 0) {
				if newParts == nil {
					newParts = append([]llm.ContentPart(nil), m.Parts...)
				}
				if len(p.Text) > microCompactMinBytes {
					newParts[j].Text = prunedResult(p, messages[:i])
				}
				if len(p.Images) > 0 {
					imgCount := len(p.Images)
					newParts[j].Images = nil
					if strings.TrimSpace(newParts[j].Text) != "" {
						newParts[j].Text += fmt.Sprintf("\n[pruned %d attached image(s)]", imgCount)
					} else {
						newParts[j].Text = fmt.Sprintf("[pruned %d attached image(s)]", imgCount)
					}
				}
				compacted++
			}
		}
		if newParts == nil {
			return m, 0, false
		}
		return llm.Message{Role: m.Role, Parts: newParts}, compacted, true

	case llm.RoleUser:
		hasGroupCtx := false
		totalTextBytes := 0
		for _, p := range m.Parts {
			if p.Type != "text" && p.Type != "" {
				continue
			}
			totalTextBytes += len(p.Text)
			if strings.Contains(p.Text, "<group_context ") {
				hasGroupCtx = true
			}
		}
		if !hasGroupCtx || totalTextBytes <= microCompactMinBytes {
			return m, 0, false
		}
		pruneDecisions := hasLaterGroupDecisions(messages, i+1)
		pruneSummaries := hasLaterGroupRoundSummaries(messages, i+1)
		var newParts []llm.ContentPart
		compacted := 0
		for j, p := range m.Parts {
			if p.Type != "text" && p.Type != "" {
				continue
			}
			txt := p.Text
			partCount := 0

			if strings.Contains(txt, "[Potentially related files, verify with Read]") {
				var n int
				txt, n = pruneRelatedFilesBlocks(txt)
				partCount += n
			}
			if strings.Contains(txt, "<group_context ") {
				if strings.Contains(txt, "<referenced_files") {
					var n int
					txt, n = replaceXMLBlocksOutsideProtected(txt, "referenced_files", func(block, _ string) string {
						paths := extractReferencedFilePaths(block)
						if len(paths) == 0 {
							return "[pruned referenced_files]"
						}
						return "[pruned referenced_files: " + strings.Join(paths, ", ") + "]"
					})
					partCount += n
				}
				if pruneDecisions && strings.Contains(txt, "<group_decisions") {
					var n int
					txt, n = replaceXMLBlocksOutsideProtected(txt, "group_decisions", func(_, _ string) string {
						return prunedSupersededDecision
					})
					partCount += n
				}
				if pruneSummaries && strings.Contains(txt, "<group_round_summaries") {
					var n int
					txt, n = replaceXMLBlocksOutsideProtected(txt, "group_round_summaries", func(_, _ string) string {
						return prunedSupersededRoundSummaries
					})
					partCount += n
				}
			}
			if partCount > 0 && txt != p.Text {
				if newParts == nil {
					newParts = append([]llm.ContentPart(nil), m.Parts...)
				}
				newParts[j].Text = txt
				compacted += partCount
			}
		}
		if newParts == nil {
			return m, 0, false
		}
		return llm.Message{Role: m.Role, Parts: newParts}, compacted, true

	default:
		return m, 0, false
	}
}

// MicroCompactUpTo applies pressure-gated non-destructive pruning on a copy of
// messages, compacting oversized tool_result payloads and stale group envelope
// attachments ONLY for indices < cutoff.
// Keeping cutoff fixed (0 during normal operation) keeps the prompt prefix
// byte-identical across turns and preserves provider KV cache hit rates.
func MicroCompactUpTo(messages []llm.Message, cutoff int) ([]llm.Message, int) {
	if cutoff <= 0 || len(messages) == 0 {
		return messages, 0
	}
	if cutoff > len(messages) {
		cutoff = len(messages)
	}
	var out []llm.Message
	compactedCount := 0
	for i := 0; i < cutoff; i++ {
		prunedMsg, n, changed := microCompactMessageAt(i, messages)
		if changed {
			if out == nil {
				out = append([]llm.Message(nil), messages...)
			}
			out[i] = prunedMsg
			compactedCount += n
		}
	}
	if out == nil {
		return messages, 0
	}
	return out, compactedCount
}

// MicroCompactUpToWithTokens applies pressure-gated non-destructive pruning on a
// copy of messages while maintaining aligned per-message and total token counts
// incrementally so unpruned messages are never re-scanned.
func MicroCompactUpToWithTokens(messages []llm.Message, msgTokens []int, totalTokens int, cutoff int) ([]llm.Message, []int, int, int) {
	if len(msgTokens) != len(messages) {
		if len(messages) > 0 {
			msgTokens = make([]int, len(messages))
			totalTokens = 0
			for i, m := range messages {
				t := llm.EstimateMessageTokens(m)
				msgTokens[i] = t
				totalTokens += t
			}
		} else {
			msgTokens = nil
			totalTokens = 0
		}
	}
	if cutoff <= 0 || len(messages) == 0 {
		return messages, msgTokens, totalTokens, 0
	}
	if cutoff > len(messages) {
		cutoff = len(messages)
	}
	var out []llm.Message
	var outTokens []int
	outTotal := totalTokens
	compactedCount := 0
	for i := 0; i < cutoff; i++ {
		prunedMsg, n, changed := microCompactMessageAt(i, messages)
		if changed {
			if out == nil {
				out = append([]llm.Message(nil), messages...)
				outTokens = append([]int(nil), msgTokens...)
			}
			out[i] = prunedMsg
			newTok := llm.EstimateMessageTokens(prunedMsg)
			outTotal += newTok - outTokens[i]
			outTokens[i] = newTok
			compactedCount += n
		}
	}
	if out == nil {
		return messages, msgTokens, totalTokens, 0
	}
	return out[:len(out):len(out)], outTokens[:len(outTokens):len(outTokens)], outTotal, compactedCount
}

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
