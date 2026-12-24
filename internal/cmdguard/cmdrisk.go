package cmdguard

import (
	"context"
	"strings"
	"time"

	"dodo/internal/git"
)

// CommandRisk classifies shell command blast radius for deterministic approval policy.
type CommandRisk uint8

const (
	RiskLow    CommandRisk = iota // clearly read-only inspection commands
	RiskMedium                    // workspace builds, tests, formatters, normal dev commands
	RiskHigh                      // destructive, privilege-escalating, piped network exec, or git history rewrite
)

func (r CommandRisk) String() string {
	switch r {
	case RiskLow:
		return "low"
	case RiskHigh:
		return "high"
	default:
		return "medium"
	}
}

// ClassifyCommandRisk inspects a shell command string conservatively.
// Any shell chaining, redirection, or subshell defaults to at least Medium;
// destructive/network-pipe/privilege patterns always escalate to High.
//
// It is a best-effort deny-list used to pick the approval UX (e.g. High never
// offers or honors allow_always); it is NOT a sandbox.
func ClassifyCommandRisk(command string) (CommandRisk, string) {
	return ClassifyCommandRiskInWorkspace(command, "")
}

// ClassifyCommandRiskInWorkspace behaves like ClassifyCommandRisk while
// allowing absolute redirections / tee targets that resolve inside workspaceRoot.
func ClassifyCommandRiskInWorkspace(command, workspaceRoot string) (CommandRisk, string) {
	return ClassifyCommandRiskInDir(command, workspaceRoot, workspaceRoot)
}

// ClassifyCommandRiskInDir resolves ambiguous checkout targets against the
// execution directory. Pass an empty cwd when the filesystem is not local.
func ClassifyCommandRiskInDir(command, workspaceRoot, cwd string) (CommandRisk, string) {
	return classifyCommandRiskDepth(command, collectWorkspaceRoots(workspaceRoot), cwd, 0)
}

// ClassifyExecRiskInDir evaluates an argv-based direct execution (program +
// literal args) without POSIX shell comment/quote tokenization.
func ClassifyExecRiskInDir(program string, args []string, workspaceRoot, cwd string) (CommandRisk, string) {
	prog := strings.TrimSpace(program)
	if prog == "" {
		return RiskHigh, "empty command"
	}
	fields := make([]string, 0, 1+len(args))
	fields = append(fields, prog)
	fields = append(fields, args...)
	lower := strings.ToLower(strings.Join(fields, " "))
	collapsed := collapseShellWhitespace(lower)
	roots := collectWorkspaceRoots(workspaceRoot)
	segs := argvToSegments(prog, args, true)
	origSegs := argvToSegments(prog, args, false)
	if hasFindExecSegments(segs) {
		return RiskHigh, "find with exec/delete"
	}
	if hasFdExecSegments(origSegs) {
		return RiskHigh, "fd with exec"
	}
	if hasBatPagerSegments(segs) {
		return RiskHigh, "bat executes external pager or config"
	}
	if hasSortExecSegments(segs) {
		return RiskHigh, "sort executes compression program"
	}
	if hasRecursiveForceRemoveSegments(segs) {
		return RiskHigh, "recursive force delete"
	}
	if hasWindowsRecursiveDeleteSegments(segs) {
		return RiskHigh, "windows recursive delete"
	}
	if reason := windowsHighRiskReasonSegments(segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := unixHighRiskReasonSegments(collapsed, origSegs, roots, cwd, 0); reason != "" {
		return RiskHigh, reason
	}
	if reason := remoteSubstitutionExecReasonSegments(collapsed, segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := opaqueCommandReasonSegments(segs, origSegs, roots, true); reason != "" {
		return RiskHigh, reason
	}
	return classifySimpleFieldsRisk(fields, collapsed)
}

func classifyCommandRiskDepth(command string, roots []string, cwd string, depth int) (CommandRisk, string) {
	if depth > maxCrossWorkspaceDepth {
		return RiskHigh, "deeply nested shell command"
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return RiskHigh, "empty command"
	}
	lower := strings.ToLower(trimmed)
	collapsed := collapseShellWhitespace(lower)

	if strings.Contains(blankAllQuoted(collapsed), ":(){") {
		return RiskHigh, "fork bomb"
	}
	segs := collectParsedSegments(collapsed)
	origSegs := segs
	if len(roots) > 0 || trimmed != lower {
		origSegs = collectParsedSegments(normalizeShellPreserveCase(trimmed))
	}
	if hasFindExecSegments(segs) {
		return RiskHigh, "find with exec/delete"
	}
	if hasFdExecSegments(origSegs) {
		return RiskHigh, "fd with exec"
	}
	if hasBatPagerSegments(segs) {
		return RiskHigh, "bat executes external pager or config"
	}
	if hasSortExecSegments(segs) {
		return RiskHigh, "sort executes compression program"
	}
	if hasRecursiveForceRemoveSegments(segs) {
		return RiskHigh, "recursive force delete"
	}
	if hasWindowsRecursiveDeleteSegments(segs) {
		return RiskHigh, "windows recursive delete"
	}
	if reason := windowsHighRiskReasonSegments(segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := unixHighRiskReasonSegments(collapsed, origSegs, roots, cwd, depth); reason != "" {
		return RiskHigh, reason
	}
	if reason := remoteSubstitutionExecReasonSegments(collapsed, segs); reason != "" {
		return RiskHigh, reason
	}
	if reason := opaqueCommandReasonSegments(segs, origSegs, roots, true); reason != "" {
		return RiskHigh, reason
	}
	if hasRemoteScriptFetchSegments(segs) && pipesIntoShellSegments(segs) {
		return RiskHigh, "piped remote script execution"
	}
	if hasRedirectOutsideWorkspaceSegments(origSegs, roots) {
		return RiskHigh, "redirection outside workspace"
	}

	// Allow simple read-only pipelines (a | b | c) where NO other shell
	// metacharacters (;, &, >, <, `, $, (), {}, \n, ||) appear and every stage is RiskLow.
	if strings.Contains(trimmed, "|") && !strings.Contains(trimmed, "||") && !strings.ContainsAny(trimmed, ";&><`$(){}\n") {
		parts := strings.Split(trimmed, "|")
		allLow := len(parts) >= 2
		for _, part := range parts {
			seg := strings.TrimSpace(part)
			if seg == "" {
				allLow = false
				break
			}
			r, _ := classifyCommandRiskDepth(seg, roots, cwd, depth+1)
			if r != RiskLow {
				allLow = false
				break
			}
		}
		if allLow {
			return RiskLow, "read-only pipeline"
		}
		return RiskMedium, "compound shell expression"
	}

	// Shell metacharacters prevent guaranteeing pure read-only execution.
	if strings.ContainsAny(trimmed, ";|&><`$(){}\n") {
		return RiskMedium, "compound shell expression"
	}

	var fields []string
	if len(origSegs) == 1 && len(origSegs[0].tokens) > 0 {
		fields = make([]string, len(origSegs[0].tokens))
		for i, tok := range origSegs[0].tokens {
			fields[i] = tok.text
		}
	} else {
		fields = strings.Fields(trimmed)
	}
	if len(fields) == 0 {
		return RiskMedium, ""
	}
	return classifySimpleFieldsRisk(fields, lower)
}

func classifySimpleFieldsRisk(fields []string, lower string) (CommandRisk, string) {
	bin := normalizeRiskBinName(fields[0])
	switch bin {
	case "ls", "dir", "pwd", "cat", "type", "head", "tail", "wc", "stat", "which", "where", "file", "echo", "printf", "uname", "ver",
		"nl", "cut", "tr", "uniq", "basename", "dirname", "realpath", "du", "df", "date", "whoami", "hostname", "jq", "diff", "findstr",
		"id", "nproc", "lscpu", "free", "uptime", "readlink", "md5sum", "sha1sum", "sha256sum", "sha512sum", "cksum",
		"strings", "nm", "readelf", "objdump", "pkg-config", "getconf", "lsb_release",
		"comm", "paste", "column", "expand", "fold", "rev", "tac", "hexdump", "od":
		return RiskLow, "read-only command"
	case "bat", "batcat":
		for _, f := range fields[1:] {
			lf := strings.ToLower(normalizePosixFlagToken(f))
			if lf == "--" {
				break
			}
			if lf == "--pager" || strings.HasPrefix(lf, "--pager=") ||
				lf == "--config-file" || strings.HasPrefix(lf, "--config-file=") ||
				lf == "--config-dir" || strings.HasPrefix(lf, "--config-dir=") ||
				lf == "--lessopen" {
				return RiskHigh, "bat executes external pager or config"
			}
			if lf == "cache" || lf == "--paging" || strings.HasPrefix(lf, "--paging=") ||
				lf == "--cache-dir" || strings.HasPrefix(lf, "--cache-dir=") {
				return RiskMedium, "bat cache or paging control"
			}
		}
		return RiskLow, "read-only command"
	case "sort":
		for _, f := range fields[1:] {
			lf := strings.ToLower(normalizePosixFlagToken(f))
			if lf == "--" {
				break
			}
			if lf == "--compress-program" || strings.HasPrefix(lf, "--compress-program=") {
				return RiskHigh, "sort executes compression program"
			}
			if lf == "-o" || strings.HasPrefix(lf, "-o") || strings.HasPrefix(lf, "--output") ||
				(len(lf) >= 2 && lf[0] == '-' && lf[1] != '-' && strings.ContainsRune(lf[1:], 'o')) {
				return RiskMedium, "sort writes output file"
			}
		}
		return RiskLow, "read-only sort"
	case "rg", "grep", "tree":
		if bin == "rg" && (strings.Contains(lower, "--pre") || strings.Contains(lower, "--search-zip") || strings.Contains(lower, " -z")) {
			return RiskMedium, "ripgrep preprocessor executes commands"
		}
		if bin == "tree" && strings.Contains(lower, " -o") {
			return RiskMedium, "tree writes output file"
		}
		return RiskLow, "read-only search"
	case "find":
		for _, f := range fields[1:] {
			switch strings.ToLower(f) {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete":
				return RiskHigh, "find with exec/delete"
			case "-fprint", "-fprint0", "-fprintf", "-fls":
				return RiskMedium, "find writes output file"
			}
		}
		return RiskLow, "read-only search"
	case "fd", "fdfind":
		for _, f := range fields[1:] {
			if isFdExecFlag(f) {
				return RiskHigh, "fd with exec"
			}
		}
		return RiskLow, "read-only search"
	case "git":
		sub, gargs, safeGlobal := gitReadOnlySubcommand(fields[1:])
		if safeGlobal && sub != "" {
			switch strings.ToLower(sub) {
			case "status", "diff", "log", "show", "rev-parse", "blame", "ls-files", "ls-tree", "describe", "shortlog", "rev-list", "cat-file", "grep", "--version":
				if strings.Contains(lower, "--output") || strings.Contains(lower, "--ext-diff") {
					return RiskMedium, "git writes output or runs external diff"
				}
				return RiskLow, "read-only git query"
			case "branch":
				// Read-only only when listing/showing branches (no positional branch creation or delete/move/copy flags).
				readOnly := true
				for _, f := range gargs {
					if !strings.HasPrefix(f, "-") {
						readOnly = false
						break
					}
					switch f {
					case "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose", "--list", "--show-current", "--merged", "--no-merged", "--contains":
					default:
						readOnly = false
					}
				}
				if readOnly {
					return RiskLow, "read-only git branch query"
				}
			case "tag":
				if len(gargs) == 0 || (len(gargs) == 1 && (gargs[0] == "-l" || gargs[0] == "--list")) {
					return RiskLow, "read-only git tag list"
				}
			case "remote":
				if len(gargs) == 0 || (len(gargs) == 1 && (gargs[0] == "-v" || gargs[0] == "--verbose")) {
					return RiskLow, "read-only git remote list"
				}
			case "config":
				if len(gargs) >= 1 && (gargs[0] == "--get" || gargs[0] == "--get-all" || gargs[0] == "--list" || gargs[0] == "-l") {
					return RiskLow, "read-only git config query"
				}
			}
		}
		return RiskMedium, "git mutation"
	case "go":
		if len(fields) >= 2 {
			switch fields[1] {
			case "version":
				return RiskLow, "read-only go inspection"
			case "env":
				for _, f := range fields[2:] {
					if f == "-w" || f == "-u" || strings.HasPrefix(f, "-w=") || strings.HasPrefix(f, "-u=") {
						return RiskMedium, "go env mutation"
					}
				}
				return RiskLow, "read-only go inspection"
			case "list", "doc":
				return RiskLow, "read-only go inspection"
			}
		}
		return RiskMedium, "go toolchain command"
	case "node", "npm", "npx", "python", "python3", "rustc", "cargo", "gh",
		"gcc", "g++", "clang", "clang++", "make", "cmake", "uv", "pip", "pip3", "docker", "podman", "kubectl", "bwrap":
		if len(fields) == 2 && (fields[1] == "--version" || fields[1] == "-v" || fields[1] == "-V") {
			return RiskLow, "read-only version check"
		}
	}
	return RiskMedium, "workspace command"
}

// hasRecursiveForceRemove detects rm with both recursive and force flags in any
// spelling: -rf, -fr, -Rf, -r -f, --recursive --force, etc.
func hasRecursiveForceRemoveSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "rm" {
			continue
		}
		recursive, force := false, false
		for _, arg := range args {
			switch {
			case arg == "--recursive":
				recursive = true
			case arg == "--force":
				force = true
			case strings.HasPrefix(arg, "--"):
			case strings.HasPrefix(arg, "-"):
				if strings.ContainsAny(arg, "r") {
					recursive = true
				}
				if strings.Contains(arg, "f") {
					force = true
				}
			}
		}
		if recursive && force {
			return true
		}
		// rm -r alone on broad targets is still dangerous.
		if recursive {
			for _, arg := range args {
				if arg == "/" || arg == "~" || arg == "*" || arg == "." || arg == ".." || strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "~") {
					return true
				}
			}
		}
	}
	return false
}

func gitPushMayDeleteRefs(args []string) bool {
	for _, arg := range args {
		// Git accepts unambiguous long-option prefixes, including --pru.
		prune := strings.HasPrefix(arg, "--pru") && strings.HasPrefix("--prune", arg)
		if arg == "-f" || strings.HasPrefix(arg, "--force") || prune || arg == "--mirror" || arg == "--delete" || arg == "-d" ||
			(strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "f")) ||
			strings.HasPrefix(arg, "+") || strings.HasPrefix(arg, ":") {
			return true
		}
	}
	return false
}

func pipesIntoShell(collapsed string) bool {
	return pipesIntoShellSegments(collectParsedSegments(collapsed))
}

func pipesIntoShellSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		if !seg.afterPipe {
			continue
		}
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		if fam := canonicalInterpreter(bin); shellInterpreters[fam] || scriptInterpreters[fam] {
			return true
		}
	}
	return false
}

func hasFindExecSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "find" {
			continue
		}
		for _, arg := range args {
			switch arg {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete":
				return true
			}
		}
	}
	return false
}

func isFdExecFlag(arg string) bool {
	arg = normalizePosixFlagToken(arg)
	if arg == "--" {
		return false
	}
	lower := strings.ToLower(arg)
	if lower == "--exec" || lower == "--exec-batch" ||
		strings.HasPrefix(lower, "--exec=") || strings.HasPrefix(lower, "--exec-batch=") {
		return true
	}
	if len(arg) >= 2 && arg[0] == '-' && arg[1] != '-' {
		if arg == "-x" || arg == "-X" {
			return true
		}
		for i := 1; i < len(arg); i++ {
			switch arg[i] {
			case 'x', 'X':
				return true
			case 'H', 'I', 'u', 'p', 's', 'i', 'g', 'F', 'a', 'l', 'L', '0', '1', 'q', 'h', 'V':
			default:
				return false
			}
		}
	}
	return false
}

func hasFdExecSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "fd" && bin != "fdfind" {
			continue
		}
		for _, arg := range args {
			if arg == "--" {
				break
			}
			if isFdExecFlag(arg) {
				return true
			}
		}
	}
	return false
}

func hasBatPagerSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "bat" && bin != "batcat" {
			continue
		}
		for _, arg := range args {
			arg = strings.ToLower(normalizePosixFlagToken(arg))
			if arg == "--" {
				break
			}
			if arg == "--pager" || strings.HasPrefix(arg, "--pager=") ||
				arg == "--config-file" || strings.HasPrefix(arg, "--config-file=") ||
				arg == "--config-dir" || strings.HasPrefix(arg, "--config-dir=") ||
				arg == "--lessopen" {
				return true
			}
		}
	}
	return false
}

func hasSortExecSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, args, _ := segmentCommandTokens(seg.tokens, true)
		if bin != "sort" {
			continue
		}
		for _, arg := range args {
			arg = strings.ToLower(normalizePosixFlagToken(arg))
			if arg == "--" {
				break
			}
			if arg == "--compress-program" || strings.HasPrefix(arg, "--compress-program=") {
				return true
			}
		}
	}
	return false
}

// normalizePosixFlagToken strips outer quotes and POSIX backslash escapes from
// non-Windows-path flag tokens (e.g. \--pager=sh, --\pager=sh, \-x).
func normalizePosixFlagToken(arg string) string {
	s := strings.Trim(arg, `'"`)
	if isWindowsDrivePath(s) || strings.HasPrefix(s, `\\`) {
		return s
	}
	return strings.ReplaceAll(s, `\`, "")
}

func normalizeRiskBinName(tok string) string {
	b := strings.ToLower(strings.NewReplacer(`"`, "", `'`, "").Replace(strings.TrimSpace(tok)))
	if isWindowsDrivePath(b) || strings.HasPrefix(b, `\\`) {
		if idx := strings.LastIndexAny(b, `/\`); idx >= 0 {
			b = b[idx+1:]
		}
		return strings.TrimSuffix(b, ".exe")
	}
	if idx := strings.LastIndexByte(b, '/'); idx >= 0 {
		b = b[idx+1:]
	}
	// Strip POSIX backslash escapes inside bare command names (e.g. \rm, r\m, s\h).
	b = strings.ReplaceAll(b, `\`, "")
	return strings.TrimSuffix(b, ".exe")
}

func hasRemoteScriptFetch(collapsed string) bool {
	return hasRemoteScriptFetchSegments(collectParsedSegments(collapsed))
}

func hasRemoteScriptFetchSegments(segs []shellSegment) bool {
	for _, seg := range segs {
		bin, _, _, _ := segmentCommandTokens(seg.tokens, true)
		switch bin {
		case "curl", "wget", "iwr", "irm", "invoke-webrequest", "invoke-restmethod":
			return true
		}
	}
	return false
}

// hasRedirectOutsideWorkspaceSegments reports output redirection (>, >>, &>, 2>)
// parsed quote-aware whose target is an absolute, home-relative, or drive-letter
// path outside workspace roots. Harmless sinks (/dev/null, /dev/stdout, /dev/stderr,
// /dev/fd/N) and paths inside roots are allowed.
func hasRedirectOutsideWorkspaceSegments(segs []shellSegment, roots []string) bool {
	for _, seg := range segs {
		for _, redir := range seg.redirects {
			if !redir.isOutput || redir.target == "" {
				continue
			}
			for _, cand := range expandCrossTokenCandidates(redir.target, redir.hasUnquotedBrace) {
				target := strings.ToLower(strings.TrimSpace(cand))
				if target == "" || isHarmlessSink(target) {
					continue
				}
				if !isOutsideWorkspacePath(target) {
					continue
				}
				if len(roots) > 0 && isWithinAnyWorkspaceRoot(cand, roots) {
					continue
				}
				return true
			}
		}
	}
	return false
}

func isHarmlessSink(target string) bool {
	switch target {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "nul", "$null":
		return true
	}
	return strings.HasPrefix(target, "/dev/fd/")
}

// isOutsideWorkspacePath reports whether a (lowercased) path token is absolute,
// home-relative, or a Windows drive/UNC path.
func isOutsideWorkspacePath(p string) bool {
	if p == "" {
		return false
	}
	switch p[0] {
	case '/', '~', '\\':
		return true
	case '$':
		return strings.HasPrefix(p, "$home") || strings.HasPrefix(p, "${home}")
	}
	return len(p) >= 3 && p[0] >= 'a' && p[0] <= 'z' && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// sensitiveSystemPrefixes are absolute path roots whose mutation affects the
// machine rather than the workspace (checked against lowercased paths).
var sensitiveSystemPrefixes = []string{
	"/etc", "/usr", "/bin", "/sbin", "/lib", "/var", "/boot", "/dev", "/opt", "/sys", "/proc",
	"/system", "/library", "/applications", "/private", "/root", "c:\\windows", "c:/windows", "c:\\program files", "c:/program files",
}

// isSensitiveMutationTarget reports whether a path argument to rm/mv/cp/tee/chmod
// points at the filesystem root, the user's home directory, or a system directory.
func isSensitiveMutationTarget(p string) bool {
	p = strings.Trim(p, `"'`)
	if p == "" || strings.HasPrefix(p, "-") {
		return false
	}
	if p == "/" || p == "/*" || p == ".." || strings.HasPrefix(p, "../") {
		return true
	}
	if p[0] == '~' || strings.HasPrefix(p, "$home") || strings.HasPrefix(p, "${home}") {
		return true
	}
	for _, pre := range sensitiveSystemPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") || strings.HasPrefix(p, pre+`\`) {
			return true
		}
	}
	return false
}

// gitSubcommand skips git global options (-C dir, -c k=v, --git-dir=...,
// --no-pager, etc.) and returns the subcommand with its arguments.
func gitSubcommand(args []string) (string, []string) {
	j := 0
	for j < len(args) && strings.HasPrefix(args[j], "-") {
		fl := strings.ToLower(args[j])
		if fl == "-c" || fl == "--git-dir" || fl == "--work-tree" || fl == "--namespace" || fl == "--config-env" {
			j++
		}
		j++
	}
	if j >= len(args) {
		return "", nil
	}
	return args[j], args[j+1:]
}

// gitReadOnlySubcommand skips safe read-only git global flags (--no-pager, -P,
// -C <dir>, --literal-pathspecs, --no-optional-locks) and returns the subcommand.
// Flags that can inject arbitrary hooks/pagers/diff drivers (such as -c key=val)
// return safeGlobal=false so they stay at least RiskMedium.
func gitReadOnlySubcommand(args []string) (sub string, rest []string, safeGlobal bool) {
	j := 0
	for j < len(args) && strings.HasPrefix(args[j], "-") {
		f := args[j]
		switch {
		case f == "--version":
			return f, args[j+1:], true
		case f == "-C":
			j += 2
		case strings.HasPrefix(f, "-C") && len(f) > 2:
			j++
		case f == "--no-pager", f == "-P", f == "--paginate", f == "-p",
			f == "--literal-pathspecs", f == "--no-optional-locks", f == "--no-replace-objects":
			j++
		default:
			// Reject -c key=val, --git-dir, --work-tree, --exec-path, etc. from RiskLow.
			return "", nil, false
		}
	}
	if j >= len(args) {
		return "", nil, false
	}
	return args[j], args[j+1:], true
}

// git restore -S unstages, while -s selects a source. Only exempt simple
// unstaging: Git also accepts abbreviated options such as --work.
func gitRestoreOnlyUnstages(args []string) bool {
	staged := false
	for _, arg := range args {
		switch arg {
		case "--":
			return staged
		case "--staged":
			staged = true
		case "--quiet":
		default:
			if !strings.HasPrefix(arg, "-") {
				continue
			}
			// Short flags may be bundled (-Sq or -qS). Any other flag,
			// including -s and -W, makes this more than simple unstaging.
			if strings.Trim(arg[1:], "Sq") != "" {
				return false
			}
			staged = staged || strings.Contains(arg, "S")
		}
	}
	return staged
}

// Without "--", checkout can still replace paths from the index or a
// tree-ish. A single name can be either a branch or an existing file.
func gitCheckoutMayDiscard(args []string, cwd string) bool {
	var target string
	branchOnly := false
	for i, arg := range args {
		switch arg {
		case "--":
			return i+1 < len(args)
		case "-b", "--orphan", "--detach", "-d", "--track", "-t":
			branchOnly = true
		case "-q", "--quiet", "--no-guess", "--guess":
		case "-":
			// Previous branch.
		default:
			if strings.HasPrefix(arg, "-") {
				// Includes --force, --pathspec-from-file and bundled flags.
				return true
			}
			if target != "" && !branchOnly {
				return true
			}
			target = arg
		}
	}
	if branchOnly || target == "" {
		return false
	}
	// Missing files can still be tracked. Only skip review for a verified
	// local branch, and never treat shell expansions as literal ref names.
	if cwd == "" || strings.ContainsAny(target, "*?[:$`{}~") {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := git.Run(ctx, cwd, "show-ref", "--verify", "--quiet", "refs/heads/"+target)
	return err != nil
}
