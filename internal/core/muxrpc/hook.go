package muxrpc

import (
	"context"

	"dodo/internal/daemon"
)

// PiPolicyInput carries Pi-authorized PreToolUse policy fields without coupling
// core hook evaluation to daemon wire structs.
type PiPolicyInput struct {
	Fields     map[string]any
	Incomplete bool
}

// HookRequest carries an external CLI agent lifecycle hook event in transport-free form.
type HookRequest struct {
	PiPolicy          *PiPolicyInput
	Target            string
	TargetFromEnv     bool
	RequireAgentMatch bool
	Agent             string
	Event             string
	Tool              string
	Message           string
	FilePath          string
	SessionID         string
	CWD               string
	DeliverInbox      *bool
	AcceptContext     *bool
	FromHook          bool
	Payload           map[string]any
}

// HookResult carries the outcome of external hook processing in transport-free form.
type HookResult struct {
	PiPolicyChecked   bool
	OK                bool
	WorkspaceID       int
	PaneID            int
	Agent             string
	State             string
	Decision          string
	Reason            string
	Feedback          string
	InboxID           uint64
	AdditionalContext string
}

// HookBackend processes external CLI agent lifecycle hooks without daemon DTOs.
type HookBackend interface {
	ProcessExternalHook(ctx context.Context, req HookRequest) (HookResult, error)
}

// HookHandler translates daemon.MuxHookRequest/Response wire DTOs to HookBackend.
type HookHandler struct {
	backend HookBackend
}

// NewHookHandler constructs a daemon wire adapter for external hook RPCs.
func NewHookHandler(backend HookBackend) *HookHandler {
	return &HookHandler{backend: backend}
}

// Hook handles `mux.hook`.
func (h *HookHandler) Hook(ctx context.Context, req daemon.MuxHookRequest) (daemon.MuxHookResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxHookResponse{}, InvalidControl("hook service unavailable")
	}
	in := HookRequest{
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
		DeliverInbox:      req.DeliverInbox,
		AcceptContext:     req.AcceptContext,
		FromHook:          req.FromHook,
		Payload:           req.Payload,
	}
	if req.PiPolicy != nil {
		in.PiPolicy = &PiPolicyInput{
			Fields:     req.PiPolicy.Fields,
			Incomplete: req.PiPolicy.Incomplete,
		}
	}
	res, err := h.backend.ProcessExternalHook(ctx, in)
	if err != nil {
		return daemon.MuxHookResponse{}, MapDomainError(err)
	}
	return daemon.MuxHookResponse{
		PiPolicyChecked:   res.PiPolicyChecked,
		OK:                res.OK,
		WorkspaceID:       res.WorkspaceID,
		PaneID:            res.PaneID,
		Agent:             res.Agent,
		State:             res.State,
		Decision:          res.Decision,
		Reason:            res.Reason,
		Feedback:          res.Feedback,
		InboxID:           res.InboxID,
		AdditionalContext: res.AdditionalContext,
	}, nil
}

// RegisterHookHandlers registers external agent lifecycle hook actions on r.
func RegisterHookHandlers(r *Router, backend HookBackend) {
	h := NewHookHandler(backend)
	HandleTyped(r, daemon.ActionMuxHook, h.Hook)
}
