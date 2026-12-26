package fuzzy

import (
	"sort"
	"strings"
	"unicode"
)

// Result holds the outcome of matching a query against a candidate string.
type Result struct {
	Matched bool
	Score   int
	Indices []int // sorted unique matched rune indices within target
}

// Score performs Helix/fzf-style multi-token subsequence matching on target.
func Score(query, target string, isPath bool) Result {
	return Prepare(query).Score(target, isPath)
}

type token struct{ raw, lower []rune }

// Query is local to a single filtering pass and reuses DP workspace across
// candidates while returning independent highlight indices.
type Query struct {
	tokens  []token
	storage []int
	rows    [][]int
}

// Prepare parses query whitespace-separated tokens once for repeated matching.
func Prepare(query string) *Query {
	fields := strings.Fields(query)
	tokens := make([]token, len(fields))
	for i, field := range fields {
		tokens[i] = token{[]rune(field), []rune(strings.ToLower(field))}
	}
	return &Query{tokens: tokens}
}

// Possible rejects a missing subsequence before allocating rune buffers.
func (q *Query) Possible(fields ...string) bool {
	for _, tok := range q.tokens {
		pos := 0
		for _, field := range fields {
			for _, r := range field {
				if unicode.ToLower(r) == tok.lower[pos] {
					pos++
					if pos == len(tok.lower) {
						break
					}
				}
			}
			if pos == len(tok.lower) {
				break
			}
		}
		if pos < len(tok.lower) {
			return false
		}
	}
	return true
}

// Score evaluates all query tokens against target.
func (q *Query) Score(target string, isPath bool) Result {
	tokens := q.tokens
	if len(tokens) == 0 {
		return Result{Matched: true}
	}
	tRunes := []rune(target)
	if len(tRunes) == 0 {
		return Result{}
	}
	tLower := make([]rune, len(tRunes))
	for i, r := range tRunes {
		tLower[i] = unicode.ToLower(r)
	}

	baseStart := 0
	if isPath {
		for i := len(tRunes) - 1; i >= 0; i-- {
			if tRunes[i] == '/' || tRunes[i] == '\\' {
				baseStart = i + 1
				break
			}
		}
	}

	totalScore := 0
	var allIdx []int
	seenIdx := map[int]bool{}

	for _, tok := range tokens {
		res := q.matchToken(tok.raw, tok.lower, tRunes, tLower, baseStart, isPath)
		if !res.Matched {
			return Result{}
		}
		if len(tokens) == 1 {
			res.Score -= min(40, len(tRunes)/3)
			return res
		}
		totalScore += res.Score
		for _, idx := range res.Indices {
			if !seenIdx[idx] {
				seenIdx[idx] = true
				allIdx = append(allIdx, idx)
			}
		}
	}
	sort.Ints(allIdx)

	totalScore -= min(40, len(tRunes)/3)
	return Result{
		Matched: true,
		Score:   totalScore,
		Indices: allIdx,
	}
}

func isBoundary(tRunes []rune, i int) bool {
	if i <= 0 {
		return true
	}
	prev := tRunes[i-1]
	switch prev {
	case '/', '\\', '_', '-', '.', ' ', ':':
		return true
	}
	if unicode.IsLower(prev) && unicode.IsUpper(tRunes[i]) {
		return true
	}
	return false
}

func (q *Query) matchToken(qRunes, qLower, tRunes, tLower []rune, baseStart int, isPath bool) Result {
	qn, tn := len(qLower), len(tLower)
	if qn == 0 {
		return Result{Matched: true}
	}
	if qn > tn {
		return Result{}
	}

	qi := 0
	for ti := 0; ti < tn && qi < qn; ti++ {
		if tLower[ti] == qLower[qi] {
			qi++
		}
	}
	if qi < qn {
		return Result{}
	}

	const maxDP = 256
	if qn*tn <= maxDP*32 && tn <= maxDP {
		return q.matchTokenDP(qRunes, qLower, tRunes, tLower, baseStart, isPath)
	}

	indices := make([]int, 0, qn)
	score := 0
	prev := -2
	streak := 0
	qi = 0
	for ti := 0; ti < tn && qi < qn; ti++ {
		if tLower[ti] == qLower[qi] {
			indices = append(indices, ti)
			score += 10
			if tRunes[ti] == qRunes[qi] {
				score += 2
			}
			if isBoundary(tRunes, ti) {
				score += 16
			}
			if isPath && ti >= baseStart {
				score += 10
			}
			if ti == prev+1 {
				streak++
				score += 12 + 4*min(streak, 4)
			} else {
				streak = 0
			}
			prev = ti
			qi++
		}
	}
	return Result{Matched: true, Score: score, Indices: indices}
}

func (q *Query) matchTokenDP(qRunes, qLower, tRunes, tLower []rune, baseStart int, isPath bool) Result {
	qn, tn := len(qLower), len(tLower)
	const negInf = -1 << 28

	if cap(q.rows) < 4*qn {
		q.rows = make([][]int, 4*qn)
	}
	matchScore, bestUpTo := q.rows[:qn], q.rows[qn:2*qn]
	bestPos, prevIdx := q.rows[2*qn:3*qn], q.rows[3*qn:4*qn]
	if len(q.storage) < 4*qn*tn {
		q.storage = make([]int, 4*qn*tn)
	}
	for i := 0; i < qn; i++ {
		row := q.storage[i*4*tn:]
		matchScore[i], bestUpTo[i] = row[:tn], row[tn:2*tn]
		bestPos[i], prevIdx[i] = row[2*tn:3*tn], row[3*tn:4*tn]
		for j := 0; j < tn; j++ {
			matchScore[i][j] = negInf
			bestUpTo[i][j] = negInf
			bestPos[i][j] = -1
			prevIdx[i][j] = -1
		}
	}

	charBonus := func(i, j int) int {
		b := 10
		if tRunes[j] == qRunes[i] {
			b += 2
		}
		if isBoundary(tRunes, j) {
			b += 16
		}
		if isPath && j >= baseStart {
			b += 10
		}
		return b
	}

	for j := 0; j < tn; j++ {
		if tLower[j] == qLower[0] {
			s := charBonus(0, j)
			if j == 0 {
				s += 20
			} else if isPath && j == baseStart {
				s += 24
			} else {
				s -= min(12, j)
			}
			matchScore[0][j] = s
		}
		if j == 0 || matchScore[0][j] >= bestUpTo[0][j-1] {
			if matchScore[0][j] > negInf {
				bestUpTo[0][j] = matchScore[0][j]
				bestPos[0][j] = j
			} else if j > 0 {
				bestUpTo[0][j] = bestUpTo[0][j-1]
				bestPos[0][j] = bestPos[0][j-1]
			}
		} else {
			bestUpTo[0][j] = bestUpTo[0][j-1]
			bestPos[0][j] = bestPos[0][j-1]
		}
	}

	for i := 1; i < qn; i++ {
		for j := i; j < tn; j++ {
			if tLower[j] == qLower[i] {
				cb := charBonus(i, j)
				best := negInf
				from := -1
				if matchScore[i-1][j-1] > negInf {
					cand := matchScore[i-1][j-1] + cb + 28
					if cand > best {
						best = cand
						from = j - 1
					}
				}
				if bestUpTo[i-1][j-1] > negInf {
					prev := bestPos[i-1][j-1]
					gap := j - prev - 1
					cand := bestUpTo[i-1][j-1] + cb - min(12, gap)
					if cand > best {
						best = cand
						from = prev
					}
				}
				matchScore[i][j] = best
				prevIdx[i][j] = from
			}
			if matchScore[i][j] > bestUpTo[i][j-1] {
				bestUpTo[i][j] = matchScore[i][j]
				bestPos[i][j] = j
			} else {
				bestUpTo[i][j] = bestUpTo[i][j-1]
				bestPos[i][j] = bestPos[i][j-1]
			}
		}
	}

	endPos := bestPos[qn-1][tn-1]
	if endPos < 0 || bestUpTo[qn-1][tn-1] <= negInf {
		return Result{}
	}
	indices := make([]int, qn)
	cur := endPos
	for i := qn - 1; i >= 0; i-- {
		indices[i] = cur
		cur = prevIdx[i][cur]
	}

	score := bestUpTo[qn-1][tn-1]
	if qn == tn && indices[0] == 0 && indices[qn-1] == tn-1 {
		score += 80
	} else if indices[0] == 0 && indices[qn-1] == qn-1 {
		score += 35
	} else if isPath && indices[0] == baseStart && indices[qn-1] == baseStart+qn-1 {
		score += 45
	}
	return Result{
		Matched: true,
		Score:   score,
		Indices: indices,
	}
}
