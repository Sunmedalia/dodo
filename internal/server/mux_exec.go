package server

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

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/hostexec"
	"dodo/internal/server/muxrpc"
	"dodo/internal/terminal"
)

// ExecCommandDomain runs a shell command either directly in the workspace CWD
// or inside an interactive terminal pane.
func (d *ControlDispatcher) ExecCommandDomain(ctx context.Context, req muxrpc.ExecRequest) (muxrpc.ExecResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.ExecResult{}, err
	}
	if strings.TrimSpace(req.Command) == "" {
		return muxrpc.ExecResult{}, invalidControl("command is required")
	}
	if req.InPane {
		return d.execCommandInPane(ctx, req)
	}

	execEnv, err := d.k.ResolveExecEnv(req.Target)
	if err != nil {
		return muxrpc.ExecResult{}, err
	}

	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	host := hostexec.NewLocalHostEnvWithBackend(execEnv.CWD, false, d.k.Backend())
	host.ExtraEnv = execEnv.MuxEnv
	res, err := host.RunHostCommand(ctx, hostexec.CommandRequest{
		Command: req.Command,
		CWD:     execEnv.CWD,
		Timeout: timeout,
	}, nil)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return muxrpc.ExecResult{}, appport.NewError(appport.CodeTimeout, "mux exec timed out")
		}
		return muxrpc.ExecResult{}, invalidControl(err.Error())
	}
	return muxrpc.ExecResult{
		PaneID:      execEnv.PaneID,
		WorkspaceID: execEnv.WorkspaceID,
		ExitCode:    res.ExitCode,
		Output:      res.Output,
		ElapsedMs:   time.Since(start).Milliseconds(),
		InPane:      false,
	}, nil
}

func (d *ControlDispatcher) execCommandInPane(ctx context.Context, req muxrpc.ExecRequest) (muxrpc.ExecResult, error) {
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	start := time.Now()
	deadline := start.Add(timeout)

	execPane, err := d.k.EnsureTerminalPaneForExec(req.Target, req.Create)
	if err != nil {
		return muxrpc.ExecResult{}, err
	}
	sess := execPane.Session
	rp := execPane.Pane
	paneID := rp.PaneID
	wsID := rp.WorkspaceID
	paneRef := rp.PaneRef
	targetSpec := rp.StableTarget()

	if execPane.Created {
		initTimeout := min(time.Until(deadline), 3*time.Second)
		if initTimeout > 0 {
			_, _ = d.WaitPaneDomain(ctx, muxrpc.WaitRequest{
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
		return muxrpc.ExecResult{}, busyControl(fmt.Sprintf("terminal pane %s is busy; wait for idle or target another pane", paneLbl))
	}

	tok := randomHexToken(6)
	startMarker := "__DODO_S_" + tok + "__"
	endPrefix := "__DODO_E_" + tok + ":"
	endRe := regexp.MustCompile(`^__DODO_E_` + tok + `:(-?[0-9]+)__$`)

	wrapped := fmt.Sprintf(" printf '\\n%s\\n'; { %s\n}; __dodo_ec=$?; printf '\\n%s%%d__\\n' \"$__dodo_ec\"", startMarker, req.Command, endPrefix)

	evCh, unsub := d.k.Events().Subscribe(paneID, 64)
	defer unsub()

	if err := sess.SendInput(wrapped, terminal.InputOptions{Submit: true, AllowUnbracketedMultiline: true}); err != nil {
		return muxrpc.ExecResult{}, invalidControl(err.Error())
	}

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	var lastCap muxrpc.CaptureResult
	haveCap := false
	for {
		cap, err := d.CapturePaneDomain(muxrpc.CaptureRequest{
			Target:          targetSpec,
			ScrollbackLines: 2000,
			JoinWrapped:     true,
		})
		if err != nil {
			if isNotFoundErr(err) {
				var out string
				if haveCap {
					out = extractOutputAfterMarker(lastCap.Lines, startMarker)
				}
				exitRef := paneRef
				if haveCap && lastCap.PaneRef != "" {
					exitRef = lastCap.PaneRef
				}
				return muxrpc.ExecResult{
					PaneRef:      exitRef,
					WorkspaceRef: core.WorkspaceRef(wsID),
					PaneID:       paneID,
					WorkspaceID:  wsID,
					ExitCode:     0,
					Output:       out,
					ElapsedMs:    time.Since(start).Milliseconds(),
					InPane:       true,
				}, nil
			}
			return muxrpc.ExecResult{}, err
		}
		lastCap = cap
		haveCap = true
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
				if len(outLines) > 0 && outLines[len(outLines)-1] == "" {
					outLines = outLines[:len(outLines)-1]
				}
			}
			return muxrpc.ExecResult{
				PaneID:      paneID,
				WorkspaceID: wsID,
				ExitCode:    exitCode,
				Output:      strings.Join(outLines, "\n"),
				ElapsedMs:   time.Since(start).Milliseconds(),
				InPane:      true,
			}, nil
		}
		if cap.Exited {
			return muxrpc.ExecResult{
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
			return muxrpc.ExecResult{}, appport.NewError(appport.CodeTimeout, "mux exec --in-pane timed out")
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
			return muxrpc.ExecResult{}, ctx.Err()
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
