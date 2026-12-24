package md

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v3"
)

// parseInlineMarkdownRuns parses inline Markdown syntax into composable styled
// runs, supporting code spans (1+ backticks), bold, italic, bold+italic,
// strikethrough, links, autolinks, images, and backslash escapes.
func (a *Renderer) ParseInlineRuns(line string, base tcell.Style) []StyledRun {
	if line == "" {
		return nil
	}
	if !strings.ContainsAny(line, "`*_~[!<\\") {
		return a.plainRuns(line, base)
	}

	var runs []StyledRun
	var plain strings.Builder
	flushPlain := func() {
		if plain.Len() > 0 {
			runs = append(runs, a.plainRuns(plain.String(), base)...)
			plain.Reset()
		}
	}

	n := len(line)
	for i := 0; i < n; {
		c := line[i]

		// Backslash escape for ASCII punctuation.
		if c == '\\' && i+1 < n && isEscapableMarkdownByte(line[i+1]) {
			plain.WriteByte(line[i+1])
			i += 2
			continue
		}

		// Inline code span: `...` or ``...``
		if c == '`' {
			ticks := 0
			for i+ticks < n && line[i+ticks] == '`' {
				ticks++
			}
			delim := line[i : i+ticks]
			if end := findClosingTicks(line, i+ticks, ticks); end >= 0 {
				content := line[i+ticks : end]
				if len(content) >= 2 && content[0] == ' ' && content[len(content)-1] == ' ' && strings.TrimSpace(content) != "" {
					content = content[1 : len(content)-1]
				}
				flushPlain()
				codeSt := a.styles.InlineCode
				if a.agentOutput && !a.basePalette.NoColor {
					codeSt = base.Foreground(a.basePalette.Accent).Bold(true).Italic(false)
				} else if base.HasBold() {
					codeSt = codeSt.Bold(true)
				}
				runs = append(runs, StyledRun{Text: content, Style: codeSt})
				i = end + len(delim)
				continue
			}
		}

		// Image: ![alt](url)
		if c == '!' && i+1 < n && line[i+1] == '[' {
			if alt, endIdx, ok := parseMarkdownLink(line, i+1); ok {
				flushPlain()
				lbl := "[img]"
				if strings.TrimSpace(alt) != "" {
					lbl = "[img: " + strings.TrimSpace(alt) + "]"
				}
				runs = append(runs, StyledRun{Text: lbl, Style: base.Foreground(a.palette.Muted).Italic(true)})
				i = endIdx
				continue
			}
		}

		// Link: [label](url)
		if c == '[' {
			if label, endIdx, ok := parseMarkdownLink(line, i); ok {
				flushPlain()
				linkSt := base.Foreground(a.palette.Info).Underline(true)
				runs = append(runs, a.ParseInlineRuns(label, linkSt)...)
				i = endIdx
				continue
			}
		}

		// Autolink: <https://...> or <http://...>
		if c == '<' && (strings.HasPrefix(line[i:], "<https://") || strings.HasPrefix(line[i:], "<http://")) {
			if closeIdx := strings.IndexByte(line[i+1:], '>'); closeIdx > 0 {
				url := line[i+1 : i+1+closeIdx]
				if !strings.ContainsAny(url, " \t\n") {
					flushPlain()
					linkSt := base.Foreground(a.palette.Info).Underline(true)
					runs = append(runs, StyledRun{Text: url, Style: linkSt})
					i += closeIdx + 2
					continue
				}
			}
		}

		// Strikethrough: ~~...~~
		if c == '~' && i+1 < n && line[i+1] == '~' {
			if end := findClosingMarker(line, i+2, "~~", false); end > i+2 {
				flushPlain()
				strikeSt := base.Foreground(a.palette.Muted).StrikeThrough(true)
				runs = append(runs, a.ParseInlineRuns(line[i+2:end], strikeSt)...)
				i = end + 2
				continue
			}
		}

		// Bold+Italic (*** / ___), Bold (** / __), Italic (* / _)
		if c == '*' || c == '_' {
			if c == '_' && i > 0 && isWordByteBefore(line, i) {
				plain.WriteByte(c)
				i++
				continue
			}
			// Try 3, 2, 1 delimiter lengths.
			matched := false
			for _, dLen := range []int{3, 2, 1} {
				if i+dLen > n {
					continue
				}
				allSame := true
				for k := 0; k < dLen; k++ {
					if line[i+k] != c {
						allSame = false
						break
					}
				}
				if !allSame {
					continue
				}
				// Ensure we don't partially consume a longer run of the same char.
				if i+dLen < n && line[i+dLen] == c {
					continue
				}
				delim := line[i : i+dLen]
				if end := findClosingMarker(line, i+dLen, delim, c == '_'); end > i+dLen {
					flushPlain()
					childSt := base
					switch dLen {
					case 3:
						childSt = childSt.Bold(true).Italic(true)
					case 2:
						childSt = childSt.Bold(true)
					case 1:
						childSt = childSt.Italic(true)
					}
					runs = append(runs, a.ParseInlineRuns(line[i+dLen:end], childSt)...)
					i = end + dLen
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}

		_, size := utf8.DecodeRuneInString(line[i:])
		if size <= 0 {
			size = 1
		}
		plain.WriteString(line[i : i+size])
		i += size
	}
	flushPlain()
	return mergeStyledRuns(runs)
}

func isEscapableMarkdownByte(b byte) bool {
	switch b {
	case '\\', '`', '*', '_', '{', '}', '[', ']', '(', ')', '#', '+', '-', '.', '!', '|', '~', '>':
		return true
	}
	return false
}

func isWordByteBefore(s string, idx int) bool {
	if idx <= 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:idx])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isWordByteAfter(s string, idx int) bool {
	if idx >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[idx:])
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func findClosingTicks(s string, start, ticks int) int {
	for i := start; i < len(s); {
		if s[i] == '`' {
			j := i
			for j < len(s) && s[j] == '`' {
				j++
			}
			if j-i == ticks {
				return i
			}
			i = j
			continue
		}
		i++
	}
	return -1
}

func findClosingMarker(s string, start int, marker string, wordBoundary bool) int {
	if start >= len(s) || s[start] == ' ' || s[start] == '\t' {
		return -1
	}
	mLen := len(marker)
	mChar := marker[0]
	for i := start; i+mLen <= len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if end := findClosingTicks(s, i+ticks, ticks); end >= 0 {
				i = end + ticks - 1
				continue
			}
		}
		if s[i:i+mLen] == marker {
			if i > start && (s[i-1] == ' ' || s[i-1] == '\t') {
				continue
			}
			// Do not match inside a longer run of the same marker char.
			if i+mLen < len(s) && s[i+mLen] == mChar {
				continue
			}
			if wordBoundary && isWordByteAfter(s, i+mLen) {
				continue
			}
			return i
		}
	}
	return -1
}

func parseMarkdownLink(s string, openBracket int) (label string, endIdx int, ok bool) {
	if openBracket >= len(s) || s[openBracket] != '[' {
		return "", 0, false
	}
	depth := 1
	closeBracket := -1
	for i := openBracket + 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if end := findClosingTicks(s, i+ticks, ticks); end >= 0 {
				i = end + ticks - 1
				continue
			}
		}
		if s[i] == '[' {
			depth++
		} else if s[i] == ']' {
			depth--
			if depth == 0 {
				closeBracket = i
				break
			}
		}
	}
	if closeBracket <= openBracket+1 || closeBracket+1 >= len(s) || s[closeBracket+1] != '(' {
		return "", 0, false
	}
	// Find matching ')' allowing balanced parentheses in URLs.
	pDepth := 1
	closeParen := -1
	for i := closeBracket + 2; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '(' {
			pDepth++
		} else if s[i] == ')' {
			pDepth--
			if pDepth == 0 {
				closeParen = i
				break
			}
		}
	}
	if closeParen <= closeBracket+2 {
		return "", 0, false
	}
	return s[openBracket+1 : closeBracket], closeParen + 1, true
}

// plainRuns highlights bare file paths in agent prose so they stand out like
// inline code spans. Other text keeps the base style.
func (a *Renderer) plainRuns(text string, base tcell.Style) []StyledRun {
	if !a.agentOutput || a.basePalette.NoColor {
		return []StyledRun{{Text: text, Style: base}}
	}
	spans := findPathSpans(text)
	if len(spans) == 0 {
		return []StyledRun{{Text: text, Style: base}}
	}
	pathSt := base.Foreground(a.basePalette.InlineCodeFG)
	var runs []StyledRun
	pos := 0
	for _, sp := range spans {
		if sp[0] > pos {
			runs = append(runs, StyledRun{Text: text[pos:sp[0]], Style: base})
		}
		runs = append(runs, StyledRun{Text: text[sp[0]:sp[1]], Style: pathSt})
		pos = sp[1]
	}
	if pos < len(text) {
		runs = append(runs, StyledRun{Text: text[pos:], Style: base})
	}
	return runs
}

var pathCandidateRe = regexp.MustCompile(`(?:~|\.{1,2})?/?(?:[A-Za-z0-9_@.+-]+/)*[A-Za-z0-9_@.+-]+/?(?::\d+(?::\d+)?)?`)

var knownPathExts = map[string]bool{
	"go": true, "mod": true, "sum": true, "py": true, "js": true, "mjs": true, "cjs": true,
	"ts": true, "tsx": true, "jsx": true, "rs": true, "java": true, "kt": true, "c": true,
	"h": true, "cc": true, "cpp": true, "hpp": true, "cs": true, "rb": true, "php": true,
	"swift": true, "md": true, "json": true, "yaml": true, "yml": true, "toml": true,
	"ini": true, "sh": true, "zsh": true, "bash": true, "txt": true, "html": true,
	"css": true, "scss": true, "sql": true, "lock": true, "xml": true, "proto": true,
	"vue": true, "svelte": true, "lua": true, "env": true, "log": true, "conf": true,
}

// findPathSpans returns byte ranges of path-like tokens: anything with a
// directory separator, or a file name with a well-known extension.
func FindPathSpans(text string) [][2]int {
	return findPathSpans(text)
}

func findPathSpans(text string) [][2]int {
	if !strings.ContainsAny(text, "/.") {
		return nil
	}
	var out [][2]int
	for _, m := range pathCandidateRe.FindAllStringIndex(text, -1) {
		s, e := m[0], m[1]
		if s > 0 {
			prev := text[s-1]
			// Skip tokens glued to other words or URLs (scheme://host).
			if prev == ':' || prev == '/' || prev == '\\' || isASCIIWordByte(prev) {
				continue
			}
		}
		tok := text[s:e]
		// Sentence punctuation is not part of the path.
		for len(tok) > 0 && strings.ContainsRune(".,-+", rune(tok[len(tok)-1])) {
			tok = tok[:len(tok)-1]
		}
		if e < len(text) && (text[e] == ':' && strings.HasPrefix(text[e:], "://")) {
			continue
		}
		if isPathLike(tok) {
			out = append(out, [2]int{s, s + len(tok)})
		}
	}
	return out
}

func isPathLike(tok string) bool {
	core := tok
	if i := strings.IndexByte(core, ':'); i >= 0 {
		core = core[:i]
	}
	if len(core) < 2 {
		return false
	}
	if strings.HasPrefix(core, "/") || strings.HasPrefix(core, "./") || strings.HasPrefix(core, "../") || strings.HasPrefix(core, "~/") {
		return len(strings.Trim(core, "/.~")) > 0
	}
	base := strings.TrimSuffix(core, "/")
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		dirs := base[:i]
		if strings.Count(base, "/") >= 2 || strings.HasSuffix(core, "/") {
			return dirs != ""
		}
		base = base[i+1:]
		// A single slash (and/or, TCP/IP) needs a file extension to count.
		if dirs == "" {
			return false
		}
	}
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot == len(base)-1 {
		return false
	}
	return knownPathExts[strings.ToLower(base[dot+1:])]
}

func isASCIIWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
