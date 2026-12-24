package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/review"
)

const (
	reviewAbsentHash   = "absent"
	maxReviewHashBytes = 16 << 20 // 16 MiB cap prevents FIFO/huge-file DoS
)

func itemKindString(k ItemKind) string {
	switch k {
	case ItemUser:
		return "user"
	case ItemAssistant:
		return "assistant"
	case ItemThinking:
		return "thinking"
	case ItemToolCall:
		return "tool"
	case ItemSystem:
		return "system"
	case ItemError:
		return "error"
	default:
		return "system"
	}
}

func (m *WorkspaceManager) muxAgentSnapshot(req daemon.MuxAgentSnapshotRequest) (daemon.MuxAgentSnapshotResponse, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxAgentSnapshotResponse{}, err
	}
	if p == nil || p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxAgentSnapshotResponse{}, invalidControl("target pane is not an agent pane")
	}
	ag := p.Agent
	wsID, paneID, paneUID, daemonID := ws.ID, p.ID, p.UID, m.daemonID
	m.mu.RUnlock()

	snap := ag.Snapshot()
	items := make([]daemon.MuxTranscriptItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		items = append(items, daemon.MuxTranscriptItem{
			ID:         it.ID,
			Kind:       itemKindString(it.Kind),
			Text:       it.Text,
			Title:      it.Title,
			ToolName:   it.ToolName,
			ToolStatus: it.ToolStatus,
			Summary:    it.Summary,
			Detail:     it.Detail,
			Finished:   it.Finished,
			CreatedAt:  it.CreatedAt,
		})
	}
	perms := make([]daemon.MuxPermissionInfo, 0, len(snap.Permissions))
	for _, perm := range snap.Permissions {
		perms = append(perms, permissionToDTO(wsID, paneID, perm))
	}
	return daemon.MuxAgentSnapshotResponse{
		DaemonID:     daemonID,
		WorkspaceID:  wsID,
		PaneID:       paneID,
		PaneUID:      paneUID,
		SessionID:    snap.SessionID,
		InstanceID:   ag.InstanceID(),
		AgentID:      snap.AgentID,
		ProviderID:   snap.ProviderID,
		Model:        snap.Model,
		Mode:         snap.Mode,
		State:        snap.State,
		TurnActive:   snap.TurnActive,
		LastError:    snap.LastError,
		InputTokens:  snap.InputTokens,
		OutputTokens: snap.OutputTokens,
		CostUSD:      snap.CostUSD,
		Revision:     ag.Revision(),
		Items:        items,
		Permissions:  perms,
	}, nil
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
	if strings.TrimSpace(root) == "" || strings.TrimSpace(absPath) == "" {
		return false
	}
	canonRoot := daemon.CanonicalPath(root)
	cleanPath := filepath.Clean(absPath)
	parentCanon := daemon.CanonicalPath(filepath.Dir(cleanPath))
	target := filepath.Join(parentCanon, filepath.Base(cleanPath))
	rel, err := filepath.Rel(canonRoot, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// reviewSafeDiskHash hashes absPath on disk while enforcing workspace root
// containment, rejecting symlinks/FIFOs/non-regular files, bounding read size,
// and returning reviewAbsentHash ("absent") for non-existent files.
func reviewSafeDiskHash(root, absPath string) (string, error) {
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
	data, err := io.ReadAll(io.LimitReader(f, maxReviewHashBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxReviewHashBytes {
		return "", errors.New("review file exceeds maximum safe hash size")
	}
	return hashReviewBytes(data), nil
}

func formatReviewFileDiff(f *review.File) string {
	if f == nil {
		return ""
	}
	var b strings.Builder
	for _, h := range f.Hunks {
		oldCount := max(0, h.DisplayOldHi-h.DisplayOldLo)
		newCount := max(0, h.DisplayNewHi-h.DisplayNewLo)
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.DisplayOldLo+1, oldCount, h.DisplayNewLo+1, newCount)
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

func (m *WorkspaceManager) muxReviewList(req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
	ws, err := m.resolveReviewWorkspace(req.WorkspaceID)
	if err != nil {
		return daemon.MuxReviewListResponse{}, err
	}
	resp := daemon.MuxReviewListResponse{WorkspaceID: ws.ID}
	if ws.Review == nil {
		return resp, nil
	}
	ws.Review.mu.RLock()
	resp.StateGen = ws.Review.stateGen
	ws.Review.mu.RUnlock()
	for _, f := range ws.Review.Files() {
		status := "accepted"
		if f.Pending() {
			status = "pending"
		}
		// Hash the reviewed snapshot bytes so Diff and ContentHash always
		// represent the exact same reviewed content (preventing diff/hash tearing).
		contentHash := reviewSnapshotContentHash(f)
		resp.Files = append(resp.Files, daemon.MuxReviewFile{
			Path:        f.AbsPath,
			RelPath:     f.RelPath,
			Status:      status,
			Added:       f.Added,
			Removed:     f.Removed,
			Revision:    f.Rev,
			ContentHash: contentHash,
			Diff:        formatReviewFileDiff(f),
		})
	}
	return resp, nil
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
	cleanTarget := filepath.Clean(targetPath)
	slashTarget := filepath.ToSlash(cleanTarget)
	// Resolve relative/absolute path against tracked review files.
	absPath := targetPath
	var matchedFile *review.File
	for _, f := range ws.Review.Files() {
		if f.AbsPath == targetPath || filepath.Clean(f.AbsPath) == cleanTarget ||
			f.RelPath == targetPath || filepath.ToSlash(filepath.Clean(f.RelPath)) == slashTarget {
			absPath = f.AbsPath
			matchedFile = f
			break
		}
	}
	if matchedFile == nil {
		return daemon.MuxReviewDecideResponse{}, notFoundControl("reviewed file not found: " + targetPath)
	}
	matchedRev := matchedFile.Rev
	if req.ExpectedRevision != 0 && matchedRev != req.ExpectedRevision {
		return daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: "review revision changed since snapshot",
		}, staleControl("stale review revision")
	}
	expectedHash := strings.TrimSpace(req.ExpectedHash)
	if expectedHash == "" {
		expectedHash = reviewSnapshotContentHash(matchedFile)
	}
	if expectedHash != reviewSnapshotContentHash(matchedFile) {
		return daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: "review snapshot content changed since list",
		}, staleControl("stale review snapshot hash")
	}
	curHash, hashErr := reviewSafeDiskHash(ws.Root, absPath)
	if hashErr != nil {
		return daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: hashErr.Error(),
		}, staleControl("stale review file: " + hashErr.Error())
	}
	if curHash != expectedHash {
		return daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: "file content changed on disk since review snapshot",
		}, staleControl("stale review content hash")
	}

	effectiveRev := req.ExpectedRevision
	if effectiveRev == 0 {
		effectiveRev = matchedRev
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "accept":
		ok, err := ws.Review.AcceptFileByPath(absPath, effectiveRev)
		if err != nil {
			if errors.Is(err, ErrCheckoutChanged) || errors.Is(err, ErrFileChanged) {
				return daemon.MuxReviewDecideResponse{OK: false, Path: absPath, Action: action, Stale: true, Message: err.Error()}, staleControl("stale review: " + err.Error())
			}
			if errors.Is(err, ErrReviewReloading) {
				return daemon.MuxReviewDecideResponse{}, busyControl(err.Error())
			}
			return daemon.MuxReviewDecideResponse{}, invalidControl(err.Error())
		}
		if !ok {
			return daemon.MuxReviewDecideResponse{OK: false, Path: absPath, Action: action, Stale: true, Message: "review file no longer matches expected revision"}, staleControl("stale review revision")
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: "accept:" + matchedFile.RelPath})
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: "accepted"}, nil
	case "reject":
		if err := ws.Review.RejectFileByPath(absPath, effectiveRev); err != nil {
			if errors.Is(err, ErrCheckoutChanged) || errors.Is(err, ErrFileChanged) {
				return daemon.MuxReviewDecideResponse{OK: false, Path: absPath, Action: action, Stale: true, Message: err.Error()}, staleControl("stale review: " + err.Error())
			}
			if errors.Is(err, ErrReviewReloading) {
				return daemon.MuxReviewDecideResponse{}, busyControl(err.Error())
			}
			return daemon.MuxReviewDecideResponse{}, invalidControl(err.Error())
		}
		m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: "reject:" + matchedFile.RelPath})
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: "rejected"}, nil
	default:
		return daemon.MuxReviewDecideResponse{}, invalidControl("invalid review action " + req.Action + " (expected accept|reject)")
	}
}
