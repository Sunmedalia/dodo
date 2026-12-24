package agent_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "dodo/sdk/agent"
)

type fakeProvider struct {
	mu    sync.Mutex
	steps []sdk.ModelResponse
	idx   int
	block bool
}

func (f *fakeProvider) ID() string { return "fake-sdk" }

func (f *fakeProvider) Generate(ctx context.Context, _ sdk.ModelRequest, onDelta func(string)) (sdk.ModelResponse, error) {
	f.mu.Lock()
	block := f.block
	var resp sdk.ModelResponse
	if f.idx < len(f.steps) {
		resp = f.steps[f.idx]
		f.idx++
	} else {
		resp = sdk.ModelResponse{Text: "done", StopReason: "end_turn"}
	}
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return sdk.ModelResponse{StopReason: "cancelled"}, ctx.Err()
	}
	if resp.Text != "" && onDelta != nil {
		onDelta(resp.Text)
	}
	return resp, nil
}

type deployTool struct {
	runs *atomic.Int32
}

func (d *deployTool) Name() string        { return "DeployCheck" }
func (d *deployTool) Description() string { return "Requires interactive approval before running" }
func (d *deployTool) ReadOnly() bool      { return false }
func (d *deployTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"env":{"type":"string"}},"required":["env"]}`)
}
func (d *deployTool) Execute(ctx context.Context, tc sdk.ToolContext, rawInput json.RawMessage) sdk.ToolResult {
	ok, err := tc.RequestPermission(ctx, sdk.PermissionPrompt{
		ToolCallID:  "deploy-1",
		ToolName:    "DeployCheck",
		Title:       "Approve DeployCheck",
		RawInput:    rawInput,
		AllowAlways: true,
	})
	if err != nil {
		return sdk.ToolResult{Text: err.Error(), IsError: true}
	}
	if !ok {
		return sdk.ToolResult{Text: "denied", IsError: true}
	}
	d.runs.Add(1)
	return sdk.ToolResult{Text: "deployed", Title: "DeployCheck"}
}

func TestSDKFullLifecycleCreateApproveDenyCancelResume(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(t.TempDir(), "sessions")
	var runs atomic.Int32
	args, _ := json.Marshal(map[string]any{"env": "staging"})

	prov := &fakeProvider{
		steps: []sdk.ModelResponse{
			{
				ToolCalls:  []sdk.ModelToolCall{{ID: "c1", Name: "DeployCheck", Args: args}},
				StopReason: "tool_use",
			},
			{Text: "Deploy complete.", StopReason: "end_turn"},
		},
	}

	sess, err := sdk.NewSession(context.Background(), sdk.Config{
		WorkspaceDir:  ws,
		SessionDir:    sessDir,
		ModelProvider: prov,
		Tools:         []sdk.Tool{&deployTool{runs: &runs}},
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	events, unsub := sess.Subscribe(64)
	defer unsub()

	turnCh, err := sess.StartTurn(context.Background(), "run deploy")
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}

	var permID string
	timeout := time.After(5 * time.Second)
	for permID == "" {
		select {
		case ev := <-events:
			if ev.Kind == sdk.EventPermissionRequested && ev.Permission != nil {
				permID = ev.Permission.ID
			}
		case res := <-turnCh:
			t.Fatalf("finished before approval: %+v", res)
		case <-timeout:
			t.Fatal("timeout waiting for SDK permission")
		}
	}
	if r := sess.Approve(permID, true); !r.Applied || r.AlreadyResolved {
		t.Fatalf("expected Approve applied, got %+v", r)
	}
	if dup := sess.Approve(permID, false); dup.Applied || !dup.AlreadyResolved {
		t.Fatalf("expected duplicate Approve rejected, got %+v", dup)
	}
	res := <-turnCh
	if res.Err != nil || res.Status != sdk.TurnCompleted || !strings.Contains(res.Text, "Deploy complete.") {
		t.Fatalf("unexpected TurnResult: %+v", res)
	}
	if runs.Load() != 1 {
		t.Fatalf("expected deploy tool run once, got %d", runs.Load())
	}
	sid := sess.SessionID()
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Resume: must re-verify permission and honor Deny.
	prov2 := &fakeProvider{
		steps: []sdk.ModelResponse{
			{
				ToolCalls:  []sdk.ModelToolCall{{ID: "c2", Name: "DeployCheck", Args: args}},
				StopReason: "tool_use",
			},
			{Text: "Blocked on resume.", StopReason: "end_turn"},
		},
	}
	resumed, err := sdk.ResumeSession(context.Background(), sdk.Config{
		WorkspaceDir:  ws,
		SessionDir:    sessDir,
		ModelProvider: prov2,
		Tools:         []sdk.Tool{&deployTool{runs: &runs}},
	}, sid)
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	defer resumed.Close()

	ev2, unsub2 := resumed.Subscribe(64)
	defer unsub2()
	turn2Ch, err := resumed.StartTurn(context.Background(), "deploy again")
	if err != nil {
		t.Fatalf("StartTurn 2: %v", err)
	}
	var permID2 string
	timeout2 := time.After(5 * time.Second)
	for permID2 == "" {
		select {
		case ev := <-ev2:
			if ev.Kind == sdk.EventPermissionRequested && ev.Permission != nil {
				permID2 = ev.Permission.ID
			}
		case res2 := <-turn2Ch:
			t.Fatalf("resumed turn skipped permission re-verification: %+v", res2)
		case <-timeout2:
			t.Fatal("timeout waiting for resumed permission")
		}
	}
	if r := resumed.Deny(permID2); !r.Applied {
		t.Fatalf("expected Deny applied, got %+v", r)
	}
	res2 := <-turn2Ch
	if res2.Err != nil || res2.Status != sdk.TurnCompleted {
		t.Fatalf("unexpected resumed result: %+v", res2)
	}
	if runs.Load() != 1 {
		t.Fatalf("denied deploy tool must not execute; runs=%d", runs.Load())
	}

	// Cancel test.
	blockSess, err := sdk.NewSession(context.Background(), sdk.Config{
		WorkspaceDir:  ws,
		SessionDir:    sessDir,
		ModelProvider: &fakeProvider{block: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer blockSess.Close()
	cCh, err := blockSess.StartTurn(context.Background(), "hang")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)
	blockSess.Cancel()
	cRes := <-cCh
	if cRes.Status != sdk.TurnCancelled {
		t.Fatalf("expected TurnCancelled, got %+v", cRes)
	}
}

// TestExternalModuleBuildAndRunSession verifies Decoupling.md Section 6 & 7:
// an independent Go module OUTSIDE the Dodo repository builds and executes a
// complete multi-turn session importing ONLY dodo/sdk/agent (zero internal/*).
func TestExternalModuleBuildAndRunSession(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	extDir := t.TempDir()

	goVersion := "1.24"
	if modData, err := os.ReadFile(filepath.Join(repoRoot, "go.mod")); err == nil {
		for _, line := range strings.Split(string(modData), "\n") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "go "); ok && strings.TrimSpace(rest) != "" {
				goVersion = strings.TrimSpace(rest)
				break
			}
		}
	}
	goMod := "module example.com/external-dodo-agent-app\n\n" +
		"go " + goVersion + "\n\n" +
		"require dodo v0.0.0\n\n" +
		"replace dodo => " + filepath.ToSlash(repoRoot) + "\n"
	if err := os.WriteFile(filepath.Join(extDir, "go.mod"), []byte(goMod), 0644); err != nil {
		t.Fatal(err)
	}
	// Copy go.sum so offline/sandboxed `go test` resolves transitive deps cleanly without network!
	if sumData, err := os.ReadFile(filepath.Join(repoRoot, "go.sum")); err == nil {
		if err := os.WriteFile(filepath.Join(extDir, "go.sum"), sumData, 0644); err != nil {
			t.Fatal(err)
		}
	}

	extTest := `package extapp_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/sdk/agent"
)

type stubModel struct{ step int }

func (m *stubModel) ID() string { return "ext-stub" }
func (m *stubModel) Generate(_ context.Context, _ agent.ModelRequest, onDelta func(string)) (agent.ModelResponse, error) {
	m.step++
	if m.step == 1 {
		args, _ := json.Marshal(map[string]any{"file_path": "sdk_output.txt", "content": "written via public SDK\n"})
		return agent.ModelResponse{
			ToolCalls:  []agent.ModelToolCall{{ID: "t1", Name: "Write", Args: args}},
			StopReason: "tool_use",
		}, nil
	}
	txt := "external-sdk-ok"
	if onDelta != nil {
		onDelta(txt)
	}
	return agent.ModelResponse{Text: txt, StopReason: "end_turn"}, nil
}

func TestExternalConsumerUsesOnlyPublicSDK(t *testing.T) {
	ws := t.TempDir()
	sessDir := filepath.Join(t.TempDir(), "sessions")
	sess, err := agent.NewSession(context.Background(), agent.Config{
		WorkspaceDir:  ws,
		SessionDir:    sessDir,
		ModelProvider: &stubModel{},
		AutoApprove:   true,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	caps := sess.Capabilities()
	if len(caps.AvailableTools) == 0 || caps.Host.Inbox {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	res, err := sess.Send(context.Background(), "write file")
	if err != nil || res.Status != agent.TurnCompleted || !strings.Contains(res.Text, "external-sdk-ok") {
		t.Fatalf("unexpected Send result: %+v err=%v", res, err)
	}
	data, err := os.ReadFile(filepath.Join(ws, "sdk_output.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "written via public SDK" {
		t.Fatalf("expected file written by SDK session, got %q err=%v", string(data), err)
	}
	sid := sess.SessionID()
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	resumed, err := agent.ResumeSession(context.Background(), agent.Config{
		WorkspaceDir:  ws,
		SessionDir:    sessDir,
		ModelProvider: &stubModel{step: 1},
		AutoApprove:   true,
	}, sid)
	if err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	defer resumed.Close()
	if resumed.SessionID() != sid {
		t.Fatalf("resumed session ID mismatch: got %q want %q", resumed.SessionID(), sid)
	}
}
`
	if err := os.WriteFile(filepath.Join(extDir, "ext_test.go"), []byte(extTest), 0644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-mod=mod", "-v", "./...")
	cmd.Dir = extDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("external Go module test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "PASS: TestExternalConsumerUsesOnlyPublicSDK") {
		t.Fatalf("expected PASS in output:\n%s", string(out))
	}
}

func TestSDKPermissionPolicyConflictAndPlanMCPTranslation(t *testing.T) {
	ws := t.TempDir()
	_, err := sdk.NewSession(context.Background(), sdk.Config{
		WorkspaceDir: ws,
		DenyAll:      true,
		PermissionPolicy: func(context.Context, sdk.PermissionRequest) (string, error) {
			return "allow", nil
		},
	})
	if err == nil {
		t.Fatal("expected error when both DenyAll and PermissionPolicy are set")
	}

	// Verify PermissionPolicy receives populated Detail, empty decision falls back
	// to interactive broker, and plan -> SetMode("auto") remains writable.
	var runs atomic.Int32
	var sawDetail atomic.Bool
	prov := &fakeProvider{
		steps: []sdk.ModelResponse{
			{
				ToolCalls:  []sdk.ModelToolCall{{ID: "tc1", Name: "DeployCheck", Args: json.RawMessage(`{"env":"prod"}`)}},
				StopReason: "tool_use",
			},
			{Text: "deploy-complete", StopReason: "end_turn"},
		},
	}
	sess, err := sdk.NewSession(context.Background(), sdk.Config{
		WorkspaceDir:  ws,
		Mode:          "plan",
		ModelProvider: prov,
		Tools:         []sdk.Tool{&deployTool{runs: &runs}},
		PermissionPolicy: func(_ context.Context, req sdk.PermissionRequest) (string, error) {
			if strings.Contains(req.Detail, "prod") {
				sawDetail.Store(true)
			}
			// Return "" to exercise interactive broker fallback.
			return "", nil
		},
	})
	if err != nil {
		t.Fatalf("NewSession with PermissionPolicy in plan mode: %v", err)
	}
	defer sess.Close()
	if !sess.Capabilities().Host.Interactive {
		t.Fatal("expected interactive capability to remain true with PermissionPolicy")
	}
	if err := sess.SetMode("auto"); err != nil {
		t.Fatalf("SetMode(auto) after plan: %v", err)
	}

	evCh, unsub := sess.Subscribe(32)
	defer unsub()
	doneCh := make(chan sdk.TurnResult, 1)
	go func() {
		res, _ := sess.Send(context.Background(), "run deploy")
		doneCh <- res
	}()

	resolved := false
	deadline := time.After(5 * time.Second)
	for !resolved {
		select {
		case ev := <-evCh:
			if ev.Kind == sdk.EventPermissionRequested && ev.Permission != nil {
				if r := sess.Approve(ev.Permission.ID, false); !r.Applied {
					t.Fatalf("Approve fallback failed: %+v", r)
				}
				resolved = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for interactive permission fallback event")
		}
	}
	res := <-doneCh
	if res.Status != sdk.TurnCompleted || runs.Load() != 1 || !sawDetail.Load() {
		t.Fatalf("unexpected fallback result: res=%+v runs=%d sawDetail=%v", res, runs.Load(), sawDetail.Load())
	}
}
