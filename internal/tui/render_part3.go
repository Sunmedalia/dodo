package tui

import (
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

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

func tokenizeStyledRuns(runs []styledRun) []styledToken {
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
		if run.text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.text, "\r\n", "\n"), 2)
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
					clusters: []styledCluster{{text: s, width: gw, style: run.style, space: true}},
					width:    gw,
					space:    true,
				})
				continue
			}
			cl := styledCluster{text: s, width: gw, style: run.style}
			// Wide CJK graphemes can break naturally without requiring spaces.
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

// wrapStyledRuns wraps pre-parsed styled runs onto visual lines of at most
// firstW cells (line 0) and contW cells (continuation lines), preserving styles
// across line boundaries and avoiding mid-word breaks whenever possible.
func wrapStyledRuns(runs []styledRun, firstW, contW int) [][]styledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	tokens := tokenizeStyledRuns(runs)
	if len(tokens) == 0 {
		return [][]styledRun{{}}
	}

	var lines [][]styledRun
	var curRuns []styledRun
	curW := 0
	lineLimit := firstW
	wrappedLine := false

	appendCluster := func(cl styledCluster) {
		if n := len(curRuns); n > 0 && curRuns[n-1].style == cl.style {
			curRuns[n-1].text += cl.text
		} else {
			curRuns = append(curRuns, styledRun{text: cl.text, style: cl.style})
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
			// Skip leading spaces immediately after an automatic line wrap.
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
		// Single word exceeds line width: split across grapheme clusters.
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

// wrapStyledRunsPreserveSpace wraps styled runs onto visual lines of at most
// firstW / contW cells without dropping or collapsing any whitespace, making
// it lossless for source code blocks and aligned literal text.
func wrapStyledRunsPreserveSpace(runs []styledRun, firstW, contW int) [][]styledRun {
	if firstW < 1 {
		firstW = 1
	}
	if contW < 1 {
		contW = 1
	}
	var lines [][]styledRun
	var cur []styledRun
	curW := 0
	limit := firstW

	appendText := func(s string, gw int, st tcell.Style) {
		if n := len(cur); n > 0 && cur[n-1].style == st {
			cur[n-1].text += s
		} else {
			cur = append(cur, styledRun{text: s, style: st})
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
		if run.text == "" {
			continue
		}
		norm := expandTabs(strings.ReplaceAll(run.text, "\r\n", "\n"), 2)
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
			appendText(s, gw, run.style)
		}
	}
	lines = append(lines, cur)
	return lines
}

type composerClusterPos struct {
	startRune int
	endRune   int
	colStart  int
	width     int
}

type composerVisualLine struct {
	text      string
	startRune int
	endRune   int // rune offset of end of this visual line (before any trailing '\n')
	clusters  []composerClusterPos
}

// wrapComposerLines wraps composer input on word boundaries while computing
// the exact visual (curRow, curCol) for the rune cursor in a single pass.
func wrapComposerLines(input []rune, cursor int, width int) (lines []string, curRow, curCol int) {
	vlines, curRow, curCol := wrapComposerVisualLines(input, cursor, width)
	lines = make([]string, len(vlines))
	for i, vl := range vlines {
		lines[i] = vl.text
	}
	return lines, curRow, curCol
}

func wrapComposerVisualLines(input []rune, cursor int, width int) (vlines []composerVisualLine, curRow, curCol int) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(input) {
		cursor = len(input)
	}
	if width < 1 {
		width = 1
	}

	type runeCluster struct {
		text      string
		width     int
		startRune int
		endRune   int
		space     bool
		newline   bool
	}
	var clusters []runeCluster
	raw := string(input)
	g := uniseg.NewGraphemes(raw)
	runeIdx := 0
	for g.Next() {
		gs := g.Str()
		rc := len([]rune(gs))
		if gs == "\n" || gs == "\r\n" {
			clusters = append(clusters, runeCluster{startRune: runeIdx, endRune: runeIdx + rc, newline: true})
			runeIdx += rc
			continue
		}
		disp := gs
		if disp == "\t" {
			disp = "  "
		}
		gw := max(1, displayWidth(disp))
		clusters = append(clusters, runeCluster{
			text:      disp,
			width:     gw,
			startRune: runeIdx,
			endRune:   runeIdx + rc,
			space:     isSpaceGrapheme(gs),
		})
		runeIdx += rc
	}

	// Group non-space Latin clusters into word tokens so words wrap cleanly
	// without losing any rune offsets (including trailing spaces).
	type compToken struct {
		clusters []runeCluster
		width    int
		space    bool
		newline  bool
	}
	var tokens []compToken
	var word []runeCluster
	wordW := 0
	flushWord := func() {
		if len(word) > 0 {
			tokens = append(tokens, compToken{clusters: word, width: wordW})
			word = nil
			wordW = 0
		}
	}
	for _, cl := range clusters {
		if cl.newline {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, newline: true})
			continue
		}
		if cl.space {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, width: cl.width, space: true})
			continue
		}
		if cl.width >= 2 {
			flushWord()
			tokens = append(tokens, compToken{clusters: []runeCluster{cl}, width: cl.width})
			continue
		}
		word = append(word, cl)
		wordW += cl.width
	}
	flushWord()

	var curLine strings.Builder
	var curClusters []composerClusterPos
	curStartRune := 0
	curEndRune := 0
	curW := 0
	row := 0
	foundCursor := false
	matchCluster := func(cl runeCluster) {
		if !foundCursor && cursor >= cl.startRune && cursor < cl.endRune {
			curRow = row
			curCol = curW
			foundCursor = true
		}
	}
	commitLine := func(nextStartRune int) {
		vlines = append(vlines, composerVisualLine{
			text:      curLine.String(),
			startRune: curStartRune,
			endRune:   curEndRune,
			clusters:  curClusters,
		})
		curLine.Reset()
		curClusters = nil
		curStartRune = nextStartRune
		curEndRune = nextStartRune
		curW = 0
		row++
	}

	for _, tok := range tokens {
		if tok.newline {
			cl := tok.clusters[0]
			matchCluster(cl)
			curEndRune = cl.startRune
			commitLine(cl.endRune)
			continue
		}
		if !tok.space && curW > 0 && curW+tok.width > width {
			commitLine(tok.clusters[0].startRune)
		}
		for _, cl := range tok.clusters {
			if curW > 0 && curW+cl.width > width {
				commitLine(cl.startRune)
			}
			matchCluster(cl)
			curClusters = append(curClusters, composerClusterPos{
				startRune: cl.startRune,
				endRune:   cl.endRune,
				colStart:  curW,
				width:     cl.width,
			})
			curLine.WriteString(cl.text)
			curEndRune = cl.endRune
			curW += cl.width
		}
	}
	vlines = append(vlines, composerVisualLine{
		text:      curLine.String(),
		startRune: curStartRune,
		endRune:   curEndRune,
		clusters:  curClusters,
	})
	if !foundCursor {
		curRow = row
		curCol = curW
	}
	return vlines, curRow, min(width, curCol)
}

// prevGraphemeBoundary returns the rune index of the grapheme cluster start
// immediately preceding cursor in runes.
func prevGraphemeBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	prev := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next >= cursor {
			return pos
		}
		prev = next
		pos = next
	}
	return prev
}

// nextGraphemeBoundary returns the rune index of the grapheme cluster end
// immediately following cursor in runes.
func nextGraphemeBoundary(runes []rune, cursor int) int {
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(runes) {
		return len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next > cursor {
			return next
		}
		pos = next
	}
	return len(runes)
}

// snapGraphemeBoundary snaps cursor to the start of the grapheme cluster
// containing it (or len(runes) if at/past the end).
func snapGraphemeBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor >= len(runes) {
		return len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if cursor < next {
			return pos
		}
		pos = next
	}
	return len(runes)
}

func spinnerGlyph(frame int, ascii bool) string {
	if ascii {
		frames := []string{"-", "\\", "|", "/"}
		return frames[frame%len(frames)]
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	return frames[frame%len(frames)]
}

func tiledBody(r core.Rect) core.Rect {
	return core.Rect{X: r.X + 1, Y: r.Y + 1, W: max(0, r.W-2), H: max(0, r.H-1)}
}
