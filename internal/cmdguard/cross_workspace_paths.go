package cmdguard

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"
)

func primaryWorkspaceRoot(workspaceRoot string) string {
	ws := strings.TrimSpace(workspaceRoot)
	if ws == "" {
		return ""
	}
	if abs, err := filepath.Abs(ws); err == nil {
		ws = abs
	}
	return filepath.Clean(ws)
}

func resolveStartDir(execCWD, primaryRoot string, roots []string) (startDir string, outside bool) {
	cwd := strings.TrimSpace(execCWD)
	if cwd == "" {
		return primaryRoot, false
	}
	if isAbsolutePathToken(cwd) {
		cand := canonicalBestEffortWithDangling(cwd)
		if cand == "" {
			cand = filepath.Clean(cwd)
		}
		return cand, !matchesAnyRoot(cleanCrossPath(cand), roots)
	}
	if primaryRoot == "" {
		return "", hasParentEscape(cwd, "")
	}
	cand := canonicalBestEffortWithDangling(filepath.Join(primaryRoot, filepath.FromSlash(cwd)))
	if cand == "" {
		cand = filepath.Clean(filepath.Join(primaryRoot, filepath.FromSlash(cwd)))
	}
	return cand, !matchesAnyRoot(cleanCrossPath(cand), roots)
}

func canonicalBestEffort(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
		return filepath.Clean(real)
	}
	cur := p
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil && real != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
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
	// Canonicalize through any existing symlinked ancestor (and dangling leaf
	// symlinks) so both existing and not-yet-created targets under a symlink
	// pointing outside the workspace cannot bypass detection, while macOS
	// /var vs /private/var aliases resolve cleanly.
	if resolved := canonicalBestEffortWithDangling(candidate); resolved != "" {
		rc := cleanCrossPath(resolved)
		if rc != cand {
			return matchesAnyRoot(rc, roots)
		}
	}
	return matchesAnyRoot(cand, roots)
}

func canonicalBestEffortWithDangling(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
		return filepath.Clean(real)
	}
	cur := p
	var tail []string
	for {
		if info, lerr := os.Lstat(cur); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			if linkTarget, rerr := os.Readlink(cur); rerr == nil && linkTarget != "" {
				resolvedLink := linkTarget
				if !filepath.IsAbs(resolvedLink) {
					resolvedLink = filepath.Join(filepath.Dir(cur), resolvedLink)
				}
				full := canonicalBestEffort(resolvedLink)
				for i := len(tail) - 1; i >= 0; i-- {
					full = filepath.Join(full, tail[i])
				}
				return filepath.Clean(full)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil && real != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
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

// expandCrossTokenCandidates expands unquoted shell brace lists such as
// `{/etc/passwd,}` or `/etc/{passwd,shadow}` (capped to 32 candidates) so
// brace expansion cannot mask external or sensitive paths.
func expandCrossTokenCandidates(tok string, hasUnquotedBrace bool) []string {
	if !hasUnquotedBrace || !strings.Contains(tok, "{") || !strings.Contains(tok, "}") {
		return []string{tok}
	}
	expanded := expandBracesBounded(tok, 32)
	if len(expanded) == 0 {
		return []string{tok}
	}
	return expanded
}

func expandBracesBounded(s string, limit int) []string {
	open := -1
	closeIdx := -1
	depth := 0
	hasComma := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			if depth == 0 {
				open = i
				hasComma = false
			}
			depth++
		case ',':
			if depth == 1 {
				hasComma = true
			}
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && open >= 0 {
					if hasComma {
						closeIdx = i
						break
					}
					open = -1
				}
			}
		}
		if closeIdx >= 0 {
			break
		}
	}
	if open < 0 || closeIdx < 0 {
		return []string{s}
	}
	prefix := s[:open]
	body := s[open+1 : closeIdx]
	suffix := s[closeIdx+1:]
	var parts []string
	partStart := 0
	depth = 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, body[partStart:i])
				partStart = i + 1
			}
		}
	}
	parts = append(parts, body[partStart:])

	var out []string
	for _, p := range parts {
		sub := expandBracesBounded(prefix+p+suffix, limit-len(out))
		for _, cand := range sub {
			out = append(out, cand)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func checkFlagToken(tok string, singleQuoted bool, currentDir string, roots []string) (bool, string, string) {
	// --flag=value or -o=value
	if eq := strings.IndexByte(tok, '='); eq > 0 && eq+1 < len(tok) {
		val := tok[eq+1:]
		if ok, reason, extPath := checkCrossWorkspaceToken(val, singleQuoted, currentDir, roots, false, false); ok {
			return true, fmt.Sprintf("flag %s references path outside workspace (%s)", tok[:eq], reason), extPath
		}
		return false, "", ""
	}
	// Attached short path flags like -C/other/repo, -I/other/inc, -f../file, -o/tmp/out, or -Cescape_link.
	if len(tok) > 2 && tok[0] == '-' && tok[1] != '-' {
		rest := tok[2:]
		if isAbsolutePathToken(rest) || strings.HasPrefix(rest, "~") || strings.HasPrefix(rest, "..") || strings.HasPrefix(rest, "$HOME") || strings.HasPrefix(rest, "${HOME}") {
			if ok, reason, extPath := checkCrossWorkspaceToken(rest, singleQuoted, currentDir, roots, false, false); ok {
				return true, fmt.Sprintf("flag %s references path outside workspace (%s)", tok[:2], reason), extPath
			}
		} else if extPath, escaped := checkRelativeLocalEscape(rest, currentDir, roots, false); escaped {
			return true, fmt.Sprintf("flag %s references path outside workspace", tok[:2]), extPath
		}
	}
	return false, "", ""
}

func checkCrossWorkspaceToken(tok string, singleQuoted bool, currentDir string, roots []string, isCmdPos, isExplicitPath bool) (bool, string, string) {
	return checkCrossWorkspaceTokenQuoted(tok, singleQuoted, singleQuoted, currentDir, roots, isCmdPos, isExplicitPath)
}

func checkCrossWorkspaceTokenQuoted(tok string, singleQuoted, startsQuoted bool, currentDir string, roots []string, isCmdPos, isExplicitPath bool) (bool, string, string) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return false, "", ""
	}
	// Harmless devices like /dev/null, /dev/stdout, /dev/stderr, /dev/tty, /dev/fd/N.
	lower := strings.ToLower(tok)
	if isHarmlessSink(lower) || lower == "/dev/stdin" {
		return false, "", ""
	}
	// Network URLs are not local filesystem paths; file:// URLs ARE local paths.
	if strings.HasPrefix(lower, "file://") {
		localPath := strings.TrimPrefix(tok[len("file://"):], "localhost")
		if localPath != "" && !isWithinAnyWorkspaceRoot(localPath, roots) {
			return true, "file URL outside workspace", canonicalBestEffort(localPath)
		}
		return false, "", ""
	}
	for _, scheme := range []string{"http://", "https://", "ftp://", "ssh://", "ws://", "wss://", "git://"} {
		if strings.HasPrefix(lower, scheme) {
			return false, "", ""
		}
	}
	// Handle key=value arguments like dd of=/tmp/x or make DIR=../other.
	if !isCmdPos && isShellEnvAssign(tok) {
		k, v, _ := strings.Cut(tok, "=")
		if !isBenignEnvAssign(k, v) {
			return checkCrossWorkspaceTokenQuoted(v, singleQuoted, startsQuoted, currentDir, roots, false, isExplicitPath)
		}
		return false, "", ""
	}
	// Handle curl/CLI file-read prefixes like `-d @/etc/passwd` or `-F file=@~/.ssh/id_rsa`.
	if !isCmdPos && strings.HasPrefix(tok, "@") && len(tok) > 1 {
		rest := tok[1:]
		if isAbsolutePathToken(rest) || strings.HasPrefix(rest, "~") || containsDotDotSegment(rest) ||
			strings.HasPrefix(strings.ToLower(rest), "$home") || strings.HasPrefix(strings.ToLower(rest), "${home}") {
			return checkCrossWorkspaceTokenQuoted(rest, singleQuoted, false, currentDir, roots, false, true)
		}
		if extPath, escaped := checkRelativeLocalEscape(rest, currentDir, roots, true); escaped {
			return true, "symlink escapes workspace", extPath
		}
	}

	// Home / user-profile directory references.
	if ok, reason := checkHomeOrEnvEscapeQuoted(tok, singleQuoted, startsQuoted); ok {
		return true, reason, canonicalBestEffort(tok)
	}

	// Absolute Unix or Windows/UNC paths.
	if isAbsolutePathToken(tok) {
		if isCmdPos && isStandardSystemBinaryPath(tok) {
			return false, "", ""
		}
		if isWithinAnyWorkspaceRoot(tok, roots) {
			return false, "", ""
		}
		return true, "absolute path outside workspace", canonicalBestEffortWithDangling(tok)
	}

	// Relative parent directory traversal (e.g. "..", "../foo", "a/../../b").
	// Note: git revision ranges like "HEAD~1..HEAD" or "main...HEAD" have no
	// path separator around ".." and are NOT parent traversal.
	if containsDotDotSegment(tok) {
		if currentDir != "" {
			resolved := canonicalBestEffortWithDangling(filepath.Join(currentDir, filepath.FromSlash(tok)))
			if !matchesAnyRoot(cleanCrossPath(resolved), roots) {
				return true, "parent directory traversal", resolved
			}
			return false, "", ""
		}
		if hasParentEscape(tok, "") {
			return true, "parent directory traversal", ""
		}
	}

	// Relative path resolved against currentDir (actual execution directory):
	// catches symlinks escaping workspace, as well as relative path targets when
	// currentDir itself is already outside workspaceRoot. In command position,
	// only path-qualified invocations (e.g. ./run.sh, sub/run.sh) resolve locally;
	// bare command names resolve via $PATH.
	if !isCmdPos || strings.ContainsAny(tok, `/\`) {
		if extPath, escaped := checkRelativeLocalEscape(tok, currentDir, roots, isExplicitPath); escaped {
			reason := "symlink escapes workspace"
			if currentDir != "" && !matchesAnyRoot(cleanCrossPath(currentDir), roots) {
				reason = "relative path in external working directory"
			}
			return true, reason, extPath
		}
	}

	return false, "", ""
}

// checkRelativeLocalEscape checks whether a relative path token resolved from
// currentDir escapes workspaceRoot (via symlink when currentDir is inside the
// workspace, or as an explicit/path-qualified/existing target when currentDir
// is already outside the workspace).
func checkRelativeLocalEscape(tok, currentDir string, roots []string, isExplicitPath bool) (string, bool) {
	if currentDir == "" || len(roots) == 0 || tok == "" || tok == "." {
		return "", false
	}
	if strings.ContainsRune(tok, 0) {
		return "", false
	}
	candidate := filepath.Clean(filepath.Join(currentDir, filepath.FromSlash(tok)))
	curInside := matchesAnyRoot(cleanCrossPath(currentDir), roots)

	if !curInside {
		// Already executing outside the workspace: resolve explicit paths
		// (redirections), path-qualified tokens (e.g. sub/out.txt), or existing
		// filesystem entries/symlinks relative to currentDir.
		if !isExplicitPath && !strings.ContainsAny(tok, `/\`) {
			if _, err := os.Lstat(candidate); err != nil {
				return "", false
			}
		}
		resolved := canonicalBestEffortWithDangling(candidate)
		if !matchesAnyRoot(cleanCrossPath(resolved), roots) {
			return resolved, true
		}
		return "", false
	}

	if !matchesAnyRoot(cleanCrossPath(candidate), roots) {
		return canonicalBestEffortWithDangling(candidate), true
	}

	// Fast path: target exists (or resolves through existing symlinks).
	if real, err := filepath.EvalSymlinks(candidate); err == nil && real != "" {
		if !matchesAnyRoot(cleanCrossPath(real), roots) {
			return filepath.Clean(real), true
		}
		return "", false
	}

	// Target does not exist or is a dangling symlink. Walk up from candidate
	// toward the workspace boundary to check dangling symlinks and symlinked parent dirs.
	cur := candidate
	var tail []string
	for cur != "" && matchesAnyRoot(cleanCrossPath(cur), roots) {
		if info, lerr := os.Lstat(cur); lerr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				if linkTarget, rerr := os.Readlink(cur); rerr == nil && linkTarget != "" {
					resolvedLink := linkTarget
					if !filepath.IsAbs(resolvedLink) {
						resolvedLink = filepath.Join(filepath.Dir(cur), resolvedLink)
					}
					full := canonicalBestEffort(resolvedLink)
					for i := len(tail) - 1; i >= 0; i-- {
						full = filepath.Join(full, tail[i])
					}
					if !matchesAnyRoot(cleanCrossPath(full), roots) {
						return filepath.Clean(full), true
					}
				}
			}
			if real, serr := filepath.EvalSymlinks(cur); serr == nil && real != "" {
				full := filepath.Clean(real)
				for i := len(tail) - 1; i >= 0; i-- {
					full = filepath.Join(full, tail[i])
				}
				if !matchesAnyRoot(cleanCrossPath(full), roots) {
					return full, true
				}
				return "", false
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
	return "", false
}

func containsDotDotSegment(tok string) bool {
	slash := strings.ReplaceAll(tok, `\`, "/")
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func checkHomeOrEnvEscapeQuoted(tok string, singleQuoted, startsQuoted bool) (bool, string) {
	if tok == "" {
		return false, ""
	}
	// POSIX shell only performs tilde expansion when the leading '~' is unquoted;
	// double-quoted "~" or "~/foo" is a literal string.
	if !singleQuoted && !startsQuoted {
		if tok == "~" || strings.HasPrefix(tok, "~/") || strings.HasPrefix(tok, `~\`) {
			return true, "home directory reference"
		}
		// ~username or ~username/...
		if tok[0] == '~' && len(tok) > 1 && isIdentChar(tok[1]) {
			return true, "home directory reference"
		}
	}
	if !singleQuoted {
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
	cleaned := stdpath.Clean(strings.ReplaceAll(tok, `\`, "/"))
	for _, pre := range standardSystemBinPrefixes {
		if strings.HasPrefix(cleaned, pre) {
			return true
		}
	}
	lower := strings.ToLower(cleaned)
	if len(lower) >= 3 && lower[0] >= 'a' && lower[0] <= 'z' && lower[1] == ':' && lower[2] == '/' {
		rest := lower[3:]
		for _, pre := range []string{
			"windows/system32/",
			"windows/syswow64/",
			"program files/powershell/",
			"program files (x86)/powershell/",
		} {
			if strings.HasPrefix(rest, pre) {
				return true
			}
		}
	}
	return false
}
