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

func (c *RPCClient) UpsertProvider(ctx context.Context, req appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigUpsertProvider, daemon.MuxProviderUpsertRequest(req), &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return normalizeConfigSnapshot(resp), nil
}

func (c *RPCClient) DeleteProvider(ctx context.Context, providerID string) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigDeleteProvider, daemon.MuxProviderIDRequest{ProviderID: providerID}, &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return normalizeConfigSnapshot(resp), nil
}

func (c *RPCClient) FetchProviderModels(ctx context.Context, providerID string) (appport.FetchModelsResult, error) {
	var resp daemon.MuxFetchModelsResult
	if err := c.control(ctx, daemon.ActionMuxConfigFetchModels, daemon.MuxProviderIDRequest{ProviderID: providerID}, &resp); err != nil {
		return appport.FetchModelsResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) FetchProviderModelsWithOptions(ctx context.Context, req appport.FetchModelsRequest) (appport.FetchModelsResult, error) {
	var resp daemon.MuxFetchModelsResult
	if err := c.control(ctx, daemon.ActionMuxConfigFetchModelsExt, daemon.MuxFetchModelsRequest(req), &resp); err != nil {
		return appport.FetchModelsResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) LookupModelMetadata(ctx context.Context, req appport.ModelMetadataLookupRequest) (appport.RemoteModelInfo, error) {
	var resp daemon.MuxRemoteModelInfo
	if err := c.control(ctx, daemon.ActionMuxConfigLookupModelMeta, daemon.MuxModelMetadataLookupRequest(req), &resp); err != nil {
		return appport.RemoteModelInfo{}, mapRPCErr(err)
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
