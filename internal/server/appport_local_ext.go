package server

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/server/muxrpc"
)

var (
	_ appport.AgentAdvancedPort = (*localAppClient)(nil)
	_ appport.SurfaceDragPort   = (*localAppClient)(nil)
)

// --- AgentAdvancedPort ---

func (c *localAppClient) SetAgentEffort(ctx context.Context, target, effort string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "effort", Value: effort})
}

func (c *localAppClient) SetAgentVerify(ctx context.Context, target, policy string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "verify", Value: policy})
}

func (c *localAppClient) SwitchAgentBackend(ctx context.Context, target, agentID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "switch", Value: agentID})
}

func (c *localAppClient) AgentRunMode(ctx context.Context, req appport.AgentRunModeRequest) (appport.AgentActionResult, error) {
	cp := req
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: req.Target, Op: "run_mode", RunMode: &cp})
}

func (c *localAppClient) RewindAgentWithOptions(ctx context.Context, req appport.RewindOptionsRequest) (appport.AgentActionResult, error) {
	rf := req.RestoreFiles
	return c.agentAction(ctx, muxrpc.AgentOpRequest{
		Target:       req.Target,
		Op:           "rewind",
		Value:        req.CheckpointID,
		RestoreFiles: &rf,
	})
}

func (c *localAppClient) SearchAgentSessions(ctx context.Context, target, query string, allWorkspaces bool, limit int) ([]appport.AgentSessionSearchHit, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.disp.ExecuteAgentOp(ctx, muxrpc.AgentOpRequest{
		Target:        target,
		Op:            "search_sessions",
		Value:         query,
		AllWorkspaces: allWorkspaces,
		Limit:         limit,
	})
	if err != nil {
		return nil, mapControlErr(err)
	}
	if resp.SearchHits == nil {
		return []appport.AgentSessionSearchHit{}, nil
	}
	return resp.SearchHits, nil
}

func (c *localAppClient) ListSlashCommands(ctx context.Context, target string) ([]appport.SlashCommandInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.disp.ExecuteAgentOp(ctx, muxrpc.AgentOpRequest{Target: target, Op: "slash_commands"})
	if err != nil {
		return nil, mapControlErr(err)
	}
	if resp.SlashCommands == nil {
		return []appport.SlashCommandInfo{}, nil
	}
	return resp.SlashCommands, nil
}

func (c *localAppClient) MCPStatus(ctx context.Context, target string) ([]appport.MCPServerStatusInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.disp.ExecuteAgentOp(ctx, muxrpc.AgentOpRequest{Target: target, Op: "mcp_status"})
	if err != nil {
		return nil, mapControlErr(err)
	}
	if resp.MCPServers == nil {
		return []appport.MCPServerStatusInfo{}, nil
	}
	return resp.MCPServers, nil
}

func (c *localAppClient) ReconnectMCPServer(ctx context.Context, target, serverID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "mcp_reconnect", Value: serverID})
}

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
