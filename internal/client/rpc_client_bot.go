package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var _ appport.BotPort = (*RPCClient)(nil)

func (c *RPCClient) BotList(ctx context.Context) (appport.BotListResult, error) {
	var resp daemon.MuxBotListResult
	if err := c.control(ctx, daemon.ActionMuxBotList, struct{}{}, &resp); err != nil {
		return appport.BotListResult{}, mapRPCErr(err)
	}
	if resp.Bots == nil {
		resp.Bots = []appport.BotSummary{}
	}
	return resp, nil
}

func (c *RPCClient) BotSnapshot(ctx context.Context, botID string) (appport.BotSnapshot, error) {
	var resp daemon.MuxBotSnapshot
	if err := c.control(ctx, daemon.ActionMuxBotSnapshot, daemon.MuxBotActionRequest{BotID: botID}, &resp); err != nil {
		return appport.BotSnapshot{}, mapRPCErr(err)
	}
	if resp.Messages == nil {
		resp.Messages = []appport.BotMessage{}
	}
	return resp, nil
}

func (c *RPCClient) BotSend(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotSend, daemon.MuxBotSendRequest(req), &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotCancel(ctx context.Context, botID string) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotCancel, daemon.MuxBotActionRequest{BotID: botID}, &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotClear(ctx context.Context, botID string) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotClear, daemon.MuxBotActionRequest{BotID: botID}, &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotRestart(ctx context.Context, botID string) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotRestart, daemon.MuxBotActionRequest{BotID: botID}, &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotConfirm(ctx context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotConfirm, daemon.MuxBotConfirmRequest(req), &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotSetMode(ctx context.Context, req appport.BotSetModeRequest) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotMode, daemon.MuxBotSetModeRequest(req), &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotBindPane(ctx context.Context, req appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotBindPane, daemon.MuxBotBindPaneRequest(req), &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotUpsertProfile(ctx context.Context, req appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	var resp daemon.MuxBotListResult
	if err := c.control(ctx, daemon.ActionMuxBotUpsert, daemon.MuxBotProfileUpsertRequest(req), &resp); err != nil {
		return appport.BotListResult{}, mapRPCErr(err)
	}
	if resp.Bots == nil {
		resp.Bots = []appport.BotSummary{}
	}
	return resp, nil
}

func (c *RPCClient) BotDeleteProfile(ctx context.Context, botID string) (appport.BotListResult, error) {
	var resp daemon.MuxBotListResult
	if err := c.control(ctx, daemon.ActionMuxBotDelete, daemon.MuxBotActionRequest{BotID: botID}, &resp); err != nil {
		return appport.BotListResult{}, mapRPCErr(err)
	}
	if resp.Bots == nil {
		resp.Bots = []appport.BotSummary{}
	}
	return resp, nil
}
