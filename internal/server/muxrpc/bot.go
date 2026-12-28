package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// BotBackend exposes Dodo Operator Bot operations for daemon RPC registration.
type BotBackend interface {
	BotSnapshot(ctx context.Context) (appport.BotSnapshot, error)
	BotSend(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error)
	BotCancel(ctx context.Context) (appport.BotActionResult, error)
	BotClear(ctx context.Context) (appport.BotActionResult, error)
	BotConfirm(ctx context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error)
}

// RegisterBotHandlers registers Dodo Operator Bot RPC actions on r.
func RegisterBotHandlers(r *Router, b BotBackend) {
	if r == nil || b == nil {
		return
	}
	HandleTyped(r, daemon.ActionMuxBotSnapshot, func(ctx context.Context, _ struct{}) (daemon.MuxBotSnapshot, error) {
		res, err := b.BotSnapshot(ctx)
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
	HandleTyped(r, daemon.ActionMuxBotCancel, func(ctx context.Context, _ struct{}) (daemon.MuxBotActionResult, error) {
		res, err := b.BotCancel(ctx)
		if err != nil {
			return daemon.MuxBotActionResult{}, MapDomainError(err)
		}
		return res, nil
	})
	HandleTyped(r, daemon.ActionMuxBotClear, func(ctx context.Context, _ struct{}) (daemon.MuxBotActionResult, error) {
		res, err := b.BotClear(ctx)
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
}
