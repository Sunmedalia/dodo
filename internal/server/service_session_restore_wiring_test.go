package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
	"dodo/internal/server/muxrpc"
)

func TestSessionServiceRestoreAsyncMergeAndRPCRetryDispose(t *testing.T) {
	t.Parallel()

	repo := session.NewMemoryRepository()
	path := "/mem/restore-wiring.json"
	wb := &fakeSessionWorkbench{
		root: "/proj",
		restoreRes: &core.WorkbenchRestoreResult{
			Workspaces: 1,
			Tabs:       1,
			Panes:      2,
			Report: core.RestoreReport{
				Items: []core.RestoreReportItem{
					{Category: "layout", ID: "ws-1", Label: "main", Status: "succeeded"},
					{Category: "layout", ID: "file-1", Label: "missing.go", Status: "failed", Detail: "missing", Retryable: true, WorkspaceID: 1, PaneID: 2, FilePath: "missing.go"},
				},
				Succeeded: 1,
				Failed:    1,
			},
		},
	}
	svc := core.NewSessionService(core.SessionServiceOptions{
		Workbench: wb,
		Repo:      repo,
		Clock:     fixedClock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)},
		Path:      path,
	})

	// Seed a valid v3 snapshot.
	if _, _, err := svc.Save(path, nil); err != nil {
		t.Fatalf("save snapshot: %v", err)
	}

	// Simulate an async restore item arriving during RestoreStartup before merge.
	staleGen := svc.BeginAsyncRestoreRun()
	gen := svc.BeginAsyncRestoreRun()
	svc.RecordAsyncRestoreItem(gen, core.RestoreReportItem{
		Category:  "session",
		ID:        "sess-async",
		Label:     "sess-async",
		Status:    "failed",
		Detail:    "transient",
		Retryable: true,
		SessionID: "sess-async",
	})
	// Stale generation item from an older restore run must be ignored.
	svc.RecordAsyncRestoreItem(staleGen, core.RestoreReportItem{
		Category: "session",
		ID:       "sess-stale",
		Label:    "sess-stale",
		Status:   "failed",
	})
	merged := svc.MergeSyncRestoreReport(&wb.restoreRes.Report)
	if merged.Succeeded != 1 || merged.Failed != 2 || len(merged.Items) != 3 {
		t.Fatalf("expected sync+async merged report (1 ok, 2 failed), got %+v", merged)
	}

	// RestoreReport RPC returns the merged report.
	sessRPC := muxrpc.NewSessionHandler(svc)
	statusResp, err := sessRPC.RestoreReport()
	if err != nil {
		t.Fatalf("RestoreReport: %v", err)
	}
	if statusResp.Report == nil || statusResp.Report.Failed != 2 {
		t.Fatalf("unexpected RestoreReport response: %+v", statusResp)
	}

	// RetryRestore RPC retries retryable items and updates stored report.
	retryResp, err := sessRPC.RetryRestore(context.Background())
	if err != nil {
		t.Fatalf("RetryRestore: %v", err)
	}
	if retryResp.Report == nil || retryResp.Report.Failed != 0 || retryResp.Report.Succeeded != 3 {
		t.Fatalf("expected all failed items retried to succeeded, got %+v", retryResp.Report)
	}

	// Future version snapshot produces structured disposal options in RPC payload.
	futureRaw := []byte(`{"version":999,"projectRoot":"/proj","workspaces":[]}`)
	repo.SeedRaw(path, futureRaw)
	_, err = sessRPC.RestoreSession(context.Background(), daemon.MuxSessionSnapshotRequest{Path: path})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || len(ce.Payload) == 0 {
		t.Fatalf("expected ControlError with structured payload, got %v", err)
	}
	var snapResp daemon.MuxSessionSnapshotResponse
	if err := json.Unmarshal(ce.Payload, &snapResp); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if !snapResp.PauseAutoSave || snapResp.SnapshotErrorKind != "future_version" || len(snapResp.DisposalOptions) == 0 {
		t.Fatalf("expected future_version disposal payload, got %+v", snapResp)
	}
	if opts := svc.LastDisposalOptions(); len(opts) == 0 {
		t.Fatalf("expected LastDisposalOptions populated")
	}

	// Dispose backup_and_clear creates backup, removes original, and unpauses auto-save.
	dispResp, err := sessRPC.DisposeSession(daemon.MuxSessionDisposeRequest{Action: "backup_and_clear"})
	if err != nil {
		t.Fatalf("DisposeSession backup_and_clear: %v", err)
	}
	if !dispResp.OK || dispResp.PauseAutoSave || dispResp.BackupPath == "" {
		t.Fatalf("unexpected DisposeSession response: %+v", dispResp)
	}
	if len(svc.LastDisposalOptions()) != 0 {
		t.Fatalf("expected disposal options cleared after dispose")
	}

	// Prompt mode records disposal options and pauses auto-save.
	if _, _, err := svc.Save(path, nil); err != nil {
		t.Fatalf("re-save snapshot: %v", err)
	}
	cfg := config.Config{SessionRestore: "prompt"}
	startup := svc.RestoreStartup(context.Background(), cfg, StartupRestoreOptions{})
	if !startup.PauseAutoSave || len(startup.DisposalOptions) == 0 {
		t.Fatalf("expected prompt mode to populate disposal options, got %+v", startup)
	}
}

type retryWorkbench struct {
	*fakeSessionWorkbench
	duringRetry func()
}

func (w *retryWorkbench) RetryFailedRestoreItems(ctx context.Context, report *core.RestoreReport) core.RestoreReport {
	w.duringRetry()
	return w.fakeSessionWorkbench.RetryFailedRestoreItems(ctx, report)
}

func TestRestoreRetryPreservesNewerItemsAndReports(t *testing.T) {
	for _, replace := range []bool{false, true} {
		wb := &retryWorkbench{fakeSessionWorkbench: &fakeSessionWorkbench{}}
		svc := core.NewSessionService(core.SessionServiceOptions{Workbench: wb})
		gen := svc.BeginAsyncRestoreRun()
		svc.RecordAsyncRestoreItem(gen, core.RestoreReportItem{ID: "old", Status: "failed", Retryable: true})
		wb.duringRetry = func() {
			if replace {
				gen = svc.BeginAsyncRestoreRun()
			}
			svc.RecordAsyncRestoreItem(gen, core.RestoreReportItem{ID: "late", Status: "failed", Retryable: true})
		}
		got, err := svc.RetryFailedRestore(t.Context())
		report := svc.LastRestoreReport()
		if report == nil || report.Failed != 1 || report.Items[len(report.Items)-1].ID != "late" {
			t.Fatalf("lost newer results during retry (replace=%v): %+v", replace, report)
		}
		if replace {
			if err == nil || len(report.Items) != 1 {
				t.Fatalf("superseded retry: %+v, %v", report, err)
			}
		} else if err != nil || got.Succeeded != 1 || got.Failed != 1 || report.Succeeded != 1 {
			t.Fatalf("expected merged results, got %+v, %v", got, err)
		}
	}
}
