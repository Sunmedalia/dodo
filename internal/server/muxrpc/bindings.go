package muxrpc

import (
	"context"
	"encoding/json"
	"errors"

	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/orchestration"
)

// GroupControlService handles multi-agent group RPC actions with the peer PID
// extracted at the daemon transport boundary (0 for in-process callers).
type GroupControlService interface {
	GroupWithPeerPID(ctx context.Context, peerPID int, req group.Request) (group.Response, error)
}

// OrchestrationControlService handles orchestration workflow RPC actions.
type OrchestrationControlService interface {
	Orchestrate(ctx context.Context, req orchestration.Request) (orchestration.Response, error)
}

// RegisterGroupHandlers registers multi-agent group actions on r, extracting
// Unix-socket peer credentials at the daemon transport boundary.
func RegisterGroupHandlers(r *Router, svc GroupControlService) {
	HandleTyped(r, daemon.ActionMuxGroup, func(ctx context.Context, req group.Request) (group.Response, error) {
		return svc.GroupWithPeerPID(ctx, daemon.ControlPeerPID(ctx), req)
	})
}

// RegisterOrchestrationHandlers registers workflow orchestration actions on r.
func RegisterOrchestrationHandlers(r *Router, svc OrchestrationControlService) {
	// Unlike optional mux payloads, orchestration requires a JSON value.
	r.Handle(orchestration.Action, func(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req orchestration.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, InvalidControl(err.Error())
		}
		res, err := svc.Orchestrate(ctx, req)
		if err != nil {
			mapped := MapDomainError(err)
			var ce *daemon.ControlError
			if !errors.As(mapped, &ce) || ce == nil {
				code := daemon.CodeControlInvalid
				if errors.Is(err, context.DeadlineExceeded) {
					code = daemon.CodeControlTimeout
				} else if errors.Is(err, context.Canceled) {
					code = daemon.CodeControlCancelled
				}
				ce = &daemon.ControlError{Code: code, Message: err.Error()}
			}
			if ce.Payload == nil && (res.Verification != nil || res.RunID != "" || res.Output != "" || res.TreeHash != "") {
				if raw, mErr := json.Marshal(res); mErr == nil {
					ce.Payload = raw
				}
			}
			return nil, ce
		}
		return MarshalControl(res)
	})
}
