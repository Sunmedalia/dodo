package server

import (
	"context"

	"dodo/internal/appport"
)

var _ appport.ConfigAdvancedPort = (*localAppClient)(nil)

func (c *localAppClient) InspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.EcosystemSnapshot{}, err
	}
	res, err := c.disp.wb.WorkbenchInspectEcosystem(ctx)
	return res, mapControlErr(err)
}

func (c *localAppClient) MutateEcosystem(ctx context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.EcosystemSnapshot{}, err
	}
	res, err := c.disp.wb.WorkbenchMutateEcosystem(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GetBotConfig(ctx context.Context) (appport.BotConfigInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotConfigInfo{}, err
	}
	res, err := c.disp.wb.WorkbenchGetBotConfig(ctx)
	return res, mapControlErr(err)
}

func (c *localAppClient) UpdateBotConfig(ctx context.Context, req appport.BotConfigUpdateRequest) (appport.BotConfigInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotConfigInfo{}, err
	}
	res, err := c.disp.wb.WorkbenchUpdateBotConfig(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) SetBotAPIKey(ctx context.Context, apiKey string) (appport.BotConfigInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotConfigInfo{}, err
	}
	res, err := c.disp.wb.WorkbenchSetBotAPIKey(ctx, apiKey)
	return res, mapControlErr(err)
}

func (c *localAppClient) DeleteBotAPIKey(ctx context.Context) (appport.BotConfigInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.BotConfigInfo{}, err
	}
	res, err := c.disp.wb.WorkbenchDeleteBotAPIKey(ctx)
	return res, mapControlErr(err)
}
