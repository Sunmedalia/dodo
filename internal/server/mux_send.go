package server

import (
	"context"
	"regexp"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
	"dodo/internal/terminal"
)

// SendToPaneDomain sends keys, literal text, or paste input to a target pane
// and optionally waits/captures afterward in transport-free form.
func (d *ControlDispatcher) SendToPaneDomain(ctx context.Context, req muxrpc.SendRequest) (muxrpc.SendResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.SendResult{}, err
	}
	if req.WaitMatch != "" {
		if _, err := regexp.Compile(req.WaitMatch); err != nil {
			return muxrpc.SendResult{}, invalidControl("invalid match regex: " + err.Error())
		}
	}
	if req.WaitExternalState != "" {
		if _, err := core.ParseExternalStateSpec(req.WaitExternalState); err != nil {
			return muxrpc.SendResult{}, invalidControl(err.Error())
		}
	}
	ioPane, err := d.k.ResolvePaneForIO(req.Target)
	if err != nil {
		return muxrpc.SendResult{}, err
	}
	rp := ioPane.Pane
	preEventSeq := ioPane.PreEventSeq
	var preFeedSeq, preCmdSeq uint64
	wasIdle := false
	submits := false
	sent := 0

	switch rp.Kind {
	case core.PaneAgent:
		if ioPane.Agent == nil {
			return muxrpc.SendResult{}, invalidControl("agent pane has no controller")
		}
		prompt := strings.Join(req.Args, " ")
		if prompt != "" {
			if err := ioPane.Agent.Send(prompt, nil); err != nil {
				return muxrpc.SendResult{}, invalidControl(err.Error())
			}
			sent = 1
		}
	case core.PaneTerminal:
		if ioPane.Session == nil {
			return muxrpc.SendResult{}, invalidControl("terminal pane has no running shell")
		}
		termSess := ioPane.Session
		preFeedSeq = termSess.CurrentFeedSeq()
		preCmdSeq = termSess.OSC133State().CmdSeq
		wasIdle = termSess.IsShellIdle()

		delay := time.Duration(req.DelayMs) * time.Millisecond
		if req.Paste {
			payload := strings.Join(req.Args, " ")
			termSess.Paste(payload)
			sent++
			if req.Enter {
				submits = true
				submitDelay := delay
				if submitDelay <= 0 {
					submitDelay = 150 * time.Millisecond
					if len(payload) > 120 || strings.ContainsAny(payload, "\r\n") {
						submitDelay = 250 * time.Millisecond
					}
				}
				select {
				case <-time.After(submitDelay):
				case <-ctx.Done():
					return muxrpc.SendResult{}, ctx.Err()
				}
				termSess.SendEnter()
				sent++
			}
		} else {
			actions := terminal.ParseSendArgs(req.Args, req.Literal)
			if req.Enter {
				actions = append(actions, terminal.EnterKeyAction())
			}
			for i, act := range actions {
				if i > 0 && delay > 0 {
					select {
					case <-time.After(delay):
					case <-ctx.Done():
						return muxrpc.SendResult{}, ctx.Err()
					}
				}
				if act.IsKey {
					if act.IsEnter() {
						submits = true
					}
					termSess.Key(act.Key)
				} else if act.Text != "" {
					if strings.ContainsAny(act.Text, "\r\n") {
						submits = true
					}
					_ = termSess.SendInput(act.Text, terminal.InputOptions{AllowUnbracketedMultiline: true})
				}
				sent++
			}
		}
	default:
		return muxrpc.SendResult{}, invalidControl("cannot send input to " + string(rp.Kind) + " pane")
	}

	res := muxrpc.SendResult{
		PaneRef:      rp.PaneRef,
		PaneUID:      rp.PaneUID,
		WorkspaceRef: rp.WorkspaceRef,
		PaneID:       rp.PaneID,
		WorkspaceID:  rp.WorkspaceID,
		Kind:         string(rp.Kind),
		SentActions:  sent,
		EventSeq:     preEventSeq,
	}
	waitTarget := rp.StableTarget()
	if req.WaitMatch != "" || req.WaitIdle || req.WaitPermission || req.WaitExternalState != "" || req.StableMs > 0 || req.WaitExit {
		afterSend := rp.Kind == core.PaneTerminal && submits && (wasIdle || req.WaitExternalState != "")
		wres, err := d.WaitPaneDomain(ctx, muxrpc.WaitRequest{
			Target:               waitTarget,
			Match:                req.WaitMatch,
			Idle:                 req.WaitIdle,
			Permission:           req.WaitPermission,
			ExternalState:        req.WaitExternalState,
			PreExternalUpdatedMs: rp.ExternalAgentUpdatedMs,
			StableMs:             req.StableMs,
			Exit:                 req.WaitExit,
			TimeoutMs:            req.TimeoutMs,
			Capture:              req.Capture,
			ScrollbackLines:      req.ScrollbackLines,
			LastLines:            req.LastLines,
			JoinWrapped:          req.JoinWrapped,
			LastCommand:          req.LastCommand,
			AfterSend:            afterSend,
			PreFeedSeq:           preFeedSeq,
			PreCmdSeq:            preCmdSeq,
			PreEventSeq:          preEventSeq,
			HasPreEventSeq:       true,
		})
		if err != nil {
			return res, err
		}
		res.Wait = &wres
		res.Capture = wres.Capture
		return res, nil
	}
	if req.Capture {
		cap, err := d.CapturePaneDomain(muxrpc.CaptureRequest{
			Target:          waitTarget,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
			JoinWrapped:     req.JoinWrapped,
			LastCommand:     req.LastCommand,
		})
		if err == nil {
			res.Capture = &cap
		}
	}
	return res, nil
}
