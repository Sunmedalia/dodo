package textutil

import "strings"

// ParseShellArgs splits raw shell-style text into tokens, honoring single quotes,
// double quotes, and backslash escapes outside single quotes.
func ParseShellArgs(raw string) []string {
	var out []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			inToken = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '"', '\'':
			quote = r
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if escaped {
		cur.WriteRune('\\')
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out
}

// SplitShellCommand splits a command line into executable path/name and args.
func SplitShellCommand(raw string) (string, []string) {
	parts := ParseShellArgs(raw)
	if len(parts) == 0 {
		return "", nil
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return parts[0], parts[1:]
}

// FormatShellCommand joins cmd and args into an unambiguous editable shell string.
func FormatShellCommand(cmd string, args []string) string {
	quoteArg := func(s string) string {
		if s != "" && !strings.ContainsAny(s, " \t\n\r\"'\\") {
			return s
		}
		var b strings.Builder
		b.WriteByte('"')
		for _, r := range s {
			if r == '"' || r == '\\' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
		return b.String()
	}
	var out []string
	if strings.TrimSpace(cmd) != "" {
		out = append(out, quoteArg(strings.TrimSpace(cmd)))
	}
	for _, a := range args {
		out = append(out, quoteArg(a))
	}
	return strings.Join(out, " ")
}
