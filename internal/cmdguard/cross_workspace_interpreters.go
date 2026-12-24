package cmdguard

import (
	"fmt"
	"strings"
)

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
	if canonBin == "pwsh" {
		for i, a := range args {
			low := strings.ToLower(a.text)
			if low == "--" {
				break
			}
			if (strings.HasPrefix(low, "-") && !strings.HasPrefix(low, "--")) || strings.HasPrefix(low, "/") {
				flag := low[1:]
				if flag != "" && (strings.HasPrefix("command", flag) || strings.HasPrefix("commandwithargs", flag) || flag == "cwa") {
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
	}
	if binLower == "cmd" || binLower == "cmd.exe" {
		for i, a := range args {
			low := strings.ToLower(a.text)
			if low == "/c" || low == "/k" || low == "/r" {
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

func inspectInlineInterpreterArgs(args []shellToken, currentDir string, roots []string, collect *[]string) (bool, string) {
	for _, a := range args {
		text := a.text
		lower := strings.ToLower(text)
		// Dynamic home/chdir helpers in Python/Node/Ruby/Perl/etc.
		if collect == nil {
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
		}
		// Scan quoted substrings and whitespace-separated fragments for external paths.
		for _, q := range quotedStrings(text) {
			if ok, reason, extPath := checkCrossWorkspaceToken(q, false, currentDir, roots, false, false); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("%s (%s)", reason, q)
				}
			}
		}
		for _, field := range strings.FieldsFunc(text, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == ';' || r == ',' || r == '(' || r == ')' || r == '\'' || r == '"'
		}) {
			if ok, reason, extPath := checkCrossWorkspaceToken(field, false, currentDir, roots, false, false); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("%s (%s)", reason, field)
				}
			}
		}
	}
	return false, ""
}

func nonPathPatternArgIndices(bin string, args []shellToken, hasXargs bool) map[int]bool {
	skip := map[int]bool{}
	switch bin {
	case "tr":
		// tr operates strictly on stdin/stdout; all positional args are character sets.
		for i := range args {
			skip[i] = true
		}
		return skip
	case "echo", "printf":
		// echo/printf print literal text and do not read/write file arguments;
		// keep checking when piped to xargs (e.g. `echo /etc/passwd | xargs cat`).
		if !hasXargs {
			for i := range args {
				skip[i] = true
			}
			return skip
		}
	case "cut", "paste":
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				break
			}
			if (t == "-d" || t == "--delimiter" || t == "--delimiters") && i+1 < len(args) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-d") && len(t) > 2 || strings.HasPrefix(t, "--delimiter=") || strings.HasPrefix(t, "--delimiters=") {
				skip[i] = true
			}
		}
	case "sort", "join":
		for i := 0; i < len(args); i++ {
			t := args[i].text
			if t == "--" {
				break
			}
			if (t == "-t" || t == "--field-separator") && i+1 < len(args) {
				skip[i+1] = true
				i++
				continue
			}
			if strings.HasPrefix(t, "-t") && len(t) > 2 || strings.HasPrefix(t, "--field-separator=") {
				skip[i] = true
			}
		}
	case "go":
		if len(args) > 0 && args[0].text == "test" {
			for i := 1; i < len(args); i++ {
				t := args[i].text
				if t == "--" {
					break
				}
				switch t {
				case "-run", "-bench", "-skip", "-fuzz", "--run", "--bench", "--skip", "--fuzz":
					if i+1 < len(args) {
						skip[i+1] = true
						i++
					}
				default:
					for _, pre := range []string{"-run=", "-bench=", "-skip=", "-fuzz=", "--run=", "--bench=", "--skip=", "--fuzz="} {
						if strings.HasPrefix(t, pre) {
							skip[i] = true
							break
						}
					}
				}
			}
		}
	case "gh":
		if len(args) > 0 && args[0].text == "api" {
			// Skip the REST/GraphQL endpoint positional argument (e.g. `/repos/o/r`)
			// while still inspecting file flags like `--input /etc/passwd` or `-F x=@/etc/passwd`.
			for i := 1; i < len(args); i++ {
				t := args[i].text
				if t == "--" {
					if i+1 < len(args) {
						skip[i+1] = true
					}
					break
				}
				if strings.HasPrefix(t, "-") {
					switch t {
					case "-X", "--method", "-H", "--header", "-q", "--jq", "-t", "--template", "-f", "--raw-field", "-F", "--field", "--input", "--hostname", "--cache", "-p", "--preview":
						i++ // skip flag value when searching for the endpoint positional
					}
					continue
				}
				skip[i] = true
				break
			}
		}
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
			if strings.HasPrefix(t, "-F") && len(t) > 2 {
				skip[i] = true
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

// inspectSedAwkFileIO inspects sed r/w/R/W/s///w targets and awk < / > file
// redirections inside skipped script arguments so file reads/writes outside
// the workspace cannot bypass cross-workspace detection.
func inspectSedAwkFileIO(bin, script, currentDir string, roots []string, collect *[]string) (bool, string) {
	switch bin {
	case "sed", "gsed":
		for _, target := range extractSedFileIOTargets(script) {
			if ok, reason, extPath := checkCrossWorkspaceToken(target, false, currentDir, roots, false, true); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("sed file I/O outside workspace (%s): %s", reason, target)
				}
			}
		}
	case "awk", "gawk", "mawk", "nawk":
		for _, target := range extractAwkFileIOTargets(script) {
			if ok, reason, extPath := checkCrossWorkspaceToken(target, false, currentDir, roots, false, true); ok {
				if collect != nil && extPath != "" {
					*collect = append(*collect, extPath)
				} else if collect == nil {
					return true, fmt.Sprintf("awk file I/O outside workspace (%s): %s", reason, target)
				}
			}
		}
	}
	return false, ""
}

func extractSedFileIOTargets(script string) []string {
	var out []string
	for _, stmt := range strings.FieldsFunc(script, func(r rune) bool { return r == ';' || r == '\n' }) {
		s := strings.TrimSpace(stripSedAddress(strings.TrimSpace(stmt)))
		if s == "" {
			continue
		}
		// r/R/w/W <file>
		if (s[0] == 'r' || s[0] == 'R' || s[0] == 'w' || s[0] == 'W') && len(s) > 1 && (s[1] == ' ' || s[1] == '\t') {
			if target := strings.TrimSpace(s[2:]); target != "" {
				out = append(out, target)
			}
			continue
		}
		// s/pat/rep/flags with w <file>
		if flags, ok := sedSubstituteFlags(s); ok {
			for idx := 0; idx < len(flags); idx++ {
				if flags[idx] == 'w' {
					if target := strings.TrimSpace(flags[idx+1:]); target != "" {
						out = append(out, target)
					}
					break
				}
			}
		}
	}
	return out
}

func extractAwkFileIOTargets(script string) []string {
	var out []string
	n := len(script)
	for i := 0; i < n; i++ {
		if script[i] != '<' && script[i] != '>' {
			continue
		}
		j := i + 1
		if j < n && script[j] == '>' {
			j++
		}
		for j < n && (script[j] == ' ' || script[j] == '\t') {
			j++
		}
		if j < n && script[j] == '"' {
			start := j + 1
			k := start
			for k < n && script[k] != '"' {
				if script[k] == '\\' && k+1 < n {
					k += 2
					continue
				}
				k++
			}
			if k < n && k > start {
				out = append(out, script[start:k])
				i = k
			}
		}
	}
	return out
}
