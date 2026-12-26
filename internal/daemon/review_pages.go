package daemon

import (
	"context"
	"encoding/json"
	"errors"
)

// CollectReviewPages assembles a consistent snapshot for local and RPC callers.
// A continuation is always pinned to the initial workspace and review generation.
func CollectReviewPages(ctx context.Context, workspaceID int, fetch func(MuxReviewListRequest) (MuxReviewListResponse, error)) (MuxReviewListResponse, error) {
	req := MuxReviewListRequest{WorkspaceID: workspaceID}
	var out MuxReviewListResponse
	var partial []byte
	for {
		if ctx != nil && ctx.Err() != nil {
			return MuxReviewListResponse{}, ctx.Err()
		}
		page, err := fetch(req)
		if err != nil {
			return MuxReviewListResponse{}, err
		}
		if req.FileOffset == 0 && req.ByteOffset == 0 {
			out.WorkspaceID, out.StateGen = page.WorkspaceID, page.StateGen
			out.Reloading = page.Reloading
			out.Issues = append([]MuxReviewIssue(nil), page.Issues...)
		} else if out.WorkspaceID != page.WorkspaceID || out.StateGen != page.StateGen {
			return MuxReviewListResponse{}, &ControlError{Code: CodeControlStale, Message: "review changed while reading pages"}
		}
		out.Files = append(out.Files, page.Files...)
		if len(page.FileChunk) > 0 {
			partial = append(partial, page.FileChunk...)
			if page.NextByte == 0 {
				var file MuxReviewFile
				if err := json.Unmarshal(partial, &file); err != nil {
					return MuxReviewListResponse{}, err
				}
				out.Files = append(out.Files, file)
				partial = nil
			}
		}
		if page.NextByte == 0 && page.NextFile == 0 && len(partial) == 0 {
			return out, nil
		}
		if page.NextFile != len(out.Files) || page.NextByte != len(partial) ||
			(page.NextFile == req.FileOffset && page.NextByte <= req.ByteOffset) {
			return MuxReviewListResponse{}, errors.New("invalid review pagination cursor")
		}
		req = MuxReviewListRequest{WorkspaceID: out.WorkspaceID, ExpectedStateGen: out.StateGen, FileOffset: page.NextFile, ByteOffset: page.NextByte}
	}
}
