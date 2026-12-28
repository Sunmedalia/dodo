package daemon

import "dodo/internal/appport"

// Control actions backing ConfigAdvancedPort over daemon RPC.
const (
	ActionMuxConfigEcosystem = "mux.config.ecosystem"
	ActionMuxConfigMutateEco = "mux.config.mutate_ecosystem"
)

type (
	MuxEcosystemSnapshot        = appport.EcosystemSnapshot
	MuxEcosystemMutationRequest = appport.EcosystemMutationRequest
)
