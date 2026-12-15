package acp

import (
	"fmt"
	stdpath "path"
	"path/filepath"
	"strings"
)

const maxCrossWorkspaceDepth = 4

// DetectCrossWorkspaceCommand conservatively reports whether a shell command
// references, navigates to, executes from, or redirects to any path outside
// workspaceRoot (or uses opaque shell execution whose target paths cannot be
// statically verified).
//
// Even in bypass mode, any command returning true here MUST undergo explicit
// user command approval before execution.
func DetectCrossWorkspaceCommand(command, workspaceRoot string) (bool, string) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false, ""
	}
	roots := collectWorkspaceRoots(workspaceRoot)
	return detectCrossWorkspace(trimmed, "", roots, 0)
}

// IsPathOutsideWorkspace performs a fast lexical/symlink check reporting whether
// requested appears to reference a path outside workspaceRoot.
func IsPathOutsideWorkspace(requested, workspaceRoot string) bool {
	req := strings.TrimSpace(requested)
	if req == "" {
		return false
	}
	roots := collectWorkspaceRoots(workspaceRoot)
	outside, _ := checkCrossWorkspaceToken(req, false, "", roots, false)
	return outside
}

func collectWorkspaceRoots(workspaceRoot string) []string {
	ws := strings.TrimSpace(workspaceRoot)
	if ws == "" {
		return nil
	}
	seen := make(map[string]bool, 4)
	var roots []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		cleaned := cleanCrossPath(p)
		if cleaned != "" && !seen[cleaned] {
			seen[cleaned] = true
			roots = append(roots, cleaned)
		}
	}
	add(ws)
	if abs, err := filepath.Abs(ws); err == nil {
		add(abs)
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			add(real)
		}
	}
	if real, err := filepath.EvalSymlinks(ws); err == nil {
		add(real)
	}
	return roots
}

func cleanCrossPath(p string) string {
	if isWindowsDrivePath(p) || strings.HasPrefix(p, `\\`) {
		p = strings.ReplaceAll(p, `\`, "/")
		return stdpath.Clean(p)
	}
	return stdpath.Clean(strings.ReplaceAll(p, `\`, "/"))
}

func isWithinAnyWorkspaceRoot(candidate string, roots []string) bool {
	if len(roots) == 0 || strings.TrimSpace(candidate) == "" {
		return false
	}
	cand := cleanCrossPath(candidate)
	candidates := []string{cand}
	// If candidate exists on local disk, also check its symlink-resolved target so
	// symlinks inside the workspace pointing outside cannot bypass detection, and
	// macOS /var vs /private/var aliases resolve cleanly.
	if real, err := filepath.EvalSymlinks(candidate); err == nil && real != "" {
		rc := cleanCrossPath(real)
		if rc != cand {
			// If symlink resolves outside all roots, immediately reject.
			if !matchesAnyRoot(rc, roots) {
				return false
			}
			candidates = append(candidates, rc)
		}
	}
	for _, c := range candidates {
		if matchesAnyRoot(c, roots) {
			return true
		}
	}
	return false
}

func matchesAnyRoot(cand string, roots []string) bool {
	candLower := strings.ToLower(cand)
	for _, root := range roots {
		if root == "/" {
			if strings.HasPrefix(cand, "/") {
				return true
			}
			continue
		}
		if isWindowsDrivePath(root) {
			rl := strings.ToLower(root)
			if candLower == rl || strings.HasPrefix(candLower, rl+"/") {
				return true
			}
			continue
		}
		if cand == root || strings.HasPrefix(cand, root+"/") {
			return true
		}
	}
	return false
}

func normalizeShellPreserveCase(command string) string {
	s := strings.ReplaceAll(command, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	// POSIX shell removes backslash-newline continuations completely.
	s = strings.ReplaceAll(s, "\\\n", "")
	return s
}

func detectCrossWorkspace(command, startCWD string, roots []string, depth int) (bool, string) {
	if depth > maxCrossWorkspaceDepth {
		return true, "deeply nested shell command"
	}
	norm := normalizeShellPreserveCase(command)
	collapsedLower := collapseShellWhitespace(strings.ToLower(norm))

	// 1. Opaque shell execution whose target paths cannot be verified statically.
	if reason := remoteSubstitutionExecReason(collapsedLower); reason != "" {
		return true, reason
	}
	if hasRemoteScriptFetch(collapsedLower) && pipesIntoShell(collapsedLower) {
		return true, "piped remote script execution"
	}
	if reason := opaqueCrossWorkspaceReason(collapsedLower); reason != "" {
		return true, reason
	}

	// 2. Recursively inspect command substitutions $(...) / `...` and process
	// substitutions <(...) / >(...) outside single quotes.
	for _, sub := range extractShellSubstitutions(norm) {
		if ok, reason := detectCrossWorkspace(sub, startCWD, roots, depth+1); ok {
			return true, "command substitution: " + reason
		}
	}

	// 3. Parse into shell segments preserving quote metadata and track virtual CWD.
	segments := tokenizeShellSegments(norm)
	cwdRel := startCWD
	for _, seg := range segments {
		if seg.resetCWD {
			cwdRel = startCWD
		}
		// Check redirection targets first.
		for _, redir := range seg.redirects {
			if redir.target == "" {
				continue
			}
			if ok, reason := checkCrossWorkspaceToken(redir.target, redir.singleQuoted, cwdRel, roots, false); ok {
				return true, fmt.Sprintf("redirection outside workspace (%s): %s", reason, redir.target)
			}
		}
		if len(seg.tokens) == 0 {
			continue
		}

		// Skip leading KEY=VALUE env assignments, inspecting their values.
		idx := 0
		for idx < len(seg.tokens) && isShellEnvAssign(seg.tokens[idx].text) {
			k, v, _ := strings.Cut(seg.tokens[idx].text, "=")
			if !isBenignToolchainEnvVar(k) {
				if ok, reason := checkCrossWorkspaceToken(v, seg.tokens[idx].singleQuoted, cwdRel, roots, false); ok {
					return true, fmt.Sprintf("env %s references path outside workspace (%s)", k, reason)
				}
			}
			idx++
		}
		if idx >= len(seg.tokens) {
			continue
		}

		// Unwrap transparent wrappers (env, command, exec, time, nice, nohup, timeout, etc.).
		for idx < len(seg.tokens) {
			binName := normalizeRiskBinName(strings.ToLower(seg.tokens[idx].text))
			if binName == "sudo" || binName == "doas" || binName == "su" {
				return true, "privilege escalation operates outside workspace"
			}
			if !isTransparentWrapper(binName) {
				break
			}
			idx++
			// Skip wrapper flags and KEY=VALUE args (checking any path values).
			for idx < len(seg.tokens) {
				tok := seg.tokens[idx]
				if tok.text == "--" {
					idx++
					break
				}
				if binName == "env" && isShellEnvAssign(tok.text) {
					k, v, _ := strings.Cut(tok.text, "=")
					if !isBenignToolchainEnvVar(k) {
						if ok, reason := checkCrossWorkspaceToken(v, tok.singleQuoted, cwdRel, roots, false); ok {
							return true, fmt.Sprintf("env %s references path outside workspace (%s)", k, reason)
						}
					}
					idx++
					continue
				}
				if strings.HasPrefix(tok.text, "-") {
					if ok, reason := checkFlagToken(tok.text, tok.singleQuoted, cwdRel, roots); ok {
						return true, reason
					}
					idx++
					if wrapperFlagTakesValue(binName, tok.text) && idx < len(seg.tokens) {
						valTok := seg.tokens[idx]
						if ok, reason := checkCrossWorkspaceToken(valTok.text, valTok.singleQuoted, cwdRel, roots, false); ok {
							return true, reason
						}
						idx++
					}
					continue
				}
				// timeout takes duration as first positional argument.
				if binName == "timeout" && isDurationLike(tok.text) {
					idx++
					continue
				}
				break
			}
		}
		if idx >= len(seg.tokens) {
			continue
		}

		cmdTok := seg.tokens[idx]
		args := seg.tokens[idx+1:]
		binLower := normalizeRiskBinName(strings.ToLower(cmdTok.text))
		canonBin := canonicalInterpreter(binLower)

		// Command executable itself pointing outside workspace (allow standard system
		// binaries in command position only, e.g. /usr/bin/env, /opt/homebrew/bin/go).
		if ok, reason := checkCrossWorkspaceToken(cmdTok.text, cmdTok.singleQuoted, cwdRel, roots, true); ok {
			return true, fmt.Sprintf("command outside workspace (%s): %s", reason, cmdTok.text)
		}

		// Directory-changing builtins: cd / pushd.
		if binLower == "cd" || binLower == "pushd" {
			target, hasTarget := firstCDTarget(args)
			if !hasTarget {
				return true, binLower + " without arguments navigates to home directory"
			}
			if target.text == "-" {
				return true, binLower + " - navigates to previous directory (may be outside workspace)"
			}
			nextCWD, outside, reason := resolveVirtualCD(target.text, target.singleQuoted, cwdRel, roots)
			if outside {
				return true, fmt.Sprintf("%s outside workspace (%s): %s", binLower, reason, target.text)
			}
			cwdRel = nextCWD
			continue
		}

		// Nested shell (`bash -c "..."`, `sh -lc '...'`, `eval "..."`): recursively inspect.
		if innerCmd, ok := extractNestedShellCommand(binLower, canonBin, args); ok {
			if xws, reason := detectCrossWorkspace(innerCmd, cwdRel, roots, depth+1); xws {
				return true, "nested shell: " + reason
			}
		}

		// Inline interpreter code (`python3 -c "..."`, `node -e "..."`, `perl -e ...`, etc.):
		// scan inline code strings for external path references or home/chdir escapes.
		lowerArgStrs := make([]string, len(args))
		for i, a := range args {
			lowerArgStrs[i] = strings.ToLower(a.text)
		}
		if hasInlineProgram(binLower, lowerArgStrs) {
			if xws, reason := inspectInlineInterpreterArgs(args, cwdRel, roots); xws {
				return true, "inline interpreter: " + reason
			}
		}

		// Determine which argument indices are regex/filter/script literals (not file paths)
		// for common search/text tools (grep, rg, sed, awk, jq) to avoid false positives
		// on patterns like `rg '/api/v1' internal/`.
		skipArgIdx := nonPathPatternArgIndices(binLower, args)

		for i, tok := range args {
			if skipArgIdx[i] {
				continue
			}
			if strings.HasPrefix(tok.text, "-") && tok.text != "-" {
				if ok, reason := checkFlagToken(tok.text, tok.singleQuoted, cwdRel, roots); ok {
					return true, reason
				}
				continue
			}
			if ok, reason := checkCrossWorkspaceToken(tok.text, tok.singleQuoted, cwdRel, roots, false); ok {
				return true, fmt.Sprintf("path outside workspace (%s): %s", reason, tok.text)
			}
		}
	}
	return false, ""
}

// opaqueCrossWorkspaceReason catches shell constructs whose executed program
// cannot be inspected for workspace boundaries: dynamic command names ($CMD),
// piped/redirected bare interpreters (base64 -d | sh, python3 <<EOF), and
// awk/sed shell execution (awk 'system(...)', sed 'e').
func opaqueCrossWorkspaceReason(collapsed string) string {
	for _, seg := range splitShellSegments(blankSingleQuoted(collapsed)) {
		if bin, _ := segmentCommand(seg); strings.HasPrefix(bin, "$") {
			return "command name from variable or substitution"
		}
	}
	if reason := awkSedExecReason(collapsed); reason != "" {
		return reason
	}
	splitStatements := func(r rune) bool { return r == '\n' || r == ';' || r == '&' }
	for idx, stage := range strings.Split(collapsed, "|") {
		for li, stmt := range strings.FieldsFunc(stage, splitStatements) {
			if !isBareInterpreter(strings.Fields(stmt)) {
				continue
			}
			if idx > 0 && li == 0 {
				return "program piped into interpreter"
			}
			if strings.Contains(stmt, "<") {
				return "program redirected into interpreter"
			}
		}
	}
	return ""
}

type shellToken struct {
	text         string
	singleQuoted bool
	quoted       bool
}

type shellRedirect struct {
	target       string
	singleQuoted bool
}

type shellSegment struct {
	tokens    []shellToken
	redirects []shellRedirect
	resetCWD  bool // true when segment follows a pipeline boundary (subshell)
}

func tokenizeShellSegments(s string) []shellSegment {
	var segments []shellSegment
	var cur shellSegment
	flushSeg := func(nextReset bool) {
		if len(cur.tokens) > 0 || len(cur.redirects) > 0 {
			segments = append(segments, cur)
		}
		cur = shellSegment{resetCWD: nextReset}
	}

	n := len(s)
	i := 0
	expectRedirectTarget := false
	skipHeredocDelim := false

	readWord := func() (shellToken, bool) {
		var b strings.Builder
		hasContent := false
		sawSingle := false
		sawNonSingle := false
		quoted := false
		for i < n {
			c := s[i]
			if c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '|' || c == '&' || c == '<' || c == '>' {
				break
			}
			hasContent = true
			if c == '\'' {
				sawSingle = true
				quoted = true
				i++
				for i < n && s[i] != '\'' {
					b.WriteByte(s[i])
					i++
				}
				if i < n && s[i] == '\'' {
					i++
				}
				continue
			}
			if c == '"' {
				sawNonSingle = true
				quoted = true
				i++
				for i < n && s[i] != '"' {
					if s[i] == '\\' && i+1 < n && (s[i+1] == '"' || s[i+1] == '\\' || s[i+1] == '$' || s[i+1] == '`') {
						i++
					}
					b.WriteByte(s[i])
					i++
				}
				if i < n && s[i] == '"' {
					i++
				}
				continue
			}
			if c == '\\' && i+1 < n {
				sawNonSingle = true
				i++
				b.WriteByte(s[i])
				i++
				continue
			}
			sawNonSingle = true
			b.WriteByte(c)
			i++
		}
		return shellToken{
			text:         b.String(),
			singleQuoted: sawSingle && !sawNonSingle,
			quoted:       quoted,
		}, hasContent
	}

	for i < n {
		c := s[i]
		if c == ' ' || c == '\t' {
			i++
			continue
		}
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == '\n' || s[i-1] == ';') {
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}
		if c == '\n' || c == ';' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			flushSeg(false)
			i++
			continue
		}
		if c == '|' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			if i+1 < n && s[i+1] == '|' {
				flushSeg(false)
				i += 2
			} else {
				flushSeg(true)
				i++
			}
			continue
		}
		if c == '&' {
			if i+1 < n && s[i+1] == '>' {
				// &> or &>> redirect
				i += 2
				if i < n && s[i] == '>' {
					i++
				}
				expectRedirectTarget = true
				continue
			}
			expectRedirectTarget = false
			skipHeredocDelim = false
			if i+1 < n && s[i+1] == '&' {
				flushSeg(false)
				i += 2
			} else {
				flushSeg(true)
				i++
			}
			continue
		}
		// Numeric fd prefix before redirection (e.g. 2>, 1>>, 2>&1).
		if c >= '0' && c <= '9' && i+1 < n && (s[i+1] == '>' || s[i+1] == '<') {
			// Only if preceded by whitespace or segment start.
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == ';' || s[i-1] == '\n' || s[i-1] == '|' || s[i-1] == '&' {
				i++
				c = s[i]
			}
		}
		if c == '>' || c == '<' {
			// Process substitution <(...) or >(...) is not a file redirection.
			if i+1 < n && s[i+1] == '(' {
				i += 2
				depth := 1
				for i < n && depth > 0 {
					if s[i] == '(' {
						depth++
					} else if s[i] == ')' {
						depth--
					}
					i++
				}
				continue
			}
			// Heredoc << / <<- / <<<
			if c == '<' && i+1 < n && s[i+1] == '<' {
				i += 2
				if i < n && (s[i] == '<' || s[i] == '-') {
					i++
				}
				skipHeredocDelim = true
				continue
			}
			// fd duplication >&2, <&0, >&-
			if i+1 < n && s[i+1] == '&' {
				i += 2
				// Consume target fd word, not a path unless it's not digits/'-'
				for i < n && (s[i] == ' ' || s[i] == '\t') {
					i++
				}
				tok, ok := readWord()
				if ok && !isFDTarget(tok.text) {
					cur.redirects = append(cur.redirects, shellRedirect{target: tok.text, singleQuoted: tok.singleQuoted})
				}
				continue
			}
			i++
			if i < n && (s[i] == '>' || s[i] == '|' || (c == '<' && s[i] == '>')) {
				i++
			}
			expectRedirectTarget = true
			continue
		}

		tok, ok := readWord()
		if !ok {
			i++
			continue
		}
		if skipHeredocDelim {
			skipHeredocDelim = false
			continue
		}
		if expectRedirectTarget {
			expectRedirectTarget = false
			cur.redirects = append(cur.redirects, shellRedirect{target: tok.text, singleQuoted: tok.singleQuoted})
			continue
		}
		cur.tokens = append(cur.tokens, tok)
	}
	flushSeg(false)
	return segments
}

func isFDTarget(s string) bool {
	if s == "-" || s == "" {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func extractShellSubstitutions(s string) []string {
	var out []string
	n := len(s)
	inSingle := false
	inDouble := false
	for i := 0; i < n; i++ {
		c := s[i]
		if c == '\\' && !inSingle && i+1 < n {
			i++
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle {
			continue
		}
		if (c == '$' || c == '<' || c == '>') && i+1 < n && s[i+1] == '(' {
			// Skip arithmetic $(( ... ))
			if c == '$' && i+2 < n && s[i+2] == '(' {
				continue
			}
			start := i + 2
			depth := 1
			j := start
			sq, dq := false, false
			for j < n && depth > 0 {
				ch := s[j]
				if ch == '\\' && !sq && j+1 < n {
					j += 2
					continue
				}
				if ch == '\'' && !dq {
					sq = !sq
				} else if ch == '"' && !sq {
					dq = !dq
				} else if !sq && !dq {
					if ch == '(' {
						depth++
					} else if ch == ')' {
						depth--
					}
				}
				j++
			}
			if depth == 0 && j-1 > start {
				out = append(out, s[start:j-1])
				i = j - 1
			}
			continue
		}
		if c == '`' {
			start := i + 1
			j := start
			for j < n && s[j] != '`' {
				if s[j] == '\\' && j+1 < n {
					j += 2
					continue
				}
				j++
			}
			if j < n && j > start {
				out = append(out, s[start:j])
				i = j
			}
		}
	}
	return out
}

func isShellEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 && !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func isBenignToolchainEnvVar(name string) bool {
	switch strings.ToUpper(name) {
	case "PATH", "LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH", "PKG_CONFIG_PATH", "MANPATH", "CGO_CFLAGS", "CGO_LDFLAGS":
		return true
	}
	return false
}

func isTransparentWrapper(bin string) bool {
	switch bin {
	case "env", "command", "exec", "time", "nice", "nohup", "timeout", "stdbuf", "builtin", "caffeinate", "ionice":
		return true
	}
	return false
}

func wrapperFlagTakesValue(bin, flag string) bool {
	if strings.Contains(flag, "=") {
		return false
	}
	switch bin {
	case "env":
		return flag == "-u" || flag == "-C" || flag == "--chdir" || flag == "--unset"
	case "nice":
		return flag == "-n" || flag == "--adjustment"
	case "timeout":
		return flag == "-k" || flag == "-s" || flag == "--signal" || flag == "--kill-after"
	case "stdbuf":
		return flag == "-i" || flag == "-o" || flag == "-e"
	}
	return false
}

func isDurationLike(s string) bool {
	if s == "" {
		return false
	}
	trimmed := strings.TrimRight(s, "smhdSMHD")
	if trimmed == "" {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= '0' && c <= '9') || c == '.') {
			return false
		}
	}
	return true
}

func firstCDTarget(args []shellToken) (shellToken, bool) {
	afterDoubleDash := false
	for _, a := range args {
		if !afterDoubleDash {
			if a.text == "--" {
				afterDoubleDash = true
				continue
			}
			if a.text == "-L" || a.text == "-P" || a.text == "-e" || a.text == "-@" {
				continue
			}
		}
		return a, true
	}
	return shellToken{}, false
}

func resolveVirtualCD(target string, singleQuoted bool, cwdRel string, roots []string) (nextRel string, outside bool, reason string) {
	if target == "" {
		return "", true, "empty cd target"
	}
	if ok, r := checkHomeOrEnvEscape(target, singleQuoted); ok {
		return "", true, r
	}
	if isAbsolutePathToken(target) {
		if isWithinAnyWorkspaceRoot(target, roots) {
			return relToAnyRoot(target, roots), false, ""
		}
		return "", true, "absolute path outside workspace"
	}
	if hasParentEscape(target, cwdRel) {
		return "", true, "parent directory traversal"
	}
	joined := stdpath.Clean(stdpath.Join(cwdRel, strings.ReplaceAll(target, `\`, "/")))
	if joined == "." {
		joined = ""
	}
	return joined, false, ""
}

func relToAnyRoot(target string, roots []string) string {
	cand := cleanCrossPath(target)
	for _, r := range roots {
		if cand == r {
			return ""
		}
		if strings.HasPrefix(cand, r+"/") {
			return strings.TrimPrefix(cand, r+"/")
		}
	}
	return ""
}

func extractNestedShellCommand(binLower, canonBin string, args []shellToken) (string, bool) {
	if binLower == "eval" {
		if len(args) == 0 {
			return "", false
		}
		parts := make([]string, len(args))
		for i, a := range args {
			parts[i] = a.text
		}
		return strings.Join(parts, " "), true
	}
	if shellInterpreters[canonBin] {
		for i, a := range args {
			if a.text == "--" {
				break
			}
			if strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && strings.Contains(a.text, "c") {
				if i+1 < len(args) {
					return args[i+1].text, true
				}
			}
		}
	}
	if binLower == "cmd" || binLower == "cmd.exe" {
		for i, a := range args {
			low := strings.ToLower(a.text)
			if low == "/c" || low == "/k" {
				if i+1 < len(args) {
					parts := make([]string, 0, len(args)-(i+1))
					for _, x := range args[i+1:] {
						parts = append(parts, x.text)
					}
					return strings.Join(parts, " "), true
				}
			}
		}
	}
	return "", false
}

func inspectInlineInterpreterArgs(args []shellToken, cwdRel string, roots []string) (bool, string) {
	for _, a := range args {
		text := a.text
		lower := strings.ToLower(text)
		// Dynamic home/chdir helpers in Python/Node/Ruby/Perl/etc.
		for _, marker := range []struct{ needle, reason string }{
			{"expanduser", "home directory expansion"},
			{"path.home(", "home directory access"},
			{".homedir(", "home directory access"},
			{"process.env.home", "home directory env access"},
			{"environ['home'", "home directory env access"},
			{`environ["home"`, "home directory env access"},
			{"os.chdir(", "directory change in inline script"},
			{"process.chdir(", "directory change in inline script"},
		} {
			if strings.Contains(lower, marker.needle) {
				return true, marker.reason
			}
		}
		// Scan quoted substrings and whitespace-separated fragments for external paths.
		for _, q := range quotedStrings(text) {
			if ok, reason := checkCrossWorkspaceToken(q, false, cwdRel, roots, false); ok {
				return true, fmt.Sprintf("%s (%s)", reason, q)
			}
		}
		for _, field := range strings.FieldsFunc(text, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == ';' || r == ',' || r == '(' || r == ')' || r == '\'' || r == '"'
		}) {
			if ok, reason := checkCrossWorkspaceToken(field, false, cwdRel, roots, false); ok {
				return true, fmt.Sprintf("%s (%s)", reason, field)
			}
		}
	}
	return false, ""
}

func nonPathPatternArgIndices(bin string, args []shellToken) map[int]bool {
	skip := map[int]bool{}
	switch bin {
	case "grep", "egrep", "fgrep", "rg", "ripgrep", "ag", "ack":
		hasExplicitPattern := false
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				if !hasExplicitPattern && i+1 < len(args) {
					skip[i+1] = true
				}
				return skip
			}
			if t == "-e" || t == "--regexp" {
				hasExplicitPattern = true
				if i+1 < len(args) {
					skip[i+1] = true
					i++
				}
				continue
			}
			if strings.HasPrefix(t, "--regexp=") || strings.HasPrefix(t, "-e") && len(t) > 2 {
				hasExplicitPattern = true
				skip[i] = true
				continue
			}
			if t == "-f" || t == "--file" {
				hasExplicitPattern = true
				i++ // keep file argument checked!
				continue
			}
			if strings.HasPrefix(t, "-") {
				if grepFlagTakesNonPathValue(t) && i+1 < len(args) {
					skip[i+1] = true
					i++
				}
				continue
			}
			if !hasExplicitPattern {
				skip[i] = true
				hasExplicitPattern = true
			}
		}
	case "sed", "gsed":
		hasScript := false
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				if !hasScript && i+1 < len(args) {
					skip[i+1] = true
				}
				return skip
			}
			if t == "-e" || t == "--expression" {
				hasScript = true
				if i+1 < len(args) {
					skip[i+1] = true
					i++
				}
				continue
			}
			if t == "-f" || t == "--file" {
				hasScript = true
				i++ // keep script file checked!
				continue
			}
			if t == "-i" && i+1 < len(args) && (args[i+1].text == "" || strings.HasPrefix(args[i+1].text, ".")) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-") {
				continue
			}
			if !hasScript {
				skip[i] = true
				hasScript = true
			}
		}
	case "awk", "gawk", "mawk", "nawk", "jq":
		hasProg := false
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				if !hasProg && i+1 < len(args) {
					skip[i+1] = true
				}
				return skip
			}
			if t == "-f" || t == "--from-file" {
				hasProg = true
				i++ // keep file checked!
				continue
			}
			if (t == "-F" || t == "-v" || t == "--arg" || t == "--argjson") && i+1 < len(args) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-") {
				continue
			}
			if !hasProg {
				skip[i] = true
				hasProg = true
			}
		}
	}
	return skip
}

func grepFlagTakesNonPathValue(flag string) bool {
	switch flag {
	case "-A", "-B", "-C", "-m", "-g", "--glob", "--iglob", "-t", "--type", "-T", "--type-not", "--max-count", "--color":
		return true
	}
	return false
}

func checkFlagToken(tok string, singleQuoted bool, cwdRel string, roots []string) (bool, string) {
	// --flag=value or -o=value
	if eq := strings.IndexByte(tok, '='); eq > 0 && eq+1 < len(tok) {
		val := tok[eq+1:]
		if ok, reason := checkCrossWorkspaceToken(val, singleQuoted, cwdRel, roots, false); ok {
			return true, fmt.Sprintf("flag %s references path outside workspace (%s)", tok[:eq], reason)
		}
		return false, ""
	}
	// Attached short path flags like -C/other/repo, -I/other/inc, -f../file, -o/tmp/out.
	if len(tok) > 2 && tok[0] == '-' && tok[1] != '-' {
		rest := tok[2:]
		if isAbsolutePathToken(rest) || strings.HasPrefix(rest, "~") || strings.HasPrefix(rest, "..") || strings.HasPrefix(rest, "$HOME") || strings.HasPrefix(rest, "${HOME}") {
			if ok, reason := checkCrossWorkspaceToken(rest, singleQuoted, cwdRel, roots, false); ok {
				return true, fmt.Sprintf("flag %s references path outside workspace (%s)", tok[:2], reason)
			}
		}
	}
	return false, ""
}

func checkCrossWorkspaceToken(tok string, singleQuoted bool, cwdRel string, roots []string, isCmdPos bool) (bool, string) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return false, ""
	}
	// Harmless devices like /dev/null, /dev/stdout, /dev/stderr, /dev/tty, /dev/fd/N.
	lower := strings.ToLower(tok)
	if isHarmlessSink(lower) || lower == "/dev/stdin" {
		return false, ""
	}
	// Network URLs are not local filesystem paths; file:// URLs ARE local paths.
	if strings.HasPrefix(lower, "file://") {
		localPath := strings.TrimPrefix(tok[len("file://"):], "localhost")
		if localPath != "" && !isWithinAnyWorkspaceRoot(localPath, roots) {
			return true, "file URL outside workspace"
		}
		return false, ""
	}
	for _, scheme := range []string{"http://", "https://", "ftp://", "ssh://", "ws://", "wss://", "git://"} {
		if strings.HasPrefix(lower, scheme) {
			return false, ""
		}
	}
	// Handle key=value arguments like dd of=/tmp/x or make DIR=../other.
	if !isCmdPos && isShellEnvAssign(tok) {
		k, v, _ := strings.Cut(tok, "=")
		if !isBenignToolchainEnvVar(k) {
			return checkCrossWorkspaceToken(v, singleQuoted, cwdRel, roots, false)
		}
		return false, ""
	}

	// Home / user-profile directory references.
	if ok, reason := checkHomeOrEnvEscape(tok, singleQuoted); ok {
		return true, reason
	}

	// Relative parent directory traversal (e.g. "..", "../foo", "a/../../b").
	// Note: git revision ranges like "HEAD~1..HEAD" or "main...HEAD" have no
	// path separator around ".." and are NOT parent traversal.
	if hasParentEscape(tok, cwdRel) {
		return true, "parent directory traversal"
	}

	// Absolute Unix or Windows/UNC paths.
	if isAbsolutePathToken(tok) {
		if isCmdPos && isStandardSystemBinaryPath(tok) {
			return false, ""
		}
		if isWithinAnyWorkspaceRoot(tok, roots) {
			return false, ""
		}
		return true, "absolute path outside workspace"
	}

	return false, ""
}

func checkHomeOrEnvEscape(tok string, singleQuoted bool) (bool, string) {
	if tok == "" {
		return false, ""
	}
	if !singleQuoted {
		if tok == "~" || strings.HasPrefix(tok, "~/") || strings.HasPrefix(tok, `~\`) {
			return true, "home directory reference"
		}
		// ~username or ~username/...
		if tok[0] == '~' && len(tok) > 1 && isIdentChar(tok[1]) {
			return true, "home directory reference"
		}
		lower := strings.ToLower(tok)
		if strings.Contains(lower, "$home") || strings.Contains(lower, "${home}") ||
			strings.Contains(lower, "$userprofile") || strings.Contains(lower, "${userprofile}") ||
			strings.Contains(lower, "%userprofile%") {
			return true, "home environment variable reference"
		}
	}
	return false, ""
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func isAbsolutePathToken(tok string) bool {
	if tok == "" {
		return false
	}
	if tok[0] == '/' {
		return true
	}
	if strings.HasPrefix(tok, `\\`) {
		return true
	}
	return isWindowsDrivePath(tok)
}

func isWindowsDrivePath(p string) bool {
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func hasParentEscape(tok, cwdRel string) bool {
	slash := strings.ReplaceAll(tok, `\`, "/")
	// Quick check: must contain ".." as an actual path segment.
	hasDotDotSeg := false
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			hasDotDotSeg = true
			break
		}
	}
	if !hasDotDotSeg {
		return false
	}
	// Resolve relative to cwdRel inside the workspace root.
	cleaned := stdpath.Clean(stdpath.Join(cwdRel, slash))
	return cleaned == ".." || strings.HasPrefix(cleaned, "../")
}

var standardSystemBinPrefixes = []string{
	"/bin/",
	"/usr/bin/",
	"/usr/local/bin/",
	"/opt/homebrew/bin/",
	"/sbin/",
	"/usr/sbin/",
}

func isStandardSystemBinaryPath(tok string) bool {
	if strings.Contains(tok, "..") {
		return false
	}
	cleaned := stdpath.Clean(tok)
	for _, pre := range standardSystemBinPrefixes {
		if strings.HasPrefix(cleaned, pre) {
			return true
		}
	}
	return false
}
