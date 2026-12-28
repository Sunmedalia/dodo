package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var _ appport.BotPort = (*RPCClient)(nil)

func (c *RPCClient) BotSnapshot(ctx context.Context) (appport.BotSnapshot, error) {
	var resp daemon.MuxBotSnapshot
	if err := c.control(ctx, daemon.ActionMuxBotSnapshot, struct{}{}, &resp); err != nil {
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

func (c *RPCClient) BotCancel(ctx context.Context) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotCancel, struct{}{}, &resp); err != nil {
		return appport.BotActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) BotClear(ctx context.Context) (appport.BotActionResult, error) {
	var resp daemon.MuxBotActionResult
	if err := c.control(ctx, daemon.ActionMuxBotClear, struct{}{}, &resp); err != nil {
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
