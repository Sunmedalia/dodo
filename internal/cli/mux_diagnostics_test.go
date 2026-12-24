package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

func TestMuxDiagnosticsCLI(t *testing.T) {
	t.Parallel()

	fc := &stubMuxControlClient{
		onControl: func(_ context.Context, _ string, action string, _ any, resp any) error {
			if action != daemon.ActionMuxDiagnostics {
				t.Fatalf("unexpected action %q", action)
			}
			raw, _ := json.Marshal(daemon.MuxDiagnosticsResponse{
				Version:     "0.1.9",
				BuildID:     "deadbeef",
				DaemonID:    "dmn-1",
				ProjectName: "demo",
				Workspaces:  2,
				Session: daemon.MuxSessionDiagnostics{
					SnapshotPath:     "~/.config/dodo/snap.json",
					RestoreSucceeded: 3,
					RestoreFailed:    1,
				},
				Inbox: daemon.MuxInboxDiagnostics{
					TotalMessages:          5,
					UnreadCount:            2,
					PendingScheduleRetries: []string{"M002"},
				},
				Orchestration: daemon.MuxOrchestrationDiagnostics{
					ActiveRuns: 1,
					BlockedTasks: []daemon.MuxBlockedTaskDiagnostic{
						{RunID: "run_1", TaskID: "t_1", Status: "blocked", OpenGateID: "gate_1"},
					},
				},
			})
			return json.Unmarshal(raw, resp)
		},
	}

	var out, errBuf bytes.Buffer
	code, err := runMuxCLIWithEnv([]string{"--socket", "/tmp/d.sock", "diagnostics"}, muxCLIEnv{
		Stdout: &out,
		Stderr: &errBuf,
		Client: fc,
	})
	if err != nil || code != 0 {
		t.Fatalf("mux diagnostics failed: code=%d err=%v stderr=%q", code, err, errBuf.String())
	}
	text := out.String()
	for _, want := range []string{"Dodo Runtime Diagnostics", "0.1.9 (deadbeef)", "M002", "run_1/t_1 [blocked]", "gate=gate_1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in diagnostics output:\n%s", want, text)
		}
	}

	out.Reset()
	code, err = runMuxCLIWithEnv([]string{"--socket", "/tmp/d.sock", "--json", "diagnostics"}, muxCLIEnv{
		Stdout: &out,
		Stderr: &errBuf,
		Client: fc,
	})
	if err != nil || code != 0 {
		t.Fatalf("mux diagnostics --json failed: code=%d err=%v", code, err)
	}
	var parsed daemon.MuxDiagnosticsResponse
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil || parsed.DaemonID != "dmn-1" {
		t.Fatalf("invalid JSON output: err=%v out=%q", err, out.String())
	}
}
