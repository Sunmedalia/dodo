package orchsvc

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"dodo/internal/acp"
	"dodo/internal/agentport"
	o "dodo/internal/orchestration"
)

func TestWorkerToolsExposePerToolExactSchemas(t *testing.T) {
	t.Parallel()
	svc := New(nil, nil)
	coordTools := svc.WorkerTools("pn_1", nil)
	if len(coordTools) != 7 {
		t.Fatalf("expected 7 coordinator worker tools, got %d", len(coordTools))
	}
	byName := make(map[string]map[string]any, len(coordTools))
	for _, tl := range coordTools {
		raw := tl.Schema()
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("tool %s invalid schema: %v", tl.Name(), err)
		}
		byName[tl.Name()] = doc
	}
	// WorkerStop must only declare "id" (not "spec", "agent", "worktree", "depends").
	stopProps := byName["WorkerStop"]["properties"].(map[string]any)
	if len(stopProps) != 1 || stopProps["id"] == nil {
		t.Fatalf("WorkerStop should only have id property, got %+v", stopProps)
	}
	// WorkerList must only declare "run".
	listProps := byName["WorkerList"]["properties"].(map[string]any)
	if len(listProps) != 1 || listProps["run"] == nil {
		t.Fatalf("WorkerList should only have run property, got %+v", listProps)
	}
	// NoticeAck must only declare "id".
	ackProps := byName["NoticeAck"]["properties"].(map[string]any)
	if len(ackProps) != 1 || ackProps["id"] == nil {
		t.Fatalf("NoticeAck should only have id property, got %+v", ackProps)
	}
	// Worker mode toolset must expose WorkerReport with structured M2 evidence fields and required ["status", "summary"].
	workerTools := svc.WorkerTools("pn_2", []string{"DODO_DISPATCH_ID=dp_1"})
	if len(workerTools) != 5 {
		t.Fatalf("expected 5 dispatched worker tools, got %d", len(workerTools))
	}
	foundReport := false
	wantReportProps := []string{"status", "summary", "baseCommit", "changedPaths", "testCommand", "exitCode", "evidence", "artifacts", "unresolved"}
	for _, tl := range workerTools {
		if tl.Name() == "WorkerReport" {
			foundReport = true
			var doc map[string]any
			_ = json.Unmarshal(tl.Schema(), &doc)
			props := doc["properties"].(map[string]any)
			if len(props) != len(wantReportProps) {
				t.Fatalf("WorkerReport unexpected properties count (%d != %d): %+v", len(props), len(wantReportProps), props)
			}
			for _, k := range wantReportProps {
				if props[k] == nil {
					t.Fatalf("WorkerReport missing expected property %q: %+v", k, props)
				}
			}
		}
	}
	if !foundReport {
		t.Fatal("expected WorkerReport in dispatched worker toolset")
	}
}

func TestEnvVarValueLastMatchWins(t *testing.T) {
	t.Parallel()
	env := []string{"FOO=first", "BAR=1", "FOO= second "}
	if got := EnvVarValue(env, "FOO"); got != "second" {
		t.Fatalf("EnvVarValue=%q, want second", got)
	}
	if got := EnvVarValue(env, "MISSING"); got != "" {
		t.Fatalf("EnvVarValue missing=%q, want empty", got)
	}
}

func TestWorkerToolPermissionsAndTaskWait(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	svc := NewWithOptions(Options{
		ExecuteFunc: func(_ context.Context, req o.Request) (o.Response, error) {
			n := calls.Add(1)
			if req.Op == "task.show" {
				status := "running"
				if n >= 2 {
					status = "succeeded"
				}
				return o.Response{Tasks: []*o.Task{{ID: req.ID, Status: status}}}, nil
			}
			return o.Response{RunID: "run_1", TaskID: "t_1"}, nil
		},
	})

	coord := map[string]agentport.HostTool{}
	for _, tl := range svc.WorkerTools("pn_coord", nil) {
		coord[tl.Name()] = tl
	}

	// Read-only mode blocks mutating tools.
	res := coord["WorkerStart"].Execute(context.Background(), &agentport.HostToolContext{Mode: "plan"}, json.RawMessage(`{"agent":"codex","spec":"go"}`))
	if !res.IsError || !strings.Contains(res.Text, "writable mode required") {
		t.Fatalf("expected writable mode refusal, got %+v", res)
	}

	// Writable mode without permission callback denies WorkerStart.
	res = coord["WorkerStart"].Execute(context.Background(), &agentport.HostToolContext{Mode: "auto"}, json.RawMessage(`{"agent":"codex","spec":"go"}`))
	if !res.IsError || !strings.Contains(res.Text, "denied") {
		t.Fatalf("expected denied without RequestPermission, got %+v", res)
	}

	// Permission rejection denies WorkerStart; approval allows it.
	deniedCtx := &agentport.HostToolContext{
		Mode: "auto",
		RequestPermission: func(context.Context, acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
			return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: "reject_once"}}, nil
		},
	}
	res = coord["WorkerStart"].Execute(context.Background(), deniedCtx, json.RawMessage(`{"agent":"codex","spec":"go"}`))
	if !res.IsError || !strings.Contains(res.Text, "denied") {
		t.Fatalf("expected denied on reject_once, got %+v", res)
	}

	allowCtx := &agentport.HostToolContext{
		Mode: "auto",
		RequestPermission: func(context.Context, acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
			return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: acp.OutcomeSelected, OptionID: "allow_once"}}, nil
		},
	}
	res = coord["WorkerStart"].Execute(context.Background(), allowCtx, json.RawMessage(`{"agent":"codex","spec":"go"}`))
	if res.IsError || !strings.Contains(res.Text, "run_1") {
		t.Fatalf("expected allowed WorkerStart, got %+v", res)
	}

	// NoticeAck and WorkerReport skip permission prompt in writable mode.
	res = coord["NoticeAck"].Execute(context.Background(), &agentport.HostToolContext{Mode: "auto"}, json.RawMessage(`{"id":"n1"}`))
	if res.IsError {
		t.Fatalf("expected NoticeAck without permission prompt, got %+v", res)
	}
	workerSet := map[string]agentport.HostTool{}
	for _, tl := range svc.WorkerTools("pn_w1", []string{"DODO_DISPATCH_ID=dp_1"}) {
		workerSet[tl.Name()] = tl
	}
	res = workerSet["WorkerReport"].Execute(context.Background(), &agentport.HostToolContext{Mode: "auto"}, json.RawMessage(`{"status":"succeeded","summary":"ok"}`))
	if res.IsError {
		t.Fatalf("expected WorkerReport without permission prompt, got %+v", res)
	}

	// TaskWait polls until task reaches terminal status.
	calls.Store(0)
	res = coord["TaskWait"].Execute(context.Background(), nil, json.RawMessage(`{"id":"t_1"}`))
	if res.IsError || !strings.Contains(res.Text, `"succeeded"`) || calls.Load() < 2 {
		t.Fatalf("expected TaskWait to poll until succeeded, calls=%d res=%+v", calls.Load(), res)
	}
}
