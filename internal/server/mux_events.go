package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/core/events"
	"dodo/internal/server/muxrpc"
)

// SubscribeStream implements muxrpc.SubscribeBackend for both wire RPC streams
// and in-process appport subscriptions without JSON encoding overhead.
func (d *ControlDispatcher) SubscribeStream(ctx context.Context, peerPID int, req muxrpc.SubscribeRequest, onReady func() error, emit func(muxrpc.StreamEvent) error) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = "events"
	}
	switch kind {
	case "events":
		return d.handleSubscribeEvents(ctx, peerPID, req, onReady, emit)
	case "follow":
		return d.handleSubscribeFollow(ctx, req, onReady, emit)
	default:
		return invalidControl("unknown subscribe kind " + req.Kind)
	}
}

func (d *ControlDispatcher) handleSubscribeEvents(ctx context.Context, peerPID int, req muxrpc.SubscribeRequest, onReady func() error, emit func(muxrpc.StreamEvent) error) error {
	filterPaneID := 0
	if strings.TrimSpace(req.Target) != "" {
		rp, err := d.k.ResolvePaneTarget(req.Target)
		if err != nil {
			return err
		}
		filterPaneID = rp.PaneID
	}
	typeFilter := make(map[string]bool, len(req.Types))
	for _, t := range req.Types {
		t = strings.TrimSpace(t)
		if t != "" {
			typeFilter[t] = true
		}
	}

	curDaemonID := d.k.DaemonID()
	expectedDaemonID := strings.TrimSpace(req.ExpectedDaemonID)
	daemonChanged := expectedDaemonID != "" && curDaemonID != "" && expectedDaemonID != curDaemonID

	trackSubscriber := !req.NoFollow && filterPaneID == 0 && len(typeFilter) == 0
	if trackSubscriber {
		// Existing viewers need a new snapshot even when the layout is idle.
		if d.activeEventSubs.Add(1) > 1 {
			d.k.PublishEvent(events.Event{Type: "workspace.clients_changed"})
		}
		defer func() {
			if d.activeEventSubs.Add(-1) > 0 {
				d.k.PublishEvent(events.Event{Type: "workspace.clients_changed"})
			}
		}()
	}

	replay := !daemonChanged && (req.Replay || req.SinceSeq > 0 || req.NoFollow)
	includeOutput := len(typeFilter) == 0 || typeFilter["pane.output"]
	includeLifecycle := len(typeFilter) == 0 || len(typeFilter) > 1 || !typeFilter["pane.output"]
	sinceSeq := req.SinceSeq
	if daemonChanged {
		sinceSeq = 0
	}
	replayed, replayMeta, evCh, unsub := d.k.Events().SubscribeWithReplayScope(filterPaneID, 128, sinceSeq, replay, includeLifecycle, includeOutput)
	defer unsub()

	// Complete handshake immediately after validation so quiet streams don't time out.
	if onReady != nil {
		if err := onReady(); err != nil {
			return err
		}
	}

	emitted := 0
	var lastEmittedSeq uint64
	emitResync := func(reason, detail string, seq uint64) error {
		err := emit(muxrpc.StreamEvent{
			Event: events.Event{
				Type:        "events.resync_required",
				Seq:         seq,
				TimestampMs: time.Now().UnixMilli(),
				Detail:      detail,
			},
			DaemonID:       curDaemonID,
			ResyncRequired: true,
			ResyncReason:   reason,
		})
		if err != nil {
			return err
		}
		emitted++
		if seq > lastEmittedSeq {
			lastEmittedSeq = seq
		}
		return nil
	}
	if daemonChanged {
		d.k.RecordEventDaemonChange()
		if err := emitResync("daemon_changed", fmt.Sprintf("daemon changed from %s to %s; resync from persistent state before resuming", expectedDaemonID, curDaemonID), replayMeta.CurrentSeq); err != nil {
			return err
		}
		if req.Limit > 0 && emitted >= req.Limit {
			return nil
		}
	} else if replayMeta.SeqGap {
		d.k.RecordEventSeqGap()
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
	verifiedCallerUID := d.k.VerifiedCallerPaneUID(peerPID)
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
		if !d.k.CanDeliverGroupEvent(ev, verifiedCallerUID, req.CallerPaneUID, req.CallerPaneRef) {
			return false, nil
		}
		if err := emit(muxrpc.StreamEvent{Event: ev, DaemonID: curDaemonID}); err != nil {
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

func (d *ControlDispatcher) handleSubscribeFollow(ctx context.Context, req muxrpc.SubscribeRequest, onReady func() error, emit func(muxrpc.StreamEvent) error) error {
	rp, err := d.k.ResolvePaneTarget(req.Target)
	if err != nil {
		return err
	}
	paneID := rp.PaneID
	wsID := rp.WorkspaceID
	paneUID := rp.PaneUID
	daemonID := d.k.DaemonID()

	evCh, unsub := d.k.Events().Subscribe(paneID, 64)
	defer unsub()

	if onReady != nil {
		if err := onReady(); err != nil {
			return err
		}
	}

	targetSpec := rp.StableTarget()
	scrollback := req.ScrollbackLines
	if scrollback <= 0 {
		scrollback = 200
	}
	capReq := muxrpc.CaptureRequest{
		Target:          targetSpec,
		ScrollbackLines: scrollback,
		ANSI:            req.ANSI,
	}

	prevCap, err := d.CapturePaneDomain(capReq)
	if err != nil {
		return err
	}
	prevLines := prevCap.Lines
	prevHash := prevCap.Hash

	if req.IncludeSnapshot && prevCap.Text != "" {
		if err := emit(muxrpc.StreamEvent{
			Event: events.Event{
				Type:         "pane.snapshot",
				TimestampMs:  time.Now().UnixMilli(),
				WorkspaceRef: prevCap.WorkspaceRef,
				PaneRef:      prevCap.PaneRef,
				PaneUID:      paneUID,
				WorkspaceID:  wsID,
				PaneID:       paneID,
				Text:         prevCap.Text,
			},
		}); err != nil {
			return err
		}
	}
	if prevCap.Exited {
		ec := prevCap.ExitCode
		_ = emit(muxrpc.StreamEvent{
			Event: events.Event{
				Type:         "pane.exited",
				TimestampMs:  time.Now().UnixMilli(),
				WorkspaceRef: prevCap.WorkspaceRef,
				PaneRef:      prevCap.PaneRef,
				PaneUID:      paneUID,
				WorkspaceID:  wsID,
				PaneID:       paneID,
				ExitCode:     &ec,
			},
		})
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
		cur, capErr := d.CapturePaneDomain(pollReq)
		if capErr != nil {
			_ = emit(muxrpc.StreamEvent{
				Event: events.Event{
					Type:         "pane.closed",
					TimestampMs:  time.Now().UnixMilli(),
					WorkspaceRef: core.WorkspaceRef(wsID),
					PaneRef:      lastRef,
					PaneUID:      paneUID,
					WorkspaceID:  wsID,
					TabID:        lastTabID,
					PaneID:       paneID,
				},
				DaemonID: daemonID,
			})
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
				if err := emit(muxrpc.StreamEvent{
					Event: events.Event{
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
					},
					DaemonID: daemonID,
				}); err != nil {
					return true, err
				}
			}
		}
		if cur.Exited {
			ec := cur.ExitCode
			_ = emit(muxrpc.StreamEvent{
				Event: events.Event{
					Type:         "pane.exited",
					TimestampMs:  time.Now().UnixMilli(),
					WorkspaceRef: cur.WorkspaceRef,
					PaneRef:      lastRef,
					PaneUID:      paneUID,
					WorkspaceID:  cur.WorkspaceID,
					TabID:        lastTabID,
					PaneID:       cur.PaneID,
					ExitCode:     &ec,
				},
				DaemonID: daemonID,
			})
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
	if common == len(prev)-1 && len(cur) >= len(prev) {
		return strings.Join(cur[common:], "\n"), true
	}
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
