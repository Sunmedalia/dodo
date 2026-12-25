package tui

import (
	"strings"
	"testing"

	"dodo/internal/core"
)

func TestRestoreReportModalDisplaysBoundariesAndDisposalActions(t *testing.T) {
	a, screen, _, _ := newTestApp(t, 120, 32)
	rep := &core.RestoreReport{
		Succeeded:          2,
		Failed:             1,
		NeedsVerifyWorkers: 1,
		Items: []core.RestoreReportItem{
			{Category: "layout", ID: "ws-1", Label: "main", Status: "succeeded"},
			{Category: "session", ID: "s-1", Label: "sess-1", Status: "failed", Detail: "io err", Retryable: true},
			{Category: "worker", ID: "d-1", Label: "run-1/t-1 (codex)", Status: "needs_verify"},
		},
	}
	a.modalCtrl.openRestoreReportModal(rep, []string{"Keep snapshot intact (auto-save paused)"}, "Snapshot needs attention")
	a.Draw()
	txt := screenText(screen)
	if !strings.Contains(txt, "Session Restore & Snapshot Status") {
		t.Fatalf("missing modal title in screen:\n%s", txt)
	}
	if !strings.Contains(txt, "Retry Failed Restore Items") {
		t.Fatalf("missing retry action in screen:\n%s", txt)
	}
	if !strings.Contains(txt, "Backup & Clear Snapshot") {
		t.Fatalf("missing disposal action in screen:\n%s", txt)
	}
	if !shouldPromptStartupRestoreModal(rep, nil) {
		t.Fatalf("expected shouldPromptStartupRestoreModal true for failed/needs_verify report")
	}
	if shouldPromptStartupRestoreModal(&core.RestoreReport{Succeeded: 2}, nil) {
		t.Fatalf("expected shouldPromptStartupRestoreModal false for clean report")
	}
}
