package client

import (
	"context"
	"slices"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var (
	_ appport.AgentAdvancedPort = (*RPCClient)(nil)
	_ appport.AgentParityPort   = (*RPCClient)(nil)
	_ appport.SurfaceDragPort   = (*RPCClient)(nil)
)

// --- AgentAdvancedPort ---

func (c *RPCClient) SetAgentEffort(ctx context.Context, target, effort string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "effort", Value: effort})
}

func (c *RPCClient) SetAgentVerify(ctx context.Context, target, policy string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "verify", Value: policy})
}

func (c *RPCClient) SwitchAgentBackend(ctx context.Context, target, agentID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "switch", Value: agentID})
}

func (c *RPCClient) AgentRunMode(ctx context.Context, req appport.AgentRunModeRequest) (appport.AgentActionResult, error) {
	cp := req
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: req.Target, Op: "run_mode", RunMode: &cp})
}

func (c *RPCClient) RewindAgentWithOptions(ctx context.Context, req appport.RewindOptionsRequest) (appport.AgentActionResult, error) {
	rf := req.RestoreFiles
	return c.agentAction(ctx, daemon.MuxAgentRequest{
		Target:       req.Target,
		Op:           "rewind",
		Value:        req.CheckpointID,
		RestoreFiles: &rf,
	})
}

func (c *RPCClient) SearchAgentSessions(ctx context.Context, target, query string, allWorkspaces bool, limit int) ([]appport.AgentSessionSearchHit, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, daemon.MuxAgentRequest{
		Target:        target,
		Op:            "search_sessions",
		Value:         query,
		AllWorkspaces: allWorkspaces,
		Limit:         limit,
	}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	if resp.SearchHits == nil {
		return []appport.AgentSessionSearchHit{}, nil
	}
	return resp.SearchHits, nil
}

func (c *RPCClient) ListSlashCommands(ctx context.Context, target string) ([]appport.SlashCommandInfo, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "slash_commands"}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	if resp.SlashCommands == nil {
		return []appport.SlashCommandInfo{}, nil
	}
	return resp.SlashCommands, nil
}

func (c *RPCClient) MCPStatus(ctx context.Context, target string) ([]appport.MCPServerStatusInfo, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "mcp_status"}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	if resp.MCPServers == nil {
		return []appport.MCPServerStatusInfo{}, nil
	}
	return resp.MCPServers, nil
}

func (c *RPCClient) ReconnectMCPServer(ctx context.Context, target, serverID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "mcp_reconnect", Value: serverID})
}

// --- AgentParityPort ---

func (c *RPCClient) QueuePromptWithFocus(ctx context.Context, target, prompt string, focusPaths []string, followUp bool) (appport.AgentActionResult, error) {
	req := daemon.MuxAgentRequest{Target: target, Op: "queue", Value: prompt, FollowUp: followUp}
	if len(focusPaths) > 0 {
		req.RunMode = &appport.AgentRunModeRequest{FocusPaths: slices.Clone(focusPaths)}
	}
	return c.agentAction(ctx, req)
}

func (c *RPCClient) TakeDraft(ctx context.Context, target string) (string, error) {
	res, err := c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "take_draft"})
	if err != nil {
		return "", err
	}
	return res.Message, nil
}

func (c *RPCClient) SetThinkingDisplay(ctx context.Context, target, mode string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "thinking_display", Value: mode})
}

func (c *RPCClient) ToggleLatestThinking(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "toggle_latest_thinking"})
}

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
