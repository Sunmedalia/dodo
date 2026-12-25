package clientapp

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// CollectSearchMatches scans review hunk headers and diff lines for lowerQ.
func (v *reviewView) CollectSearchMatches(lowerQ string) []SearchMatch {
	v.mu.RLock()
	defer v.mu.RUnlock()
	var out []SearchMatch
	for fi, f := range v.snapshot.Files {
		for hi, h := range f.Hunks {
			exp := v.expandedHunks[reviewExpandKey(f.Path, f.Revision, hi)]
			hdr := fmt.Sprintf("Hunk #%d %s", hi+1, h.Header)
			for _, span := range findLineMatches(hdr, lowerQ) {
				out = append(out, SearchMatch{
					View:    ViewReview,
					FileIdx: fi,
					HunkIdx: hi,
					LineIdx: -1,
					ColByte: span[0],
					LenByte: span[1],
					Text:    hdr,
					Snippet: hdr[span[0] : span[0]+span[1]],
				})
			}
			lineIdx := 0
			scanLines := func(lines []appport.ReviewDiffLine) {
				for _, ln := range lines {
					for _, span := range findLineMatches(ln.Text, lowerQ) {
						out = append(out, SearchMatch{
							View:    ViewReview,
							FileIdx: fi,
							HunkIdx: hi,
							LineIdx: lineIdx,
							ColByte: span[0],
							LenByte: span[1],
							Text:    ln.Text,
							Snippet: ln.Text[span[0] : span[0]+span[1]],
						})
					}
					lineIdx++
				}
			}
			scanLines(exp.Above)
			scanLines(h.Lines)
			scanLines(exp.Below)
		}
	}
	return out
}

// ScrollToMatch selects the matched file/hunk and centers scroll on lineIdx.
func (v *reviewView) ScrollToMatch(fileIdx, hunkIdx, lineIdx int) {
	v.mu.Lock()
	v.selectedFile = fileIdx
	v.selectedHunk = hunkIdx
	if lineIdx < 0 {
		v.scroll = 0
	} else {
		bodyH := v.bodyH
		if bodyH <= 0 {
			bodyH = 12
		}
		v.scroll = max(0, lineIdx-bodyH/2)
	}
	v.mu.Unlock()
}

// ExtractCopyText returns the selected review hunk patch or file diff for clipboard copy.
func (v *reviewView) ExtractCopyText() (string, string) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	fi := v.selectedFile
	if fi < 0 || fi >= len(v.snapshot.Files) {
		return "", ""
	}
	f := v.snapshot.Files[fi]
	hi := v.selectedHunk
	if hi >= 0 && hi < len(f.Hunks) {
		h := f.Hunks[hi]
		exp := v.expandedHunks[reviewExpandKey(f.Path, f.Revision, hi)]
		var b strings.Builder
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n%s\n", f.RelPath, f.RelPath, h.Header)
		writeDiffLines := func(lines []appport.ReviewDiffLine) {
			for _, ln := range lines {
				prefix := " "
				switch ln.Kind {
				case "add":
					prefix = "+"
				case "del":
					prefix = "-"
				}
				b.WriteString(prefix)
				b.WriteString(ln.Text)
				b.WriteByte('\n')
			}
		}
		writeDiffLines(exp.Above)
		writeDiffLines(h.Lines)
		writeDiffLines(exp.Below)
		return strings.TrimRight(b.String(), "\n"), fmt.Sprintf("review hunk %s#%d", f.RelPath, hi+1)
	}
	if f.Diff != "" {
		return f.Diff, "review file " + f.RelPath
	}
	return f.RelPath, "review file " + f.RelPath
}

// Draw renders the review file list and structured hunk diff viewport into r.
func (v *reviewView) Draw(scr tcell.Screen, r Rect, th Theme, search SearchViewOverlay) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.RLock()
	rev := v.snapshot
	selFile := v.selectedFile
	selHunk := v.selectedHunk
	scroll := v.scroll
	var expanded map[string]expandedHunkContext
	if len(v.expandedHunks) > 0 {
		expanded = make(map[string]expandedHunkContext, len(v.expandedHunks))
		for k, val := range v.expandedHunks {
			expanded[k] = expandedHunkContext{
				Above:          append([]appport.ReviewDiffLine(nil), val.Above...),
				Below:          append([]appport.ReviewDiffLine(nil), val.Below...),
				RemainingAbove: val.RemainingAbove,
				RemainingBelow: val.RemainingBelow,
				HasAbove:       val.HasAbove,
				HasBelow:       val.HasBelow,
			}
		}
	}
	v.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	hdr := fmt.Sprintf("Review files (%d) — /:search y:copy n/N:hunk PgUp/Dn:scroll e:expand a/r:hunk u:undo A/R:file", len(rev.Files))
	drawClippedText(scr, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}

	listW := r.W
	var diffR Rect
	if r.W < 56 && len(rev.Files) > 0 {
		listW = 0
		diffR = Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	}
	if r.W >= 56 {
		listW = max(24, r.W*30/100)
		diffR = Rect{X: r.X + listW + 1, Y: r.Y + 1, W: r.W - listW - 1, H: r.H - 1}
		for y := r.Y + 1; y < r.Y+r.H; y++ {
			scr.Put(r.X+listW, y, "│", th.Divider)
		}
	}

	y := r.Y + 1
	firstFile := max(0, selFile-(r.H-2))
	for i := firstFile; i < len(rev.Files); i++ {
		f := rev.Files[i]
		if listW == 0 || y >= r.Y+r.H {
			break
		}
		cur, st := "  ", th.Base
		if i == selFile {
			cur, st = "> ", th.Selected
		}
		undoTag := ""
		if f.CanUndo {
			undoTag = " [undo]"
		}
		drawClippedText(scr, r.X, y, listW, fmt.Sprintf("%s%s [%s +%d/-%d]%s", cur, f.RelPath, f.Status, f.Added, f.Removed, undoTag), st)
		y++
	}

	if diffR.W <= 0 || selFile < 0 || selFile >= len(rev.Files) {
		return
	}
	v.mu.Lock()
	v.bodyH = max(1, diffR.H-2)
	v.mu.Unlock()

	f := rev.Files[selFile]
	dy := diffR.Y
	drawClippedText(scr, diffR.X, dy, diffR.W, fmt.Sprintf("%s (rev:%d hunks:%d)", f.RelPath, f.Revision, len(f.Hunks)), th.TitleActive)
	dy++
	if len(f.Hunks) == 0 {
		drawClippedText(scr, diffR.X, dy, diffR.W, "(no pending hunks)", th.Muted)
		return
	}
	for hi := selHunk; hi < len(f.Hunks); hi++ {
		h := f.Hunks[hi]
		if dy >= diffR.Y+diffR.H {
			break
		}
		isSel := hi == selHunk
		hStyle, marker := th.DiffHunk, "  "
		if isSel {
			marker, hStyle = "▶ ", th.DiffHunkHi
		}
		exp := expanded[reviewExpandKey(f.Path, f.Revision, hi)]
		remUp, remDown := h.ContextAbove, h.ContextBelow
		if exp.HasAbove {
			remUp = exp.RemainingAbove
		}
		if exp.HasBelow {
			remDown = exp.RemainingBelow
		}
		hunkHdrBase := fmt.Sprintf("Hunk #%d %s", hi+1, h.Header)
		hunkHdr := fmt.Sprintf("%s%s (+%d -%d · ↑%d/↓%d ctx)", marker, hunkHdrBase, h.Added, h.Removed, remUp, remDown)
		drawClippedText(scr, diffR.X, dy, diffR.W, hunkHdr, hStyle)
		if search.Active && len(search.Matches) > 0 {
			var hdrMatches []SearchMatch
			curLocal := -1
			for mi, m := range search.Matches {
				if m.FileIdx == selFile && m.HunkIdx == hi && m.LineIdx == -1 {
					if mi == search.Current {
						curLocal = len(hdrMatches)
					}
					hdrMatches = append(hdrMatches, m)
				}
			}
			if len(hdrMatches) > 0 {
				highlightLineMatches(scr, diffR.X, dy, diffR.W, hunkHdrBase, hdrMatches, curLocal, uniseg.StringWidth(marker), th)
			}
		}
		dy++
		skip := 0
		if isSel {
			skip = min(scroll, max(0, len(exp.Above)+len(h.Lines)+len(exp.Below)-max(1, diffR.Y+diffR.H-dy)))
		}
		lineIdx := 0
		drawLines := func(lines []appport.ReviewDiffLine) {
			n := min(len(lines), skip)
			skip -= n
			lineIdx += n
			for _, ln := range lines[n:] {
				curLineIdx := lineIdx
				lineIdx++
				if dy >= diffR.Y+diffR.H {
					return
				}
				prefix, lStyle := " ", th.DiffCtx
				switch ln.Kind {
				case "add":
					prefix, lStyle = "+", th.DiffAdd
				case "del":
					prefix, lStyle = "-", th.DiffDel
				}
				gutter := fmt.Sprintf("%4d %s", max(ln.NewLine, ln.OldLine), prefix)
				drawClippedText(scr, diffR.X, dy, diffR.W, gutter+ln.Text, lStyle)
				if search.Active && len(search.Matches) > 0 {
					var lineMatches []SearchMatch
					curLocal := -1
					for mi, m := range search.Matches {
						if m.FileIdx == selFile && m.HunkIdx == hi && m.LineIdx == curLineIdx {
							if mi == search.Current {
								curLocal = len(lineMatches)
							}
							lineMatches = append(lineMatches, m)
						}
					}
					if len(lineMatches) > 0 {
						highlightLineMatches(scr, diffR.X, dy, diffR.W, ln.Text, lineMatches, curLocal, uniseg.StringWidth(gutter), th)
					}
				}
				dy++
			}
		}
		drawLines(exp.Above)
		drawLines(h.Lines)
		drawLines(exp.Below)
	}
}
