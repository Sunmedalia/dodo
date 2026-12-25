package core

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"dodo/internal/core/muxrpc"
	"dodo/internal/terminal"
)

// SendToPaneDomain sends keys, literal text, or paste input to a target pane
// and optionally waits/captures afterward in transport-free form.
func (mx *muxService) SendToPaneDomain(ctx context.Context, req muxrpc.SendRequest) (muxrpc.SendResult, error) {
	m := mx.m
	// Validate wait parameters upfront so invalid flags never send partial input.
	if req.WaitMatch != "" {
		if _, err := regexp.Compile(req.WaitMatch); err != nil {
			return muxrpc.SendResult{}, invalidControl("invalid match regex: " + err.Error())
		}
	}
	if req.WaitExternalState != "" {
		if _, err := parseExternalStateSpec(req.WaitExternalState); err != nil {
			return muxrpc.SendResult{}, invalidControl(err.Error())
		}
	}
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return muxrpc.SendResult{}, err
	}
	kind := p.Kind
	paneID := p.ID
	paneRef := p.ScopeRef(ws.ID)
	paneUID := p.UID
	wsID := ws.ID
	wsRef := ws.ScopeRef()
	agentCtrl := p.Agent
	var termSess *terminal.Session
	var preExtUpdatedMs int64
	if kind == PaneTerminal {
		termSess = p.ActiveTerminal().ActiveSession()
		if ext := p.ExternalAgentStatus(); ext != nil && !ext.UpdatedAt.IsZero() {
			preExtUpdatedMs = ext.UpdatedAt.UnixMilli()
		}
	}
	m.mu.RUnlock()

	preEventSeq := m.events.CurrentSeq()
	var preFeedSeq, preCmdSeq uint64
	wasIdle := false
	submits := false
	sent := 0

	switch kind {
	case PaneAgent:
		if agentCtrl == nil {
			return muxrpc.SendResult{}, invalidControl("agent pane has no controller")
		}
		prompt := strings.Join(req.Args, " ")
		if prompt != "" {
			if err := agentCtrl.Send(prompt, nil); err != nil {
				return muxrpc.SendResult{}, invalidControl(err.Error())
			}
			sent = 1
		}
	case PaneTerminal:
		if termSess == nil {
			return muxrpc.SendResult{}, invalidControl("terminal pane has no running shell")
		}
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
		return muxrpc.SendResult{}, invalidControl("cannot send input to " + string(kind) + " pane")
	}

	res := muxrpc.SendResult{
		PaneRef:      paneRef,
		PaneUID:      paneUID,
		WorkspaceRef: wsRef,
		PaneID:       paneID,
		WorkspaceID:  wsID,
		Kind:         string(kind),
		SentActions:  sent,
		EventSeq:     preEventSeq,
	}
	waitTarget := paneUID
	if waitTarget == "" {
		waitTarget = paneRef
	}
	if req.WaitMatch != "" || req.WaitIdle || req.WaitPermission || req.WaitExternalState != "" || req.StableMs > 0 || req.WaitExit {
		afterSend := kind == PaneTerminal && submits && (wasIdle || req.WaitExternalState != "")
		wres, err := mx.WaitPaneDomain(ctx, muxrpc.WaitRequest{
			Target:               waitTarget,
			Match:                req.WaitMatch,
			Idle:                 req.WaitIdle,
			Permission:           req.WaitPermission,
			ExternalState:        req.WaitExternalState,
			PreExternalUpdatedMs: preExtUpdatedMs,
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
		cap, err := mx.CapturePaneDomain(muxrpc.CaptureRequest{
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

func parseExternalStateSpec(spec string) (map[string]bool, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	want := make(map[string]bool)
	parts := strings.FieldsFunc(spec, func(r rune) bool {
		return r == ',' || r == '|'
	})
	for _, raw := range parts {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			continue
		}
		switch tok {
		case "idle":
			want["idle"] = true
		case "completed":
			want["completed"] = true
		case "turn-end", "turn_end", "done", "ready":
			want["idle"] = true
			want["completed"] = true
		case "running":
			want["running"] = true
		case "permission", "blocked":
			want["permission"] = true
		case "error":
			want["error"] = true
		default:
			return nil, fmt.Errorf("invalid external state %q (expected idle, completed, turn-end, ready, running, permission, or error)", raw)
		}
	}
	if len(want) == 0 {
		return nil, fmt.Errorf("invalid external state %q", spec)
	}
	return want, nil
}
