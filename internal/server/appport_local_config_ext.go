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

func (c *localAppClient) UpsertProvider(ctx context.Context, req appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ConfigSnapshot{}, err
	}
	res, err := c.disp.wb.WorkbenchUpsertProvider(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) DeleteProvider(ctx context.Context, providerID string) (appport.ConfigSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ConfigSnapshot{}, err
	}
	res, err := c.disp.wb.WorkbenchDeleteProvider(ctx, providerID)
	return res, mapControlErr(err)
}

func (c *localAppClient) FetchProviderModels(ctx context.Context, providerID string) (appport.FetchModelsResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.FetchModelsResult{}, err
	}
	res, err := c.disp.wb.WorkbenchFetchProviderModels(ctx, providerID)
	return res, mapControlErr(err)
}

func (c *localAppClient) FetchProviderModelsWithOptions(ctx context.Context, req appport.FetchModelsRequest) (appport.FetchModelsResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.FetchModelsResult{}, err
	}
	res, err := c.disp.wb.WorkbenchFetchProviderModelsWithOptions(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) LookupModelMetadata(ctx context.Context, req appport.ModelMetadataLookupRequest) (appport.RemoteModelInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RemoteModelInfo{}, err
	}
	res, err := c.disp.wb.WorkbenchLookupModelMetadata(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) MutateEcosystem(ctx context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.EcosystemSnapshot{}, err
	}
	res, err := c.disp.wb.WorkbenchMutateEcosystem(ctx, req)
	return res, mapControlErr(err)
}
