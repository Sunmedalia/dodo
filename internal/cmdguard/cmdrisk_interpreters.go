package cmdguard

import (
	"regexp"
	"strings"
)

func opaqueCommandReason(collapsed string, includeInline bool) string {
	segs := collectParsedSegments(collapsed)
	return opaqueCommandReasonSegments(segs, segs, nil, includeInline)
}

// opaqueCommandReasonSegments flags shell syntax whose executed program cannot
// be determined statically: a command name taken from a variable or command
// substitution (`$CMD args`, `$(which x) ...`), inline interpreter code (when
// includeInline is true), awk/sed shell execution or external file I/O, and
// program text piped or redirected into a bare shell or interpreter.
func opaqueCommandReasonSegments(segs, origSegs []shellSegment, roots []string, includeInline bool) string {
	for idx, seg := range segs {
		bin, cmdTok, args, _ := segmentCommandTokens(seg.tokens, false)
		origArgs := args
		if idx < len(origSegs) {
			if _, _, oa, _ := segmentCommandTokens(origSegs[idx].tokens, false); len(oa) == len(args) {
				origArgs = oa
			}
		}
		if bin != "" && !cmdTok.singleQuoted && strings.HasPrefix(bin, "$") {
			return "command name from variable or substitution"
		}
		if includeInline {
			uBin, _, uArgs, _ := segmentCommandTokens(seg.tokens, true)
			if hasInlineProgram(uBin, uArgs) {
				return "inline interpreter code"
			}
		}
		if reason := awkSedExecReasonSegment(bin, args, origArgs, roots); reason != "" {
			return reason
		}
		if (seg.afterPipe || seg.hasInputRedirect) && isBareInterpreterTokens(seg.tokens) {
			if seg.afterPipe {
				return "program piped into interpreter"
			}
			return "program redirected into interpreter"
		}
	}
	return ""
}

// hasInlineProgram reports whether an interpreter is given its program text on
// the command line (`python3 -c`, `node -e/-p`, `perl -pe`, `ruby -e`, `php -r`,
// `deno eval`, `pwsh -command`, `cmd /c`, ...). That code can do anything the
// interpreter can, and the classifier cannot verify it, so it needs approval.
// Only options before the first positional argument are considered: anything
// after a script path belongs to the script.
func hasInlineProgram(bin string, args []string) bool {
	bin = canonicalInterpreter(bin)
	// Environment/package runners (`uv run python -c`, `npx node -e`,
	// `conda run -n x python -c`) forward to the interpreter named after them.
	if inlineRunners[bin] {
		for i, a := range args {
			if b := canonicalInterpreter(normalizeRiskBinName(a)); b != bin && inlineInterpreters[b] {
				return hasInlineProgram(b, args[i+1:])
			}
		}
		return false
	}
	if bin == "deno" && firstPositional(args) == "eval" {
		return true
	}
	if bin == "cmd" {
		return hasAnyArg(args, "/c", "/k", "/r")
	}
	if bin == "python" {
		return pythonHasInlineProgram(args)
	}
	if bin == "pwsh" {
		return pwshHasInlineProgram(args)
	}
	valueFlags := interpreterValueFlags[bin]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			return false // script path / stdin / end of options: the rest belongs to the program
		}
		long := strings.HasPrefix(a, "--")
		short := strings.TrimPrefix(a, "-")
		switch bin {
		case "node", "bun":
			// Also the attached form (`-e"code"`, `-pcode`).
			if (!long && (strings.HasPrefix(short, "e") || strings.HasPrefix(short, "p"))) ||
				strings.HasPrefix(a, "--eval") || strings.HasPrefix(a, "--print") {
				return true
			}
		case "perl", "ruby":
			// -e/-E (lowercased), possibly bundled: -e, -ne, -pe, -lane. Options
			// that take an attached value (-i.ext, -mmodule, -d:mod, -rlib) are skipped.
			if !long && short != "" && !strings.ContainsRune("imdrx", rune(short[0])) && strings.Contains(short, "e") {
				return true
			}
		case "php":
			// -r code, -B/-R/-E begin/per-line/end code (lowercased).
			// Attached code is accepted too (`-r'echo 1;'`).
			if !long && short != "" && strings.ContainsRune("rbe", rune(short[0])) {
				return true
			}
		case "lua", "osascript", "rscript", "julia", "tclsh", "elixir", "erl":
			if (!long && strings.HasPrefix(short, "e")) || strings.HasPrefix(a, "--eval") {
				return true
			}
		case "nu", "xonsh", "elvish":
			// Not POSIX shells: their -c text cannot be re-parsed with shell rules.
			if (!long && strings.HasPrefix(short, "c")) || a == "--commands" || a == "--command" {
				return true
			}
		case "tsx", "ts-node", "esno", "r", "racket", "scala", "kotlin", "kotlinc", "groovy", "clojure", "clj", "bb",
			"guile", "sbcl", "ghc", "runghc", "runhaskell", "swift", "crystal", "nim", "ocaml", "jshell":
			switch a {
			case "-p", "-c", "--eval", "-eval", "--exec", "-exec", "--expression", "--print", "-expr":
				return true
			}
			if !long && strings.HasPrefix(short, "e") { // -e and attached -e'code'
				return true
			}
		}
		// Skip the separate value of an option that takes one (`python -X dev -c`,
		// `node -r dotenv/config -e`, `pwsh -ExecutionPolicy Bypass -Command`).
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.Contains(a, "=") {
			for _, vf := range valueFlags {
				if a == vf {
					i++
					break
				}
			}
		}
	}
	return false
}

// interpreterValueFlags lists (lowercased) options whose value is a separate
// argument, per canonical interpreter, so the value is not mistaken for a script.
var interpreterValueFlags = map[string][]string{
	"node": {"-r", "--require", "--import", "--loader", "--experimental-loader", "-c", "--conditions", "--env-file", "--title", "--input-type"},
	"bun":  {"-r", "--preload", "--cwd", "--env-file", "--config", "-c"},
	"ruby": {"-i", "-c", "-r", "-x"},
	"perl": {"-i"},
	"php":  {"-c", "-d", "-z"},
	"lua":  {"-l"},
}

// versionedInterpreterRE matches interpreter executables with an optional
// version and build suffix: python3.13, python3.13t, pythonw, py, pypy3.10,
// ruby3.3, perl5.38, php8.3, lua5.4, luajit2.1, node22, bash5, pwsh-preview,
// python3.12-dbg, python3.11-intel64.
var versionedInterpreterRE = regexp.MustCompile(`^(python|pypy|py|ruby|perl|php|luajit|lua|nodejs|node|bun|deno|bash|zsh|ksh|mksh|dash|fish|tcsh|csh|sh|tclsh|julia|pwsh|powershell|osascript|rscript|elixir|erl)(w)?([0-9][0-9.]*[a-z]?)?(-(dbg|debug|preview|lts|intel64|arm64|x86_64|universal2))?$`)

// canonicalInterpreter maps an executable name to its interpreter family
// ("python", "node", "ruby", "perl", "php", "lua", "pwsh", "bash", ...).
// Unrecognised names are returned unchanged.
func canonicalInterpreter(bin string) string {
	if m := versionedInterpreterRE.FindStringSubmatch(bin); m != nil {
		switch fam := m[1]; fam {
		case "python", "pypy", "py":
			return "python"
		case "nodejs":
			return "node"
		case "luajit":
			return "lua"
		case "mksh":
			return "ksh"
		case "powershell":
			return "pwsh"
		default:
			return fam
		}
	}
	// Alternative implementations and shells around the same languages
	// (ipython, graalpython, micropython, jruby, truffleruby).
	switch {
	case strings.Contains(bin, "python") && !strings.HasSuffix(bin, "-config"):
		return "python"
	case strings.HasSuffix(bin, "ruby"):
		return "ruby"
	}
	return bin
}

// awkSedExecReasonSegment inspects ONLY a single awk or sed segment's own
// arguments (never outer pipeline stages) for shell command execution
// (system(), command pipes, GNU sed `e`/`s///e`) or outside-workspace file I/O.
func awkSedExecReasonSegment(bin string, args, origArgs []string, roots []string) string {
	switch bin {
	case "awk", "gawk", "mawk", "nawk", "busybox":
		checkArgs := args
		checkOrig := origArgs
		if bin == "busybox" {
			if firstPositional(args) != "awk" {
				return ""
			}
			for i, a := range args {
				if a == "awk" {
					checkArgs = args[i+1:]
					if i+1 <= len(origArgs) {
						checkOrig = origArgs[i+1:]
					}
					break
				}
			}
		}
		for i, a := range checkArgs {
			if awkSystemRE.MatchString(a) || strings.Contains(a, "|&") || awkPipeCmdRE.MatchString(a) {
				return "awk executes shell commands"
			}
			oa := a
			if i < len(checkOrig) {
				oa = checkOrig[i]
			}
			for _, target := range extractAwkFileIOTargets(oa) {
				t := strings.ToLower(strings.TrimSpace(target))
				if t != "" && isOutsideWorkspacePath(t) && !isHarmlessSink(t) && (len(roots) == 0 || !isWithinAnyWorkspaceRoot(target, roots)) {
					return "awk file I/O outside workspace"
				}
			}
		}
	case "sed", "gsed":
		for i, a := range args {
			for _, cmd := range strings.FieldsFunc(a, func(r rune) bool { return r == ';' || r == '\n' }) {
				if sedScriptExecutes(strings.TrimSpace(cmd)) {
					return "sed executes shell commands"
				}
			}
			oa := a
			if i < len(origArgs) {
				oa = origArgs[i]
			}
			for _, target := range extractSedFileIOTargets(oa) {
				t := strings.ToLower(strings.TrimSpace(target))
				if t != "" && isOutsideWorkspacePath(t) && !isHarmlessSink(t) && (len(roots) == 0 || !isWithinAnyWorkspaceRoot(target, roots)) {
					return "sed file I/O outside workspace"
				}
			}
		}
	}
	return ""
}

// sedSubstituteFlags returns the trailing flags of a sed `s<d>pat<d>rep<d>flags`
// expression, respecting backslash-escaped delimiters so `/` inside a `w /path`
// target is never mistaken for another delimiter.
func sedSubstituteFlags(script string) (string, bool) {
	if len(script) < 4 || script[0] != 's' {
		return "", false
	}
	delim := script[1]
	if delim == '\\' || delim == '\n' || delim == ' ' {
		return "", false
	}
	found := 0
	for i := 2; i < len(script); i++ {
		if script[i] == '\\' && i+1 < len(script) {
			i++
			continue
		}
		if script[i] == delim {
			found++
			if found == 2 {
				return script[i+1:], true
			}
		}
	}
	return "", false
}

// sedScriptExecutes detects the GNU sed `e` command and the `e` flag of `s`.
func sedScriptExecutes(script string) bool {
	if script == "" || strings.HasPrefix(script, "-") {
		return false
	}
	script = strings.TrimSpace(stripSedAddress(script))
	if script == "e" || strings.HasPrefix(script, "e ") {
		return true
	}
	flags, ok := sedSubstituteFlags(script)
	if !ok {
		return false
	}
	for _, r := range flags {
		switch {
		case r == 'e':
			return true
		case r == 'g' || r == 'p' || r == 'i' || r == 'm' || (r >= '0' && r <= '9'):
		default:
			return false // e.g. a `w file` flag; stop before reading the filename
		}
	}
	return false
}

// quotedStrings returns the contents of every '...' and "..." span in s.
func quotedStrings(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		q := s[i]
		if q != '\'' && q != '"' {
			continue
		}
		end := strings.IndexByte(s[i+1:], q)
		if end < 0 {
			break
		}
		out = append(out, s[i+1:i+1+end])
		i += end + 1
	}
	return out
}

// stripSedAddress removes a leading sed address (`12`, `$`, `1,5`, `/re/`,
// `\%re%`, `addr!`) so the command letter that follows can be inspected.
func stripSedAddress(script string) string {
	for i := 0; i < 2; i++ { // at most "addr1,addr2"
		switch {
		case script == "":
			return script
		case script[0] == '/':
			end := strings.IndexByte(script[1:], '/')
			if end < 0 {
				return script
			}
			script = script[end+2:]
		case script[0] == '\\' && len(script) > 2:
			end := strings.IndexByte(script[2:], script[1])
			if end < 0 {
				return script
			}
			script = script[end+3:]
		default:
			script = strings.TrimLeft(script, "0123456789$~+")
		}
		if !strings.HasPrefix(script, ",") {
			break
		}
		script = script[1:]
	}
	return strings.TrimLeft(script, "! ")
}

var inlineRunners = map[string]bool{
	"uv": true, "uvx": true, "poetry": true, "pipenv": true, "pdm": true, "rye": true, "hatch": true, "conda": true,
	"mamba": true, "micromamba": true, "pixi": true, "mise": true, "asdf": true, "npx": true, "bunx": true, "pnpx": true,
	"pnpm": true, "yarn": true, "npm": true, "dotenv": true, "direnv": true, "nix-shell": true,
}

var inlineInterpreters = map[string]bool{
	"nu": true, "xonsh": true, "elvish": true,
	"tsx": true, "ts-node": true, "esno": true, "r": true, "racket": true, "scala": true, "kotlin": true, "groovy": true,
	"clojure": true, "clj": true, "bb": true, "guile": true, "sbcl": true, "ghc": true, "runghc": true, "swift": true,
	"python": true, "node": true, "bun": true, "deno": true, "perl": true, "ruby": true, "php": true, "lua": true,
	"osascript": true, "rscript": true, "julia": true, "tclsh": true, "elixir": true, "erl": true, "pwsh": true, "cmd": true,
}

// pythonHasInlineProgram parses CPython's command line the way the interpreter
// does and reports whether program text is supplied with -c, including the
// bundled and attached forms (`-c code`, `-ccode`, `-c"code"`, `-Ic code`,
// `-bbc code`). Options that cannot be resolved with certainty count as inline
// code so they go to approval. Arguments are lowercased by the classifier, so
// -X (takes a value) and -x (flag) are indistinguishable and handled
// conservatively.
var pyLauncherSelectorRE = regexp.MustCompile(`^([0-9]+(\.[0-9]+)*t?(-(32|64|arm64))?|v:[a-z0-9./_-]+)$`)

func pythonHasInlineProgram(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-" || a == "--" || !strings.HasPrefix(a, "-"):
			return false // stdin, end of options, or a script path: the rest is program argv
		case strings.HasPrefix(a, "--"):
			switch {
			case a == "--check-hash-based-pycs":
				i++
			case strings.HasPrefix(a, "--check-hash-based-pycs="), a == "--version", strings.HasPrefix(a, "--help"):
			default:
				return true // unknown long option: cannot be sure how it is parsed
			}
			continue
		}
		bundle := a[1:]
		if pyLauncherSelectorRE.MatchString(bundle) {
			continue // Windows `py` launcher version selector: -3, -3.13, -3.13-64, -V:3.13
		}
	opts:
		for j := 0; j < len(bundle); j++ {
			switch ch := bundle[j]; {
			case ch == 'c':
				return true
			case ch == 'm':
				// Flag stdlib modules that execute arbitrary inline code strings
				// (`python3 -m timeit "import os; ..."`, `python3 -m code`, etc.).
				mod := bundle[j+1:]
				if mod == "" && i+1 < len(args) {
					mod = args[i+1]
				}
				switch strings.ToLower(strings.TrimSpace(mod)) {
				case "timeit", "code", "pdb", "idlelib":
					return true
				}
				return false // -m module: everything after belongs to the module
			case ch == 'w': // -W arg
				if j+1 == len(bundle) && i+1 < len(args) {
					i++
				}
				break opts
			case ch == 'x': // -X arg or the -x flag
				rest := bundle[j+1:]
				if rest != "" {
					if strings.ContainsRune(rest, 'c') {
						return true // could be "-x" followed by a bundled "-c"
					}
					break opts // attached -X value (-Xdev, -Xutf8)
				}
				if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i++ // separate -X value; if it was really -x this skips a script name, which is conservative
				}
				break opts
			case strings.IndexByte("bdehiopqrsuv?", ch) >= 0:
				// flags without a value (lowercased b/B d E h i/I O P q R s/S u v/V ?)
			default:
				return true // unknown option: require approval
			}
		}
	}
	return false
}
