package cmdguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxCrossWorkspaceDepth = 4

// DetectCrossWorkspaceCommand conservatively reports whether a shell command
// executed from workspaceRoot references, navigates to, executes from, or
// redirects to any path outside workspaceRoot (or uses opaque shell execution
// whose target paths cannot be statically verified).
func DetectCrossWorkspaceCommand(command, workspaceRoot string) (bool, string) {
	return DetectCrossWorkspaceCommandInDir(command, workspaceRoot, workspaceRoot)
}

// DetectCrossWorkspaceExecInDir evaluates an argv-based direct execution
// (program + literal args) without POSIX shell comment/quote tokenization.
func DetectCrossWorkspaceExecInDir(program string, args []string, workspaceRoot, execCWD string) (bool, string) {
	roots := collectWorkspaceRoots(workspaceRoot)
	primaryRoot := primaryWorkspaceRoot(workspaceRoot)
	startDir, outsideCWD := resolveStartDir(execCWD, primaryRoot, roots)
	if outsideCWD {
		return true, "working directory outside workspace: " + strings.TrimSpace(execCWD)
	}
	segs := argvToSegments(program, args, false)
	if len(segs) == 0 {
		return false, ""
	}
	return detectCrossWorkspaceSegments(segs, startDir, roots, 0, nil)
}

func argvToSegments(program string, args []string, lower bool) []shellSegment {
	prog := strings.TrimSpace(program)
	if prog == "" {
		return nil
	}
	if lower {
		prog = strings.ToLower(prog)
	}
	tokens := make([]shellToken, 0, 1+len(args))
	tokens = append(tokens, shellToken{text: prog})
	for _, a := range args {
		if lower {
			a = strings.ToLower(a)
		}
		tokens = append(tokens, shellToken{text: a})
	}
	return []shellSegment{{tokens: tokens}}
}

// DetectCrossWorkspaceCommandInDir behaves like DetectCrossWorkspaceCommand
// while resolving relative paths and symlinks against execCWD (the actual
// working directory the command will run in).
func DetectCrossWorkspaceCommandInDir(command, workspaceRoot, execCWD string) (bool, string) {
	return detectCommandInRoots(command, workspaceRoot, execCWD, collectWorkspaceRoots(workspaceRoot))
}

func detectCommandInRoots(command, workspaceRoot, execCWD string, roots []string) (bool, string) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return false, ""
	}
	primaryRoot := primaryWorkspaceRoot(workspaceRoot)
	startDir, outsideCWD := resolveStartDir(execCWD, primaryRoot, roots)
	if outsideCWD {
		return true, "working directory outside workspace: " + strings.TrimSpace(execCWD)
	}
	return detectCrossWorkspace(trimmed, startDir, roots, 0, nil)
}

func normalizeShellPreserveCase(command string) string {
	s := strings.ReplaceAll(command, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	// POSIX shell removes backslash-newline continuations completely.
	s = strings.ReplaceAll(s, "\\\n", "")
	return s
}

func detectCrossWorkspace(command, startDir string, roots []string, depth int, collect *[]string) (bool, string) {
	if depth > maxCrossWorkspaceDepth {
		return true, "deeply nested shell command"
	}
	norm := normalizeShellPreserveCase(command)
	collapsedLower := collapseShellWhitespace(strings.ToLower(norm))

	// 1. Opaque shell execution whose target paths cannot be verified statically.
	if collect == nil {
		if reason := remoteSubstitutionExecReason(collapsedLower); reason != "" {
			return true, reason
		}
		if hasRemoteScriptFetch(collapsedLower) && pipesIntoShell(collapsedLower) {
			return true, "piped remote script execution"
		}
		if reason := opaqueCrossWorkspaceReason(collapsedLower); reason != "" {
			return true, reason
		}
	}

	// 2. Recursively inspect command substitutions $(...) / `...` and process
	// substitutions <(...) / >(...) outside single quotes.
	for _, sub := range extractShellSubstitutions(norm) {
		if ok, reason := detectCrossWorkspace(sub, startDir, roots, depth+1, collect); ok && collect == nil {
			return true, "command substitution: " + reason
		}
	}

	// 3. Parse into shell segments preserving quote metadata and track actual exec dir.
	segments := tokenizeShellSegments(norm)
	return detectCrossWorkspaceSegments(segments, startDir, roots, depth, collect)
}

func detectCrossWorkspaceSegments(segments []shellSegment, startDir string, roots []string, depth int, collect *[]string) (bool, string) {
	recordPath := func(p string) {
		if collect != nil && strings.TrimSpace(p) != "" {
			*collect = append(*collect, p)
		}
	}
	hasXargs := false
	for _, s := range segments {
		for _, tok := range s.tokens {
			if normalizeRiskBinName(strings.ToLower(tok.text)) == "xargs" {
				hasXargs = true
				break
			}
		}
		if hasXargs {
			break
		}
	}
	currentDir := startDir
	var dirStack []string
	for _, seg := range segments {
		if seg.parenOpen {
			dirStack = append(dirStack, currentDir)
		}
		if seg.parenClose {
			if len(dirStack) > 0 {
				currentDir = dirStack[len(dirStack)-1]
				dirStack = dirStack[:len(dirStack)-1]
			} else {
				currentDir = startDir
			}
		} else if seg.resetCWD {
			currentDir = startDir
		}
		// Check redirection targets first (always explicit path arguments).
		for _, redir := range seg.redirects {
			if redir.target == "" {
				continue
			}
			for _, cand := range expandCrossTokenCandidates(redir.target, redir.hasUnquotedBrace) {
				if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, redir.singleQuoted, redir.startsQuoted, currentDir, roots, false, true); ok {
					recordPath(extPath)
					if collect == nil {
						return true, fmt.Sprintf("redirection outside workspace (%s): %s", reason, redir.target)
					}
				}
			}
		}
		if len(seg.tokens) == 0 {
			continue
		}

		// Skip leading KEY=VALUE env assignments, inspecting their values.
		idx := 0
		for idx < len(seg.tokens) && isShellEnvAssign(seg.tokens[idx].text) {
			k, v, _ := strings.Cut(seg.tokens[idx].text, "=")
			if !isBenignEnvAssign(k, v) {
				for _, cand := range expandCrossTokenCandidates(v, seg.tokens[idx].hasUnquotedBrace) {
					if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, seg.tokens[idx].singleQuoted, seg.tokens[idx].startsQuoted, currentDir, roots, false, false); ok {
						recordPath(extPath)
						if collect == nil {
							return true, fmt.Sprintf("env %s references path outside workspace (%s)", k, reason)
						}
					}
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
				if collect == nil {
					return true, "privilege escalation operates outside workspace"
				}
				idx++
				continue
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
					if !isBenignEnvAssign(k, v) {
						for _, cand := range expandCrossTokenCandidates(v, tok.hasUnquotedBrace) {
							if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, tok.singleQuoted, tok.startsQuoted, currentDir, roots, false, false); ok {
								recordPath(extPath)
								if collect == nil {
									return true, fmt.Sprintf("env %s references path outside workspace (%s)", k, reason)
								}
							}
						}
					}
					idx++
					continue
				}
				if strings.HasPrefix(tok.text, "-") {
					if ok, reason, extPath := checkFlagToken(tok.text, tok.singleQuoted, currentDir, roots); ok {
						recordPath(extPath)
						if collect == nil {
							return true, reason
						}
					}
					idx++
					if wrapperFlagTakesValue(binName, tok.text) && idx < len(seg.tokens) {
						valTok := seg.tokens[idx]
						for _, cand := range expandCrossTokenCandidates(valTok.text, valTok.hasUnquotedBrace) {
							if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, valTok.singleQuoted, valTok.startsQuoted, currentDir, roots, false, false); ok {
								recordPath(extPath)
								if collect == nil {
									return true, reason
								}
							}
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
		for _, cand := range expandCrossTokenCandidates(cmdTok.text, cmdTok.hasUnquotedBrace) {
			if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, cmdTok.singleQuoted, cmdTok.startsQuoted, currentDir, roots, true, false); ok {
				recordPath(extPath)
				if collect == nil {
					return true, fmt.Sprintf("command outside workspace (%s): %s", reason, cmdTok.text)
				}
			}
		}

		// Directory-changing builtins: cd / pushd.
		if binLower == "cd" || binLower == "pushd" {
			target, hasTarget := firstCDTarget(args)
			if !hasTarget {
				if collect == nil {
					return true, binLower + " without arguments navigates to home directory"
				}
				if home, err := os.UserHomeDir(); err == nil && home != "" {
					currentDir = canonicalBestEffort(home)
				}
				continue
			}
			if target.text == "-" {
				if collect == nil {
					return true, binLower + " - navigates to previous directory (may be outside workspace)"
				}
				continue
			}
			nextDir, outside, reason, extPath := resolveVirtualCD(target.text, target.singleQuoted, target.startsQuoted, currentDir, roots)
			if outside {
				recordPath(extPath)
				if collect == nil {
					return true, fmt.Sprintf("%s outside workspace (%s): %s", binLower, reason, target.text)
				}
				if nextDir != "" {
					currentDir = nextDir
				}
				continue
			}
			currentDir = nextDir
			continue
		}

		// Nested shell (`bash -c "..."`, `sh -lc '...'`, `eval "..."`): recursively inspect.
		if innerCmd, ok := extractNestedShellCommand(binLower, canonBin, args); ok {
			if xws, reason := detectCrossWorkspace(innerCmd, currentDir, roots, depth+1, collect); xws && collect == nil {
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
			if xws, reason := inspectInlineInterpreterArgs(args, currentDir, roots, collect); xws && collect == nil {
				return true, "inline interpreter: " + reason
			}
		}

		// Determine which argument indices are regex/filter/script literals (not file paths)
		// for common search/text tools (grep, rg, sed, awk, jq, cut, tr, go test -run, gh api)
		// to avoid false positives on patterns like `rg '/api/v1' internal/`.
		skipArgIdx := nonPathPatternArgIndices(binLower, args, hasXargs)

		for i, tok := range args {
			if skipArgIdx[i] {
				// Even when a sed/awk script is skipped as a regex/filter literal,
				// still inspect embedded file I/O targets (`sed 'r /etc/passwd'`,
				// `sed 's/a/b/w /tmp/x'`, `awk 'BEGIN{getline x < "/etc/passwd"}'`).
				if xws, reason := inspectSedAwkFileIO(binLower, tok.text, currentDir, roots, collect); xws && collect == nil {
					return true, reason
				}
				continue
			}
			if strings.HasPrefix(tok.text, "-") && tok.text != "-" {
				if ok, reason, extPath := checkFlagToken(tok.text, tok.singleQuoted, currentDir, roots); ok {
					recordPath(extPath)
					if collect == nil {
						return true, reason
					}
				}
				continue
			}
			for _, cand := range expandCrossTokenCandidates(tok.text, tok.hasUnquotedBrace) {
				if ok, reason, extPath := checkCrossWorkspaceTokenQuoted(cand, tok.singleQuoted, tok.startsQuoted, currentDir, roots, false, false); ok {
					recordPath(extPath)
					if collect == nil {
						return true, fmt.Sprintf("path outside workspace (%s): %s", reason, tok.text)
					}
				}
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
	return opaqueCommandReason(collapsed, false)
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

func isBenignEnvAssign(name, val string) bool {
	if isBenignToolchainEnvVar(name) {
		return true
	}
	switch strings.ToUpper(name) {
	case "CC", "CXX", "AR", "LD", "AS", "NM", "RANLIB", "STRIP", "PYTHON", "NODE", "RUSTC", "CARGO", "GO":
		return isStandardSystemBinaryPath(val)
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

func resolveVirtualCD(target string, singleQuoted, startsQuoted bool, currentDir string, roots []string) (nextDir string, outside bool, reason string, extPath string) {
	if target == "" {
		return "", true, "empty cd target", ""
	}
	if ok, r := checkHomeOrEnvEscapeQuoted(target, singleQuoted, startsQuoted); ok {
		resolved := canonicalBestEffort(target)
		return resolved, true, r, resolved
	}
	if isAbsolutePathToken(target) {
		resolved := canonicalBestEffortWithDangling(target)
		if isWithinAnyWorkspaceRoot(target, roots) {
			return resolved, false, "", ""
		}
		return resolved, true, "absolute path outside workspace", resolved
	}
	if currentDir == "" {
		if hasParentEscape(target, "") {
			return "", true, "parent directory traversal", ""
		}
		return "", false, "", ""
	}
	candidate := filepath.Clean(filepath.Join(currentDir, filepath.FromSlash(target)))
	resolved := canonicalBestEffortWithDangling(candidate)
	if !matchesAnyRoot(cleanCrossPath(resolved), roots) {
		why := "symlink escapes workspace"
		if !matchesAnyRoot(cleanCrossPath(candidate), roots) {
			why = "parent directory traversal"
		}
		return resolved, true, why, resolved
	}
	return resolved, false, "", ""
}

var (
	awkSystemRE  = regexp.MustCompile(`\bsystem\s*\(`)
	awkPipeCmdRE = regexp.MustCompile(`\|\s*["']|["']\s*\||\|\s*getline\b`)
)
