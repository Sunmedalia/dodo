package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
)

// --- Send ---

func (m *WorkspaceManager) muxSend(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxSendResponse{}, err
	}
	kind := p.Kind
	paneID := p.ID
	wsID := ws.ID
	agentCtrl := p.Agent
	var termSess *terminal.Session
	if kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil {
			termSess = t.Session
		}
	}
	m.mu.RUnlock()

	var preFeedSeq, preCmdSeq uint64
	wasIdle := false
	submits := false
	sent := 0

	switch kind {
	case PaneAgent:
		if agentCtrl == nil {
			return daemon.MuxSendResponse{}, invalidControl("agent pane has no controller")
		}
		prompt := strings.Join(req.Args, " ")
		if prompt != "" {
			if err := agentCtrl.Send(prompt, nil); err != nil {
				return daemon.MuxSendResponse{}, invalidControl(err.Error())
			}
			sent = 1
		}
	case PaneTerminal:
		if termSess == nil {
			return daemon.MuxSendResponse{}, invalidControl("terminal pane has no running shell")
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
					submitDelay = 60 * time.Millisecond
				}
				select {
				case <-time.After(submitDelay):
				case <-ctx.Done():
					return daemon.MuxSendResponse{}, ctx.Err()
				}
				termSess.Key(uv.Key{Code: uv.KeyEnter})
				sent++
			}
		} else {
			actions := terminal.ParseSendArgs(req.Args, req.Literal)
			if req.Enter {
				actions = append(actions, terminal.KeyAction{IsKey: true, Key: uv.Key{Code: uv.KeyEnter}})
			}
			for i, act := range actions {
				if i > 0 && delay > 0 {
					select {
					case <-time.After(delay):
					case <-ctx.Done():
						return daemon.MuxSendResponse{}, ctx.Err()
					}
				}
				if act.IsKey {
					if act.Key.Code == uv.KeyEnter {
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
		return daemon.MuxSendResponse{}, invalidControl("cannot send input to " + string(kind) + " pane")
	}

	res := daemon.MuxSendResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		Kind:        string(kind),
		SentActions: sent,
	}
	if req.WaitMatch != "" || req.WaitIdle || req.WaitPermission || req.StableMs > 0 || req.WaitExit {
		wres, err := m.muxWait(ctx, daemon.MuxWaitRequest{
			Target:          fmt.Sprintf("%%%d", paneID),
			Match:           req.WaitMatch,
			Idle:            req.WaitIdle,
			Permission:      req.WaitPermission,
			StableMs:        req.StableMs,
			Exit:            req.WaitExit,
			TimeoutMs:       req.TimeoutMs,
			Capture:         req.Capture,
			ScrollbackLines: req.ScrollbackLines,
			LastLines:       req.LastLines,
			JoinWrapped:     req.JoinWrapped,
			LastCommand:     req.LastCommand,
			AfterSend:       kind == PaneTerminal && submits && wasIdle,
			PreFeedSeq:      preFeedSeq,
			PreCmdSeq:       preCmdSeq,
		})
		if err != nil {
			return res, err
		}
		res.Wait = &wres
		res.Capture = wres.Capture
		return res, nil
	}
	if req.Capture {
		cap, err := m.muxCapture(daemon.MuxCaptureRequest{
			Target:          fmt.Sprintf("%%%d", paneID),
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

// --- Event-Driven Wait ---

func (m *WorkspaceManager) muxWait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	var re *regexp.Regexp
	if req.Match != "" {
		var err error
		re, err = regexp.Compile(req.Match)
		if err != nil {
			return daemon.MuxWaitResponse{}, invalidControl("invalid match regex: " + err.Error())
		}
	}
	fallbackInterval := time.Duration(req.IntervalMs) * time.Millisecond
	if fallbackInterval <= 0 {
		fallbackInterval = 100 * time.Millisecond
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	stableDur := time.Duration(req.StableMs) * time.Millisecond

	// Resolve target pane ID upfront so we can subscribe to its events directly.
	req.Target = m.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	initWS, initPane, err := m.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxWaitResponse{}, err
	}
	initWSID := initWS.ID
	targetPaneID := initPane.ID
	targetSpec := fmt.Sprintf("%%%d", targetPaneID)
	m.mu.RUnlock()

	evCh, unsub := m.events.Subscribe(targetPaneID, 64)
	defer unsub()

	start := time.Now()
	deadline := start.Add(timeout)

	lastHash := ""
	lastSeq := uint64(0)
	hasSeq := false
	stableSince := start
	lastFeedAt := start
	sawBusy := false
	sawNewOutput := false

	const afterSendGrace = 180 * time.Millisecond
	const afterSendQuietGrace = 120 * time.Millisecond

	var lastCap daemon.MuxCaptureResponse
	haveCap := false

	ticker := time.NewTicker(fallbackInterval)
	defer ticker.Stop()

	for {
		// Fast-skip CaptureScreen when only matching text and FeedSeq has not advanced.
		needCapture := !haveCap || req.Idle || req.Exit || req.Permission || stableDur > 0
		if !needCapture {
			curSeq := m.paneCurrentSeq(targetPaneID)
			if curSeq == 0 || !hasSeq || curSeq != lastSeq {
				needCapture = true
			}
		}

		if needCapture {
			cap, err := m.muxCapture(daemon.MuxCaptureRequest{
				Target:          targetSpec,
				ScrollbackLines: req.ScrollbackLines,
				LastLines:       req.LastLines,
				JoinWrapped:     req.JoinWrapped,
				LastCommand:     req.LastCommand,
			})
			if err != nil {
				// Terminal panes exiting with code 0 are auto-closed by OnExited;
				// when waiting for --exit, treat pane disappearance as an exit match.
				var ce *daemon.ControlError
				if req.Exit && errors.As(err, &ce) && ce.Code == daemon.CodeControlNotFound {
					resp := daemon.MuxWaitResponse{
						PaneID:      targetPaneID,
						WorkspaceID: initWSID,
						Matched:     true,
						Reason:      "exit",
						ElapsedMs:   time.Since(start).Milliseconds(),
					}
					if req.Capture && haveCap {
						capCopy := lastCap
						capCopy.Exited = true
						resp.Capture = &capCopy
					}
					return resp, nil
				}
				return daemon.MuxWaitResponse{}, err
			}
			lastCap = cap
			haveCap = true
			if cap.FeedSeq > 0 {
				if hasSeq && cap.FeedSeq != lastSeq {
					lastFeedAt = time.Now()
				}
				if req.AfterSend && cap.FeedSeq > req.PreFeedSeq {
					sawNewOutput = true
				}
				lastSeq = cap.FeedSeq
				hasSeq = true
			}
		}

		cap := lastCap
		if cap.Idle != nil && !*cap.Idle {
			sawBusy = true
		}

		matched := false
		reason := ""
		matchedLine := ""
		if re != nil {
			for _, line := range cap.Lines {
				if re.MatchString(line) {
					matched = true
					reason = "match"
					matchedLine = line
					break
				}
			}
		}
		if !matched && req.Exit && cap.Exited {
			matched = true
			reason = "exit"
		}
		if !matched && req.Permission && cap.PendingPermissions > 0 {
			matched = true
			reason = "permission"
		}
		if !matched && req.Idle && cap.Idle != nil && *cap.Idle {
			if !req.AfterSend {
				matched = true
				reason = "idle"
			} else {
				// Anti-race gate after `send ... Enter --wait-idle`:
				// 1. OSC 133 command completion incremented CmdSeq -> deterministic!
				// 2. Observed busy -> idle transition -> deterministic!
				// 3. Builtin command with no child fork: wait brief quiet grace after output.
				if cap.CmdSeq > req.PreCmdSeq {
					matched = true
					reason = "idle"
				} else if sawBusy {
					matched = true
					reason = "idle"
				} else if sawNewOutput && time.Since(lastFeedAt) >= afterSendQuietGrace {
					matched = true
					reason = "idle"
				} else if time.Since(start) >= afterSendGrace && !sawNewOutput {
					matched = true
					reason = "idle"
				}
			}
		}
		if !matched && stableDur > 0 {
			if cap.Hash != lastHash {
				lastHash = cap.Hash
				stableSince = time.Now()
			} else if (!req.AfterSend || sawNewOutput || time.Since(start) >= afterSendGrace) && time.Since(stableSince) >= stableDur {
				matched = true
				reason = "stable"
			}
		}
		if matched {
			resp := daemon.MuxWaitResponse{
				PaneID:      cap.PaneID,
				WorkspaceID: cap.WorkspaceID,
				Matched:     true,
				Reason:      reason,
				MatchedLine: matchedLine,
				ElapsedMs:   time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			return resp, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			resp := daemon.MuxWaitResponse{
				PaneID:      cap.PaneID,
				WorkspaceID: cap.WorkspaceID,
				Matched:     false,
				Reason:      "timeout",
				ElapsedMs:   time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			raw, _ := json.Marshal(resp)
			return resp, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux wait timed out",
				Payload: raw,
			}
		}

		waitTimer := time.NewTimer(remaining)
		select {
		case <-evCh:
			waitTimer.Stop()
			// Drain bursty events for this pane so we re-check once per burst.
			for draining := true; draining; {
				select {
				case <-evCh:
				default:
					draining = false
				}
			}
		case <-ticker.C:
			waitTimer.Stop()
		case <-waitTimer.C:
		case <-ctx.Done():
			waitTimer.Stop()
			return daemon.MuxWaitResponse{}, ctx.Err()
		}
	}
}

func (m *WorkspaceManager) paneCurrentSeq(paneID int) uint64 {
	m.mu.RLock()
	var termTab *TerminalTab
	var agentSeq uint64
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			switch p.Kind {
			case PaneTerminal:
				if t := p.ActiveTerminal(); t != nil && t.Session != nil {
					termTab = t
				}
			case PaneAgent:
				if p.Agent != nil {
					agentSeq = p.Agent.Revision()
				}
			}
			break
		}
	}
	m.mu.RUnlock()
	if termTab != nil {
		if termTab.Session.HasPendingOutput() {
			termTab.VTMu.Lock()
			termTab.FlushOutputLocked(TermDrainBudgetBytes, maxTermFlushChunks)
			termTab.VTMu.Unlock()
		}
		return termTab.Session.CurrentFeedSeq()
	}
	return agentSeq
}

// --- Exec (Stateless Fast Default + Optional --in-pane Real PTY Shell Execution) ---

func (m *WorkspaceManager) muxExec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	if strings.TrimSpace(req.Command) == "" {
		return daemon.MuxExecResponse{}, invalidControl("command is required")
	}
	if req.InPane {
		return m.muxExecInPane(ctx, req)
	}

	if strings.TrimSpace(req.Target) != "" {
		req.Target = m.preResolveAgentPredicate(req.Target)
	}
	m.mu.RLock()
	var ws *Workspace
	var p *Pane
	var err error
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxExecResponse{}, err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.RUnlock()
			return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
		}
		p = ws.ActivePane()
	}
	cwd := ws.Root
	wsID := ws.ID
	paneID := 0
	if p != nil {
		paneID = p.ID
		if p.Kind == PaneTerminal {
			if t := p.ActiveTerminal(); t != nil {
				if t.Session != nil {
					t.VTMu.Lock()
					if t.Session.CWD != "" {
						cwd = t.Session.CWD
					} else if t.Dir != "" {
						cwd = t.Dir
					}
					t.VTMu.Unlock()
				} else if t.Dir != "" {
					cwd = t.Dir
				}
			}
		}
	}
	muxEnv := m.paneMuxEnvLocked(wsID, paneID)
	m.mu.RUnlock()

	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	host := agent.NewLocalHostEnvWithBackend(cwd, false, true, m.backend)
	host.ExtraEnv = muxEnv
	res, err := host.RunHostCommand(ctx, agent.CommandRequest{
		Command: req.Command,
		CWD:     cwd,
		Timeout: timeout,
	}, nil)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return daemon.MuxExecResponse{}, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux exec timed out",
			}
		}
		return daemon.MuxExecResponse{}, invalidControl(err.Error())
	}
	return daemon.MuxExecResponse{
		PaneID:      paneID,
		WorkspaceID: wsID,
		ExitCode:    res.ExitCode,
		Output:      res.Output,
		ElapsedMs:   time.Since(start).Milliseconds(),
		InPane:      false,
	}, nil
}

func (m *WorkspaceManager) muxExecInPane(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	deadline := start.Add(timeout)

	if strings.TrimSpace(req.Target) != "" {
		req.Target = m.preResolveAgentPredicate(req.Target)
	}
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	var err error
	created := false
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err = m.resolveTargetLocked(req.Target)
		if err != nil {
			if !req.Create {
				m.mu.Unlock()
				return daemon.MuxExecResponse{}, err
			}
			ws = m.activeWorkspaceLocked()
			if ws == nil {
				m.mu.Unlock()
				return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
			}
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, notFoundControl("no active workspace")
		}
		p = ws.FindPaneByKindAny(PaneTerminal)
		if p == nil && req.Create {
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
		if p == nil {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, notFoundControl("no terminal pane found (pass --create to open one)")
		}
	}
	if p.Kind != PaneTerminal {
		if req.Create {
			p = m.splitPaneLocked(ws, p, SplitHorizontal, PaneTerminal, 0.50)
			created = true
		} else {
			m.mu.Unlock()
			return daemon.MuxExecResponse{}, invalidControl(fmt.Sprintf("pane %%%d is %s, not a terminal pane", p.ID, p.Kind))
		}
	}
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil || t.IsExited() {
		m.mu.Unlock()
		return daemon.MuxExecResponse{}, invalidControl("target terminal pane has no running shell")
	}
	sess := t.Session
	paneID := p.ID
	wsID := ws.ID
	m.mu.Unlock()

	if created {
		m.emitChange()
		// Wait briefly for the newly spawned shell's startup scripts to finish and reach prompt.
		initTimeout := min(time.Until(deadline), 3*time.Second)
		if initTimeout > 0 {
			_, _ = m.muxWait(ctx, daemon.MuxWaitRequest{
				Target:    fmt.Sprintf("%%%d", paneID),
				Idle:      true,
				TimeoutMs: int(initTimeout / time.Millisecond),
			})
		}
	}

	if !sess.IsShellIdle() {
		return daemon.MuxExecResponse{}, busyControl(fmt.Sprintf("terminal pane %%%d is busy; wait for idle or target another pane", paneID))
	}

	tok := randomHexToken(6)
	startMarker := "__DODO_S_" + tok + "__"
	endPrefix := "__DODO_E_" + tok + ":"
	endRe := regexp.MustCompile(`^__DODO_E_` + tok + `:(-?[0-9]+)__$`)

	wrapped := fmt.Sprintf(" printf '\\n%s\\n'; { %s\n}; __dodo_ec=$?; printf '\\n%s%%d__\\n' \"$__dodo_ec\"", startMarker, req.Command, endPrefix)

	evCh, unsub := m.events.Subscribe(paneID, 64)
	defer unsub()

	if err := sess.SendInput(wrapped, terminal.InputOptions{Submit: true, AllowUnbracketedMultiline: true}); err != nil {
		return daemon.MuxExecResponse{}, invalidControl(err.Error())
	}

	targetSpec := fmt.Sprintf("%%%d", paneID)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	var lastCap daemon.MuxCaptureResponse
	haveCap := false
	for {
		cap, err := m.muxCapture(daemon.MuxCaptureRequest{
			Target:          targetSpec,
			ScrollbackLines: 2000,
			JoinWrapped:     true,
		})
		if err != nil {
			// If the command exited the shell itself with code 0, OnExited auto-closes the pane.
			var ce *daemon.ControlError
			if errors.As(err, &ce) && ce.Code == daemon.CodeControlNotFound {
				var out string
				if haveCap {
					out = extractOutputAfterMarker(lastCap.Lines, startMarker)
				}
				return daemon.MuxExecResponse{
					PaneID:      paneID,
					WorkspaceID: wsID,
					ExitCode:    0,
					Output:      out,
					ElapsedMs:   time.Since(start).Milliseconds(),
					InPane:      true,
				}, nil
			}
			return daemon.MuxExecResponse{}, err
		}
		lastCap = cap
		haveCap = true
		// Scan from bottom up to find exact endMarker line and matching startMarker line.
		endIdx := -1
		exitCode := 0
		for i := len(cap.Lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(cap.Lines[i])
			if m := endRe.FindStringSubmatch(line); len(m) == 2 {
				endIdx = i
				exitCode, _ = strconv.Atoi(m[1])
				break
			}
		}
		if endIdx >= 0 {
			startIdx := -1
			for i := endIdx - 1; i >= 0; i-- {
				if strings.TrimSpace(cap.Lines[i]) == startMarker {
					startIdx = i
					break
				}
			}
			var outLines []string
			if startIdx >= 0 && startIdx+1 <= endIdx {
				outLines = cap.Lines[startIdx+1 : endIdx]
				// Strip the single trailing blank line caused by the `\n` prefix
				// before endMarker when the command already ended with a newline.
				if len(outLines) > 0 && outLines[len(outLines)-1] == "" {
					outLines = outLines[:len(outLines)-1]
				}
			}
			return daemon.MuxExecResponse{
				PaneID:      paneID,
				WorkspaceID: wsID,
				ExitCode:    exitCode,
				Output:      strings.Join(outLines, "\n"),
				ElapsedMs:   time.Since(start).Milliseconds(),
				InPane:      true,
			}, nil
		}
		if cap.Exited {
			return daemon.MuxExecResponse{
				PaneID:      paneID,
				WorkspaceID: wsID,
				ExitCode:    cap.ExitCode,
				Output:      extractOutputAfterMarker(cap.Lines, startMarker),
				ElapsedMs:   time.Since(start).Milliseconds(),
				InPane:      true,
			}, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return daemon.MuxExecResponse{}, &daemon.ControlError{
				Code:    daemon.CodeControlTimeout,
				Message: "mux exec --in-pane timed out",
			}
		}
		waitTimer := time.NewTimer(remaining)
		select {
		case <-evCh:
			waitTimer.Stop()
			for draining := true; draining; {
				select {
				case <-evCh:
				default:
					draining = false
				}
			}
		case <-ticker.C:
			waitTimer.Stop()
		case <-waitTimer.C:
		case <-ctx.Done():
			waitTimer.Stop()
			return daemon.MuxExecResponse{}, ctx.Err()
		}
	}
}

func extractOutputAfterMarker(lines []string, startMarker string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == startMarker {
			if i+1 < len(lines) {
				return strings.Join(lines[i+1:], "\n")
			}
			return ""
		}
	}
	return ""
}

func randomHexToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
