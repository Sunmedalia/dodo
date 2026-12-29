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

func (s *Session) ensureBackingHarnessPane(ctx context.Context, prof config.BotProfile, turnMode string, workspace string) (string, string, bool, error) {
	if strings.TrimSpace(workspace) == "" {
		workspace = prof.Workspace
	}
	workspace, err := s.ops.ResolveBotWorkspace(workspace)
	if err != nil {
		return "", "", false, err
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
				return curUID, curRef, prompted, nil
			}
			if err := s.ops.CloseBotBackingPane(ctx, curUID); err != nil {
				return "", "", false, err
			}
		}
		s.mu.Lock()
		if s.backingPaneUID == curUID {
			s.backingPaneUID, s.backingPaneRef, s.backingPrompted = "", "", false
		}
		s.mu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return "", "", false, err
	}
	spawned, err := s.ops.SpawnBotHarnessPane(ctx, launch)
	if err != nil {
		return "", "", false, err
	}

	s.mu.Lock()
	s.backingLaunch = launch
	s.backingPaneUID = spawned.PaneUID
	s.backingPaneRef = spawned.PaneRef
	s.backingPrompted = false
	s.revision++
	s.mu.Unlock()

	s.emit(Event{Type: "bot.updated", Detail: "backing_spawned:" + spawned.PaneRef})

	// Wait briefly for the spawned interactive CLI to initialize its prompt.
	readyCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, _ = s.ops.WaitPaneStream(readyCtx, WaitPaneRequest{
		Target:             spawned.PaneUID,
		ExternalAgentReady: true,
		Idle:               true,
		Blocked:            true,
		Exit:               true,
		StableMs:           800,
		TimeoutMs:          8000,
		LastLines:          60,
		ScrollbackLines:    120,
		JoinWrapped:        true,
	}, nil)

	return spawned.PaneUID, spawned.PaneRef, false, nil
}

func formatHarnessBootstrapPrompt(prof config.BotProfile, selfUID, selfRef, backingRef, turnMode, rawPrompt string) string {
	var b strings.Builder
	b.WriteString("<dodo_bot_context>\n")
	fmt.Fprintf(&b, "You are operating inside Dodo Bot %q (id=%s, permissionMode=%s).\n", prof.Name, prof.ID, turnMode)
	if selfRef != "" || selfUID != "" {
		fmt.Fprintf(&b, "Your user-facing Bot chat pane is %s (%s). Never send keys to or close your own chat pane.\n", selfRef, selfUID)
	}
	if backingRef != "" {
		fmt.Fprintf(&b, "Your backing PTY is %s (excluded from user Agents).\n", backingRef)
	}
	b.WriteString("Use `$DODO_CLI` (`dodo mux ...`, `dodo group ...`, `dodo inbox ...`) when operating the Dodo workbench, and reply concisely in clean GitHub-flavored Markdown.\n")
	b.WriteString("</dodo_bot_context>\n")
	b.WriteString(strings.TrimSpace(rawPrompt))
	return b.String()
}

func (s *Session) appendAssistDelta(assistID, chunk string) {
	if chunk == "" {
		return
	}
	s.mu.Lock()
	if idx := s.findMessageIndexLocked(assistID); idx >= 0 {
		s.messages[idx].Text += chunk
	}
	s.revision++
	s.mu.Unlock()
	s.emit(Event{Type: "bot.delta", TurnID: assistID, Text: chunk})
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

	paneUID, paneRef, prompted, err := s.ensureBackingHarnessPane(ctx, prof, turnMode, req.Workspace)
	if err != nil {
		finalErr = fmt.Errorf("launch harness bot %q: %w", prof.EffectiveHarness(), err)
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

	beforeCap, _ := s.ops.CapturePane(ctx, paneUID, 200)
	beforeText := beforeCap.Text

	if err := s.ops.SendKeys(ctx, appport.TerminalSendRequest{
		Target: paneUID,
		Args:   []string{payloadPrompt},
		Paste:  true,
	}); err != nil {
		finalErr = fmt.Errorf("send prompt to harness %q: %w", prof.EffectiveHarness(), err)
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
		finalErr = fmt.Errorf("submit prompt to harness %q: %w", prof.EffectiveHarness(), err)
		return
	}

	timeoutSec := prof.EffectiveTimeoutSec()
	if timeoutSec <= 0 {
		timeoutSec = 180
	}
	var streamed string
	wres, werr := s.ops.WaitPaneStream(ctx, WaitPaneRequest{
		Target:          paneUID,
		Idle:            true,
		ExternalState:   "completed,idle",
		Blocked:         true,
		Error:           true,
		Exit:            true,
		AfterSend:       true,
		PreFeedSeq:      beforeCap.FeedSeq,
		TimeoutMs:       timeoutSec * 1000,
		LastLines:       200,
		ScrollbackLines: 400,
		JoinWrapped:     true,
	}, func(screenText string) bool {
		if ctx.Err() != nil {
			return false
		}
		extracted := ExtractHarnessReply(beforeText, screenText, payloadPrompt)
		if extracted != "" && len(extracted) > len(streamed) && strings.HasPrefix(extracted, streamed) {
			delta := extracted[len(streamed):]
			streamed = extracted
			s.appendAssistDelta(assistID, delta)
		}
		return true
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
		if endCap, cErr := s.ops.CapturePane(ctx, paneUID, 200); cErr == nil {
			tailText = endCap.Text
		}
	}
	reply := ExtractHarnessReply(beforeText, tailText, payloadPrompt)
	if reply == "" {
		reply = strings.TrimSpace(ComputeDeltaText(beforeText, tailText))
	}

	switch {
	case wres.State == "blocked" || wres.Reason == "blocked" || wres.Reason == "permission":
		summary := strings.TrimSpace(wres.BlockSummary)
		if summary == "" {
			summary = "pending approval"
		}
		note := fmt.Sprintf("\n\n> **Blocked (%s):** Backing harness `%s` is waiting for approval (`%s`). Click **[Terminal]** to inspect/approve or switch mode to `bypass`.", wres.BlockSource, prof.EffectiveHarness(), summary)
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
			reply = fmt.Sprintf("Backing harness `%s` exited with code %d.", prof.EffectiveHarness(), code)
		} else {
			reply += fmt.Sprintf("\n\n> Backing harness `%s` exited with code %d.", prof.EffectiveHarness(), code)
		}
	case wres.TimedOut:
		note := fmt.Sprintf("\n\n> **Timed out after %ds:** showing latest output captured from `%s`. Click **[Terminal]** to view live progress.", timeoutSec, prof.EffectiveHarness())
		if reply != "" {
			reply += note
		} else if tail := strings.TrimSpace(CleanTerminalText(tailText)); tail != "" {
			reply = "```text\n" + tail + "\n```" + note
		} else {
			reply = fmt.Sprintf("Backing harness `%s` did not finish within %ds. Click **[Terminal]** to inspect.", prof.EffectiveHarness(), timeoutSec)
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

	if reply != "" {
		s.setAssistFinalText(assistID, reply)
	}
}
