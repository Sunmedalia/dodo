package terminal

import (
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

func matchAgentProcess(p ProcessInfo) (agentSpec, bool) {
	args := unwrapEnv(p.Args)
	execBase := normalizeCommandBase(p.ExecPath)
	if len(args) == 0 {
		return matchAgentToken(execBase)
	}

	cmd0 := normalizeCommandBase(args[0])
	if spec, ok := matchAgentToken(cmd0); ok {
		return spec, true
	}
	if spec, ok := matchAgentToken(execBase); ok {
		return spec, true
	}
	// Check full argv[0] path (e.g. /opt/homebrew/lib/node_modules/@anthropic-ai/claude-code/cli.js).
	if spec, ok := matchAgentPath(args[0]); ok {
		return spec, true
	}
	if spec, ok := matchAgentPath(p.ExecPath); ok {
		return spec, true
	}

	// Only inspect arguments when launched through a known runtime or package runner.
	return matchWrappedAgent(cmd0, execBase, args[1:])
}

func unwrapEnv(args []string) []string {
	for len(args) > 0 && normalizeCommandBase(args[0]) == "env" {
		i := 1
		for i < len(args) {
			arg := args[i]
			if arg == "--" {
				i++
				break
			}
			if strings.HasPrefix(arg, "-") {
				// Skip -u VAR / -C DIR style arguments that take a value.
				if arg == "-u" || arg == "-C" || arg == "-S" {
					i += 2
					continue
				}
				i++
				continue
			}
			if strings.Contains(arg, "=") {
				i++
				continue
			}
			break
		}
		if i >= len(args) {
			return nil
		}
		args = args[i:]
	}
	return args
}

func matchWrappedAgent(cmd0, execBase string, rest []string) (agentSpec, bool) {
	wrapper := cmd0
	if !isRuntimeWrapper(wrapper) {
		wrapper = execBase
	}
	if !isRuntimeWrapper(wrapper) {
		return agentSpec{}, false
	}

	switch {
	case isShellName(wrapper):
		// Only inspect `sh -c "<cmd> ..."` first command token or script path.
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "-c" && i+1 < len(rest) {
				fields := strings.Fields(rest[i+1])
				if len(fields) > 0 {
					if spec, ok := matchAgentToken(normalizeCommandBase(fields[0])); ok {
						return spec, true
					}
					if spec, ok := matchAgentPath(fields[0]); ok {
						return spec, true
					}
				}
				return agentSpec{}, false
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if spec, ok := matchAgentPath(arg); ok {
				return spec, true
			}
			return agentSpec{}, false
		}
		return agentSpec{}, false

	case isPythonName(wrapper):
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "-c" {
				return agentSpec{}, false
			}
			if arg == "-m" && i+1 < len(rest) {
				mod := strings.ToLower(strings.TrimSpace(rest[i+1]))
				mod = strings.Split(mod, ".")[0]
				return matchAgentToken(mod)
			}
			if strings.HasPrefix(arg, "-") {
				if arg == "-W" || arg == "-X" {
					i++
				}
				continue
			}
			return matchAgentPath(arg)
		}
		return agentSpec{}, false

	case wrapper == "node" || wrapper == "nodejs" || wrapper == "bun" || wrapper == "deno" || wrapper == "ruby" || wrapper == "perl":
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "-e" || arg == "--eval" || arg == "-p" || arg == "--print" {
				return agentSpec{}, false
			}
			if arg == "run" && (wrapper == "bun" || wrapper == "deno") {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				if arg == "-r" || arg == "--require" || arg == "--import" || arg == "--loader" {
					i++
				}
				continue
			}
			return matchAgentPath(arg)
		}
		return agentSpec{}, false

	case wrapper == "npx" || wrapper == "pnpx" || wrapper == "bunx" || wrapper == "uvx" || wrapper == "pipx":
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "run" && wrapper == "pipx" {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				if arg == "-p" || arg == "--package" || arg == "--from" {
					i++
				}
				continue
			}
			return matchAgentPackageOrToken(arg)
		}
		return agentSpec{}, false

	case wrapper == "uv":
		// Handle `uv run <agent>` or `uv tool run <agent>`.
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "run" || arg == "tool" {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				if arg == "--from" || arg == "--with" || arg == "-p" || arg == "--python" {
					i++
				}
				continue
			}
			return matchAgentPackageOrToken(arg)
		}
		return agentSpec{}, false

	case wrapper == "npm" || wrapper == "pnpm" || wrapper == "yarn":
		for i := 0; i < len(rest); i++ {
			arg := rest[i]
			if arg == "exec" || arg == "dlx" || arg == "run" || arg == "--" {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			return matchAgentPackageOrToken(arg)
		}
		return agentSpec{}, false
	}
	return agentSpec{}, false
}

func matchAgentPackageOrToken(raw string) (agentSpec, bool) {
	cleaned := stripVersionSuffix(strings.ToLower(strings.TrimSpace(raw)))
	if spec, ok := matchAgentToken(cleaned); ok {
		return spec, true
	}
	for _, spec := range knownAgents {
		for _, pkg := range spec.packages {
			if cleaned == pkg || strings.HasSuffix(cleaned, "/"+pkg) {
				return spec, true
			}
		}
	}
	return matchAgentPath(raw)
}

func stripVersionSuffix(pkg string) string {
	// Strip npm version specifiers like `@anthropic-ai/claude-code@latest` or `codex@0.1.0`.
	if strings.HasPrefix(pkg, "@") {
		if slash := strings.IndexByte(pkg, '/'); slash >= 0 {
			if at := strings.IndexByte(pkg[slash+1:], '@'); at >= 0 {
				return pkg[:slash+1+at]
			}
		}
		return pkg
	}
	if at := strings.IndexByte(pkg, '@'); at >= 0 {
		return pkg[:at]
	}
	return pkg
}

func matchAgentPath(raw string) (agentSpec, bool) {
	if raw == "" {
		return agentSpec{}, false
	}
	slashed := strings.ToLower(filepath.ToSlash(raw))
	for _, spec := range knownAgents {
		for _, pkg := range spec.packages {
			if slashed == pkg || strings.Contains(slashed, "/"+pkg+"/") || strings.HasSuffix(slashed, "/"+pkg) {
				return spec, true
			}
		}
	}
	base := strings.ToLower(filepath.Base(raw))
	base = strings.TrimSuffix(base, filepath.Ext(base))
	return matchAgentToken(base)
}

// WindowsAgentExecutable recognizes only explicit agent executable names.
// Wrappers can launch a different child and cannot be bound to the job leader.
func WindowsAgentExecutable(path string) (id, name string) {
	base := strings.ToLower(filepath.Base(path))
	if !strings.HasSuffix(base, ".exe") {
		return "", ""
	}
	spec, ok := matchAgentToken(strings.TrimSuffix(base, ".exe"))
	if !ok {
		return "", ""
	}
	return spec.id, spec.name
}

func matchAgentToken(token string) (agentSpec, bool) {
	if token == "" {
		return agentSpec{}, false
	}
	for _, spec := range knownAgents {
		for _, t := range spec.tokens {
			if token == t {
				return spec, true
			}
		}
	}
	return agentSpec{}, false
}

func matchAgentTitle(title string) (agentSpec, bool) {
	lower := strings.ToLower(strings.TrimSpace(title))
	// Pi can include a provider or session name after its CLI title.
	prefix, _, _ := strings.Cut(lower, " - ")
	if prefix == "π" || prefix == "pi" || prefix == "pi agent" {
		return matchAgentToken("pi")
	}
	for _, spec := range knownAgents {
		for _, phrase := range spec.titles {
			if containsWordPhrase(lower, phrase) {
				return spec, true
			}
		}
	}
	return agentSpec{}, false
}

func containsWordPhrase(haystack, phrase string) bool {
	if phrase == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(haystack[start:], phrase)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(phrase)
		leftOK := pos == 0 || !isWordRune(lastRune(haystack[:pos]))
		rightOK := end == len(haystack) || !isWordRune(firstRune(haystack[end:]))
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

func normalizeCommandBase(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	base := filepath.Base(raw)
	base = strings.TrimLeft(base, "-")
	return strings.ToLower(base)
}

func isShellName(name string) bool {
	switch name {
	case "sh", "bash", "zsh", "fish", "dash", "ksh", "tcsh", "csh", "ash", "nu", "elvish":
		return true
	}
	return false
}

func isPythonName(name string) bool {
	if name == "python" || name == "python3" || name == "pypy3" {
		return true
	}
	return strings.HasPrefix(name, "python3.") || strings.HasPrefix(name, "python2.")
}

func isRuntimeWrapper(name string) bool {
	if isShellName(name) || isPythonName(name) {
		return true
	}
	switch name {
	case "node", "nodejs", "bun", "deno", "npx", "pnpx", "bunx", "npm", "pnpm", "yarn", "uv", "uvx", "pipx", "ruby", "perl":
		return true
	}
	return false
}
