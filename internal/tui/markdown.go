package tui

import (
	"dodo/internal/tui/md"

	"github.com/gdamore/tcell/v3"
)

type mdRenderOpts = md.RenderOpts
type tableAlign = md.Align

const (
	alignLeft   = md.AlignLeft
	alignCenter = md.AlignCenter
	alignRight  = md.AlignRight
)

type streamingMarkdownState = md.StreamingState
type fencedCodeBlock struct {
	lang string
	code string
}

func markdownCodeLangExt(lang string) string { return md.CodeLangExt(lang) }
func splitLinesWithOffsets(s string) ([]string, []int) {
	return md.SplitLinesWithOffsets(s)
}
func extractAllCodeBlocks(src string) []fencedCodeBlock {
	raw := md.ExtractAllCodeBlocks(src)
	if len(raw) == 0 {
		return nil
	}
	out := make([]fencedCodeBlock, len(raw))
	for i, b := range raw {
		out[i] = fencedCodeBlock{lang: b.Lang, code: b.Code}
	}
	return out
}
func extractLastCodeBlock(src string) (string, string, bool) {
	return md.ExtractLastCodeBlock(src)
}
func splitTableCells(line string) []string { return md.SplitTableCells(line) }
func findPathSpans(text string) [][2]int   { return md.FindPathSpans(text) }

func fromMDRuns(runs []md.StyledRun) []styledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]styledRun, len(runs))
	for i, r := range runs {
		out[i] = styledRun{text: r.Text, style: r.Style}
	}
	return out
}

func toMDRuns(runs []styledRun) []md.StyledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]md.StyledRun, len(runs))
	for i, r := range runs {
		out[i] = md.StyledRun{Text: r.text, Style: r.style}
	}
	return out
}

func fromMDLines(lines []md.RenderedLine) []renderedLine {
	if len(lines) == 0 {
		return nil
	}
	out := make([]renderedLine, len(lines))
	for i, l := range lines {
		out[i] = renderedLine{
			text:         l.Text,
			style:        l.Style,
			spans:        l.Spans,
			runs:         fromMDRuns(l.Runs),
			fill:         l.Fill,
			codeBlockNum: l.CodeBlockNum,
		}
	}
	return out
}

func (a *App) mdRenderer(agentOutput bool) *md.Renderer {
	p := md.Palette{
		FG:            a.palette.FG,
		Muted:         a.palette.Muted,
		Disabled:      a.palette.Disabled,
		Border:        a.palette.Border,
		Accent:        a.palette.Accent,
		Info:          a.palette.Info,
		Success:       a.palette.Success,
		Warning:       a.palette.Warning,
		CodeBG:        a.palette.CodeBG,
		TableHeaderBG: a.palette.TableHeaderBG,
		InlineCodeFG:  a.palette.InlineCodeFG,
		NoColor:       a.palette.NoColor,
	}
	st := md.Styles{
		Base:        a.styles.Base,
		Surface:     a.styles.Surface,
		Muted:       a.styles.Muted,
		Border:      a.styles.Border,
		Accent:      a.styles.Accent,
		Info:        a.styles.Info,
		Success:     a.styles.Success,
		QuoteBar:    a.styles.QuoteBar,
		CodeBlock:   a.styles.CodeBlock,
		InlineCode:  a.styles.InlineCode,
		TableHeader: a.styles.TableHeader,
		DiffAdd:     a.styles.DiffAdd,
		DiffDel:     a.styles.DiffDel,
	}
	mutedPal := a.palette
	if agentOutput && !a.palette.NoColor {
		mutedPal.Accent, mutedPal.Info = mutedPal.Muted, mutedPal.FG
		mutedPal.Success, mutedPal.Warning = mutedPal.FG, mutedPal.FG
	}
	cb := md.Callbacks{
		SyntaxStyle:      a.palette.syntaxStyle,
		AgentSyntaxStyle: mutedPal.syntaxStyle,
		AgentDiffRuns: func(line string, base tcell.Style) []md.StyledRun {
			return toMDRuns(a.agentCtrl.agentDiffRuns(line, base))
		},
		ASCII:  a.ascii,
		DotSep: a.dotSep(),
	}
	return md.NewRenderer(p, st, cb, agentOutput)
}

func (a *App) renderSimpleMarkdown(src string, w int) []renderedLine {
	return a.renderMarkdown(src, w, mdRenderOpts{ShowCodeLineNums: true})
}

func (a *App) renderMarkdown(src string, w int, opts mdRenderOpts) []renderedLine {
	return a.renderMarkdownIncremental(src, w, opts, nil)
}

func (a *App) renderMarkdownIncremental(src string, w int, opts mdRenderOpts, state *streamingMarkdownState) []renderedLine {
	return fromMDLines(a.mdRenderer(opts.AgentOutput).Render(src, w, opts, state))
}

func (a *App) parseInlineMarkdownRuns(line string, base tcell.Style) []styledRun {
	return fromMDRuns(a.mdRenderer(false).ParseInlineRuns(line, base))
}
