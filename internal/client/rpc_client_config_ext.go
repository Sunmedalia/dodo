package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var _ appport.ConfigAdvancedPort = (*RPCClient)(nil)

func (c *RPCClient) InspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error) {
	var resp daemon.MuxEcosystemSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigEcosystem, struct{}{}, &resp); err != nil {
		return appport.EcosystemSnapshot{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) MutateEcosystem(ctx context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	var resp daemon.MuxEcosystemSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigMutateEco, daemon.MuxEcosystemMutationRequest(req), &resp); err != nil {
		return appport.EcosystemSnapshot{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GetBotConfig(ctx context.Context) (appport.BotConfigInfo, error) {
	var resp daemon.MuxBotConfigInfo
	if err := c.control(ctx, daemon.ActionMuxBotConfigGet, struct{}{}, &resp); err != nil {
		return appport.BotConfigInfo{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) UpdateBotConfig(ctx context.Context, req appport.BotConfigUpdateRequest) (appport.BotConfigInfo, error) {
	var resp daemon.MuxBotConfigInfo
	if err := c.control(ctx, daemon.ActionMuxBotConfigUpdate, daemon.MuxBotConfigUpdateRequest(req), &resp); err != nil {
		return appport.BotConfigInfo{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) SetBotAPIKey(ctx context.Context, apiKey string) (appport.BotConfigInfo, error) {
	var resp daemon.MuxBotConfigInfo
	if err := c.control(ctx, daemon.ActionMuxBotKeySet, daemon.MuxBotKeySetRequest{APIKey: apiKey}, &resp); err != nil {
		return appport.BotConfigInfo{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) DeleteBotAPIKey(ctx context.Context) (appport.BotConfigInfo, error) {
	var resp daemon.MuxBotConfigInfo
	if err := c.control(ctx, daemon.ActionMuxBotKeyDelete, struct{}{}, &resp); err != nil {
		return appport.BotConfigInfo{}, mapRPCErr(err)
	}
	return resp, nil
}
