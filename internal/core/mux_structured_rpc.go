package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"dodo/internal/daemon"
	"dodo/internal/review"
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

func reviewDiskContentHash(absPath string) string {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func formatReviewFileDiff(f *review.File) string {
	if f == nil {
		return ""
	}
	var b strings.Builder
	for _, h := range f.Hunks {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.BaseStartLine+1, h.BaseLineCount, h.CurrStartLine+1, h.CurrLineCount)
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
		status := "pending"
		if len(f.Hunks) == 0 {
			status = "accepted"
		}
		resp.Files = append(resp.Files, daemon.MuxReviewFile{
			Path:        f.AbsPath,
			RelPath:     f.RelPath,
			Status:      status,
			Added:       f.Added,
			Removed:     f.Removed,
			Revision:    f.Rev,
			ContentHash: reviewDiskContentHash(f.AbsPath),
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
	// Resolve relative path against tracked review files.
	absPath := targetPath
	var matchedRev uint64
	found := false
	for _, f := range ws.Review.Files() {
		if f.AbsPath == targetPath || f.RelPath == targetPath {
			absPath = f.AbsPath
			matchedRev = f.Rev
			found = true
			break
		}
	}
	if !found {
		return daemon.MuxReviewDecideResponse{}, notFoundControl("reviewed file not found: " + targetPath)
	}
	if req.ExpectedRevision != 0 && matchedRev != req.ExpectedRevision {
		return daemon.MuxReviewDecideResponse{
			OK:      false,
			Path:    absPath,
			Action:  req.Action,
			Stale:   true,
			Message: "review revision changed since snapshot",
		}, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "stale review revision"}
	}
	if expectedHash := strings.TrimSpace(req.ExpectedHash); expectedHash != "" {
		if curHash := reviewDiskContentHash(absPath); curHash != expectedHash {
			return daemon.MuxReviewDecideResponse{
				OK:      false,
				Path:    absPath,
				Action:  req.Action,
				Stale:   true,
				Message: "file content changed on disk since review snapshot",
			}, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "stale review content hash"}
		}
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "accept":
		ok, err := ws.Review.AcceptFileByPath(absPath, req.ExpectedRevision)
		if err != nil {
			if errors.Is(err, ErrCheckoutChanged) || errors.Is(err, ErrFileChanged) {
				return daemon.MuxReviewDecideResponse{OK: false, Path: absPath, Action: action, Stale: true, Message: err.Error()}, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: err.Error()}
			}
			return daemon.MuxReviewDecideResponse{}, invalidControl(err.Error())
		}
		if !ok {
			return daemon.MuxReviewDecideResponse{OK: false, Path: absPath, Action: action, Stale: true, Message: "review file no longer matches expected revision"}, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "stale review revision"}
		}
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: "accepted"}, nil
	case "reject":
		if err := ws.Review.RejectFileByPath(absPath, req.ExpectedRevision); err != nil {
			if errors.Is(err, ErrCheckoutChanged) || errors.Is(err, ErrFileChanged) {
				return daemon.MuxReviewDecideResponse{OK: false, Path: absPath, Action: action, Stale: true, Message: err.Error()}, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: err.Error()}
			}
			return daemon.MuxReviewDecideResponse{}, invalidControl(err.Error())
		}
		return daemon.MuxReviewDecideResponse{OK: true, Path: absPath, Action: action, Message: "rejected"}, nil
	default:
		return daemon.MuxReviewDecideResponse{}, invalidControl("invalid review action " + req.Action + " (expected accept|reject)")
	}
}
