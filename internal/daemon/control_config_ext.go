package daemon

import "dodo/internal/appport"

// Control actions backing ConfigAdvancedPort over daemon RPC.
const (
	ActionMuxConfigEcosystem       = "mux.config.ecosystem"
	ActionMuxConfigUpsertProvider  = "mux.config.upsert_provider"
	ActionMuxConfigDeleteProvider  = "mux.config.delete_provider"
	ActionMuxConfigFetchModels     = "mux.config.fetch_models"
	ActionMuxConfigFetchModelsExt  = "mux.config.fetch_models_ext"
	ActionMuxConfigLookupModelMeta = "mux.config.lookup_model_meta"
	ActionMuxConfigMutateEco       = "mux.config.mutate_ecosystem"
)

type (
	MuxEcosystemSnapshot          = appport.EcosystemSnapshot
	MuxProviderUpsertRequest      = appport.ProviderUpsertRequest
	MuxFetchModelsRequest         = appport.FetchModelsRequest
	MuxFetchModelsResult          = appport.FetchModelsResult
	MuxModelMetadataLookupRequest = appport.ModelMetadataLookupRequest
	MuxRemoteModelInfo            = appport.RemoteModelInfo
	MuxEcosystemMutationRequest   = appport.EcosystemMutationRequest
)

type MuxProviderIDRequest struct {
	ProviderID string `json:"providerId"`
}
