package md

import (
	"strings"
	"unicode"

	"dodo/internal/syntax"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// StyledRun pairs a text slice with a tcell style.
type StyledRun struct {
	Text  string
	Style tcell.Style
}

// RenderedLine is one visual row emitted by Renderer.Render.
type RenderedLine struct {
	Text         string
	Style        tcell.Style
	Spans        []syntax.Span
	Runs         []StyledRun
	Fill         bool
	CodeBlockNum int
}

// Palette holds the color tokens consumed by the Markdown renderer.
type Palette struct {
	FG            tcell.Color
	Muted         tcell.Color
	Disabled      tcell.Color
	Border        tcell.Color
	Accent        tcell.Color
	Info          tcell.Color
	Success       tcell.Color
	Warning       tcell.Color
	CodeBG        tcell.Color
	TableHeaderBG tcell.Color
	InlineCodeFG  tcell.Color
	NoColor       bool
}

// Styles holds the resolved tcell styles consumed by the Markdown renderer.
type Styles struct {
	Base        tcell.Style
	Surface     tcell.Style
	Muted       tcell.Style
	Border      tcell.Style
	Accent      tcell.Style
	Info        tcell.Style
	Success     tcell.Style
	QuoteBar    tcell.Style
	CodeBlock   tcell.Style
	InlineCode  tcell.Style
	TableHeader tcell.Style
	DiffAdd     tcell.Style
	DiffDel     tcell.Style
}

// Callbacks supplies host-specific helpers without coupling md to tui.App.
type Callbacks struct {
	SyntaxStyle      func(tok syntax.TokenKind, bg tcell.Color) tcell.Style
	AgentSyntaxStyle func(tok syntax.TokenKind, bg tcell.Color) tcell.Style
	AgentDiffRuns    func(line string, base tcell.Style) []StyledRun
	ASCII            bool
	DotSep           string
}

func newRunsLine(base tcell.Style, fill bool, runs ...StyledRun) RenderedLine {
	merged := mergeStyledRuns(runs)
	var sb strings.Builder
	for _, r := range merged {
		sb.WriteString(r.Text)
	}
	return RenderedLine{
		Text:  sb.String(),
		Style: base,
		Runs:  merged,
		Fill:  fill,
	}
}

func mergeStyledRuns(runs []StyledRun) []StyledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]StyledRun, 0, len(runs))
	for _, r := range runs {
		if r.Text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Style == r.Style {
			out[n-1].Text += r.Text
			continue
		}
		out = append(out, r)
	}
	return out
}

func runsDisplayWidth(runs []StyledRun) int {
	w := 0
	for _, r := range runs {
		w += displayWidth(r.Text)
	}
	return w
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func displayWidth(s string) int {
	if isPrintableASCII(s) {
		return len(s)
	}
	return uniseg.StringWidth(s)
}

func fitLabelASCII(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	if isPrintableASCII(s) {
		if len(s) <= maxW {
			return s
		}
		if ascii {
			if maxW >= 3 {
				if maxW == 3 {
					return "..."
				}
				return s[:maxW-3] + "..."
			}
			if maxW == 1 {
				return "."
			}
			return s[:maxW-1] + "."
		}
		if maxW == 1 {
			return "…"
		}
		return s[:maxW-1] + "…"
	}
	if displayWidth(s) <= maxW {
		return s
	}
	ell := "…"
	ellW := 1
	if ascii {
		if maxW >= 3 {
			ell = "..."
			ellW = 3
		} else {
			ell = "."
			ellW = 1
		}
	}
	if maxW <= ellW {
		return ell
	}
	var b strings.Builder
	w := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		gw := max(1, g.Width())
		if w+gw+ellW > maxW {
			break
		}
		b.WriteString(g.Str())
		w += gw
	}
	b.WriteString(ell)
	return b.String()
}

func expandTabs(s string, tabWidth int) string {
	if !strings.ContainsRune(s, '\t') {
		return s
	}
	if tabWidth <= 0 {
		tabWidth = 2
	}
	return strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabWidth))
}

func isSpaceGrapheme(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func isBreakAfterGrapheme(s string) bool {
	if len(s) != 1 {
		return false
	}
	switch s[0] {
	case '-', '/', '\\', ',', ';', ':', '.', '?', '!':
		return true
	}
	return false
}

func wrapWordText(text string, width int) []string {
	if width <= 1 {
		if text == "" {
			return []string{""}
		}
		var out []string
		g := uniseg.NewGraphemes(text)
		for g.Next() {
			out = append(out, g.Str())
		}
		return out
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		wrapped := wrapStyledRuns([]StyledRun{{Text: expandTabs(raw, 2)}}, width, width)
		for _, lineRuns := range wrapped {
			var sb strings.Builder
			for _, r := range lineRuns {
				sb.WriteString(r.Text)
			}
			out = append(out, sb.String())
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

type styledCluster struct {
	text  string
	width int
	style tcell.Style
	space bool
}

type styledToken struct {
	clusters []styledCluster
	width    int
	space    bool
	newline  bool
}

func tokenizeStyledRuns(runs []StyledRun) []styledToken {
	var tokens []styledToken
	var cur []styledCluster
	curW := 0
	flushWord := func() {
		if len(cur) > 0 {
			tokens = append(tokens, styledToken{clusters: cur, width: curW})
			cur = nil
			curW = 0
		}
	}
	for _, run := range runs {
		if run.Text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.Text, "\r\n", "\n"), 2)
		g := uniseg.NewGraphemes(norm)
		for g.Next() {
			s := g.Str()
			if s == "\n" {
				flushWord()
				tokens = append(tokens, styledToken{newline: true})
				continue
			}
			gw := max(1, g.Width())
			if isSpaceGrapheme(s) {
				flushWord()
				tokens = append(tokens, styledToken{
					clusters: []styledCluster{{text: s, width: gw, style: run.Style, space: true}},
					width:    gw,
					space:    true,
				})
				continue
			}
			cl := styledCluster{text: s, width: gw, style: run.Style}
			if gw >= 2 {
				flushWord()
				tokens = append(tokens, styledToken{clusters: []styledCluster{cl}, width: gw})
				continue
			}
			cur = append(cur, cl)
			curW += gw
			if isBreakAfterGrapheme(s) {
				flushWord()
			}
		}
	}
	flushWord()
	return tokens
}

func wrapStyledRuns(runs []StyledRun, firstW, contW int) [][]StyledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	tokens := tokenizeStyledRuns(runs)
	if len(tokens) == 0 {
		return [][]StyledRun{{}}
	}

	var lines [][]StyledRun
	var curRuns []StyledRun
	curW := 0
	lineLimit := firstW
	wrappedLine := false

	appendCluster := func(cl styledCluster) {
		if n := len(curRuns); n > 0 && curRuns[n-1].Style == cl.style {
			curRuns[n-1].Text += cl.text
		} else {
			curRuns = append(curRuns, StyledRun{Text: cl.text, Style: cl.style})
		}
		curW += cl.width
	}
	flushLine := func(isWrap bool) {
		lines = append(lines, curRuns)
		curRuns = nil
		curW = 0
		lineLimit = contW
		wrappedLine = isWrap
	}

	for _, tok := range tokens {
		if tok.newline {
			flushLine(false)
			continue
		}
		if tok.space {
			if curW == 0 && wrappedLine {
				continue
			}
			if curW+tok.width > lineLimit {
				if curW > 0 {
					flushLine(true)
				}
				continue
			}
			for _, cl := range tok.clusters {
				appendCluster(cl)
			}
			continue
		}
		if curW > 0 && curW+tok.width > lineLimit {
			flushLine(true)
		}
		if tok.width <= lineLimit {
			for _, cl := range tok.clusters {
				appendCluster(cl)
			}
			continue
		}
		for _, cl := range tok.clusters {
			if curW > 0 && curW+cl.width > lineLimit {
				flushLine(true)
			}
			appendCluster(cl)
		}
	}
	lines = append(lines, curRuns)
	return lines
}

func wrapStyledRunsPreserveSpace(runs []StyledRun, firstW, contW int) [][]StyledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	var lines [][]StyledRun
	var cur []StyledRun
	curW := 0
	limit := firstW

	appendText := func(s string, gw int, st tcell.Style) {
		if n := len(cur); n > 0 && cur[n-1].Style == st {
			cur[n-1].Text += s
		} else {
			cur = append(cur, StyledRun{Text: s, Style: st})
		}
		curW += gw
	}
	flushLine := func() {
		lines = append(lines, cur)
		cur = nil
		curW = 0
		limit = contW
	}

	for _, run := range runs {
		if run.Text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.Text, "\r\n", "\n"), 2)
		g := uniseg.NewGraphemes(norm)
		for g.Next() {
			s := g.Str()
			if s == "\n" {
				flushLine()
				continue
			}
			gw := max(1, g.Width())
			if curW > 0 && curW+gw > limit {
				flushLine()
			}
			appendText(s, gw, run.Style)
		}
	}
	lines = append(lines, cur)
	return lines
}
