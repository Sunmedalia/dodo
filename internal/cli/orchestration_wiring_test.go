package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/daemon"
	o "dodo/internal/orchestration/proto"
)

func TestOrchestrationCLIVerifyAndWorkerDoneFlags(t *testing.T) {
	t.Parallel()

	var captured []o.Request
	fc := &stubMuxControlClient{
		onControl: func(_ context.Context, _ string, action string, req, resp any) error {
			if action != o.Action {
				t.Fatalf("expected action %q, got %q", o.Action, action)
			}
			rawReq, _ := json.Marshal(req)
			var q o.Request
			_ = json.Unmarshal(rawReq, &q)
			captured = append(captured, q)

			switch q.Op {
			case "run.verify":
				failOut := o.Response{
					RunID: q.ID,
					Verification: &o.VerificationRecord{
						Command:      q.TestCommand,
						ExitCode:     2,
						Passed:       false,
						WhitespaceOK: true,
						Output:       "FAIL TestFoo",
					},
				}
				payload, _ := json.Marshal(failOut)
				return &daemon.ControlError{
					Code:    daemon.CodeControlInvalid,
					Message: "project test failed (exit 2)",
					Payload: payload,
				}
			case "worker.done":
				out := o.Response{RunID: "run_1", DispatchID: q.Dispatch}
				rawResp, _ := json.Marshal(out)
				return json.Unmarshal(rawResp, resp)
			}
			return nil
		},
	}

	// 1. run verify --test-command --confirmed preserves verification JSON on failure exit code 1.
	var out, errBuf bytes.Buffer
	code, err := orchestrationCLIWithEnv(
		[]string{"run", "verify", "--socket", "/tmp/d.sock", "--json", "--test-command", "go test ./...", "--confirmed", "run_1"},
		muxCLIEnv{Stdout: &out, Stderr: &errBuf, Client: fc},
	)
	if code != 1 || err == nil {
		t.Fatalf("expected exit 1 + error on failed verify, got code=%d err=%v", code, err)
	}
	if len(captured) != 1 || captured[0].TestCommand != "go test ./..." || !captured[0].Confirmed || captured[0].ID != "run_1" {
		t.Fatalf("unexpected run.verify request: %+v", captured)
	}
	var verifyOut o.Response
	if uErr := json.Unmarshal(out.Bytes(), &verifyOut); uErr != nil || verifyOut.Verification == nil || verifyOut.Verification.ExitCode != 2 {
		t.Fatalf("expected verification JSON on stdout even when verify fails, got %q (err=%v)", out.String(), uErr)
	}

	// 2. worker done passes BaseCommit, ChangedPaths, TestCommand, ExitCode=0, Unresolved.
	out.Reset()
	errBuf.Reset()
	code, err = orchestrationCLIWithEnv(
		[]string{
			"worker", "done", "--socket", "/tmp/d.sock",
			"--status", "succeeded",
			"--summary", "implemented endpoint",
			"--base-commit", "abc1234",
			"--changed-path", "api.go",
			"--changed-path", "api_test.go",
			"--test-command", "go test ./...",
			"--exit-code", "0",
			"--unresolved", "update docs",
		},
		muxCLIEnv{
			Stdout: &out,
			Stderr: &errBuf,
			Client: fc,
			Getenv: func(k string) string {
				if k == "DODO_DISPATCH_ID" {
					return "disp_9"
				}
				return ""
			},
		},
	)
	if code != 0 || err != nil {
		t.Fatalf("worker done failed: code=%d err=%v stderr=%q", code, err, errBuf.String())
	}
	if len(captured) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(captured))
	}
	wd := captured[1]
	if wd.BaseCommit != "abc1234" || len(wd.ChangedPaths) != 2 || wd.TestCommand != "go test ./..." ||
		wd.ExitCode == nil || *wd.ExitCode != 0 || len(wd.Unresolved) != 1 || !strings.Contains(wd.Unresolved[0], "update docs") {
		t.Fatalf("unexpected worker.done request: %+v", wd)
	}
}
