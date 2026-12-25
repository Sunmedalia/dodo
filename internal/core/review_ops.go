package core

import (
	"fmt"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/core/muxrpc"
	"dodo/internal/core/reviewctrl"
)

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
			return reviewctrl.BuildFileSummary(files[index])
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
	return reviewctrl.ExpandContext(ws.Review, ws.ID, req)
}

// DecideReview applies a file-level or hunk-level review decision with
// optimistic revision and on-disk content-hash precondition checks.
func (mx *muxService) DecideReview(req appport.ReviewHunkDecision) (muxrpc.ReviewDecisionOutcome, error) {
	ws, err := mx.resolveReviewWorkspace(req.WorkspaceID)
	if err != nil {
		return muxrpc.ReviewDecisionOutcome{}, err
	}
	out, err := reviewctrl.Decide(ws.Review, ws.Root, req)
	if out.Applied && out.EventDetail != "" {
		mx.m.publishEvent(events.Event{Type: "review.updated", WorkspaceID: ws.ID, Detail: out.EventDetail})
	}
	return muxrpc.ReviewDecisionOutcome{
		Applied: out.Applied,
		Path:    out.Path,
		Action:  out.Action,
		Stale:   out.Stale,
		Message: out.Message,
	}, err
}
