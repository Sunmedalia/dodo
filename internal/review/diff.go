package review

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"dodo/internal/textdiff"
)

const (
	DefaultContextLines = 3
	MaxDiffLines        = textdiff.MaxDiffLines
	MaxDiffBytes        = textdiff.MaxDiffBytes
)

// DiffRow represents one aligned display line inside a hunk (either unchanged context,
// pure removal, pure addition, or a paired old/new modification with word-level spans).
type DiffRow struct {
	OldLine, NewLine   string // without trailing '\n'
	OldNum, NewNum     int    // 1-based line number; 0 means absent
	Removed, Added     bool
	OldSpans, NewSpans []ByteSpan
}

// Hunk describes one contiguous reviewable change block between BaseText and CurrText.
// BaseByteStart..BaseByteEnd and CurrByteStart..CurrByteEnd span ONLY the changed lines
// (never leading/trailing context lines), so Accept/Reject operate cleanly and reversibly.
type Hunk struct {
	ID            string
	BaseStartLine int // 0-based start line of the changed core in BaseText
	BaseLineCount int
	BaseByteStart int
	BaseByteEnd   int
	CurrStartLine int // 0-based start line of the changed core in CurrText
	CurrLineCount int
	CurrByteStart int
	CurrByteEnd   int
	DisplayOldLo  int // 0-based inclusive start including context
	DisplayOldHi  int // 0-based exclusive end including context
	DisplayNewLo  int // 0-based inclusive start including context
	DisplayNewHi  int // 0-based exclusive end including context
	Added         int
	Removed       int
	Rows          []DiffRow
}

// DiffResult holds all hunks computed between oldText and newText.
type DiffResult struct {
	Hunks    []Hunk
	Added    int
	Removed  int
	TooLarge bool
}

type lineOpKind = textdiff.OpKind

const (
	opEqual  = textdiff.OpEqual
	opDelete = textdiff.OpDelete
	opInsert = textdiff.OpInsert
)

type lineOp = textdiff.LineOp

func lineCount(text string) int {
	return textdiff.LineCount(text)
}

// CountChanges returns ComputeDiff's line totals without building display
// rows, word spans, or hunk fingerprints for a write acknowledgement.
func CountChanges(oldText, newText string) (added, removed int) {
	return textdiff.CountChanges(oldText, newText)
}

// ComputeDiff computes exact byte-anchored review hunks transforming oldText into newText
// using linear-space Myers (divide-and-conquer middle-snake) diffing over lines.
func ComputeDiff(oldText, newText string, contextLines int) DiffResult {
	if oldText == newText {
		return DiffResult{}
	}
	if contextLines < 0 {
		contextLines = DefaultContextLines
	}
	if len(oldText) > MaxDiffBytes || len(newText) > MaxDiffBytes {
		return tooLargeFallback(oldText, newText)
	}
	oldLines := splitLinesKeepLF(oldText)
	newLines := splitLinesKeepLF(newText)
	if len(oldLines) > MaxDiffLines || len(newLines) > MaxDiffLines {
		return tooLargeFallback(oldText, newText)
	}

	oldOffs := lineOffsets(oldLines)
	newOffs := lineOffsets(newLines)

	ops := textdiff.DiffLines(oldLines, newLines)

	// Group changed runs that are within 2*contextLines of each other into hunks.
	type changeRange struct {
		opStart, opEnd int // indices into ops spanning first change to last change (exclusive)
	}
	var ranges []changeRange
	i := 0
	for i < len(ops) {
		if ops[i].Kind == opEqual {
			i++
			continue
		}
		start := i
		for i < len(ops) && ops[i].Kind != opEqual {
			i++
		}
		end := i
		if len(ranges) > 0 {
			prev := &ranges[len(ranges)-1]
			gap := start - prev.opEnd
			if gap <= contextLines*2 {
				prev.opEnd = end
				continue
			}
		}
		ranges = append(ranges, changeRange{opStart: start, opEnd: end})
	}

	res := DiffResult{Hunks: make([]Hunk, 0, len(ranges))}
	for _, rg := range ranges {
		coreOps := ops[rg.opStart:rg.opEnd]
		baseStart, baseEnd := -1, -1
		currStart, currEnd := -1, -1
		for _, op := range coreOps {
			switch op.Kind {
			case opEqual:
				if baseStart < 0 {
					baseStart = op.OldIdx
				}
				baseEnd = op.OldIdx + 1
				if currStart < 0 {
					currStart = op.NewIdx
				}
				currEnd = op.NewIdx + 1
			case opDelete:
				if baseStart < 0 {
					baseStart = op.OldIdx
				}
				baseEnd = op.OldIdx + 1
			case opInsert:
				if currStart < 0 {
					currStart = op.NewIdx
				}
				currEnd = op.NewIdx + 1
			}
		}
		// Anchor pure insertion / pure deletion to the exact preceding line index.
		if baseStart < 0 {
			baseStart = anchorOldIndex(ops, rg.opStart, len(oldLines))
			baseEnd = baseStart
		}
		if currStart < 0 {
			currStart = anchorNewIndex(ops, rg.opStart, len(newLines))
			currEnd = currStart
		}

		ctxBeforeStart := max(0, rg.opStart-contextLines)
		// Do not include non-equal ops from an earlier range (impossible due to merge rule,
		// but clamp defensively).
		for ctxBeforeStart < rg.opStart && ops[ctxBeforeStart].Kind != opEqual {
			ctxBeforeStart++
		}
		ctxAfterEnd := min(len(ops), rg.opEnd+contextLines)
		for k := rg.opEnd; k < ctxAfterEnd; k++ {
			if ops[k].Kind != opEqual {
				ctxAfterEnd = k
				break
			}
		}

		displayOps := ops[ctxBeforeStart:ctxAfterEnd]
		rows, added, removed := buildDiffRows(displayOps, oldLines, newLines)

		dispOldLo := baseStart
		dispOldHi := baseEnd
		dispNewLo := currStart
		dispNewHi := currEnd
		for _, op := range displayOps {
			if op.Kind == opEqual || op.Kind == opDelete {
				if op.OldIdx < dispOldLo {
					dispOldLo = op.OldIdx
				}
				if op.OldIdx+1 > dispOldHi {
					dispOldHi = op.OldIdx + 1
				}
			}
			if op.Kind == opEqual || op.Kind == opInsert {
				if op.NewIdx < dispNewLo {
					dispNewLo = op.NewIdx
				}
				if op.NewIdx+1 > dispNewHi {
					dispNewHi = op.NewIdx + 1
				}
			}
		}

		bStart, bEnd := oldOffs[baseStart], oldOffs[baseEnd]
		cStart, cEnd := newOffs[currStart], newOffs[currEnd]
		h := Hunk{
			ID:            hunkFingerprint(oldText[bStart:bEnd], newText[cStart:cEnd], baseStart, currStart),
			BaseStartLine: baseStart,
			BaseLineCount: baseEnd - baseStart,
			BaseByteStart: bStart,
			BaseByteEnd:   bEnd,
			CurrStartLine: currStart,
			CurrLineCount: currEnd - currStart,
			CurrByteStart: cStart,
			CurrByteEnd:   cEnd,
			DisplayOldLo:  dispOldLo,
			DisplayOldHi:  dispOldHi,
			DisplayNewLo:  dispNewLo,
			DisplayNewHi:  dispNewHi,
			Added:         added,
			Removed:       removed,
			Rows:          rows,
		}
		res.Hunks = append(res.Hunks, h)
		res.Added += added
		res.Removed += removed
	}
	return res
}

func tooLargeFallback(oldText, newText string) DiffResult {
	oldLines, newLines := lineCount(oldText), lineCount(newText)
	h := Hunk{
		ID:            hunkFingerprint(fmt.Sprintf("%d", len(oldText)), fmt.Sprintf("%d", len(newText)), 0, 0),
		BaseStartLine: 0,
		BaseLineCount: oldLines,
		BaseByteStart: 0,
		BaseByteEnd:   len(oldText),
		CurrStartLine: 0,
		CurrLineCount: newLines,
		CurrByteStart: 0,
		CurrByteEnd:   len(newText),
		Added:         newLines,
		Removed:       oldLines,
		Rows: []DiffRow{{
			OldLine: fmt.Sprintf("Large file diff truncated (%d lines / %d bytes)", oldLines, len(oldText)),
			NewLine: fmt.Sprintf("Large file diff truncated (%d lines / %d bytes)", newLines, len(newText)),
			Removed: true,
			Added:   true,
		}},
	}
	return DiffResult{
		Hunks:    []Hunk{h},
		Added:    newLines,
		Removed:  oldLines,
		TooLarge: true,
	}
}

func buildDiffRows(ops []lineOp, oldLines, newLines []string) ([]DiffRow, int, int) {
	var rows []DiffRow
	var delBuf []int
	var insBuf []int
	added, removed := 0, 0

	flush := func() {
		if len(delBuf) == 0 && len(insBuf) == 0 {
			return
		}
		n := max(len(delBuf), len(insBuf))
		for i := 0; i < n; i++ {
			var r DiffRow
			if i < len(delBuf) {
				idx := delBuf[i]
				r.OldLine = trimLineLF(oldLines[idx])
				r.OldNum = idx + 1
				r.Removed = true
				removed++
			}
			if i < len(insBuf) {
				idx := insBuf[i]
				r.NewLine = trimLineLF(newLines[idx])
				r.NewNum = idx + 1
				r.Added = true
				added++
			}
			if r.Removed && r.Added {
				r.OldSpans, r.NewSpans = ComputeWordDiffSpans(r.OldLine, r.NewLine)
			}
			rows = append(rows, r)
		}
		delBuf = delBuf[:0]
		insBuf = insBuf[:0]
	}

	for _, op := range ops {
		switch op.Kind {
		case opEqual:
			flush()
			line := trimLineLF(newLines[op.NewIdx])
			rows = append(rows, DiffRow{
				OldLine: line,
				NewLine: line,
				OldNum:  op.OldIdx + 1,
				NewNum:  op.NewIdx + 1,
			})
		case opDelete:
			delBuf = append(delBuf, op.OldIdx)
		case opInsert:
			insBuf = append(insBuf, op.NewIdx)
		}
	}
	flush()
	return rows, added, removed
}

func anchorOldIndex(ops []lineOp, pos int, oldLen int) int {
	for i := pos - 1; i >= 0; i-- {
		if ops[i].Kind == opEqual || ops[i].Kind == opDelete {
			return ops[i].OldIdx + 1
		}
	}
	for i := pos; i < len(ops); i++ {
		if ops[i].Kind == opEqual || ops[i].Kind == opDelete {
			return ops[i].OldIdx
		}
	}
	return oldLen
}

func anchorNewIndex(ops []lineOp, pos int, newLen int) int {
	for i := pos - 1; i >= 0; i-- {
		if ops[i].Kind == opEqual || ops[i].Kind == opInsert {
			return ops[i].NewIdx + 1
		}
	}
	for i := pos; i < len(ops); i++ {
		if ops[i].Kind == opEqual || ops[i].Kind == opInsert {
			return ops[i].NewIdx
		}
	}
	return newLen
}

func splitLinesKeepLF(s string) []string {
	return textdiff.SplitLinesKeepLF(s)
}

func lineOffsets(lines []string) []int {
	offs := make([]int, len(lines)+1)
	for i, l := range lines {
		offs[i+1] = offs[i] + len(l)
	}
	return offs
}

func trimLineLF(s string) string {
	s = strings.TrimSuffix(s, "\n")
	return strings.TrimSuffix(s, "\r")
}

func hunkFingerprint(oldSlice, newSlice string, oldLine, newLine int) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d:%d\x00%s\x00%s", oldLine, newLine, oldSlice, newSlice)
	return hex.EncodeToString(h.Sum(nil))[:12]
}
