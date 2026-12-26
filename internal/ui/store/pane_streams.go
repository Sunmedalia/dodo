package store

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
)

func newTerminalStreamSub(
	port appport.TerminalStreamPort,
	paneUID, clientID string,
	width, height, maxFPS int,
	policy ReconnectPolicy,
) runtime.SubFunc {
	key := TerminalSubKey(paneUID)
	return func(ctx context.Context, send func(runtime.Msg)) {
		attempt := 0
		for {
			if ctx.Err() != nil {
				return
			}
			ch, unsub, err := port.StreamTerminal(ctx, appport.TerminalStreamRequest{
				Target:   paneUID,
				ClientID: clientID,
				Width:    width,
				Height:   height,
				MaxFPS:   maxFPS,
			})
			if err != nil {
				if unsub != nil {
					unsub()
				}
				if ctx.Err() != nil {
					return
				}
				if !waitStreamBackoff(ctx, policy, &attempt, err) {
					send(StreamClosedMsg{Key: key, Err: err})
					return
				}
				continue
			}

			attempt = 0
			exited := drainTerminalFrames(ctx, ch, unsub, paneUID, send)
			if ctx.Err() != nil {
				return
			}
			if exited {
				send(StreamClosedMsg{Key: key})
				return
			}
			closedErr := appport.NewError(appport.CodeUnavailable, "terminal stream closed")
			if !waitStreamBackoff(ctx, policy, &attempt, closedErr) {
				send(StreamClosedMsg{Key: key, Err: closedErr})
				return
			}
		}
	}
}

func drainTerminalFrames(
	ctx context.Context,
	ch <-chan appport.TerminalFrame,
	unsub func(),
	paneUID string,
	send func(runtime.Msg),
) (exited bool) {
	defer func() {
		if unsub != nil {
			unsub()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return false
		case frame, ok := <-ch:
			if !ok {
				return exited
			}
			if frame.PaneUID == "" {
				frame.PaneUID = paneUID
			}
			exited = frame.Exited
			send(TerminalFrameMsg{PaneUID: paneUID, Frame: frame})
		}
	}
}

func newTerminalFollowSub(
	port appport.TerminalIOPort,
	paneUID string,
	width, height int,
	policy ReconnectPolicy,
) runtime.SubFunc {
	key := TerminalSubKey(paneUID)
	return func(ctx context.Context, send func(runtime.Msg)) {
		attempt := 0
		for {
			if ctx.Err() != nil {
				return
			}
			ch, unsub, err := port.FollowPane(ctx, appport.TerminalFollowRequest{
				Target:          paneUID,
				ScrollbackLines: defaultFollowScrollbackLines,
				ANSI:            true,
				IncludeSnapshot: true,
			})
			if err != nil {
				if unsub != nil {
					unsub()
				}
				if ctx.Err() != nil {
					return
				}
				if !waitStreamBackoff(ctx, policy, &attempt, err) {
					send(StreamClosedMsg{Key: key, Err: err})
					return
				}
				continue
			}

			attempt = 0
			exited := drainTerminalFollow(ctx, ch, unsub, paneUID, width, height, send)
			if ctx.Err() != nil {
				return
			}
			if exited {
				send(StreamClosedMsg{Key: key})
				return
			}
			closedErr := appport.NewError(appport.CodeUnavailable, "terminal follow stream closed")
			if !waitStreamBackoff(ctx, policy, &attempt, closedErr) {
				send(StreamClosedMsg{Key: key, Err: closedErr})
				return
			}
		}
	}
}

func drainTerminalFollow(
	ctx context.Context,
	ch <-chan appport.EventEnvelope,
	unsub func(),
	paneUID string,
	width, height int,
	send func(runtime.Msg),
) (exited bool) {
	defer func() {
		if unsub != nil {
			unsub()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return false
		case ev, ok := <-ch:
			if !ok {
				return exited
			}
			frame, emit := followEventToTerminalFrame(paneUID, ev, width, height)
			if !emit {
				continue
			}
			exited = frame.Exited
			send(TerminalFrameMsg{PaneUID: paneUID, Frame: frame})
		}
	}
}

func followEventToTerminalFrame(paneUID string, ev appport.EventEnvelope, width, height int) (appport.TerminalFrame, bool) {
	frame := appport.TerminalFrame{
		PaneUID: paneUID,
		TabID:   ev.TabID,
		FeedSeq: ev.Seq,
		Width:   width,
		Height:  height,
	}
	switch {
	case ev.NeedsResync():
		frame.ResyncRequired = true
		frame.ResyncReason = ev.ResyncReason
		return frame, true
	case ev.Type == "pane.exited":
		frame.Exited = true
		if ev.ExitCode != nil {
			frame.ExitCode = *ev.ExitCode
		}
		return frame, true
	case ev.Type == "pane.snapshot":
		frame.Full = true
		frame.Rows = textToDirtyRows(ev.Text)
		return frame, true
	case ev.Type == "pane.output":
		frame.Rows = textToDirtyRows(ev.Text)
		return frame, true
	default:
		return appport.TerminalFrame{}, false
	}
}

func textToDirtyRows(text string) []appport.TerminalDirtyRow {
	if text == "" {
		return nil
	}
	trimmed := strings.TrimSuffix(text, "\n")
	lines := strings.Split(trimmed, "\n")
	rows := make([]appport.TerminalDirtyRow, len(lines))
	for i, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		rows[i] = appport.TerminalDirtyRow{
			Y:    i,
			Runs: []appport.TerminalRun{{Text: line}},
		}
	}
	return rows
}

func newAgentStreamSub(
	port appport.AgentStreamPort,
	paneUID string,
	initialRev uint64,
	policy ReconnectPolicy,
) runtime.SubFunc {
	key := AgentSubKey(paneUID)
	return func(ctx context.Context, send func(runtime.Msg)) {
		rev := initialRev
		attempt := 0
		for {
			if ctx.Err() != nil {
				return
			}
			ch, unsub, err := port.StreamAgent(ctx, paneUID, rev)
			if err != nil {
				if unsub != nil {
					unsub()
				}
				if ctx.Err() != nil {
					return
				}
				if !waitStreamBackoff(ctx, policy, &attempt, err) {
					send(StreamClosedMsg{Key: key, Err: err})
					return
				}
				continue
			}

			attempt = 0
			drainAgentEvents(ctx, ch, unsub, paneUID, &rev, send)
			if ctx.Err() != nil {
				return
			}
			closedErr := appport.NewError(appport.CodeUnavailable, "agent stream closed")
			if !waitStreamBackoff(ctx, policy, &attempt, closedErr) {
				send(StreamClosedMsg{Key: key, Err: closedErr})
				return
			}
		}
	}
}

func drainAgentEvents(
	ctx context.Context,
	ch <-chan appport.AgentStreamEvent,
	unsub func(),
	paneUID string,
	rev *uint64,
	send func(runtime.Msg),
) {
	defer func() {
		if unsub != nil {
			unsub()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.PaneUID == "" {
				ev.PaneUID = paneUID
			}
			if ev.ResyncRequired || ev.Kind == "resync_required" {
				*rev = 0
			} else {
				if ev.Revision > *rev {
					*rev = ev.Revision
				}
				if ev.Snapshot != nil && ev.Snapshot.Revision > *rev {
					*rev = ev.Snapshot.Revision
				}
			}
			send(AgentStreamMsg{PaneUID: paneUID, Event: ev})
		}
	}
}
