package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

type stubAppPortCLI struct {
	lastDec     appport.ReviewHunkDecision
	lastBotSend appport.BotSendRequest
	botCleared  bool
}

func (s *stubAppPortCLI) BotList(context.Context) (appport.BotListResult, error) {
	return appport.BotListResult{DefaultBotID: "default", Bots: []appport.BotSummary{{ID: "default", Name: "Dodo Bot", Driver: "llm", PermissionMode: appport.BotPermBypass}}}, nil
}
func (s *stubAppPortCLI) BotSnapshot(context.Context, string) (appport.BotSnapshot, error) {
	return appport.BotSnapshot{
		Configured: true,
		Enabled:    true,
		Kind:       "openai-chat",
		Model:      "gpt-4.1-mini",
		Messages:   []appport.BotMessage{{ID: "bm_1", Role: "assistant", Text: "ok", Finished: true}},
	}, nil
}
func (s *stubAppPortCLI) BotSend(_ context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	s.lastBotSend = req
	return appport.BotActionResult{OK: true, Busy: true, Message: "started"}, nil
}
func (s *stubAppPortCLI) BotCancel(context.Context, string) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true, Message: "cancelled"}, nil
}
func (s *stubAppPortCLI) BotClear(context.Context, string) (appport.BotActionResult, error) {
	s.botCleared = true
	return appport.BotActionResult{OK: true, Message: "cleared"}, nil
}
func (s *stubAppPortCLI) BotRestart(context.Context, string) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true, Message: "restarted"}, nil
}
func (s *stubAppPortCLI) BotConfirm(context.Context, appport.BotConfirmRequest) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true, Message: "allowed"}, nil
}
func (s *stubAppPortCLI) BotSetMode(context.Context, appport.BotSetModeRequest) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}
func (s *stubAppPortCLI) BotBindPane(context.Context, appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}
func (s *stubAppPortCLI) BotUpsertProfile(context.Context, appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	return appport.BotListResult{}, nil
}
func (s *stubAppPortCLI) BotDeleteProfile(context.Context, string) (appport.BotListResult, error) {
	return appport.BotListResult{}, nil
}

func (s *stubAppPortCLI) ListReviewFiles(_ context.Context, wsID int) (appport.ReviewSnapshot, error) {
	return appport.ReviewSnapshot{
		WorkspaceID: wsID,
		StateGen:    2,
		Files: []appport.ReviewFileSummary{{
			Path: "/repo/a.go", RelPath: "a.go", Status: "pending", Added: 2, Removed: 1, Revision: 3,
			Hunks: []appport.ReviewHunk{{Index: 0, Header: "@@ -1,2 +1,3 @@", Added: 2, Removed: 1, Lines: []appport.ReviewDiffLine{{Kind: "add", NewLine: 2, Text: "x := 1"}}}},
		}},
	}, nil
}
func (s *stubAppPortCLI) DecideReviewFile(_ context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action, Message: "ok"}, nil
}
func (s *stubAppPortCLI) ExpandReviewContext(_ context.Context, req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	return appport.ReviewHunkContext{
		WorkspaceID: req.WorkspaceID, Path: req.Path, HunkIndex: req.HunkIndex, Direction: req.Direction,
		Above: []appport.ReviewDiffLine{{Kind: "context", NewLine: 1, Text: "package main"}},
	}, nil
}
func (s *stubAppPortCLI) DecideReviewHunk(_ context.Context, dec appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	s.lastDec = dec
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action, Message: "applied"}, nil
}

func (s *stubAppPortCLI) Diagnostics(context.Context) (appport.DiagnosticsSummary, error) {
	return appport.DiagnosticsSummary{Version: "0.2.1", DaemonID: "d-appport", ProjectName: "dodo", Workspaces: 1}, nil
}
func (s *stubAppPortCLI) RestoreReport(context.Context) (appport.RestoreStatus, error) {
	return appport.RestoreStatus{Path: "~/.dodo/session.json", Report: &appport.RestoreReport{Succeeded: 2}}, nil
}
func (s *stubAppPortCLI) RestoreSession(context.Context) (appport.RestoreStatus, error) {
	return appport.RestoreStatus{Path: "~/.dodo/session.json", Report: &appport.RestoreReport{Succeeded: 2}}, nil
}
func (s *stubAppPortCLI) RetryFailedRestore(context.Context) (appport.RestoreStatus, error) {
	return appport.RestoreStatus{Path: "~/.dodo/session.json", Report: &appport.RestoreReport{Succeeded: 3}}, nil
}
func (s *stubAppPortCLI) DisposeSession(_ context.Context, act string) (appport.SessionDisposeResult, error) {
	return appport.SessionDisposeResult{OK: true, Action: act, Message: "disposed " + act}, nil
}

func TestCLIMigratedCommandsUseAppPortFactory(t *testing.T) {
	stub := &stubAppPortCLI{}
	runCmd := func(args ...string) (int, string, error) {
		var out, errBuf bytes.Buffer
		app := New(Options{
			Client: &fakeDaemonClient{
				daemons: []daemon.Info{{ID: "d-appport", Root: "/proj", SocketPath: "/tmp/mock-dodo.sock"}},
			},
			AppClientFactory: func(string) appport.WorkbenchClient {
				return appport.WorkbenchClient{
					Bot:         stub,
					Review:      stub,
					Diagnostics: stub,
					Restore:     stub,
				}
			},
			Env: MuxCLIEnv{
				Stdout: &out,
				Stderr: &errBuf,
				Getwd:  func() (string, error) { return "/proj", nil },
			},
		})
		code, err := app.Run(args)
		return code, out.String(), err
	}

	// 1. mux review list, hunks, expand, accept --hunk 0, undo
	if code, out, err := runCmd("mux", "review", "list"); err != nil || code != 0 || !strings.Contains(out, "a.go") {
		t.Fatalf("mux review list: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := runCmd("mux", "review", "hunks", "a.go"); err != nil || code != 0 || !strings.Contains(out, "+x := 1") {
		t.Fatalf("mux review hunks: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := runCmd("mux", "review", "expand", "a.go", "--hunk", "0"); err != nil || code != 0 || !strings.Contains(out, "package main") {
		t.Fatalf("mux review expand: code=%d err=%v out=%q", code, err, out)
	}
	if code, _, err := runCmd("mux", "review", "accept", "a.go", "--hunk", "0", "--rev", "3"); err != nil || code != 0 || stub.lastDec.Action != "accept_hunk" || stub.lastDec.ExpectedRevision != 3 {
		t.Fatalf("mux review accept hunk: code=%d err=%v dec=%+v", code, err, stub.lastDec)
	}
	if code, _, err := runCmd("mux", "review", "undo", "a.go"); err != nil || code != 0 || stub.lastDec.Action != "undo_accept" {
		t.Fatalf("mux review undo: code=%d err=%v dec=%+v", code, err, stub.lastDec)
	}

	// 2. dodo bot --status & --clear via appport
	if code, out, err := runCmd("bot", "--status", "--json"); err != nil || code != 0 {
		t.Fatalf("bot --status: code=%d err=%v out=%q", code, err, out)
	} else {
		var snap appport.BotSnapshot
		if err := json.Unmarshal([]byte(out), &snap); err != nil || snap.Model != "gpt-4.1-mini" {
			t.Fatalf("unexpected bot snapshot json: %q err=%v", out, err)
		}
	}
	if code, _, err := runCmd("bot", "--clear"); err != nil || code != 0 || !stub.botCleared {
		t.Fatalf("bot --clear: code=%d err=%v cleared=%v", code, err, stub.botCleared)
	}

	// 3. mux diagnostics & restore-report via appport
	if code, out, err := runCmd("mux", "diagnostics"); err != nil || code != 0 || !strings.Contains(out, "d-appport") {
		t.Fatalf("mux diagnostics: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := runCmd("mux", "restore-report"); err != nil || code != 0 || !strings.Contains(out, "succeeded=2") {
		t.Fatalf("mux restore-report: code=%d err=%v out=%q", code, err, out)
	}
}
