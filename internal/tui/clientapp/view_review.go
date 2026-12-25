package clientapp

import (
	"context"
	"fmt"
	"sync"

	"dodo/internal/appport"
)

func reviewExpandKey(path string, rev uint64, hunkIdx int) string {
	return fmt.Sprintf("%s#%d#%d", path, rev, hunkIdx)
}

// reviewView is a cohesive, independently testable sub-view for workspace file
// diff review and hunk decisions depending strictly on appport.ReviewPort.
type reviewView struct {
	mu            sync.RWMutex
	port          appport.ReviewPort
	cb            viewCallbacks
	onRefresh     func(context.Context) error
	minSeq        uint64
	snapshot      appport.ReviewSnapshot
	selectedFile  int
	selectedHunk  int
	scroll        int
	bodyH         int
	expandedHunks map[string]expandedHunkContext
}

func newReviewView(port appport.ReviewPort, cb viewCallbacks, onRefresh func(context.Context) error) *reviewView {
	return &reviewView{
		port:          port,
		cb:            cb,
		onRefresh:     onRefresh,
		expandedHunks: make(map[string]expandedHunkContext),
	}
}

func (v *reviewView) refreshAfterMutation(ctx context.Context, wsID int) error {
	if v.onRefresh != nil {
		return v.onRefresh(ctx)
	}
	return v.Refresh(ctx, wsID, 0)
}

// Snapshot returns the latest cached ReviewSnapshot.
func (v *reviewView) Snapshot() appport.ReviewSnapshot {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.snapshot
}

// Selection returns the currently selected file and hunk indices.
func (v *reviewView) Selection() (fileIdx, hunkIdx int) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.selectedFile, v.selectedHunk
}

// SetSelection explicitly positions the review file and hunk cursors.
func (v *reviewView) SetSelection(fileIdx, hunkIdx int) {
	v.mu.Lock()
	v.selectedFile = max(0, fileIdx)
	v.selectedHunk = max(0, hunkIdx)
	v.mu.Unlock()
}

// ScrollOffset returns the current hunk diff scroll offset.
func (v *reviewView) ScrollOffset() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.scroll
}

// RestoreScrollIfZero restores a saved scroll offset after resync when reset to zero.
func (v *reviewView) RestoreScrollIfZero(saved int) {
	v.mu.Lock()
	if v.scroll == 0 && saved > 0 {
		v.scroll = saved
	}
	v.mu.Unlock()
}

// BeginFocus resets workspace-scoped review state when wsID changes and updates minSeq.
func (v *reviewView) BeginFocus(seq uint64, wsID int) {
	v.mu.Lock()
	if seq > v.minSeq {
		v.minSeq = seq
	}
	if v.snapshot.WorkspaceID != wsID {
		v.snapshot = appport.ReviewSnapshot{WorkspaceID: wsID}
		v.selectedFile, v.selectedHunk, v.scroll = 0, 0, 0
		clear(v.expandedHunks)
	}
	v.mu.Unlock()
}

// Refresh fetches pending review files for wsID via appport.ReviewPort.
func (v *reviewView) Refresh(ctx context.Context, wsID int, seq uint64) error {
	if v.port == nil || wsID <= 0 {
		return nil
	}
	revSnap, err := v.port.ListReviewFiles(ctx, wsID)
	if err != nil {
		return err
	}
	v.mu.Lock()
	if seq != 0 && seq < v.minSeq {
		v.mu.Unlock()
		return nil
	}
	if v.snapshot.WorkspaceID != revSnap.WorkspaceID || v.snapshot.StateGen != revSnap.StateGen {
		v.scroll = 0
	}
	v.snapshot = revSnap
	if len(v.expandedHunks) > 0 {
		valid := make(map[string]struct{}, len(revSnap.Files)*2)
		for _, rf := range revSnap.Files {
			for hi := range rf.Hunks {
				valid[reviewExpandKey(rf.Path, rf.Revision, hi)] = struct{}{}
			}
		}
		for k := range v.expandedHunks {
			if _, ok := valid[k]; !ok {
				delete(v.expandedHunks, k)
			}
		}
	}
	if len(revSnap.Files) == 0 {
		v.selectedFile = 0
		v.selectedHunk = 0
	} else {
		if v.selectedFile >= len(revSnap.Files) {
			v.selectedFile = len(revSnap.Files) - 1
		}
		f := revSnap.Files[v.selectedFile]
		if len(f.Hunks) == 0 {
			v.selectedHunk = 0
		} else if v.selectedHunk >= len(f.Hunks) {
			v.selectedHunk = len(f.Hunks) - 1
		}
	}
	v.mu.Unlock()
	v.cb.invalidateSearch(ViewReview)
	return nil
}

// Scroll scrolls the active review hunk diff up or down.
func (v *reviewView) Scroll(up bool, screenH int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	visible := v.bodyH
	if visible <= 0 && screenH > 0 {
		visible = max(1, screenH-8)
	}
	if visible <= 0 {
		visible = 1
	}
	fi, hi := v.selectedFile, v.selectedHunk
	if fi < 0 || fi >= len(v.snapshot.Files) {
		return
	}
	f := v.snapshot.Files[fi]
	if hi < 0 || hi >= len(f.Hunks) {
		return
	}
	exp := v.expandedHunks[reviewExpandKey(f.Path, f.Revision, hi)]
	last := max(0, len(exp.Above)+len(f.Hunks[hi].Lines)+len(exp.Below)-visible)
	step := min(5, visible)
	if up {
		step = -step
	}
	v.scroll = max(0, min(last, min(last, v.scroll)+step))
}

// MoveFileSelection moves the selected file index by delta.
func (v *reviewView) MoveFileSelection(delta int) {
	v.mu.Lock()
	if n := len(v.snapshot.Files); n > 0 {
		next := max(0, min(n-1, v.selectedFile+delta))
		if next != v.selectedFile {
			v.selectedFile = next
			v.scroll = 0
			v.selectedHunk = 0
		}
	}
	v.mu.Unlock()
}

// NextHunk advances the selected hunk cursor in the current review file.
func (v *reviewView) NextHunk() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.selectedFile < 0 || v.selectedFile >= len(v.snapshot.Files) {
		return
	}
	f := v.snapshot.Files[v.selectedFile]
	if v.selectedHunk+1 < len(f.Hunks) {
		v.selectedHunk++
		v.scroll = 0
	}
}

// PrevHunk moves the selected hunk cursor backward in the current review file.
func (v *reviewView) PrevHunk() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.selectedHunk > 0 {
		v.selectedHunk--
		v.scroll = 0
	}
}

// ExpandSelectedContext loads additional unchanged context lines around the selected hunk.
func (v *reviewView) ExpandSelectedContext(ctx context.Context, wsID int, direction string, lines int) (appport.ReviewHunkContext, error) {
	if v.port == nil {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeUnavailable, "review port unavailable")
	}
	v.mu.RLock()
	fIdx := v.selectedFile
	hIdx := v.selectedHunk
	files := v.snapshot.Files
	var existing expandedHunkContext
	if fIdx >= 0 && fIdx < len(files) && v.expandedHunks != nil {
		existing = v.expandedHunks[reviewExpandKey(files[fIdx].Path, files[fIdx].Revision, hIdx)]
	}
	if wsID <= 0 {
		wsID = v.snapshot.WorkspaceID
	}
	v.mu.RUnlock()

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
	merged := appport.ReviewHunkContext{
		WorkspaceID: wsID,
		Path:        f.Path,
		HunkIndex:   hIdx,
		Direction:   direction,
	}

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
			upRes, err := v.port.ExpandReviewContext(ctx, appport.ReviewContextRequest{
				WorkspaceID: wsID,
				Path:        f.Path,
				HunkIndex:   hIdx,
				Direction:   "up",
				Lines:       lines,
				Offset:      len(existing.Above),
			})
			if err != nil {
				v.cb.err(err)
				return upRes, err
			}
			merged.Above = upRes.Above
			merged.RemainingAbove = upRes.RemainingAbove
			gotUp = true
		}
		if remDown > 0 {
			downRes, err := v.port.ExpandReviewContext(ctx, appport.ReviewContextRequest{
				WorkspaceID: wsID,
				Path:        f.Path,
				HunkIndex:   hIdx,
				Direction:   "down",
				Lines:       lines,
				Offset:      len(existing.Below),
			})
			if err != nil {
				v.cb.err(err)
				return downRes, err
			}
			merged.Below = downRes.Below
			merged.RemainingBelow = downRes.RemainingBelow
			gotDown = true
		}
	} else {
		offset := len(existing.Above)
		if direction == "down" {
			offset = len(existing.Below)
		}
		res, err := v.port.ExpandReviewContext(ctx, appport.ReviewContextRequest{
			WorkspaceID: wsID,
			Path:        f.Path,
			HunkIndex:   hIdx,
			Direction:   direction,
			Lines:       lines,
			Offset:      offset,
		})
		if err != nil {
			v.cb.err(err)
			return res, err
		}
		merged = res
		gotUp = direction != "down"
		gotDown = direction == "down"
	}

	key := reviewExpandKey(f.Path, f.Revision, hIdx)
	v.mu.Lock()
	if v.expandedHunks == nil {
		v.expandedHunks = make(map[string]expandedHunkContext)
	}
	cur := v.expandedHunks[key]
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
	v.expandedHunks[key] = cur
	v.mu.Unlock()
	v.cb.invalidateSearch(ViewReview)
	v.cb.clearErr()
	v.cb.persistentNotice(fmt.Sprintf("Expanded context (+%d↑/+%d↓)", len(merged.Above), len(merged.Below)))
	return merged, nil
}

// DecideSelectedHunk applies a hunk-level or undo decision with stale preconditions.
func (v *reviewView) DecideSelectedHunk(ctx context.Context, wsID int, action string) (appport.ReviewDecisionResult, error) {
	if v.port == nil {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeUnavailable, "review port unavailable")
	}
	v.mu.RLock()
	fIdx := v.selectedFile
	hIdx := v.selectedHunk
	files := v.snapshot.Files
	if wsID <= 0 {
		wsID = v.snapshot.WorkspaceID
	}
	v.mu.RUnlock()
	if fIdx < 0 || fIdx >= len(files) {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeNotFound, "no review file selected")
	}
	f := files[fIdx]
	res, err := v.port.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      wsID,
		Path:             f.Path,
		HunkIndex:        hIdx,
		Action:           action,
		ExpectedRevision: f.Revision,
		ExpectedHash:     f.ContentHash,
	})
	if err != nil {
		if appport.IsCode(err, appport.CodeStalePrecondition) {
			_ = v.refreshAfterMutation(ctx, wsID)
			v.cb.clearErr()
			v.cb.persistentNotice("File changed on disk — refreshed review")
			return res, err
		}
		v.cb.err(err)
		return res, err
	}
	v.cb.clearErr()
	v.cb.persistentNotice(fmt.Sprintf("Review %s: %s#%d", action, f.RelPath, hIdx))
	_ = v.refreshAfterMutation(ctx, wsID)
	return res, nil
}

// DecideSelectedFile accepts or rejects the selected review file with stale preconditions.
func (v *reviewView) DecideSelectedFile(ctx context.Context, wsID int, action string) (appport.ReviewDecisionResult, error) {
	if v.port == nil {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeUnavailable, "review port unavailable")
	}
	v.mu.RLock()
	idx := v.selectedFile
	files := v.snapshot.Files
	if wsID <= 0 {
		wsID = v.snapshot.WorkspaceID
	}
	v.mu.RUnlock()
	if idx < 0 || idx >= len(files) {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeNotFound, "no review file selected")
	}
	f := files[idx]
	res, err := v.port.DecideReviewFile(ctx, appport.ReviewDecision{
		WorkspaceID:      wsID,
		Path:             f.Path,
		Action:           action,
		ExpectedRevision: f.Revision,
		ExpectedHash:     f.ContentHash,
	})
	if err != nil {
		if appport.IsCode(err, appport.CodeStalePrecondition) {
			_ = v.refreshAfterMutation(ctx, wsID)
			v.cb.clearErr()
			v.cb.persistentNotice("File changed on disk — refreshed review")
			return res, err
		}
		v.cb.err(err)
		return res, err
	}
	v.cb.clearErr()
	v.cb.persistentNotice(fmt.Sprintf("Review %s: %s", action, f.RelPath))
	_ = v.refreshAfterMutation(ctx, wsID)
	return res, nil
}

// HandleKey processes single-rune shortcuts for the Review view.
func (v *reviewView) HandleKey(ctx context.Context, wsID int, str string) bool {
	switch str {
	case "n":
		v.NextHunk()
		return true
	case "N":
		v.PrevHunk()
		return true
	case "e":
		_, _ = v.ExpandSelectedContext(ctx, wsID, "both", 15)
		return true
	case "a":
		_, _ = v.DecideSelectedHunk(ctx, wsID, "accept_hunk")
		return true
	case "r":
		_, _ = v.DecideSelectedHunk(ctx, wsID, "reject_hunk")
		return true
	case "u":
		_, _ = v.DecideSelectedHunk(ctx, wsID, "undo_accept")
		return true
	case "A":
		_, _ = v.DecideSelectedFile(ctx, wsID, "accept")
		return true
	case "R":
		_, _ = v.DecideSelectedFile(ctx, wsID, "reject")
		return true
	}
	return false
}
