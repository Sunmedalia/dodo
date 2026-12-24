// Package textdiff provides pure-stdlib linear-space Myers line diff primitives
// shared by review, workspace text encoding, and standalone agent hosts without
// pulling workbench review/UI packages into leaf layers.
package textdiff

import "strings"

const (
	MaxDiffLines = 50_000
	MaxDiffBytes = 4 << 20 // 4 MiB
)

// OpKind identifies a single line edit operation in a shortest edit script.
type OpKind uint8

const (
	OpEqual OpKind = iota
	OpDelete
	OpInsert
)

// LineOp represents one edit operation between two line slices.
type LineOp struct {
	Kind   OpKind
	OldIdx int // valid when OpEqual or OpDelete
	NewIdx int // valid when OpEqual or OpInsert
}

// LineHunk identifies one contiguous changed line range between old and new text.
type LineHunk struct {
	BaseStartLine int // 0-based start line in old text
	BaseLineCount int
	CurrStartLine int // 0-based start line in new text
	CurrLineCount int
}

// LineCount returns the number of lines in text.
func LineCount(text string) int {
	n := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// SplitLinesKeepLF splits s into lines while retaining each trailing '\n'.
func SplitLinesKeepLF(s string) []string {
	if s == "" {
		return nil
	}
	out := make([]string, 0, strings.Count(s, "\n")+1)
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// CountChanges returns added and removed line counts without building display
// rows, word spans, or hunk fingerprints.
func CountChanges(oldText, newText string) (added, removed int) {
	if oldText == newText {
		return 0, 0
	}
	oldN, newN := LineCount(oldText), LineCount(newText)
	if oldN == 0 || newN == 0 || oldN > MaxDiffLines || newN > MaxDiffLines || len(oldText) > MaxDiffBytes || len(newText) > MaxDiffBytes {
		return newN, oldN
	}
	// Discard shared bytes only at complete line boundaries.
	start := 0
	for i := 0; i < len(oldText) && i < len(newText) && oldText[i] == newText[i]; i++ {
		if oldText[i] == '\n' {
			start = i + 1
		}
	}
	oldEnd, newEnd := len(oldText), len(newText)
	for i, j := oldEnd-1, newEnd-1; i >= start && j >= start && oldText[i] == newText[j]; i, j = i-1, j-1 {
		if oldText[i] == '\n' {
			oldEnd, newEnd = i+1, j+1
		}
	}
	oldLines := SplitLinesKeepLF(oldText[start:oldEnd])
	newLines := SplitLinesKeepLF(newText[start:newEnd])
	for _, op := range MyersDiff(oldLines, newLines, 0, 0) {
		switch op.Kind {
		case OpInsert:
			added++
		case OpDelete:
			removed++
		}
	}
	return added, removed
}

// ComputeLineHunks returns contiguous zero-context changed line ranges between
// oldText and newText. If either input exceeds MaxDiffBytes or MaxDiffLines,
// tooLarge is true.
func ComputeLineHunks(oldText, newText string) (hunks []LineHunk, tooLarge bool) {
	if oldText == newText {
		return nil, false
	}
	if len(oldText) > MaxDiffBytes || len(newText) > MaxDiffBytes {
		return nil, true
	}
	oldLines := SplitLinesKeepLF(oldText)
	newLines := SplitLinesKeepLF(newText)
	if len(oldLines) > MaxDiffLines || len(newLines) > MaxDiffLines {
		return nil, true
	}
	ops := DiffLines(oldLines, newLines)
	i := 0
	for i < len(ops) {
		if ops[i].Kind == OpEqual {
			i++
			continue
		}
		start := i
		for i < len(ops) && ops[i].Kind != OpEqual {
			i++
		}
		end := i
		baseStart, baseEnd := -1, -1
		currStart, currEnd := -1, -1
		for _, op := range ops[start:end] {
			switch op.Kind {
			case OpDelete:
				if baseStart < 0 {
					baseStart = op.OldIdx
				}
				baseEnd = op.OldIdx + 1
			case OpInsert:
				if currStart < 0 {
					currStart = op.NewIdx
				}
				currEnd = op.NewIdx + 1
			}
		}
		if baseStart < 0 {
			baseStart = anchorOldIndex(ops, start, len(oldLines))
			baseEnd = baseStart
		}
		if currStart < 0 {
			currStart = anchorNewIndex(ops, start, len(newLines))
			currEnd = currStart
		}
		hunks = append(hunks, LineHunk{
			BaseStartLine: baseStart,
			BaseLineCount: baseEnd - baseStart,
			CurrStartLine: currStart,
			CurrLineCount: currEnd - currStart,
		})
	}
	return hunks, false
}

// DiffLines computes a complete shortest edit script between oldLines and
// newLines after trimming shared leading and trailing lines.
func DiffLines(oldLines, newLines []string) []LineOp {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd, newEnd := len(oldLines), len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	ops := make([]LineOp, 0, len(oldLines)+len(newLines))
	for i := 0; i < prefix; i++ {
		ops = append(ops, LineOp{Kind: OpEqual, OldIdx: i, NewIdx: i})
	}
	ops = append(ops, MyersDiff(oldLines[prefix:oldEnd], newLines[prefix:newEnd], prefix, prefix)...)
	for i := 0; i < len(oldLines)-oldEnd; i++ {
		ops = append(ops, LineOp{Kind: OpEqual, OldIdx: oldEnd + i, NewIdx: newEnd + i})
	}
	return ops
}

func anchorOldIndex(ops []LineOp, pos int, oldLen int) int {
	for i := pos - 1; i >= 0; i-- {
		if ops[i].Kind == OpEqual || ops[i].Kind == OpDelete {
			return ops[i].OldIdx + 1
		}
	}
	for i := pos; i < len(ops); i++ {
		if ops[i].Kind == OpEqual || ops[i].Kind == OpDelete {
			return ops[i].OldIdx
		}
	}
	return oldLen
}

func anchorNewIndex(ops []LineOp, pos int, newLen int) int {
	for i := pos - 1; i >= 0; i-- {
		if ops[i].Kind == OpEqual || ops[i].Kind == OpInsert {
			return ops[i].NewIdx + 1
		}
	}
	for i := pos; i < len(ops); i++ {
		if ops[i].Kind == OpEqual || ops[i].Kind == OpInsert {
			return ops[i].NewIdx
		}
	}
	return newLen
}

// MyersDiff computes an exact shortest edit script between a and b in O((N+M)D)
// time and O(N+M) memory via Eugene Myers's linear-space divide-and-conquer algorithm.
func MyersDiff(a, b []string, aOff, bOff int) []LineOp {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	if n == 0 {
		ops := make([]LineOp, m)
		for j := 0; j < m; j++ {
			ops[j] = LineOp{Kind: OpInsert, NewIdx: bOff + j}
		}
		return ops
	}
	if m == 0 {
		ops := make([]LineOp, n)
		for i := 0; i < n; i++ {
			ops[i] = LineOp{Kind: OpDelete, OldIdx: aOff + i}
		}
		return ops
	}

	pre := 0
	for pre < n && pre < m && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < n-pre && suf < m-pre && a[n-1-suf] == b[m-1-suf] {
		suf++
	}
	var out []LineOp
	for i := 0; i < pre; i++ {
		out = append(out, LineOp{Kind: OpEqual, OldIdx: aOff + i, NewIdx: bOff + i})
	}
	na, nb := a[pre:n-suf], b[pre:m-suf]
	if len(na) == 0 {
		for j := 0; j < len(nb); j++ {
			out = append(out, LineOp{Kind: OpInsert, NewIdx: bOff + pre + j})
		}
	} else if len(nb) == 0 {
		for i := 0; i < len(na); i++ {
			out = append(out, LineOp{Kind: OpDelete, OldIdx: aOff + pre + i})
		}
	} else {
		x, y, u, v := findMiddleSnake(na, nb)
		if x > 0 || y > 0 {
			out = append(out, MyersDiff(na[:x], nb[:y], aOff+pre, bOff+pre)...)
		}
		for i := 0; i < u-x; i++ {
			out = append(out, LineOp{Kind: OpEqual, OldIdx: aOff + pre + x + i, NewIdx: bOff + pre + y + i})
		}
		if u < len(na) || v < len(nb) {
			out = append(out, MyersDiff(na[u:], nb[v:], aOff+pre+u, bOff+pre+v)...)
		}
	}
	for i := 0; i < suf; i++ {
		out = append(out, LineOp{Kind: OpEqual, OldIdx: aOff + n - suf + i, NewIdx: bOff + m - suf + i})
	}
	return out
}

func findMiddleSnake(a, b []string) (x, y, u, v int) {
	n, m := len(a), len(b)
	delta := n - m
	odd := (delta & 1) != 0
	maxD := (n + m + 1) / 2
	offset := maxD + 1
	size := 2*offset + 1
	vf := make([]int, size)
	vb := make([]int, size)

	for d := 0; d <= maxD; d++ {
		for k := -d; k <= d; k += 2 {
			var cx int
			if k == -d || (k != d && vf[offset+k-1] < vf[offset+k+1]) {
				cx = vf[offset+k+1]
			} else {
				cx = vf[offset+k-1] + 1
			}
			cy := cx - k
			sx, sy := cx, cy
			for cx < n && cy < m && a[cx] == b[cy] {
				cx++
				cy++
			}
			vf[offset+k] = cx
			if odd && k >= delta-(d-1) && k <= delta+(d-1) {
				bk := delta - k
				if vf[offset+k]+vb[offset+bk] >= n {
					return sx, sy, cx, cy
				}
			}
		}
		for k := -d; k <= d; k += 2 {
			var bx int
			if k == -d || (k != d && vb[offset+k-1] < vb[offset+k+1]) {
				bx = vb[offset+k+1]
			} else {
				bx = vb[offset+k-1] + 1
			}
			by := bx - k
			sbx, sby := bx, by
			for bx < n && by < m && a[n-1-bx] == b[m-1-by] {
				bx++
				by++
			}
			vb[offset+k] = bx
			if !odd && k >= delta-d && k <= delta+d {
				fk := delta - k
				if vf[offset+fk]+vb[offset+k] >= n {
					return n - bx, m - by, n - sbx, m - sby
				}
			}
		}
	}
	return 0, 0, 0, 0
}
