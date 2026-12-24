package core

import (
	"context"
	"strings"
	"testing"

	o "dodo/internal/orchestration"
)

func TestOrchestrationServicePolicies(t *testing.T) {
	t.Parallel()
	executed := false
	svc := &OrchestrationService{
		trustCheck: func(string) bool { return false },
		executeFunc: func(context.Context, o.Request) (o.Response, error) {
			executed = true
			return o.Response{RunID: "r1"}, nil
		},
	}

	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "workflow.run"}); err == nil || !strings.Contains(err.Error(), "trust project") {
		t.Fatalf("expected untrusted workflow refusal, got %v", err)
	}
	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "workflow.list", Dispatch: "d1"}); err == nil || !strings.Contains(err.Error(), "worker scheduling disabled") {
		t.Fatalf("expected worker scheduling refusal, got %v", err)
	}
	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "run.list"}); err != nil || !executed {
		t.Fatalf("run.list failed: err=%v executed=%v", err, executed)
	}
}
