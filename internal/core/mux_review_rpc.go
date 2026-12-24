package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/review"
	"dodo/internal/workspace"
)

const (
	reviewAbsentHash   = "absent"
	maxReviewHashBytes = 16 << 20 // 16 MiB cap prevents FIFO/huge-file DoS
	maxReviewPageBytes = 3 << 20  // Leave space for the daemon envelope and page metadata.
)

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
	canonRoot := daemon.CanonicalPath(root)
	cleanPath := filepath.Clean(absPath)
	// Walk existing ancestor path to detect dangling symlink components under root.
	dir := filepath.Dir(cleanPath)
	parentCanon := daemon.CanonicalPath(dir)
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

func buildReviewHunks(f *review.File) ([]daemon.MuxReviewHunk, int, int) {
	if f == nil {
		return nil, 0, 0
	}
	oldLines := splitReviewTextLines(f.BaseText)
	newLines := splitReviewTextLines(f.CurrText)
	totalOld, totalNew := len(oldLines), len(newLines)
	if len(f.Hunks) == 0 {
		return nil, totalOld, totalNew
	}
	hunks := make([]daemon.MuxReviewHunk, 0, len(f.Hunks))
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

		lines := make([]daemon.MuxReviewDiffLine, 0, len(h.Rows))
		for _, row := range h.Rows {
			if row.Removed {
				lines = append(lines, daemon.MuxReviewDiffLine{
					Kind:    "del",
					OldLine: row.OldNum,
					Text:    row.OldLine,
				})
			}
			if row.Added {
				lines = append(lines, daemon.MuxReviewDiffLine{
					Kind:    "add",
					NewLine: row.NewNum,
					Text:    row.NewLine,
				})
			}
			if !row.Removed && !row.Added {
				lines = append(lines, daemon.MuxReviewDiffLine{
					Kind:    "context",
					OldLine: row.OldNum,
					NewLine: row.NewNum,
					Text:    row.NewLine,
				})
			}
		}
		hunks = append(hunks, daemon.MuxReviewHunk{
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

func (m *WorkspaceManager) resolveReviewWorkspace(wsID int) (*Workspace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if wsID > 0 {
		if ws := m.workspaceByIDLocked(wsID); ws != nil {
			return ws, nil
		}
		return nil, notFoundControl(fmt.Sprintf("workspace %d not found", wsID))
	}
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return nil, notFoundControl("no active workspace")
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

func (m *WorkspaceManager) muxReviewList(req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
	ws, err := m.resolveReviewWorkspace(req.WorkspaceID)
	if err != nil {
		return daemon.MuxReviewListResponse{}, err
	}
	resp := daemon.MuxReviewListResponse{WorkspaceID: ws.ID}
	if ws.Review == nil {
		return resp, nil
	}
	stateGen, files := ws.Review.SnapshotFiles()
	resp.StateGen = stateGen
	if req.FileOffset < 0 || req.ByteOffset < 0 {
		return resp, invalidControl("invalid review cursor")
	}
	if req.FileOffset != 0 || req.ByteOffset != 0 {
		if req.ExpectedStateGen != stateGen {
			return resp, staleControl("review changed while reading pages")
		}
		if req.FileOffset >= len(files) {
			return resp, invalidControl("invalid review cursor")
		}
	}
	remaining := maxReviewPageBytes
	for i := req.FileOffset; i < len(files); i++ {
		f := files[i]
		status := "accepted"
		if f.Pending() {
			status = "pending"
		}
		// Hash the reviewed snapshot bytes so Diff and ContentHash always
		// represent the exact same reviewed content (preventing diff/hash tearing).
		contentHash := reviewSnapshotContentHash(f)
		hunks, totalOld, totalNew := buildReviewHunks(f)
		file := daemon.MuxReviewFile{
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
		// Count JSON escapes, line metadata and both representations of the diff.
		raw, err := json.Marshal(file)
		if err != nil {
			return resp, err
		}
		if len(raw)+1 > remaining && len(resp.Files) > 0 {
			resp.NextFile = i
			break
		}
		if len(raw)+1 > maxReviewPageBytes || req.ByteOffset != 0 {
			if req.ByteOffset >= len(raw) {
				return resp, invalidControl("invalid review byte offset")
			}
			// []byte is base64 encoded on the wire. Split even a single long
			// line losslessly, and never present a partial hunk as actionable.
			end := min(len(raw), req.ByteOffset+maxReviewPageBytes*3/4)
			resp.FileChunk = raw[req.ByteOffset:end]
			if end < len(raw) {
				resp.NextFile, resp.NextByte = i, end
			} else if i+1 < len(files) {
				resp.NextFile = i + 1
			}
			break
		}
		remaining -= len(raw) + 1
		resp.Files = append(resp.Files, file)
	}
	return resp, nil
}

func (m *WorkspaceManager) muxReviewContext(req daemon.MuxReviewContextRequest) (daemon.MuxReviewContextResponse, error) {
	ws, err := m.resolveReviewWorkspace(req.WorkspaceID)
	if err != nil {
		return daemon.MuxReviewContextResponse{}, err
	}
	if ws.Review == nil {
		return daemon.MuxReviewContextResponse{}, notFoundControl("workspace has no review controller")
	}
	targetPath := strings.TrimSpace(req.Path)
	if targetPath == "" {
		return daemon.MuxReviewContextResponse{}, invalidControl("path is required")
	}
	f, absPath := findTrackedReviewFile(ws.Review, targetPath)
	if f == nil {
		return daemon.MuxReviewContextResponse{}, notFoundControl("reviewed file not found: " + targetPath)
	}
	if req.HunkIndex < 0 || req.HunkIndex >= len(f.Hunks) {
		return daemon.MuxReviewContextResponse{}, invalidControl(fmt.Sprintf("hunk index %d out of range [0,%d)", req.HunkIndex, len(f.Hunks)))
	}
	dir := strings.ToLower(strings.TrimSpace(req.Direction))
	if dir == "" {
		dir = "both"
	}
	if dir != "up" && dir != "down" && dir != "both" {
		return daemon.MuxReviewContextResponse{}, invalidControl("invalid direction " + req.Direction + " (use up|down|both)")
	}
	count := req.Lines
	if count <= 0 {
		count = 20
	}
	if count > 200 {
		count = 200
	}
	if f.TooLarge {
		return daemon.MuxReviewContextResponse{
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

	resp := daemon.MuxReviewContextResponse{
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
			resp.Above = append(resp.Above, daemon.MuxReviewDiffLine{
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
			resp.Below = append(resp.Below, daemon.MuxReviewDiffLine{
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

func staleReviewErr(resp daemon.MuxReviewDecideResponse, msg string) (daemon.MuxReviewDecideResponse, error) {
	ce := &daemon.ControlError{Code: daemon.CodeControlStale, Message: msg}
	if raw, err := json.Marshal(resp); err == nil {
		ce.Payload = raw
	}
	return resp, ce
}

func (m *WorkspaceManager) muxReviewDecide(req daemon.MuxReviewDecideRequest) (daemon.MuxReviewDecideResponse, error) {
	ws, err := m.resolveReviewWorkspace(req.WorkspaceID)
	if err != nil {
		return daemon.MuxReviewDecideResponse{}, err
	}
	if ws.Review == nil {
		return daemon.MuxReviewDecideResponse{}, notFoundControl("workspace has no review controller")
	}
	targetPath := strings.TrimSpace(req.Path)
	if targetPath == "" {
		return daemon.MuxReviewDecideResponse{}, invalidControl("path is required")
	}
	matchedFile, absPath := findTrackedReviewFile(ws.Review, targetPath)
	if matchedFile == nil {
		return daemon.MuxReviewDecideResponse{}, notFoundControl("reviewed file not found: " + targetPath)
	}
	matchedRev := matchedFile.Rev
	if req.ExpectedRevision != 0 && matchedRev != req.ExpectedRevision {
		return staleReviewErr(daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: "review revision changed since snapshot",
		}, "stale review revision")
	}
	expectedHash := strings.TrimSpace(req.ExpectedHash)
	if expectedHash == "" {
		expectedHash = reviewSnapshotContentHash(matchedFile)
	}
	if expectedHash != reviewSnapshotContentHash(matchedFile) {
		return staleReviewErr(daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: "review snapshot content changed since list",
		}, "stale review snapshot hash")
	}
	curHash, hashErr := reviewSafeDiskHash(ws.Root, absPath, matchedFile.Binary)
	if hashErr != nil {
		return staleReviewErr(daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: hashErr.Error(),
		}, "stale review file: "+hashErr.Error())
	}
	if curHash != expectedHash {
		return staleReviewErr(daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: "file content changed on disk since review snapshot",
		}, "stale review content hash")
	}

	effectiveRev := req.ExpectedRevision
	if effectiveRev == 0 {
		effectiveRev = matchedRev
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	mapReviewActionErr := func(err error) (daemon.MuxReviewDecideResponse, error) {
		if errors.Is(err, ErrCheckoutChanged) || errors.Is(err, ErrFileChanged) {
			return staleReviewErr(daemon.MuxReviewDecideResponse{OK: false, Path: absPath, Action: action, Stale: true, Message: err.Error()}, "stale review: "+err.Error())
		}
		if errors.Is(err, ErrReviewReloading) {
			return daemon.MuxReviewDecideResponse{}, busyControl(err.Error())
		}
		return daemon.MuxReviewDecideResponse{}, invalidControl(err.Error())
	}

	switch action {
	case "accept", "accept_file":
		ok, err := ws.Review.AcceptFileByPath(absPath, effectiveRev)
		if err != nil {
			return mapReviewActionErr(err)
		}
		if !ok {
			return staleReviewErr(daemon.MuxReviewDecideResponse{
				OK:      false,
				Path:    absPath,
				Action:  action,
				Stale:   true,
				Message: "review file no longer matches expected revision",
			}, "stale review revision")
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: action + ":" + matchedFile.RelPath})
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: "accepted"}, nil
	case "reject", "reject_file":
		if err := ws.Review.RejectFileByPath(absPath, effectiveRev); err != nil {
			return mapReviewActionErr(err)
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: action + ":" + matchedFile.RelPath})
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: "rejected"}, nil
	case "accept_hunk":
		if req.HunkIndex < 0 || req.HunkIndex >= len(matchedFile.Hunks) {
			return daemon.MuxReviewDecideResponse{}, invalidControl(fmt.Sprintf("hunk index %d out of range", req.HunkIndex))
		}
		ok, err := ws.Review.AcceptHunkByPath(absPath, effectiveRev, req.HunkIndex)
		if err != nil {
			return mapReviewActionErr(err)
		}
		if !ok {
			return staleReviewErr(daemon.MuxReviewDecideResponse{
				OK:      false,
				Path:    absPath,
				Action:  action,
				Stale:   true,
				Message: "review hunk could not be accepted",
			}, "stale review hunk")
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: fmt.Sprintf("accept_hunk:%s#%d", matchedFile.RelPath, req.HunkIndex)})
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: fmt.Sprintf("accepted hunk %d", req.HunkIndex)}, nil
	case "reject_hunk":
		if req.HunkIndex < 0 || req.HunkIndex >= len(matchedFile.Hunks) {
			return daemon.MuxReviewDecideResponse{}, invalidControl(fmt.Sprintf("hunk index %d out of range", req.HunkIndex))
		}
		if err := ws.Review.RejectHunkByPath(absPath, effectiveRev, req.HunkIndex); err != nil {
			return mapReviewActionErr(err)
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: fmt.Sprintf("reject_hunk:%s#%d", matchedFile.RelPath, req.HunkIndex)})
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: fmt.Sprintf("rejected hunk %d", req.HunkIndex)}, nil
	case "undo_accept":
		ok, err := ws.Review.UndoAcceptByPath(absPath, effectiveRev)
		if err != nil {
			return mapReviewActionErr(err)
		}
		if !ok {
			return daemon.MuxReviewDecideResponse{}, invalidControl("no accepted baseline available to undo")
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: "undo_accept:" + matchedFile.RelPath})
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: "undid accept"}, nil
	default:
		return daemon.MuxReviewDecideResponse{}, invalidControl("invalid review action " + req.Action + " (expected accept|reject|accept_file|reject_file|accept_hunk|reject_hunk|undo_accept)")
	}
}
