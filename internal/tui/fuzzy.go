package tui

import (
	tuifuzzy "dodo/internal/tui/fuzzy"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

type fuzzyResult struct {
	matched bool
	score   int
	indices []int
}

func fromFuzzyResult(r tuifuzzy.Result) fuzzyResult {
	return fuzzyResult{matched: r.Matched, score: r.Score, indices: r.Indices}
}

func fuzzyScore(query, target string, isPath bool) fuzzyResult {
	return fromFuzzyResult(tuifuzzy.Score(query, target, isPath))
}

type fuzzyQuery struct {
	q *tuifuzzy.Query
}

func prepareFuzzyQuery(query string) *fuzzyQuery {
	return &fuzzyQuery{q: tuifuzzy.Prepare(query)}
}

func (q *fuzzyQuery) possible(fields ...string) bool {
	return q.q.Possible(fields...)
}

func (q *fuzzyQuery) score(target string, isPath bool) fuzzyResult {
	return fromFuzzyResult(q.q.Score(target, isPath))
}

// putHighlighted renders text at (x, y) within maxW columns, highlighting rune
// positions listed in matchIndices (sorted ascending) with hiSt while truncating
// overflow cleanly with an ellipsis.
func (a *App) putHighlighted(x, y, maxW int, text string, matchIndices []int, baseSt, hiSt tcell.Style) int {
	if a.screen == nil || maxW <= 0 || text == "" {
		return 0
	}
	if len(matchIndices) == 0 {
		return a.put(x, y, maxW, fitLabel(text, maxW), baseSt)
	}
	ell := "…"
	if a.ascii {
		ell = "."
	}
	needTrunc := displayWidth(text) > maxW
	limitW := maxW
	if needTrunc {
		limitW = max(0, maxW-displayWidth(ell))
	}

	pos := 0
	runePos := 0
	mi := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		gr := g.Str()
		gw := max(1, g.Width())
		if pos+gw > limitW {
			break
		}
		grRunes := len([]rune(gr))
		hit := false
		for mi < len(matchIndices) && matchIndices[mi] < runePos {
			mi++
		}
		if mi < len(matchIndices) && matchIndices[mi] >= runePos && matchIndices[mi] < runePos+grRunes {
			hit = true
		}
		st := baseSt
		if hit {
			st = hiSt
		}
		a.screen.Put(x+pos, y, gr, st)
		pos += gw
		runePos += grRunes
	}
	if needTrunc && pos < maxW {
		a.screen.Put(x+pos, y, ell, baseSt)
		pos += displayWidth(ell)
	}
	return pos
}
