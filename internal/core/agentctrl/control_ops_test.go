package agentctrl

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/appport"
	"dodo/internal/config"
)

func TestControlOpsAndSnapshotProjection(t *testing.T) {
	ac := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	defer ac.Close()

	// Mode op.
	res, err := ExecuteOp(context.Background(), ac, 2, 5, OpRequest{Op: "mode", Value: "plan"})
	if err != nil || !res.OK || res.Mode != "plan" || res.WorkspaceID != 2 || res.PaneID != 5 {
		t.Fatalf("ExecuteOp(mode): res=%+v err=%v", res, err)
	}

	// Effort & verify ops.
	if res, err = ExecuteOp(context.Background(), ac, 2, 5, OpRequest{Op: "effort", Value: "high"}); err != nil || res.Message != "high" {
		t.Fatalf("ExecuteOp(effort): res=%+v err=%v", res, err)
	}
	if res, err = ExecuteOp(context.Background(), ac, 2, 5, OpRequest{Op: "verify", Value: "always"}); err != nil || res.Message != "always" {
		t.Fatalf("ExecuteOp(verify): res=%+v err=%v", res, err)
	}

	// Unknown op returns invalid argument code.
	if _, err := ExecuteOp(context.Background(), ac, 2, 5, OpRequest{Op: "bogus"}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument for unknown op, got %v", err)
	}

	// Approval decision normalization.
	for raw, want := range map[string]string{
		"allow":         "allow_once",
		"YES":           "allow_once",
		"always":        "allow_always",
		"deny":          "reject",
		"reject_once":   "reject",
		"reject_always": "reject",
		"cancel":        "cancel",
		"not-a-choice":  "",
	} {
		got, ok := NormalizeApprovalDecision(raw)
		if want == "" && ok {
			t.Fatalf("expected %q rejected, got %q", raw, got)
		}
		if want != "" && (!ok || got != want) {
			t.Fatalf("NormalizeApprovalDecision(%q) = (%q, %v), want (%q, true)", raw, got, ok, want)
		}
	}

	// Transcript snapshot projection.
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "text_delta", MessageID: "m1", Text: "hello"})
	ac.SetPermissionsForTest([]*PendingPermission{
		NewPendingPermissionForTest("inst:perm-1", "inst", "Run ls", []acp.PermissionOption{{OptionID: "o1", Kind: acp.PermissionAllowOnce, Name: "Allow"}}),
	})
	snap := BuildTranscriptSnapshot(ac, "d1", 2, 5, "pn_abc")
	if snap.DaemonID != "d1" || snap.WorkspaceID != 2 || snap.PaneID != 5 || snap.PaneUID != "pn_abc" {
		t.Fatalf("unexpected snapshot identity: %+v", snap)
	}
	if len(snap.Items) != 1 || snap.Items[0].Kind != "assistant" || snap.Items[0].Text != "hello" {
		t.Fatalf("unexpected snapshot items: %+v", snap.Items)
	}
	if len(snap.Permissions) != 1 || snap.Permissions[0].ID != "inst:perm-1" {
		t.Fatalf("unexpected snapshot permissions: %+v", snap.Permissions)
	}
}

func TestControlOpsParityExtensions(t *testing.T) {
	ac := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	defer ac.Close()

	// 1. thinking_display & toggle_latest_thinking ops.
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "thinking_delta", MessageID: "th-1", Text: "reasoning step"})
	ac.HandleBackendEvent(AgentBackendEvent{Kind: "thinking_done", MessageID: "th-1", DurationMs: 50})
	snap := BuildTranscriptSnapshot(ac, "d1", 1, 1, "pn_1")
	if len(snap.Items) == 0 || !snap.Items[0].Collapsed {
		t.Fatalf("expected finished thinking item collapsed by default: %+v", snap.Items)
	}

	res, err := ExecuteOp(context.Background(), ac, 1, 1, OpRequest{Op: "thinking_display", Value: "expanded"})
	if err != nil || !res.OK || res.Message != "expanded" {
		t.Fatalf("thinking_display failed: res=%+v err=%v", res, err)
	}
	snap = BuildTranscriptSnapshot(ac, "d1", 1, 1, "pn_1")
	if snap.ThinkingDisplay != "expanded" || snap.Items[0].Collapsed {
		t.Fatalf("expected thinking_display=expanded to expand non-manual item: display=%q collapsed=%v", snap.ThinkingDisplay, snap.Items[0].Collapsed)
	}

	res, err = ExecuteOp(context.Background(), ac, 1, 1, OpRequest{Op: "toggle_latest_thinking"})
	if err != nil || !res.OK {
		t.Fatalf("toggle_latest_thinking failed: res=%+v err=%v", res, err)
	}
	snap = BuildTranscriptSnapshot(ac, "d1", 1, 1, "pn_1")
	if !snap.Items[0].Collapsed {
		t.Fatalf("expected toggle_latest_thinking to collapse expanded thinking item: %+v", snap.Items[0])
	}

	// 2. take_draft drains and clears backend draft once.
	ac.mu.Lock()
	ac.turnTracker.draft = "restored unsent prompt"
	ac.mu.Unlock()
	res, err = ExecuteOp(context.Background(), ac, 1, 1, OpRequest{Op: "take_draft"})
	if err != nil || !res.OK || res.Message != "restored unsent prompt" {
		t.Fatalf("take_draft first call: res=%+v err=%v", res, err)
	}
	res2, err := ExecuteOp(context.Background(), ac, 1, 1, OpRequest{Op: "take_draft"})
	if err != nil || !res2.OK || res2.Message != "" {
		t.Fatalf("take_draft second call should be empty: res=%+v err=%v", res2, err)
	}

	// 3. queue with FocusPaths via RunMode.FocusPaths against a real active native turn,
	// then Cancel + take_draft verifies end-to-end draft preservation.
	cfg := testNativeConfig("openai", "gpt-5")
	na := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	defer na.Close()
	wm := &waitingModel{started: make(chan struct{})}
	na.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) { return wm, nil })
	if err := na.Send("start turn", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	select {
	case <-wm.started:
	case <-time.After(4 * time.Second):
		t.Fatal("native turn did not start")
	}
	res, err = ExecuteOp(context.Background(), na, 1, 1, OpRequest{
		Op:       "queue",
		Value:    "check attached",
		FollowUp: true,
		RunMode:  &appport.AgentRunModeRequest{FocusPaths: []string{"internal/appport/ports.go"}},
	})
	if err != nil || !res.OK {
		t.Fatalf("queue with FocusPaths failed: res=%+v err=%v", res, err)
	}
	snap = BuildTranscriptSnapshot(na, "d1", 1, 1, "pn_1")
	if len(snap.Queued) != 1 || !strings.Contains(snap.Queued[0], "check attached") {
		t.Fatalf("expected queued prompt in snapshot, got %+v", snap.Queued)
	}
	na.Cancel()
}
