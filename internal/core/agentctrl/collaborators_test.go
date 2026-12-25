package agentctrl

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

func TestNilAgentControllerGuardsRemainSafe(t *testing.T) {
	var nilAC *AgentController
	nilAC.SetAgentBackend(nil)
	nilAC.SetOnFullCompact(func() {})
	nilAC.SetGroupSessionHooks(func(string) {}, func() {})
	nilAC.SetOrchestrationTools(nil)
	nilAC.ConfigureToolScope(true, true, true)
	if nilAC.ConfigureGroupSession("ext", "focus", "5m") {
		t.Fatal("expected nil ConfigureGroupSession to return false")
	}
	if m, adm, dw := nilAC.ToolScope(); m || adm || dw {
		t.Fatalf("expected zero ToolScope on nil receiver, got (%v,%v,%v)", m, adm, dw)
	}
	if env := nilAC.MuxEnv(); env != nil {
		t.Fatalf("expected nil MuxEnv, got %v", env)
	}
	if rev := nilAC.Revision(); rev != 0 {
		t.Fatalf("expected Revision=0, got %d", rev)
	}
	if caps := nilAC.BackendCapabilities(); caps.Kind != "" || caps.Name != "" {
		t.Fatalf("expected empty BackendCapabilities, got %+v", caps)
	}
	if inst := nilAC.InstanceID(); inst != "" {
		t.Fatalf("expected empty InstanceID, got %q", inst)
	}
	if _, ok := nilAC.LookupResolvedPermission("p1"); ok {
		t.Fatal("expected LookupResolvedPermission=false on nil receiver")
	}
	if exists, err := nilAC.SessionExists("s1"); exists || err != nil {
		t.Fatalf("expected SessionExists=(false,nil), got (%v,%v)", exists, err)
	}
	if p, c, w, est := nilAC.PromptTelemetry(); p != 0 || c != 0 || w != 0 || est {
		t.Fatalf("expected zero PromptTelemetry, got (%d,%d,%d,%v)", p, c, w, est)
	}
	if act := nilAC.LiveTurnActivity(); act.Active || act.State != "" {
		t.Fatalf("expected zero LiveTurnActivity, got %+v", act)
	}
	if sid := nilAC.SessionID(); sid != "" {
		t.Fatalf("expected empty SessionID, got %q", sid)
	}
	if att := nilAC.AttentionSummary(); att.State != "" || att.PermissionCount != 0 {
		t.Fatalf("expected zero AttentionSummary, got %+v", att)
	}
}

func TestTranscriptStoreDeltasDiffsAndCollapseToggles(t *testing.T) {
	ac := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	defer ac.Close()

	// Thinking & assistant streaming deltas + tool diff annotation.
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "thinking_start", MessageID: "m1"})
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "thinking_delta", MessageID: "m1", Text: "plan step "})
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "thinking_delta", MessageID: "m1", Text: "one"})
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "thinking_done", MessageID: "m1", DurationMs: 55})
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "text_delta", MessageID: "m1", Text: "hello "})
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "text_delta", MessageID: "m1", Text: "world"})
	ac.HandleBackendEvent(AgentBackendEvent{
		Kind:       "tool_start",
		TurnID:     "t1",
		MessageID:  "m1",
		ToolCallID: "tc1",
		ToolName:   "Edit",
		RawInput:   json.RawMessage(`{"file_path":"a.go"}`),
	})
	ac.HandleBackendEvent(AgentBackendEvent{
		Kind:       "tool_done",
		TurnID:     "t1",
		MessageID:  "m1",
		ToolCallID: "tc1",
		ToolName:   "Edit",
		Diffs: []agentport.FileDiff{
			{Path: "a.go", OldExists: true, OldText: "old\n", NewText: "new\n", Added: 1, Removed: 1},
		},
	})

	snap := ac.Snapshot()
	if len(snap.Items) != 3 {
		t.Fatalf("expected 3 items (thinking, assistant, tool), got %d: %+v", len(snap.Items), snap.Items)
	}
	if snap.Items[0].Text != "plan step one" || !snap.Items[0].Collapsed {
		t.Fatalf("unexpected thinking item: %+v", snap.Items[0])
	}
	if snap.Items[1].Text != "hello world" {
		t.Fatalf("unexpected assistant item: %+v", snap.Items[1])
	}
	if !snap.Items[2].IsDiff || !strings.Contains(snap.Items[2].Detail, "+new") {
		t.Fatalf("expected diff preview on tool item, got %+v", snap.Items[2])
	}

	// ToggleLatestThinking expands the collapsed thinking block.
	if !ac.ToggleLatestThinking() {
		t.Fatal("expected ToggleLatestThinking to toggle thinking block")
	}
	if ac.Snapshot().Items[0].Collapsed {
		t.Fatal("expected thinking block expanded after ToggleLatestThinking")
	}

	// ToggleAllThinking collapses it back.
	expanded, count := ac.ToggleAllThinking()
	if expanded || count != 1 {
		t.Fatalf("ToggleAllThinking = (%v, %d), want (false, 1)", expanded, count)
	}
	if !ac.Snapshot().Items[0].Collapsed {
		t.Fatal("expected thinking block collapsed after ToggleAllThinking")
	}

	// SetThinkingDisplay updates policy and rejects invalid values.
	if err := ac.SetThinkingDisplay("invalid-mode"); err == nil {
		t.Fatal("expected error for invalid thinking display")
	}
	if err := ac.SetThinkingDisplay(config.ThinkingDisplayExpanded); err != nil {
		t.Fatalf("SetThinkingDisplay(expanded): %v", err)
	}
	if got := ac.Snapshot().ThinkingDisplay; got != config.ThinkingDisplayExpanded {
		t.Fatalf("ThinkingDisplay = %q, want expanded", got)
	}
}

func TestPermissionBrokerDedupInstanceScopingAndReset(t *testing.T) {
	ac := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	defer ac.Close()

	origInst := ac.InstanceID()
	if origInst == "" {
		t.Fatal("expected non-empty InstanceID")
	}

	// Invalid decision rejected cleanly.
	if res := ac.ResolvePermissionWithResult("p1", "bogus", "tui"); res.Applied || res.Reason != "invalid_decision" {
		t.Fatalf("unexpected invalid_decision result: %+v", res)
	}
	// Stale instance ID rejected cleanly.
	if res := ac.ResolvePermissionWithResult("cinst_other:perm-1", "allow_once", "tui"); res.Applied || res.Reason != "instance_mismatch" {
		t.Fatalf("unexpected instance_mismatch result: %+v", res)
	}

	done := make(chan acp.RequestPermissionResult, 1)
	go func() {
		res, _ := ac.RequestPermission(context.Background(), acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{Title: "Write file", Kind: "write"},
			Options:  []acp.PermissionOption{{OptionID: "once", Kind: acp.PermissionAllowOnce}},
		})
		done <- res
	}()

	var permID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if perms := ac.Snapshot().Permissions; len(perms) == 1 {
			permID = perms[0].ID
			break
		}
		time.Sleep(time.Millisecond)
	}
	if permID == "" {
		t.Fatal("timed out waiting for pending permission")
	}

	// allow_always not offered -> rejected without consuming permission.
	if res := ac.ResolvePermissionWithResult(permID, "allow_always", "tui"); res.Applied || res.Reason != "allow_always_not_permitted" {
		t.Fatalf("expected allow_always_not_permitted, got %+v", res)
	}
	// First valid resolution applies and records audit entry.
	first := ac.ResolvePermissionWithResult(permID, "allow_once", "alice")
	if !first.Applied || first.ResolvedBy != "alice" || first.Decision != "allow_once" {
		t.Fatalf("unexpected first resolve: %+v", first)
	}
	<-done

	// Second resolution for same permID deduplicates cleanly.
	dup := ac.ResolvePermissionWithResult(permID, "reject", "bob")
	if dup.Applied || !dup.AlreadyResolved || dup.ResolvedBy != "alice" || dup.Decision != "allow_once" {
		t.Fatalf("unexpected duplicate resolve: %+v", dup)
	}
	if looked, ok := ac.LookupResolvedPermission(permID); !ok || looked.ResolvedBy != "alice" {
		t.Fatalf("LookupResolvedPermission = (%+v, %v), want alice", looked, ok)
	}

	// Clear rotates InstanceID and clears resolved history.
	if err := ac.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if ac.InstanceID() == origInst {
		t.Fatal("expected Clear to rotate InstanceID")
	}
	if _, ok := ac.LookupResolvedPermission(permID); ok {
		t.Fatal("expected Clear to clear resolvedPerms")
	}
}

func TestTurnTrackerAndSessionConfigCollaborators(t *testing.T) {
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-6")
	ac := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer ac.Close()

	// Usage accounting (incremental + absolute) and turn status transitions.
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "usage", InputTokens: 100, OutputTokens: 50, CostUSD: 0.01})
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "usage", InputTokens: 25, OutputTokens: 10, CostUSD: 0.005})
	snap := ac.Snapshot()
	if snap.InputTokens != 125 || snap.OutputTokens != 60 || snap.CostUSD < 0.0149 {
		t.Fatalf("unexpected incremental usage: in=%d out=%d cost=%f", snap.InputTokens, snap.OutputTokens, snap.CostUSD)
	}

	ac.HandleBackendEvent(AgentBackendEvent{
		Kind:                  "usage",
		AbsoluteUsage:         true,
		InputTokens:           400,
		OutputTokens:          200,
		CacheReadTokens:       300,
		CacheWriteTokens:      50,
		LastPromptTokens:      700,
		LastCacheReadTokens:   300,
		ContextWindow:         200000,
		ContextWindowExplicit: true,
		CostUSD:               0.05,
		OutputTokensPerSecond: 33.5,
	})
	p, cached, win, est := ac.PromptTelemetry()
	if p != 700 || cached != 300 || win != 200000 || est {
		t.Fatalf("PromptTelemetry = (%d,%d,%d,%v), want (700,300,200000,false)", p, cached, win, est)
	}

	// Session config controls: mode, verify, effort, tool scope, mux env.
	if err := ac.SetAutoVerify("always"); err != nil || ac.AutoVerify() != "always" {
		t.Fatalf("SetAutoVerify failed: got=%q err=%v", ac.AutoVerify(), err)
	}
	if err := ac.SetReasoningEffort("high"); err != nil || ac.Snapshot().ReasoningEffort != "high" {
		t.Fatalf("SetReasoningEffort failed: got=%q err=%v", ac.Snapshot().ReasoningEffort, err)
	}
	ac.ConfigureToolScope(true, true, false)
	if m, adm, dw := ac.ToolScope(); !m || !adm || dw {
		t.Fatalf("unexpected ToolScope: (%v,%v,%v)", m, adm, dw)
	}
	ac.SetMuxHooks([]string{"DODO_DISPATCH_ID=disp_1"}, nil)
	if _, _, dw := ac.ToolScope(); !dw {
		t.Fatal("expected DODO_DISPATCH_ID in SetMuxHooks to enable toolScopeDispatchedWorker")
	}
	if env := ac.MuxEnv(); len(env) != 1 || env[0] != "DODO_DISPATCH_ID=disp_1" {
		t.Fatalf("unexpected MuxEnv: %v", env)
	}

	// Queued draft recovery helper under lock.
	ac.mu.Lock()
	ac.turnTracker.drainClearedQueuesLocked(
		[]contract.QueuedInput{{Text: "first"}},
		[]contract.QueuedInput{{Text: "second"}},
	)
	ac.mu.Unlock()
	if got := ac.TakeDraft(); got != "first\nsecond" {
		t.Fatalf("TakeDraft = %q, want %q", got, "first\nsecond")
	}
	if got := ac.TakeDraft(); got != "" {
		t.Fatalf("second TakeDraft = %q, want empty", got)
	}
}

func TestCollaboratorsConcurrentRaceSafety(t *testing.T) {
	cfg := testNativeConfig("openai", "gpt-5")
	ac := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer ac.Close()

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Concurrent snapshot/query readers.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = ac.Snapshot()
					_ = ac.Summary()
					_ = ac.KeyState()
					_ = ac.AttentionSummary()
					_ = ac.LiveTurnActivity()
					_, _, _, _ = ac.PromptTelemetry()
					_ = ac.Revision()
				}
			}
		}()
	}

	// Concurrent event/transcript/config/permission mutations.
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			ac.HandleBackendEvent(AgentBackendEvent{Kind: "text_delta", MessageID: "m", Text: fmt.Sprintf("tok%d ", i)})
			ac.HandleBackendEvent(AgentBackendEvent{Kind: "usage", InputTokens: 1, OutputTokens: 1})
			if i%5 == 0 {
				ac.ToggleLatestThinking()
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_ = ac.SetReasoningEffort("medium")
			_, _ = ac.CycleMode()
			ac.UpdateConfig(cfg)
		}
	}()

	time.Sleep(80 * time.Millisecond)
	close(stop)
	wg.Wait()
}
