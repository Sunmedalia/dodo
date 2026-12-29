package core

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/terminal"
)

// KernelBlockInfo describes why a pane is currently blocked waiting for user input.
type KernelBlockInfo struct {
	Source       string
	Kind         string
	Summary      string
	PermissionID string
}

// KernelStallInfo reports terminal/agent inactivity exceeding StallMs.
type KernelStallInfo struct {
	SilentMs    int64
	LastFeedSeq uint64
	Foreground  string
}

// KernelWaitRequest specifies transport-free conditions for waiting on a pane.
type KernelWaitRequest struct {
	Target               string
	Match                string
	Idle                 bool
	Permission           bool
	Blocked              bool
	Error                bool
	ExternalState        string
	ExternalAgentReady   bool
	StableMs             int
	StallMs              int
	Exit                 bool
	TimeoutMs            int
	IntervalMs           int
	Capture              bool
	ScrollbackLines      int
	LastLines            int
	JoinWrapped          bool
	LastCommand          bool
	AfterSend            bool
	WaitForCommand       bool
	PreFeedSeq           uint64
	PreCmdSeq            uint64
	PreExternalUpdatedMs int64
	PreEventSeq          uint64
	HasPreEventSeq       bool
	RequireOutput        bool
}

// KernelWaitResult reports the outcome of Kernel.WaitPane.
type KernelWaitResult struct {
	PaneRef            string
	PaneUID            string
	WorkspaceRef       string
	PaneID             int
	WorkspaceID        int
	Matched            bool
	State              string
	Reason             string
	ExternalAgent      string
	ExternalAgentState string
	MatchedLine        string
	ErrorMessage       string
	HookReply          string
	BlockInfo          *KernelBlockInfo
	StallInfo          *KernelStallInfo
	ElapsedMs          int64
	Capture            *KernelCapturedPane
}

// KernelWaitTimeoutError carries the final KernelWaitResult snapshot on timeout.
type KernelWaitTimeoutError struct {
	Message string
	Result  KernelWaitResult
}

func (e *KernelWaitTimeoutError) Error() string {
	if e == nil || e.Message == "" {
		return "mux wait timed out"
	}
	return e.Message
}

func (e *KernelWaitTimeoutError) Unwrap() error {
	return appport.NewError(appport.CodeTimeout, e.Error())
}

// ParseExternalStateSpec parses comma/pipe-delimited external CLI agent states.
func ParseExternalStateSpec(spec string) (map[string]bool, error) {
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

// WaitPane waits until the target pane satisfies any requested condition in req,
// optionally invoking onOutput on every changed capture for in-process consumers.
func (k *Kernel) WaitPane(ctx context.Context, req KernelWaitRequest, onOutput func(string) bool) (KernelWaitResult, error) {
	if err := k.requireManager(); err != nil {
		return KernelWaitResult{}, err
	}
	var re *regexp.Regexp
	if req.Match != "" {
		var err error
		re, err = regexp.Compile(req.Match)
		if err != nil {
			return KernelWaitResult{}, appport.NewError(appport.CodeInvalidArgument, "invalid match regex: "+err.Error())
		}
	}
	wantExtStates, err := ParseExternalStateSpec(req.ExternalState)
	if err != nil {
		return KernelWaitResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	if req.ExternalAgentReady {
		if wantExtStates == nil {
			wantExtStates = make(map[string]bool, 2)
		}
		wantExtStates["idle"] = true
		wantExtStates["completed"] = true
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

	initPane, err := k.ResolvePaneTarget(req.Target)
	if err != nil {
		return KernelWaitResult{}, err
	}
	initWSID := initPane.WorkspaceID
	initWSRef := initPane.WorkspaceRef
	targetPaneID := initPane.PaneID
	targetPaneUID := initPane.PaneUID
	targetPaneRef := initPane.PaneRef
	targetSpec := initPane.StableTarget()

	replayed, evCh, unsub := k.Events().SubscribeWithReplay(targetPaneID, 64, req.PreEventSeq, req.AfterSend && req.HasPreEventSeq, false)
	defer unsub()

	start := time.Now()
	deadline := start.Add(timeout)
	stallDur := time.Duration(req.StallMs) * time.Millisecond

	lastHash := ""
	lastSeq := uint64(0)
	hasSeq := false
	stableSince := start
	lastFeedAt := start
	if !initPane.LastOutputAt.IsZero() && initPane.LastOutputAt.Before(start) {
		lastFeedAt = initPane.LastOutputAt
	}
	lastActivityAt := start
	sawBusy := false
	sawDetectedRunning := false
	sawNewOutput := false
	sawExternalUpdate := false
	sawExternalRunning := false
	sawExternalTurnEnd := false
	hookReply := ""

	noteExtEvent := func(e events.Event) {
		switch e.Type {
		case "agent.turn_start":
			sawExternalRunning = true
			sawExternalUpdate = true
		case "agent.turn_end":
			sawExternalTurnEnd = true
			sawExternalUpdate = true
			if txt := strings.TrimSpace(e.Text); txt != "" {
				hookReply = txt
			}
		case "external_agent.hook", "agent.permission", "agent.error":
			sawExternalUpdate = true
		}
	}
	for _, ev := range replayed {
		noteExtEvent(ev)
	}

	const afterSendGrace = 180 * time.Millisecond
	const afterSendQuietGrace = 120 * time.Millisecond
	const detectedAgentQuietGrace = 3 * time.Second
	const externalReadyDetectedQuietGrace = 600 * time.Millisecond
	const freshCommandStartupGrace = 1500 * time.Millisecond
	const freshCommandQuietGrace = 500 * time.Millisecond

	var lastCap KernelCapturedPane
	haveCap := false

	ticker := time.NewTicker(fallbackInterval)
	defer ticker.Stop()

	for {
		needCapture := !haveCap || req.Idle || req.Exit || req.Permission || req.Blocked || req.Error || len(wantExtStates) > 0 || stableDur > 0 || stallDur > 0
		if !needCapture {
			curSeq := k.PaneCurrentSeq(targetPaneID)
			if curSeq == 0 || !hasSeq || curSeq != lastSeq {
				needCapture = true
			}
		}

		outputMatched := false
		if needCapture {
			cap, err := k.CapturePaneEnriched(KernelCaptureRequest{
				Target:          targetSpec,
				ScrollbackLines: req.ScrollbackLines,
				JoinWrapped:     req.JoinWrapped,
				LastCommand:     req.LastCommand,
			}, req.LastLines, "")
			if err != nil {
				if req.Exit && appport.IsCode(appport.MapControlError(err, appport.CodeInternal), appport.CodeNotFound) {
					exitRef := targetPaneRef
					if haveCap && lastCap.Info.Ref != "" {
						exitRef = lastCap.Info.Ref
					}
					resp := KernelWaitResult{
						PaneRef:      exitRef,
						PaneUID:      targetPaneUID,
						WorkspaceRef: initWSRef,
						PaneID:       targetPaneID,
						WorkspaceID:  initWSID,
						Matched:      true,
						State:        "exited",
						Reason:       "exit",
						ElapsedMs:    time.Since(start).Milliseconds(),
					}
					if req.Capture && haveCap {
						capCopy := lastCap
						capCopy.Info.Exited = true
						resp.Capture = &capCopy
					}
					return resp, nil
				}
				return KernelWaitResult{}, err
			}
			nowTick := time.Now()
			if haveCap && cap.Hash != lastCap.Hash {
				lastActivityAt = nowTick
			}
			if onOutput != nil && (!haveCap || cap.Hash != lastCap.Hash) {
				outputMatched = onOutput(cap.Text)
			}
			lastCap = cap
			haveCap = true
			if cap.FeedSeq > 0 {
				if hasSeq && cap.FeedSeq != lastSeq {
					lastFeedAt = nowTick
					lastActivityAt = nowTick
				}
				if req.AfterSend && cap.FeedSeq > req.PreFeedSeq {
					sawNewOutput = true
				}
				lastSeq = cap.FeedSeq
				hasSeq = true
			}
		}

		cap := lastCap
		info := cap.Info
		if info.Idle != nil && !*info.Idle {
			sawBusy = true
		}
		if info.AgentTurnActive || info.ExternalAgentState == "running" {
			sawBusy = true
		}
		if info.ExternalAgentState == "running" {
			sawExternalRunning = true
		}
		if req.PreExternalUpdatedMs > 0 && info.ExternalAgentUpdatedMs > req.PreExternalUpdatedMs {
			sawExternalUpdate = true
			if info.ExternalAgentState == "completed" {
				sawExternalTurnEnd = true
			}
		}
		if cap.DetectedAgent != nil && cap.DetectedAgent.Running {
			sawBusy = true
			sawDetectedRunning = true
		}

		wantNonPermExt := len(wantExtStates) > 0 && (wantExtStates["idle"] || wantExtStates["completed"])
		if (req.Blocked || req.Permission || req.ExternalAgentReady || wantNonPermExt) && !info.Blocked && info.Kind == PaneTerminal && !info.Exited &&
			info.Idle != nil && !*info.Idle {
			extSettled := info.ExternalAgent != "" && (info.ExternalAgentState == "idle" || info.ExternalAgentState == "completed")
			if extSettled || time.Since(lastFeedAt) >= terminal.DefaultScreenBlockQuietDuration {
				detAgentID := ""
				if cap.DetectedAgent != nil {
					detAgentID = cap.DetectedAgent.ID
				} else if info.ExternalAgent != "" {
					detAgentID = info.ExternalAgent
				}
				opts := terminal.ScreenClassifyOptions{
					Agent: detAgentID, QuietFor: time.Since(lastFeedAt),
					BypassQuiet: extSettled, CommandActive: true,
				}
				sc := terminal.ClassifyScreenState(cap.Lines, opts)
				if sc.State == "blocked" && req.ScrollbackLines != 0 && cap.ScrollbackLen > 0 {
					live, err := k.CapturePaneEnriched(KernelCaptureRequest{Target: targetSpec, JoinWrapped: req.JoinWrapped}, 0, "")
					if err != nil {
						return KernelWaitResult{}, err
					}
					sc = terminal.ClassifyScreenState(live.Lines, opts)
				}
				if sc.State == "blocked" {
					info.Blocked = true
					info.BlockSource = sc.Source
					info.BlockKind = sc.Kind
					info.BlockSummary = sc.PromptLine
					if info.PendingPermissions == 0 {
						info.PendingPermissions = 1
					}
					cap.Info = info
					lastCap = cap
				}
			}
		}

		matched := false
		state := ""
		reason := ""
		matchedLine := ""
		errMsg := ""
		var blockInfo *KernelBlockInfo
		var stallInfo *KernelStallInfo

		if outputMatched {
			matched, state, reason = true, "matched", "match"
		} else if re != nil {
			for _, line := range cap.Lines {
				if re.MatchString(line) {
					matched = true
					state = "matched"
					reason = "match"
					matchedLine = line
					break
				}
			}
		}
		if !matched && req.Exit && info.Exited {
			matched = true
			reason = "exit"
			state = "exited"
			if req.Error && info.ExitCode != 0 {
				state = "error"
				errMsg = fmt.Sprintf("process exited with code %d", info.ExitCode)
			}
		}
		if !matched && (req.Blocked || req.Permission) && (info.Blocked || info.PendingPermissions > 0) {
			matched = true
			state = "blocked"
			if req.Blocked {
				reason = "blocked"
			} else {
				reason = "permission"
			}
			src := info.BlockSource
			if src == "" {
				src = "hook"
			}
			kind := info.BlockKind
			if kind == "" {
				kind = "permission"
			}
			blockInfo = &KernelBlockInfo{
				Source:  src,
				Kind:    kind,
				Summary: info.BlockSummary,
			}
		}
		if !matched && req.Error {
			if info.ExternalAgentState == "error" {
				matched = true
				state = "error"
				reason = "error"
				errMsg = "external agent reported error"
			}
		}
		extStale := info.Kind == PaneTerminal && info.ExternalAgent != "" &&
			(len(wantExtStates) > 0 || req.Idle) &&
			k.PaneExternalAgentStale(targetPaneID, info.ExternalAgent)
		blockedForReady := (info.Blocked || info.PendingPermissions > 0) && info.ExternalAgentState != "permission" &&
			(req.ExternalAgentReady || info.ExternalAgentState == "idle" || info.ExternalAgentState == "completed")
		if !matched && len(wantExtStates) > 0 && info.ExternalAgent != "" && !extStale && wantExtStates[info.ExternalAgentState] && !blockedForReady {
			extTransitionOK := !req.AfterSend
			if req.AfterSend {
				if info.ExternalAgentState == "completed" || info.ExternalAgentState == "idle" {
					extTransitionOK = sawExternalRunning || sawExternalTurnEnd
				} else {
					extTransitionOK = sawExternalUpdate || sawExternalRunning
				}
			}
			if extTransitionOK {
				matched = true
				if req.ExternalAgentReady && strings.TrimSpace(req.ExternalState) == "" {
					reason = "external_agent_ready"
				} else {
					reason = "external_state"
				}
				switch info.ExternalAgentState {
				case "error":
					state = "error"
					errMsg = "external agent reported error"
				case "permission":
					state = "blocked"
				default:
					state = info.ExternalAgentState
				}
			}
		}
		busyScreen := screenShowsBusyIndicator(cap.Lines)
		if !matched && req.ExternalAgentReady && info.Kind == PaneTerminal && !info.Exited &&
			(info.ExternalAgent == "" || extStale) && cap.DetectedAgent != nil && cap.DetectedAgent.ID != "" &&
			!cap.DetectedAgent.Running && !busyScreen && !info.Blocked && info.PendingPermissions == 0 &&
			(cap.BracketedPaste || cap.AltScreen) && time.Since(lastFeedAt) >= externalReadyDetectedQuietGrace {
			matched = true
			reason = "external_agent_ready"
			state = "idle"
			info.ExternalAgent = cap.DetectedAgent.ID
			info.ExternalAgentState = "idle"
			cap.Info = info
		}
		if !matched && len(wantExtStates) > 0 && info.Kind == PaneTerminal && !info.Exited &&
			(info.ExternalAgent == "" || extStale) && cap.DetectedAgent != nil && cap.DetectedAgent.ID != "" {
			detState := "idle"
			if info.Blocked || info.PendingPermissions > 0 {
				detState = "permission"
			} else if cap.DetectedAgent.Running || busyScreen {
				detState = "running"
			}
			quietGrace := externalReadyDetectedQuietGrace
			if req.AfterSend && detState == "idle" && !sawDetectedRunning && !sawExternalRunning && !sawExternalTurnEnd {
				quietGrace = detectedAgentQuietGrace
			}
			quietOK := detState == "running" || detState == "permission" || time.Since(lastFeedAt) >= quietGrace
			matchDet := wantExtStates[detState] || (detState == "idle" && wantExtStates["completed"])
			if req.AfterSend && detState == "idle" && !sawDetectedRunning && !sawExternalRunning && !sawExternalTurnEnd && !sawNewOutput {
				matchDet = false
			}
			if matchDet && quietOK {
				matched = true
				reason = "external_state_detected"
				state = detState
				if detState == "permission" {
					state = "blocked"
				}
				info.ExternalAgent = cap.DetectedAgent.ID
				info.ExternalAgentState = detState
				cap.Info = info
			}
		}
		hookedExternalIdle := info.Kind == PaneTerminal && info.ExternalAgent != "" && !extStale &&
			(info.ExternalAgentState == "completed" || info.ExternalAgentState == "idle") &&
			!info.Blocked && info.PendingPermissions == 0
		detectedAgentIdle := info.Kind == PaneTerminal && (info.ExternalAgentState == "" || extStale) &&
			cap.DetectedAgent != nil && cap.DetectedAgent.ID != "" &&
			!cap.DetectedAgent.Running && !busyScreen && !info.Blocked && info.PendingPermissions == 0
		if !matched && req.Idle && ((info.Idle != nil && *info.Idle) || hookedExternalIdle || detectedAgentIdle) {
			if !req.AfterSend {
				matched = true
				state = "completed"
				reason = "idle"
			} else if hookedExternalIdle && (info.Idle == nil || !*info.Idle) {
				if sawExternalRunning || sawExternalTurnEnd {
					matched = true
					state = "completed"
					reason = "idle"
				}
			} else if detectedAgentIdle && (info.Idle == nil || !*info.Idle) {
				if sawDetectedRunning || sawExternalRunning || sawExternalTurnEnd || (sawNewOutput && time.Since(lastFeedAt) >= detectedAgentQuietGrace) {
					matched = true
					state = "completed"
					reason = "idle"
				}
			} else if req.WaitForCommand {
				if cap.CmdSeq > req.PreCmdSeq || sawBusy {
					matched = true
					state = "completed"
					reason = "idle"
				} else if cap.ShellState == "" && ((sawNewOutput && time.Since(lastFeedAt) >= freshCommandQuietGrace) || (!sawNewOutput && time.Since(start) >= freshCommandStartupGrace)) {
					matched = true
					state = "completed"
					reason = "idle"
				}
			} else {
				if cap.CmdSeq > req.PreCmdSeq {
					matched = true
					state = "completed"
					reason = "idle"
				} else if sawBusy {
					matched = true
					state = "completed"
					reason = "idle"
				} else if sawNewOutput && time.Since(lastFeedAt) >= afterSendQuietGrace {
					matched = true
					state = "completed"
					reason = "idle"
				} else if time.Since(start) >= afterSendGrace && !sawNewOutput {
					matched = true
					state = "completed"
					reason = "idle"
				}
			}
		}
		if !matched && stableDur > 0 {
			hasText := !req.RequireOutput || (strings.TrimSpace(cap.Text) != "" && (sawNewOutput || (req.PreFeedSeq == 0 && cap.FeedSeq > 0)))
			stillWorking := (req.AfterSend || req.Idle) && (busyScreen || (!extStale && (info.ExternalAgentState == "running" || info.AgentTurnActive)))
			if !hasText || stillWorking || cap.Hash != lastHash {
				lastHash = cap.Hash
				stableSince = time.Now()
			} else if (!req.AfterSend || sawNewOutput || time.Since(start) >= afterSendGrace) && time.Since(stableSince) >= stableDur {
				matched = true
				state = "completed"
				reason = "stable"
			}
		}
		if !matched && stallDur > 0 && !info.Exited && !info.Blocked && info.PendingPermissions == 0 {
			isBusy := info.AgentTurnActive || info.ExternalAgentState == "running" || (cap.DetectedAgent != nil && cap.DetectedAgent.Running) || (info.Idle != nil && !*info.Idle)
			if isBusy && time.Since(lastActivityAt) >= stallDur {
				matched = true
				state = "stalled"
				reason = "stalled"
				stallInfo = &KernelStallInfo{
					SilentMs:    time.Since(lastActivityAt).Milliseconds(),
					LastFeedSeq: cap.FeedSeq,
					Foreground:  cap.Foreground,
				}
			}
		}
		if matched {
			resp := KernelWaitResult{
				PaneRef:            info.Ref,
				PaneUID:            info.UID,
				WorkspaceRef:       info.WorkspaceRef,
				PaneID:             info.PaneID,
				WorkspaceID:        info.WorkspaceID,
				Matched:            true,
				State:              state,
				Reason:             reason,
				ExternalAgent:      info.ExternalAgent,
				ExternalAgentState: info.ExternalAgentState,
				MatchedLine:        matchedLine,
				ErrorMessage:       errMsg,
				HookReply:          hookReply,
				BlockInfo:          blockInfo,
				StallInfo:          stallInfo,
				ElapsedMs:          time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			return resp, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			resp := KernelWaitResult{
				PaneRef:            info.Ref,
				PaneUID:            info.UID,
				WorkspaceRef:       info.WorkspaceRef,
				PaneID:             info.PaneID,
				WorkspaceID:        info.WorkspaceID,
				Matched:            false,
				State:              "timeout",
				Reason:             "timeout",
				ExternalAgent:      info.ExternalAgent,
				ExternalAgentState: info.ExternalAgentState,
				HookReply:          hookReply,
				ElapsedMs:          time.Since(start).Milliseconds(),
			}
			if req.Capture {
				resp.Capture = &cap
			}
			return resp, &KernelWaitTimeoutError{
				Message: "mux wait timed out",
				Result:  resp,
			}
		}

		waitTimer := time.NewTimer(remaining)
		select {
		case ev := <-evCh:
			waitTimer.Stop()
			noteExtEvent(ev)
			for draining := true; draining; {
				select {
				case next := <-evCh:
					noteExtEvent(next)
				default:
					draining = false
				}
			}
		case <-ticker.C:
			waitTimer.Stop()
		case <-waitTimer.C:
		case <-ctx.Done():
			waitTimer.Stop()
			return KernelWaitResult{}, ctx.Err()
		}
	}
}

func screenShowsBusyIndicator(lines []string) bool {
	checked := 0
	brailleSpinners := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	for i := len(lines) - 1; i >= 0 && checked < 4; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			continue
		}
		checked++
		low := strings.ToLower(trimmed)
		if strings.Contains(low, "esc to interrupt") ||
			strings.Contains(low, "ctrl+c to interrupt") ||
			strings.Contains(low, "ctrl+c to cancel") ||
			strings.Contains(low, "working (") ||
			strings.Contains(low, "thinking…") ||
			strings.Contains(low, "thinking...") ||
			strings.Contains(low, "generating…") ||
			strings.Contains(low, "generating...") {
			return true
		}
		if len(trimmed) < 80 {
			for _, sp := range brailleSpinners {
				if strings.HasPrefix(trimmed, sp) {
					return true
				}
			}
		}
	}
	return false
}
