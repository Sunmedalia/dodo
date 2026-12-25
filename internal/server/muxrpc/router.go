package muxrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"dodo/internal/daemon"
)

// HandlerFunc executes one decoded-by-action control RPC.
type HandlerFunc func(ctx context.Context, payload json.RawMessage) (json.RawMessage, error)

// Middleware wraps a HandlerFunc to provide cross-cutting concerns (recovery,
// context checks, tracing, validation) via Chain of Responsibility.
type Middleware func(HandlerFunc) HandlerFunc

// Router maps daemon control RPC action names to handlers wrapped by middlewares.
// It has zero dependency on internal/core.
type Router struct {
	mu          sync.RWMutex
	handlers    map[string]HandlerFunc
	middlewares []Middleware
}

// NewRouter constructs a Router applying middlewares in declaration order
// (first middleware is outermost).
func NewRouter(middlewares ...Middleware) *Router {
	return &Router{
		handlers:    make(map[string]HandlerFunc),
		middlewares: append([]Middleware(nil), middlewares...),
	}
}

// Handle registers a raw action handler.
func (r *Router) Handle(action string, h HandlerFunc) {
	if r == nil || action == "" || h == nil {
		return
	}
	r.mu.Lock()
	r.handlers[action] = h
	r.mu.Unlock()
}

// HandleTyped registers a strongly typed JSON RPC handler with automatic
// optional-JSON decoding and JSON response marshaling.
func HandleTyped[Req, Resp any](r *Router, action string, fn func(context.Context, Req) (Resp, error)) {
	r.Handle(action, func(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req Req
		if err := DecodeOptionalJSON(payload, &req); err != nil {
			return nil, InvalidControl(err.Error())
		}
		res, err := fn(ctx, req)
		if err != nil {
			return nil, MapDomainError(err)
		}
		return MarshalControl(res)
	})
}

// Dispatch routes action (including mux.batch) through configured middlewares
// and the registered handler.
func (r *Router) Dispatch(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	if action == daemon.ActionMuxBatch {
		return r.dispatchBatch(ctx, payload)
	}
	r.mu.RLock()
	h, ok := r.handlers[action]
	mws := r.middlewares
	r.mu.RUnlock()
	if !ok {
		return nil, &daemon.ControlError{
			Code:    daemon.CodeControlUnsupported,
			Message: fmt.Sprintf("unsupported control action %q", action),
		}
	}
	wrapped := h
	for i := len(mws) - 1; i >= 0; i-- {
		if mws[i] != nil {
			wrapped = mws[i](wrapped)
		}
	}
	return wrapped(ctx, payload)
}

func (r *Router) dispatchBatch(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var req daemon.MuxBatchRequest
	if err := DecodeOptionalJSON(payload, &req); err != nil {
		return nil, InvalidControl(err.Error())
	}
	if len(req.Items) == 0 {
		return MarshalControl(daemon.MuxBatchResponse{OK: true, Results: []daemon.MuxBatchResult{}})
	}
	resp := daemon.MuxBatchResponse{
		OK:      true,
		Results: make([]daemon.MuxBatchResult, 0, len(req.Items)),
	}
	for i, item := range req.Items {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if item.Action == daemon.ActionMuxBatch {
			resp.OK = false
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   daemon.CodeControlInvalid,
				Error:  "nested mux.batch is not allowed",
			})
			if req.StopOnError {
				break
			}
			continue
		}
		raw, err := r.Dispatch(ctx, item.Action, item.Payload)
		if err != nil {
			resp.OK = false
			code := ""
			var errPayload json.RawMessage
			var ce *daemon.ControlError
			if errors.As(err, &ce) {
				code = ce.Code
				errPayload = ce.Payload
			}
			resp.Results = append(resp.Results, daemon.MuxBatchResult{
				Index:  i,
				Action: item.Action,
				OK:     false,
				Code:   code,
				Error:  err.Error(),
				Result: errPayload,
			})
			if req.StopOnError {
				break
			}
			continue
		}
		resp.Results = append(resp.Results, daemon.MuxBatchResult{
			Index:  i,
			Action: item.Action,
			OK:     true,
			Result: raw,
		})
	}
	return MarshalControl(resp)
}

// RecoverMiddleware converts handler panics into structured internal control errors.
func RecoverMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx context.Context, payload json.RawMessage) (raw json.RawMessage, err error) {
			defer func() {
				if rec := recover(); rec != nil {
					err = &daemon.ControlError{
						Code:    "internal",
						Message: fmt.Sprintf("internal rpc panic: %v", rec),
					}
				}
			}()
			return next(ctx, payload)
		}
	}
}

// ContextCheckMiddleware aborts dispatch early when ctx is already canceled.
func ContextCheckMiddleware() Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return next(ctx, payload)
		}
	}
}

// DecodeOptionalJSON unmarshals raw into dst, ignoring empty or literal "null" payloads.
func DecodeOptionalJSON(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

// MarshalControl encodes v into JSON bytes.
func MarshalControl(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return b, err
}

// InvalidControl constructs an invalid-argument ControlError.
func InvalidControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: msg}
}
