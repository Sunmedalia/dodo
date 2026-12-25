package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/core/orchsvc"
	"dodo/internal/daemon"
	o "dodo/internal/orchestration"
)

func TestOrchestrationServiceAdapterPoliciesAndErrorMapping(t *testing.T) {
	t.Parallel()
	executed := false
	svc := &OrchestrationService{
		Service: orchsvc.NewWithOptions(orchsvc.Options{
			TrustCheck: func(string) bool { return false },
			ExecuteFunc: func(_ context.Context, req o.Request) (o.Response, error) {
				if req.Op == "run.verify" {
					return o.Response{}, appport.NewError(appport.CodeStalePrecondition, "drifted")
				}
				executed = true
				return o.Response{RunID: "r1"}, nil
			},
		}),
	}

	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "workflow.run"}); err == nil || !strings.Contains(err.Error(), "trust project") {
		t.Fatalf("expected untrusted workflow refusal, got %v", err)
	}
	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "workflow.list", Dispatch: "d1"}); err == nil || !strings.Contains(err.Error(), "worker scheduling disabled") {
		t.Fatalf("expected worker scheduling refusal, got %v", err)
	}
	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "run.verify"}); err == nil {
		t.Fatal("expected stale error")
	} else {
		var ce *daemon.ControlError
		if !errors.As(err, &ce) || ce.Code != daemon.CodeControlStale {
			t.Fatalf("expected ControlError(stale), got %T %v", err, err)
		}
	}
	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "run.list"}); err != nil || !executed {
		t.Fatalf("run.list failed: err=%v executed=%v", err, executed)
	}
}
