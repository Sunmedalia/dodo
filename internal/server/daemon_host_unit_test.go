package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

type fakeControlServer struct {
	mu              sync.Mutex
	controlHandler  func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)
	subscribeFn     func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error
	shutdownHandler func(opts daemon.ShutdownOptions) error
	states          []daemon.StateSnapshot
	shutdownCh      chan struct{}
	reloadCh        chan struct{}
}

func newFakeControlServer() *fakeControlServer {
	return &fakeControlServer{
		shutdownCh: make(chan struct{}),
		reloadCh:   make(chan struct{}, 1),
	}
}

func (f *fakeControlServer) SetControlHandler(fn func(context.Context, string, json.RawMessage) (json.RawMessage, error)) {
	f.mu.Lock()
	f.controlHandler = fn
	f.mu.Unlock()
}

func (f *fakeControlServer) SetSubscribeHandler(fn func(context.Context, json.RawMessage, func(json.RawMessage) error) error) {
	f.mu.Lock()
	f.subscribeFn = fn
	f.mu.Unlock()
}

func (f *fakeControlServer) SetShutdownOptionsHandler(fn func(daemon.ShutdownOptions) error) {
	f.mu.Lock()
	f.shutdownHandler = fn
	f.mu.Unlock()
}

func (f *fakeControlServer) UpdateState(st daemon.StateSnapshot) {
	f.mu.Lock()
	f.states = append(f.states, st)
	f.mu.Unlock()
}

func (f *fakeControlServer) ShutdownCh() <-chan struct{} { return f.shutdownCh }
func (f *fakeControlServer) ReloadCh() <-chan struct{}   { return f.reloadCh }

func (f *fakeControlServer) lastState() daemon.StateSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.states) == 0 {
		return daemon.StateSnapshot{}
	}
	return f.states[len(f.states)-1]
}

type fakeManagedWorkbench struct {
	root        string
	stats       core.GlobalStats
	structRev   atomic.Uint64
	resumed     atomic.Int32
	cleared     atomic.Int32
	saved       atomic.Int32
	reloadedMu  sync.Mutex
	reloadedCfg []config.Config
}

func (w *fakeManagedWorkbench) SetSessionRestoredHandler(func()) {}
func (w *fakeManagedWorkbench) Root() string                     { return w.root }
func (w *fakeManagedWorkbench) SessionSnapshotPath() string      { return "/mem/fake-session.json" }
func (w *fakeManagedWorkbench) GlobalStats() core.GlobalStats    { return w.stats }
func (w *fakeManagedWorkbench) StructuralRevision() uint64       { return w.structRev.Load() }
func (w *fakeManagedWorkbench) ResumeOrchestration()             { w.resumed.Add(1) }
func (w *fakeManagedWorkbench) ClearSessionSnapshot() error      { w.cleared.Add(1); return nil }
func (w *fakeManagedWorkbench) ReloadConfig(c config.Config) {
	w.reloadedMu.Lock()
	w.reloadedCfg = append(w.reloadedCfg, c)
	w.reloadedMu.Unlock()
}
func (w *fakeManagedWorkbench) SaveWorkbenchSnapshot(string, *core.WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
	w.saved.Add(1)
	return "mem", daemon.WorkbenchSnapshot{}, nil
}
func (w *fakeManagedWorkbench) HandleControlRPC(context.Context, string, json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"ok":true}`), nil
}
func (w *fakeManagedWorkbench) HandleSubscribeRPC(context.Context, json.RawMessage, func(json.RawMessage) error) error {
	return nil
}

type fakeConfigReloader struct {
	cfg config.Config
	err error
}

func (r fakeConfigReloader) Load(string, string) (config.Config, error) {
	if r.err != nil {
		return config.Config{}, r.err
	}
	return r.cfg, nil
}
func (r fakeConfigReloader) Watch(string, string) (*config.ConfigWatcher, error) {
	return nil, errors.New("no watch in unit test")
}

func TestDaemonHostUnitInstallAndStateSync(t *testing.T) {
	t.Parallel()
	srv := newFakeControlServer()
	wb := &fakeManagedWorkbench{
		root: "/repo",
		stats: core.GlobalStats{
			Workspaces:         2,
			Terminals:          3,
			ActiveAgents:       1,
			RunningAgents:      1,
			PendingPermissions: 2,
			PendingReviews:     4,
		},
	}
	host := NewDaemonHost(DaemonHostOptions{
		Workbench: wb,
		Server:    srv,
		UI: DaemonUIHooks{
			SyncAttention: func(attached int) (int, int) {
				return attached + 1, 5
			},
		},
	})
	host.InstallHandlers()
	host.InstallHandlers()
	if wb.resumed.Load() != 1 {
		t.Fatalf("ResumeOrchestration called %d times, want 1", wb.resumed.Load())
	}
	if srv.controlHandler == nil || srv.subscribeFn == nil || srv.shutdownHandler == nil {
		t.Fatal("expected all server handlers to be installed")
	}
	host.UpdateState(2)
	st := srv.lastState()
	if st.Root != "/repo" || st.Terminals != 3 || st.AgentErrors != 3 || st.UnreadDone != 5 || !st.Attached {
		t.Fatalf("unexpected state snapshot: %+v", st)
	}
}

func TestDaemonHostUnitShutdownPolicies(t *testing.T) {
	t.Parallel()
	srv := newFakeControlServer()
	wb := &fakeManagedWorkbench{
		root:  "/repo",
		stats: core.GlobalStats{RunningAgents: 1},
	}
	attached := 0
	host := NewDaemonHost(DaemonHostOptions{
		Workbench:       wb,
		Server:          srv,
		SessionAutoSave: true,
		UI: DaemonUIHooks{
			AttachedClients: func() int { return attached },
		},
	})
	host.InstallHandlers()
	host.StartSessionAutoSave()

	// IdleOnly refused while client is attached.
	attached = 1
	if err := srv.shutdownHandler(daemon.ShutdownOptions{IdleOnly: true}); err == nil {
		t.Fatal("expected idle shutdown refusal with attached client")
	}
	// IdleOnly refused while running agents exist.
	attached = 0
	if err := srv.shutdownHandler(daemon.ShutdownOptions{IdleOnly: true}); err == nil {
		t.Fatal("expected idle shutdown refusal with running agent")
	}
	// Force shutdown without KeepSession clears snapshot and skips flush.
	if err := srv.shutdownHandler(daemon.ShutdownOptions{Force: true, KeepSession: false}); err != nil {
		t.Fatalf("force shutdown: %v", err)
	}
	host.FinishSessionAutoSave()
	if wb.cleared.Load() != 1 || wb.saved.Load() != 0 {
		t.Fatalf("cleared=%d saved=%d, want 1/0", wb.cleared.Load(), wb.saved.Load())
	}

	// KeepSession flushes instead of clearing.
	wb2 := &fakeManagedWorkbench{root: "/repo"}
	srv2 := newFakeControlServer()
	host2 := NewDaemonHost(DaemonHostOptions{Workbench: wb2, Server: srv2, SessionAutoSave: true})
	host2.InstallHandlers()
	host2.StartSessionAutoSave()
	if err := srv2.shutdownHandler(daemon.ShutdownOptions{Force: true, KeepSession: true}); err != nil {
		t.Fatalf("keep-session shutdown: %v", err)
	}
	host2.FinishSessionAutoSave()
	if wb2.cleared.Load() != 0 || wb2.saved.Load() != 1 {
		t.Fatalf("keep-session cleared=%d saved=%d, want 0/1", wb2.cleared.Load(), wb2.saved.Load())
	}
}

func TestDaemonHostUnitConfigReloadAndError(t *testing.T) {
	t.Parallel()
	srv := newFakeControlServer()
	wb := &fakeManagedWorkbench{root: "/repo"}
	var gotErr error
	host := NewDaemonHost(DaemonHostOptions{
		Workbench:    wb,
		Server:       srv,
		Config:       config.Config{FilePath: "/cfg.toml"},
		ConfigLoader: fakeConfigReloader{cfg: config.Config{FilePath: "/cfg.toml", Shell: "/bin/zsh"}},
		UI: DaemonUIHooks{
			OnConfigWatchError: func(_ string, err error) { gotErr = err },
		},
	})
	host.ReloadConfig("", false)
	if len(wb.reloadedCfg) != 1 || wb.reloadedCfg[0].Shell != "/bin/zsh" {
		t.Fatalf("unexpected reloaded configs: %+v", wb.reloadedCfg)
	}
	host.cfgLoader = fakeConfigReloader{err: errors.New("bad toml")}
	host.ReloadConfig("", false)
	if gotErr == nil || gotErr.Error() != "bad toml" {
		t.Fatalf("expected watch error callback, got %v", gotErr)
	}
}

func TestDaemonHostUnitRunHeadlessLifecycle(t *testing.T) {
	t.Parallel()
	srv := newFakeControlServer()
	wb := &fakeManagedWorkbench{root: "/repo"}
	host := NewDaemonHost(DaemonHostOptions{
		Workbench:       wb,
		Server:          srv,
		Config:          config.Config{FilePath: "/cfg.toml"},
		ConfigLoader:    fakeConfigReloader{cfg: config.Config{FilePath: "/cfg.toml", Shell: "/bin/bash"}},
		SessionAutoSave: true,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- host.RunHeadless(ctx)
	}()

	srv.reloadCh <- struct{}{}
	wb.structRev.Store(2)
	host.Notify()

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		wb.reloadedMu.Lock()
		n := len(wb.reloadedCfg)
		wb.reloadedMu.Unlock()
		if n > 0 && srv.lastState().Root == "/repo" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("RunHeadless: %v", err)
	}
	if wb.saved.Load() == 0 {
		t.Fatal("expected FinishSessionAutoSave to flush snapshot on exit")
	}
}
