package llm

import (
	"context"
	"errors"
	"strings"
)

// FallbackCandidate pairs an initialized Provider with the model ID to request on failover.
type FallbackCandidate struct {
	Provider Provider
	Model    string
}

// FallbackProvider wraps a primary Provider with an ordered failover chain.
// Failover only occurs when the primary call returns a non-cancelled,
// non-context-overflow error BEFORE any output event has been delivered to onEvent.
type FallbackProvider struct {
	primary    Provider
	candidates []FallbackCandidate
	onFailover func(fromProvider, toProvider, toModel string, cause error)
}

// NewFallbackProvider constructs a failover wrapper around primary.
func NewFallbackProvider(primary Provider, candidates []FallbackCandidate, onFailover func(fromProvider, toProvider, toModel string, cause error)) *FallbackProvider {
	return &FallbackProvider{
		primary:    primary,
		candidates: append([]FallbackCandidate(nil), candidates...),
		onFailover: onFailover,
	}
}

func (f *FallbackProvider) ID() string   { return f.primary.ID() }
func (f *FallbackProvider) Kind() string { return f.primary.Kind() }
func (f *FallbackProvider) Capabilities() ProviderCapabilities {
	return f.primary.Capabilities()
}

func (f *FallbackProvider) Stream(ctx context.Context, req StreamRequest, onEvent func(StreamEvent)) (Usage, string, error) {
	emitted := false
	wrapped := func(ev StreamEvent) {
		switch ev.Kind {
		case EventTextDelta, EventThinkingDelta, EventThinkingBlockDone, EventToolCallStart, EventToolCallDone:
			emitted = true
		}
		if onEvent != nil {
			onEvent(ev)
		}
	}
	usage, stop, err := f.primary.Stream(ctx, req, wrapped)
	if err == nil || emitted || ctx.Err() != nil || !ShouldFallback(err) {
		return usage, stop, err
	}
	lastErr := err
	fromID := f.primary.ID()
	for _, cand := range f.candidates {
		if cand.Provider == nil {
			continue
		}
		targetModel := strings.TrimSpace(cand.Model)
		if targetModel == "" {
			targetModel = req.Model
		}
		if cand.Provider.ID() == fromID && targetModel == req.Model {
			continue
		}
		if ctx.Err() != nil {
			return Usage{}, "", ctx.Err()
		}
		if f.onFailover != nil {
			f.onFailover(fromID, cand.Provider.ID(), targetModel, lastErr)
		}
		fbReq := req
		fbReq.Model = targetModel
		emitted = false
		u, st, ferr := cand.Provider.Stream(ctx, fbReq, wrapped)
		if ferr == nil {
			return u, st, nil
		}
		if emitted || ctx.Err() != nil || !ShouldFallback(ferr) {
			return u, st, ferr
		}
		lastErr = ferr
		fromID = cand.Provider.ID()
	}
	return Usage{}, "", lastErr
}

// ShouldFallback reports whether err represents a provider outage, rate limit,
// auth failure, or transport drop suitable for failing over to a backup model.
// Context overflow and cancellation should NOT trigger provider failover.
func ShouldFallback(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrContextOverflow) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable() || errors.Is(apiErr.Kind, ErrAuth) || apiErr.StatusCode >= 500 || apiErr.StatusCode == 429 || apiErr.StatusCode == 529
	}
	return true
}
