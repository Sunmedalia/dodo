package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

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

func deliveryRecordToDTO(rec InboxDeliveryRecord) *daemon.MuxInboxDeliveryRecord {
	return &daemon.MuxInboxDeliveryRecord{
		MessageID: rec.MessageID,
		DisplayID: rec.DisplayID,
		State:     string(rec.State),
		RunID:     rec.RunID,
		Target:    rec.Target,
		Kind:      rec.Kind,
		LastError: rec.LastError,
		Attempts:  rec.Attempts,
		UpdatedAt: rec.UpdatedAt,
	}
}

func inboxControlErr(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "not found") {
		return notFoundControl(err.Error())
	}
	return invalidControl(err.Error())
}

// Inbox implements muxrpc.InboxControlService by forwarding directly to HandleRPC.
func (s *InboxService) Inbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	return s.HandleRPC(req)
}

func (m *WorkspaceManager) muxInbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	return m.Inbox().HandleRPC(req)
}

// HandleRPC executes a `dodo mux inbox` / `dodo inbox` RPC request through
// InboxService's single unified delivery, ack, and event pipeline.
func (s *InboxService) HandleRPC(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	if s == nil || s.store == nil {
		return daemon.MuxInboxResponse{}, invalidControl("shared inbox is unavailable")
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
	}
	if action == "scoped-ack" || action == "scoped-unack" {
		action = strings.TrimPrefix(action, "scoped-")
	}
	switch action {
	case "identity":
		if s.locator == nil {
			return daemon.MuxInboxResponse{}, invalidControl("unknown inbox pane")
		}
		info, err := s.locator.ResolvePane(req.Target)
		if err != nil || (info.PaneID == 0 && info.PaneUID == "" && info.PaneRef == "") {
			return daemon.MuxInboxResponse{}, invalidControl("unknown inbox pane")
		}
		return daemon.MuxInboxResponse{OK: true, Identity: info.PaneName}, nil

	case "path":
		return daemon.MuxInboxResponse{
			OK:   true,
			Path: s.Path(),
		}, nil

	case "get":
		id, err := inbox.ResolveToolGetID(s, req.MessageID, req.MessageRef, req.IDs, req.MessageRefs)
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		msg, ok := s.Get(id)
		if !ok {
			return daemon.MuxInboxResponse{}, notFoundControl(fmt.Sprintf("inbox message %s not found", inbox.FormatMessageID(id)))
		}
		var delDTO *daemon.MuxInboxDeliveryRecord
		if rec, found := s.DeliveryStatus(msg.DisplayID()); found {
			delDTO = deliveryRecordToDTO(rec)
		}
		dto := inboxMessageToDTO(msg)
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     s.Path(),
			Message:  &dto,
			Delivery: delDTO,
		}, nil

	case "delivery":
		id, err := inbox.ResolveToolGetID(s, req.MessageID, req.MessageRef, req.IDs, req.MessageRefs)
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		ref := strings.TrimSpace(req.MessageRef)
		if ref == "" {
			ref = inbox.FormatMessageID(id)
		}
		rec, ok := s.DeliveryStatus(ref)
		if !ok {
			return daemon.MuxInboxResponse{}, notFoundControl(fmt.Sprintf("inbox message %s not found", ref))
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     s.Path(),
			Delivery: deliveryRecordToDTO(rec),
		}, nil

	case "pending_retries", "pending-retries":
		recs := s.PendingScheduleRetries()
		dtos := make([]daemon.MuxInboxDeliveryRecord, 0, len(recs))
		for _, rec := range recs {
			dtos = append(dtos, *deliveryRecordToDTO(rec))
		}
		return daemon.MuxInboxResponse{
			OK:         true,
			Path:       s.Path(),
			Deliveries: dtos,
			Total:      len(dtos),
		}, nil

	case "retry_schedule", "retry-schedule":
		id, err := inbox.ResolveToolGetID(s, req.MessageID, req.MessageRef, req.IDs, req.MessageRefs)
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		ref := strings.TrimSpace(req.MessageRef)
		if ref == "" {
			ref = inbox.FormatMessageID(id)
		}
		rec, rerr := s.RetryScheduleNotification(context.Background(), ref)
		if rerr != nil {
			res := daemon.MuxInboxResponse{OK: false, Path: s.Path(), Delivery: deliveryRecordToDTO(rec)}
			ce := inboxControlErr(rerr)
			if raw, merr := json.Marshal(res); merr == nil {
				var ctrlErr *daemon.ControlError
				if errors.As(ce, &ctrlErr) && ctrlErr != nil {
					ctrlErr.Payload = raw
				}
			}
			return res, ce
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     s.Path(),
			Delivery: deliveryRecordToDTO(rec),
			Affected: 1,
		}, nil

	case "complete":
		id, err := inbox.ResolveToolGetID(s, req.MessageID, req.MessageRef, req.IDs, req.MessageRefs)
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		ref := strings.TrimSpace(req.MessageRef)
		if ref == "" {
			ref = inbox.FormatMessageID(id)
		}
		if !s.MarkDeliveryCompleted(ref) {
			return daemon.MuxInboxResponse{}, notFoundControl(fmt.Sprintf("inbox message %s not found", ref))
		}
		rec, _ := s.DeliveryStatus(ref)
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     s.Path(),
			Delivery: deliveryRecordToDTO(rec),
			Affected: 1,
		}, nil

	case "list":
		return s.handleRPCList(req)

	case "send":
		return s.handleRPCSend(req)

	case "ack", "unack":
		return s.handleRPCAck(action, req)

	case "delete":
		return s.handleRPCDelete(req)

	case "clear":
		return s.handleRPCClear(req)

	default:
		return daemon.MuxInboxResponse{}, invalidControl(fmt.Sprintf("unknown inbox action %q (expected list|get|send|ack|unack|delete|clear|path|delivery|pending_retries|retry_schedule|complete)", req.Action))
	}
}

func (s *InboxService) handleRPCList(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	if req.Limit < 0 {
		return daemon.MuxInboxResponse{}, invalidControl(fmt.Sprintf("invalid limit %d: must be >= 0", req.Limit))
	}
	sinceID, rerr := inbox.ResolveSinceID(s, req.SinceID, req.SinceRef)
	if rerr != nil {
		return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
	}
	wsID := 0
	if !req.AllWorkspaces {
		wsID = req.WorkspaceID
		if wsID <= 0 && strings.TrimSpace(req.Target) != "" && s.locator != nil {
			if info, err := s.locator.ResolvePane(req.Target); err == nil && info.WorkspaceID > 0 {
				wsID = info.WorkspaceID
			}
		}
	}
	reader := strings.TrimSpace(req.Reader)
	if reader == "" && req.To != "" && req.To != "*" {
		reader = req.To
	}
	var paneAliases []string
	if t := strings.TrimSpace(req.Target); t != "" && reader != "" && s.locator != nil {
		if info, err := s.locator.ResolvePane(t); err == nil && info.WorkspaceID > 0 && (info.PaneID > 0 || info.PaneUID != "" || info.PaneRef != "") {
			rn := inbox.NormalizeRecipient(reader)
			ref := inbox.NormalizeRecipient(info.PaneRef)
			uid := inbox.NormalizeRecipient(info.PaneUID)
			if rn == info.PaneName || (uid != "" && rn == uid) || (ref != "" && rn == ref) {
				for _, a := range []string{uid, ref} {
					if a != "" {
						paneAliases = append(paneAliases, a)
					}
				}
			}
		}
	}
	f := inbox.Filter{
		WorkspaceID:       wsID,
		SinceID:           sinceID,
		From:              req.From,
		Kind:              req.Kind,
		IncludeSuperseded: req.IncludeSuperseded,
		Limit:             req.Limit,
		PaneAliases:       paneAliases,
	}
	if req.DirectOnly && req.To != "" {
		f.DirectTo = req.To
	} else if req.To != "" {
		f.To = req.To
	}
	if reader == "" {
		reader = "human"
	}
	if req.UnreadOnly {
		f.UnreadFor = reader
	}
	if f.To == "" && f.DirectTo == "" && inbox.NormalizeRecipient(reader) != "human" && (req.UnreadOnly || len(paneAliases) > 0) {
		f.To = reader
	}
	msgs, total, truncated := s.ListWithMeta(f)
	return daemon.MuxInboxResponse{
		OK:        true,
		Path:      s.Path(),
		Messages:  inboxMessagesToDTO(msgs),
		Total:     total,
		Truncated: truncated,
		Unread:    s.UnreadForFilter(f, reader),
	}, nil
}

func (s *InboxService) handleRPCSend(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	title, body, kind, perr := inbox.PrepareToolSend(req.Title, req.Body, req.Kind)
	if perr != nil {
		return daemon.MuxInboxResponse{}, invalidControl(perr.Error())
	}
	wsID := req.WorkspaceID
	wsTitle := ""
	paneID := 0
	if s.locator != nil {
		if req.SenderPane != "" {
			sender, err := s.locator.ResolvePane(req.SenderPane)
			if err != nil || (sender.PaneID == 0 && sender.PaneUID == "" && sender.PaneRef == "") {
				return daemon.MuxInboxResponse{}, invalidControl("invalid sender pane")
			}
			paneID = sender.PaneID
			if wsID <= 0 && !inbox.IsPaneAddress(req.To) && req.Target == "" && sender.WorkspaceID > 0 {
				wsID = sender.WorkspaceID
				wsTitle = sender.WorkspaceName
			}
			if sender.PaneName != "" {
				if req.From != "" && inbox.NormalizeRecipient(req.From) != sender.PaneName {
					return daemon.MuxInboxResponse{}, invalidControl("sender does not match pane identity")
				}
				req.From = sender.PaneName
			} else if req.From == "" {
				req.From = sender.PaneUID
			}
		}
		if req.To == "" && req.Target != "" {
			target, err := s.locator.ResolvePane(req.Target)
			if err != nil || (target.PaneID == 0 && target.PaneUID == "" && target.PaneRef == "") || (wsID > 0 && wsID != target.WorkspaceID) {
				return daemon.MuxInboxResponse{}, invalidControl("invalid or conflicting inbox target")
			}
			wsID = target.WorkspaceID
			wsTitle = target.WorkspaceName
			req.To = target.PaneRef
		} else if inbox.IsPaneAddress(req.To) {
			target, err := s.locator.ResolvePane(inbox.NormalizeRecipient(req.To))
			if err != nil || (target.PaneID == 0 && target.PaneUID == "" && target.PaneRef == "") || (wsID > 0 && wsID != target.WorkspaceID) {
				return daemon.MuxInboxResponse{}, invalidControl("invalid or conflicting inbox target")
			}
			wsID = target.WorkspaceID
			wsTitle = target.WorkspaceName
		} else if req.SenderPane == "" && strings.TrimSpace(req.Target) != "" {
			if target, err := s.locator.ResolvePane(req.Target); err == nil && target.WorkspaceID > 0 {
				if wsID <= 0 {
					wsID = target.WorkspaceID
					wsTitle = target.WorkspaceName
					paneID = target.PaneID
				} else if target.WorkspaceID == wsID {
					wsTitle = target.WorkspaceName
					paneID = target.PaneID
				}
			}
		}
		if wsID == 0 {
			actWS, actTitle, actPane := s.locator.ActiveTarget()
			wsID = actWS
			wsTitle = actTitle
			if paneID == 0 {
				paneID = actPane
			}
		} else if wsTitle == "" {
			wsTitle = s.locator.WorkspaceTitle(wsID)
		}
	}

	from := strings.TrimSpace(req.From)
	if from == "" {
		from = "external"
	}
	saved, err := s.PostErr(inbox.Message{
		WorkspaceID:    wsID,
		Workspace:      wsTitle,
		PaneID:         paneID,
		ReplyTo:        req.ReplyTo,
		ReplyToCode:    strings.TrimSpace(req.ReplyToRef),
		Supersedes:     req.Supersedes,
		SupersedesCode: strings.TrimSpace(req.SupersedesRef),
		From:           from,
		To:             req.To,
		Kind:           kind,
		Event:          req.Event,
		Title:          title,
		Body:           body,
		FilePath:       req.FilePath,
	})
	if err != nil && saved.ID == 0 {
		return daemon.MuxInboxResponse{}, inboxControlErr(err)
	}
	warning := s.DeliveryWarning(saved)
	if err != nil {
		warning = strings.TrimSpace(warning + " " + err.Error())
	}
	var delDTO *daemon.MuxInboxDeliveryRecord
	if rec, found := s.DeliveryStatus(saved.DisplayID()); found {
		delDTO = deliveryRecordToDTO(rec)
	}
	dto := inboxMessageToDTO(saved)
	return daemon.MuxInboxResponse{
		OK:       true,
		Path:     s.Path(),
		Message:  &dto,
		Affected: 1,
		Delivery: delDTO,
		Warning:  warning,
	}, nil
}

func (s *InboxService) handleRPCAck(action string, req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	reader := strings.TrimSpace(req.Reader)
	inferredFromPane := false
	unnamedPane := false
	var senderPaneUID, senderPaneRef string
	if strings.TrimSpace(req.SenderPane) != "" && s.locator != nil {
		if sender, err := s.locator.ResolvePane(req.SenderPane); err == nil && (sender.PaneID > 0 || sender.PaneUID != "" || sender.PaneRef != "") {
			if reader == "" {
				inferredFromPane = true
				senderPaneUID = sender.PaneUID
				senderPaneRef = sender.PaneRef
				if sender.RecipientName != "" {
					reader = sender.RecipientName
				} else {
					unnamedPane = true
					reader = sender.PaneName
					if reader == "" {
						reader = senderPaneUID
					}
				}
			} else if sender.RecipientName == "" {
				rn := inbox.NormalizeRecipient(reader)
				if rn != "" && (rn == sender.PaneName || (sender.PaneRef != "" && rn == inbox.NormalizeRecipient(sender.PaneRef))) {
					unnamedPane = true
					senderPaneUID = sender.PaneUID
					senderPaneRef = sender.PaneRef
				}
			}
		}
	}
	if !inbox.ValidIdentity(reader) {
		return daemon.MuxInboxResponse{}, invalidControl("ack/unack requires a valid reader")
	}
	ids, upToID, rerr := inbox.ResolveToolTargets(s, req.IDs, req.MessageRefs, req.UpToID, req.UpToRef, req.MessageID, req.MessageRef)
	if rerr != nil {
		return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
	}
	if req.WorkspaceID < 0 || (req.AllMessages && (len(ids) > 0 || upToID > 0)) || (len(ids) > 0 && upToID > 0) {
		return daemon.MuxInboxResponse{}, invalidControl("invalid inbox read scope")
	}
	if len(ids) == 0 && upToID == 0 && !req.AllMessages {
		return daemon.MuxInboxResponse{}, invalidControl("specify IDs, --up-to or --all")
	}
	requireKnown := !inferredFromPane
	mark := func(reader string, ids []uint64, upTo uint64, known bool) (int, error) {
		return s.commitRead(inbox.ReadChange{
			Reader: reader, IDs: ids, UpTo: upTo, WorkspaceID: req.WorkspaceID, Unread: action == "unack", RequireKnown: known,
		}, action == "ack")
	}
	var n int
	var err error
	if unnamedPane && senderPaneUID != "" && !strings.EqualFold(reader, senderPaneUID) {
		var paneIDs, otherIDs []uint64
		if len(ids) > 0 {
			for _, id := range ids {
				if msg, ok := s.Get(id); ok && msg.RecipientName == "" && inbox.IsPaneAddress(msg.To) &&
					(msg.IsDirectTo(senderPaneUID) || (senderPaneRef != "" && msg.IsDirectTo(senderPaneRef))) {
					paneIDs = append(paneIDs, id)
				} else {
					otherIDs = append(otherIDs, id)
				}
			}
			if len(paneIDs) > 0 {
				var pn int
				pn, err = mark(senderPaneUID, paneIDs, 0, false)
				n += pn
				if len(otherIDs) == 0 {
					reader = senderPaneUID
				}
			}
			if err == nil && len(otherIDs) > 0 {
				var on int
				on, err = mark(reader, otherIDs, 0, false)
				n += on
			}
		} else {
			paneAliases := []string{senderPaneUID}
			if senderPaneRef != "" {
				paneAliases = append(paneAliases, senderPaneRef)
			}
			for _, msg := range s.List(inbox.Filter{WorkspaceID: req.WorkspaceID, DirectToAny: paneAliases, IncludeSuperseded: true}) {
				if upToID > 0 && msg.ID > upToID {
					continue
				}
				if msg.RecipientName == "" && inbox.IsPaneAddress(msg.To) {
					paneIDs = append(paneIDs, msg.ID)
				}
			}
			if len(paneIDs) > 0 {
				var pn int
				pn, err = mark(senderPaneUID, paneIDs, 0, false)
				n += pn
			}
			if err == nil {
				var on int
				on, err = mark(reader, nil, upToID, false)
				n += on
			}
		}
	} else {
		n, err = mark(reader, ids, upToID, requireKnown)
	}
	if n > 0 {
		s.emitChange()
	}
	if err != nil {
		return daemon.MuxInboxResponse{}, inboxControlErr(err)
	}
	unreadRem := s.UnreadCount(reader, req.WorkspaceID)
	if unnamedPane && senderPaneUID != "" && !strings.EqualFold(reader, senderPaneUID) {
		paneAliases := []string{senderPaneUID}
		if senderPaneRef != "" {
			paneAliases = append(paneAliases, senderPaneRef)
		}
		for _, msg := range s.List(inbox.Filter{WorkspaceID: req.WorkspaceID, DirectToAny: paneAliases, UnreadFor: senderPaneUID}) {
			if msg.RecipientName == "" && inbox.IsPaneAddress(msg.To) {
				unreadRem++
			}
		}
	}
	return daemon.MuxInboxResponse{
		OK:       true,
		Path:     s.Path(),
		Identity: reader,
		Affected: n,
		Unread:   unreadRem,
	}, nil
}

func (s *InboxService) handleRPCDelete(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	if req.SkipInvalid {
		n, skipped, err := s.store.DeleteAvailable(req.MessageRefs)
		if err != nil {
			return daemon.MuxInboxResponse{}, inboxControlErr(err)
		}
		if n > 0 {
			s.pruneMissingDeliveries(false)
			s.emitChange()
		}
		return daemon.MuxInboxResponse{OK: true, Path: s.Path(), Affected: n, Skipped: skipped}, nil
	}
	ids, _, rerr := inbox.ResolveToolTargets(s, req.IDs, req.MessageRefs, 0, "", req.MessageID, req.MessageRef)
	if rerr != nil {
		return daemon.MuxInboxResponse{}, inboxControlErr(rerr)
	}
	if len(ids) == 0 {
		return daemon.MuxInboxResponse{}, invalidControl("inbox delete requires at least one message id")
	}
	n, err := s.DeleteErr(ids)
	if err != nil {
		return daemon.MuxInboxResponse{}, inboxControlErr(err)
	}
	return daemon.MuxInboxResponse{
		OK:       true,
		Path:     s.Path(),
		Affected: n,
	}, nil
}

func (s *InboxService) handleRPCClear(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	if req.AllWorkspaces {
		n, err := s.ClearErr(0)
		if err != nil {
			return daemon.MuxInboxResponse{}, err
		}
		return daemon.MuxInboxResponse{
			OK:       true,
			Path:     s.Path(),
			Affected: n,
		}, nil
	}
	wsID := req.WorkspaceID
	if wsID <= 0 && strings.TrimSpace(req.Target) != "" && s.locator != nil {
		info, err := s.locator.ResolvePane(req.Target)
		if err != nil {
			return daemon.MuxInboxResponse{}, err
		}
		wsID = info.WorkspaceID
	}
	if wsID <= 0 && s.locator != nil {
		actWS, _, _ := s.locator.ActiveTarget()
		wsID = actWS
	}
	if wsID <= 0 {
		return daemon.MuxInboxResponse{}, invalidControl("cannot determine workspace to clear; specify --workspace or pass --all")
	}
	n, err := s.ClearErr(wsID)
	if err != nil {
		return daemon.MuxInboxResponse{}, err
	}
	return daemon.MuxInboxResponse{
		OK:       true,
		Path:     s.Path(),
		Affected: n,
	}, nil
}

// UnreadForFilter counts unread messages for reader using the exact recipient,
// direct, sender, kind, workspace and cursor scope of f (ignoring Limit).
func (s *InboxService) UnreadForFilter(f inbox.Filter, reader string) int {
	if s == nil || s.store == nil {
		return 0
	}
	f.Limit = 0
	f.UnreadFor = reader
	f.IncludeSuperseded = false
	if f.To == "" && f.DirectTo == "" && inbox.NormalizeRecipient(reader) != "human" {
		f.To = reader
	}
	_, total, _ := s.store.ListWithMeta(f)
	return total
}

func agentSupportsInboxInjection(agentName string) bool {
	if supportsHookContextInjection(agentName) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(agentName), "pi")
}

// DeliveryWarning explains when a stored message is unlikely to reach its
// recipient automatically via turn-start hooks.
func (s *InboxService) DeliveryWarning(msg inbox.Message) string {
	if s == nil || s.locator == nil || msg.IsBroadcast() {
		return ""
	}
	to := inbox.NormalizeRecipient(msg.To)
	if to == "human" || to == "cli" || to == "external" {
		return ""
	}
	checkCandidate := func(c InboxPaneInfo) (bool, string) {
		if c.PaneKind == PaneAgent {
			return true, ""
		}
		if c.ExternalAgent == "" {
			return false, "no agent hook has reported from this pane"
		}
		if c.ExternalStale {
			return false, fmt.Sprintf("agent %q hook state is stale (no longer running in this pane)", c.ExternalAgent)
		}
		if !agentSupportsInboxInjection(c.ExternalAgent) {
			return false, fmt.Sprintf("agent %q does not support hook context injection", c.ExternalAgent)
		}
		return true, ""
	}
	const poll = "; the recipient must run `dodo inbox unread` to see it"
	if inbox.IsPaneAddress(to) {
		info, err := s.locator.ResolvePane(to)
		if err != nil || (info.PaneID == 0 && info.PaneUID == "" && info.PaneRef == "") {
			return "recipient pane not found; message will not be delivered"
		}
		if ok, why := checkCandidate(info); !ok {
			return "stored but not auto-deliverable: " + why + poll
		}
		return ""
	}
	if strings.Contains(to, ":") {
		return ""
	}
	cands := s.locator.MatchingAgentPanes(to)
	if len(cands) == 0 {
		return fmt.Sprintf("no live pane identifies as @%s%s", to, poll)
	}
	why := ""
	for _, c := range cands {
		if ok, reason := checkCandidate(c); ok {
			return ""
		} else {
			why = reason
		}
	}
	return "stored but not auto-deliverable: " + why + poll
}

// publishAckEvents emits one inbox.acked event per message whose read state
// recipient actually changed, aggregating overflow beyond maxPerAck.
func (s *InboxService) publishAckEvents(recipient string, ids []uint64) {
	const maxPerAck = 50
	if recipient == "" || len(ids) == 0 {
		return
	}
	type key struct {
		from string
		ws   int
	}
	overflow := map[key]int{}
	var order []key
	for i, id := range ids {
		msg, ok := s.Get(id)
		if !ok {
			continue
		}
		if i >= maxPerAck {
			k := key{msg.From, msg.WorkspaceID}
			if overflow[k] == 0 {
				order = append(order, k)
			}
			overflow[k]++
			continue
		}
		s.publishEvent(events.Event{
			Type:           "inbox.acked",
			InboxFrom:      msg.From,
			InboxTo:        msg.To,
			InboxKind:      msg.Kind,
			InboxRecipient: recipient,
			InboxRef:       msg.RecipientRef,
			InboxID:        msg.DisplayID(),
			WorkspaceID:    msg.WorkspaceID,
			Detail:         recipient,
			Text:           msg.Summary(),
		})
	}
	for _, k := range order {
		s.publishEvent(events.Event{
			Type:           "inbox.acked",
			InboxFrom:      k.from,
			InboxTo:        recipient,
			InboxKind:      "ack",
			InboxRecipient: recipient,
			WorkspaceID:    k.ws,
			Detail:         recipient,
			Text:           fmt.Sprintf("%d more message(s) acknowledged", overflow[k]),
		})
	}
}
