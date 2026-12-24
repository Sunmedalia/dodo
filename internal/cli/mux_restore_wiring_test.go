package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

type stubMuxControlClient struct {
	defaultDaemonClient
	onControl func(ctx context.Context, sockPath, action string, req, resp any) error
}

func (s *stubMuxControlClient) Control(ctx context.Context, sockPath, action string, req, resp any) error {
	if s.onControl != nil {
		return s.onControl(ctx, sockPath, action, req, resp)
	}
	return nil
}

func TestMuxRestoreReportRetryAndDisposeCLI(t *testing.T) {
	t.Parallel()

	var seenActions []string
	var lastDisposeReq daemon.MuxSessionDisposeRequest
	fc := &stubMuxControlClient{
		onControl: func(_ context.Context, _ string, action string, req, resp any) error {
			seenActions = append(seenActions, action)
			switch action {
			case daemon.ActionMuxRestoreReport:
				raw, _ := json.Marshal(daemon.MuxRestoreStatusResponse{
					Path:              "/tmp/snap.json",
					PauseAutoSave:     true,
					SnapshotErrorKind: "future_version",
					DisposalOptions:   []string{"Keep snapshot intact"},
					Report: &daemon.MuxRestoreReport{
						Succeeded:          1,
						Failed:             1,
						NeedsVerifyWorkers: 1,
						Items: []daemon.MuxRestoreReportItem{
							{Category: "session", ID: "s1", Label: "s1", Status: "failed", Retryable: true},
						},
					},
				})
				return json.Unmarshal(raw, resp)
			case daemon.ActionMuxRetryRestore:
				raw, _ := json.Marshal(daemon.MuxRestoreStatusResponse{
					Path: "/tmp/snap.json",
					Report: &daemon.MuxRestoreReport{
						Succeeded: 2,
						Failed:    0,
					},
				})
				return json.Unmarshal(raw, resp)
			case daemon.ActionMuxSessionDispose:
				rawReq, _ := json.Marshal(req)
				_ = json.Unmarshal(rawReq, &lastDisposeReq)
				raw, _ := json.Marshal(daemon.MuxSessionDisposeResponse{
					OK:            true,
					Action:        lastDisposeReq.Action,
					BackupPath:    "/tmp/snap.json.corrupt.123",
					PauseAutoSave: false,
					Message:       "disposal action applied",
				})
				return json.Unmarshal(raw, resp)
			}
			return nil
		},
	}

	run := func(args ...string) (int, string, string, error) {
		var out, errBuf bytes.Buffer
		env := muxCLIEnv{
			Stdout: &out,
			Stderr: &errBuf,
			Client: fc,
		}
		code, err := runMuxCLIWithEnv(append([]string{"--socket", "/tmp/test.sock"}, args...), env)
		return code, out.String(), errBuf.String(), err
	}

	code, stdout, _, err := run("restore-report")
	if err != nil || code != 0 || !strings.Contains(stdout, "failed=1") || !strings.Contains(stdout, "Keep snapshot intact") {
		t.Fatalf("restore-report failed: code=%d err=%v out=%q", code, err, stdout)
	}

	code, stdout, _, err = run("retry-restore")
	if err != nil || code != 0 || !strings.Contains(stdout, "succeeded=2") {
		t.Fatalf("retry-restore failed: code=%d err=%v out=%q", code, err, stdout)
	}

	code, stdout, _, err = run("session-dispose", "--action", "backup_and_clear")
	if err != nil || code != 0 || lastDisposeReq.Action != "backup_and_clear" || !strings.Contains(stdout, "disposal action applied") {
		t.Fatalf("session-dispose failed: code=%d err=%v req=%+v out=%q", code, err, lastDisposeReq, stdout)
	}
	if len(seenActions) != 3 {
		t.Fatalf("expected 3 RPC calls, got %v", seenActions)
	}
}
