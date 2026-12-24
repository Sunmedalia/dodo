package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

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
			return daemon.MuxExecResponse{}, invalidControl(fmt.Sprintf("pane %s is %s, not a terminal pane", p.ScopeRef(ws.ID), p.Kind))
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
	paneRef := p.ScopeRef(ws.ID)
	targetSpec := p.UID
	if targetSpec == "" {
		targetSpec = paneRef
	}
	m.mu.Unlock()

	if created {
		m.emitChange()
		// Wait briefly for the newly spawned shell's startup scripts to finish and reach prompt.
		initTimeout := min(time.Until(deadline), 3*time.Second)
		if initTimeout > 0 {
			_, _ = m.muxWait(ctx, daemon.MuxWaitRequest{
				Target:    targetSpec,
				Idle:      true,
				TimeoutMs: int(initTimeout / time.Millisecond),
			})
		}
	}

	if !sess.IsShellIdle() {
		paneLbl := paneRef
		if paneLbl == "" {
			paneLbl = fmt.Sprintf("p%d", paneID)
		}
		return daemon.MuxExecResponse{}, busyControl(fmt.Sprintf("terminal pane %s is busy; wait for idle or target another pane", paneLbl))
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
				exitRef := paneRef
				if haveCap && lastCap.PaneRef != "" {
					exitRef = lastCap.PaneRef
				}
				return daemon.MuxExecResponse{
					PaneRef:      exitRef,
					WorkspaceRef: WorkspaceRef(wsID),
					PaneID:       paneID,
					WorkspaceID:  wsID,
					ExitCode:     0,
					Output:       out,
					ElapsedMs:    time.Since(start).Milliseconds(),
					InPane:       true,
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
