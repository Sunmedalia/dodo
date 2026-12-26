package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// ConfigAdvancedBackend is an optional extension of ConfigBackend for full Wave D
// ecosystem CRUD (Providers, Hooks, MCP, Skills, Safety, Extra PATHs, Keybindings).
type ConfigAdvancedBackend interface {
	WorkbenchInspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error)
	WorkbenchUpsertProvider(ctx context.Context, req appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error)
	WorkbenchDeleteProvider(ctx context.Context, providerID string) (appport.ConfigSnapshot, error)
	WorkbenchFetchProviderModels(ctx context.Context, providerID string) (appport.FetchModelsResult, error)
	WorkbenchFetchProviderModelsWithOptions(ctx context.Context, req appport.FetchModelsRequest) (appport.FetchModelsResult, error)
	WorkbenchLookupModelMetadata(ctx context.Context, req appport.ModelMetadataLookupRequest) (appport.RemoteModelInfo, error)
	WorkbenchMutateEcosystem(ctx context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error)
}

func registerConfigAdvancedHandlers(r *Router, b ConfigAdvancedBackend) {
	HandleTyped(r, daemon.ActionMuxConfigEcosystem, func(ctx context.Context, _ struct{}) (daemon.MuxEcosystemSnapshot, error) {
		return b.WorkbenchInspectEcosystem(ctx)
	})
	HandleTyped(r, daemon.ActionMuxConfigUpsertProvider, func(ctx context.Context, req daemon.MuxProviderUpsertRequest) (daemon.MuxConfigSnapshot, error) {
		snap, err := b.WorkbenchUpsertProvider(ctx, req)
		if err != nil {
			return daemon.MuxConfigSnapshot{}, err
		}
		return configSnapshotToDaemon(snap), nil
	})
	HandleTyped(r, daemon.ActionMuxConfigDeleteProvider, func(ctx context.Context, req daemon.MuxProviderIDRequest) (daemon.MuxConfigSnapshot, error) {
		snap, err := b.WorkbenchDeleteProvider(ctx, req.ProviderID)
		if err != nil {
			return daemon.MuxConfigSnapshot{}, err
		}
		return configSnapshotToDaemon(snap), nil
	})
	HandleTyped(r, daemon.ActionMuxConfigFetchModels, func(ctx context.Context, req daemon.MuxProviderIDRequest) (daemon.MuxFetchModelsResult, error) {
		return b.WorkbenchFetchProviderModels(ctx, req.ProviderID)
	})
	HandleTyped(r, daemon.ActionMuxConfigFetchModelsExt, func(ctx context.Context, req daemon.MuxFetchModelsRequest) (daemon.MuxFetchModelsResult, error) {
		return b.WorkbenchFetchProviderModelsWithOptions(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxConfigLookupModelMeta, func(ctx context.Context, req daemon.MuxModelMetadataLookupRequest) (daemon.MuxRemoteModelInfo, error) {
		return b.WorkbenchLookupModelMetadata(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxConfigMutateEco, func(ctx context.Context, req daemon.MuxEcosystemMutationRequest) (daemon.MuxEcosystemSnapshot, error) {
		return b.WorkbenchMutateEcosystem(ctx, req)
	})
}
