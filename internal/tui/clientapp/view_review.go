package clientapp

import (
	"context"
	"fmt"

	"dodo/internal/appport"
	"github.com/rivo/uniseg"
)

func reviewExpandKey(path string, rev uint64, hunkIdx int) string {
	return fmt.Sprintf("%s#%d#%d", path, rev, hunkIdx)
}

func (a *App) scrollReview(up bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	visible := a.reviewBodyH
	if visible <= 0 && a.screen != nil {
		_, height := a.screen.Size()
		visible = max(1, height-8)
	}
	if visible <= 0 {
		visible = 1
	}
	fi, hi := a.view.SelectedReviewIdx, a.view.SelectedHunkIdx
	if fi < 0 || fi >= len(a.review.Files) {
		return
	}
	f := a.review.Files[fi]
	if hi < 0 || hi >= len(f.Hunks) {
		return
	}
	exp := a.expandedHunks[reviewExpandKey(f.Path, f.Revision, hi)]
	last := max(0, len(exp.Above)+len(f.Hunks[hi].Lines)+len(exp.Below)-visible)
	step := min(5, visible)
	if up {
		step = -step
	}
	a.reviewScroll = max(0, min(last, min(last, a.reviewScroll)+step))
}

// NextHunk advances the selected hunk cursor in the current review file.
func (a *App) NextHunk() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.view.SelectedReviewIdx < 0 || a.view.SelectedReviewIdx >= len(a.review.Files) {
		return
	}
	f := a.review.Files[a.view.SelectedReviewIdx]
	if a.view.SelectedHunkIdx+1 < len(f.Hunks) {
		a.view.SelectedHunkIdx++
		a.reviewScroll = 0
	}
}

// PrevHunk moves the selected hunk cursor backward in the current review file.
func (a *App) PrevHunk() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.view.SelectedHunkIdx > 0 {
		a.view.SelectedHunkIdx--
		a.reviewScroll = 0
	}
}

// ExpandSelectedHunkContext loads additional unchanged context lines around the
// selected hunk via appport.ReviewPort.ExpandReviewContext and caches them locally.
func (a *App) ExpandSelectedHunkContext(ctx context.Context, direction string, lines int) (appport.ReviewHunkContext, error) {
	if a.client.Review == nil {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeUnavailable, "review port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	fIdx := a.view.SelectedReviewIdx
	hIdx := a.view.SelectedHunkIdx
	files := a.review.Files
	var existing expandedHunkContext
	if fIdx >= 0 && fIdx < len(files) && a.expandedHunks != nil {
		existing = a.expandedHunks[reviewExpandKey(files[fIdx].Path, files[fIdx].Revision, hIdx)]
	}
	a.mu.RUnlock()

	if fIdx < 0 || fIdx >= len(files) {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeNotFound, "no review file selected")
	}
	f := files[fIdx]
	if hIdx < 0 || hIdx >= len(f.Hunks) {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeNotFound, "no review hunk selected")
	}
	h := f.Hunks[hIdx]
	if lines <= 0 {
		lines = 15
	}
	var merged appport.ReviewHunkContext
	merged.WorkspaceID = wsID
	merged.Path = f.Path
	merged.HunkIndex = hIdx
	merged.Direction = direction

	gotUp, gotDown := false, false
	if direction == "both" {
		remUp := h.ContextAbove
		if existing.HasAbove {
			remUp = existing.RemainingAbove
		}
		remDown := h.ContextBelow
		if existing.HasBelow {
			remDown = existing.RemainingBelow
		}
		if remUp > 0 {
			upRes, err := a.client.Review.ExpandReviewContext(ctx, appport.ReviewContextRequest{
				WorkspaceID: wsID,
				Path:        f.Path,
				HunkIndex:   hIdx,
				Direction:   "up",
				Lines:       lines,
				Offset:      len(existing.Above),
			})
			if err != nil {
				a.setError(err)
				return upRes, err
			}
			merged.Above = upRes.Above
			merged.RemainingAbove = upRes.RemainingAbove
			gotUp = true
		} else {
			merged.RemainingAbove = 0
		}
		if remDown > 0 {
			downRes, err := a.client.Review.ExpandReviewContext(ctx, appport.ReviewContextRequest{
				WorkspaceID: wsID,
				Path:        f.Path,
				HunkIndex:   hIdx,
				Direction:   "down",
				Lines:       lines,
				Offset:      len(existing.Below),
			})
			if err != nil {
				a.setError(err)
				return downRes, err
			}
			merged.Below = downRes.Below
			merged.RemainingBelow = downRes.RemainingBelow
			gotDown = true
		} else {
			merged.RemainingBelow = 0
		}
	} else {
		offset := len(existing.Above)
		if direction == "down" {
			offset = len(existing.Below)
		}
		res, err := a.client.Review.ExpandReviewContext(ctx, appport.ReviewContextRequest{
			WorkspaceID: wsID,
			Path:        f.Path,
			HunkIndex:   hIdx,
			Direction:   direction,
			Lines:       lines,
			Offset:      offset,
		})
		if err != nil {
			a.setError(err)
			return res, err
		}
		merged = res
		gotUp = direction != "down"
		gotDown = direction == "down"
	}

	key := reviewExpandKey(f.Path, f.Revision, hIdx)
	a.mu.Lock()
	if a.expandedHunks == nil {
		a.expandedHunks = make(map[string]expandedHunkContext)
	}
	cur := a.expandedHunks[key]
	if len(merged.Above) > 0 {
		cur.Above = append(append([]appport.ReviewDiffLine(nil), merged.Above...), cur.Above...)
	}
	if len(merged.Below) > 0 {
		nextBelow := make([]appport.ReviewDiffLine, 0, len(cur.Below)+len(merged.Below))
		nextBelow = append(nextBelow, cur.Below...)
		nextBelow = append(nextBelow, merged.Below...)
		cur.Below = nextBelow
	}
	if gotUp {
		cur.RemainingAbove = merged.RemainingAbove
		cur.HasAbove = true
	}
	if gotDown {
		cur.RemainingBelow = merged.RemainingBelow
		cur.HasBelow = true
	}
	a.expandedHunks[key] = cur
	if a.search.Active && a.search.View == ViewReview {
		a.recomputeSearchLocked(true)
	}
	a.lastErr = ""
	a.setPersistentNoticeLocked(fmt.Sprintf("Expanded context (+%d↑/+%d↓)", len(merged.Above), len(merged.Below)))
	a.mu.Unlock()
	return merged, nil
}

// DecideSelectedHunk applies a hunk-level or undo/file decision ("accept_hunk" |
// "reject_hunk" | "undo_accept" | "accept_file" | "reject_file") with full
// revision and content-hash stale preconditions.
func (a *App) DecideSelectedHunk(ctx context.Context, action string) (appport.ReviewDecisionResult, error) {
	if a.client.Review == nil {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeUnavailable, "review port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	fIdx := a.view.SelectedReviewIdx
	hIdx := a.view.SelectedHunkIdx
	files := a.review.Files
	a.mu.RUnlock()
	if fIdx < 0 || fIdx >= len(files) {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeNotFound, "no review file selected")
	}
	f := files[fIdx]
	res, err := a.client.Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      wsID,
		Path:             f.Path,
		HunkIndex:        hIdx,
		Action:           action,
		ExpectedRevision: f.Revision,
		ExpectedHash:     f.ContentHash,
	})
	if err != nil {
		if appport.IsCode(err, appport.CodeStalePrecondition) {
			_ = a.RefreshFocused(ctx)
			a.mu.Lock()
			a.lastErr = ""
			a.setPersistentNoticeLocked("File changed on disk — refreshed review")
			a.mu.Unlock()
			return res, err
		}
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setPersistentNoticeLocked(fmt.Sprintf("Review %s: %s#%d", action, f.RelPath, hIdx))
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

// DecideSelectedReview accepts or rejects the selected review file using its
// snapshot revision and disk SHA-256 precondition so stale edits are caught.
func (a *App) DecideSelectedReview(ctx context.Context, action string) (appport.ReviewDecisionResult, error) {
	if a.client.Review == nil {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeUnavailable, "review port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	idx := a.view.SelectedReviewIdx
	files := a.review.Files
	a.mu.RUnlock()
	if idx < 0 || idx >= len(files) {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeNotFound, "no review file selected")
	}
	f := files[idx]
	res, err := a.client.Review.DecideReviewFile(ctx, appport.ReviewDecision{
		WorkspaceID:      wsID,
		Path:             f.Path,
		Action:           action,
		ExpectedRevision: f.Revision,
		ExpectedHash:     f.ContentHash,
	})
	if err != nil {
		if appport.IsCode(err, appport.CodeStalePrecondition) {
			_ = a.RefreshFocused(ctx)
			a.mu.Lock()
			a.lastErr = ""
			a.setPersistentNoticeLocked("File changed on disk — refreshed review")
			a.mu.Unlock()
			return res, err
		}
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setPersistentNoticeLocked(fmt.Sprintf("Review %s: %s", action, f.RelPath))
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

func (a *App) drawReviewInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.RLock()
	rev := a.review
	selFile := a.view.SelectedReviewIdx
	selHunk := a.view.SelectedHunkIdx
	scroll := a.reviewScroll
	var expanded map[string]expandedHunkContext
	if len(a.expandedHunks) > 0 {
		expanded = make(map[string]expandedHunkContext, len(a.expandedHunks))
		for k, v := range a.expandedHunks {
			expanded[k] = expandedHunkContext{
				Above:          append([]appport.ReviewDiffLine(nil), v.Above...),
				Below:          append([]appport.ReviewDiffLine(nil), v.Below...),
				RemainingAbove: v.RemainingAbove,
				RemainingBelow: v.RemainingBelow,
				HasAbove:       v.HasAbove,
				HasBelow:       v.HasBelow,
			}
		}
	}
	th := a.theme
	searchActive := a.search.Active && a.search.View == ViewReview
	var searchMatches []SearchMatch
	searchCur := -1
	if searchActive {
		searchMatches = append([]SearchMatch(nil), a.search.Matches...)
		searchCur = a.search.Current
	}
	a.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}
	hdr := fmt.Sprintf("Review files (%d) — /:search y:copy n/N:hunk PgUp/Dn:scroll e:expand a/r:hunk u:undo A/R:file", len(rev.Files))
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}

	// Split file list on the left and structured hunk diff viewport on the right when wide enough.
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
			a.screen.Put(r.X+listW, y, "│", th.Divider)
		}
	}

	y := r.Y + 1
	firstFile := max(0, selFile-(r.H-2))
	for i := firstFile; i < len(rev.Files); i++ {
		f := rev.Files[i]
		if listW == 0 || y >= r.Y+r.H {
			break
		}
		cur := "  "
		st := th.Base
		if i == selFile {
			cur = "> "
			st = th.Selected
		}
		undoTag := ""
		if f.CanUndo {
			undoTag = " [undo]"
		}
		drawClippedText(a.screen, r.X, y, listW, fmt.Sprintf("%s%s [%s +%d/-%d]%s", cur, f.RelPath, f.Status, f.Added, f.Removed, undoTag), st)
		y++
	}

	if diffR.W <= 0 || selFile < 0 || selFile >= len(rev.Files) {
		return
	}
	a.mu.Lock()
	a.reviewBodyH = max(1, diffR.H-2)
	a.mu.Unlock()
	f := rev.Files[selFile]
	dy := diffR.Y
	drawClippedText(a.screen, diffR.X, dy, diffR.W, fmt.Sprintf("%s (rev:%d hunks:%d)", f.RelPath, f.Revision, len(f.Hunks)), th.TitleActive)
	dy++
	if len(f.Hunks) == 0 {
		drawClippedText(a.screen, diffR.X, dy, diffR.W, "(no pending hunks)", th.Muted)
		return
	}
	// Anchor the selected header even when the preceding hunk fills the screen.
	for hi := selHunk; hi < len(f.Hunks); hi++ {
		h := f.Hunks[hi]
		if dy >= diffR.Y+diffR.H {
			break
		}
		isSel := hi == selHunk
		hStyle := th.DiffHunk
		marker := "  "
		if isSel {
			marker = "▶ "
			hStyle = th.DiffHunkHi
		}
		exp := expanded[reviewExpandKey(f.Path, f.Revision, hi)]
		remUp := h.ContextAbove
		remDown := h.ContextBelow
		if exp.HasAbove {
			remUp = exp.RemainingAbove
		}
		if exp.HasBelow {
			remDown = exp.RemainingBelow
		}
		hunkHdrBase := fmt.Sprintf("Hunk #%d %s", hi+1, h.Header)
		hunkHdr := fmt.Sprintf("%s%s (+%d -%d · ↑%d/↓%d ctx)", marker, hunkHdrBase, h.Added, h.Removed, remUp, remDown)
		drawClippedText(a.screen, diffR.X, dy, diffR.W, hunkHdr, hStyle)
		if searchActive && len(searchMatches) > 0 {
			var hdrMatches []SearchMatch
			curLocal := -1
			for mi, m := range searchMatches {
				if m.FileIdx == selFile && m.HunkIdx == hi && m.LineIdx == -1 {
					if mi == searchCur {
						curLocal = len(hdrMatches)
					}
					hdrMatches = append(hdrMatches, m)
				}
			}
			if len(hdrMatches) > 0 {
				highlightLineMatches(a.screen, diffR.X, dy, diffR.W, hunkHdrBase, hdrMatches, curLocal, uniseg.StringWidth(marker), th)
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
				prefix := " "
				lStyle := th.DiffCtx
				switch ln.Kind {
				case "add":
					prefix = "+"
					lStyle = th.DiffAdd
				case "del":
					prefix = "-"
					lStyle = th.DiffDel
				}
				gutter := fmt.Sprintf("%4d %s", max(ln.NewLine, ln.OldLine), prefix)
				drawClippedText(a.screen, diffR.X, dy, diffR.W, gutter+ln.Text, lStyle)
				if searchActive && len(searchMatches) > 0 {
					var lineMatches []SearchMatch
					curLocal := -1
					for mi, m := range searchMatches {
						if m.FileIdx == selFile && m.HunkIdx == hi && m.LineIdx == curLineIdx {
							if mi == searchCur {
								curLocal = len(lineMatches)
							}
							lineMatches = append(lineMatches, m)
						}
					}
					if len(lineMatches) > 0 {
						highlightLineMatches(a.screen, diffR.X, dy, diffR.W, ln.Text, lineMatches, curLocal, uniseg.StringWidth(gutter), th)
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
