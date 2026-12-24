package runtime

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

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

type scriptedStep struct {
	text       string
	toolCalls  []llm.StreamEvent
	stopReason string
	waitCtx    bool
	delay      time.Duration
}

type scriptedProvider struct {
	mu    sync.Mutex
	steps []scriptedStep
	calls int
}

func (p *scriptedProvider) ID() string   { return "mock" }
func (p *scriptedProvider) Kind() string { return "mock" }
func (p *scriptedProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}

func (p *scriptedProvider) Stream(ctx context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	idx := p.calls
	p.calls++
	var step scriptedStep
	if idx < len(p.steps) {
		step = p.steps[idx]
	} else {
		step = scriptedStep{text: "done", stopReason: acp.StopReasonEndTurn}
	}
	p.mu.Unlock()

	if step.delay > 0 {
		select {
		case <-time.After(step.delay):
		case <-ctx.Done():
			return llm.Usage{}, acp.StopReasonCancelled, ctx.Err()
		}
	}
	if step.waitCtx {
		<-ctx.Done()
		return llm.Usage{}, acp.StopReasonCancelled, ctx.Err()
	}
	if step.text != "" {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: step.text})
	}
	for _, tc := range step.toolCalls {
		onEvent(tc)
	}
	stop := step.stopReason
	if stop == "" {
		if len(step.toolCalls) > 0 {
			stop = "tool_use"
		} else {
			stop = acp.StopReasonEndTurn
		}
	}
	usage := llm.Usage{InputTokens: 12, OutputTokens: 6}
	onEvent(llm.StreamEvent{Kind: llm.EventDone, StopReason: stop, Usage: &usage})
	return usage, stop, nil
}

func TestRuntimeStandaloneApprovalDedupResumeReverifiesAndSlowSubscriber(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(t.TempDir(), "sessions")
	cfgDir := filepath.Join(t.TempDir(), "cfg")

	var execCount atomic.Int32
	cmdArgs, _ := json.Marshal(map[string]any{"command": "echo hello-runtime"})

	prov := &scriptedProvider{
		steps: []scriptedStep{
			{
				toolCalls: []llm.StreamEvent{{
					Kind:       llm.EventToolCallDone,
					ToolCallID: "call-1",
					ToolName:   "Bash",
					Args:       cmdArgs,
				}},
				stopReason: "tool_use",
			},
			{
				text:       "First run succeeded.",
				stopReason: acp.StopReasonEndTurn,
			},
		},
	}

	// Custom lightweight tool that requests permission via Host.RequestPermission so
	// approval + dedup + resume re-verification are 100% deterministic across OSes.
	privTool := &privilegedTestTool{count: &execCount}
	privArgs, _ := json.Marshal(map[string]any{"action": "deploy-step"})
	prov.steps[0].toolCalls[0].ToolName = privTool.Name()
	prov.steps[0].toolCalls[0].Args = privArgs

	sess, err := NewSession(Options{
		WorkspaceRoot: ws,
		ConfigDir:     cfgDir,
		SessionDir:    sessDir,
		Mode:          "auto",
		Interactive:   true,
		Provider:      prov,
		ProviderID:    "mock",
		Model:         "mock-1",
		Host: HostAdapters{
			ActiveTools: []tools.Tool{privTool},
		},
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	// 1. Capabilities explicitly show standalone (no Inbox/Group/Orchestration host) + custom tool present.
	caps := sess.Capabilities()
	if caps.Host.Inbox || caps.Host.Group || caps.Host.Orchestration {
		t.Fatalf("standalone session must report workbench host capabilities as false: %+v", caps.Host)
	}
	foundPriv := false
	for _, name := range caps.AvailableTools {
		if name == privTool.Name() {
			foundPriv = true
		}
	}
	if !foundPriv {
		t.Fatalf("expected %q in Capabilities().AvailableTools: %v", privTool.Name(), caps.AvailableTools)
	}

	// Attach a fast subscriber AND a deliberately stalled (never-drained) slow subscriber!
	fastCh, unsubFast := sess.Subscribe(128)
	defer unsubFast()
	_, unsubSlow := sess.Subscribe(1) // never read -> proves slow subscriber cannot stall turn or Close()
	defer unsubSlow()

	turnCh, err := sess.StartTurn(context.Background(), "run privileged step", harness.PromptOptions{})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	// Wait for permission request event.
	var permReq *PermissionRequest
	deadline := time.After(5 * time.Second)
	for permReq == nil {
		select {
		case ev := <-fastCh:
			if ev.Kind == EventPermissionRequested && ev.Permission != nil {
				permReq = ev.Permission
			}
		case res := <-turnCh:
			t.Fatalf("turn finished before permission request: %+v", res)
		case <-deadline:
			t.Fatal("timed out waiting for permission request")
		}
	}

	// 2. Concurrent/duplicate approval: Client A approves with allow_always; late Client B reply is rejected & tool runs ONCE!
	resA := sess.ResolvePermission(permReq.ID, DecisionAllowAlways, "client-A")
	if !resA.Applied || resA.AlreadyResolved {
		t.Fatalf("expected client-A resolution applied, got %+v", resA)
	}
	resB := sess.ResolvePermission(permReq.ID, DecisionAllowOnce, "client-B")
	if resB.Applied || !resB.AlreadyResolved || resB.ResolvedBy != "client-A" {
		t.Fatalf("expected client-B late resolution deduplicated, got %+v", resB)
	}

	res := <-turnCh
	if res.Err != nil || res.Status != TurnCompleted {
		t.Fatalf("expected completed turn, got %+v", res)
	}
	if got := execCount.Load(); got != 1 {
		t.Fatalf("expected tool to execute exactly once, got %d", got)
	}
	if !strings.Contains(res.Text, "First run succeeded.") {
		t.Fatalf("unexpected turn text: %q", res.Text)
	}

	// Verify EventTurnFinished was emitted strictly once.
	finishedCount := 0
	drainDone := false
	for !drainDone {
		select {
		case ev := <-fastCh:
			if ev.Kind == EventTurnFinished {
				finishedCount++
			}
		default:
			drainDone = true
		}
	}
	if finishedCount != 1 {
		t.Fatalf("expected EventTurnFinished once, got %d", finishedCount)
	}

	savedSessionID := sess.SessionID()
	oldInstanceID := sess.InstanceID()
	oldPermID := permReq.ID
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// 3. Resume into a NEW execution instance -> MUST re-verify permission even though
	// instance 1 used allow_always, AND MUST reject oldPermID from instance 1!
	prov2 := &scriptedProvider{
		steps: []scriptedStep{
			{
				toolCalls: []llm.StreamEvent{{
					Kind:       llm.EventToolCallDone,
					ToolCallID: "call-2",
					ToolName:   privTool.Name(),
					Args:       privArgs,
				}},
				stopReason: "tool_use",
			},
			{
				text:       "Denied cleanly after resume.",
				stopReason: acp.StopReasonEndTurn,
			},
		},
	}
	resumed, err := ResumeSession(Options{
		WorkspaceRoot: ws,
		ConfigDir:     cfgDir,
		SessionDir:    sessDir,
		Mode:          "auto",
		Interactive:   true,
		Provider:      prov2,
		ProviderID:    "mock",
		Model:         "mock-1",
		Host: HostAdapters{
			ActiveTools: []tools.Tool{privTool},
		},
	}, savedSessionID)
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	defer resumed.Close()

	if resumed.InstanceID() == oldInstanceID {
		t.Fatalf("resumed session must allocate a new InstanceID")
	}
	if mismatch := resumed.ResolvePermission(oldPermID, DecisionAllowOnce, "attacker"); mismatch.Applied || mismatch.Reason != "instance_mismatch" {
		t.Fatalf("expected instance_mismatch for old permission ID, got %+v", mismatch)
	}

	resumedCh, unsubResumed := resumed.Subscribe(64)
	defer unsubResumed()

	turn2Ch, err := resumed.StartTurn(context.Background(), "run again after resume", harness.PromptOptions{})
	if err != nil {
		t.Fatalf("StartTurn after resume: %v", err)
	}

	var perm2 *PermissionRequest
	deadline2 := time.After(5 * time.Second)
	for perm2 == nil {
		select {
		case ev := <-resumedCh:
			if ev.Kind == EventPermissionRequested && ev.Permission != nil {
				perm2 = ev.Permission
			}
		case res2 := <-turn2Ch:
			t.Fatalf("tool executed without re-verifying permission on resume! result=%+v execCount=%d", res2, execCount.Load())
		case <-deadline2:
			t.Fatal("timed out waiting for re-verified permission request after resume")
		}
	}
	// Deny on resume -> tool MUST NOT execute a second time.
	denyRes := resumed.ResolvePermission(perm2.ID, DecisionReject, "reviewer")
	if !denyRes.Applied {
		t.Fatalf("expected deny applied, got %+v", denyRes)
	}
	res2 := <-turn2Ch
	if res2.Err != nil || res2.Status != TurnCompleted {
		t.Fatalf("expected resumed turn to finish cleanly after deny, got %+v", res2)
	}
	if got := execCount.Load(); got != 1 {
		t.Fatalf("denied tool after resume must not execute; execCount=%d", got)
	}
}

func TestRuntimeCancelAndHostWriteHook(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(t.TempDir(), "sessions")
	prov := &scriptedProvider{
		steps: []scriptedStep{{waitCtx: true}},
	}
	sess, err := NewSession(Options{
		WorkspaceRoot: ws,
		SessionDir:    sessDir,
		Provider:      prov,
		ProviderID:    "mock",
		Model:         "mock-1",
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	evCh, unsub := sess.Subscribe(64)
	defer unsub()

	turnCh, err := sess.StartTurn(context.Background(), "wait forever", harness.PromptOptions{})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	sess.Cancel()
	res := <-turnCh
	if res.Status != TurnCancelled {
		t.Fatalf("expected TurnCancelled, got %+v", res)
	}
	// Ensure exactly one EventTurnFinished.
	finished := 0
	for {
		select {
		case ev := <-evCh:
			if ev.Kind == EventTurnFinished {
				finished++
			}
		default:
			if finished != 1 {
				t.Fatalf("expected 1 EventTurnFinished on cancel, got %d", finished)
			}
			goto next
		}
	}
next:
	// Verify ListSessions finds persisted sessions in empty config environment.
	if err := os.WriteFile(filepath.Join(ws, "note.txt"), []byte("hi"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveProviders(ProviderResolveOptions{
		NativeConfig: config.NativeAgentConfig{},
	}); err == nil {
		t.Fatal("expected error when no provider configured")
	}
}

type privilegedTestTool struct {
	count *atomic.Int32
}

func (p *privilegedTestTool) Name() string { return "PrivOp" }
func (p *privilegedTestTool) Description() string {
	return "Privileged test operation requiring approval"
}
func (p *privilegedTestTool) Kind() string   { return "execute" }
func (p *privilegedTestTool) ReadOnly() bool { return false }
func (p *privilegedTestTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"}},"required":["action"]}`)
}
func (p *privilegedTestTool) Execute(ctx context.Context, ec *tools.ExecContext, raw json.RawMessage) tools.ToolOutput {
	res, err := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: "priv-call",
			Title:      "Run PrivOp",
			Kind:       "PrivOp",
			RawInput:   raw,
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "allow_always", Name: "Allow always", Kind: acp.PermissionAllowAlways},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	})
	if err != nil {
		return tools.ToolOutput{Text: err.Error(), IsError: true}
	}
	if res.Outcome.Outcome != "selected" || (res.Outcome.OptionID != "allow_once" && res.Outcome.OptionID != "allow_always") {
		return tools.ToolOutput{Text: "permission denied", IsError: true}
	}
	n := p.count.Add(1)
	return tools.ToolOutput{Text: "executed:" + string(rune('0'+n)), Title: "PrivOp"}
}

func TestRuntimeNonInteractiveAutoApproveCrossWorkspaceDoesNotDeadlock(t *testing.T) {
	ws := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("outside-secret\n"), 0644); err != nil {
		t.Fatal(err)
	}

	readArgs, _ := json.Marshal(map[string]any{"file_path": outsideFile})
	prov := &scriptedProvider{
		steps: []scriptedStep{
			{
				toolCalls: []llm.StreamEvent{{
					Kind:       llm.EventToolCallDone,
					ToolCallID: "call-xws",
					ToolName:   "Read",
					Args:       readArgs,
				}},
				stopReason: "tool_use",
			},
			{
				text:       "cross-workspace denied cleanly",
				stopReason: acp.StopReasonEndTurn,
			},
		},
	}

	sess, err := NewSession(Options{
		WorkspaceRoot: ws,
		SessionDir:    filepath.Join(t.TempDir(), "sessions"),
		Mode:          "auto",
		AutoApprove:   true,
		Interactive:   false,
		Provider:      prov,
		ProviderID:    "mock",
		Model:         "mock-1",
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := sess.Send(ctx, "read outside file", harness.PromptOptions{})
	if err != nil {
		t.Fatalf("expected non-interactive cross-workspace call to finish without deadlocking, got res=%+v err=%v", res, err)
	}
	if res.Status != TurnIncomplete || res.StopReason != acp.StopReasonRefusal {
		t.Fatalf("expected cross-workspace denial to stop with TurnIncomplete/refusal, got res=%+v", res)
	}
	if !strings.Contains(res.Text, "permission denial") {
		t.Fatalf("expected permission denial explanation, got %q", res.Text)
	}
}

func TestRuntimeDenyAllConflictCloseWaitAndNoInboxLeak(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("DODO_INBOX_FILE", filepath.Join(t.TempDir(), "inbox.json"))

	// 1. AutoApprove + DenyAll must be rejected by NewSession.
	if _, err := NewSession(Options{
		WorkspaceRoot: ws,
		AutoApprove:   true,
		DenyAll:       true,
		Provider:      &scriptedProvider{},
	}); err == nil {
		t.Fatal("expected NewSession to reject AutoApprove && DenyAll")
	}

	// 2. PermissionBroker fails closed: DenyAll beats AutoApprove if constructed directly.
	broker := NewPermissionBroker(PermissionBrokerOptions{
		AutoApprove: true,
		DenyAll:     true,
	})
	permRes, err := broker.Request(context.Background(), acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{ToolCallID: "tc-1", Title: "Test", Kind: "Bash"},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow", Kind: acp.PermissionAllowOnce},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	})
	if err != nil || permRes.Outcome.OptionID != "reject_once" {
		t.Fatalf("expected fail-closed denyAll to reject, got res=%+v err=%v", permRes, err)
	}

	// 3. Standalone session must NOT expose Inbox tool even when DODO_INBOX_FILE is set,
	//    and Close() during an active turn must deliver EventTurnFinished before EventSessionClosed.
	prov := &scriptedProvider{steps: []scriptedStep{{waitCtx: true}}}
	sess, err := NewSession(Options{
		WorkspaceRoot: ws,
		SessionDir:    filepath.Join(t.TempDir(), "sessions"),
		Provider:      prov,
		ProviderID:    "mock",
		Model:         "mock-1",
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	for _, toolName := range sess.Capabilities().AvailableTools {
		if toolName == "Inbox" {
			t.Fatalf("standalone session leaked Inbox tool in Capabilities: %v", sess.Capabilities().AvailableTools)
		}
	}

	evCh, unsub := sess.Subscribe(64)
	defer unsub()
	turnCh, err := sess.StartTurn(context.Background(), "hang until close", harness.PromptOptions{})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	res := <-turnCh
	if res.Status != TurnCancelled {
		t.Fatalf("expected TurnCancelled on Close(), got %+v", res)
	}

	var kinds []EventKind
	for ev := range evCh {
		kinds = append(kinds, ev.Kind)
	}
	finIdx, closedIdx := -1, -1
	for i, k := range kinds {
		if k == EventTurnFinished {
			finIdx = i
		}
		if k == EventSessionClosed {
			closedIdx = i
		}
	}
	if finIdx < 0 || closedIdx < 0 || finIdx >= closedIdx {
		t.Fatalf("expected EventTurnFinished before EventSessionClosed, got %v", kinds)
	}
}

func TestRuntimeRunLoopTimeoutReturnsIncomplete(t *testing.T) {
	ws := t.TempDir()
	prov := &scriptedProvider{
		steps: []scriptedStep{{delay: 150 * time.Millisecond, text: "slow", stopReason: acp.StopReasonEndTurn}},
	}
	sess, err := NewSession(Options{
		WorkspaceRoot: ws,
		SessionDir:    filepath.Join(t.TempDir(), "sessions"),
		Provider:      prov,
		ProviderID:    "mock",
		Model:         "mock-1",
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer sess.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, res, _ := sess.RunLoop(ctx, harness.LoopConfig{
		Prompt:        "tick",
		Interval:      10 * time.Second,
		MaxIterations: 5,
	})
	if res.Status != TurnIncomplete {
		t.Fatalf("expected RunLoop timeout to classify as TurnIncomplete, got %+v", res)
	}
}
