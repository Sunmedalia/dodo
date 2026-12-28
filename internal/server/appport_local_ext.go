package server

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/server/muxrpc"
)

var _ appport.SurfaceDragPort = (*localAppClient)(nil)

// --- SurfaceDragPort ---

func (c *localAppClient) BreakPane(ctx context.Context, target, title string) (appport.TabActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.TabActionResult{}, err
	}
	res, err := c.disp.BreakPaneDomain(muxrpc.BreakPaneRequest{Target: target, Title: title})
	if err != nil {
		return appport.TabActionResult{}, mapControlErr(err)
	}
	return appport.TabActionResult{
		OK:          res.OK,
		WorkspaceID: res.WorkspaceID,
		TabID:       res.Tab.ID,
		TabRef:      res.Tab.Ref,
		PaneID:      res.Pane.PaneID,
		PaneRef:     res.Pane.Ref,
		PaneUID:     res.Pane.UID,
	}, nil
}

func (c *localAppClient) JoinPane(ctx context.Context, req appport.JoinPaneRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	_, err := c.disp.JoinPaneDomain(muxrpc.JoinPaneRequest{
		Source: req.Source,
		Target: req.Target,
		Axis:   req.Axis,
		Ratio:  req.Ratio,
		Before: req.Before,
	})
	return mapControlErr(err)
}

func (c *localAppClient) MovePaneToRootSplit(ctx context.Context, req appport.RootSplitMoveRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.MovePaneToRootSplitDomain(req))
}

func (c *localAppClient) MergeTabIntoPane(ctx context.Context, req appport.MergeTabRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	return mapControlErr(c.disp.MergeTabIntoPaneDomain(req))
}
