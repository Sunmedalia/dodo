package md

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/syntax"
	"github.com/gdamore/tcell/v3"
)

func parseFenceOpen(raw string) (fenceChar byte, fenceLen int, lang string, ok bool) {
	trimmedLeft := strings.TrimLeft(raw, " ")
	if len(raw)-len(trimmedLeft) > 3 {
		return 0, 0, "", false
	}
	if len(trimmedLeft) < 3 {
		return 0, 0, "", false
	}
	ch := trimmedLeft[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	cnt := 0
	for cnt < len(trimmedLeft) && trimmedLeft[cnt] == ch {
		cnt++
	}
	if cnt < 3 {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmedLeft[cnt:])
	// CommonMark: backtick fence info string cannot contain backticks.
	if ch == '`' && strings.ContainsRune(rest, '`') {
		return 0, 0, "", false
	}
	return ch, cnt, rest, true
}

func isFenceClose(raw string, fenceChar byte, minLen int) bool {
	trimmedLeft := strings.TrimLeft(raw, " ")
	if len(raw)-len(trimmedLeft) > 3 {
		return false
	}
	cnt := 0
	for cnt < len(trimmedLeft) && trimmedLeft[cnt] == fenceChar {
		cnt++
	}
	if cnt < minLen {
		return false
	}
	return strings.TrimSpace(trimmedLeft[cnt:]) == ""
}

func isHorizontalRule(t string) bool {
	if len(t) < 3 {
		return false
	}
	var marker byte
	count := 0
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if marker == 0 {
			marker = c
		} else if c != marker {
			return false
		}
		count++
	}
	return count >= 3
}

func parseATXHeading(t string) (level int, body string, ok bool) {
	i := 0
	for i < len(t) && i < 6 && t[i] == '#' {
		i++
	}
	if i == 0 || i >= len(t) || (t[i] != ' ' && t[i] != '\t') {
		return 0, "", false
	}
	body = strings.TrimSpace(t[i+1:])
	// Strip optional closing ATX hashes (e.g. "## Title ##").
	body = strings.TrimRight(body, " \t")
	if trimmed := strings.TrimRight(body, "#"); len(trimmed) < len(body) && (trimmed == "" || strings.HasSuffix(trimmed, " ") || strings.HasSuffix(trimmed, "\t")) {
		body = strings.TrimSpace(trimmed)
	}
	return i, body, true
}

func parseSetextUnderline(raw string) (int, bool) {
	t := strings.TrimSpace(raw)
	if len(t) < 3 {
		return 0, false
	}
	ch := t[0]
	if ch != '=' && ch != '-' {
		return 0, false
	}
	for i := 1; i < len(t); i++ {
		if t[i] != ch {
			return 0, false
		}
	}
	if ch == '=' {
		return 1, true
	}
	return 2, true
}

func (a *Renderer) renderHeading(level int, body string, w int) []RenderedLine {
	var baseSt tcell.Style
	var prefix []StyledRun
	contW := 0
	switch level {
	case 1:
		if a.agentOutput {
			baseSt = a.styles.Base.Bold(true)
		} else {
			baseSt = a.styles.Accent.Bold(true)
		}
	case 2:
		if a.agentOutput {
			baseSt = a.styles.Base.Bold(true)
			mark := "▌ "
			if a.cb.ASCII {
				mark = "## "
			}
			prefix = []StyledRun{{Text: mark, Style: a.styles.Muted}}
			contW = displayWidth(mark)
		} else {
			baseSt = a.styles.Accent.Bold(true)
			mark := "▌ "
			if a.cb.ASCII {
				mark = "## "
			}
			prefix = []StyledRun{{Text: mark, Style: a.styles.Accent.Bold(true)}}
			contW = displayWidth(mark)
		}
	case 3:
		if a.agentOutput {
			baseSt = a.styles.Base.Bold(true)
		} else {
			baseSt = a.styles.Info.Bold(true)
		}
	default:
		baseSt = a.styles.Base.Bold(true)
	}

	var contPrefix []StyledRun
	if contW > 0 {
		contPrefix = []StyledRun{{Text: strings.Repeat(" ", contW), Style: a.styles.Base}}
	}
	rows := a.renderPrefixedInlineLine(prefix, contPrefix, body, baseSt, w)
	if level == 1 && len(rows) > 0 {
		ul := "═"
		if a.agentOutput {
			ul = "─"
		}
		if a.cb.ASCII {
			ul = "="
			if a.agentOutput {
				ul = "-"
			}
		}
		ruleW := min(max(1, w-1), max(16, displayWidth(rows[0].Text)))
		rows = append(rows, RenderedLine{
			Text:  strings.Repeat(ul, ruleW),
			Style: a.styles.Border,
		})
	}
	return rows
}

func parseBlockquoteLine(raw string) (depth int, body string, ok bool) {
	s := strings.TrimLeft(raw, " ")
	if len(raw)-len(s) > 3 || !strings.HasPrefix(s, ">") {
		return 0, "", false
	}
	for strings.HasPrefix(s, ">") {
		depth++
		s = s[1:]
		if strings.HasPrefix(s, " ") {
			s = s[1:]
		}
	}
	return depth, s, true
}

func (a *Renderer) renderBlockquoteLine(depth int, body string, w int) []RenderedLine {
	bar := "│ "
	if a.cb.ASCII {
		bar = "| "
	}
	barText := strings.Repeat(bar, depth)
	prefix := []StyledRun{{Text: barText, Style: a.styles.QuoteBar}}

	t := strings.TrimSpace(body)
	if t == "" {
		return []RenderedLine{newRunsLine(a.styles.Base, false, prefix...)}
	}
	if level, hBody, ok := parseATXHeading(t); ok {
		hSt := a.styles.Accent.Bold(true)
		if level >= 3 {
			hSt = a.styles.Info.Bold(true)
		}
		return a.renderPrefixedInlineLine(prefix, prefix, hBody, hSt, w)
	}
	if listPref, listContW, listBody, listBase, ok := a.parseListItem(body); ok {
		first := make([]StyledRun, 0, len(prefix)+len(listPref))
		first = append(first, prefix...)
		first = append(first, listPref...)
		cont := make([]StyledRun, 0, len(prefix)+1)
		cont = append(cont, prefix...)
		if listContW > 0 {
			cont = append(cont, StyledRun{Text: strings.Repeat(" ", listContW), Style: a.styles.Base})
		}
		return a.renderPrefixedInlineLine(first, cont, listBody, listBase.Italic(true), w)
	}
	return a.renderPrefixedInlineLine(prefix, prefix, body, a.styles.Muted.Italic(true), w)
}

func (a *Renderer) parseListItem(raw string) (prefix []StyledRun, contW int, body string, textBase tcell.Style, ok bool) {
	expanded := expandTabs(raw, 2)
	trimmed := strings.TrimLeft(expanded, " ")
	indentCols := len(expanded) - len(trimmed)
	indent := strings.Repeat(" ", indentCols)
	depth := indentCols / 2

	// Task list: - [x] / - [X] / - [ ] (also supports * and +).
	if len(trimmed) >= 6 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && trimmed[1] == ' ' && trimmed[2] == '[' && trimmed[4] == ']' && trimmed[5] == ' ' {
		state := trimmed[3]
		if state == 'x' || state == 'X' {
			mark := "☑ "
			if a.cb.ASCII {
				mark = "[x] "
			}
			pref := []StyledRun{
				{Text: indent, Style: a.styles.Base},
				{Text: mark, Style: a.styles.Success.Bold(true)},
			}
			return pref, displayWidth(indent + mark), trimmed[6:], a.styles.Muted, true
		}
		if state == ' ' {
			mark := "☐ "
			if a.cb.ASCII {
				mark = "[ ] "
			}
			pref := []StyledRun{
				{Text: indent, Style: a.styles.Base},
				{Text: mark, Style: a.styles.Muted},
			}
			return pref, displayWidth(indent + mark), trimmed[6:], a.styles.Base, true
		}
	}

	// Unordered list: -, *, +.
	if len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && trimmed[1] == ' ' {
		var bullet string
		if a.cb.ASCII {
			bullets := []string{"- ", "* ", "+ "}
			bullet = bullets[depth%len(bullets)]
		} else {
			bullets := []string{"• ", "◦ ", "▪ "}
			bullet = bullets[depth%len(bullets)]
		}
		markerSt := a.styles.Accent
		if depth > 0 || a.agentOutput {
			markerSt = a.styles.Muted
		}
		pref := []StyledRun{
			{Text: indent, Style: a.styles.Base},
			{Text: bullet, Style: markerSt},
		}
		return pref, displayWidth(indent + bullet), trimmed[2:], a.styles.Base, true
	}

	// Ordered list: 1. / 2) / 10.
	i := 0
	for i < len(trimmed) && i < 6 && trimmed[i] >= '0' && trimmed[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(trimmed) && (trimmed[i] == '.' || trimmed[i] == ')') && trimmed[i+1] == ' ' {
		marker := trimmed[:i+2]
		markerSt := a.styles.Accent
		if a.agentOutput {
			markerSt = a.styles.Muted
		}
		pref := []StyledRun{
			{Text: indent, Style: a.styles.Base},
			{Text: marker, Style: markerSt},
		}
		return pref, displayWidth(indent + marker), trimmed[i+2:], a.styles.Base, true
	}
	return nil, 0, "", a.styles.Base, false
}

func (a *Renderer) renderPrefixedInlineLine(prefix, contPrefix []StyledRun, body string, baseSt tcell.Style, w int) []RenderedLine {
	prefW := runsDisplayWidth(prefix)
	contW := runsDisplayWidth(contPrefix)
	firstAvail := max(1, w-prefW)
	contAvail := max(1, w-contW)
	runs := a.ParseInlineRuns(body, baseSt)
	wrapped := wrapStyledRuns(runs, firstAvail, contAvail)

	rows := make([]RenderedLine, 0, len(wrapped))
	for idx, lineRuns := range wrapped {
		var full []StyledRun
		if idx == 0 {
			full = append(full, prefix...)
		} else if len(contPrefix) > 0 {
			full = append(full, contPrefix...)
		}
		full = append(full, lineRuns...)
		rows = append(rows, newRunsLine(baseSt, false, full...))
	}
	return rows
}

func (a *Renderer) renderFencedCodeBlock(lang string, codeLines []string, w int, streamingUnclosed bool, showLineNums bool) []RenderedLine {
	var rows []RenderedLine
	// A subtle code surface replaces nested frames. Retain a rail when
	// the terminal cannot distinguish foreground and background colors.
	rail := "  "
	if a.palette.NoColor {
		rail = "| "
	}
	codeSt := a.styles.CodeBlock
	railW := displayWidth(rail)

	headerLang := strings.TrimSpace(lang)
	if i := strings.IndexAny(headerLang, " \t{"); i >= 0 {
		headerLang = headerLang[:i]
	}
	topRuns := []StyledRun{{Text: " ", Style: codeSt}}
	usedW := 1
	if headerLang != "" {
		lbl := " " + fitLabelASCII(headerLang, max(4, w-16), a.cb.ASCII) + " "
		topRuns = append(topRuns, StyledRun{Text: lbl, Style: codeSt.Foreground(a.palette.Accent).Bold(true)})
		usedW += displayWidth(lbl)
	}
	streamLbl := ""
	if streamingUnclosed {
		streamLbl = " streaming… "
		if a.cb.ASCII {
			streamLbl = " streaming... "
		}
	}
	streamW := displayWidth(streamLbl)
	fillW := max(1, w-usedW-streamW)
	topRuns = append(topRuns, StyledRun{Text: strings.Repeat(" ", fillW), Style: codeSt})
	if streamLbl != "" && usedW+streamW < w {
		topRuns = append(topRuns, StyledRun{Text: streamLbl, Style: codeSt.Foreground(a.palette.Accent).Italic(true)})
	}
	rows = append(rows, newRunsLine(codeSt, true, topRuns...))

	// Prepare normalized lines & syntax highlighting.
	normLines := make([]string, len(codeLines))
	for i, raw := range codeLines {
		normLines[i] = expandTabs(raw, 2)
	}
	ext := CodeLangExt(lang)
	isDiff := ext == "diff"

	var allSpans []syntax.Span
	if !isDiff && ext != "" && len(normLines) > 0 {
		full := strings.Join(normLines, "\n")
		if full != "" {
			allSpans, _ = syntax.HighlightSource("source."+ext, []byte(full))
		}
	}

	useNums := showLineNums && len(normLines) >= 6 && w >= 48
	numDigits := len(strconv.Itoa(max(1, len(normLines))))
	numGutterW := 0
	if useNums {
		numGutterW = numDigits + 2 // "<num>  "
	}
	codeAvailW := max(1, w-railW-numGutterW)
	numSt := codeSt.Foreground(a.palette.Disabled)

	offset := 0
	spanIdx := 0
	for idx, line := range normLines {
		lineStart := offset
		lineEnd := offset + len(line)
		offset = lineEnd + 1

		var lineRuns []StyledRun
		lineBaseSt := codeSt
		if isDiff {
			switch {
			case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
				lineBaseSt = codeSt.Foreground(a.palette.Muted).Bold(true)
			case strings.HasPrefix(line, "@@"):
				lineBaseSt = codeSt.Foreground(a.palette.Accent).Bold(true)
			case strings.HasPrefix(line, "+"):
				lineBaseSt = a.styles.DiffAdd
			case strings.HasPrefix(line, "-"):
				lineBaseSt = a.styles.DiffDel
			}
			lineRuns = []StyledRun{{Text: line, Style: lineBaseSt}}
			if a.agentOutput && lineBaseSt == codeSt {
				lineRuns = a.cb.AgentDiffRuns(line, codeSt)
			}
		} else {
			for spanIdx < len(allSpans) && allSpans[spanIdx].End <= lineStart {
				spanIdx++
			}
			pos := lineStart
			for k := spanIdx; k < len(allSpans) && allSpans[k].Start < lineEnd; k++ {
				sp := allSpans[k]
				s := max(sp.Start, pos)
				e := min(sp.End, lineEnd)
				if s > pos {
					lineRuns = append(lineRuns, StyledRun{Text: line[pos-lineStart : s-lineStart], Style: codeSt})
				}
				if e > s {
					style := a.cb.SyntaxStyle(sp.Token, a.palette.CodeBG)
					if a.agentOutput {
						if sp.Token == syntax.TokenKeyword {
							style = a.cb.SyntaxStyle(sp.Token, a.palette.CodeBG)
						} else if a.cb.AgentSyntaxStyle != nil {
							style = a.cb.AgentSyntaxStyle(sp.Token, a.palette.CodeBG)
						}
					}
					lineRuns = append(lineRuns, StyledRun{
						Text:  line[s-lineStart : e-lineStart],
						Style: style,
					})
					pos = e
				}
			}
			if pos < lineEnd {
				lineRuns = append(lineRuns, StyledRun{Text: line[pos-lineStart:], Style: codeSt})
			}
			if len(lineRuns) == 0 {
				lineRuns = []StyledRun{{Text: "", Style: codeSt}}
			}
		}

		wrapped := wrapStyledRunsPreserveSpace(lineRuns, codeAvailW, codeAvailW)
		for wIdx, wl := range wrapped {
			var full []StyledRun
			full = append(full, StyledRun{Text: rail, Style: codeSt.Foreground(a.palette.Muted)})
			if useNums {
				if wIdx == 0 {
					full = append(full, StyledRun{Text: fmt.Sprintf("%*d  ", numDigits, idx+1), Style: numSt})
				} else {
					full = append(full, StyledRun{Text: strings.Repeat(" ", numGutterW), Style: numSt})
				}
			}
			full = append(full, wl...)
			rows = append(rows, newRunsLine(lineBaseSt, true, full...))
		}
	}

	return rows
}

type FencedCodeBlock struct {
	Lang string
	Code string
}

// extractAllCodeBlocks returns every fenced code block in md in document order.
func ExtractAllCodeBlocks(md string) []FencedCodeBlock {
	var blocks []FencedCodeBlock
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		fc, fl, l, open := parseFenceOpen(lines[i])
		if !open {
			continue
		}
		var body []string
		i++
		for i < len(lines) && !isFenceClose(lines[i], fc, fl) {
			body = append(body, lines[i])
			i++
		}
		blocks = append(blocks, FencedCodeBlock{
			Lang: strings.TrimSpace(l),
			Code: strings.Join(body, "\n"),
		})
	}
	return blocks
}

// extractLastCodeBlock returns the language and body of the last fenced code
// block in md, used by the Shift+Y copy-code shortcut in Scroll mode.
func ExtractLastCodeBlock(md string) (lang, code string, ok bool) {
	blocks := ExtractAllCodeBlocks(md)
	if len(blocks) == 0 {
		return "", "", false
	}
	last := blocks[len(blocks)-1]
	return last.Lang, last.Code, true
}
