package kit

import (
	"strconv"
	"unicode"
	"unicode/utf8"

	"dodo/internal/core/layout"
	"dodo/internal/syntax"
	"dodo/internal/term/color"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// DiffHunkAction is attached to HitTarget.Data on inline hunk action buttons
// and hunk header rows when DiffView.ShowHunkActions is enabled.
type DiffHunkAction struct {
	DiffViewID string
	HunkIndex  int
	Action     string // "accept_hunk" | "reject_hunk" | "stage_hunk" | "unstage_hunk" | "select_hunk"
}

// DiffHunkButtonSpec defines one clickable button rendered on hunk headers when
// DiffView.ShowHunkActions is enabled.
type DiffHunkButtonSpec struct {
	Label  string
	Action string
	Tone   BadgeTone
}

// ToggleWrap toggles soft line wrapping in Unified diff mode and returns the new state.
func (dv *DiffView) ToggleWrap() bool {
	if dv == nil {
		return false
	}
	dv.WrapLines = !dv.WrapLines
	if dv.WrapLines {
		dv.ScrollX = 0
	}
	dv.clampScroll(dv.effectiveViewH())
	return dv.WrapLines
}

// SelectHunk activates 0-based hunkIdx and scrolls it into view.
func (dv *DiffView) SelectHunk(hunkIdx int) bool {
	if dv == nil {
		return false
	}
	hunks := dv.activeHunks()
	if hunkIdx < 0 || hunkIdx >= len(hunks) {
		return false
	}
	dv.currentHunk = hunkIdx
	dv.ScrollY = dv.visualRowForUnifiedLine(hunks[hunkIdx])
	dv.clampScroll(dv.effectiveViewH())
	return true
}

// CurrentHunkLine returns the 1-based new-file starting line number of the active
// hunk (or old-file line if deleted), or 1 when unavailable.
func (dv *DiffView) CurrentHunkLine() int {
	if dv == nil || len(dv.unifiedHunks) == 0 {
		return 1
	}
	hIdx := dv.CurrentHunk()
	if hIdx < 0 || hIdx >= len(dv.unifiedHunks) {
		hIdx = 0
	}
	rowIdx := dv.unifiedHunks[hIdx]
	if rowIdx >= 0 && rowIdx < len(dv.unified) {
		if oldStart, newStart, ok := parseHunkHeader(dv.unified[rowIdx].Text); ok {
			if newStart > 0 {
				return newStart
			}
			if oldStart > 0 {
				return oldStart
			}
		}
	}
	return 1
}

// computeIntralineDiffs annotates paired deletion/addition lines with exact
// changed byte intervals [ChangedStart, ChangedEnd) for word/intraline emphasis.
func computeIntralineDiffs(lines []DiffLine) {
	i := 0
	for i < len(lines) {
		if lines[i].Kind != DiffLineDel {
			i++
			continue
		}
		delStart := i
		for i < len(lines) && lines[i].Kind == DiffLineDel {
			i++
		}
		addStart := i
		for i < len(lines) && lines[i].Kind == DiffLineAdd {
			i++
		}
		nPairs := min(addStart-delStart, i-addStart)
		for k := 0; k < nPairs; k++ {
			a := &lines[delStart+k]
			b := &lines[addStart+k]
			if a.Text == b.Text || a.Text == "" || b.Text == "" {
				continue
			}
			aSpans, bSpans, ok := computeWordDiffSpans(a.Text, b.Text)
			if ok && (len(aSpans) > 0 || len(bSpans) > 0) {
				a.ChangedSpans = aSpans
				b.ChangedSpans = bSpans
				if len(aSpans) > 0 {
					a.ChangedStart, a.ChangedEnd = aSpans[0][0], aSpans[len(aSpans)-1][1]
				}
				if len(bSpans) > 0 {
					b.ChangedStart, b.ChangedEnd = bSpans[0][0], bSpans[len(bSpans)-1][1]
				}
				continue
			}
			ds, de, as, ae := commonPrefixSuffixDiff(a.Text, b.Text)
			// Only highlight intraline spans when the paired lines share meaningful context.
			commonLen := ds + (len(a.Text) - de)
			maxLen := max(len(a.Text), len(b.Text))
			if maxLen > 0 && commonLen*4 >= maxLen {
				a.ChangedStart, a.ChangedEnd = ds, de
				b.ChangedStart, b.ChangedEnd = as, ae
				if de > ds {
					a.ChangedSpans = [][2]int{{ds, de}}
				}
				if ae > as {
					b.ChangedSpans = [][2]int{{as, ae}}
				}
			}
		}
	}
}

func commonPrefixSuffixDiff(a, b string) (aStart, aEnd, bStart, bEnd int) {
	// Advance by full UTF-8 runes from the front.
	p := 0
	for p < len(a) && p < len(b) {
		ra, sa := utf8.DecodeRuneInString(a[p:])
		rb, sb := utf8.DecodeRuneInString(b[p:])
		if ra != rb || sa != sb {
			break
		}
		p += sa
	}
	// Walk backwards by full UTF-8 runes from the end without overlapping prefix.
	aEnd = len(a)
	bEnd = len(b)
	for aEnd > p && bEnd > p {
		ra, sa := utf8.DecodeLastRuneInString(a[p:aEnd])
		rb, sb := utf8.DecodeLastRuneInString(b[p:bEnd])
		if ra != rb || sa != sb {
			break
		}
		aEnd -= sa
		bEnd -= sb
	}
	return p, aEnd, p, bEnd
}

type wordTok struct {
	start int
	end   int
	text  string
}

func tokenizeWordDiff(s string) []wordTok {
	var toks []wordTok
	i := 0
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		start := i
		switch {
		case unicode.IsSpace(r):
			for i < len(s) {
				nr, nsz := utf8.DecodeRuneInString(s[i:])
				if !unicode.IsSpace(nr) {
					break
				}
				i += nsz
			}
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			for i < len(s) {
				nr, nsz := utf8.DecodeRuneInString(s[i:])
				if !unicode.IsLetter(nr) && !unicode.IsDigit(nr) && nr != '_' {
					break
				}
				i += nsz
			}
		default:
			i += sz
		}
		toks = append(toks, wordTok{start: start, end: i, text: s[start:i]})
	}
	return toks
}

func computeWordDiffSpans(a, b string) (aSpans, bSpans [][2]int, ok bool) {
	ta := tokenizeWordDiff(a)
	tb := tokenizeWordDiff(b)
	n, m := len(ta), len(tb)
	if n == 0 || m == 0 || n*m > 6400 {
		return nil, nil, false
	}
	// Strip shared prefix/suffix tokens to keep DP tiny.
	pref := 0
	for pref < n && pref < m && ta[pref].text == tb[pref].text {
		pref++
	}
	suff := 0
	for suff < n-pref && suff < m-pref && ta[n-1-suff].text == tb[m-1-suff].text {
		suff++
	}
	ma := ta[pref : n-suff]
	mb := tb[pref : m-suff]
	la, lb := len(ma), len(mb)
	if la == 0 && lb == 0 {
		return nil, nil, false
	}

	dp := make([]int, (la+1)*(lb+1))
	stride := lb + 1
	for i := la - 1; i >= 0; i-- {
		for j := lb - 1; j >= 0; j-- {
			if ma[i].text == mb[j].text {
				dp[i*stride+j] = dp[(i+1)*stride+(j+1)] + 1
			} else if dp[(i+1)*stride+j] >= dp[i*stride+(j+1)] {
				dp[i*stride+j] = dp[(i+1)*stride+j]
			} else {
				dp[i*stride+j] = dp[i*stride+(j+1)]
			}
		}
	}
	matchedBytes := 0
	for k := 0; k < pref; k++ {
		matchedBytes += ta[k].end - ta[k].start
	}
	for k := 0; k < suff; k++ {
		matchedBytes += ta[n-1-k].end - ta[n-1-k].start
	}
	appendSpan := func(dst [][2]int, st, en int) [][2]int {
		if en <= st {
			return dst
		}
		if len(dst) > 0 && dst[len(dst)-1][1] == st {
			dst[len(dst)-1][1] = en
			return dst
		}
		return append(dst, [2]int{st, en})
	}
	i, j := 0, 0
	for i < la || j < lb {
		if i < la && j < lb && ma[i].text == mb[j].text {
			matchedBytes += ma[i].end - ma[i].start
			i++
			j++
		} else if i < la && (j >= lb || dp[(i+1)*stride+j] >= dp[i*stride+(j+1)]) {
			aSpans = appendSpan(aSpans, ma[i].start, ma[i].end)
			i++
		} else {
			bSpans = appendSpan(bSpans, mb[j].start, mb[j].end)
			j++
		}
	}
	maxLen := max(len(a), len(b))
	if maxLen > 0 && matchedBytes*4 < maxLen {
		return nil, nil, false
	}
	return aSpans, bSpans, true
}

func diffWordBG(kind DiffLineKind, th theme.Theme) tcell.Color {
	if th.NoColor {
		return tcell.ColorDefault
	}
	switch kind {
	case DiffLineAdd:
		bg := th.DiffAddWordBG
		if !bg.Valid() || bg == tcell.ColorDefault {
			bg = color.MixOKLab(th.DiffAddBG, th.Success, 0.30)
		}
		return bg
	case DiffLineDel:
		bg := th.DiffDelWordBG
		if !bg.Valid() || bg == tcell.ColorDefault {
			bg = color.MixOKLab(th.DiffDelBG, th.Error, 0.30)
		}
		return bg
	default:
		return tcell.ColorDefault
	}
}

func diffStrongStyle(kind DiffLineKind, th theme.Theme) tcell.Style {
	if th.NoColor {
		switch kind {
		case DiffLineAdd:
			return tcell.StyleDefault.Reverse(true).Bold(true)
		case DiffLineDel:
			return tcell.StyleDefault.Reverse(true).Dim(true)
		default:
			return tcell.StyleDefault
		}
	}
	switch kind {
	case DiffLineAdd:
		bg := th.DiffAddWordBG
		if !bg.Valid() || bg == tcell.ColorDefault {
			bg = color.MixOKLab(th.DiffAddBG, th.Success, 0.30)
		}
		fg := color.EnsureContrastOKLab(th.TextPrimary, bg, 4.5)
		return tcell.StyleDefault.Foreground(fg).Background(bg).Bold(true)
	case DiffLineDel:
		bg := th.DiffDelWordBG
		if !bg.Valid() || bg == tcell.ColorDefault {
			bg = color.MixOKLab(th.DiffDelBG, th.Error, 0.30)
		}
		fg := color.EnsureContrastOKLab(th.TextPrimary, bg, 4.5)
		return tcell.StyleDefault.Foreground(fg).Background(bg).Bold(true)
	default:
		return th.BaseStyle()
	}
}

func (dv *DiffView) hunkIndexAtRow(rowIdx int) int {
	hunks := dv.activeHunks()
	for i, r := range hunks {
		if r == rowIdx {
			return i
		}
	}
	return -1
}

func (dv *DiffView) renderHunkHeader(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	rowIdx int,
	text string,
	matches []lineSearchSpan,
	th theme.Theme,
) {
	hunkIdx := dv.hunkIndexAtRow(rowIdx)
	active := hunkIdx >= 0 && hunkIdx == dv.CurrentHunk()

	st := th.DiffHunkStyle()
	if active && dv.ShowHunkActions {
		st = tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent).Bold(true)
	}
	c.Fill(rect, ' ', st)

	rightEdge := rect.X + rect.W
	if dv.ShowHunkActions && hunkIdx >= 0 && rect.W >= 26 {
		drawActBtn := func(label, action string, tone ToneAlias) {
			w := MeasureButton(label)
			if rightEdge-w-1 <= rect.X+8 {
				return
			}
			bx := rightEdge - w
			btnRect := layout.Rect{X: bx, Y: rect.Y, W: w, H: 1}
			hovered := dv.HasHover && btnRect.Contains(dv.HoverX, dv.HoverY)
			DrawButton(c, hm, bx, rect.Y, w, ButtonSpec{
				ID:      dv.ID + ":hunk:" + action + ":" + strconv.Itoa(hunkIdx),
				Label:   label,
				Tone:    tone,
				Hovered: hovered,
				ZIndex:  dv.ZIndex + 2,
				Data:    DiffHunkAction{DiffViewID: dv.ID, HunkIndex: hunkIdx, Action: action},
			}, th)
			rightEdge = bx - 1
		}
		if len(dv.HunkActionButtons) > 0 {
			for i := len(dv.HunkActionButtons) - 1; i >= 0; i-- {
				b := dv.HunkActionButtons[i]
				drawActBtn(b.Label, b.Action, b.Tone)
			}
		} else {
			drawActBtn("r:Rej", "reject_hunk", ToneError)
			drawActBtn("a:Acc", "accept_hunk", ToneSuccess)
		}
	}

	textX := rect.X
	textW := max(0, rightEdge-rect.X)
	if active && dv.ShowHunkActions && textW >= 2 {
		c.DrawText(textX, rect.Y, 2, "▸ ", st)
		textX += 2
		textW -= 2
	}
	if textW > 0 {
		matchSt := th.BadgeStyle(th.AccentSoft)
		activeMatchSt := th.BadgeStyle(th.Warning)
		drawSyntaxClippedLine(c, textX, rect.Y, textW, dv.ScrollX, text, nil, matches, st, matchSt, activeMatchSt, nil)
	}

	if hm != nil && hunkIdx >= 0 && rightEdge > rect.X {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: rect.X, Y: rect.Y, W: rightEdge - rect.X, H: 1},
			Kind:   render.HitButton,
			ID:     dv.ID + ":hunk:select:" + strconv.Itoa(hunkIdx),
			Index:  hunkIdx,
			Data:   DiffHunkAction{DiffViewID: dv.ID, HunkIndex: hunkIdx, Action: "select_hunk"},
			ZIndex: dv.ZIndex + 1,
		})
	}
}

type ToneAlias = BadgeTone

// drawSyntaxDiffLine extends drawSyntaxClippedLine with optional intraline
// word-diff emphasis (preserving syntax token foreground color over wordBG).
func drawSyntaxDiffLine(
	c *render.Canvas,
	x, y, maxW, scrollX int,
	line string,
	spans []syntax.Span,
	matches []lineSearchSpan,
	chgStart, chgEnd int,
	chgSpans [][2]int,
	baseSt, strongSt tcell.Style,
	wordBG tcell.Color,
	noColor bool,
	matchSt, activeMatchSt tcell.Style,
	tokenStyle func(syntax.TokenKind) tcell.Style,
) {
	if maxW <= 0 || line == "" {
		return
	}
	if len(chgSpans) == 0 && chgEnd > chgStart {
		chgSpans = [][2]int{{chgStart, chgEnd}}
	}
	if len(chgSpans) == 0 {
		drawSyntaxClippedLine(c, x, y, maxW, scrollX, line, spans, matches, baseSt, matchSt, activeMatchSt, tokenStyle)
		return
	}
	spanIdx := 0
	chgIdx := 0
	matchIdx := 0
	bytePos := 0
	col := 0
	g := uniseg.NewGraphemes(line)

	for g.Next() {
		str := g.Str()
		gw := render.GraphemeWidth(str)
		startByte := bytePos
		bytePos += len(str)
		if gw <= 0 {
			continue
		}
		if col+gw <= scrollX {
			col += gw
			continue
		}
		visCol := col - scrollX
		if visCol >= maxW {
			break
		}

		st := baseSt
		hasToken := false
		for spanIdx < len(spans) && spans[spanIdx].End <= startByte {
			spanIdx++
		}
		if spanIdx < len(spans) && startByte >= spans[spanIdx].Start && startByte < spans[spanIdx].End {
			if tokenStyle != nil {
				st = tokenStyle(spans[spanIdx].Token)
				hasToken = true
			}
		}
		for chgIdx < len(chgSpans) && chgSpans[chgIdx][1] <= startByte {
			chgIdx++
		}
		if chgIdx < len(chgSpans) && startByte >= chgSpans[chgIdx][0] && startByte < chgSpans[chgIdx][1] {
			if !noColor && hasToken && wordBG.Valid() && wordBG != tcell.ColorDefault {
				fg := color.EnsureContrastOKLab(st.GetForeground(), wordBG, 4.5)
				st = st.Foreground(fg).Background(wordBG).Bold(true)
			} else {
				st = strongSt
			}
		}

		for matchIdx < len(matches) && matches[matchIdx].end <= startByte {
			matchIdx++
		}
		if matchIdx < len(matches) && startByte >= matches[matchIdx].start && startByte < matches[matchIdx].end {
			if matches[matchIdx].active {
				st = activeMatchSt
			} else {
				st = matchSt
			}
		}

		if visCol < 0 {
			c.SetCell(x, y, ' ', st)
			col += gw
			continue
		}
		if visCol+gw > maxW {
			c.SetCell(x+visCol, y, ' ', st)
			break
		}
		c.DrawText(x+visCol, y, gw, str, st)
		col += gw
	}
}
