package cmdguard

import "strings"

type shellToken struct {
	text             string
	singleQuoted     bool
	quoted           bool
	startsQuoted     bool
	hasUnquotedBrace bool
}

type shellRedirect struct {
	target           string
	singleQuoted     bool
	startsQuoted     bool
	hasUnquotedBrace bool
	isOutput         bool
}

type shellSegment struct {
	tokens           []shellToken
	redirects        []shellRedirect
	resetCWD         bool // true when segment follows a pipeline boundary (subshell)
	afterPipe        bool // true when segment immediately follows a single '|'
	hasInputRedirect bool // true when segment uses '<', '<<', '<<<', '<<-', or '<&'
	parenOpen        bool // true when a subshell '(' opened immediately before this segment
	parenClose       bool // true when a subshell ')' closed immediately before this segment
}

func tokenizeShellSegments(s string) []shellSegment {
	var segments []shellSegment
	var cur shellSegment
	flushSeg := func(nextReset, nextAfterPipe, nextParenOpen, nextParenClose bool) {
		if len(cur.tokens) > 0 || len(cur.redirects) > 0 || cur.parenOpen || cur.parenClose || cur.hasInputRedirect {
			segments = append(segments, cur)
		}
		cur = shellSegment{
			resetCWD:   nextReset,
			afterPipe:  nextAfterPipe,
			parenOpen:  nextParenOpen,
			parenClose: nextParenClose,
		}
	}

	n := len(s)
	i := 0
	expectRedirectTarget := false
	expectRedirectOutput := false
	skipHeredocDelim := false

	readWord := func() (shellToken, bool) {
		var b strings.Builder
		hasContent := false
		sawSingle := false
		sawNonSingle := false
		quoted := false
		startsQuoted := false
		hasUnquotedBrace := false
		for i < n {
			c := s[i]
			if c == ' ' || c == '\t' || c == '\n' || c == ';' || c == '|' || c == '&' || c == '<' || c == '>' || c == '(' || c == ')' {
				break
			}
			if !hasContent && (c == '\'' || c == '"') {
				startsQuoted = true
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
					if s[i] == '\\' && i+1 < n && (s[i+1] == '"' || s[i+1] == '$' || s[i+1] == '`') {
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
				next := s[i+1]
				// Only unescape POSIX shell metacharacters, quotes, and whitespace;
				// preserve backslashes in Windows drive, UNC, and relative paths
				// (e.g. C:\Users\..., \\server\share, ..\other).
				if next == ' ' || next == '\t' || next == '"' || next == '\'' ||
					next == ';' || next == '&' || next == '|' || next == '<' || next == '>' ||
					next == '(' || next == ')' || next == '$' || next == '`' || next == '#' ||
					next == '!' || next == '*' || next == '?' || next == '{' || next == '}' {
					sawNonSingle = true
					i++
					b.WriteByte(next)
					i++
					continue
				}
			}
			if c == '{' {
				hasUnquotedBrace = true
			}
			sawNonSingle = true
			b.WriteByte(c)
			i++
		}
		return shellToken{
			text:             b.String(),
			singleQuoted:     sawSingle && !sawNonSingle,
			quoted:           quoted,
			startsQuoted:     startsQuoted,
			hasUnquotedBrace: hasUnquotedBrace,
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
		if c == '(' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			flushSeg(false, false, true, false)
			i++
			continue
		}
		if c == ')' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			flushSeg(false, false, false, true)
			i++
			continue
		}
		if c == '\n' || c == ';' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			flushSeg(false, false, false, false)
			i++
			continue
		}
		if c == '|' {
			expectRedirectTarget = false
			skipHeredocDelim = false
			if i+1 < n && s[i+1] == '|' {
				flushSeg(false, false, false, false)
				i += 2
			} else {
				flushSeg(true, true, false, false)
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
				expectRedirectOutput = true
				continue
			}
			expectRedirectTarget = false
			skipHeredocDelim = false
			if i+1 < n && s[i+1] == '&' {
				flushSeg(false, false, false, false)
				i += 2
			} else {
				flushSeg(true, false, false, false)
				i++
			}
			continue
		}
		// Numeric fd prefix before redirection (e.g. 2>, 1>>, 2>&1).
		if c >= '0' && c <= '9' && i+1 < n && (s[i+1] == '>' || s[i+1] == '<') {
			// Only if preceded by whitespace or segment start.
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == ';' || s[i-1] == '\n' || s[i-1] == '|' || s[i-1] == '&' || s[i-1] == '(' || s[i-1] == ')' {
				i++
				c = s[i]
			}
		}
		if c == '>' || c == '<' {
			isOut := c == '>'
			if c == '<' {
				cur.hasInputRedirect = true
			}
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
					cur.redirects = append(cur.redirects, shellRedirect{
						target:           tok.text,
						singleQuoted:     tok.singleQuoted,
						startsQuoted:     tok.startsQuoted,
						hasUnquotedBrace: tok.hasUnquotedBrace,
						isOutput:         isOut,
					})
				}
				continue
			}
			i++
			if i < n && (s[i] == '>' || s[i] == '|' || (c == '<' && s[i] == '>')) {
				if c == '<' && s[i] == '>' {
					isOut = true
				}
				i++
			}
			expectRedirectTarget = true
			expectRedirectOutput = isOut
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
			cur.redirects = append(cur.redirects, shellRedirect{
				target:           tok.text,
				singleQuoted:     tok.singleQuoted,
				startsQuoted:     tok.startsQuoted,
				hasUnquotedBrace: tok.hasUnquotedBrace,
				isOutput:         expectRedirectOutput,
			})
			continue
		}
		cur.tokens = append(cur.tokens, tok)
	}
	flushSeg(false, false, false, false)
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

// collectParsedSegments returns quote-aware shell segments for collapsed plus
// any command/process substitutions ($(...), `...`, <(...), >(...)) nested
// outside single quotes.
func collectParsedSegments(collapsed string) []shellSegment {
	return collectParsedSegmentsDepth(collapsed, 0)
}

func collectParsedSegmentsDepth(s string, depth int) []shellSegment {
	if depth > maxCrossWorkspaceDepth {
		return nil
	}
	out := tokenizeShellSegments(s)
	for _, sub := range extractShellSubstitutions(s) {
		out = append(out, collectParsedSegmentsDepth(sub, depth+1)...)
	}
	return out
}

// blankAllQuoted blanks characters inside '...' and "..." spans so raw syntax
// markers (such as fork bomb `:(){`) do not match inside quoted literals.
func blankAllQuoted(s string) string {
	b := []byte(s)
	inSingle := false
	inDouble := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == '\\' && !inSingle && i+1 < len(b) {
			if inDouble {
				b[i] = ' '
				b[i+1] = ' '
			}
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
		if inSingle || inDouble {
			b[i] = ' '
		}
	}
	return string(b)
}

// segmentCommandTokens extracts the effective program name and arguments from a
// tokenized shell segment, skipping leading VAR=value assignments and
// transparent wrappers (env, command, nohup, time, nice, exec, xargs, stdbuf,
// timeout, etc.). When unwrapPrivilege is true, sudo/doas are also unwrapped.
func segmentCommandTokens(tokens []shellToken, unwrapPrivilege bool) (string, shellToken, []string, []shellToken) {
	i := 0
	for i < len(tokens) {
		f := tokens[i].text
		if !tokens[i].startsQuoted && isShellEnvAssign(f) {
			i++
			continue
		}
		wbin := normalizeRiskBinName(f)
		isWrapper := isTransparentWrapper(wbin) || wbin == "xargs" || (unwrapPrivilege && (wbin == "sudo" || wbin == "doas"))
		if !isWrapper {
			args := make([]string, len(tokens)-(i+1))
			for k, t := range tokens[i+1:] {
				args[k] = t.text
			}
			return wbin, tokens[i], args, tokens[i+1:]
		}
		i++
		for i < len(tokens) {
			tok := tokens[i].text
			if tok == "--" {
				i++
				break
			}
			if (wbin == "env" || wbin == "sudo") && !tokens[i].startsQuoted && isShellEnvAssign(tok) {
				i++
				continue
			}
			if strings.HasPrefix(tok, "-") {
				i++
				if wrapperFlagTakesValue(wbin, tok) || (wbin == "sudo" && (tok == "-u" || tok == "-g" || tok == "-p" || tok == "-c")) ||
					(wbin == "xargs" && (tok == "-n" || tok == "-p" || tok == "-i" || tok == "-l" || tok == "-d")) {
					if i < len(tokens) {
						i++
					}
				}
				continue
			}
			if (wbin == "timeout" && isDurationLike(tok)) ||
				((wbin == "nice" || wbin == "timeout") && tok != "" && tok[0] >= '0' && tok[0] <= '9') {
				i++
				continue
			}
			break
		}
	}
	return "", shellToken{}, nil, nil
}

func positionalArgs(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

// positionalArgsSkipping is positionalArgs that also drops the value following
// any flag in valueFlags (e.g. `kubectl -n prod delete` -> [delete]).
func positionalArgsSkipping(args []string, valueFlags ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			for _, vf := range valueFlags {
				if a == vf {
					i++
					break
				}
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

var clusterCLIValueFlags = []string{
	"-n", "--namespace", "--context", "--kubeconfig", "--cluster", "--user", "-s", "--server",
	"--token", "--as", "--as-group", "--request-timeout", "--kube-context", "--kube-apiserver", "--kube-token",
}

func hasAnyArg(args []string, wanted ...string) bool {
	for _, a := range args {
		for _, w := range wanted {
			if a == w || strings.HasPrefix(a, w+"=") {
				return true
			}
		}
	}
	return false
}

func firstPositional(args []string) string {
	if p := positionalArgs(args); len(p) > 0 {
		return p[0]
	}
	return ""
}

func hasShortOrLongFlag(args []string, short byte, longFlags ...string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		for _, lf := range longFlags {
			if a == lf || strings.HasPrefix(a, lf+"=") {
				return true
			}
		}
		if len(a) >= 2 && a[0] == '-' && a[1] != '-' && strings.IndexByte(a[1:], short) >= 0 {
			return true
		}
	}
	return false
}

// collapseShellWhitespace normalizes a lowercased command for pattern checks:
// runs of spaces/tabs collapse to one space so "rm  -rf" cannot dodge substring
// checks, but newlines are kept because the shell treats them as statement
// separators (splitShellSegments splits on them). Backslash-newline line
// continuations are joined first, exactly as the shell does.
func collapseShellWhitespace(lower string) string {
	lower = strings.ReplaceAll(lower, "\r\n", "\n")
	lower = strings.ReplaceAll(lower, "\r", "\n")
	// The shell deletes backslash-newline entirely, so "git pu\<nl>sh" is "git push".
	lower = strings.ReplaceAll(lower, "\\\n", "")
	var lines []string
	for _, line := range strings.Split(lower, "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			lines = append(lines, strings.Join(f, " "))
		}
	}
	return strings.Join(lines, "\n")
}
