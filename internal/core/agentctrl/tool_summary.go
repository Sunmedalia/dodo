package agentctrl

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"dodo/internal/agentport"
)

var (
	bashExitHeaderRe = regexp.MustCompile(`^Exit code:\s*(-?\d+)\b`)
	grepFileHeaderRe = regexp.MustCompile(`^---\s+.+\s+---\s*$`)
	grepMatchCountRe = regexp.MustCompile(`^(\d+)\s+match(?:es)?\b`)
	bashLineCountRe  = regexp.MustCompile(`^\(\+(\d+)\s+more\s+lines\)$`)
)

// SummarizeToolResult separates the LLM-facing ToolOutput text into a concise
// 1-line human summary (for collapsed tool rows) and a boilerplate-stripped detail body.
func SummarizeToolResult(toolName, rawText, termTail string, diffs []agentport.FileDiff, isError bool) (summary string, cleanDetail string) {
	normRaw := strings.ReplaceAll(rawText, "\r\n", "\n")
	trimmedRaw := strings.TrimSpace(normRaw)

	switch toolName {
	case "Bash", "Exec", "PowerShell":
		return summarizeCommandResult(normRaw, termTail, isError)

	case "Read", "ReadMany":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if strings.HasPrefix(trimmedRaw, "Image ") {
			first := firstMeaningfulLine(trimmedRaw, 100)
			return first, trimmedRaw
		}
		if trimmedRaw == "" {
			return "Empty file", ""
		}
		lines := strings.Split(trimmedRaw, "\n")
		count := 0
		for _, ln := range lines {
			t := strings.TrimSpace(ln)
			if t == "" {
				continue
			}
			if strings.HasPrefix(t, "[") && strings.Contains(t, " | ") && strings.HasSuffix(t, "]") {
				continue
			}
			if strings.HasPrefix(t, "… truncated") || strings.HasPrefix(t, "... (") || strings.HasPrefix(t, "Showing lines ") {
				continue
			}
			count++
		}
		if count == 0 {
			return "Empty file", trimmedRaw
		}
		if count == 1 {
			return "Read 1 line", trimmedRaw
		}
		return fmt.Sprintf("Read %d lines", count), trimmedRaw

	case "Grep":
		return summarizeGrepResult(trimmedRaw, isError)

	case "Glob":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if strings.HasPrefix(trimmedRaw, "No files found") || trimmedRaw == "" {
			return "No files", trimmedRaw
		}
		n := countNonEmptyEntries(trimmedRaw)
		if n == 1 {
			return "1 file", trimmedRaw
		}
		return fmt.Sprintf("%d files", n), trimmedRaw

	case "ListDir":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if trimmedRaw == "" || strings.HasPrefix(strings.ToLower(trimmedRaw), "(empty") {
			return "Empty directory", trimmedRaw
		}
		n := countNonEmptyEntries(trimmedRaw)
		if n == 1 {
			return "1 entry", trimmedRaw
		}
		return fmt.Sprintf("%d entries", n), trimmedRaw

	case "Outline":
		if isError {
			return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
		}
		if trimmedRaw == "" {
			return "No symbols", ""
		}
		n := countNonEmptyEntries(trimmedRaw)
		if n == 1 {
			return "1 symbol", trimmedRaw
		}
		return fmt.Sprintf("%d symbols", n), trimmedRaw

	case "Edit", "MultiEdit", "Write":
		if len(diffs) > 0 && !isError {
			totalAdd, totalRem := 0, 0
			for _, d := range diffs {
				totalAdd += d.Added
				totalRem += d.Removed
			}
			return fmt.Sprintf("Updated +%d −%d", totalAdd, totalRem), trimmedRaw
		}
		if strings.Contains(trimmedRaw, "No changes written") || strings.Contains(trimmedRaw, "already has this content") {
			return "No changes", trimmedRaw
		}
		return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw

	default:
		if trimmedRaw == "" {
			if strings.TrimSpace(termTail) != "" {
				tail := strings.TrimSpace(strings.ReplaceAll(termTail, "\r\n", "\n"))
				return lastMeaningfulLine(tail, 100), tail
			}
			return "", ""
		}
		return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
	}
}

func summarizeGrepResult(trimmedRaw string, isError bool) (string, string) {
	if isError {
		return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
	}
	if strings.HasPrefix(trimmedRaw, "No matches found") {
		return "No matches", trimmedRaw
	}
	if trimmedRaw == "" {
		return "No matches", ""
	}
	fileSet := make(map[string]struct{})
	matchLines := 0
	sawFileHeaders := false
	sawCountMode := false
	countTotal := 0
	countFiles := 0
	plainFileLines := 0
	nonSkipLines := 0
	for _, ln := range strings.Split(trimmedRaw, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if grepFileHeaderRe.MatchString(t) {
			sawFileHeaders = true
			fileSet[t] = struct{}{}
			continue
		}
		if strings.HasPrefix(t, "...") || strings.HasPrefix(t, "…") || strings.HasPrefix(t, "(") {
			continue
		}
		if m := grepMatchCountRe.FindStringSubmatch(t); len(m) == 2 {
			continue
		}
		nonSkipLines++
		if !sawFileHeaders {
			colonIdx := grepSplitColon(t)
			if colonIdx < 0 {
				plainFileLines++
				continue
			}
			if colonIdx > 0 && !strings.ContainsAny(t[:colonIdx], " \t") {
				prefix := t[:colonIdx]
				rest := t[colonIdx+1:]
				if _, err := strconv.Atoi(prefix); err != nil {
					if !strings.ContainsRune(rest, ':') {
						if c, cErr := strconv.Atoi(rest); cErr == nil && c >= 0 {
							sawCountMode = true
							countTotal += c
							countFiles++
							continue
						}
					}
					fileSet[prefix] = struct{}{}
				}
			}
		}
		matchLines++
	}
	// files_with_matches (default Grep output): plain filename list without colons.
	if !sawFileHeaders && nonSkipLines > 0 && plainFileLines == nonSkipLines {
		if plainFileLines == 1 {
			return "1 file matched", trimmedRaw
		}
		return fmt.Sprintf("%d files matched", plainFileLines), trimmedRaw
	}
	// count mode: every line is "path:count".
	if !sawFileHeaders && sawCountMode && matchLines == 0 && plainFileLines == 0 {
		switch {
		case countTotal == 1 && countFiles == 1:
			return "1 match in 1 file", trimmedRaw
		case countFiles == 1:
			return fmt.Sprintf("%d matches in 1 file", countTotal), trimmedRaw
		default:
			return fmt.Sprintf("%d matches in %d files", countTotal, countFiles), trimmedRaw
		}
	}
	nFiles := len(fileSet)
	switch {
	case matchLines > 0 && nFiles > 1:
		return fmt.Sprintf("%d matches in %d files", matchLines, nFiles), trimmedRaw
	case matchLines > 0 && nFiles == 1:
		if matchLines == 1 {
			return "1 match in 1 file", trimmedRaw
		}
		return fmt.Sprintf("%d matches in 1 file", matchLines), trimmedRaw
	case nFiles > 0:
		if nFiles == 1 {
			return "1 file matched", trimmedRaw
		}
		return fmt.Sprintf("%d files matched", nFiles), trimmedRaw
	default:
		return firstMeaningfulLine(trimmedRaw, 100), trimmedRaw
	}
}

func summarizeCommandResult(normRaw, termTail string, isError bool) (summary string, cleanDetail string) {
	exitCode := 0
	hasExit := false
	var diagnostics []string
	outBody := normRaw

	// Strip the LLM-facing command_tool.go boilerplate:
	//   Command: ...
	//   Exit code: N (elapsed: ...)
	//   [Warning: ...]
	//   [Full raw output saved to ...]
	//   [Note: raw spill file ...]
	//
	//   Output:
	//   <body>
	if strings.HasPrefix(normRaw, "Command: ") {
		lines := strings.Split(normRaw, "\n")
		i := 1 // skip "Command: ..."
		if i < len(lines) {
			if m := bashExitHeaderRe.FindStringSubmatch(lines[i]); len(m) == 2 {
				if code, err := strconv.Atoi(m[1]); err == nil {
					exitCode = code
					hasExit = true
				}
				if strings.Contains(lines[i], "TIMED OUT") {
					diagnostics = append(diagnostics, "TIMED OUT")
				}
				if sigIdx := strings.Index(lines[i], "terminated by signal: "); sigIdx >= 0 {
					sigPart := lines[i][sigIdx:]
					if comma := strings.IndexAny(sigPart, ",)"); comma >= 0 {
						sigPart = sigPart[:comma]
					}
					diagnostics = append(diagnostics, strings.TrimSpace(sigPart))
				}
				i++
			}
		}
		for i < len(lines) {
			t := strings.TrimSpace(lines[i])
			if t == "" {
				i++
				continue
			}
			if t == "Output:" {
				i++
				break
			}
			if t == "(no output)" {
				i = len(lines)
				break
			}
			if strings.HasPrefix(t, "Warning:") ||
				strings.HasPrefix(t, "Full raw output saved to ") ||
				strings.HasPrefix(t, "Note: raw spill file ") {
				diagnostics = append(diagnostics, t)
				i++
				continue
			}
			break
		}
		if i < len(lines) {
			outBody = strings.Join(lines[i:], "\n")
		} else {
			outBody = ""
		}
	}

	outBody = strings.TrimSpace(outBody)
	if outBody == "(no output)" {
		outBody = ""
	}

	var detailParts []string
	if len(diagnostics) > 0 {
		detailParts = append(detailParts, strings.Join(diagnostics, "\n"))
	}
	if outBody != "" {
		detailParts = append(detailParts, outBody)
	} else if strings.TrimSpace(termTail) != "" && isError {
		detailParts = append(detailParts, strings.TrimSpace(strings.ReplaceAll(termTail, "\r\n", "\n")))
	}
	cleanDetail = strings.Join(detailParts, "\n")

	var nonEmpty []string
	sourceForSummary := outBody
	if sourceForSummary == "" && strings.TrimSpace(termTail) != "" {
		sourceForSummary = strings.ReplaceAll(termTail, "\r\n", "\n")
	}
	for _, ln := range strings.Split(sourceForSummary, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			if bashLineCountRe.MatchString(t) {
				continue
			}
			nonEmpty = append(nonEmpty, t)
		}
	}

	if isError {
		var errLine string
		if len(nonEmpty) > 0 {
			errLine = compactOneLine(nonEmpty[len(nonEmpty)-1], 88)
			if len(nonEmpty) == 1 && strings.HasPrefix(nonEmpty[0], "Command failed to start:") {
				errLine = compactOneLine(nonEmpty[0], 100)
			}
		} else if len(diagnostics) > 0 {
			errLine = compactOneLine(diagnostics[0], 88)
		}
		switch {
		case hasExit && exitCode != 0 && errLine != "":
			summary = fmt.Sprintf("exit %d · %s", exitCode, errLine)
		case hasExit && exitCode != 0:
			summary = fmt.Sprintf("exit %d", exitCode)
		case errLine != "":
			summary = errLine
		default:
			summary = "failed"
		}
		return summary, cleanDetail
	}

	if len(nonEmpty) == 0 {
		if len(diagnostics) > 0 {
			return compactOneLine(diagnostics[0], 100), cleanDetail
		}
		return "", cleanDetail
	}
	if len(nonEmpty) == 1 {
		return compactOneLine(nonEmpty[0], 100), cleanDetail
	}
	return fmt.Sprintf("%s (+%d lines)", compactOneLine(nonEmpty[len(nonEmpty)-1], 84), len(nonEmpty)-1), cleanDetail
}

func grepSplitColon(s string) int {
	offset := 0
	// Skip a Windows drive-letter colon such as "C:/tmp/a.go" or "C:\tmp\a.go".
	if len(s) >= 3 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' && (s[2] == '/' || s[2] == '\\') {
		offset = 2
	}
	if idx := strings.IndexByte(s[offset:], ':'); idx >= 0 {
		return offset + idx
	}
	return -1
}

func compactOneLine(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\t", " "))
	return truncateRunes(s, maxRunes)
}

func firstMeaningfulLine(text string, maxRunes int) string {
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		lower := strings.ToLower(t)
		if strings.Contains(lower, "results (untrusted snippets") {
			continue
		}
		return compactOneLine(t, maxRunes)
	}
	return ""
}

func lastMeaningfulLine(text string, maxRunes int) string {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return compactOneLine(t, maxRunes)
		}
	}
	return ""
}

func countNonEmptyEntries(text string) int {
	n := 0
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "... (") || strings.HasPrefix(t, "… truncated") {
			continue
		}
		n++
	}
	return n
}
