package agentctrl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type runModeTestProvider struct {
	mu      sync.Mutex
	calls   int
	handler func(call int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error)
}

func (p *runModeTestProvider) ID() string   { return "mock" }
func (p *runModeTestProvider) Kind() string { return "anthropic" }
func (p *runModeTestProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true, SupportsPromptCache: true}
}

func (p *runModeTestProvider) Stream(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	p.calls++
	c := p.calls
	fn := p.handler
	p.mu.Unlock()
	return fn(c, req, emit)
}

func newRunModeTestAgent(t *testing.T, prov llm.Provider) *AgentController {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	ws := filepath.Join(dir, "ws")
	_ = os.MkdirAll(home, 0700)
	_ = os.MkdirAll(ws, 0755)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))

	cfg := config.Default()
	cfg.FilePath = filepath.Join(dir, "config.json")
	cfg.NativeAgent = config.DefaultNativeAgentConfig()
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"mock": {Kind: "anthropic", Name: "Mock", BaseURL: "https://example.invalid"},
	}
	cfg.NativeAgent.Models = []config.ModelConfig{{ID: "mock-model", Provider: "mock"}}
	cfg.AgentSecrets = map[string]string{"mock": "sk-test"}

	ac := NewAgentController(ws, cfg, nil, nil, nil)
	ac.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return prov, nil
	})
	t.Cleanup(ac.Close)
	return ac
}

func waitForCond(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestAgentGoalLifecycleAndMutualExclusion(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	unlock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unlock()

	prov := &runModeTestProvider{
		handler: func(call int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			if call == 1 {
				<-release
				raw, _ := json.Marshal(map[string]any{"action": "complete", "summary": "goal ok"})
				emit(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: "g1", ToolName: "goal_update"})
				emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "g1", ToolName: "goal_update", Args: raw})
				return llm.Usage{}, "tool_use", nil
			}
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	ac := newRunModeTestAgent(t, prov)
	if err := ac.StartGoal(harness.GoalConfig{Objective: "ship goal", MaxIterations: 3}, nil); err != nil {
		t.Fatalf("StartGoal: %v", err)
	}
	// While Goal is running, starting a Loop must be rejected.
	if err := ac.StartLoop(harness.LoopConfig{Prompt: "conflict", MaxIterations: 2}); err == nil {
		t.Fatal("expected mutual exclusion error when starting Loop during active Goal")
	}
	unlock()
	waitForCond(t, 5*time.Second, "goal completion", func() bool {
		snap := ac.Snapshot()
		return !snap.TurnActive && snap.Goal != nil && snap.Goal.Status == harness.GoalCompleted
	})
	if err := ac.StopGoal(); err != nil {
		t.Fatalf("StopGoal: %v", err)
	}
}

func TestAgentLoopManualTurnDeferralAndControls(t *testing.T) {
	manualStarted := make(chan struct{})
	releaseManual := make(chan struct{})
	var loopRuns atomic.Int32
	var manualRan atomic.Bool

	prov := &runModeTestProvider{
		handler: func(call int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			last := ""
			if len(req.Messages) > 0 {
				for _, p := range req.Messages[len(req.Messages)-1].Parts {
					last += p.Text
				}
			}
			if strings.Contains(last, "MANUAL_PING") {
				manualRan.Store(true)
				close(manualStarted)
				<-releaseManual
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "manual ok"})
				return llm.Usage{}, "end_turn", nil
			}
			loopRuns.Add(1)
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "loop ok"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	ac := newRunModeTestAgent(t, prov)
	// Start a continuous loop with a 150ms cooldown so it waits between runs.
	if err := ac.StartLoop(harness.LoopConfig{
		Prompt:        "periodic check",
		MaxIterations: 3,
		Cooldown:      150 * time.Millisecond,
	}); err != nil {
		t.Fatalf("StartLoop: %v", err)
	}
	waitForCond(t, 5*time.Second, "first loop run", func() bool {
		return loopRuns.Load() >= 1 && !ac.Snapshot().TurnActive
	})
	// Starting a Goal while Loop is active must be rejected.
	if err := ac.StartGoal(harness.GoalConfig{Objective: "nope"}, nil); err == nil {
		t.Fatal("expected mutual exclusion error when starting Goal during active Loop")
	}
	// Send a manual turn during the cooldown window.
	if err := ac.Send("MANUAL_PING", nil); err != nil {
		t.Fatalf("Send manual while loop waiting: %v", err)
	}
	<-manualStarted
	// Trigger loop now while manual turn holds the session: it must defer cleanly.
	if err := ac.TriggerLoopNow(); err != nil {
		t.Fatalf("TriggerLoopNow: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	close(releaseManual)

	waitForCond(t, 5*time.Second, "loop completion after manual turn", func() bool {
		s := ac.Snapshot()
		return s.Loop != nil && s.Loop.Status == harness.LoopCompleted && s.Loop.Iteration == 3
	})
	if !manualRan.Load() || loopRuns.Load() != 3 {
		t.Fatalf("unexpected counts: manualRan=%v loopRuns=%d", manualRan.Load(), loopRuns.Load())
	}
}

func TestAgentLoopPauseResumeStopAndClose(t *testing.T) {
	var runs atomic.Int32
	prov := &runModeTestProvider{
		handler: func(_ int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			runs.Add(1)
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "tick"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	ac := newRunModeTestAgent(t, prov)
	if err := ac.StartLoop(harness.LoopConfig{Prompt: "watch", MaxIterations: 10, Cooldown: 2 * time.Second}); err != nil {
		t.Fatal(err)
	}
	waitForCond(t, 5*time.Second, "initial run", func() bool { return runs.Load() == 1 && !ac.Snapshot().TurnActive })
	// ResumeLoop when not paused must fail so no stale resume token is left behind.
	if err := ac.ResumeLoop(); err == nil {
		t.Fatal("expected ResumeLoop to fail when loop is not paused")
	}
	if err := ac.PauseLoop(); err != nil {
		t.Fatal(err)
	}
	waitForCond(t, 2*time.Second, "loop paused", func() bool {
		s := ac.Snapshot()
		return s.Loop != nil && s.Loop.Status == harness.LoopPaused
	})
	if err := ac.TriggerLoopNow(); err != nil {
		t.Fatal(err)
	}
	waitForCond(t, 5*time.Second, "second run after TriggerLoopNow", func() bool { return runs.Load() == 2 })
	if err := ac.StopLoop(); err != nil {
		t.Fatal(err)
	}
	if s := ac.Snapshot(); s.Loop == nil || s.Loop.Status != harness.LoopCancelled {
		t.Fatalf("expected cancelled loop after StopLoop, got %+v", s.Loop)
	}
}

func TestAgentControllerCancelClearCloseWithPendingNativePermission(t *testing.T) {
	prov := &runModeTestProvider{
		handler: func(_ int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			raw, _ := json.Marshal(map[string]any{"command": "rm -rf build"})
			emit(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: "tc-perm", ToolName: "Bash"})
			emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "tc-perm", ToolName: "Bash", Args: raw})
			return llm.Usage{}, "tool_use", nil
		},
	}
	ac := newRunModeTestAgent(t, prov)
	_ = ac.SetMode("auto")

	triggerPendingPerm := func(prompt string) {
		t.Helper()
		if err := ac.Send(prompt, nil); err != nil {
			t.Fatalf("Send(%q): %v", prompt, err)
		}
		waitForCond(t, 5*time.Second, "pending permission for "+prompt, func() bool {
			return len(ac.Snapshot().Permissions) > 0
		})
	}

	// 1. Cancel() must not self-deadlock on a.mu while cancelling native permission broker.
	triggerPendingPerm("trigger cancel")
	doneCancel := make(chan struct{})
	go func() {
		ac.Cancel()
		close(doneCancel)
	}()
	select {
	case <-doneCancel:
	case <-time.After(3 * time.Second):
		t.Fatal("AgentController.Cancel() deadlocked with pending native permission")
	}
	waitForCond(t, 3*time.Second, "turn inactive after Cancel", func() bool {
		return !ac.Snapshot().TurnActive
	})

	// 2. Clear() after Cancel succeeds cleanly without blocking on stale permissions.
	if err := ac.Clear(); err != nil {
		t.Fatalf("Clear after Cancel: %v", err)
	}

	// 3. Close() with an actively pending native permission must return promptly
	//    via backend cancellation instead of hanging forever on nil respCh.
	triggerPendingPerm("trigger close")
	doneClose := make(chan struct{})
	go func() {
		ac.Close()
		close(doneClose)
	}()
	select {
	case <-doneClose:
	case <-time.After(3 * time.Second):
		t.Fatal("AgentController.Close() hung with pending native permission")
	}
}

func TestAgentLoopTurnStateMachineTracking(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unlock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unlock()

	prov := &runModeTestProvider{
		handler: func(_ int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "loop iteration reply"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	ac := newRunModeTestAgent(t, prov)
	if err := ac.StartLoop(harness.LoopConfig{Prompt: "audit codebase", MaxIterations: 1}); err != nil {
		t.Fatalf("StartLoop: %v", err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for loop turn start")
	}
	waitForCond(t, 3*time.Second, "TurnActive=true during runtime-driven loop turn", func() bool {
		return ac.Snapshot().TurnActive
	})
	// Concurrent Send must be rejected while the loop turn holds the session.
	if err := ac.Send("manual during loop", nil); err == nil {
		t.Fatal("expected Send to be rejected while runtime-driven loop turn is active")
	}
	unlock()
	waitForCond(t, 5*time.Second, "loop turn completion and finished assistant item", func() bool {
		s := ac.Snapshot()
		if s.TurnActive || s.Loop == nil || s.Loop.Status != harness.LoopCompleted {
			return false
		}
		hasUser, hasDoneAssistant := false, false
		for _, it := range s.Items {
			if it.Kind == ItemUser && strings.Contains(it.Text, "audit codebase") {
				hasUser = true
			}
			if it.Kind == ItemAssistant && strings.Contains(it.Text, "loop iteration reply") && it.Finished {
				hasDoneAssistant = true
			}
		}
		return hasUser && hasDoneAssistant
	})
}
