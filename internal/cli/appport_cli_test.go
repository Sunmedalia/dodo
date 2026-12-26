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
	lastDec appport.ReviewHunkDecision
}

func (s *stubAppPortCLI) AgentSnapshot(context.Context, string) (appport.AgentTranscriptSnapshot, error) {
	return appport.AgentTranscriptSnapshot{AgentID: "dodo", Model: "gpt-5", Mode: "auto", State: "ready"}, nil
}
func (s *stubAppPortCLI) SendPrompt(context.Context, appport.PromptRequest) error { return nil }
func (s *stubAppPortCLI) CancelAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "cancel", Message: "cancelled"}, nil
}
func (s *stubAppPortCLI) SetAgentMode(_ context.Context, _, mode string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "mode", Mode: mode}, nil
}
func (s *stubAppPortCLI) SetAgentModel(_ context.Context, _, _, model string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "model", Model: model}, nil
}
func (s *stubAppPortCLI) QueuePrompt(context.Context, string, string, bool) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "queue", Message: "queued"}, nil
}
func (s *stubAppPortCLI) ClearAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "clear", Message: "cleared"}, nil
}
func (s *stubAppPortCLI) CompactAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "compact", Message: "ok"}, nil
}
func (s *stubAppPortCLI) ListRewindPoints(context.Context, string) ([]appport.RewindPointInfo, error) {
	return []appport.RewindPointInfo{{ID: "cp1", Prompt: "p1", FilesCount: 1}}, nil
}
func (s *stubAppPortCLI) RewindAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "rewind", Message: "rewound"}, nil
}
func (s *stubAppPortCLI) ListAgentSessions(context.Context, string) ([]appport.AgentSessionSummary, error) {
	return []appport.AgentSessionSummary{{ID: "s1", Model: "gpt-5", Title: "Demo", MessageCount: 3}}, nil
}
func (s *stubAppPortCLI) ResumeAgentSession(_ context.Context, _, sid string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Op: "resume", Message: "resumed " + sid}, nil
}
func (s *stubAppPortCLI) AgentCapabilities(context.Context, string) (appport.AgentCapabilities, error) {
	return appport.AgentCapabilities{Name: "dodo", Kind: "native", SupportsResume: true, SupportsCompact: true, SupportsRewind: true}, nil
}

func (s *stubAppPortCLI) ListPermissions(context.Context, string) ([]appport.PermissionItem, error) {
	return []appport.PermissionItem{{ID: "perm-1", WorkspaceID: 1, PaneID: 1, AgentName: "dodo", ToolName: "Bash", Title: "Run tests"}}, nil
}
func (s *stubAppPortCLI) ResolvePermission(_ context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	return appport.ApprovalResult{Applied: true, WorkspaceID: 1, PaneID: 1, PermissionID: dec.PermissionID, Decision: dec.Decision}, nil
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
	return appport.DiagnosticsSummary{Version: "0.1.6", DaemonID: "d-appport", ProjectName: "dodo", Workspaces: 1}, nil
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
					Agent:       stub,
					Approvals:   stub,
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

	// 2. mux agent snapshot & capabilities
	if code, out, err := runCmd("mux", "agent", "snapshot", "--json"); err != nil || code != 0 {
		t.Fatalf("mux agent snapshot: code=%d err=%v out=%q", code, err, out)
	} else {
		var snap appport.AgentTranscriptSnapshot
		if err := json.Unmarshal([]byte(out), &snap); err != nil || snap.Model != "gpt-5" {
			t.Fatalf("unexpected agent snapshot json: %q err=%v", out, err)
		}
	}
	if code, out, err := runCmd("mux", "agent", "capabilities"); err != nil || code != 0 || !strings.Contains(out, "native") {
		t.Fatalf("mux agent capabilities: code=%d err=%v out=%q", code, err, out)
	}

	// 3. mux permissions, approve, diagnostics, restore-report via appport
	if code, out, err := runCmd("mux", "permissions"); err != nil || code != 0 || !strings.Contains(out, "perm-1") {
		t.Fatalf("mux permissions: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := runCmd("mux", "approve", "--allow", "perm-1"); err != nil || code != 0 || !strings.Contains(out, "allow_once") {
		t.Fatalf("mux approve: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := runCmd("mux", "diagnostics"); err != nil || code != 0 || !strings.Contains(out, "d-appport") {
		t.Fatalf("mux diagnostics: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := runCmd("mux", "restore-report"); err != nil || code != 0 || !strings.Contains(out, "succeeded=2") {
		t.Fatalf("mux restore-report: code=%d err=%v out=%q", code, err, out)
	}
}
