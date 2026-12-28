package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// ConfigAdvancedBackend is an optional extension of ConfigBackend for Hooks,
// External Harnesses, Bot settings, Extra PATHs, and Keybindings.
type ConfigAdvancedBackend interface {
	WorkbenchInspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error)
	WorkbenchMutateEcosystem(ctx context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error)
	WorkbenchGetBotConfig(ctx context.Context) (appport.BotConfigInfo, error)
	WorkbenchUpdateBotConfig(ctx context.Context, req appport.BotConfigUpdateRequest) (appport.BotConfigInfo, error)
	WorkbenchSetBotAPIKey(ctx context.Context, apiKey string) (appport.BotConfigInfo, error)
	WorkbenchDeleteBotAPIKey(ctx context.Context) (appport.BotConfigInfo, error)
}

func registerConfigAdvancedHandlers(r *Router, b ConfigAdvancedBackend) {
	HandleTyped(r, daemon.ActionMuxConfigEcosystem, func(ctx context.Context, _ struct{}) (daemon.MuxEcosystemSnapshot, error) {
		return b.WorkbenchInspectEcosystem(ctx)
	})
	HandleTyped(r, daemon.ActionMuxConfigMutateEco, func(ctx context.Context, req daemon.MuxEcosystemMutationRequest) (daemon.MuxEcosystemSnapshot, error) {
		return b.WorkbenchMutateEcosystem(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxBotConfigGet, func(ctx context.Context, _ struct{}) (daemon.MuxBotConfigInfo, error) {
		return b.WorkbenchGetBotConfig(ctx)
	})
	HandleTyped(r, daemon.ActionMuxBotConfigUpdate, func(ctx context.Context, req daemon.MuxBotConfigUpdateRequest) (daemon.MuxBotConfigInfo, error) {
		return b.WorkbenchUpdateBotConfig(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxBotKeySet, func(ctx context.Context, req daemon.MuxBotKeySetRequest) (daemon.MuxBotConfigInfo, error) {
		return b.WorkbenchSetBotAPIKey(ctx, req.APIKey)
	})
	HandleTyped(r, daemon.ActionMuxBotKeyDelete, func(ctx context.Context, _ struct{}) (daemon.MuxBotConfigInfo, error) {
		return b.WorkbenchDeleteBotAPIKey(ctx)
	})
}
