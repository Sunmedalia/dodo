package muxrpc

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

// InboxMessageLookup identifies one inbox message across numeric ID, display code,
// or single-element list parameters accepted by CLI/RPC callers.
type InboxMessageLookup struct {
	MessageID   uint64
	MessageRef  string
	IDs         []uint64
	MessageRefs []string
}

// InboxListOutcome returns raw inbox domain messages plus pagination/unread counts.
type InboxListOutcome struct {
	Messages  []inbox.Message
	Total     int
	Truncated bool
	Unread    int
}

// InboxSendOutcome returns the persisted inbox message, optional delivery state,
// and any auto-delivery advisory warning.
type InboxSendOutcome struct {
	Message  inbox.Message
	Delivery *appport.InboxDeliveryRecord
	Warning  string
}

// InboxAckInput carries transport-free ack/unack parameters including legacy
// singular messageId/messageRef selectors.
type InboxAckInput struct {
	appport.InboxAckRequest
	MessageID  uint64
	MessageRef string
}

// InboxDeleteInput carries transport-free delete parameters including legacy
// singular messageId/messageRef selectors.
type InboxDeleteInput struct {
	appport.InboxDeleteRequest
	MessageID  uint64
	MessageRef string
}

// InboxBackend exposes transport-free shared inbox operations.
type InboxBackend interface {
	Available() bool
	Path() string
	ResolveIdentity(target string) (string, error)
	GetMessage(lookup InboxMessageLookup) (inbox.Message, *appport.InboxDeliveryRecord, error)
	DeliveryByRef(lookup InboxMessageLookup) (appport.InboxDeliveryRecord, error)
	PendingRetries() []appport.InboxDeliveryRecord
	RetrySchedule(ctx context.Context, lookup InboxMessageLookup) (*appport.InboxDeliveryRecord, error)
	CompleteDelivery(lookup InboxMessageLookup) (appport.InboxDeliveryRecord, error)
	ListMessages(req appport.InboxListRequest) (InboxListOutcome, error)
	SendMessage(req appport.InboxSendRequest) (InboxSendOutcome, error)
	AckMessages(req InboxAckInput) (appport.InboxMutationResult, error)
	DeleteMessages(req InboxDeleteInput) (appport.InboxMutationResult, error)
	ClearMessages(workspaceID int, target string, allWorkspaces bool) (appport.InboxMutationResult, error)
}

// InboxHandler translates daemon.MuxInboxRequest/Response wire DTOs to and from InboxBackend.
type InboxHandler struct {
	backend InboxBackend
}

// NewInboxHandler constructs a daemon wire adapter for shared inbox RPCs.
func NewInboxHandler(backend InboxBackend) *InboxHandler {
	return &InboxHandler{backend: backend}
}

func inboxMessageToDTO(m inbox.Message) daemon.MuxInboxMessage {
	return daemon.MuxInboxMessage{
		ID:               m.ID,
		Code:             m.Code,
		Timestamp:        m.Timestamp,
		WorkspaceID:      m.WorkspaceID,
		Workspace:        m.Workspace,
		PaneID:           m.PaneID,
		PaneRef:          m.PaneRef,
		PaneTag:          m.PaneTag,
		ReplyTo:          m.ReplyTo,
		ReplyToCode:      m.ReplyToCode,
		Supersedes:       m.Supersedes,
		SupersedesCode:   m.SupersedesCode,
		SupersededBy:     m.SupersededBy,
		SupersededByCode: m.SupersededByCode,
		From:             m.From,
		To:               m.To,
		Kind:             m.Kind,
		Event:            m.Event,
		Title:            m.Title,
		Body:             m.Body,
		FilePath:         m.FilePath,
		RecipientName:    m.RecipientName,
		RecipientRef:     m.RecipientRef,
		InjectedBy:       m.InjectedBy,
		InjectCount:      m.InjectCount,
		Expired:          m.Expired,
		ExpiredReason:    m.ExpiredReason,
		RepliedBy:        m.RepliedBy,
		ReadBy:           m.ReadBy,
	}
}

func inboxMessagesToDTO(msgs []inbox.Message) []daemon.MuxInboxMessage {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]daemon.MuxInboxMessage, len(msgs))
	for i, m := range msgs {
		out[i] = inboxMessageToDTO(m)
	}
	return out
}

func inboxDeliveryToDTO(rec *appport.InboxDeliveryRecord) *daemon.MuxInboxDeliveryRecord {
	if rec == nil {
		return nil
	}
	return &daemon.MuxInboxDeliveryRecord{
		MessageID: rec.MessageID,
		DisplayID: rec.DisplayID,
		State:     rec.State,
		RunID:     rec.RunID,
		Target:    rec.Target,
		Kind:      rec.Kind,
		LastError: rec.LastError,
		Attempts:  rec.Attempts,
		UpdatedAt: rec.UpdatedAt,
	}
}

// Inbox handles `mux.inbox`.
func (h *InboxHandler) Inbox(ctx context.Context, req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	if h == nil || h.backend == nil || !h.backend.Available() {
		return daemon.MuxInboxResponse{}, InvalidControl("shared inbox is unavailable")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
	}
	if action == "scoped-ack" || action == "scoped-unack" {
		action = strings.TrimPrefix(action, "scoped-")
	}
	lookup := InboxMessageLookup{
		MessageID:   req.MessageID,
		MessageRef:  req.MessageRef,
		IDs:         req.IDs,
		MessageRefs: req.MessageRefs,
	}
	path := h.backend.Path()

	switch action {
	case "identity":
		id, err := h.backend.ResolveIdentity(req.Target)
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		return daemon.MuxInboxResponse{OK: true, Identity: id}, nil

	case "path":
		return daemon.MuxInboxResponse{OK: true, Path: path}, nil

	case "get":
		msg, del, err := h.backend.GetMessage(lookup)
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		dto := inboxMessageToDTO(msg)
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Message:  &dto,
			Delivery: inboxDeliveryToDTO(del),
		}, nil

	case "delivery":
		rec, err := h.backend.DeliveryByRef(lookup)
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Delivery: inboxDeliveryToDTO(&rec),
		}, nil

	case "pending_retries", "pending-retries":
		recs := h.backend.PendingRetries()
		dtos := make([]daemon.MuxInboxDeliveryRecord, 0, len(recs))
		for i := range recs {
			dtos = append(dtos, *inboxDeliveryToDTO(&recs[i]))
		}
		return daemon.MuxInboxResponse{
			OK:         true,
			Path:       path,
			Deliveries: dtos,
			Total:      len(dtos),
		}, nil

	case "retry_schedule", "retry-schedule":
		rec, err := h.backend.RetrySchedule(ctx, lookup)
		if err != nil {
			mapped := MapDomainError(err)
			if rec != nil {
				res := daemon.MuxInboxResponse{OK: false, Path: path, Delivery: inboxDeliveryToDTO(rec)}
				code := daemon.CodeControlInvalid
				if ce, ok := mapped.(*daemon.ControlError); ok && ce != nil && ce.Code != "" {
					code = ce.Code
				}
				return res, ControlErrorWithPayload(code, ErrorMessage(mapped), res)
			}
			return daemon.MuxInboxResponse{}, mapped
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Delivery: inboxDeliveryToDTO(rec),
			Affected: 1,
		}, nil

	case "complete":
		rec, err := h.backend.CompleteDelivery(lookup)
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Delivery: inboxDeliveryToDTO(&rec),
			Affected: 1,
		}, nil

	case "list":
		out, err := h.backend.ListMessages(appport.InboxListRequest{
			Target:            req.Target,
			WorkspaceID:       req.WorkspaceID,
			AllWorkspaces:     req.AllWorkspaces,
			From:              req.From,
			To:                req.To,
			DirectOnly:        req.DirectOnly,
			Kind:              req.Kind,
			Reader:            req.Reader,
			UnreadOnly:        req.UnreadOnly,
			IncludeSuperseded: req.IncludeSuperseded,
			SinceID:           req.SinceID,
			SinceRef:          req.SinceRef,
			Limit:             req.Limit,
		})
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		return daemon.MuxInboxResponse{
			OK:        true,
			Path:      path,
			Messages:  inboxMessagesToDTO(out.Messages),
			Total:     out.Total,
			Truncated: out.Truncated,
			Unread:    out.Unread,
		}, nil

	case "send":
		out, err := h.backend.SendMessage(appport.InboxSendRequest{
			SenderPane:    req.SenderPane,
			Target:        req.Target,
			WorkspaceID:   req.WorkspaceID,
			From:          req.From,
			To:            req.To,
			Kind:          req.Kind,
			Event:         req.Event,
			Title:         req.Title,
			Body:          req.Body,
			FilePath:      req.FilePath,
			ReplyTo:       req.ReplyTo,
			ReplyToRef:    req.ReplyToRef,
			Supersedes:    req.Supersedes,
			SupersedesRef: req.SupersedesRef,
		})
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		dto := inboxMessageToDTO(out.Message)
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Message:  &dto,
			Affected: 1,
			Delivery: inboxDeliveryToDTO(out.Delivery),
			Warning:  out.Warning,
		}, nil

	case "ack", "unack":
		res, err := h.backend.AckMessages(InboxAckInput{
			InboxAckRequest: appport.InboxAckRequest{
				Unread:      action == "unack",
				AllMessages: req.AllMessages,
				SenderPane:  req.SenderPane,
				Target:      req.Target,
				WorkspaceID: req.WorkspaceID,
				Reader:      req.Reader,
				UpToID:      req.UpToID,
				UpToRef:     req.UpToRef,
				IDs:         req.IDs,
				MessageRefs: req.MessageRefs,
			},
			MessageID:  req.MessageID,
			MessageRef: req.MessageRef,
		})
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Identity: res.Identity,
			Affected: res.Affected,
			Unread:   res.Unread,
		}, nil

	case "delete":
		res, err := h.backend.DeleteMessages(InboxDeleteInput{
			InboxDeleteRequest: appport.InboxDeleteRequest{
				SkipInvalid: req.SkipInvalid,
				IDs:         req.IDs,
				MessageRefs: req.MessageRefs,
			},
			MessageID:  req.MessageID,
			MessageRef: req.MessageRef,
		})
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Affected: res.Affected,
			Skipped:  res.Skipped,
		}, nil

	case "clear":
		res, err := h.backend.ClearMessages(req.WorkspaceID, req.Target, req.AllWorkspaces)
		if err != nil {
			return daemon.MuxInboxResponse{}, MapDomainError(err)
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     path,
			Affected: res.Affected,
		}, nil

	default:
		return daemon.MuxInboxResponse{}, InvalidControl(fmt.Sprintf("unknown inbox action %q (expected list|get|send|ack|unack|delete|clear|path|delivery|pending_retries|retry_schedule|complete)", req.Action))
	}
}

// RegisterInboxHandlers registers shared inbox actions on r.
func RegisterInboxHandlers(r *Router, backend InboxBackend) {
	h := NewInboxHandler(backend)
	HandleTyped(r, daemon.ActionMuxInbox, h.Inbox)
}
