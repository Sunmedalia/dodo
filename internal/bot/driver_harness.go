package bot

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
)

// NotifyBackingPaneExited updates session state if the Bot's hidden backing
// harness PTY exits externally.
func (s *Session) NotifyBackingPaneExited(paneUID string, exitCode int) {
	s.mu.Lock()
	if s.backingPaneUID == "" || (paneUID != "" && paneUID != s.backingPaneUID) {
		s.mu.Unlock()
		return
	}
	s.backingPaneUID = ""
	s.backingPaneRef = ""
	s.backingPrompted = false
	if s.busy {
		s.lastError = fmt.Sprintf("backing harness exited (code %d)", exitCode)
	}
	s.revision++
	s.mu.Unlock()
	s.emit(Event{Type: "bot.updated", Detail: "backing_exited"})
}

func sameHarnessLaunch(a, b BotHarnessSpawnRequest) bool {
	return a.BotID == b.BotID && a.BotName == b.BotName &&
		a.Workspace == b.Workspace && a.PermissionMode == b.PermissionMode &&
		a.Harness == b.Harness && a.Model == b.Model && a.ReasoningLevel == b.ReasoningLevel &&
		a.SelfPaneUID == b.SelfPaneUID && a.SelfPaneRef == b.SelfPaneRef &&
		slices.Equal(a.ExtraArgs, b.ExtraArgs)
}

func isLineModeHarness(harness string) bool {
	switch strings.ToLower(strings.TrimSpace(harness)) {
	case "aider", "goose", "kiro":
		return true
	case "claude", "codex", "gemini", "opencode", "pi", "agy", "droid", "cursor", "copilot", "omp", "kimi", "cline", "qwen", "amp", "grok", "kilo":
		return false
	default:
		return true
	}
}

func (s *Session) emitPhase(assistID, phase, text string) {
	if s == nil {
		return
	}
	s.emit(Event{
		Type:   "bot.updated",
		TurnID: assistID,
		Detail: "phase:" + strings.TrimSpace(phase),
		Text:   strings.TrimSpace(text),
	})
}

func (s *Session) ensureBackingHarnessPane(ctx context.Context, prof config.BotProfile, turnMode, workspace string) (string, string, bool, error) {
	uid, ref, prompted, _, err := s.ensureBackingHarnessPaneWithStartup(ctx, prof, turnMode, workspace, "")
	return uid, ref, prompted, err
}

func (s *Session) ensureBackingHarnessPaneWithStartup(ctx context.Context, prof config.BotProfile, turnMode, workspace, assistID string) (string, string, bool, WaitPaneResult, error) {
	if strings.TrimSpace(workspace) == "" {
		workspace = prof.Workspace
	}
	workspace, err := s.ops.ResolveBotWorkspace(workspace)
	if err != nil {
		return "", "", false, WaitPaneResult{}, err
	}

	s.mu.Lock()
	curUID := s.backingPaneUID
	curRef := s.backingPaneRef
	prompted := s.backingPrompted
	selfUID := s.selfPaneUID
	selfRef := s.selfPaneRef
	previous := s.backingLaunch
	s.mu.Unlock()

	launch := BotHarnessSpawnRequest{
		BotID:          prof.ID,
		BotName:        prof.Name,
		Harness:        prof.EffectiveHarness(),
		Model:          strings.TrimSpace(prof.Model),
		ReasoningLevel: strings.TrimSpace(prof.ReasoningEffort),
		ExtraArgs:      append([]string(nil), prof.ExtraArgs...),
		PermissionMode: turnMode,
		Workspace:      workspace,
		SelfPaneUID:    selfUID,
		SelfPaneRef:    selfRef,
	}

	if curUID != "" {
		if alive, info := s.ops.IsPaneAlive(ctx, curUID); alive {
			if sameHarnessLaunch(previous, launch) {
				if info.Ref != "" && info.Ref != curRef {
					s.mu.Lock()
					s.backingPaneRef = info.Ref
					s.mu.Unlock()
					curRef = info.Ref
				}
				return curUID, curRef, prompted, WaitPaneResult{}, nil
			}
			if err := s.ops.CloseBotBackingPane(ctx, curUID); err != nil {
				return "", "", false, WaitPaneResult{}, err
			}
		}
		s.mu.Lock()
		if s.backingPaneUID == curUID {
			s.backingPaneUID, s.backingPaneRef, s.backingPrompted = "", "", false
		}
		s.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return "", "", false, WaitPaneResult{}, err
	}

	harnessName := prof.EffectiveHarness()
	s.emitPhase(assistID, "launching", "Launching "+harnessName+"…")

	spawned, err := s.ops.SpawnBotHarnessPane(ctx, launch)
	if err != nil {
		return "", "", false, WaitPaneResult{}, err
	}

	s.mu.Lock()
	s.backingLaunch = launch
	s.backingPaneUID = spawned.PaneUID
	s.backingPaneRef = spawned.PaneRef
	s.backingPrompted = false
	s.revision++
	s.mu.Unlock()

	s.emit(Event{Type: "bot.updated", Detail: "backing_spawned:" + spawned.PaneRef})
	s.emitPhase(assistID, "starting", "Starting "+harnessName+"…")

	waitReq := WaitPaneRequest{
		Target:             spawned.PaneUID,
		ExternalAgentReady: true,
		Blocked:            true,
		Exit:               true,
		TimeoutMs:          25000,
		LastLines:          80,
		ScrollbackLines:    120,
		JoinWrapped:        true,
		PreFeedSeq:         spawned.FeedSeq,
	}
	if isLineModeHarness(harnessName) {
		waitReq.TimeoutMs = 15000
		waitReq.StableMs = 1500
		waitReq.RequireOutput = true
	}
	readyCtx, cancel := context.WithTimeout(ctx, time.Duration(waitReq.TimeoutMs+1000)*time.Millisecond)
	defer cancel()
	wres, _ := s.ops.WaitPaneStream(readyCtx, waitReq, nil)

	return spawned.PaneUID, spawned.PaneRef, false, wres, nil
}

func formatHarnessBootstrapPrompt(prof config.BotProfile, selfUID, selfRef, backingRef, turnMode, rawPrompt string) string {
	var b strings.Builder
	b.WriteString("<dodo_bot_context>\n")
	fmt.Fprintf(&b, "Dodo Bot %q (id=%s, mode=%s)", prof.Name, prof.ID, turnMode)
	if selfRef != "" || selfUID != "" {
		fmt.Fprintf(&b, "; chat_pane=%s(%s) [never send/close]", selfRef, selfUID)
	}
	if backingRef != "" {
		fmt.Fprintf(&b, "; self_pty=%s", backingRef)
	}
	b.WriteString(". Use $DODO_CLI for Dodo workbench ops; reply concisely in Markdown.\n")
	b.WriteString("</dodo_bot_context>\n")
	b.WriteString(strings.TrimSpace(rawPrompt))
	return b.String()
}

func (s *Session) updateAssistStreamingText(assistID, nextText string, lastReconcile *time.Time) {
	if nextText == "" {
		return
	}
	var delta string
	var emitReconcile bool

	s.mu.Lock()
	idx := s.findMessageIndexLocked(assistID)
	if idx < 0 {
		s.mu.Unlock()
		return
	}
	cur := s.messages[idx].Text
	if nextText == cur {
		s.mu.Unlock()
		return
	}
	if strings.HasPrefix(nextText, cur) {
		delta = nextText[len(cur):]
		s.messages[idx].Text = nextText
		s.revision++
	} else {
		s.messages[idx].Text = nextText
		s.revision++
		now := time.Now()
		if lastReconcile == nil || lastReconcile.IsZero() || now.Sub(*lastReconcile) >= 150*time.Millisecond {
			emitReconcile = true
			if lastReconcile != nil {
				*lastReconcile = now
			}
		}
	}
	s.mu.Unlock()

	if delta != "" {
		s.emit(Event{Type: "bot.delta", TurnID: assistID, Text: delta})
	} else if emitReconcile {
		s.emit(Event{Type: "bot.updated", TurnID: assistID, Detail: "streaming"})
	}
}

func (s *Session) setAssistFinalText(assistID, fullText string) {
	s.mu.Lock()
	var prev string
	if idx := s.findMessageIndexLocked(assistID); idx >= 0 {
		prev = s.messages[idx].Text
		s.messages[idx].Text = fullText
	}
	s.revision++
	s.mu.Unlock()
	if prev == "" && fullText != "" {
		s.emit(Event{Type: "bot.delta", TurnID: assistID, Text: fullText})
	} else if fullText != prev {
		s.emit(Event{Type: "bot.updated", TurnID: assistID, Detail: "reconciled"})
	}
}

func (s *Session) runHarnessTurn(ctx context.Context, done chan struct{}, prof config.BotProfile, req appport.BotSendRequest, turnMode string, assistID string) {
	defer close(done)
	var finalErr error
	defer func() {
		if r := recover(); r != nil {
			finalErr = fmt.Errorf("bot harness panic: %v", r)
		}
		s.finishTurn(assistID, finalErr)
	}()

	harnessName := prof.EffectiveHarness()
	paneUID, paneRef, prompted, startupRes, err := s.ensureBackingHarnessPaneWithStartup(ctx, prof, turnMode, req.Workspace, assistID)
	if err != nil {
		finalErr = fmt.Errorf("launch harness bot %q: %w", harnessName, err)
		return
	}

	switch {
	case startupRes.State == "blocked" || startupRes.Reason == "blocked" || startupRes.Reason == "permission":
		summary := strings.TrimSpace(startupRes.BlockSummary)
		if summary == "" {
			summary = "startup prompt or trust/login confirmation required"
		}
		s.setAssistFinalText(assistID, fmt.Sprintf("> **Blocked (%s):** Backing harness `%s` stopped during startup (`%s`). Run `/terminal` to inspect/approve or authenticate.", startupRes.BlockSource, harnessName, summary))
		return
	case startupRes.State == "exited" || startupRes.Reason == "exit":
		code := 0
		if startupRes.ExitCode != nil {
			code = *startupRes.ExitCode
		}
		s.NotifyBackingPaneExited(paneUID, code)
		s.setAssistFinalText(assistID, fmt.Sprintf("Backing harness `%s` exited during startup (code %d).", harnessName, code))
		return
	}

	selfUID, selfRef := s.selfPane()
	payloadPrompt := strings.TrimSpace(req.Prompt)
	if !prompted {
		payloadPrompt = formatHarnessBootstrapPrompt(prof, selfUID, selfRef, paneRef, turnMode, payloadPrompt)
		s.mu.Lock()
		s.backingPrompted = true
		s.mu.Unlock()
	}

	beforeSnap, snapErr := s.ops.CaptureHarnessSnapshot(ctx, paneUID)
	if snapErr != nil || (beforeSnap.Text == "" && beforeSnap.FeedSeq == 0) {
		if beforeCap, cErr := s.ops.CapturePane(ctx, paneUID, 200); cErr == nil {
			if beforeSnap.Text == "" {
				beforeSnap.Text = beforeCap.Text
			}
			if beforeSnap.FeedSeq == 0 {
				beforeSnap.FeedSeq = beforeCap.FeedSeq
			}
		}
	}
	beforeText := beforeSnap.Text

	if err := s.ops.SendKeys(ctx, appport.TerminalSendRequest{
		Target: paneUID,
		Args:   []string{payloadPrompt},
		Paste:  true,
	}); err != nil {
		finalErr = fmt.Errorf("send prompt to harness %q: %w", harnessName, err)
		return
	}
	delay := 180 * time.Millisecond
	if len(payloadPrompt) > 120 || strings.ContainsAny(payloadPrompt, "\r\n") {
		delay = 300 * time.Millisecond
	}
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		finalErr = ctx.Err()
		return
	}
	if err := s.ops.SendKeys(ctx, appport.TerminalSendRequest{
		Target: paneUID,
		Args:   []string{"Enter"},
	}); err != nil {
		finalErr = fmt.Errorf("submit prompt to harness %q: %w", harnessName, err)
		return
	}

	s.emitPhase(assistID, "running", "Running "+harnessName+"…")

	timeoutSec := prof.EffectiveTimeoutSec()
	if timeoutSec <= 0 {
		timeoutSec = 180
	}
	var streamed string
	var lastActivity string
	var lastPhaseAt time.Time
	var lastReconcile time.Time
	streamingStarted := false

	wres, werr := s.ops.WaitPaneStream(ctx, WaitPaneRequest{
		Target:               paneUID,
		Idle:                 true,
		ExternalState:        "completed,idle",
		Blocked:              true,
		Error:                true,
		Exit:                 true,
		AfterSend:            true,
		RequireOutput:        true,
		StableMs:             3500,
		PreFeedSeq:           beforeSnap.FeedSeq,
		PreCmdSeq:            beforeSnap.CmdSeq,
		PreExternalUpdatedMs: beforeSnap.ExternalUpdatedMs,
		PreEventSeq:          beforeSnap.EventSeq,
		HasPreEventSeq:       beforeSnap.EventSeq > 0,
		TimeoutMs:            timeoutSec * 1000,
		LastLines:            200,
		ScrollbackLines:      400,
		JoinWrapped:          true,
	}, func(screenText string) bool {
		if ctx.Err() != nil {
			return false
		}
		extracted := ExtractHarnessReply(beforeText, screenText, payloadPrompt)
		if extracted != "" {
			if !streamingStarted {
				streamingStarted = true
				s.emitPhase(assistID, "streaming", "Streaming "+harnessName+"…")
			}
			streamed = extracted
			s.updateAssistStreamingText(assistID, extracted, &lastReconcile)
			return false
		}
		if act := ExtractLiveActivity(beforeText, screenText, payloadPrompt); act != "" && act != lastActivity {
			now := time.Now()
			if lastPhaseAt.IsZero() || now.Sub(lastPhaseAt) >= 350*time.Millisecond {
				lastActivity = act
				lastPhaseAt = now
				s.emitPhase(assistID, "running", harnessName+" · "+act)
			}
		}
		return false
	})
	if werr != nil && ctx.Err() != nil {
		finalErr = ctx.Err()
		return
	}
	if werr != nil {
		finalErr = werr
		return
	}

	tailText := wres.TailText
	if tailText == "" {
		if endSnap, sErr := s.ops.CaptureHarnessSnapshot(ctx, paneUID); sErr == nil && endSnap.Text != "" {
			tailText = endSnap.Text
		} else if endCap, cErr := s.ops.CapturePane(ctx, paneUID, 200); cErr == nil {
			tailText = endCap.Text
		}
	}
	reply := strings.TrimSpace(wres.HookReply)
	if reply != "" && strings.Contains(reply, "</dodo_bot_context>") {
		if lines := stripEchoedPrompt(splitNonEmptyTrimmedEdges(reply), payloadPrompt); len(lines) > 0 {
			reply = strings.TrimSpace(strings.Join(lines, "\n"))
		}
	}
	if reply == "" {
		reply = ExtractHarnessReply(beforeText, tailText, payloadPrompt)
	}
	if reply == "" {
		reply = strings.TrimSpace(ComputeDeltaText(beforeText, tailText))
	}
	if reply == "" {
		reply = strings.TrimSpace(streamed)
	}

	switch {
	case wres.State == "blocked" || wres.Reason == "blocked" || wres.Reason == "permission":
		summary := strings.TrimSpace(wres.BlockSummary)
		if summary == "" {
			summary = "pending approval"
		}
		note := fmt.Sprintf("\n\n> **Blocked (%s):** Backing harness `%s` is waiting for approval (`%s`). Run `/terminal` to inspect/approve or switch mode to `bypass`.", wres.BlockSource, harnessName, summary)
		if reply != "" {
			reply += note
		} else {
			reply = strings.TrimSpace(note)
		}
	case wres.State == "exited" || wres.Reason == "exit":
		code := 0
		if wres.ExitCode != nil {
			code = *wres.ExitCode
		}
		s.NotifyBackingPaneExited(paneUID, code)
		if reply == "" {
			reply = fmt.Sprintf("Backing harness `%s` exited with code %d.", harnessName, code)
		} else {
			reply += fmt.Sprintf("\n\n> Backing harness `%s` exited with code %d.", harnessName, code)
		}
	case wres.TimedOut:
		note := fmt.Sprintf("\n\n> **Timed out after %ds:** showing latest output captured from `%s`. Run `/terminal` to view live progress.", timeoutSec, harnessName)
		if reply != "" {
			reply += note
		} else if tail := strings.TrimSpace(CleanTerminalText(tailText)); tail != "" {
			reply = "```text\n" + tail + "\n```" + note
		} else {
			reply = fmt.Sprintf("Backing harness `%s` did not finish within %ds. Run `/terminal` to inspect.", harnessName, timeoutSec)
		}
	case wres.State == "error":
		msg := strings.TrimSpace(wres.ErrorMessage)
		if msg == "" {
			msg = "harness reported an error"
		}
		if reply == "" {
			reply = "**Harness error:** " + msg
		} else {
			reply += "\n\n> **Harness error:** " + msg
		}
	}

	if reply == "" && ctx.Err() == nil {
		reply = fmt.Sprintf("No reply text captured from `%s`. Run `/terminal` to inspect the backing session.", harnessName)
	}
	if reply != "" {
		s.setAssistFinalText(assistID, reply)
	}
}
