package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/core/muxrpc"
	"dodo/internal/review"
	"dodo/internal/workspace"
)

const (
	reviewAbsentHash   = "absent"
	maxReviewHashBytes = 16 << 20 // 16 MiB cap prevents FIFO/huge-file DoS
)

func canonicalPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	cur := path
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
}

func hashReviewBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func reviewSnapshotContentHash(f *review.File) string {
	if f == nil || !f.CurrExists {
		return reviewAbsentHash
	}
	return hashReviewBytes([]byte(f.CurrText))
}

func pathWithinRoot(root, absPath string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(absPath) == "" || !filepath.IsAbs(absPath) {
		return false
	}
	canonRoot := canonicalPath(root)
	cleanPath := filepath.Clean(absPath)
	// Walk existing ancestor path to detect dangling symlink components under root.
	dir := filepath.Dir(cleanPath)
	parentCanon := canonicalPath(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		parentCanon = resolved
	} else if !os.IsNotExist(err) {
		return false
	}
	target := filepath.Join(parentCanon, filepath.Base(cleanPath))
	rel, err := filepath.Rel(canonRoot, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	// Verify no intermediate component between canonRoot and absPath is a symlink.
	cur := canonRoot
	if rel != "." {
		for _, part := range strings.Split(rel, string(filepath.Separator)) {
			if part == "" || part == "." {
				continue
			}
			cur = filepath.Join(cur, part)
			lst, lerr := os.Lstat(cur)
			if lerr != nil {
				if os.IsNotExist(lerr) {
					break
				}
				return false
			}
			if lst.Mode()&os.ModeSymlink != 0 {
				return false
			}
		}
	}
	return true
}

// reviewSafeDiskHash hashes absPath on disk while enforcing workspace root
// containment, rejecting symlinks/FIFOs/non-regular files (including post-open
// SameFile verification against Lstat/Open TOCTOU), bounding read size, and
// decoding text files via workspace.DecodeFile so CRLF / UTF-8 BOM / UTF-16 /
// GBK files match ReviewController's normalized CurrText hash.
func reviewSafeDiskHash(root, absPath string, isBinary bool) (string, error) {
	if !pathWithinRoot(root, absPath) {
		return "", errors.New("review path escapes workspace root")
	}
	st, err := os.Lstat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return reviewAbsentHash, nil
		}
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("review target is not a regular file")
	}
	if st.Size() > maxReviewHashBytes {
		return "", errors.New("review file exceeds maximum safe hash size")
	}
	f, err := os.Open(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return reviewAbsentHash, nil
		}
		return "", err
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fst.Mode().IsRegular() || !os.SameFile(st, fst) {
		return "", errors.New("review target changed or is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReviewHashBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxReviewHashBytes {
		return "", errors.New("review file exceeds maximum safe hash size")
	}
	if !isBinary {
		if decoded, _, dErr := workspace.DecodeFile(data, ""); dErr == nil {
			return hashReviewBytes([]byte(decoded)), nil
		}
	}
	return hashReviewBytes(data), nil
}

func splitReviewTextLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func buildReviewHunks(f *review.File) ([]appport.ReviewHunk, int, int) {
	if f == nil {
		return nil, 0, 0
	}
	oldLines := splitReviewTextLines(f.BaseText)
	newLines := splitReviewTextLines(f.CurrText)
	totalOld, totalNew := len(oldLines), len(newLines)
	if len(f.Hunks) == 0 {
		return nil, totalOld, totalNew
	}
	hunks := make([]appport.ReviewHunk, 0, len(f.Hunks))
	for i, h := range f.Hunks {
		oldCount := max(0, h.DisplayOldHi-h.DisplayOldLo)
		newCount := max(0, h.DisplayNewHi-h.DisplayNewLo)
		oldStart := h.DisplayOldLo + 1
		if oldCount == 0 {
			oldStart = h.DisplayOldLo
		}
		newStart := h.DisplayNewLo + 1
		if newCount == 0 {
			newStart = h.DisplayNewLo
		}
		aboveLimit := 0
		if i > 0 {
			aboveLimit = f.Hunks[i-1].DisplayNewHi
		}
		belowLimit := totalNew
		if i+1 < len(f.Hunks) {
			belowLimit = f.Hunks[i+1].DisplayNewLo
		}
		ctxAbove := max(0, h.DisplayNewLo-aboveLimit)
		ctxBelow := max(0, belowLimit-h.DisplayNewHi)
		if f.TooLarge {
			ctxAbove = 0
			ctxBelow = 0
		}

		lines := make([]appport.ReviewDiffLine, 0, len(h.Rows))
		for _, row := range h.Rows {
			if row.Removed {
				lines = append(lines, appport.ReviewDiffLine{
					Kind:    "del",
					OldLine: row.OldNum,
					Text:    row.OldLine,
				})
			}
			if row.Added {
				lines = append(lines, appport.ReviewDiffLine{
					Kind:    "add",
					NewLine: row.NewNum,
					Text:    row.NewLine,
				})
			}
			if !row.Removed && !row.Added {
				lines = append(lines, appport.ReviewDiffLine{
					Kind:    "context",
					OldLine: row.OldNum,
					NewLine: row.NewNum,
					Text:    row.NewLine,
				})
			}
		}
		hunks = append(hunks, appport.ReviewHunk{
			Index:        i,
			ID:           h.ID,
			Status:       "pending",
			OldStart:     oldStart,
			OldCount:     oldCount,
			NewStart:     newStart,
			NewCount:     newCount,
			Added:        h.Added,
			Removed:      h.Removed,
			Header:       fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount),
			Lines:        lines,
			ContextAbove: ctxAbove,
			ContextBelow: ctxBelow,
		})
	}
	return hunks, totalOld, totalNew
}

func formatReviewFileDiff(f *review.File) string {
	if f == nil {
		return ""
	}
	var b strings.Builder
	for _, h := range f.Hunks {
		oldCount := max(0, h.DisplayOldHi-h.DisplayOldLo)
		newCount := max(0, h.DisplayNewHi-h.DisplayNewLo)
		oldStart := h.DisplayOldLo + 1
		if oldCount == 0 {
			oldStart = h.DisplayOldLo
		}
		newStart := h.DisplayNewLo + 1
		if newCount == 0 {
			newStart = h.DisplayNewLo
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, row := range h.Rows {
			if row.Removed {
				b.WriteByte('-')
				b.WriteString(row.OldLine)
				b.WriteByte('\n')
			}
			if row.Added {
				b.WriteByte('+')
				b.WriteString(row.NewLine)
				b.WriteByte('\n')
			}
			if !row.Removed && !row.Added {
				b.WriteByte(' ')
				b.WriteString(row.NewLine)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func (mx *muxService) resolveReviewWorkspace(wsID int) (*Workspace, error) {
	m := mx.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	if wsID > 0 {
		if ws := m.workspaceByIDLocked(wsID); ws != nil {
			return ws, nil
		}
		return nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workspace %d not found", wsID))
	}
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return nil, appport.NewError(appport.CodeNotFound, "no active workspace")
	}
	return ws, nil
}

func normalizeReviewRel(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`)
	return strings.TrimPrefix(filepath.ToSlash(filepath.Clean(s)), "./")
}

func findTrackedReviewFile(rc *ReviewController, targetPath string) (*review.File, string) {
	cleanTarget := filepath.Clean(targetPath)
	slashTarget := normalizeReviewRel(targetPath)
	ci := runtime.GOOS == "windows"
	for _, f := range rc.Files() {
		cleanAbs := filepath.Clean(f.AbsPath)
		if f.AbsPath == targetPath || cleanAbs == cleanTarget || (ci && strings.EqualFold(cleanAbs, cleanTarget)) ||
			f.RelPath == targetPath || normalizeReviewRel(f.RelPath) == slashTarget || (ci && strings.EqualFold(normalizeReviewRel(f.RelPath), slashTarget)) {
			return f, f.AbsPath
		}
	}
	return nil, targetPath
}

func buildReviewFileSummary(f *review.File) appport.ReviewFileSummary {
	status := "accepted"
	if f.Pending() {
		status = "pending"
	}
	// Hash the reviewed snapshot bytes so Diff and ContentHash always
	// represent the exact same reviewed content (preventing diff/hash tearing).
	contentHash := reviewSnapshotContentHash(f)
	hunks, totalOld, totalNew := buildReviewHunks(f)
	return appport.ReviewFileSummary{
		Path:          f.AbsPath,
		RelPath:       f.RelPath,
		Status:        status,
		Added:         f.Added,
		Removed:       f.Removed,
		Revision:      f.Rev,
		ContentHash:   contentHash,
		Diff:          formatReviewFileDiff(f),
		Hunks:         hunks,
		TotalOldLines: totalOld,
		TotalNewLines: totalNew,
		CanUndo:       f.CanUndo(),
	}
}

// OpenReviewSnapshot captures an immutable review file list handle for workspaceID
// without hashing or formatting diffs until each file is requested by index.
func (mx *muxService) OpenReviewSnapshot(workspaceID int) (muxrpc.ReviewSnapshotHandle, error) {
	ws, err := mx.resolveReviewWorkspace(workspaceID)
	if err != nil {
		return muxrpc.ReviewSnapshotHandle{}, err
	}
	if ws.Review == nil {
		return muxrpc.ReviewSnapshotHandle{WorkspaceID: ws.ID}, nil
	}
	stateGen, files := ws.Review.SnapshotFiles()
	return muxrpc.ReviewSnapshotHandle{
		WorkspaceID: ws.ID,
		HasReview:   true,
		StateGen:    stateGen,
		FileCount:   len(files),
		FileAt: func(index int) appport.ReviewFileSummary {
			return buildReviewFileSummary(files[index])
		},
	}, nil
}

// ListReviewSnapshot returns an immutable, transport-free review snapshot for workspaceID.
func (mx *muxService) ListReviewSnapshot(workspaceID int) (appport.ReviewSnapshot, error) {
	handle, err := mx.OpenReviewSnapshot(workspaceID)
	if err != nil {
		return appport.ReviewSnapshot{}, err
	}
	out := appport.ReviewSnapshot{
		WorkspaceID: handle.WorkspaceID,
		StateGen:    handle.StateGen,
	}
	if !handle.HasReview || handle.FileCount == 0 {
		return out, nil
	}
	out.Files = make([]appport.ReviewFileSummary, 0, handle.FileCount)
	for i := 0; i < handle.FileCount; i++ {
		out.Files = append(out.Files, handle.FileAt(i))
	}
	return out, nil
}

// ExpandReviewContext returns additional unchanged context lines around one review hunk.
func (mx *muxService) ExpandReviewContext(req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	ws, err := mx.resolveReviewWorkspace(req.WorkspaceID)
	if err != nil {
		return appport.ReviewHunkContext{}, err
	}
	if ws.Review == nil {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeNotFound, "workspace has no review controller")
	}
	targetPath := strings.TrimSpace(req.Path)
	if targetPath == "" {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeInvalidArgument, "path is required")
	}
	f, absPath := findTrackedReviewFile(ws.Review, targetPath)
	if f == nil {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeNotFound, "reviewed file not found: "+targetPath)
	}
	if req.HunkIndex < 0 || req.HunkIndex >= len(f.Hunks) {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("hunk index %d out of range [0,%d)", req.HunkIndex, len(f.Hunks)))
	}
	dir := strings.ToLower(strings.TrimSpace(req.Direction))
	if dir == "" {
		dir = "both"
	}
	if dir != "up" && dir != "down" && dir != "both" {
		return appport.ReviewHunkContext{}, appport.NewError(appport.CodeInvalidArgument, "invalid direction "+req.Direction+" (use up|down|both)")
	}
	count := req.Lines
	if count <= 0 {
		count = 20
	}
	if count > 200 {
		count = 200
	}
	if f.TooLarge {
		return appport.ReviewHunkContext{
			WorkspaceID: ws.ID,
			Path:        absPath,
			HunkIndex:   req.HunkIndex,
			Direction:   dir,
		}, nil
	}

	newLines := splitReviewTextLines(f.CurrText)
	offset := max(0, req.Offset)
	if offset > len(newLines) {
		offset = len(newLines)
	}
	h := f.Hunks[req.HunkIndex]
	aboveMin := 0
	if req.HunkIndex > 0 {
		aboveMin = f.Hunks[req.HunkIndex-1].DisplayNewHi
	}
	belowMax := len(newLines)
	if req.HunkIndex+1 < len(f.Hunks) {
		belowMax = f.Hunks[req.HunkIndex+1].DisplayNewLo
	}

	resp := appport.ReviewHunkContext{
		WorkspaceID:    ws.ID,
		Path:           absPath,
		HunkIndex:      req.HunkIndex,
		Direction:      dir,
		RemainingAbove: max(0, h.DisplayNewLo-offset-aboveMin),
		RemainingBelow: max(0, belowMax-(h.DisplayNewHi+offset)),
	}
	if dir == "up" || dir == "both" {
		hiNew := max(aboveMin, h.DisplayNewLo-offset)
		loNew := max(aboveMin, hiNew-count)
		oldShift := h.DisplayOldLo - h.DisplayNewLo
		for nl := loNew; nl < hiNew && nl < len(newLines); nl++ {
			resp.Above = append(resp.Above, appport.ReviewDiffLine{
				Kind:    "context",
				OldLine: max(1, nl+oldShift+1),
				NewLine: nl + 1,
				Text:    newLines[nl],
			})
		}
		resp.RemainingAbove = max(0, loNew-aboveMin)
	}
	if dir == "down" || dir == "both" {
		loNew := min(belowMax, h.DisplayNewHi+offset)
		if loNew < 0 {
			loNew = belowMax
		}
		hiNew := min(belowMax, loNew+count)
		oldShift := h.DisplayOldHi - h.DisplayNewHi
		for nl := loNew; nl < hiNew && nl < len(newLines); nl++ {
			resp.Below = append(resp.Below, appport.ReviewDiffLine{
				Kind:    "context",
				OldLine: max(1, nl+oldShift+1),
				NewLine: nl + 1,
				Text:    newLines[nl],
			})
		}
		resp.RemainingBelow = max(0, belowMax-hiNew)
	}
	return resp, nil
}

func staleReviewOutcome(path, action, detail, errMsg string) (muxrpc.ReviewDecisionOutcome, error) {
	return muxrpc.ReviewDecisionOutcome{
		Applied: false,
		Path:    path,
		Action:  action,
		Stale:   true,
		Message: detail,
	}, appport.NewError(appport.CodeStalePrecondition, errMsg)
}

// DecideReview applies a file-level or hunk-level review decision with
// optimistic revision and on-disk content-hash precondition checks.
func (mx *muxService) DecideReview(req appport.ReviewHunkDecision) (muxrpc.ReviewDecisionOutcome, error) {
	m := mx.m
	ws, err := mx.resolveReviewWorkspace(req.WorkspaceID)
	if err != nil {
		return muxrpc.ReviewDecisionOutcome{}, err
	}
	if ws.Review == nil {
		return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeNotFound, "workspace has no review controller")
	}
	targetPath := strings.TrimSpace(req.Path)
	if targetPath == "" {
		return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeInvalidArgument, "path is required")
	}
	matchedFile, absPath := findTrackedReviewFile(ws.Review, targetPath)
	if matchedFile == nil {
		return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeNotFound, "reviewed file not found: "+targetPath)
	}
	matchedRev := matchedFile.Rev
	if req.ExpectedRevision != 0 && matchedRev != req.ExpectedRevision {
		return staleReviewOutcome(absPath, req.Action, "review revision changed since snapshot", "stale review revision")
	}
	expectedHash := strings.TrimSpace(req.ExpectedHash)
	if expectedHash == "" {
		expectedHash = reviewSnapshotContentHash(matchedFile)
	}
	if expectedHash != reviewSnapshotContentHash(matchedFile) {
		return staleReviewOutcome(absPath, req.Action, "review snapshot content changed since list", "stale review snapshot hash")
	}
	curHash, hashErr := reviewSafeDiskHash(ws.Root, absPath, matchedFile.Binary)
	if hashErr != nil {
		return staleReviewOutcome(absPath, req.Action, hashErr.Error(), "stale review file: "+hashErr.Error())
	}
	if curHash != expectedHash {
		return staleReviewOutcome(absPath, req.Action, "file content changed on disk since review snapshot", "stale review content hash")
	}

	effectiveRev := req.ExpectedRevision
	if effectiveRev == 0 {
		effectiveRev = matchedRev
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	mapReviewActionErr := func(err error) (muxrpc.ReviewDecisionOutcome, error) {
		if errors.Is(err, ErrCheckoutChanged) || errors.Is(err, ErrFileChanged) {
			return staleReviewOutcome(absPath, action, err.Error(), "stale review: "+err.Error())
		}
		if errors.Is(err, ErrReviewReloading) {
			return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeBusy, err.Error())
		}
		return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}

	switch action {
	case "accept", "accept_file":
		ok, err := ws.Review.AcceptFileByPath(absPath, effectiveRev)
		if err != nil {
			return mapReviewActionErr(err)
		}
		if !ok {
			return staleReviewOutcome(absPath, action, "review file no longer matches expected revision", "stale review revision")
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: action + ":" + matchedFile.RelPath})
		return muxrpc.ReviewDecisionOutcome{Applied: true, Path: absPath, Action: action, Message: "accepted"}, nil
	case "reject", "reject_file":
		if err := ws.Review.RejectFileByPath(absPath, effectiveRev); err != nil {
			return mapReviewActionErr(err)
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: action + ":" + matchedFile.RelPath})
		return muxrpc.ReviewDecisionOutcome{Applied: true, Path: absPath, Action: action, Message: "rejected"}, nil
	case "accept_hunk":
		if req.HunkIndex < 0 || req.HunkIndex >= len(matchedFile.Hunks) {
			return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("hunk index %d out of range", req.HunkIndex))
		}
		ok, err := ws.Review.AcceptHunkByPath(absPath, effectiveRev, req.HunkIndex)
		if err != nil {
			return mapReviewActionErr(err)
		}
		if !ok {
			return staleReviewOutcome(absPath, action, "review hunk could not be accepted", "stale review hunk")
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: fmt.Sprintf("accept_hunk:%s#%d", matchedFile.RelPath, req.HunkIndex)})
		return muxrpc.ReviewDecisionOutcome{Applied: true, Path: absPath, Action: action, Message: fmt.Sprintf("accepted hunk %d", req.HunkIndex)}, nil
	case "reject_hunk":
		if req.HunkIndex < 0 || req.HunkIndex >= len(matchedFile.Hunks) {
			return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("hunk index %d out of range", req.HunkIndex))
		}
		if err := ws.Review.RejectHunkByPath(absPath, effectiveRev, req.HunkIndex); err != nil {
			return mapReviewActionErr(err)
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: fmt.Sprintf("reject_hunk:%s#%d", matchedFile.RelPath, req.HunkIndex)})
		return muxrpc.ReviewDecisionOutcome{Applied: true, Path: absPath, Action: action, Message: fmt.Sprintf("rejected hunk %d", req.HunkIndex)}, nil
	case "undo_accept":
		ok, err := ws.Review.UndoAcceptByPath(absPath, effectiveRev)
		if err != nil {
			return mapReviewActionErr(err)
		}
		if !ok {
			return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeInvalidArgument, "no accepted baseline available to undo")
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: "undo_accept:" + matchedFile.RelPath})
		return muxrpc.ReviewDecisionOutcome{Applied: true, Path: absPath, Action: action, Message: "undid accept"}, nil
	default:
		return muxrpc.ReviewDecisionOutcome{}, appport.NewError(appport.CodeInvalidArgument, "invalid review action "+req.Action+" (expected accept|reject|accept_file|reject_file|accept_hunk|reject_hunk|undo_accept)")
	}
}
