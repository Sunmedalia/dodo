package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type goalLoopProvider struct {
	mu      sync.Mutex
	calls   int
	reqs    []llm.StreamRequest
	handler func(call int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error)
}

func (p *goalLoopProvider) ID() string   { return "goal-loop-mock" }
func (p *goalLoopProvider) Kind() string { return "anthropic" }
func (p *goalLoopProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsPromptCache: true, SupportsThinking: true, SupportsTools: true}
}

func (p *goalLoopProvider) Stream(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	p.calls++
	idx := p.calls
	p.reqs = append(p.reqs, req)
	fn := p.handler
	p.mu.Unlock()
	return fn(idx, req, emit)
}

func emitToolCall(emit func(llm.StreamEvent), id, name string, args any) {
	raw, _ := json.Marshal(args)
	emit(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: id, ToolName: name})
	emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: id, ToolName: name, Args: raw})
}

func newGoalTestSession(t *testing.T, prov llm.Provider, sessionID string) *Session {
	t.Helper()
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	if err := os.MkdirAll(ws, 0755); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)
	sess, err := NewSession(Options{
		AgentName:     config.NativeAgentID,
		WorkspaceKey:  ws,
		SessionID:     sessionID,
		SessionDir:    filepath.Join(dir, "sessions"),
		CheckpointDir: filepath.Join(dir, "checkpoints"),
		ScratchDir:    filepath.Join(dir, "scratch"),
		Config:        config.NativeAgentConfig{DefaultMode: "auto"},
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "mock-model",
		Host:          host,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Cleanup(sess.Close)
	return sess
}

func TestParseGoalCommand(t *testing.T) {
	cmd, err := ParseGoalCommand(`--max 8 --verify "go test ./internal/group/..." --timeout 20m --budget 2.5 --audit Implement goal mode`, 10)
	if err != nil {
		t.Fatalf("ParseGoalCommand: %v", err)
	}
	if cmd.Action != "start" || cmd.Config.MaxIterations != 8 || cmd.Config.VerifyCmd != "go test ./internal/group/..." || !cmd.Config.VerifySubagent || cmd.Config.MaxCostUSD != 2.5 || cmd.Config.Objective != "Implement goal mode" {
		t.Fatalf("unexpected cmd: %+v", cmd)
	}
	if c, err := ParseGoalCommand("resume --max 4", 10); err != nil || c.Action != "resume" || c.ExtraIters != 4 {
		t.Fatalf("resume parse failed: %+v err=%v", c, err)
	}
	for _, sub := range []string{"status", "pause", "stop"} {
		if c, err := ParseGoalCommand(sub, 10); err != nil || c.Action != sub {
			t.Fatalf("sub %s parse failed: %+v err=%v", sub, c, err)
		}
	}
	if _, err := ParseGoalCommand("--max 999 too many", 10); err == nil {
		t.Fatal("expected error for --max > limit")
	}
	if _, err := ParseGoalCommand("--verify 'unterminated", 10); err == nil {
		t.Fatal("expected error for unterminated quote")
	}
}

func TestGoalAutoContinueAndCompletionGates(t *testing.T) {
	prov := &goalLoopProvider{
		handler: func(call int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			switch call {
			case 1:
				// Iter 1: declare criteria (pending) and stop without completing -> harness should auto-continue.
				emitToolCall(emit, "c1", "goal_update", map[string]any{
					"action": "set_criteria",
					"criteria": []map[string]any{
						{"id": "t1", "text": "Verify output passes", "status": "pending"},
					},
				})
				return llm.Usage{InputTokens: 10, OutputTokens: 5}, "tool_use", nil
			case 2:
				// Try premature complete while criterion is still pending -> must be rejected.
				emitToolCall(emit, "c2", "goal_update", map[string]any{
					"action":  "complete",
					"summary": "Premature claim",
				})
				return llm.Usage{InputTokens: 10, OutputTokens: 5}, "tool_use", nil
			case 3:
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Working on it..."})
				return llm.Usage{InputTokens: 10, OutputTokens: 5}, "end_turn", nil
			case 4:
				// Iter 2: mark verified, then complete -> passes VerifyCmd ("exit 0") gate.
				emitToolCall(emit, "c3", "goal_update", map[string]any{
					"action": "set_criteria",
					"criteria": []map[string]any{
						{"id": "t1", "text": "Verify output passes", "status": "verified", "evidence": "ok"},
					},
				})
				return llm.Usage{InputTokens: 10, OutputTokens: 5}, "tool_use", nil
			case 5:
				emitToolCall(emit, "c4", "goal_update", map[string]any{
					"action":  "complete",
					"summary": "All criteria verified",
				})
				return llm.Usage{InputTokens: 10, OutputTokens: 5}, "tool_use", nil
			default:
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Done."})
				return llm.Usage{InputTokens: 10, OutputTokens: 5}, "end_turn", nil
			}
		},
	}
	sess := newGoalTestSession(t, prov, "goal-gates")
	state, err := sess.RunGoal(context.Background(), GoalConfig{
		Objective:     "Finish feature",
		VerifyCmd:     "echo ok",
		MaxIterations: 5,
	}, nil)
	if err != nil {
		t.Fatalf("RunGoal: %v", err)
	}
	if state.Status != GoalCompleted || state.Iteration != 2 || state.Summary != "All criteria verified" {
		t.Fatalf("unexpected final goal state: %+v", state)
	}
	// Verify prompt cache invariance: Sections 0..2 ALL remain byte-identical across iterations,
	// while <active_goal updates arrive via appended <runtime_state_update> messages.
	prov.mu.Lock()
	defer prov.mu.Unlock()
	if len(prov.reqs) < 4 {
		t.Fatalf("expected >=4 LLM calls, got %d", len(prov.reqs))
	}
	s0, s1 := prov.reqs[0].SystemSections, prov.reqs[3].SystemSections
	if len(s0) != len(s1) || len(s0) < 3 || s0[0] != s1[0] || s0[1] != s1[1] || s0[2] != s1[2] {
		t.Fatalf("Goal iteration mutated system prompt sections:\niter1=%+v\niter2=%+v", s0, s1)
	}
	if strings.Contains(s1[2].Text, "<active_goal") {
		t.Fatalf("expected <active_goal NOT in SystemSections[2], got: %s", s1[2].Text)
	}
	hasRuntimeGoalUpdate := func(msgs []llm.Message, iterFrag string) bool {
		for _, m := range msgs {
			for _, p := range m.Parts {
				if strings.Contains(p.Text, "<runtime_state_update>") &&
					strings.Contains(p.Text, "<active_goal") &&
					strings.Contains(p.Text, iterFrag) {
					return true
				}
			}
		}
		return false
	}
	if !hasRuntimeGoalUpdate(prov.reqs[0].Messages, `iteration="1/5"`) {
		t.Fatalf("expected iteration 1 <runtime_state_update> with <active_goal in reqs[0]")
	}
	if !hasRuntimeGoalUpdate(prov.reqs[3].Messages, `iteration="2/5"`) {
		t.Fatalf("expected iteration 2 <runtime_state_update> with <active_goal in reqs[3]")
	}
	// Confirm premature complete in call 2 was rejected with unmet criterion error.
	lastMsg := prov.reqs[2].Messages[len(prov.reqs[2].Messages)-1]
	if lastMsg.Role != llm.RoleTool || !lastMsg.Parts[0].IsError || !strings.Contains(lastMsg.Parts[0].Text, "unmet acceptance criteria") {
		t.Fatalf("expected unmet criteria rejection in tool result, got: %+v", lastMsg)
	}
}

func TestGoalVerifyCmdRejectsFailure(t *testing.T) {
	prov := &goalLoopProvider{
		handler: func(call int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			if call == 1 {
				emitToolCall(emit, "c1", "goal_update", map[string]any{"action": "complete", "summary": "try 1"})
				return llm.Usage{}, "tool_use", nil
			}
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Cannot pass yet"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	sess := newGoalTestSession(t, prov, "goal-verify-fail")
	state, err := sess.RunGoal(context.Background(), GoalConfig{
		Objective:     "Make check pass",
		VerifyCmd:     "ls __does_not_exist_goal_check__",
		MaxIterations: 1,
	}, nil)
	if err != nil {
		t.Fatalf("RunGoal: %v", err)
	}
	if state.Status != GoalPaused {
		t.Fatalf("expected GoalPaused after verify failure and max iters, got %+v", state)
	}
	prov.mu.Lock()
	resMsg := prov.reqs[1].Messages[len(prov.reqs[1].Messages)-1]
	prov.mu.Unlock()
	if !resMsg.Parts[0].IsError || !strings.Contains(resMsg.Parts[0].Text, "failed") {
		t.Fatalf("expected verify failure rejection, got %+v", resMsg)
	}
}

func TestGoalNoProgressPauseAndBlockResumePersistence(t *testing.T) {
	prov := &goalLoopProvider{
		handler: func(call int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "still thinking"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	sess := newGoalTestSession(t, prov, "goal-stall")
	st, err := sess.RunGoal(context.Background(), GoalConfig{Objective: "Stall test", MaxIterations: 10}, nil)
	if err != nil {
		t.Fatalf("RunGoal: %v", err)
	}
	if st.Status != GoalPaused || st.NoProgressCount != maxGoalNoProgressIters {
		t.Fatalf("expected stall pause after %d iters, got %+v", maxGoalNoProgressIters, st)
	}

	// Block + Resume + Reload normalization (running -> paused).
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	sessDir := filepath.Join(dir, "sessions")
	cpDir := filepath.Join(dir, "checkpoints")
	host := agent.NewLocalHostEnv(ws, false, true)
	p2 := &goalLoopProvider{
		handler: func(call int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			switch call {
			case 1:
				emitToolCall(emit, "b1", "goal_update", map[string]any{"action": "block", "reason": "need token", "question": "which env?"})
				return llm.Usage{}, "tool_use", nil
			case 2:
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "waiting for token"})
				return llm.Usage{}, "end_turn", nil
			case 3:
				emitToolCall(emit, "d1", "goal_update", map[string]any{"action": "complete", "summary": "resolved"})
				return llm.Usage{}, "tool_use", nil
			default:
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "all done"})
				return llm.Usage{}, "end_turn", nil
			}
		},
	}
	s2, err := NewSession(Options{
		WorkspaceKey: ws, SessionID: "persist-1", SessionDir: sessDir, CheckpointDir: cpDir,
		Config: config.NativeAgentConfig{DefaultMode: "auto"}, ProviderID: "mock", Provider: p2, Model: "mock", Host: host,
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := s2.RunGoal(context.Background(), GoalConfig{Objective: "Auth setup", MaxIterations: 5}, nil)
	if err != nil || blocked.Status != GoalBlocked || blocked.BlockerReason != "need token" {
		t.Fatalf("expected GoalBlocked, got %+v err=%v", blocked, err)
	}
	// Simulate crash while running by persisting GoalRunning directly.
	crashState := blocked
	crashState.Status = GoalRunning
	s2.persistGoalState(&crashState)
	s2.Close()

	reloaded, err := NewSession(Options{
		WorkspaceKey: ws, SessionID: "persist-1", SessionDir: sessDir, CheckpointDir: cpDir,
		Config: config.NativeAgentConfig{DefaultMode: "auto"}, ProviderID: "mock", Provider: p2, Model: "mock", Host: host,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Close()
	if got := reloaded.GoalState(); got == nil || got.Status != GoalPaused {
		t.Fatalf("expected reloaded running goal normalized to paused, got %+v", got)
	}
	resumed, err := reloaded.ResumeGoal(context.Background(), 3)
	if err != nil || resumed.Status != GoalCompleted {
		t.Fatalf("expected resumed goal to complete, got %+v err=%v", resumed, err)
	}
}

func TestGoalAuditSubagentRejectionCap(t *testing.T) {
	prov := &goalLoopProvider{
		handler: func(call int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			// Detect subagent call by system prompt or lack of goal_update tool.
			hasGoalTool := false
			for _, tl := range req.Tools {
				if tl.Name == "goal_update" {
					hasGoalTool = true
					break
				}
			}
			if !hasGoalTool {
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "VERDICT: FAIL - missing edge case"})
				return llm.Usage{}, "end_turn", nil
			}
			if call <= 5 {
				emitToolCall(emit, "c", "goal_update", map[string]any{"action": "complete", "summary": "attempt"})
				return llm.Usage{}, "tool_use", nil
			}
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "completed"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	sess := newGoalTestSession(t, prov, "goal-audit")
	st, err := sess.RunGoal(context.Background(), GoalConfig{
		Objective:      "Audit test",
		MaxIterations:  5,
		VerifySubagent: true,
	}, nil)
	if err != nil && !errors.Is(err, nil) {
		t.Fatalf("unexpected err: %v", err)
	}
	if st.Status != GoalBlocked || st.AuditRejections != maxGoalAuditRejections || !strings.Contains(st.BlockerReason, "human review required") {
		t.Fatalf("expected GoalBlocked after %d audit rejections, got %+v", maxGoalAuditRejections, st)
	}
}

func TestGoalVerifyCmdRejectedInPlanMode(t *testing.T) {
	prov := &goalLoopProvider{
		handler: func(call int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			if call == 1 {
				emitToolCall(emit, "c1", "goal_update", map[string]any{"action": "complete", "summary": "done in plan"})
				return llm.Usage{}, "tool_use", nil
			}
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "cannot verify in plan mode"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	dir := t.TempDir()
	ws := filepath.Join(dir, "ws")
	_ = os.MkdirAll(ws, 0755)
	host := agent.NewLocalHostEnv(ws, false, true)
	sess, err := NewSession(Options{
		WorkspaceKey:  ws,
		SessionID:     "goal-plan-verify",
		SessionDir:    filepath.Join(dir, "sessions"),
		CheckpointDir: filepath.Join(dir, "checkpoints"),
		Config:        config.NativeAgentConfig{DefaultMode: "plan"},
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "mock",
		Host:          host,
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := sess.RunGoal(context.Background(), GoalConfig{
		Objective:     "Must run verify",
		VerifyCmd:     "echo ok",
		MaxIterations: 1,
	}, nil)
	if err != nil {
		t.Fatalf("RunGoal: %v", err)
	}
	if st.Status == GoalCompleted {
		t.Fatalf("expected VerifyCmd in plan mode to reject completion, got %+v", st)
	}
	prov.mu.Lock()
	resMsg := prov.reqs[1].Messages[len(prov.reqs[1].Messages)-1]
	prov.mu.Unlock()
	if !resMsg.Parts[0].IsError || !strings.Contains(resMsg.Parts[0].Text, "read-only/plan mode") {
		t.Fatalf("expected plan-mode verify rejection, got %+v", resMsg)
	}
}
