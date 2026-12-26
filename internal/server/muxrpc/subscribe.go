package muxrpc

import (
	"context"
	"encoding/json"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/daemon"
)

// SubscribeRequest carries transport-free subscription options for `mux events`,
// `mux follow`, live 60fps terminal streaming, and incremental agent streaming.
type SubscribeRequest struct {
	Kind             string
	Target           string
	Types            []string
	Replay           bool
	SinceSeq         uint64
	SinceRevision    uint64
	ExpectedDaemonID string
	NoFollow         bool
	Limit            int
	ANSI             bool
	ScrollbackLines  int
	IncludeSnapshot  bool
	Width            int
	Height           int
	MaxFPS           int
	CallerPaneUID    string
	CallerPaneRef    string
}

// StreamEvent carries one event emitted over an events or follow stream.
type StreamEvent struct {
	events.Event
	DaemonID       string
	ResyncRequired bool
	ResyncReason   string
}

// SubscribeBackend streams transport-free events and terminal follow updates.
type SubscribeBackend interface {
	SubscribeStream(ctx context.Context, peerPID int, req SubscribeRequest, onReady func() error, emit func(StreamEvent) error) error
}

// TerminalStreamBackend streams 60fps dirty-row TerminalFrame updates.
type TerminalStreamBackend interface {
	SubscribeTerminalStream(ctx context.Context, req appport.TerminalStreamRequest, onReady func() error, emit func(appport.TerminalFrame) error) error
}

// AgentStreamBackend streams incremental AgentStreamEvent updates.
type AgentStreamBackend interface {
	SubscribeAgentStream(ctx context.Context, target string, sinceRevision uint64, onReady func() error, emit func(appport.AgentStreamEvent) error) error
}

// SubscribeHandler translates daemon subscribe payloads and MuxEvent frames to SubscribeBackend.
type SubscribeHandler struct {
	backend SubscribeBackend
}

// NewSubscribeHandler constructs a daemon wire adapter for streaming subscribe RPCs.
func NewSubscribeHandler(backend SubscribeBackend) *SubscribeHandler {
	return &SubscribeHandler{backend: backend}
}

func streamEventToDTO(ev StreamEvent) daemon.MuxEvent {
	var exitCode *int
	if ev.ExitCode != nil {
		v := *ev.ExitCode
		exitCode = &v
	}
	return daemon.MuxEvent{
		InboxFrom:      ev.InboxFrom,
		InboxTo:        ev.InboxTo,
		InboxKind:      ev.InboxKind,
		InboxRecipient: ev.InboxRecipient,
		InboxRef:       ev.InboxRef,
		InboxID:        ev.InboxID,
		GroupID:        ev.GroupID,
		GroupAlias:     ev.GroupAlias,
		Seq:            ev.Seq,
		Type:           ev.Type,
		DaemonID:       ev.DaemonID,
		ResyncRequired: ev.ResyncRequired,
		ResyncReason:   ev.ResyncReason,
		TimestampMs:    ev.TimestampMs,
		WorkspaceRef:   ev.WorkspaceRef,
		TabRef:         ev.TabRef,
		PaneRef:        ev.PaneRef,
		PaneUID:        ev.PaneUID,
		WorkspaceID:    ev.WorkspaceID,
		TabID:          ev.TabID,
		PaneID:         ev.PaneID,
		ExitCode:       exitCode,
		Detail:         ev.Detail,
		Text:           ev.Text,
	}
}

// HandleSubscribeRPC decodes daemon.MuxSubscribeRequest, extracts Unix-socket
// peer credentials at the daemon transport boundary, and marshals emitted
// StreamEvent items into daemon.MuxEvent JSON frames.
func (h *SubscribeHandler) HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
	if h == nil || h.backend == nil {
		return InvalidControl("subscribe service unavailable")
	}
	var req daemon.MuxSubscribeRequest
	if err := DecodeOptionalJSON(payload, &req); err != nil {
		return InvalidControl(err.Error())
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case daemon.SubscribeKindTerminal:
		tb, ok := h.backend.(TerminalStreamBackend)
		if !ok {
			return InvalidControl("terminal streaming unavailable")
		}
		err := tb.SubscribeTerminalStream(ctx, appport.TerminalStreamRequest{
			Target:   req.Target,
			ClientID: req.ClientID,
			Width:    req.Width,
			Height:   req.Height,
			MaxFPS:   req.MaxFPS,
		}, func() error {
			return emit(nil)
		}, func(frame appport.TerminalFrame) error {
			raw, mErr := json.Marshal(frame)
			if mErr != nil {
				return mErr
			}
			return emit(raw)
		})
		if err != nil {
			return MapDomainError(err)
		}
		return nil
	case daemon.SubscribeKindAgent:
		ab, ok := h.backend.(AgentStreamBackend)
		if !ok {
			return InvalidControl("agent streaming unavailable")
		}
		err := ab.SubscribeAgentStream(ctx, req.Target, req.SinceRevision, func() error {
			return emit(nil)
		}, func(ev appport.AgentStreamEvent) error {
			raw, mErr := json.Marshal(ev)
			if mErr != nil {
				return mErr
			}
			return emit(raw)
		})
		if err != nil {
			return MapDomainError(err)
		}
		return nil
	}

	in := SubscribeRequest{
		Kind:             req.Kind,
		Target:           req.Target,
		Types:            req.Types,
		Replay:           req.Replay,
		SinceSeq:         req.SinceSeq,
		SinceRevision:    req.SinceRevision,
		ExpectedDaemonID: req.ExpectedDaemonID,
		NoFollow:         req.NoFollow,
		Limit:            req.Limit,
		ANSI:             req.ANSI,
		ScrollbackLines:  req.ScrollbackLines,
		IncludeSnapshot:  req.IncludeSnapshot,
		Width:            req.Width,
		Height:           req.Height,
		MaxFPS:           req.MaxFPS,
		CallerPaneUID:    req.CallerPaneUID,
		CallerPaneRef:    req.CallerPaneRef,
	}
	peerPID := daemon.ControlPeerPID(ctx)
	err := h.backend.SubscribeStream(ctx, peerPID, in, func() error {
		return emit(nil)
	}, func(ev StreamEvent) error {
		raw, mErr := json.Marshal(streamEventToDTO(ev))
		if mErr != nil {
			return nil
		}
		return emit(raw)
	})
	if err != nil {
		return MapDomainError(err)
	}
	return nil
}
