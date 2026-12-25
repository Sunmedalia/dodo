package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

func toDaemonMuxEvent(ev events.Event) daemon.MuxEvent {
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
		TimestampMs:    ev.TimestampMs,
		WorkspaceRef:   ev.WorkspaceRef,
		TabRef:         ev.TabRef,
		PaneRef:        ev.PaneRef,
		PaneUID:        ev.PaneUID,
		WorkspaceID:    ev.WorkspaceID,
		TabID:          ev.TabID,
		PaneID:         ev.PaneID,
		ExitCode:       ev.ExitCode,
		Detail:         ev.Detail,
		Text:           ev.Text,
	}
}

func (m *WorkspaceManager) publishEvent(ev events.Event) {
	if m != nil && m.events != nil {
		if ev.WorkspaceRef == "" && ev.WorkspaceID > 0 {
			ev.WorkspaceRef = WorkspaceRef(ev.WorkspaceID)
		}
		if ev.TabRef == "" && ev.WorkspaceID > 0 && ev.TabID > 0 {
			ev.TabRef = TabRef(ev.WorkspaceID, ev.TabID)
		}
		if ev.PaneRef == "" && ev.WorkspaceID > 0 && ev.TabID > 0 && ev.PaneID > 0 {
			ev.PaneRef = PaneRef(ev.WorkspaceID, ev.TabID, ev.PaneID)
		}
		m.events.Publish(ev)
		if ev.Type == "pane.closed" && ev.PaneUID != "" {
			m.notifyGroupPaneClosed(ev.PaneUID)
		}
		if ev.Type == "pane.created" && m.inbox != nil {
			// Panes created by this process are owned by it (every new
			// workspace/tab creates its panes through pane.created).
			m.noteInboxPanes(ev.PaneUID, ev.PaneRef)
		}
		if strings.HasSuffix(ev.Type, ".closed") && m.inbox != nil {
			// Callers often hold m.mu; sweep asynchronously once it is released.
			go m.sweepDeadPaneInbox()
		}
	}
}

// HandleSubscribeRPC implements daemon.Server.SetSubscribeHandler for
// `dodo mux events` and `dodo mux follow`.
func (m *WorkspaceManager) HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
	var req daemon.MuxSubscribeRequest
	if err := decodeOptionalJSON(payload, &req); err != nil {
		return invalidControl(err.Error())
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "events"
	}
	switch kind {
	case "events":
		return m.handleSubscribeEvents(ctx, req, emit)
	case "follow":
		return m.handleSubscribeFollow(ctx, req, emit)
	default:
		return invalidControl("unknown subscribe kind " + req.Kind)
	}
}

func (m *WorkspaceManager) handleSubscribeEvents(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	filterPaneID := 0
	if strings.TrimSpace(req.Target) != "" {
		target := m.preResolveAgentPredicate(req.Target)
		m.mu.RLock()
		_, p, err := m.resolveTargetLocked(target)
		if err != nil {
			m.mu.RUnlock()
			return err
		}
		if p != nil {
			filterPaneID = p.ID
		}
		m.mu.RUnlock()
	}
	typeFilter := make(map[string]bool, len(req.Types))
	for _, t := range req.Types {
		t = strings.TrimSpace(t)
		if t != "" {
			typeFilter[t] = true
		}
	}

	m.mu.RLock()
	curDaemonID := m.daemonID
	m.mu.RUnlock()

	expectedDaemonID := strings.TrimSpace(req.ExpectedDaemonID)
	daemonChanged := expectedDaemonID != "" && curDaemonID != "" && expectedDaemonID != curDaemonID

	// On daemon_changed, old SinceSeq belongs to a different daemon's sequence
	// domain, so do not replay filtered by old SinceSeq; instead emit resync and
	// resume live events after CurrentSeq.
	replay := !daemonChanged && (req.Replay || req.SinceSeq > 0 || req.NoFollow)
	includeOutput := len(typeFilter) == 0 || typeFilter["pane.output"]
	includeLifecycle := len(typeFilter) == 0 || len(typeFilter) > 1 || !typeFilter["pane.output"]
	sinceSeq := req.SinceSeq
	if daemonChanged {
		sinceSeq = 0
	}
	replayed, replayMeta, evCh, unsub := m.events.SubscribeWithReplayScope(filterPaneID, 128, sinceSeq, replay, includeLifecycle, includeOutput)
	defer unsub()

	// Complete handshake immediately after validation so quiet streams don't time out.
	if err := emit(nil); err != nil {
		return err
	}

	emitted := 0
	var lastEmittedSeq uint64
	emitResync := func(reason, detail string, seq uint64) error {
		raw, err := json.Marshal(daemon.MuxEvent{
			Type:           "events.resync_required",
			DaemonID:       curDaemonID,
			Seq:            seq,
			TimestampMs:    time.Now().UnixMilli(),
			ResyncRequired: true,
			ResyncReason:   reason,
			Detail:         detail,
		})
		if err != nil {
			return err
		}
		if err := emit(raw); err != nil {
			return err
		}
		emitted++
		if seq > lastEmittedSeq {
			lastEmittedSeq = seq
		}
		return nil
	}
	if daemonChanged {
		m.eventDaemonChangeCnt.Add(1)
		if err := emitResync("daemon_changed", fmt.Sprintf("daemon changed from %s to %s; resync from persistent state before resuming", expectedDaemonID, curDaemonID), replayMeta.CurrentSeq); err != nil {
			return err
		}
		if req.Limit > 0 && emitted >= req.Limit {
			return nil
		}
	} else if replayMeta.SeqGap {
		m.eventSeqGapCount.Add(1)
		// Keep resync Seq monotonic with any subsequent replayed events.
		resyncSeq := replayMeta.CurrentSeq
		if len(replayed) > 0 && replayed[0].Seq > 0 {
			resyncSeq = replayed[0].Seq - 1
		}
		if err := emitResync("seq_gap", fmt.Sprintf("event history gap: sinceSeq=%d oldest=%d current=%d", req.SinceSeq, replayMeta.OldestSeq, replayMeta.CurrentSeq), resyncSeq); err != nil {
			return err
		}
		if req.Limit > 0 && emitted >= req.Limit {
			return nil
		}
	}
	verifiedCallerUID := m.verifiedCallerPaneUID(daemon.ControlPeerPID(ctx))
	emitEvent := func(ev events.Event) (bool, error) {
		if filterPaneID > 0 && ev.PaneID != filterPaneID {
			return false, nil
		}
		if len(typeFilter) > 0 && !typeFilter[ev.Type] {
			return false, nil
		}
		if ev.Seq > 0 && ev.Seq <= lastEmittedSeq {
			return false, nil
		}
		if strings.HasPrefix(ev.Type, "group.") {
			callerUIDHint := req.CallerPaneUID
			callerRefHint := req.CallerPaneRef
			if verifiedCallerUID != "" {
				callerUIDHint = verifiedCallerUID
				callerRefHint = ""
			}
			if strings.TrimSpace(callerUIDHint) != "" || strings.TrimSpace(callerRefHint) != "" {
				eng, _, gerr := m.groupEngine()
				if gerr != nil {
					return false, nil
				}
				memberships, callerUID, operator, cerr := m.groupCallerInfo(eng.Store(), group.Request{
					CallerPaneUID: callerUIDHint,
					CallerPaneRef: callerRefHint,
				})
				if cerr != nil {
					return false, nil
				}
				if !operator {
					if ev.GroupID == "" {
						return false, nil
					}
					ownAlias := ""
					joined := false
					for _, mem := range memberships {
						if mem.GroupID == ev.GroupID {
							joined = true
							ownAlias = mem.Alias
							break
						}
					}
					if !joined {
						return false, nil
					}
					if blind, berr := eng.Store().HasBlindActiveDispatchForPane(ev.GroupID, callerUID); berr != nil || blind {
						return false, nil
					}
					if ev.Type == "group.dispatch" && ev.GroupAlias != ownAlias {
						return false, nil
					}
				}
			}
		}
		wire := toDaemonMuxEvent(ev)
		wire.DaemonID = curDaemonID
		raw, err := json.Marshal(wire)
		if err != nil {
			return false, nil
		}
		if err := emit(raw); err != nil {
			return true, err
		}
		if ev.Seq > lastEmittedSeq {
			lastEmittedSeq = ev.Seq
		}
		emitted++
		if req.Limit > 0 && emitted >= req.Limit {
			return true, nil
		}
		return false, nil
	}

	for _, ev := range replayed {
		done, err := emitEvent(ev)
		if done || err != nil {
			return err
		}
	}
	if req.NoFollow {
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-evCh:
			done, err := emitEvent(ev)
			if done || err != nil {
				return err
			}
		}
	}
}

func (m *WorkspaceManager) handleSubscribeFollow(ctx context.Context, req daemon.MuxSubscribeRequest, emit func(json.RawMessage) error) error {
	target := m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return err
	}
	paneID := p.ID
	wsID := ws.ID
	tabID := 0
	if p.tab != nil {
		tabID = p.tab.ID
	}
	paneUID := p.UID
	m.mu.RUnlock()

	evCh, unsub := m.events.Subscribe(paneID, 64)
	defer unsub()

	if err := emit(nil); err != nil {
		return err
	}

	targetSpec := paneUID
	if targetSpec == "" {
		targetSpec = PaneRef(wsID, tabID, paneID)
	}
	scrollback := req.ScrollbackLines
	if scrollback <= 0 {
		scrollback = 200
	}
	capReq := daemon.MuxCaptureRequest{
		Target:          targetSpec,
		ScrollbackLines: scrollback,
		ANSI:            req.ANSI,
	}

	prevCap, err := m.muxCapture(capReq)
	if err != nil {
		return err
	}
	prevLines := prevCap.Lines
	prevHash := prevCap.Hash

	if req.IncludeSnapshot && prevCap.Text != "" {
		raw, _ := json.Marshal(daemon.MuxEvent{
			Type:         "pane.snapshot",
			TimestampMs:  time.Now().UnixMilli(),
			WorkspaceRef: prevCap.WorkspaceRef,
			PaneRef:      prevCap.PaneRef,
			PaneUID:      paneUID,
			WorkspaceID:  wsID,
			PaneID:       paneID,
			Text:         prevCap.Text,
		})
		if err := emit(raw); err != nil {
			return err
		}
	}
	if prevCap.Exited {
		ec := prevCap.ExitCode
		raw, _ := json.Marshal(daemon.MuxEvent{
			Type:         "pane.exited",
			TimestampMs:  time.Now().UnixMilli(),
			WorkspaceRef: prevCap.WorkspaceRef,
			PaneRef:      prevCap.PaneRef,
			PaneUID:      paneUID,
			WorkspaceID:  wsID,
			PaneID:       paneID,
			ExitCode:     &ec,
		})
		_ = emit(raw)
		return nil
	}

	lastRef := prevCap.PaneRef
	lastTabID := prevCap.TabID
	lastFeedSeq := prevCap.FeedSeq
	emitDelta := func() (done bool, err error) {
		pollReq := capReq
		if lastFeedSeq > 0 {
			pollReq.SinceSeq = lastFeedSeq
		}
		cur, capErr := m.muxCapture(pollReq)
		if capErr != nil {
			// Pane was closed.
			raw, _ := json.Marshal(daemon.MuxEvent{
				DaemonID:     m.daemonID,
				Type:         "pane.closed",
				TimestampMs:  time.Now().UnixMilli(),
				WorkspaceRef: WorkspaceRef(wsID),
				PaneRef:      lastRef,
				PaneUID:      paneUID,
				WorkspaceID:  wsID,
				TabID:        lastTabID,
				PaneID:       paneID,
			})
			_ = emit(raw)
			return true, nil
		}
		if cur.PaneRef != "" {
			lastRef = cur.PaneRef
		}
		if cur.TabID != 0 {
			lastTabID = cur.TabID
		}
		if cur.FeedSeq > 0 {
			lastFeedSeq = cur.FeedSeq
		}
		if cur.Changed && cur.Hash != prevHash {
			evType := "pane.output"
			detail := ""
			payloadText, replaced := diffAppendedLinesWithMode(prevLines, cur.Lines)
			if cur.AltScreen || replaced {
				evType = "pane.snapshot"
				payloadText = cur.Text
			} else if payloadText != "" {
				detail = "append_lines"
			}
			prevLines = cur.Lines
			prevHash = cur.Hash
			if evType == "pane.snapshot" || payloadText != "" {
				raw, _ := json.Marshal(daemon.MuxEvent{
					DaemonID:     m.daemonID,
					Type:         evType,
					TimestampMs:  time.Now().UnixMilli(),
					WorkspaceRef: cur.WorkspaceRef,
					PaneRef:      lastRef,
					PaneUID:      paneUID,
					WorkspaceID:  cur.WorkspaceID,
					TabID:        lastTabID,
					PaneID:       cur.PaneID,
					Detail:       detail,
					Text:         payloadText,
				})
				if err := emit(raw); err != nil {
					return true, err
				}
			}
		}
		if cur.Exited {
			ec := cur.ExitCode
			raw, _ := json.Marshal(daemon.MuxEvent{
				DaemonID:     m.daemonID,
				Type:         "pane.exited",
				TimestampMs:  time.Now().UnixMilli(),
				WorkspaceRef: cur.WorkspaceRef,
				PaneRef:      lastRef,
				PaneUID:      paneUID,
				WorkspaceID:  cur.WorkspaceID,
				TabID:        lastTabID,
				PaneID:       cur.PaneID,
				ExitCode:     &ec,
			})
			_ = emit(raw)
			return true, nil
		}
		return false, nil
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev := <-evCh:
			if ev.PaneID != paneID {
				continue
			}
			// Coalesce bursty output events before capturing.
			for draining := true; draining; {
				select {
				case next := <-evCh:
					if next.PaneID == paneID && next.Type == "pane.closed" {
						ev = next
						draining = false
					}
				default:
					draining = false
				}
			}
			if done, err := emitDelta(); done || err != nil {
				return err
			}
		case <-ticker.C:
			if done, err := emitDelta(); done || err != nil {
				return err
			}
		}
	}
}

// diffAppendedLines computes the newly appended/updated tail between prev and cur
// terminal screen snapshots by finding the longest suffix of prev that matches a
// prefix of cur (handling scrolling and in-place last-line updates).
func diffAppendedLines(prev, cur []string) string {
	out, _ := diffAppendedLinesWithMode(prev, cur)
	return out
}

// diffAppendedLinesWithMode returns the changed line tail plus replaced=true
// whenever existing line(s) in prev were modified in place or redrawn (as
// opposed to pure line appends after prev).
func diffAppendedLinesWithMode(prev, cur []string) (string, bool) {
	if len(cur) == 0 {
		return "", len(prev) > 0
	}
	if len(prev) == 0 {
		return strings.Join(cur, "\n"), false
	}
	// Fast path: identical prefix (non-scrolling append or last-line overwrite).
	common := 0
	for common < len(prev) && common < len(cur) && prev[common] == cur[common] {
		common++
	}
	if common == len(prev) {
		if common == len(cur) {
			return "", false
		}
		return strings.Join(cur[common:], "\n"), false
	}
	// If only the very last line of prev changed plus new lines appended.
	if common == len(prev)-1 && len(cur) >= len(prev) {
		return strings.Join(cur[common:], "\n"), true
	}
	// Scrolling case: find longest suffix of prev matching a prefix of cur.
	maxOverlap := min(len(prev), len(cur))
	for overlap := maxOverlap; overlap > 0; overlap-- {
		match := true
		pStart := len(prev) - overlap
		for i := 0; i < overlap; i++ {
			if prev[pStart+i] != cur[i] {
				match = false
				break
			}
		}
		if match {
			if overlap >= len(cur) {
				return "", true
			}
			return strings.Join(cur[overlap:], "\n"), false
		}
	}
	// Scrolling + partial last-line completion: ignore the potentially mutated
	// trailing line of prev and match suffixes of prev[:len(prev)-1] against cur.
	if len(prev) >= 2 {
		prevPrefix := prev[:len(prev)-1]
		maxOverlap2 := min(len(prevPrefix), len(cur))
		for overlap := maxOverlap2; overlap > 0; overlap-- {
			match := true
			pStart := len(prevPrefix) - overlap
			for i := 0; i < overlap; i++ {
				if prevPrefix[pStart+i] != cur[i] {
					match = false
					break
				}
			}
			if match {
				if overlap >= len(cur) {
					return "", true
				}
				return strings.Join(cur[overlap:], "\n"), true
			}
		}
	}
	return strings.Join(cur, "\n"), true
}
