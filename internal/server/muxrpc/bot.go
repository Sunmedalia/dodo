package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// BotBackend exposes Dodo Operator Bot operations for daemon RPC registration.
type BotBackend interface {
	BotList(ctx context.Context) (appport.BotListResult, error)
	BotSnapshot(ctx context.Context, botID string) (appport.BotSnapshot, error)
	BotSend(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error)
	BotCancel(ctx context.Context, botID string) (appport.BotActionResult, error)
	BotClear(ctx context.Context, botID string) (appport.BotActionResult, error)
	BotRestart(ctx context.Context, botID string) (appport.BotActionResult, error)
	BotConfirm(ctx context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error)
	BotSetMode(ctx context.Context, req appport.BotSetModeRequest) (appport.BotActionResult, error)
	BotBindPane(ctx context.Context, req appport.BotBindPaneRequest) (appport.BotActionResult, error)
	BotUpsertProfile(ctx context.Context, req appport.BotProfileUpsertRequest) (appport.BotListResult, error)
	BotDeleteProfile(ctx context.Context, botID string) (appport.BotListResult, error)
}

// RegisterBotHandlers registers Dodo Operator Bot RPC actions on r.
func RegisterBotHandlers(r *Router, b BotBackend) {
	if r == nil || b == nil {
		return
	}
	HandleTyped(r, daemon.ActionMuxBotList, func(ctx context.Context, _ struct{}) (daemon.MuxBotListResult, error) {
		res, err := b.BotList(ctx)
		if err != nil {
			return daemon.MuxBotListResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotSnapshot, func(ctx context.Context, req daemon.MuxBotActionRequest) (daemon.MuxBotSnapshot, error) {
		res, err := b.BotSnapshot(ctx, req.BotID)
		if err != nil {
			return daemon.MuxBotSnapshot{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotSend, func(ctx context.Context, req daemon.MuxBotSendRequest) (daemon.MuxBotActionResult, error) {
		res, err := b.BotSend(ctx, req)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotCancel, func(ctx context.Context, req daemon.MuxBotActionRequest) (daemon.MuxBotActionResult, error) {
		res, err := b.BotCancel(ctx, req.BotID)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotClear, func(ctx context.Context, req daemon.MuxBotActionRequest) (daemon.MuxBotActionResult, error) {
		res, err := b.BotClear(ctx, req.BotID)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotRestart, func(ctx context.Context, req daemon.MuxBotActionRequest) (daemon.MuxBotActionResult, error) {
		res, err := b.BotRestart(ctx, req.BotID)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotConfirm, func(ctx context.Context, req daemon.MuxBotConfirmRequest) (daemon.MuxBotActionResult, error) {
		res, err := b.BotConfirm(ctx, req)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotMode, func(ctx context.Context, req daemon.MuxBotSetModeRequest) (daemon.MuxBotActionResult, error) {
		res, err := b.BotSetMode(ctx, req)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotBindPane, func(ctx context.Context, req daemon.MuxBotBindPaneRequest) (daemon.MuxBotActionResult, error) {
		res, err := b.BotBindPane(ctx, req)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotUpsert, func(ctx context.Context, req daemon.MuxBotProfileUpsertRequest) (daemon.MuxBotListResult, error) {
		res, err := b.BotUpsertProfile(ctx, req)
		if err != nil {
			return daemon.MuxBotListResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotDelete, func(ctx context.Context, req daemon.MuxBotActionRequest) (daemon.MuxBotListResult, error) {
		res, err := b.BotDeleteProfile(ctx, req.BotID)
		if err != nil {
			return daemon.MuxBotListResult{}, MapDomainError(err)
		}
		return res, nil
	})
}
