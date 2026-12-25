package server

import (
	"context"

	"dodo/internal/core/hookctrl"
	"dodo/internal/server/muxrpc"
)

// ProcessExternalHook translates a muxrpc.HookRequest to hookctrl.Request,
// delegates to Kernel.ProcessExternalHook, and returns muxrpc.HookResult.
func (d *ControlDispatcher) ProcessExternalHook(ctx context.Context, req muxrpc.HookRequest) (muxrpc.HookResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.HookResult{}, err
	}
	hreq := hookctrl.Request{
		Target:            req.Target,
		TargetFromEnv:     req.TargetFromEnv,
		RequireAgentMatch: req.RequireAgentMatch,
		Agent:             req.Agent,
		Event:             req.Event,
		Tool:              req.Tool,
		Message:           req.Message,
		FilePath:          req.FilePath,
		SessionID:         req.SessionID,
		CWD:               req.CWD,
		FromHook:          req.FromHook,
		DeliverInbox:      req.DeliverInbox,
		AcceptContext:     req.AcceptContext,
		Payload:           req.Payload,
	}
	if req.PiPolicy != nil {
		hreq.PiPolicy = &hookctrl.PiPolicyPayload{
			Fields:     req.PiPolicy.Fields,
			Incomplete: req.PiPolicy.Incomplete,
		}
	}
	res, err := d.k.ProcessExternalHook(ctx, hreq)
	if err != nil {
		return muxrpc.HookResult{}, err
	}
	return muxrpc.HookResult{
		OK:                res.OK,
		WorkspaceID:       res.WorkspaceID,
		PaneID:            res.PaneID,
		Agent:             res.Agent,
		State:             res.State,
		InboxID:           res.InboxID,
		Decision:          res.Decision,
		Reason:            res.Reason,
		Feedback:          res.Feedback,
		AdditionalContext: res.AdditionalContext,
		PiPolicyChecked:   res.PiPolicyChecked,
	}, nil
}
