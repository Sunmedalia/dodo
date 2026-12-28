package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var _ appport.SurfaceDragPort = (*RPCClient)(nil)

// --- SurfaceDragPort ---

func (c *RPCClient) BreakPane(ctx context.Context, target, title string) (appport.TabActionResult, error) {
	var resp daemon.MuxBreakPaneResponse
	if err := c.control(ctx, daemon.ActionMuxBreakPane, daemon.MuxBreakPaneRequest{Target: target, Title: title}, &resp); err != nil {
		return appport.TabActionResult{}, mapRPCErr(err)
	}
	return appport.TabActionResult{
		OK:          resp.OK,
		WorkspaceID: resp.WorkspaceID,
		TabID:       resp.Tab.ID,
		TabRef:      resp.Tab.Ref,
		PaneID:      resp.Pane.PaneID,
		PaneRef:     resp.Pane.Ref,
		PaneUID:     resp.Pane.UID,
	}, nil
}

func (c *RPCClient) JoinPane(ctx context.Context, req appport.JoinPaneRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxJoinPane, daemon.MuxJoinPaneRequest{
		Source: req.Source,
		Target: req.Target,
		Axis:   req.Axis,
		Ratio:  req.Ratio,
		Before: req.Before,
	}, nil))
}

func (c *RPCClient) MovePaneToRootSplit(ctx context.Context, req appport.RootSplitMoveRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxMovePaneRoot, daemon.MuxRootSplitMoveRequest(req), nil))
}

func (c *RPCClient) MergeTabIntoPane(ctx context.Context, req appport.MergeTabRequest) error {
	return mapRPCErr(c.control(ctx, daemon.ActionMuxMergeTab, daemon.MuxMergeTabRequest(req), nil))
}
