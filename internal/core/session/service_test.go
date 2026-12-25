package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

type fakeWorkbench struct {
	mu           sync.Mutex
	root         string
	cfgFile      string
	dumpSnap     WorkbenchSnapshot
	lastUI       *WorkbenchUIState
	restoreCalls []WorkbenchSnapshot
	restoreOpts  []RestoreOptions
	restoreRes   *WorkbenchRestoreResult
	restoreErr   error
	busy         bool
	busyReason   string
	resumeMsg    string
	resumeCalls  []string
	pausedCount  int
	resumedCount int
}

func (f *fakeWorkbench) Root() string           { return f.root }
func (f *fakeWorkbench) ConfigFilePath() string { return f.cfgFile }

func (f *fakeWorkbench) NotifySessionPaused() {
	f.mu.Lock()
	f.pausedCount++
	f.mu.Unlock()
}

func (f *fakeWorkbench) NotifySessionResumed() {
	f.mu.Lock()
	f.resumedCount++
	f.mu.Unlock()
}

func (f *fakeWorkbench) DumpWorkbenchSnapshot(ui *WorkbenchUIState) WorkbenchSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ui != nil {
		cp := *ui
		f.lastUI = &cp
	}
	snap := f.dumpSnap
	if snap.Version == 0 {
		snap.Version = CurrentVersion
	}
	if snap.ProjectRoot == "" {
		snap.ProjectRoot = f.root
	}
	if len(snap.Workspaces) == 0 {
		snap.Workspaces = []LayoutSpec{
			{
				WorkspaceID: 1,
				Workspace:   "main",
				Root:        f.root,
				Tabs: []TabLayoutSpec{
					{TabID: 1, Layout: &LayoutNodeSpec{Kind: "agent"}},
				},
			},
		}
	}
	if ui != nil {
		snap.SidebarOpen = ui.SidebarOpen
		snap.SidebarWidth = ui.SidebarWidth
	}
	return snap
}

func (f *fakeWorkbench) RestoreWorkbenchSnapshotWithOptions(_ context.Context, snap WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restoreCalls = append(f.restoreCalls, snap)
	f.restoreOpts = append(f.restoreOpts, opts)
	if f.restoreErr != nil {
		return nil, f.restoreErr
	}
	if f.restoreRes != nil {
		return f.restoreRes, nil
	}
	return &WorkbenchRestoreResult{
		Workspaces:   len(snap.Workspaces),
		Tabs:         1,
		Panes:        1,
		SidebarOpen:  snap.SidebarOpen,
		SidebarWidth: snap.SidebarWidth,
	}, nil
}

func (f *fakeWorkbench) CheckBusyForRestore() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busy, f.busyReason
}

func (f *fakeWorkbench) RetryFailedRestoreItems(_ context.Context, report *RestoreReport) RestoreReport {
	if report == nil {
		return RestoreReport{}
	}
	var updated RestoreReport
	updated.MigratedFrom = report.MigratedFrom
	updated.MigrationBackup = report.MigrationBackup
	for _, it := range report.Items {
		if it.Status == "failed" && it.Retryable {
			it.Status = "succeeded"
			it.Detail = "retried"
			it.Retryable = false
		}
		updated.Add(it)
	}
	return updated
}

func (f *fakeWorkbench) ResumePrimaryAgent(resumeID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(resumeID) == "" {
		return ""
	}
	f.resumeCalls = append(f.resumeCalls, resumeID)
	if f.resumeMsg != "" {
		return f.resumeMsg
	}
	return "Resumed session " + resumeID
}

func TestDefaultSessionSnapshotPathCanonicalizesSymlinks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	realRoot := filepath.Join(dir, "real-proj")
	if err := os.MkdirAll(realRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(dir, "link-proj")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	cfgDir := filepath.Join(dir, "cfg")
	pReal := DefaultSessionSnapshotPath(cfgDir, realRoot)
	pLink := DefaultSessionSnapshotPath(cfgDir, linkRoot)
	if pReal != pLink {
		t.Fatalf("symlink path mismatch: real=%q link=%q", pReal, pLink)
	}
	if pReal != DefaultSnapshotPath(cfgDir, realRoot) {
		t.Fatalf("DefaultSnapshotPath diverged from DefaultSessionSnapshotPath")
	}
	if !strings.HasPrefix(pReal, filepath.Join(cfgDir, "sessions")+string(filepath.Separator)) || !strings.HasSuffix(pReal, ".json") {
		t.Fatalf("unexpected snapshot path format: %q", pReal)
	}
}

func TestSessionServiceStandalonePolicies(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 5, 12, 30, 45, 0, time.UTC)
	repo := NewMemoryRepository()
	wb := &fakeWorkbench{
		root:    "/workspace/demo",
		cfgFile: "/etc/dodo/config.json",
	}
	svc := NewSessionService(SessionServiceOptions{
		Workbench: wb,
		Repo:      repo,
		Clock:     fixedClock{t: now},
	})

	if got, want := svc.Path(), DefaultSessionSnapshotPath("/etc/dodo", "/workspace/demo"); got != want {
		t.Fatalf("default Path() = %q, want %q", got, want)
	}
	customPath := "/mem/demo-session.json"
	svc.SetPath(customPath)
	if svc.Path() != customPath {
		t.Fatalf("overridden Path() = %q, want %q", svc.Path(), customPath)
	}

	sideOpen := true
	svc.SetUIStateProvider(func() *WorkbenchUIState {
		return &WorkbenchUIState{SidebarOpen: &sideOpen, SidebarWidth: 34}
	})
	savedPath, snap, err := svc.Save("", nil)
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if savedPath != customPath || snap.SidebarWidth != 34 || snap.SidebarOpen == nil || !*snap.SidebarOpen {
		t.Fatalf("unexpected saved snapshot: path=%q snap=%+v", savedPath, snap)
	}

	// 1. NoSession skips restore.
	res := svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "auto"}, StartupRestoreOptions{NoSession: true})
	if res.PauseAutoSave || res.StartupToast != "" || len(wb.restoreCalls) != 0 {
		t.Fatalf("NoSession should skip restore: res=%+v calls=%d", res, len(wb.restoreCalls))
	}

	// 2. SessionRestore="off" skips unless ForceRestore=true.
	res = svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "off"}, StartupRestoreOptions{})
	if len(wb.restoreCalls) != 0 {
		t.Fatalf("SessionRestore=off should skip restore, got %d calls", len(wb.restoreCalls))
	}
	res = svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "off"}, StartupRestoreOptions{ForceRestore: true, Headless: true})
	if len(wb.restoreCalls) != 1 || wb.restoreOpts[0].AsyncViews {
		t.Fatalf("ForceRestore headless mismatch: calls=%d opts=%+v", len(wb.restoreCalls), wb.restoreOpts)
	}

	// 3. Prompt mode pauses auto-save and combines resume toast.
	res = svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "prompt"}, StartupRestoreOptions{ResumeID: "sess-9"})
	if !res.PauseAutoSave || len(wb.restoreCalls) != 1 || !strings.Contains(res.StartupToast, "Resumed session sess-9") {
		t.Fatalf("unexpected prompt+resume result: %+v", res)
	}

	// 4. Corrupt snapshot backed up with clock.Now().
	corruptRaw := []byte(`{"version":3,"workspaces":[BROKEN`)
	repo.SeedRaw(customPath, corruptRaw)
	res = svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "auto"}, StartupRestoreOptions{})
	wantBackup := fmt.Sprintf("%s.corrupt.%d", customPath, now.Unix())
	if !strings.Contains(res.StartupToast, filepath.Base(wantBackup)) {
		t.Fatalf("expected corrupt backup basename %q in toast %q", filepath.Base(wantBackup), res.StartupToast)
	}

	// 5. RestoreSnapshot error code mapping: not_found -> busy -> force ok.
	_, err = svc.RestoreSnapshot(context.Background(), "", false)
	if !appport.IsCode(err, appport.CodeNotFound) {
		t.Fatalf("expected CodeNotFound on missing snapshot, got %v", err)
	}
	if _, err := svc.SaveSnapshot(""); err != nil {
		t.Fatalf("SaveSnapshot failed: %v", err)
	}
	wb.busy = true
	wb.busyReason = "agent is running"
	_, err = svc.RestoreSnapshot(context.Background(), "", false)
	if !appport.IsCode(err, appport.CodeBusy) {
		t.Fatalf("expected CodeBusy when busy and force=false, got %v", err)
	}
	restRes, err := svc.RestoreSnapshot(context.Background(), "", true)
	if err != nil || !restRes.OK {
		t.Fatalf("expected Force restore to succeed, got res=%+v err=%v", restRes, err)
	}
	if err := svc.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if _, err := svc.Load(""); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist after Clear, got %v", err)
	}
}

func TestSessionServiceAsyncMergeRetryAndDispose(t *testing.T) {
	t.Parallel()

	repo := NewMemoryRepository()
	path := "/mem/restore-wiring.json"
	wb := &fakeWorkbench{
		root: "/proj",
		restoreRes: &WorkbenchRestoreResult{
			Workspaces: 1,
			Tabs:       1,
			Panes:      2,
			Report: RestoreReport{
				Items: []RestoreReportItem{
					{Category: "layout", ID: "ws-1", Label: "main", Status: "succeeded"},
					{Category: "layout", ID: "file-1", Label: "missing.go", Status: "failed", Detail: "missing", Retryable: true, WorkspaceID: 1, PaneID: 2, FilePath: "missing.go"},
				},
				Succeeded: 1,
				Failed:    1,
			},
		},
	}
	svc := NewSessionService(SessionServiceOptions{
		Workbench: wb,
		Repo:      repo,
		Clock:     fixedClock{t: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)},
		Path:      path,
	})
	if _, _, err := svc.Save(path, nil); err != nil {
		t.Fatalf("save snapshot: %v", err)
	}

	staleGen := svc.BeginAsyncRestoreRun()
	gen := svc.BeginAsyncRestoreRun()
	svc.RecordAsyncRestoreItem(gen, RestoreReportItem{
		Category:  "session",
		ID:        "sess-async",
		Label:     "sess-async",
		Status:    "failed",
		Detail:    "transient",
		Retryable: true,
		SessionID: "sess-async",
	})
	svc.RecordAsyncRestoreItem(staleGen, RestoreReportItem{
		Category: "session",
		ID:       "sess-stale",
		Label:    "sess-stale",
		Status:   "failed",
	})
	merged := svc.MergeSyncRestoreReport(&wb.restoreRes.Report)
	if merged.Succeeded != 1 || merged.Failed != 2 || len(merged.Items) != 3 {
		t.Fatalf("expected sync+async merged report, got %+v", merged)
	}

	st := svc.RestoreStatus()
	if st.Report == nil || st.Report.Failed != 2 {
		t.Fatalf("unexpected RestoreStatus: %+v", st)
	}
	retried, err := svc.RetryRestoreStatus(context.Background())
	if err != nil || retried.Report == nil || retried.Report.Failed != 0 || retried.Report.Succeeded != 3 {
		t.Fatalf("unexpected RetryRestoreStatus: %+v err=%v", retried, err)
	}

	// Future version populates disposal guidance & pauses auto-save.
	repo.SeedRaw(path, []byte(`{"version":999,"projectRoot":"/proj","workspaces":[]}`))
	restRes, err := svc.RestoreSnapshot(context.Background(), path, false)
	if err == nil || !restRes.PauseAutoSave || restRes.SnapshotErrorKind != "future_version" || len(restRes.DisposalOptions) == 0 {
		t.Fatalf("expected future_version disposal guidance: res=%+v err=%v", restRes, err)
	}
	disp, err := svc.DisposeSnapshot("backup_and_clear")
	if err != nil || !disp.OK || disp.PauseAutoSave || disp.BackupPath == "" {
		t.Fatalf("DisposeSnapshot failed: res=%+v err=%v", disp, err)
	}
	if wb.pausedCount == 0 || wb.resumedCount == 0 {
		t.Fatalf("expected pause/resume notifier callbacks, got paused=%d resumed=%d", wb.pausedCount, wb.resumedCount)
	}
}

func TestSessionExitErrorFormattingAndUnwrap(t *testing.T) {
	t.Parallel()
	base := errors.New("disk full")
	e := &SessionExitError{Operation: "save", Path: "/tmp/s.json", Hint: "free space", Err: base}
	if !errors.Is(e, base) {
		t.Fatalf("expected Unwrap to match base error")
	}
	if msg := e.Error(); !strings.Contains(msg, "save") || !strings.Contains(msg, "/tmp/s.json") || !strings.Contains(msg, "free space") {
		t.Fatalf("unexpected Error() string: %q", msg)
	}
}
