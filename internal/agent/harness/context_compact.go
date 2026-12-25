package harness

import (
	"fmt"
	"strings"

	"dodo/internal/agent/llm"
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
