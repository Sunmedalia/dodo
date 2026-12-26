package agentctrl

import (
	"context"
	"testing"

	"dodo/internal/acp"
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
