package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
	"dodo/internal/server/muxrpc"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

type fakeSessionWorkbench struct {
	mu           sync.Mutex
	root         string
	cfgFile      string
	dumpSnap     daemon.WorkbenchSnapshot
	lastUI       *core.WorkbenchUIState
	restoreCalls []daemon.WorkbenchSnapshot
	restoreOpts  []core.RestoreOptions
	restoreRes   *core.WorkbenchRestoreResult
	restoreErr   error
	busy         bool
	busyReason   string
	resumeMsg    string
	resumeCalls  []string
}

func (f *fakeSessionWorkbench) Root() string           { return f.root }
func (f *fakeSessionWorkbench) ConfigFilePath() string { return f.cfgFile }

func (f *fakeSessionWorkbench) DumpWorkbenchSnapshot(ui *core.WorkbenchUIState) daemon.WorkbenchSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ui != nil {
		cp := *ui
		f.lastUI = &cp
	}
	snap := f.dumpSnap
	if snap.Version == 0 {
		snap.Version = core.WorkbenchSnapshotVersion
	}
	if snap.ProjectRoot == "" {
		snap.ProjectRoot = f.root
	}
	if len(snap.Workspaces) == 0 {
		snap.Workspaces = []daemon.MuxLayoutSpec{
			{
				WorkspaceID: 1,
				Workspace:   "main",
				Root:        f.root,
				Tabs: []daemon.MuxTabLayoutSpec{
					{TabID: 1, Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent"}},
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

func (f *fakeSessionWorkbench) RestoreWorkbenchSnapshotWithOptions(_ context.Context, snap daemon.WorkbenchSnapshot, opts core.RestoreOptions) (*core.WorkbenchRestoreResult, error) {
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
	return &core.WorkbenchRestoreResult{
		Workspaces:   len(snap.Workspaces),
		Tabs:         1,
		Panes:        1,
		SidebarOpen:  snap.SidebarOpen,
		SidebarWidth: snap.SidebarWidth,
	}, nil
}

func (f *fakeSessionWorkbench) CheckBusyForRestore() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busy, f.busyReason
}

func (f *fakeSessionWorkbench) RetryFailedRestoreItems(_ context.Context, report *core.RestoreReport) core.RestoreReport {
	if report == nil {
		return core.RestoreReport{}
	}
	var updated core.RestoreReport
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

func (f *fakeSessionWorkbench) ResumePrimaryAgent(resumeID string) string {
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

func TestSessionServiceStandalonePolicies(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 5, 12, 30, 45, 0, time.UTC)
	repo := session.NewMemoryRepository()
	wb := &fakeSessionWorkbench{
		root:    "/workspace/demo",
		cfgFile: "/etc/dodo/config.json",
	}
	svc := core.NewSessionService(core.SessionServiceOptions{
		Workbench: wb,
		Repo:      repo,
		Clock:     fixedClock{t: now},
	})

	// Default path uses cfgDir + projectRoot and matches daemon.DefaultSessionSnapshotPath; SetPath overrides it.
	defaultPath := svc.Path()
	wantDefault := core.DefaultSessionSnapshotPath("/etc/dodo", "/workspace/demo")
	if defaultPath != wantDefault {
		t.Fatalf("default Path() = %q, want %q", defaultPath, wantDefault)
	}
	if daemonDefault := daemon.DefaultSessionSnapshotPath("/etc/dodo", "/workspace/demo"); wantDefault != daemonDefault {
		t.Fatalf("DefaultSessionSnapshotPath parity mismatch: session=%q daemon=%q", wantDefault, daemonDefault)
	}
	customPath := "/mem/demo-session.json"
	svc.SetPath(customPath)
	if svc.Path() != customPath {
		t.Fatalf("overridden Path() = %q, want %q", svc.Path(), customPath)
	}

	// Save uses UI state provider when ui == nil and persists via repo.
	sideOpen := true
	svc.SetUIStateProvider(func() *core.WorkbenchUIState {
		return &core.WorkbenchUIState{SidebarOpen: &sideOpen, SidebarWidth: 34}
	})
	savedPath, snap, err := svc.Save("", nil)
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if savedPath != customPath || snap.SidebarWidth != 34 || snap.SidebarOpen == nil || !*snap.SidebarOpen {
		t.Fatalf("unexpected saved snapshot: path=%q snap=%+v", savedPath, snap)
	}

	// 1. NoSession skips restore completely.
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
	if res.SidebarWidth != 34 || !strings.Contains(res.StartupToast, "Restored session") {
		t.Fatalf("unexpected ForceRestore result: %+v", res)
	}

	// 3. SessionRestore="prompt" pauses auto-save and does not call restore.
	res = svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "prompt"}, StartupRestoreOptions{ResumeID: "sess-9"})
	if !res.PauseAutoSave || len(wb.restoreCalls) != 1 {
		t.Fatalf("prompt mode should pause auto-save without restoring: res=%+v calls=%d", res, len(wb.restoreCalls))
	}
	if !strings.Contains(res.StartupToast, "Restore Last Snapshot") || !strings.Contains(res.StartupToast, "Resumed session sess-9") {
		t.Fatalf("unexpected prompt+resume toast: %q", res.StartupToast)
	}

	// 4. Restore failure pauses auto-save, surfaces error, and leaves snapshot intact.
	wb.restoreErr = errors.New("broken pane spec")
	res = svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "auto"}, StartupRestoreOptions{})
	wb.restoreErr = nil
	if !res.PauseAutoSave || !strings.Contains(res.StartupToast, "broken pane spec") {
		t.Fatalf("expected restore failure to pause auto-save and report error, got %+v", res)
	}
	if _, err := svc.Load(""); err != nil {
		t.Fatalf("failed startup restore must preserve saved snapshot, got %v", err)
	}

	// 5. Corrupt snapshot is backed up at clock.Now() and backup contents remain readable.
	corruptRaw := []byte(`{"version":3,"workspaces":[BROKEN`)
	repo.SeedRaw(customPath, corruptRaw)
	res = svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "auto"}, StartupRestoreOptions{})
	wantBackup := fmt.Sprintf("%s.corrupt.%d", customPath, now.Unix())
	if !strings.Contains(res.StartupToast, filepath.Base(wantBackup)) {
		t.Fatalf("expected corrupt backup basename %q in toast %q", filepath.Base(wantBackup), res.StartupToast)
	}
	gotBackupRaw, err := repo.ReadRaw(wantBackup)
	if err != nil {
		t.Fatalf("corrupt backup %q must be readable: %v", wantBackup, err)
	}
	if string(gotBackupRaw) != string(corruptRaw) {
		t.Fatalf("corrupt backup payload mismatch: got %q want %q", gotBackupRaw, corruptRaw)
	}

	// 6. RPC RestoreSession returns not_found when absent, busy when active, and succeeds with Force.
	sessRPC := muxrpc.NewSessionHandler(svc)
	_, err = sessRPC.RestoreSession(context.Background(), daemon.MuxSessionSnapshotRequest{})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlNotFound {
		t.Fatalf("expected CodeControlNotFound on missing snapshot, got %v", err)
	}
	if _, err := sessRPC.SaveSession(daemon.MuxSessionSnapshotRequest{}); err != nil {
		t.Fatalf("SaveSession failed: %v", err)
	}
	wb.busy = true
	wb.busyReason = "agent is running"
	_, err = sessRPC.RestoreSession(context.Background(), daemon.MuxSessionSnapshotRequest{Force: false})
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlBusy {
		t.Fatalf("expected CodeControlBusy when busy and force=false, got %v", err)
	}
	restResp, err := sessRPC.RestoreSession(context.Background(), daemon.MuxSessionSnapshotRequest{Force: true})
	if err != nil || !restResp.OK {
		t.Fatalf("expected Force restore to succeed, got resp=%+v err=%v", restResp, err)
	}
	if err := svc.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if _, err := svc.Load(""); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist after Clear, got %v", err)
	}
}

func TestSessionRestoreCrossDrivers(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repo := session.NewMemoryRepository()
	snapPath := "/mem/cross-driver-session.json"

	// Producer saves a 2-tab layout with UI state once via direct RPC.
	srcMgr := newTestManager(core.ManagerOptions{
		Root:        root,
		SkipTermPTY: true,
		SessionRepo: repo,
	})
	defer srcMgr.Close()
	srcMgr.SetSessionSnapshotPath(snapPath)
	sideOpen := false
	srcMgr.SetUIStateProvider(func() *core.WorkbenchUIState {
		return &core.WorkbenchUIState{SidebarOpen: &sideOpen, SidebarWidth: 28}
	})
	if srcMgr.NewWorkspaceTabWithKind(core.PaneFiles) == nil {
		t.Fatal("NewWorkspaceTabWithKind(PaneFiles) returned nil")
	}

	savePayload, _ := json.Marshal(daemon.MuxSessionSnapshotRequest{})
	rawSave, err := srcMgr.HandleControlRPC(context.Background(), daemon.ActionMuxSaveSession, savePayload)
	if err != nil {
		t.Fatalf("direct mux.save-session failed: %v", err)
	}
	var saveResp daemon.MuxSessionSnapshotResponse
	if err := json.Unmarshal(rawSave, &saveResp); err != nil || !saveResp.OK || saveResp.Tabs != 2 {
		t.Fatalf("unexpected direct save response: raw=%s err=%v", rawSave, err)
	}

	// Driver 1: Direct RPC (`mux.restore-session`).
	rpcMgr := newTestManager(core.ManagerOptions{Root: root, SkipTermPTY: true, SessionRepo: repo})
	defer rpcMgr.Close()
	rpcMgr.SetSessionSnapshotPath(snapPath)
	restPayload, _ := json.Marshal(daemon.MuxSessionSnapshotRequest{Force: true})
	rawRest, err := rpcMgr.HandleControlRPC(context.Background(), daemon.ActionMuxRestoreSession, restPayload)
	if err != nil {
		t.Fatalf("direct mux.restore-session failed: %v", err)
	}
	var rpcResp daemon.MuxSessionSnapshotResponse
	if err := json.Unmarshal(rawRest, &rpcResp); err != nil || !rpcResp.OK || rpcResp.Tabs != 2 {
		t.Fatalf("direct RPC restore mismatch: raw=%s err=%v", rawRest, err)
	}

	// Driver 2: `mux.batch` invoking `mux.restore-session`.
	batchMgr := newTestManager(core.ManagerOptions{Root: root, SkipTermPTY: true, SessionRepo: repo})
	defer batchMgr.Close()
	batchMgr.SetSessionSnapshotPath(snapPath)
	batchResp, err := batchMgr.muxBatch(context.Background(), daemon.MuxBatchRequest{
		StopOnError: true,
		Items: []daemon.MuxBatchItem{
			{Action: daemon.ActionMuxRestoreSession, Payload: restPayload},
			{Action: daemon.ActionMuxList},
		},
	})
	if err != nil || !batchResp.OK || len(batchResp.Results) != 2 || !batchResp.Results[0].OK || !batchResp.Results[1].OK {
		t.Fatalf("mux.batch restore failed: resp=%+v err=%v", batchResp, err)
	}
	if _, tabs := batchMgr.WorkspaceTabs(); len(tabs) != 2 {
		t.Fatalf("mux.batch restore tabs = %d, want 2", len(tabs))
	}

	// Driver 3: TUI service path (`Sessions().Load` + `Sessions().Restore`).
	tuiMgr := newTestManager(core.ManagerOptions{Root: root, SkipTermPTY: true, SessionRepo: repo})
	defer tuiMgr.Close()
	tuiMgr.SetSessionSnapshotPath(snapPath)
	loaded, err := tuiMgr.Sessions().Load("")
	if err != nil {
		t.Fatalf("TUI Sessions().Load failed: %v", err)
	}
	tuiRes, err := tuiMgr.Sessions().Restore(context.Background(), loaded)
	if err != nil || tuiRes.Tabs != 2 || tuiRes.SidebarWidth != 28 || tuiRes.SidebarOpen == nil || *tuiRes.SidebarOpen {
		t.Fatalf("TUI Sessions().Restore mismatch: res=%+v err=%v", tuiRes, err)
	}

	// Driver 4: Headless DaemonHost startup (`RestoreStartupSession`).
	headlessMgr := newTestManager(core.ManagerOptions{Root: root, SkipTermPTY: true, SessionRepo: repo})
	defer headlessMgr.Close()
	headlessMgr.SetSessionSnapshotPath(snapPath)
	startup := RestoreStartupSession(context.Background(), headlessMgr.WorkspaceManager, config.Config{SessionRestore: "auto"}, StartupRestoreOptions{Headless: true})
	_, headlessTabs := headlessMgr.WorkspaceTabs()
	if startup.PauseAutoSave || startup.SidebarWidth != 28 || len(headlessTabs) != 2 {
		t.Fatalf("headless startup restore mismatch: res=%+v tabs=%d", startup, len(headlessTabs))
	}
}

type sessionTestControlServer struct {
	mu           sync.Mutex
	shutdownCh   chan struct{}
	reloadCh     chan struct{}
	controlFn    func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)
	subscribeFn  func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error
	shutdownFn   func(opts daemon.ShutdownOptions) error
	stateUpdates []daemon.StateSnapshot
}

func newSessionTestControlServer() *sessionTestControlServer {
	return &sessionTestControlServer{
		shutdownCh: make(chan struct{}),
		reloadCh:   make(chan struct{}),
	}
}

func (s *sessionTestControlServer) SetControlHandler(fn func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)) {
	s.mu.Lock()
	s.controlFn = fn
	s.mu.Unlock()
}

func (s *sessionTestControlServer) SetSubscribeHandler(fn func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error) {
	s.mu.Lock()
	s.subscribeFn = fn
	s.mu.Unlock()
}

func (s *sessionTestControlServer) SetShutdownOptionsHandler(fn func(opts daemon.ShutdownOptions) error) {
	s.mu.Lock()
	s.shutdownFn = fn
	s.mu.Unlock()
}

func (s *sessionTestControlServer) UpdateState(st daemon.StateSnapshot) {
	s.mu.Lock()
	s.stateUpdates = append(s.stateUpdates, st)
	s.mu.Unlock()
}

func (s *sessionTestControlServer) ShutdownCh() <-chan struct{} { return s.shutdownCh }
func (s *sessionTestControlServer) ReloadCh() <-chan struct{}   { return s.reloadCh }

type sessionTestWorkbench struct {
	root        string
	snapPath    string
	rev         atomic.Uint64
	saveFn      func(path string, ui *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error)
	clearFn     func() error
	restoredFn  func()
	reloadCount atomic.Int32
}

func (w *sessionTestWorkbench) Root() string { return w.root }
func (w *sessionTestWorkbench) SessionSnapshotPath() string {
	if w.snapPath != "" {
		return w.snapPath
	}
	return w.root + "/session.json"
}
func (w *sessionTestWorkbench) GlobalStats() core.GlobalStats { return core.GlobalStats{Workspaces: 1} }
func (w *sessionTestWorkbench) StructuralRevision() uint64    { return w.rev.Load() }
func (w *sessionTestWorkbench) ResumeOrchestration()          {}
func (w *sessionTestWorkbench) ReloadConfig(_ config.Config)  { w.reloadCount.Add(1) }
func (w *sessionTestWorkbench) SetSessionRestoredHandler(fn func()) {
	w.restoredFn = fn
}
func (w *sessionTestWorkbench) HandleControlRPC(_ context.Context, _ string, _ json.RawMessage) (json.RawMessage, error) {
	return nil, nil
}
func (w *sessionTestWorkbench) HandleSubscribeRPC(_ context.Context, _ json.RawMessage, _ func(json.RawMessage) error) error {
	return nil
}
func (w *sessionTestWorkbench) SaveWorkbenchSnapshot(path string, ui *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
	if w.saveFn != nil {
		return w.saveFn(path, ui)
	}
	return path, daemon.WorkbenchSnapshot{}, nil
}
func (w *sessionTestWorkbench) ClearSessionSnapshot() error {
	if w.clearFn != nil {
		return w.clearFn()
	}
	return nil
}

func TestDaemonHostConcurrentAutoSaverAndShutdownRaces(t *testing.T) {
	t.Parallel()

	sampleSnap := func(root string) daemon.WorkbenchSnapshot {
		return daemon.WorkbenchSnapshot{
			Version:     core.WorkbenchSnapshotVersion,
			ProjectRoot: root,
			Workspaces: []daemon.MuxLayoutSpec{
				{
					WorkspaceID: 1,
					Workspace:   "main",
					Root:        root,
					Tabs:        []daemon.MuxTabLayoutSpec{{TabID: 1, Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent"}}},
				},
			},
		}
	}

	t.Run("SaveErrorSurfaced", func(t *testing.T) {
		t.Parallel()
		var errCount atomic.Int32
		var shouldFail atomic.Bool
		shouldFail.Store(true)
		var savedCount atomic.Int32
		wb := &sessionTestWorkbench{
			root: "/mem/err",
			saveFn: func(path string, _ *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
				if shouldFail.Load() {
					return path, daemon.WorkbenchSnapshot{}, errors.New("disk full")
				}
				savedCount.Add(1)
				return path, sampleSnap("/mem/err"), nil
			},
		}
		errCh := make(chan error, 8)
		host := NewDaemonHost(DaemonHostOptions{
			Workbench:        wb,
			Server:           newSessionTestControlServer(),
			SessionAutoSave:  true,
			AutoSaveDebounce: 5 * time.Millisecond,
			AutoSavePeriodic: 15 * time.Millisecond,
			UI: DaemonUIHooks{
				OnSessionSaveError: func(err error) {
					errCount.Add(1)
					select {
					case errCh <- err:
					default:
					}
				},
			},
		})
		host.StartSessionAutoSave()
		host.MarkSessionDirty()

		select {
		case err := <-errCh:
			if !strings.Contains(err.Error(), "disk full") {
				t.Fatalf("unexpected save error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for OnSessionSaveError callback")
		}

		// Recovering write succeeds on final StopAndFlush.
		shouldFail.Store(false)
		host.SetPreserveSnapshotOnExit()
		host.FinishSessionAutoSave()
		if errCount.Load() == 0 || savedCount.Load() == 0 {
			t.Fatalf("expected surfaced error and final recovered save: errs=%d saves=%d", errCount.Load(), savedCount.Load())
		}
	})

	t.Run("NoSessionDoesNotTouchExistingSnapshot", func(t *testing.T) {
		t.Parallel()
		repo := session.NewMemoryRepository()
		snapPath := "/mem/no-session.json"
		initial := sampleSnap("/mem/no-session")
		initial.NextPaneID = 42
		if err := repo.Save(snapPath, initial); err != nil {
			t.Fatal(err)
		}
		var saveCalls atomic.Int32
		var clearCalls atomic.Int32
		wb := &sessionTestWorkbench{
			root: "/mem/no-session",
			saveFn: func(string, *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
				saveCalls.Add(1)
				return snapPath, sampleSnap("/mem/no-session"), nil
			},
			clearFn: func() error {
				clearCalls.Add(1)
				return repo.Remove(snapPath)
			},
		}
		sigCh := make(chan os.Signal, 1)
		host := NewDaemonHost(DaemonHostOptions{
			Workbench:       wb,
			Server:          newSessionTestControlServer(),
			SessionAutoSave: false, // --no-session
			TermSignals:     sigCh,
		})
		done := make(chan error, 1)
		go func() { done <- host.RunHeadless(context.Background()) }()

		wb.rev.Add(1)
		host.Notify()
		time.Sleep(15 * time.Millisecond)
		sigCh <- syscall.SIGTERM

		if err := <-done; err != nil {
			t.Fatalf("RunHeadless error: %v", err)
		}
		if saveCalls.Load() != 0 || clearCalls.Load() != 0 {
			t.Fatalf("--no-session must not save or clear snapshot on SIGTERM: saves=%d clears=%d", saveCalls.Load(), clearCalls.Load())
		}
		got, err := repo.Load(snapPath)
		if err != nil || got.NextPaneID != 42 {
			t.Fatalf("existing snapshot modified under --no-session: got=%+v err=%v", got, err)
		}
	})

	t.Run("ExplicitClearNeverRecreatedByLateWrite", func(t *testing.T) {
		t.Parallel()
		repo := session.NewMemoryRepository()
		snapPath := "/mem/clear-race.json"
		if err := repo.Save(snapPath, sampleSnap("/mem/clear-race")); err != nil {
			t.Fatal(err)
		}
		saveEntered := make(chan struct{}, 1)
		releaseSave := make(chan struct{})
		var firstSave atomic.Bool
		wb := &sessionTestWorkbench{
			root: "/mem/clear-race",
			saveFn: func(_ string, _ *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
				if firstSave.CompareAndSwap(false, true) {
					saveEntered <- struct{}{}
					<-releaseSave
				}
				snap := sampleSnap("/mem/clear-race")
				return snapPath, snap, repo.Save(snapPath, snap)
			},
			clearFn: func() error {
				return repo.Remove(snapPath)
			},
		}
		srv := newSessionTestControlServer()
		host := NewDaemonHost(DaemonHostOptions{
			Workbench:        wb,
			Server:           srv,
			SessionAutoSave:  true,
			AutoSaveDebounce: 2 * time.Millisecond,
			AutoSavePeriodic: 5 * time.Millisecond,
		})
		done := make(chan error, 1)
		go func() { done <- host.RunHeadless(context.Background()) }()

		// Wait until a background save is actively in-flight.
		host.MarkSessionDirty()
		select {
		case <-saveEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("background save never started")
		}

		// Concurrently hammer MarkSessionDirty while requesting explicit shutdown (KeepSession=false).
		var hammerWG sync.WaitGroup
		stopHammer := make(chan struct{})
		hammerWG.Add(1)
		go func() {
			defer hammerWG.Done()
			for {
				select {
				case <-stopHammer:
					return
				default:
					host.MarkSessionDirty()
				}
			}
		}()

		host.RequestShutdown(false)
		time.Sleep(10 * time.Millisecond)
		close(releaseSave)

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("RunHeadless error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("RunHeadless did not finish after clear shutdown")
		}
		close(stopHammer)
		hammerWG.Wait()

		// Even late MarkSessionDirty calls after exit must never recreate the cleared snapshot.
		host.MarkSessionDirty()
		time.Sleep(25 * time.Millisecond)
		if _, err := repo.Load(snapPath); !os.IsNotExist(err) {
			t.Fatalf("cleared snapshot was recreated by a late write: err=%v", err)
		}
	})

	t.Run("KeepSessionAndSIGTERMFlushAndPreserve", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			trigger func(h *DaemonHost, sigCh chan os.Signal)
		}{
			{
				name: "KeepSessionShutdown",
				trigger: func(h *DaemonHost, _ chan os.Signal) {
					h.RequestShutdown(true)
				},
			},
			{
				name: "SIGTERM",
				trigger: func(_ *DaemonHost, sigCh chan os.Signal) {
					sigCh <- syscall.SIGTERM
				},
			},
		} {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				repo := session.NewMemoryRepository()
				snapPath := "/mem/" + tc.name + ".json"
				var savedSeq atomic.Int32
				wb := &sessionTestWorkbench{
					root: "/mem/" + tc.name,
					saveFn: func(_ string, _ *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
						snap := sampleSnap("/mem/" + tc.name)
						snap.NextPaneID = int(savedSeq.Add(1))
						return snapPath, snap, repo.Save(snapPath, snap)
					},
					clearFn: func() error {
						return repo.Remove(snapPath)
					},
				}
				sigCh := make(chan os.Signal, 1)
				host := NewDaemonHost(DaemonHostOptions{
					Workbench:        wb,
					Server:           newSessionTestControlServer(),
					SessionAutoSave:  true,
					AutoSaveDebounce: time.Hour, // verify final flush writes even if debounce hasn't fired
					AutoSavePeriodic: time.Hour,
					TermSignals:      sigCh,
				})
				done := make(chan error, 1)
				go func() { done <- host.RunHeadless(context.Background()) }()

				// Give RunHeadless a moment to enter its select loop, then trigger shutdown.
				time.Sleep(15 * time.Millisecond)
				tc.trigger(host, sigCh)

				select {
				case err := <-done:
					if err != nil {
						t.Fatalf("RunHeadless error: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("RunHeadless did not exit for %s", tc.name)
				}
				got, err := repo.Load(snapPath)
				if err != nil || got.NextPaneID == 0 {
					t.Fatalf("expected flushed snapshot preserved for %s, got snap=%+v err=%v", tc.name, got, err)
				}
			})
		}
	})

	t.Run("FinalExitSaveAndClearErrorsReportedOnceWithPathAndHint", func(t *testing.T) {
		t.Parallel()

		// 1. Final flush save failure on SIGTERM / keep-session surfaces once with path & hint.
		saveErr := errors.New("ENOSPC: no space left on device")
		var bgErrCalls atomic.Int32
		var exitErrCalls atomic.Int32
		wbSaveFail := &sessionTestWorkbench{
			root:     "/mem/save-fail",
			snapPath: "/mem/save-fail/session.json",
			saveFn: func(path string, _ *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
				return path, daemon.WorkbenchSnapshot{}, saveErr
			},
		}
		sigCh := make(chan os.Signal, 1)
		hostSave := NewDaemonHost(DaemonHostOptions{
			Workbench:        wbSaveFail,
			Server:           newSessionTestControlServer(),
			SessionAutoSave:  true,
			AutoSaveDebounce: time.Hour,
			AutoSavePeriodic: time.Hour,
			TermSignals:      sigCh,
			UI: DaemonUIHooks{
				OnSessionSaveError: func(error) { bgErrCalls.Add(1) },
				OnSessionExitError: func(*core.SessionExitError) { exitErrCalls.Add(1) },
			},
		})
		done := make(chan error, 1)
		go func() { done <- hostSave.RunHeadless(context.Background()) }()
		time.Sleep(15 * time.Millisecond)
		sigCh <- syscall.SIGTERM

		runErr := <-done
		var exitErr *core.SessionExitError
		if !errors.As(runErr, &exitErr) || !errors.Is(runErr, saveErr) {
			t.Fatalf("expected wrapped SessionExitError(ENOSPC), got %v", runErr)
		}
		if exitErr.Operation != "save" || exitErr.Path != "/mem/save-fail/session.json" || exitErr.Hint == "" {
			t.Fatalf("unexpected SessionExitError metadata: %+v", exitErr)
		}
		if got := hostSave.LastSessionExitError(); got != exitErr {
			t.Fatalf("LastSessionExitError() = %+v, want %+v", got, exitErr)
		}
		// Repeat FinishSessionAutoSave must be idempotent and never report twice.
		if repeatErr := hostSave.FinishSessionAutoSave(); repeatErr != runErr {
			t.Fatalf("repeat FinishSessionAutoSave() = %v, want %v", repeatErr, runErr)
		}
		if bgErrCalls.Load() != 0 || exitErrCalls.Load() != 1 {
			t.Fatalf("expected single report (bg=0 exit=1), got bg=%d exit=%d", bgErrCalls.Load(), exitErrCalls.Load())
		}

		// 2. Explicit clear failure on shutdown surfaces once with Operation=="clear", path & hint.
		clearErr := errors.New("EACCES: read-only directory")
		var clearExitCalls atomic.Int32
		wbClearFail := &sessionTestWorkbench{
			root:     "/mem/clear-fail",
			snapPath: "/mem/clear-fail/session.json",
			clearFn:  func() error { return clearErr },
		}
		hostClear := NewDaemonHost(DaemonHostOptions{
			Workbench:        wbClearFail,
			Server:           newSessionTestControlServer(),
			SessionAutoSave:  true,
			AutoSaveDebounce: time.Hour,
			AutoSavePeriodic: time.Hour,
			UI: DaemonUIHooks{
				OnSessionExitError: func(*core.SessionExitError) { clearExitCalls.Add(1) },
			},
		})
		doneClear := make(chan error, 1)
		go func() { doneClear <- hostClear.RunHeadless(context.Background()) }()
		time.Sleep(15 * time.Millisecond)
		hostClear.RequestShutdown(false)

		runClearErr := <-doneClear
		var ce *core.SessionExitError
		if !errors.As(runClearErr, &ce) || !errors.Is(runClearErr, clearErr) {
			t.Fatalf("expected SessionExitError(clear), got %v", runClearErr)
		}
		if ce.Operation != "clear" || ce.Path != "/mem/clear-fail/session.json" || ce.Hint == "" {
			t.Fatalf("unexpected clear SessionExitError metadata: %+v", ce)
		}
		if clearExitCalls.Load() != 1 || hostClear.LastSessionExitError() != ce {
			t.Fatalf("expected single clear exit error report, calls=%d last=%+v", clearExitCalls.Load(), hostClear.LastSessionExitError())
		}
	})
}

func TestSessionStartupProtectsUnreadableAndUnbackedSnapshots(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snapshot")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".corrupt.123", 0700); err != nil {
		t.Fatal(err)
	}
	opts := core.SessionServiceOptions{Workbench: &fakeSessionWorkbench{root: dir}, Path: path, Repo: session.FileRepository{}, Clock: fixedClock{time.Unix(123, 0)}}
	cfg := config.Config{SessionRestore: "auto"}
	out := core.NewSessionService(opts).RestoreStartup(context.Background(), cfg, StartupRestoreOptions{})
	if data, err := os.ReadFile(path); !out.PauseAutoSave || err != nil || string(data) != "{" || !strings.Contains(out.StartupToast, "back up") {
		t.Fatalf("backup failure: result=%+v bytes=%q err=%v", out, data, err)
	}
	repo := session.NewMemoryRepository()
	repo.SeedRaw(path, []byte("original"))
	repo.LoadErr = os.ErrPermission
	opts.Repo = repo
	out = core.NewSessionService(opts).RestoreStartup(context.Background(), cfg, StartupRestoreOptions{})
	if data, err := repo.ReadRaw(path); !out.PauseAutoSave || err != nil || string(data) != "original" {
		t.Fatalf("read failure: result=%+v bytes=%q err=%v", out, data, err)
	}
}

func TestStandaloneSessionHandlersExcludeLiveLayout(t *testing.T) {
	svc := core.NewSessionService(core.SessionServiceOptions{Workbench: &fakeSessionWorkbench{root: t.TempDir()}, Repo: session.NewMemoryRepository(), Path: "test"})
	router := muxrpc.NewRouter()
	muxrpc.RegisterSessionHandlers(router, svc)
	if _, err := router.Dispatch(context.Background(), daemon.ActionMuxSaveSession, nil); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{daemon.ActionMuxDumpLayout, daemon.ActionMuxApplyLayout} {
		_, err := router.Dispatch(context.Background(), action, nil)
		var ce *daemon.ControlError
		if !errors.As(err, &ce) || ce.Code != daemon.CodeControlUnsupported {
			t.Fatalf("%s must require separate layout handler: %v", action, err)
		}
	}
}

func TestSessionRestoreBoundariesFutureProtectionAndRetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 6, 9, 0, 0, 0, time.UTC)

	// 1. Future-version & unsupported-layout snapshots preserve original file, pause auto-save, and populate DisposalOptions.
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "FutureVersion",
			raw:  `{"version":99,"workspaces":[{"workspace":"future","tabs":[{"layout":{"kind":"agent"}}]}]}`,
			want: "newer Dodo version",
		},
		{
			name: "UnsupportedLayout",
			raw:  `{"version":3,"workspaces":[{"workspace":"bad","tabs":[{"layout":{"kind":"unknown_future_pane"}}]}]}`,
			want: "Unsupported snapshot layout",
		},
	} {
		repo := session.NewMemoryRepository()
		p := "/mem/" + tc.name + ".json"
		repo.SeedRaw(p, []byte(tc.raw))
		svc := core.NewSessionService(core.SessionServiceOptions{
			Workbench: &fakeSessionWorkbench{root: "/proj"},
			Repo:      repo,
			Clock:     fixedClock{t: now},
			Path:      p,
		})
		res := svc.RestoreStartup(context.Background(), config.Config{SessionRestore: "auto"}, StartupRestoreOptions{})
		if !res.PauseAutoSave || !strings.Contains(res.StartupToast, tc.want) || len(res.DisposalOptions) < 2 {
			t.Fatalf("%s: expected paused auto-save + disposal options, got %+v", tc.name, res)
		}
		if orig, err := repo.ReadRaw(p); err != nil || string(orig) != tc.raw {
			t.Fatalf("%s: original snapshot must remain untouched, err=%v got=%q", tc.name, err, string(orig))
		}
	}

	// 2. RestoreReport records layout, pty, skipped worktree, failed file preview, and retries failed items to succeeded.
	root := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{Root: root, SkipTermPTY: true})
	defer mgr.Close()

	snap := daemon.WorkbenchSnapshot{
		Version:     core.WorkbenchSnapshotVersion,
		ProjectRoot: root,
		Workspaces: []daemon.MuxLayoutSpec{
			{
				WorkspaceID: 1,
				Workspace:   "main",
				Root:        root,
				Tabs: []daemon.MuxTabLayoutSpec{
					{
						TabID:  1,
						Active: true,
						Layout: &daemon.MuxLayoutNodeSpec{
							Axis:  "horizontal",
							Ratio: 0.5,
							Left:  &daemon.MuxLayoutNodeSpec{Kind: "terminal", Title: "build-shell"},
							Right: &daemon.MuxLayoutNodeSpec{Kind: "files", File: "later.txt"},
						},
					},
				},
			},
			{
				WorkspaceID: 2,
				Workspace:   "gone-wt",
				Root:        filepath.Join(root, "does-not-exist-wt"),
				IsWorktree:  true,
				Tabs:        []daemon.MuxTabLayoutSpec{{TabID: 1, Layout: &daemon.MuxLayoutNodeSpec{Kind: "agent"}}},
			},
		},
	}

	restored, err := mgr.Sessions().RestoreWithOptions(context.Background(), snap, core.RestoreOptions{})
	if err != nil {
		t.Fatalf("RestoreWorkbenchSnapshotWithOptions: %v", err)
	}
	if restored.Report.Skipped < 1 || restored.Report.Failed < 1 || restored.Report.Succeeded < 2 {
		t.Fatalf("expected layout/pty succeeded, missing worktree skipped, missing file failed: %+v", restored.Report)
	}
	hasPTY := false
	hasRetryableFileFail := false
	for _, it := range restored.Report.Items {
		if it.Category == "pty" && it.Status == "succeeded" {
			hasPTY = true
		}
		if it.Category == "layout" && it.FilePath == "later.txt" && it.Status == "failed" && it.Retryable {
			hasRetryableFileFail = true
		}
	}
	if !hasPTY || !hasRetryableFileFail {
		t.Fatalf("restore report missing expected boundaries: %+v", restored.Report.Items)
	}

	// Create the missing file and retry failed items -> transitions to succeeded.
	if err := os.WriteFile(filepath.Join(root, "later.txt"), []byte("recovered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	retried, err := mgr.Sessions().RetryFailedRestore(context.Background())
	if err != nil {
		t.Fatalf("RetryFailedRestore: %v", err)
	}
	if retried.Failed != 0 {
		t.Fatalf("expected 0 failed items after retry, got %+v", retried)
	}
}

func TestDaemonHostNormalExitPreservesProtectedAndNoSessionSnapshots(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		sessionAutoSave bool
		pauseAutoSave   bool
	}{
		{name: "NoSessionNormalExit", sessionAutoSave: false, pauseAutoSave: false},
		{name: "PausedProtectedNormalExit", sessionAutoSave: true, pauseAutoSave: true},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var cleared atomic.Int32
			wb := &sessionTestWorkbench{
				root:     "/mem/" + tc.name,
				snapPath: "/mem/" + tc.name + "/session.json",
				clearFn: func() error {
					cleared.Add(1)
					return nil
				},
			}
			host := NewDaemonHost(DaemonHostOptions{
				Workbench:                 wb,
				Server:                    newSessionTestControlServer(),
				SessionAutoSave:           tc.sessionAutoSave,
				PauseAutoSaveUntilRestore: tc.pauseAutoSave,
			})
			host.StartSessionAutoSave()
			host.RequestShutdown(false)
			if err := host.FinishSessionAutoSave(); err != nil {
				t.Fatalf("FinishSessionAutoSave error: %v", err)
			}
			if cleared.Load() != 0 {
				t.Fatalf("%s: expected protected snapshot NOT cleared on normal exit, cleared=%d", tc.name, cleared.Load())
			}
		})
	}
}
