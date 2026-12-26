package muxrpc

import (
	"context"
	"encoding/json"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// maxReviewPageBytes caps each mux.review.list wire page so every response fits
// comfortably inside a single daemon frame alongside envelope and page metadata.
const maxReviewPageBytes = 3 << 20

// ReviewSnapshotHandle represents an immutable, lazily materialized review
// snapshot for one workspace. Callers validate cursors and StateGen against
// FileCount before materializing only the files needed for the current page.
type ReviewSnapshotHandle struct {
	WorkspaceID int
	HasReview   bool
	StateGen    uint64
	Reloading   bool
	Issues      []appport.ReviewIssue
	FileCount   int
	FileAt      func(index int) appport.ReviewFileSummary
}

// ReviewDecisionOutcome carries the domain outcome of a file or hunk review
// decision, including whether precondition checks rejected it as stale.
type ReviewDecisionOutcome struct {
	Applied bool
	Path    string
	Action  string
	Stale   bool
	Message string
}

// ReviewBackend exposes transport-free structured review queries and decisions.
type ReviewBackend interface {
	OpenReviewSnapshot(workspaceID int) (ReviewSnapshotHandle, error)
	ExpandReviewContext(req appport.ReviewContextRequest) (appport.ReviewHunkContext, error)
	DecideReview(req appport.ReviewHunkDecision) (ReviewDecisionOutcome, error)
}

// ReviewHandler owns daemon wire DTO translation, pagination/chunking, and
// stale-precondition ControlError payload framing for review RPCs.
type ReviewHandler struct {
	backend      ReviewBackend
	maxPageBytes int
}

// NewReviewHandler constructs a daemon wire adapter for structured review RPCs.
func NewReviewHandler(backend ReviewBackend) *ReviewHandler {
	return &ReviewHandler{backend: backend, maxPageBytes: maxReviewPageBytes}
}

func (h *ReviewHandler) pageLimit() int {
	if h != nil && h.maxPageBytes > 0 {
		return h.maxPageBytes
	}
	return maxReviewPageBytes
}

func reviewLinesToDTO(lines []appport.ReviewDiffLine) []daemon.MuxReviewDiffLine {
	if len(lines) == 0 {
		return nil
	}
	out := make([]daemon.MuxReviewDiffLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, daemon.MuxReviewDiffLine{
			Kind:    l.Kind,
			OldLine: l.OldLine,
			NewLine: l.NewLine,
			Text:    l.Text,
		})
	}
	return out
}

func reviewFileToDTO(f appport.ReviewFileSummary) daemon.MuxReviewFile {
	var hunks []daemon.MuxReviewHunk
	if len(f.Hunks) > 0 {
		hunks = make([]daemon.MuxReviewHunk, 0, len(f.Hunks))
		for _, hk := range f.Hunks {
			hunks = append(hunks, daemon.MuxReviewHunk{
				Index:        hk.Index,
				ID:           hk.ID,
				Status:       hk.Status,
				OldStart:     hk.OldStart,
				OldCount:     hk.OldCount,
				NewStart:     hk.NewStart,
				NewCount:     hk.NewCount,
				Added:        hk.Added,
				Removed:      hk.Removed,
				Header:       hk.Header,
				Lines:        reviewLinesToDTO(hk.Lines),
				ContextAbove: hk.ContextAbove,
				ContextBelow: hk.ContextBelow,
			})
		}
	}
	return daemon.MuxReviewFile{
		Path:          f.Path,
		RelPath:       f.RelPath,
		Status:        f.Status,
		Added:         f.Added,
		Removed:       f.Removed,
		Revision:      f.Revision,
		ContentHash:   f.ContentHash,
		Diff:          f.Diff,
		Hunks:         hunks,
		TotalOldLines: f.TotalOldLines,
		TotalNewLines: f.TotalNewLines,
		CanUndo:       f.CanUndo,
	}
}

// ReviewList handles `mux.review.list` including frame-safe page chunking and
// stateGen cursor validation, materializing files lazily only for the active page.
func (h *ReviewHandler) ReviewList(req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxReviewListResponse{}, InvalidControl("review service unavailable")
	}
	snap, err := h.backend.OpenReviewSnapshot(req.WorkspaceID)
	if err != nil {
		return daemon.MuxReviewListResponse{}, MapDomainError(err)
	}
	resp := daemon.MuxReviewListResponse{
		WorkspaceID: snap.WorkspaceID,
		StateGen:    snap.StateGen,
		Reloading:   snap.Reloading,
		Issues:      append([]daemon.MuxReviewIssue(nil), snap.Issues...),
	}
	if !snap.HasReview {
		return resp, nil
	}

	if req.FileOffset < 0 || req.ByteOffset < 0 {
		return resp, InvalidControl("invalid review cursor")
	}
	if req.FileOffset != 0 || req.ByteOffset != 0 {
		if req.ExpectedStateGen != snap.StateGen {
			return resp, StaleControl("review changed while reading pages")
		}
		if req.FileOffset >= snap.FileCount {
			return resp, InvalidControl("invalid review cursor")
		}
	}
	if snap.FileCount == 0 {
		return resp, nil
	}
	if snap.FileAt == nil {
		return resp, InvalidControl("review snapshot reader unavailable")
	}
	pageLimit := h.pageLimit()
	remaining := pageLimit
	for i := req.FileOffset; i < snap.FileCount; i++ {
		file := reviewFileToDTO(snap.FileAt(i))
		// Count JSON escapes, line metadata and both representations of the diff.
		raw, err := json.Marshal(file)
		if err != nil {
			return resp, err
		}
		if len(raw)+1 > remaining && len(resp.Files) > 0 {
			resp.NextFile = i
			break
		}
		if len(raw)+1 > pageLimit || req.ByteOffset != 0 {
			if req.ByteOffset >= len(raw) {
				return resp, InvalidControl("invalid review byte offset")
			}
			// []byte is base64 encoded on the wire. Split even a single long
			// line losslessly, and never present a partial hunk as actionable.
			chunkSize := max(1, pageLimit*3/4)
			end := min(len(raw), req.ByteOffset+chunkSize)
			resp.FileChunk = raw[req.ByteOffset:end]
			if end < len(raw) {
				resp.NextFile, resp.NextByte = i, end
			} else if i+1 < snap.FileCount {
				resp.NextFile = i + 1
			}
			break
		}
		remaining -= len(raw) + 1
		resp.Files = append(resp.Files, file)
	}
	return resp, nil
}

// ReviewContext handles `mux.review.context`.
func (h *ReviewHandler) ReviewContext(req daemon.MuxReviewContextRequest) (daemon.MuxReviewContextResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxReviewContextResponse{}, InvalidControl("review service unavailable")
	}
	res, err := h.backend.ExpandReviewContext(appport.ReviewContextRequest{
		WorkspaceID: req.WorkspaceID,
		Path:        req.Path,
		HunkIndex:   req.HunkIndex,
		Direction:   req.Direction,
		Lines:       req.Lines,
		Offset:      req.Offset,
	})
	if err != nil {
		return daemon.MuxReviewContextResponse{}, MapDomainError(err)
	}
	return daemon.MuxReviewContextResponse{
		WorkspaceID:    res.WorkspaceID,
		Path:           res.Path,
		HunkIndex:      res.HunkIndex,
		Direction:      res.Direction,
		Above:          reviewLinesToDTO(res.Above),
		Below:          reviewLinesToDTO(res.Below),
		RemainingAbove: res.RemainingAbove,
		RemainingBelow: res.RemainingBelow,
	}, nil
}

// ReviewDecide handles `mux.review.decide`, preserving stale response payloads
// inside ControlError.Payload.
func (h *ReviewHandler) ReviewDecide(req daemon.MuxReviewDecideRequest) (daemon.MuxReviewDecideResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxReviewDecideResponse{}, InvalidControl("review service unavailable")
	}
	out, err := h.backend.DecideReview(appport.ReviewHunkDecision{
		WorkspaceID:      req.WorkspaceID,
		Path:             req.Path,
		HunkIndex:        req.HunkIndex,
		Action:           req.Action,
		ExpectedRevision: req.ExpectedRevision,
		ExpectedHash:     req.ExpectedHash,
	})
	resp := daemon.MuxReviewDecideResponse{
		OK:      out.Applied,
		Path:    out.Path,
		Action:  out.Action,
		Stale:   out.Stale,
		Message: out.Message,
	}
	if err != nil {
		if out.Stale {
			return resp, ControlErrorWithPayload(daemon.CodeControlStale, ErrorMessage(err), resp)
		}
		return daemon.MuxReviewDecideResponse{}, MapDomainError(err)
	}
	return resp, nil
}

// RegisterReviewHandlers registers structured file review RPC actions on r.
func RegisterReviewHandlers(r *Router, backend ReviewBackend) {
	h := NewReviewHandler(backend)
	HandleTyped(r, daemon.ActionMuxReviewList, func(_ context.Context, req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
		return h.ReviewList(req)
	})
	HandleTyped(r, daemon.ActionMuxReviewDecide, func(_ context.Context, req daemon.MuxReviewDecideRequest) (daemon.MuxReviewDecideResponse, error) {
		return h.ReviewDecide(req)
	})
	HandleTyped(r, daemon.ActionMuxReviewContext, func(_ context.Context, req daemon.MuxReviewContextRequest) (daemon.MuxReviewContextResponse, error) {
		return h.ReviewContext(req)
	})
}
