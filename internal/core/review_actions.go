package core

import (
	"context"
	"errors"
	"os"

	"dodo/internal/review"
	"dodo/internal/workspace"
)

// Summary returns aggregate pending file/hunk/line counts.
func (r *ReviewController) Summary() review.SessionSummary {
	if r == nil {
		return review.SessionSummary{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.session.Summary()
}

// SnapshotFiles atomically returns (stateGen, cloned Files) under a single read lock.
func (r *ReviewController) SnapshotFiles() (uint64, []*review.File) {
	if r == nil {
		return 0, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*review.File, len(r.session.Files))
	for i, f := range r.session.Files {
		out[i] = f.Clone()
	}
	return r.stateGen, out
}

// Files returns a race-safe snapshot slice of tracked review files.
func (r *ReviewController) Files() []*review.File {
	_, files := r.SnapshotFiles()
	return files
}

// AcceptHunk accepts one hunk in fileIdx, moving the baseline forward.
// It reports false with an error when the checkout moved or cannot be confirmed.
func (r *ReviewController) AcceptHunk(fileIdx, hunkIdx int) (bool, error) {
	return r.acceptByIdx(fileIdx, func(f *review.File) bool { return f.AcceptHunk(hunkIdx) })
}

// AcceptFile accepts all pending hunks in fileIdx.
func (r *ReviewController) AcceptFile(fileIdx int) (bool, error) {
	return r.acceptByIdx(fileIdx, func(f *review.File) bool { return f.AcceptAll() })
}

// AcceptHunkByPath accepts one hunk in the file identified by absPath and
// expectedRev (if non-zero), eliminating index-shift TOCTOU races on async UI actions.
func (r *ReviewController) AcceptHunkByPath(absPath string, expectedRev uint64, hunkIdx int) (bool, error) {
	return r.acceptByPath(absPath, expectedRev, func(f *review.File) bool { return f.AcceptHunk(hunkIdx) })
}

// AcceptFileByPath accepts all pending hunks in the file identified by absPath
// and expectedRev (if non-zero).
func (r *ReviewController) AcceptFileByPath(absPath string, expectedRev uint64) (bool, error) {
	return r.acceptByPath(absPath, expectedRev, func(f *review.File) bool { return f.AcceptAll() })
}

// UndoAcceptByPath restores the previous baseline snapshot for absPath (if any
// AcceptHunk/AcceptFile undo state exists on the reviewed file).
func (r *ReviewController) UndoAcceptByPath(absPath string, expectedRev uint64) (bool, error) {
	return r.acceptByPath(absPath, expectedRev, func(f *review.File) bool { return f.UndoAccept() })
}

func (r *ReviewController) acceptByIdx(fileIdx int, apply func(*review.File) bool) (bool, error) {
	if r == nil {
		return false, nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return false, err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return false, ErrReviewReloading
	}
	if fileIdx < 0 || fileIdx >= len(r.session.Files) {
		r.mu.Unlock()
		return false, nil
	}
	ok := apply(r.session.Files[fileIdx])
	if ok {
		r.session.PruneClean()
		r.stateGen++
	}
	r.mu.Unlock()
	if ok && r.onChange != nil {
		r.onChange()
	}
	return ok, nil
}

func (r *ReviewController) acceptByPath(absPath string, expectedRev uint64, apply func(*review.File) bool) (bool, error) {
	if r == nil || absPath == "" {
		return false, nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return false, err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return false, ErrReviewReloading
	}
	f := r.session.FileByPath(absPath)
	if f == nil || (expectedRev != 0 && f.Rev != expectedRev) {
		r.mu.Unlock()
		return false, ErrFileChanged
	}
	ok := apply(f)
	if ok {
		r.session.PruneClean()
		r.stateGen++
	}
	r.mu.Unlock()
	if ok && r.onChange != nil {
		r.onChange()
	}
	return ok, nil
}

// RejectHunk reverts a single hunk back to its baseline on disk.
func (r *ReviewController) RejectHunk(fileIdx, hunkIdx int) error {
	return r.reject(fileIdx, "", 0, func(f *review.File) (string, bool, bool) {
		edit, ok := f.RejectHunkEdit(hunkIdx)
		if !ok {
			return "", false, false
		}
		return review.ApplyByteEdit(f.CurrText, edit), true, true
	})
}

// RejectFile reverts the entire file back to its baseline (or deletes it if newly created).
func (r *ReviewController) RejectFile(fileIdx int) error {
	return r.reject(fileIdx, "", 0, func(f *review.File) (string, bool, bool) {
		return f.BaseText, f.BaseExists, true
	})
}

// RejectHunkByPath reverts a single hunk in the file identified by absPath and
// expectedRev (if non-zero) so shifted indices can never overwrite the wrong file.
func (r *ReviewController) RejectHunkByPath(absPath string, expectedRev uint64, hunkIdx int) error {
	return r.reject(-1, absPath, expectedRev, func(f *review.File) (string, bool, bool) {
		edit, ok := f.RejectHunkEdit(hunkIdx)
		if !ok {
			return "", false, false
		}
		return review.ApplyByteEdit(f.CurrText, edit), true, true
	})
}

// RejectFileByPath reverts the entire file identified by absPath and expectedRev.
func (r *ReviewController) RejectFileByPath(absPath string, expectedRev uint64) error {
	return r.reject(-1, absPath, expectedRev, func(f *review.File) (string, bool, bool) {
		return f.BaseText, f.BaseExists, true
	})
}

// reject writes the text chosen by plan back to disk after verifying that the
// checkout and the file on disk still match what was reviewed.
func (r *ReviewController) reject(fileIdx int, targetPath string, expectedRev uint64, plan func(*review.File) (text string, exists, ok bool)) error {
	if r == nil {
		return nil
	}
	if err := r.verifyCheckout(context.Background()); err != nil {
		return err
	}
	r.mu.Lock()
	if r.rebaseHolds > 0 {
		r.mu.Unlock()
		return ErrReviewReloading
	}
	var f *review.File
	if targetPath != "" {
		f = r.session.FileByPath(targetPath)
		if f == nil || (expectedRev != 0 && f.Rev != expectedRev) {
			r.mu.Unlock()
			return ErrFileChanged
		}
	} else {
		if fileIdx < 0 || fileIdx >= len(r.session.Files) {
			r.mu.Unlock()
			return nil
		}
		f = r.session.Files[fileIdx]
	}
	absPath, snapText, snapExists := f.AbsPath, f.CurrText, f.CurrExists
	newText, newExists, ok := plan(f)
	raw, encoding, restore := f.OriginalBytes(newText)
	if ok {
		// Invalidate any in-flight RefreshFromGit snapshot started before this Reject.
		r.stateGen++
	}
	r.mu.Unlock()
	if !ok {
		return nil
	}

	// Never write over content the review has not seen (e.g. the file became
	// binary or was edited after the last refresh).
	w := r.readWorking(absPath)
	if w.err != nil || w.exists != snapExists || (w.exists && w.text != snapText) {
		return ErrFileChanged
	}
	if newExists && !restore {
		var err error
		raw, err = w.format.Encode(w.text, newText)
		if err != nil {
			return err
		}
	}
	if err := r.writeReviewData(absPath, raw, newExists, w); err != nil {
		return err
	}
	r.mu.Lock()
	if !newExists {
		r.encodings.Delete(encKey(absPath))
	} else if restore {
		r.encodings.Store(encKey(absPath), encoding)
	}
	if tf := r.session.FileByPath(absPath); tf != nil {
		if restore {
			tf.ClearFormatChange()
		}
		tf.Recompute(newText, newExists)
		r.session.PruneClean()
	}
	r.stateGen++
	r.mu.Unlock()
	if r.onChange != nil {
		r.onChange()
	}
	return nil
}

func (r *ReviewController) writeReviewData(absPath string, encoded []byte, shouldExist bool, expected workingCopy) error {
	if !shouldExist {
		err := os.Remove(absPath)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if inv, ok := r.backend.(workspace.SearchCacheInvalidator); ok {
			inv.InvalidateSearchCache([]string{absPath}, true)
		}
		return nil
	}
	_, err := r.backend.FileStore().SaveData(absPath, encoded, expected.hash, expected.exists, false)
	if errors.Is(err, workspace.ErrConflict) {
		return ErrFileChanged
	}
	if err != nil {
		return err
	}
	if inv, ok := r.backend.(workspace.SearchCacheInvalidator); ok {
		inv.InvalidateSearchCache([]string{absPath}, !expected.exists)
	}
	return nil
}
