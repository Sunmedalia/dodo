package server

import (
	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/core/reviewctrl"
	"dodo/internal/server/muxrpc"
)

// OpenReviewSnapshot captures an immutable review file list handle for workspaceID
// without hashing or formatting diffs until each file is requested by index.
func (d *ControlDispatcher) OpenReviewSnapshot(workspaceID int) (muxrpc.ReviewSnapshotHandle, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.ReviewSnapshotHandle{}, err
	}
	wsID, _, rev, err := d.k.WorkspaceReview(workspaceID)
	if err != nil {
		return muxrpc.ReviewSnapshotHandle{}, err
	}
	if rev == nil {
		return muxrpc.ReviewSnapshotHandle{WorkspaceID: wsID}, nil
	}
	stateGen, files, issues, reloading := rev.SnapshotState()
	outIssues := make([]appport.ReviewIssue, 0, len(issues))
	for _, iss := range issues {
		outIssues = append(outIssues, appport.ReviewIssue{
			Path:   iss.Path,
			Reason: iss.Reason,
		})
	}
	return muxrpc.ReviewSnapshotHandle{
		WorkspaceID: wsID,
		HasReview:   true,
		StateGen:    stateGen,
		Reloading:   reloading,
		Issues:      outIssues,
		FileCount:   len(files),
		FileAt: func(index int) appport.ReviewFileSummary {
			return reviewctrl.BuildFileSummary(files[index])
		},
	}, nil
}

// ListReviewSnapshot returns an immutable, transport-free review snapshot for workspaceID.
func (d *ControlDispatcher) ListReviewSnapshot(workspaceID int) (appport.ReviewSnapshot, error) {
	handle, err := d.OpenReviewSnapshot(workspaceID)
	if err != nil {
		return appport.ReviewSnapshot{}, err
	}
	out := appport.ReviewSnapshot{
		WorkspaceID: handle.WorkspaceID,
		StateGen:    handle.StateGen,
		Reloading:   handle.Reloading,
		Issues:      append([]appport.ReviewIssue(nil), handle.Issues...),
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
func (d *ControlDispatcher) ExpandReviewContext(req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	if err := d.requireReady(); err != nil {
		return appport.ReviewHunkContext{}, err
	}
	wsID, _, rev, err := d.k.WorkspaceReview(req.WorkspaceID)
	if err != nil {
		return appport.ReviewHunkContext{}, err
	}
	return reviewctrl.ExpandContext(rev, wsID, req)
}

// DecideReview applies a file-level or hunk-level review decision with
// optimistic revision and on-disk content-hash precondition checks.
func (d *ControlDispatcher) DecideReview(req appport.ReviewHunkDecision) (muxrpc.ReviewDecisionOutcome, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.ReviewDecisionOutcome{}, err
	}
	wsID, root, rev, err := d.k.WorkspaceReview(req.WorkspaceID)
	if err != nil {
		return muxrpc.ReviewDecisionOutcome{}, err
	}
	out, err := reviewctrl.Decide(rev, root, req)
	if out.Applied && out.EventDetail != "" {
		d.k.PublishEvent(events.Event{Type: "review.updated", WorkspaceID: wsID, Detail: out.EventDetail})
	}
	return muxrpc.ReviewDecisionOutcome{
		Applied: out.Applied,
		Path:    out.Path,
		Action:  out.Action,
		Stale:   out.Stale,
		Message: out.Message,
	}, err
}
