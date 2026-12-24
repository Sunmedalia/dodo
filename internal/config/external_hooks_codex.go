package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

type codexNotifyKind int

type codexNotifyRange struct {
	startLine int // inclusive line index
	endLine   int // inclusive line index
	kind      codexNotifyKind
}

// tomlScanState tracks cross-line TOML constructs (multiline basic/literal
// strings, multiline arrays, and inline tables) so lines inside a literal are
// never mistaken for top-level table headers or `notify = ...` assignments.
type tomlScanState struct {
	inMultiBasic   bool // inside """..."""
	inMultiLiteral bool // inside '''...'''
	arrayDepth     int  // inside [...]
	braceDepth     int  // inside {...}
}

func (st *tomlScanState) inContinuation() bool {
	return st.inMultiBasic || st.inMultiLiteral || st.arrayDepth > 0 || st.braceDepth > 0
}

// advance scans a single line (or value slice) and updates st for subsequent
// lines, respecting TOML escapes, multiline string quote runs (3..5 quotes),
// single-line strings, comments, and array bracket depth.
func (st *tomlScanState) advance(s string) {
	inBasic := false
	inLiteral := false
	for i := 0; i < len(s); {
		if st.inMultiBasic {
			if s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == '"' {
				run := 0
				for i+run < len(s) && s[i+run] == '"' {
					run++
				}
				if run >= 3 {
					// TOML allows 1-2 extra quotes directly before the closing """ (3..5 total).
					if run > 5 {
						run = 5
					}
					st.inMultiBasic = false
					i += run
					continue
				}
				i += run
				continue
			}
			i++
			continue
		}
		if st.inMultiLiteral {
			if s[i] == '\'' {
				run := 0
				for i+run < len(s) && s[i+run] == '\'' {
					run++
				}
				if run >= 3 {
					if run > 5 {
						run = 5
					}
					st.inMultiLiteral = false
					i += run
					continue
				}
				i += run
				continue
			}
			i++
			continue
		}
		if inBasic {
			if s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == '"' {
				inBasic = false
			}
			i++
			continue
		}
		if inLiteral {
			if s[i] == '\'' {
				inLiteral = false
			}
			i++
			continue
		}
		switch s[i] {
		case '#':
			return
		case '"':
			if i+2 < len(s) && s[i+1] == '"' && s[i+2] == '"' {
				st.inMultiBasic = true
				i += 3
				continue
			}
			inBasic = true
			i++
		case '\'':
			if i+2 < len(s) && s[i+1] == '\'' && s[i+2] == '\'' {
				st.inMultiLiteral = true
				i += 3
				continue
			}
			inLiteral = true
			i++
		case '[':
			st.arrayDepth++
			i++
		case ']':
			if st.arrayDepth > 0 {
				st.arrayDepth--
			}
			i++
		case '{':
			st.braceDepth++
			i++
		case '}':
			if st.braceDepth > 0 {
				st.braceDepth--
			}
			i++
		default:
			i++
		}
	}
}

// findTopLevelCodexNotify scans TOML statements (tracking multiline strings,
// arrays, and inline tables) and locates:
//   - Any top-level `notify` assignment (bare `notify`, double-quoted `"notify"`,
//     or single-quoted `'notify'`), with its full line span and whether its
//     command arguments invoke Dodo's codex hook.
//   - Any top-level conflicting `notify.*` dotted key or `[notify]` / `[[notify]]`
//     table header (marked isDodo: false) so installation never creates invalid
//     duplicate-key TOML.
func findTopLevelCodexNotify(content string) []codexNotifyRange {
	lines := strings.Split(content, "\n")
	var found []codexNotifyRange
	var st tomlScanState
	inTopLevel := true
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if i == 0 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		if st.inContinuation() {
			st.advance(line)
			continue
		}
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		// Any [table] or [[array_table]] header leaves the top-level section.
		if strings.HasPrefix(trim, "[") {
			inTopLevel = false
			if rootKey, ok := parseTOMLTableRootKey(trim); ok && rootKey == "notify" {
				found = append(found, codexNotifyRange{
					startLine: i,
					endLine:   i,
					kind:      codexNotifyCustom,
				})
			}
			continue
		}
		rootKey, dotted, val, ok := parseTOMLKeyAssignment(line)
		if !ok {
			continue
		}
		if !inTopLevel || rootKey != "notify" {
			st.advance(val)
			continue
		}
		end := i
		valBuf := stripTOMLInlineComment(val)
		var notifySt tomlScanState
		notifySt.advance(val)
		for notifySt.inContinuation() && end+1 < len(lines) {
			end++
			part := lines[end]
			if !notifySt.inMultiBasic && !notifySt.inMultiLiteral {
				valBuf += "\n" + stripTOMLInlineComment(part)
			} else {
				valBuf += "\n" + part
			}
			notifySt.advance(part)
		}
		kind := codexNotifyCustom
		if !dotted {
			kind = classifyCodexNotifyValue(valBuf)
		}
		found = append(found, codexNotifyRange{
			startLine: i,
			endLine:   end,
			kind:      kind,
		})
		i = end
	}
	return found
}

// parseTOMLKeyToken parses a single TOML key segment (bare, double-quoted
// basic string with escapes, or single-quoted literal string) from s.
func parseTOMLKeyToken(s string) (key string, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	switch s[0] {
	case '"':
		i := 1
		var sb strings.Builder
		for i < len(s) {
			c := s[i]
			i++
			if c == '"' {
				return sb.String(), s[i:], true
			}
			if c == '\\' {
				if i >= len(s) {
					return "", "", false
				}
				esc := s[i]
				i++
				switch esc {
				case '"', '\\':
					sb.WriteByte(esc)
				case 'b':
					sb.WriteByte('\b')
				case 't':
					sb.WriteByte('\t')
				case 'n':
					sb.WriteByte('\n')
				case 'f':
					sb.WriteByte('\f')
				case 'r':
					sb.WriteByte('\r')
				case 'u':
					if i+4 > len(s) {
						return "", "", false
					}
					v, err := strconv.ParseUint(s[i:i+4], 16, 32)
					if err != nil || !utf8.ValidRune(rune(v)) {
						return "", "", false
					}
					sb.WriteRune(rune(v))
					i += 4
				case 'U':
					if i+8 > len(s) {
						return "", "", false
					}
					v, err := strconv.ParseUint(s[i:i+8], 16, 32)
					if err != nil || !utf8.ValidRune(rune(v)) {
						return "", "", false
					}
					sb.WriteRune(rune(v))
					i += 8
				default:
					return "", "", false
				}
				continue
			}
			sb.WriteByte(c)
		}
		return "", "", false

	case '\'':
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", "", false
		}
		return s[1 : 1+end], s[2+end:], true

	default:
		i := 0
		for i < len(s) {
			c := s[i]
			if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
				i++
				continue
			}
			break
		}
		if i == 0 {
			return "", "", false
		}
		return s[:i], s[i:], true
	}
}

func parseTOMLTableRootKey(trim string) (string, bool) {
	rest := trim
	if strings.HasPrefix(rest, "[[") {
		rest = rest[2:]
	} else if strings.HasPrefix(rest, "[") {
		rest = rest[1:]
	} else {
		return "", false
	}
	key, _, ok := parseTOMLKeyToken(rest)
	return key, ok
}

func parseTOMLKeyAssignment(line string) (rootKey string, dotted bool, val string, ok bool) {
	trim := strings.TrimSpace(line)
	if trim == "" || strings.HasPrefix(trim, "#") {
		return "", false, "", false
	}
	first, rest, parsed := parseTOMLKeyToken(trim)
	if !parsed {
		return "", false, "", false
	}
	rest = strings.TrimLeft(rest, " \t")
	for strings.HasPrefix(rest, ".") {
		dotted = true
		_, nextRest, nextOK := parseTOMLKeyToken(rest[1:])
		if !nextOK {
			return "", false, "", false
		}
		rest = strings.TrimLeft(nextRest, " \t")
	}
	if !strings.HasPrefix(rest, "=") {
		return "", false, "", false
	}
	return first, dotted, strings.TrimSpace(rest[1:]), true
}

func stripTOMLInlineComment(s string) string {
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func parseTOMLStringArray(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, false
	}
	inner := s[1 : len(s)-1]
	var out []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\r' || inner[i] == '\n' || inner[i] == ',') {
			i++
		}
		if i >= len(inner) {
			break
		}
		switch inner[i] {
		case '"':
			i++
			var sb strings.Builder
			closed := false
			for i < len(inner) {
				c := inner[i]
				i++
				if c == '\\' && i < len(inner) {
					esc := inner[i]
					i++
					switch esc {
					case '"', '\\':
						sb.WriteByte(esc)
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					case 'r':
						sb.WriteByte('\r')
					default:
						sb.WriteByte(esc)
					}
					continue
				}
				if c == '"' {
					closed = true
					break
				}
				sb.WriteByte(c)
			}
			if !closed {
				return nil, false
			}
			out = append(out, sb.String())
		case '\'':
			i++
			start := i
			for i < len(inner) && inner[i] != '\'' {
				i++
			}
			if i >= len(inner) {
				return nil, false
			}
			out = append(out, inner[start:i])
			i++
		default:
			return nil, false
		}
	}
	return out, true
}

// classifyCodexNotifyValue distinguishes:
//   - codexNotifyStandaloneDodo: installer-generated standalone argv invocation
//     (`["dodo", "hook", "emit", "--agent", "codex", ...]`), safe to auto-remove.
//   - codexNotifyCompositeDodo: shell wrapper (`["sh", "-c", "... dodo hook emit --agent codex ..."]`)
//     that may chain user commands and must NEVER be deleted automatically.
//   - codexNotifyCustom: any other custom `notify` configuration.
func classifyCodexNotifyValue(raw string) codexNotifyKind {
	val := strings.TrimSpace(stripTOMLInlineComment(raw))
	args, ok := parseTOMLStringArray(val)
	if !ok || len(args) == 0 {
		return codexNotifyCustom
	}
	baseBin := strings.ToLower(filepath.Base(strings.TrimSpace(args[0])))
	if (baseBin == "sh" || baseBin == "bash" || baseBin == "zsh" || baseBin == "dash" || baseBin == "fish") &&
		len(args) >= 3 && (args[1] == "-c" || args[1] == "-lc") {
		if isDodoHookCmd(args[2], "codex") {
			return codexNotifyCompositeDodo
		}
		return codexNotifyCustom
	}
	// Accept ["dodo", "hook", "emit", "--agent", "codex", ...]
	// and ["dodo", "mux", "hook", "emit", "--agent", "codex", ...].
	idx := 1
	if len(args) > idx && strings.EqualFold(args[idx], "mux") {
		idx++
	}
	if len(args) >= idx+4 &&
		strings.EqualFold(args[idx], "hook") &&
		strings.EqualFold(args[idx+1], "emit") &&
		args[idx+2] == "--agent" &&
		strings.EqualFold(args[idx+3], "codex") {
		return codexNotifyStandaloneDodo
	}
	// Also accept ["--agent=codex"] form after `hook emit`.
	if len(args) >= idx+3 &&
		strings.EqualFold(args[idx], "hook") &&
		strings.EqualFold(args[idx+1], "emit") &&
		strings.EqualFold(args[idx+2], "--agent=codex") {
		return codexNotifyStandaloneDodo
	}
	return codexNotifyCustom
}

func isCodexTOMLPath(path string) bool {
	return strings.EqualFold(filepath.Ext(strings.TrimSpace(path)), ".toml")
}

func codexHasDodoNotify(content string) bool {
	for _, r := range findTopLevelCodexNotify(content) {
		if r.kind == codexNotifyStandaloneDodo || r.kind == codexNotifyCompositeDodo {
			return true
		}
	}
	return false
}

func extractCodexNotifyArgs(lines []string, r codexNotifyRange) ([]string, bool) {
	if r.startLine < 0 || r.endLine >= len(lines) || r.startLine > r.endLine {
		return nil, false
	}
	_, _, firstVal, ok := parseTOMLKeyAssignment(lines[r.startLine])
	if !ok {
		return nil, false
	}
	var sb strings.Builder
	sb.WriteString(stripTOMLInlineComment(firstVal))
	for i := r.startLine + 1; i <= r.endLine; i++ {
		sb.WriteByte('\n')
		sb.WriteString(stripTOMLInlineComment(lines[i]))
	}
	return parseTOMLStringArray(sb.String())
}

func installCodexHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, ierr := installCodexHookFileLocked(path, binary, dryRun)
		out = res
		return ierr
	})
	return out, err
}

func installCodexHookFileLocked(path, binary string, dryRun bool) (InstallHookResult, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	line := fmt.Sprintf("notify = [%q, \"hook\", \"emit\", \"--agent\", \"codex\"]", bin)
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallHookResult{}, err
	}
	ranges := findTopLevelCodexNotify(existing)
	lines := strings.Split(existing, "\n")
	for _, r := range ranges {
		if r.kind == codexNotifyCompositeDodo {
			return InstallHookResult{
				Agent:            "codex",
				Path:             path,
				Binary:           bin,
				Added:            0,
				AlreadyInstalled: true,
				Preview:          existing,
			}, nil
		}
		if r.kind == codexNotifyStandaloneDodo {
			// Check if the installed standalone notify already uses the requested binary.
			curArgs, okArgs := extractCodexNotifyArgs(lines, r)
			if okArgs && len(curArgs) > 0 && curArgs[0] == bin {
				return InstallHookResult{
					Agent:            "codex",
					Path:             path,
					Binary:           bin,
					Added:            0,
					AlreadyInstalled: true,
					Preview:          existing,
				}, nil
			}
			// Upgrade only argv[0] in-place so any user-supplied flags (e.g. --no-inbox) are preserved.
			newLine := line
			if okArgs && len(curArgs) > 1 {
				quoted := make([]string, len(curArgs))
				quoted[0] = strconv.Quote(bin)
				for idx := 1; idx < len(curArgs); idx++ {
					quoted[idx] = strconv.Quote(curArgs[idx])
				}
				newLine = "notify = [" + strings.Join(quoted, ", ") + "]"
			}
			var rebuilt []string
			rebuilt = append(rebuilt, lines[:r.startLine]...)
			rebuilt = append(rebuilt, newLine)
			rebuilt = append(rebuilt, lines[r.endLine+1:]...)
			updated := strings.Join(rebuilt, "\n")
			res := InstallHookResult{
				Agent:         "codex",
				Path:          path,
				Binary:        bin,
				Updated:       1,
				UpdatedEvents: []string{"notify"},
				Preview:       updated,
			}
			if dryRun {
				return res, nil
			}
			if err := writeHookFileAtomic(path, []byte(updated), 0o600); err != nil {
				return InstallHookResult{}, err
			}
			return res, nil
		}
	}
	if len(ranges) > 0 {
		return InstallHookResult{}, fmt.Errorf("%s already defines a custom `notify` setting; add manually:\n  %s", path, line)
	}
	bom := ""
	body := existing
	if strings.HasPrefix(body, "\uFEFF") {
		bom = "\uFEFF"
		body = strings.TrimPrefix(body, "\uFEFF")
	}
	updated := bom + line + "\n"
	if strings.TrimSpace(body) != "" {
		updated += "\n" + body
	}
	res := InstallHookResult{
		Agent:       "codex",
		Path:        path,
		Binary:      bin,
		Added:       1,
		AddedEvents: []string{"notify"},
		Preview:     updated,
	}
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, []byte(updated), 0o600); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

func uninstallCodexHookFile(path string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallCodexHookFileLocked(path, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallCodexHookFileLocked(path string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: "codex", Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	content := string(data)
	ranges := findTopLevelCodexNotify(content)
	removeLine := map[int]bool{}
	removed := 0
	compositeFound := 0
	var entries []RemovedHookEntry
	lines := strings.Split(content, "\n")
	for _, r := range ranges {
		if r.kind == codexNotifyCompositeDodo {
			compositeFound++
			continue
		}
		if r.kind != codexNotifyStandaloneDodo {
			continue
		}
		removed++
		cmdDesc := strings.TrimSpace(strings.Join(lines[r.startLine:r.endLine+1], " "))
		if args, ok := extractCodexNotifyArgs(lines, r); ok && len(args) > 0 {
			cmdDesc = strings.Join(args, " ")
		}
		entries = append(entries, RemovedHookEntry{
			Event:   "notify",
			Command: cmdDesc,
		})
		for idx := r.startLine; idx <= r.endLine; idx++ {
			removeLine[idx] = true
		}
		// Remove the single blank separator line inserted after top-level notify
		// (only when followed by more content, preserving any trailing newline).
		if next := r.endLine + 1; next+1 < len(lines) && strings.TrimSpace(lines[next]) == "" {
			removeLine[next] = true
		}
	}
	if removed == 0 {
		if compositeFound > 0 {
			return UninstallHookResult{Agent: "codex", Path: path, SkippedCombined: compositeFound, DryRun: dryRun}, fmt.Errorf("%s uses a combined `notify` shell command; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: "codex", Path: path, DryRun: dryRun}, nil
	}
	kept := make([]string, 0, len(lines))
	preservedUser := false
	for i, ln := range lines {
		if removeLine[i] {
			continue
		}
		if strings.TrimSpace(ln) != "" {
			preservedUser = true
		}
		kept = append(kept, ln)
	}
	res := UninstallHookResult{
		Agent:           "codex",
		Path:            path,
		Removed:         removed,
		RemovedEntries:  entries,
		RemovedEvents:   []string{"notify"},
		SkippedCombined: compositeFound,
		PreservedUser:   preservedUser,
		DryRun:          dryRun,
	}
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return res, nil
}
