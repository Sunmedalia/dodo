package daemon

import "dodo/internal/appport"

// Control actions backing ConfigAdvancedPort over daemon RPC.
const (
	ActionMuxConfigEcosystem      = "mux.config.ecosystem"
	ActionMuxConfigUpsertProvider = "mux.config.upsert_provider"
	ActionMuxConfigDeleteProvider = "mux.config.delete_provider"
	ActionMuxConfigFetchModels    = "mux.config.fetch_models"
	ActionMuxConfigMutateEco      = "mux.config.mutate_ecosystem"
)

type (
	MuxEcosystemSnapshot        = appport.EcosystemSnapshot
	MuxProviderUpsertRequest    = appport.ProviderUpsertRequest
	MuxFetchModelsResult        = appport.FetchModelsResult
	MuxEcosystemMutationRequest = appport.EcosystemMutationRequest
)

type MuxProviderIDRequest struct {
	ProviderID string `json:"providerId"`
}
