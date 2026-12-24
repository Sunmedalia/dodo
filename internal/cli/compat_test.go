package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

func TestCLICompatibilityMatrixExitCodesStreamsAndJSON(t *testing.T) {
	t.Parallel()

	newEnvApp := func(t *testing.T, fc DaemonClient, stdin string) (*App, *bytes.Buffer, *bytes.Buffer) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		app := New(Options{
			Build:  BuildInfo{Version: "0.9.0", BuildID: "abc1234"},
			Client: fc,
			Env: MuxCLIEnv{
				Stdin:  strings.NewReader(stdin),
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(k string) string {
					if k == "DODO_DAEMON_SOCK" {
						return "/fake.sock"
					}
					return ""
				},
				Getwd: func() (string, error) { return "/proj", nil },
			},
		})
		return app, &stdout, &stderr
	}

	t.Run("VersionAndHelpAndInvalidRootFlags", func(t *testing.T) {
		t.Parallel()
		// --version -> exit 0, exact stdout, empty stderr
		app, stdout, stderr := newEnvApp(t, nil, "")
		code, err := app.Run([]string{"--version"})
		if code != 0 || err != nil || strings.TrimSpace(stdout.String()) != "dodo 0.9.0 (abc1234)" || stderr.Len() != 0 {
			t.Fatalf("--version: code=%d err=%v stdout=%q stderr=%q", code, err, stdout.String(), stderr.String())
		}

		// --help -> exit 0, usage on stderr, empty stdout
		app, stdout, stderr = newEnvApp(t, nil, "")
		code, err = app.Run([]string{"--help"})
		if code != 0 || err != nil || stdout.Len() != 0 || !strings.Contains(stderr.String(), "Usage: dodo") {
			t.Fatalf("--help: code=%d err=%v stdout=%q stderr=%q", code, err, stdout.String(), stderr.String())
		}

		// Invalid flag -> exit 2, single error diagnostic on stderr, empty stdout
		app, stdout, stderr = newEnvApp(t, nil, "")
		code, err = app.Run([]string{"--definitely-not-a-flag"})
		if code != 2 || err != nil || stdout.Len() != 0 || strings.Count(stderr.String(), "flag provided but not defined") != 1 {
			t.Fatalf("invalid flag: code=%d err=%v stdout=%q stderr=%q", code, err, stdout.String(), stderr.String())
		}
	})

	t.Run("MuxWaitStateExitCodesAndTimeoutJSON", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			state    string
			retErr   error
			wantCode int
			wantErr  bool
			wantJSON string
		}{
			{name: "ready_0", state: "ready", wantCode: 0, wantJSON: `"state": "ready"`},
			{name: "blocked_10", state: "blocked", wantCode: 10, wantJSON: `"state": "blocked"`},
			{name: "stalled_11", state: "stalled", wantCode: 11, wantJSON: `"state": "stalled"`},
			{name: "error_12", state: "error", wantCode: 12, wantJSON: `"state": "error"`},
			{
				name:     "timeout_124_with_payload",
				retErr:   &daemon.ControlError{Code: daemon.CodeControlTimeout, Message: "timed out", Payload: json.RawMessage(`{"matched":false,"state":"timeout"}`)},
				wantCode: 124,
				wantJSON: `"state": "timeout"`,
			},
			{
				name:     "not_found_1",
				retErr:   &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "pane not found"},
				wantCode: 1,
				wantErr:  true,
			},
		} {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				fc := &fakeDaemonClient{
					daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/fake.sock"}},
					controlFunc: func(_ context.Context, _, action string, _, resp any) error {
						if action != daemon.ActionMuxWait {
							t.Fatalf("unexpected action %q", action)
						}
						if tc.retErr != nil {
							return tc.retErr
						}
						raw, _ := json.Marshal(daemon.MuxWaitResponse{
							Matched: true,
							State:   tc.state,
						})
						return json.Unmarshal(raw, resp)
					},
				}
				app, stdout, stderr := newEnvApp(t, fc, "")
				code, err := app.Run([]string{"mux", "--json", "wait", "-t", "w1:p1", "--idle", "--blocked", "--stall", "10s", "--error"})
				if code != tc.wantCode || (err != nil) != tc.wantErr {
					t.Fatalf("%s: code=%d (want %d) err=%v (wantErr=%v) stdout=%q stderr=%q", tc.name, code, tc.wantCode, err, tc.wantErr, stdout.String(), stderr.String())
				}
				if tc.wantJSON != "" {
					if !strings.Contains(stdout.String(), tc.wantJSON) {
						t.Fatalf("%s: stdout missing %s:\n%s", tc.name, tc.wantJSON, stdout.String())
					}
					var parsed map[string]any
					if uerr := json.Unmarshal(stdout.Bytes(), &parsed); uerr != nil {
						t.Fatalf("%s: stdout is not valid JSON: %v\n%s", tc.name, uerr, stdout.String())
					}
				}
			})
		}
	})

	t.Run("MuxBatchJSONAndExitCode", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			ok       bool
			wantCode int
		}{
			{"batch_all_ok", true, 0},
			{"batch_partial_fail", false, 1},
		} {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var gotReq daemon.MuxBatchRequest
				fc := &fakeDaemonClient{
					daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/fake.sock"}},
					controlFunc: func(_ context.Context, _, action string, req, resp any) error {
						if action != daemon.ActionMuxBatch {
							t.Fatalf("unexpected action %q", action)
						}
						gotReq = req.(daemon.MuxBatchRequest)
						raw, _ := json.Marshal(daemon.MuxBatchResponse{
							OK: tc.ok,
							Results: []daemon.MuxBatchResult{
								{Index: 0, Action: daemon.ActionMuxList, OK: tc.ok, Code: daemon.CodeControlInvalid},
							},
						})
						return json.Unmarshal(raw, resp)
					},
				}
				app, stdout, stderr := newEnvApp(t, fc, `[{"action":"mux.list"}]`)
				code, err := app.Run([]string{"mux", "batch", "--stop-on-error", "-"})
				if code != tc.wantCode || err != nil {
					t.Fatalf("%s: code=%d err=%v stderr=%q", tc.name, code, err, stderr.String())
				}
				if !gotReq.StopOnError || len(gotReq.Items) != 1 || gotReq.Items[0].Action != daemon.ActionMuxList {
					t.Fatalf("%s: forwarded request mismatch: %+v", tc.name, gotReq)
				}
				var parsed daemon.MuxBatchResponse
				if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil || parsed.OK != tc.ok || len(parsed.Results) != 1 {
					t.Fatalf("%s: stdout JSON mismatch: %s (err=%v)", tc.name, stdout.String(), err)
				}
			})
		}
	})

	t.Run("MuxSaveAndRestoreSessionJSONAndWarningsOnStderr", func(t *testing.T) {
		t.Parallel()
		fc := &fakeDaemonClient{
			daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/fake.sock"}},
			controlFunc: func(_ context.Context, _, action string, _, resp any) error {
				switch action {
				case daemon.ActionMuxSaveSession:
					raw, _ := json.Marshal(daemon.MuxSessionSnapshotResponse{
						OK: true, Path: "/tmp/s.json", Workspaces: 1, Tabs: 2, Panes: 3, HiddenPanes: 1,
					})
					return json.Unmarshal(raw, resp)
				case daemon.ActionMuxRestoreSession:
					raw, _ := json.Marshal(daemon.MuxSessionSnapshotResponse{
						OK: true, Path: "/tmp/s.json", Workspaces: 1, Tabs: 2, Panes: 3, HiddenPanes: 1, Resumed: 1,
						Warnings: []string{"skipped stale file"},
					})
					return json.Unmarshal(raw, resp)
				}
				return nil
			},
		}

		// JSON mode: all structured fields on stdout, nothing on stderr.
		app, stdout, stderr := newEnvApp(t, fc, "")
		code, err := app.Run([]string{"mux", "--json", "save-session"})
		if code != 0 || err != nil || stderr.Len() != 0 {
			t.Fatalf("save-session --json: code=%d err=%v stderr=%q", code, err, stderr.String())
		}
		var saveOut daemon.MuxSessionSnapshotResponse
		if err := json.Unmarshal(stdout.Bytes(), &saveOut); err != nil || !saveOut.OK || saveOut.Panes != 3 || saveOut.HiddenPanes != 1 {
			t.Fatalf("save-session JSON mismatch: %s (%v)", stdout.String(), err)
		}

		// Text mode restore-session: summary on stdout, warnings on stderr.
		app, stdout, stderr = newEnvApp(t, fc, "")
		code, err = app.Run([]string{"mux", "restore-session", "--force"})
		if code != 0 || err != nil {
			t.Fatalf("restore-session: code=%d err=%v", code, err)
		}
		if !strings.Contains(stdout.String(), "restored session (1 workspace(s), 2 tab(s), 3 pane(s), 1 hidden, 1 agent(s) resumed)") {
			t.Fatalf("restore-session stdout mismatch: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "warning: skipped stale file") {
			t.Fatalf("restore-session stderr missing warning: %q", stderr.String())
		}
	})
}
