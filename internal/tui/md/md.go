package md

import "strings"

type RenderOpts struct {
	AgentOutput      bool
	Streaming        bool
	AllowFrontmatter bool
	ShowCodeLineNums bool
}

type Align uint8

const (
	AlignLeft Align = iota
	AlignCenter
	AlignRight
)

func CodeLangExt(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if i := strings.IndexAny(l, " \t{,"); i >= 0 {
		l = l[:i]
	}
	switch l {
	case "golang", "go":
		return "go"
	case "python", "py", "python3":
		return "py"
	case "typescript", "ts", "tsx":
		return "ts"
	case "javascript", "js", "jsx", "mjs", "cjs":
		return "js"
	case "rust", "rs":
		return "rs"
	case "bash", "sh", "zsh", "shell", "console":
		return "sh"
	case "yaml", "yml":
		return "yaml"
	case "markdown", "md":
		return "md"
	case "cpp", "c++", "cxx", "cc", "hpp":
		return "cpp"
	case "c", "h":
		return "c"
	case "java":
		return "java"
	case "kotlin", "kt":
		return "kt"
	case "swift":
		return "swift"
	case "csharp", "c#", "cs":
		return "cs"
	case "ruby", "rb":
		return "rb"
	case "json", "jsonc", "jsonl":
		return "json"
	case "sql", "postgres", "postgresql", "sqlite", "mysql":
		return "sql"
	case "toml":
		return "toml"
	case "ini", "conf", "cfg", "env":
		return "ini"
	case "html", "xml", "svg":
		return "html"
	case "css", "scss":
		return "css"
	case "dockerfile", "docker":
		return "dockerfile"
	case "makefile", "make":
		return "sh"
	case "protobuf", "proto":
		return "proto"
	case "terraform", "tf", "hcl":
		return "tf"
	case "graphql", "gql":
		return "graphql"
	case "diff", "patch":
		return "diff"
	default:
		return l
	}
}

// StreamingState caches rendered rows for already-closed top-level
// Markdown blocks so streaming deltas only re-parse and re-highlight the active
// tail block (matching OpenCode/Pi's frozen-block incremental strategy).
type StreamingState struct {
	prevText         string
	frozenByteOffset int
	frozenRows       []RenderedLine
	hasRows          bool
	lastWasBlank     bool
	codeBlockSeq     int
}

// FrozenByteOffset reports how many leading bytes are frozen in the incremental cache.
func (s *StreamingState) FrozenByteOffset() int {
	if s == nil {
		return 0
	}
	return s.frozenByteOffset
}

func SplitLinesWithOffsets(s string) (lines []string, nextOffsets []int) {
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			line := s[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			lines = append(lines, line)
			nextOffsets = append(nextOffsets, i+1)
			start = i + 1
		}
	}
	line := s[start:]
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	lines = append(lines, line)
	nextOffsets = append(nextOffsets, len(s))
	return lines, nextOffsets
}

// Renderer renders Markdown text into styled terminal lines using host palette,
// styles, and callbacks (zero dependency on tui.App).
type Renderer struct {
	basePalette Palette
	palette     Palette
	styles      Styles
	cb          Callbacks
	agentOutput bool
}

// NewRenderer builds a Markdown renderer using host palette, styles, and callbacks.
func NewRenderer(basePalette Palette, baseStyles Styles, cb Callbacks, agentOutput bool) *Renderer {
	m := &Renderer{
		basePalette: basePalette,
		palette:     basePalette,
		styles:      baseStyles,
		cb:          cb,
		agentOutput: agentOutput,
	}
	if agentOutput && !basePalette.NoColor {
		p, st := &m.palette, &m.styles
		p.Accent, p.Info = p.Muted, p.FG
		p.Success, p.Warning = p.FG, p.FG
		st.Accent, st.Info, st.Success = st.Base, st.Base, st.Muted
		st.QuoteBar = st.Muted
		st.DiffAdd, st.DiffDel = st.CodeBlock, st.CodeBlock
		st.InlineCode = st.Base.Foreground(basePalette.Accent).Bold(true)
	}
	return m
}

func (a *Renderer) Render(md string, w int, opts RenderOpts, state *StreamingState) []RenderedLine {
	if w < 1 {
		w = 1
	}

	// Validate incremental state against current text prefix; reset if text was
	// rewritten rather than appended (e.g. step reset or edit).
	if state != nil {
		if state.frozenByteOffset > len(md) || !strings.HasPrefix(md, state.prevText) {
			*state = StreamingState{}
		}
	}

	baseOffset := 0
	hasRows := false
	lastWasBlank := false
	codeBlockSeq := 0
	if state != nil && state.frozenByteOffset > 0 {
		baseOffset = state.frozenByteOffset
		hasRows = state.hasRows
		lastWasBlank = state.lastWasBlank
		codeBlockSeq = state.codeBlockSeq
	}

	tailMD := md[baseOffset:]
	lines, nextOffsets := SplitLinesWithOffsets(tailMD)
	var tailRows []RenderedLine

	canFreeze := state != nil
	commitStep := func(stepRows []RenderedLine, consumedEnd int, freezable bool) {
		if len(stepRows) > 0 {
			hasRows = true
			last := stepRows[len(stepRows)-1]
			lastWasBlank = strings.TrimSpace(last.Text) == "" && len(last.Runs) == 0
		}
		if canFreeze && freezable && consumedEnd > 0 && consumedEnd <= len(nextOffsets) {
			state.frozenRows = append(state.frozenRows, stepRows...)
			state.frozenByteOffset = baseOffset + nextOffsets[consumedEnd-1]
			state.hasRows = hasRows
			state.lastWasBlank = lastWasBlank
			state.codeBlockSeq = codeBlockSeq
			return
		}
		canFreeze = false
		tailRows = append(tailRows, stepRows...)
	}

	needBlank := func() bool {
		return hasRows && !lastWasBlank
	}
	withLeadingBlank := func(step []RenderedLine) []RenderedLine {
		if !needBlank() {
			return step
		}
		out := make([]RenderedLine, 0, len(step)+1)
		out = append(out, RenderedLine{Text: "", Style: a.styles.Base})
		out = append(out, step...)
		return out
	}
	withTrailingBlankIfAgent := func(step []RenderedLine) []RenderedLine {
		if !a.agentOutput || len(step) == 0 {
			return step
		}
		return append(step, RenderedLine{Text: "", Style: a.styles.Base})
	}

	n := 0
	if opts.AllowFrontmatter && baseOffset == 0 {
		if fmRows, consumed := a.tryRenderFrontmatter(lines, w); consumed > 0 {
			freezable := consumed < len(lines)
			commitStep(fmRows, consumed, freezable)
			n = consumed
		}
	}

	for n < len(lines) {
		raw := lines[n]
		t := strings.TrimSpace(raw)

		// Collapse repeated blank lines to a single breathing line.
		if t == "" {
			var step []RenderedLine
			if needBlank() {
				step = []RenderedLine{{Text: "", Style: a.styles.Base}}
			}
			n++
			commitStep(step, n, n < len(lines))
			continue
		}

		// 1. Fenced code block (``` or ~~~, 3+ chars, up to 3 leading spaces).
		if fenceChar, fenceLen, lang, ok := parseFenceOpen(raw); ok {
			var block []string
			n++
			unclosed := true
			for n < len(lines) {
				if isFenceClose(lines[n], fenceChar, fenceLen) {
					unclosed = false
					n++
					break
				}
				block = append(block, lines[n])
				n++
			}
			codeBlockSeq++
			codeRows := a.renderFencedCodeBlock(lang, block, w, unclosed && opts.Streaming, opts.ShowCodeLineNums)
			if len(codeRows) > 0 {
				codeRows[0].CodeBlockNum = codeBlockSeq
			}
			step := withLeadingBlank(codeRows)
			if !unclosed {
				step = withTrailingBlankIfAgent(step)
			}
			freezable := !unclosed && n < len(lines)
			commitStep(step, n, freezable)
			continue
		}

		// 2. Horizontal rule (---, ***, ___, - - -, etc.) - check before Setext.
		if isHorizontalRule(t) && w >= 4 {
			hr := "─"
			if a.cb.ASCII {
				hr = "-"
			}
			step := withTrailingBlankIfAgent(withLeadingBlank([]RenderedLine{{
				Text:  strings.Repeat(hr, max(4, w-1)),
				Style: a.styles.Border,
			}}))
			n++
			commitStep(step, n, n < len(lines))
			continue
		}

		// 3. ATX Heading (# .. ######).
		if level, body, ok := parseATXHeading(t); ok {
			hRows := a.renderHeading(level, body, w)
			if hasRows && level <= 3 {
				hRows = withLeadingBlank(hRows)
			}
			if level <= 2 {
				hRows = withTrailingBlankIfAgent(hRows)
			}
			n++
			commitStep(hRows, n, n < len(lines))
			continue
		}

		// 4. Setext Heading (next line is === or ---), excluding list items, blockquotes, and tables.
		if n+1 < len(lines) && !strings.HasPrefix(t, ">") && !strings.HasPrefix(t, "|") {
			if _, _, _, _, isList := a.parseListItem(raw); !isList {
				if level, ok := parseSetextUnderline(lines[n+1]); ok {
					hRows := a.renderHeading(level, t, w)
					if hasRows {
						hRows = withLeadingBlank(hRows)
					}
					n += 2
					commitStep(hRows, n, n < len(lines))
					continue
				}
			}
		}

		// 5. GFM Table (header + separator + body rows).
		if tbl, endIdx, ok := tryParseMarkdownTable(lines, n); ok {
			step := withTrailingBlankIfAgent(withLeadingBlank(a.renderMarkdownTable(tbl, w)))
			n = endIdx
			// Table is closed only once a subsequent non-table line has terminated.
			commitStep(step, n, n+1 < len(lines))
			continue
		}

		// 6. Blockquote (> / >> ...).
		if depth, body, ok := parseBlockquoteLine(raw); ok {
			step := a.renderBlockquoteLine(depth, body, w)
			n++
			commitStep(step, n, n < len(lines))
			continue
		}

		// 7. Task list, Unordered list, or Ordered list item.
		if prefixRuns, contW, body, textBase, ok := a.parseListItem(raw); ok {
			contPref := []StyledRun{{Text: strings.Repeat(" ", contW), Style: a.styles.Base}}
			step := a.renderPrefixedInlineLine(prefixRuns, contPref, body, textBase, w)
			n++
			commitStep(step, n, n < len(lines))
			continue
		}

		// 8. Normal paragraph line. Wait until the following line is also newline-terminated
		// before freezing so Setext heading underlines or GFM table separators cannot invalidate it.
		step := a.renderPrefixedInlineLine(nil, nil, raw, a.styles.Base, w)
		n++
		commitStep(step, n, n+1 < len(lines))
	}

	if state != nil {
		state.prevText = md
	}

	var rows []RenderedLine
	if state != nil && len(state.frozenRows) > 0 {
		rows = make([]RenderedLine, len(state.frozenRows)+len(tailRows))
		copy(rows, state.frozenRows)
		copy(rows[len(state.frozenRows):], tailRows)
	} else {
		rows = tailRows
	}

	// Trim trailing blank lines for clean block edges.
	for len(rows) > 0 && rows[len(rows)-1].Text == "" && len(rows[len(rows)-1].Runs) == 0 {
		rows = rows[:len(rows)-1]
	}
	return rows
}

func (a *Renderer) tryRenderFrontmatter(lines []string, w int) ([]RenderedLine, int) {
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return nil, 0
	}
	end := -1
	limit := min(len(lines), 42)
	for i := 1; i < limit; i++ {
		tr := strings.TrimSpace(lines[i])
		if tr == "---" || tr == "..." {
			end = i
			break
		}
	}
	if end <= 1 {
		return nil, 0
	}
	type kv struct{ key, val string }
	var pairs []kv
	title := "frontmatter"
	for _, raw := range lines[1:end] {
		tr := strings.TrimSpace(raw)
		if tr == "" || strings.HasPrefix(tr, "#") {
			continue
		}
		k, v, hasColon := strings.Cut(tr, ":")
		if !hasColon {
			if len(pairs) > 0 && strings.HasPrefix(tr, "-") {
				val := strings.TrimSpace(strings.TrimPrefix(tr, "-"))
				if val != "" {
					if pairs[len(pairs)-1].val != "" {
						pairs[len(pairs)-1].val += ", " + val
					} else {
						pairs[len(pairs)-1].val = val
					}
				}
				continue
			}
			return nil, 0
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k == "" {
			return nil, 0
		}
		if (k == "name" || k == "title") && v != "" && title == "frontmatter" {
			title = v
		}
		pairs = append(pairs, kv{key: k, val: v})
	}
	if len(pairs) == 0 {
		return nil, 0
	}

	tl, bl, h, vBar := "╭", "╰", "─", "│"
	if a.cb.ASCII {
		tl, bl, h, vBar = "+", "+", "-", "|"
	}
	var rows []RenderedLine
	headerLabel := " " + fitLabelASCII(title, max(4, w-8), a.cb.ASCII) + " "
	rem := max(1, w-displayWidth(tl+h+headerLabel))
	rows = append(rows, newRunsLine(a.styles.Surface, true,
		StyledRun{Text: tl + h, Style: a.styles.Surface.Foreground(a.palette.Border)},
		StyledRun{Text: headerLabel, Style: a.styles.Surface.Foreground(a.palette.Accent).Bold(true)},
		StyledRun{Text: strings.Repeat(h, rem), Style: a.styles.Surface.Foreground(a.palette.Border)},
	))
	for _, p := range pairs {
		if p.val == "" {
			continue
		}
		keyStr := p.key + ": "
		keyW := displayWidth(keyStr)
		if 2+keyW+4 > w {
			rows = append(rows, newRunsLine(a.styles.Surface, true,
				StyledRun{Text: vBar + " ", Style: a.styles.Surface.Foreground(a.palette.Border)},
				StyledRun{Text: fitLabelASCII(keyStr, max(1, w-2), a.cb.ASCII), Style: a.styles.Surface.Foreground(a.palette.Info).Bold(true)},
			))
			for _, wl := range wrapWordText(p.val, max(1, w-4)) {
				rows = append(rows, newRunsLine(a.styles.Surface, true,
					StyledRun{Text: vBar + "   ", Style: a.styles.Surface.Foreground(a.palette.Border)},
					StyledRun{Text: wl, Style: a.styles.Surface.Foreground(a.palette.Muted)},
				))
			}
			continue
		}
		valW := max(1, w-2-keyW)
		wrapped := wrapWordText(p.val, valW)
		for idx, wl := range wrapped {
			if idx == 0 {
				rows = append(rows, newRunsLine(a.styles.Surface, true,
					StyledRun{Text: vBar + " ", Style: a.styles.Surface.Foreground(a.palette.Border)},
					StyledRun{Text: keyStr, Style: a.styles.Surface.Foreground(a.palette.Info).Bold(true)},
					StyledRun{Text: wl, Style: a.styles.Surface.Foreground(a.palette.Muted)},
				))
			} else {
				rows = append(rows, newRunsLine(a.styles.Surface, true,
					StyledRun{Text: vBar + " ", Style: a.styles.Surface.Foreground(a.palette.Border)},
					StyledRun{Text: strings.Repeat(" ", keyW) + wl, Style: a.styles.Surface.Foreground(a.palette.Muted)},
				))
			}
		}
	}
	rows = append(rows, newRunsLine(a.styles.Surface, true,
		StyledRun{Text: bl + strings.Repeat(h, max(1, w-1)), Style: a.styles.Surface.Foreground(a.palette.Border)},
	))
	rows = append(rows, RenderedLine{Text: "", Style: a.styles.Base})
	return rows, end + 1
}
