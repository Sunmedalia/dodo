package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
)

const (
	defaultOutputMaxBytes = 16 * 1024
	headKeepBytes         = 4 * 1024
	tailKeepBytes         = 11 * 1024
)

var spillSeq atomic.Uint64

// ShapeOutput enforces SWE-agent ACI bounded-output discipline: if text exceeds
// maxBytes, it keeps head + tail, surfaces high-signal error/failure lines from
// the omitted middle, and spills the complete output into scratchDir with an
// actionable file pointer so the model never suffers context blow-up.
func ShapeOutput(text, scratchDir, tag string, maxBytes int) (shaped string, spillPath string) {
	return ShapeOutputWithSpill(text, "", scratchDir, tag, maxBytes)
}

// ShapeOutputWithSpill shapes text to maxBytes, reusing existingSpillPath when
// the runner already streamed the complete raw output to disk so we never
// overwrite a complete spill file with an already-truncated in-memory buffer.
func ShapeOutputWithSpill(text, existingSpillPath, scratchDir, tag string, maxBytes int) (shaped string, spillPath string) {
	if maxBytes <= 0 {
		maxBytes = defaultOutputMaxBytes
	}
	if len(text) <= maxBytes {
		return text, existingSpillPath
	}
	head := headKeepBytes
	tail := tailKeepBytes
	if head+tail >= maxBytes {
		head = maxBytes / 3
		tail = maxBytes - head - 256
		if tail < 256 {
			tail = maxBytes / 2
			head = maxBytes - tail
		}
	}
	headStr := validUTF8Prefix(text, head)
	tailStr := validUTF8Suffix(text, tail)

	// Extract high-signal error/failure lines from the omitted middle so the
	// first compiler error or failing assertion isn't hidden in a spill file.
	midStart := len(headStr)
	midEnd := len(text) - len(tailStr)
	var signalBlock string
	if midEnd > midStart {
		signalBudget := min(maxBytes/5, 3072)
		if signalBudget >= 256 {
			startLine := strings.Count(text[:midStart], "\n") + 1
			signalBlock = extractOmittedSignalLines(text[midStart:midEnd], startLine, 18, signalBudget)
			if signalBlock != "" {
				// Carve signal block space out of head/tail to stay within budget.
				trim := len(signalBlock)
				tailTrim := min(trim*2/3, max(0, tail-1024))
				headTrim := min(trim-tailTrim, max(0, head-512))
				if tailTrim > 0 || headTrim > 0 {
					head -= headTrim
					tail -= tailTrim
					headStr = validUTF8Prefix(text, head)
					tailStr = validUTF8Suffix(text, tail)
				}
			}
		}
	}

	omitted := len(text) - len(headStr) - len(tailStr)
	totalLines := strings.Count(text, "\n") + 1

	note := fmt.Sprintf("\n\n... [output truncated: %d bytes omitted across %d total lines", omitted, totalLines)
	if existingSpillPath != "" {
		spillPath = existingSpillPath
		note += fmt.Sprintf("; full raw output saved to %s (search with Grep path=<that path> pattern=... or page with Read file_path=<that path> offset=N)", existingSpillPath)
	} else if scratchDir != "" {
		if err := os.MkdirAll(scratchDir, 0700); err == nil {
			safeTag := sanitizeTag(tag)
			fname := fmt.Sprintf("%s-%d.txt", safeTag, spillSeq.Add(1))
			full := filepath.Join(scratchDir, fname)
			if err := os.WriteFile(full, []byte(text), 0600); err == nil {
				spillPath = full
				note += fmt.Sprintf("; full output saved to %s (search with Grep path=<that path> pattern=... or page with Read file_path=<that path> offset=N)", full)
			}
		}
	}
	note += "] ..."
	if signalBlock != "" {
		note += "\n" + signalBlock
	}
	note += "\n\n"
	return headStr + note + tailStr, spillPath
}

func extractOmittedSignalLines(mid string, startLine, maxLines, maxBytes int) string {
	if mid == "" || maxLines <= 0 || maxBytes <= 0 {
		return ""
	}
	const header = "Key error/failure lines from omitted middle:\n"
	headQuota := maxLines
	tailQuota := 0
	if maxLines >= 4 {
		headQuota = (maxLines*5 + 4) / 9 // ~10 for maxLines=18
		tailQuota = maxLines - headQuota // ~8 for maxLines=18
	}
	type signalEntry struct {
		lineNo  int
		snippet string
	}
	seen := make(map[string]bool, maxLines*2)
	headEntries := make([]signalEntry, 0, headQuota)
	tailEntries := make([]signalEntry, 0, tailQuota)

	lineNo := startLine
	rest := mid
	for len(rest) > 0 {
		var line string
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			line = rest[:nl]
			rest = rest[nl+1:]
		} else {
			line = rest
			rest = ""
		}
		trimmed := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if trimmed != "" && isHighSignalErrorLine(trimmed) && !seen[trimmed] {
			seen[trimmed] = true
			snippet := trimmed
			if len(snippet) > 220 {
				snippet = validUTF8Prefix(snippet, 220) + "…"
			}
			ent := signalEntry{lineNo: lineNo, snippet: snippet}
			if len(headEntries) < headQuota {
				headEntries = append(headEntries, ent)
				if tailQuota == 0 && len(headEntries) >= headQuota {
					break
				}
			} else if tailQuota > 0 {
				if len(tailEntries) < tailQuota {
					tailEntries = append(tailEntries, ent)
				} else {
					copy(tailEntries, tailEntries[1:])
					tailEntries[tailQuota-1] = ent
				}
			}
		}
		lineNo++
	}
	if len(headEntries) == 0 && len(tailEntries) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(header)
	kept := 0
	appendEnt := func(e signalEntry) bool {
		entry := fmt.Sprintf("  L%d: %s\n", e.lineNo, e.snippet)
		if sb.Len()+len(entry) > maxBytes {
			return false
		}
		sb.WriteString(entry)
		kept++
		return true
	}
	for _, e := range headEntries {
		if !appendEnt(e) {
			break
		}
	}
	for _, e := range tailEntries {
		if !appendEnt(e) {
			break
		}
	}
	if kept == 0 {
		return ""
	}
	return strings.TrimRight(sb.String(), "\n")
}

var errorSignalKeywords = []string{
	"error", "fail", "failed", "fatal", "panic", "exception", "traceback", "assertion",
}

func isHighSignalErrorLine(trimmed string) bool {
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "--- fail:") ||
		strings.HasPrefix(lower, "fail\t") ||
		strings.Contains(lower, "undefined:") ||
		strings.Contains(lower, "undefined reference") ||
		strings.Contains(lower, "linker command failed") ||
		strings.Contains(lower, "compilation terminated") ||
		strings.Contains(lower, "collect2: error") ||
		strings.Contains(lower, "error[e") ||
		strings.Contains(lower, "make: ***") ||
		strings.Contains(lower, "no such file or directory") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "command not found") ||
		strings.Contains(lower, "cannot find ") ||
		strings.Contains(lower, "core dumped") ||
		strings.Contains(lower, "out of memory") ||
		strings.Contains(lower, "oom-killer") ||
		strings.Contains(lower, "exit status ") ||
		strings.Contains(lower, "syntaxerror") ||
		strings.Contains(lower, "typeerror") ||
		strings.Contains(lower, "referenceerror") ||
		strings.Contains(lower, "modulenotfounderror") ||
		strings.Contains(lower, "importerror") ||
		strings.Contains(lower, "attributeerror") ||
		strings.Contains(lower, "keyerror") ||
		strings.Contains(lower, "valueerror") ||
		strings.Contains(lower, "runtimeerror") ||
		strings.Contains(lower, "segmentation fault") {
		return true
	}
	for _, kw := range errorSignalKeywords {
		if containsSignalOutsideZeroCount(trimmed, lower, kw) {
			return true
		}
	}
	return false
}

func isSignalWordBoundary(raw, lower string, pos, end int) bool {
	leftOK := pos == 0 ||
		(!isASCIIIdentByte(lower[pos-1])) ||
		(len(raw) == len(lower) && raw[pos] >= 'A' && raw[pos] <= 'Z' && raw[pos-1] >= 'a' && raw[pos-1] <= 'z')
	rightOK := end >= len(lower) || !isASCIIIdentByte(lower[end])
	return leftOK && rightOK
}

func isASCIIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func containsSignalOutsideZeroCount(raw, lower, kw string) bool {
	sameLen := len(raw) == len(lower)
	for start := 0; start < len(lower); {
		rel := strings.Index(lower[start:], kw)
		if rel < 0 {
			return false
		}
		pos := start + rel
		after := pos + len(kw)
		if after < len(lower) && lower[after] == 's' {
			after++
		}
		if sameLen && !isSignalWordBoundary(raw, lower, pos, after) {
			start = pos + 1
			continue
		}
		// Skip benign zero counts like "0 errors", "0 failed", "errors: 0".
		if isZeroCountContext(lower, pos, pos+len(kw)) {
			start = pos + 1
			continue
		}
		return true
	}
	return false
}

func isZeroCountContext(lower string, pos, end int) bool {
	p := pos
	for p > 0 && (lower[p-1] == ' ' || lower[p-1] == '\t') {
		p--
	}
	if p > 0 && lower[p-1] == '0' && (p < 2 || !isASCIIIdentByte(lower[p-2])) {
		return true
	}
	q := end
	if q < len(lower) && lower[q] == 's' {
		q++
	}
	if q < len(lower) && (lower[q] == ':' || lower[q] == '=') {
		q++
		for q < len(lower) && (lower[q] == ' ' || lower[q] == '\t') {
			q++
		}
		if q < len(lower) && lower[q] == '0' && (q+1 >= len(lower) || !isASCIIIdentByte(lower[q+1])) {
			return true
		}
	}
	return false
}

func validUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	i := maxBytes
	for i > 0 && (s[i]&0xC0) == 0x80 {
		i--
	}
	return s[:i]
}

func validUTF8Suffix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	i := len(s) - maxBytes
	for i < len(s) && (s[i]&0xC0) == 0x80 {
		i++
	}
	return s[i:]
}

func sanitizeTag(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 24 {
			break
		}
	}
	if b.Len() == 0 {
		return "tool"
	}
	return b.String()
}

func relDisplay(root, abs string, isRemote bool) string {
	if isRemote {
		trimmed := strings.TrimPrefix(abs, strings.TrimSuffix(root, "/")+"/")
		if trimmed != abs {
			return strings.TrimPrefix(trimmed, "/")
		}
		return abs
	}
	if rel, err := filepath.Rel(root, abs); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return abs
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
