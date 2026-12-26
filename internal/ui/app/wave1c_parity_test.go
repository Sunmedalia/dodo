package app

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type statefulWave1CCfgPort struct {
	mu      sync.Mutex
	snap    appport.ConfigSnapshot
	updates []appport.ConfigUpdateRequest
}

func (p *statefulWave1CCfgPort) GetConfig(_ context.Context) (appport.ConfigSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snap, nil
}

func (p *statefulWave1CCfgPort) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.updates = append(p.updates, req)
	if req.UserName != nil {
		p.snap.UserName = *req.UserName
		p.snap.UserNameConfigured = true
	}
	return p.snap, nil
}

func (p *statefulWave1CCfgPort) ReloadConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	return p.GetConfig(ctx)
}

func TestWave1CAppPrefsMouseCaptureAutoIconsUserNamePromptMRUAndClearRename(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	wsRoot := filepath.Join(tmpDir, "proj")

	fb := newFakeBackend()
	fb.snap.Workspaces[0].Root = wsRoot
	fcfg := &statefulWave1CCfgPort{
		snap: appport.ConfigSnapshot{
			ConfigPath:   cfgPath,
			MouseCapture: true,
		},
	}

	m := New(Options{
		Client: appport.WorkbenchClient{
			Layout: fb,
			Config: fcfg,
		},
		ConfigPath:   cfgPath,
		AutoIconMode: "ascii",
	})
	m.store.ApplyWorkspaceSnapshot(fb.snap, 0)

	// 1. Snapshot resolves activityIcons="auto" via AutoIconMode, emits MouseCaptureMsg only on change,
	// and opens first-run promptUserName when UserNameConfigured == false.
	cmd := m.applyShellConfigSnapshot(appport.ConfigSnapshot{
		ConfigPath:         cfgPath,
		ActivityIcons:      "auto",
		MouseCapture:       true,
		UserNameConfigured: false,
	})
	if !m.opts.ASCII || m.opts.IconMode != "ascii" {
		t.Fatalf("expected auto icon mode resolved to ascii, got IconMode=%q ASCII=%v", m.opts.IconMode, m.opts.ASCII)
	}
	if cmd == nil {
		t.Fatal("expected MouseCaptureMsg command on initial config snapshot")
	}
	msg := cmd(ctx)
	if mc, ok := msg.(runtime.MouseCaptureMsg); !ok || !mc.Enabled {
		t.Fatalf("expected MouseCaptureMsg{Enabled:true}, got %#v", msg)
	}
	if m.overlay != overlayPrompt || m.promptKind != promptUserName {
		t.Fatalf("expected first-run promptUserName overlay, got overlay=%v kind=%v", m.overlay, m.promptKind)
	}

	// Pressing Esc on promptUserName closes and persists default "human".
	h := runtime.NewTestHarness(m, 100, 30)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	fcfg.mu.Lock()
	if len(fcfg.updates) != 1 || fcfg.updates[0].UserName == nil || *fcfg.updates[0].UserName != "human" {
		t.Fatalf("expected Esc on promptUserName to persist 'human', got %+v", fcfg.updates)
	}
	fcfg.mu.Unlock()

	// Repeated snapshot with same MouseCapture produces nil command; toggled false emits Enabled:false.
	if cmd2 := m.applyShellConfigSnapshot(appport.ConfigSnapshot{
		ConfigPath:         cfgPath,
		ActivityIcons:      "unicode",
		MouseCapture:       true,
		UserNameConfigured: true,
	}); cmd2 != nil {
		t.Fatalf("expected nil MouseCaptureMsg when unchanged, got %v", cmd2(ctx))
	}
	if m.opts.ASCII || m.opts.IconMode != "unicode" {
		t.Fatalf("expected unicode icon mode, got IconMode=%q ASCII=%v", m.opts.IconMode, m.opts.ASCII)
	}
	cmd3 := m.applyShellConfigSnapshot(appport.ConfigSnapshot{
		ConfigPath:         cfgPath,
		MouseCapture:       false,
		UserNameConfigured: true,
	})
	if cmd3 == nil {
		t.Fatal("expected MouseCaptureMsg{Enabled:false} on toggle")
	}
	if mc, ok := cmd3(ctx).(runtime.MouseCaptureMsg); !ok || mc.Enabled {
		t.Fatalf("expected MouseCaptureMsg{Enabled:false}, got %#v", cmd3(ctx))
	}

	// 2. MRU disk persistence across WorkbenchModel instances.
	m.recordMRUFile(filepath.Join(wsRoot, "pkg", "alpha.go"))
	m2 := New(Options{
		Client:     appport.WorkbenchClient{Layout: fb},
		ConfigPath: cfgPath,
	})
	fb2 := newFakeBackend()
	fb2.snap.Workspaces[0].Root = wsRoot
	m2.store.ApplyWorkspaceSnapshot(fb2.snap, 0)
	m2.applyShellConfigSnapshot(appport.ConfigSnapshot{ConfigPath: cfgPath, UserNameConfigured: true})
	if len(m2.mruFiles) != 1 || m2.mruFiles[0] != "pkg/alpha.go" {
		t.Fatalf("expected mru.json reloaded into fresh WorkbenchModel, got %v", m2.mruFiles)
	}

	// 3. Submitting empty rename clears custom title instead of ignoring submit!
	m2.openPromptFor(promptRenameTab, "w1", "t1", "custom")
	m2.promptInput.Clear()
	rcmd := m2.submitPrompt()
	if rcmd == nil {
		t.Fatal("expected empty rename tab submit to dispatch RenameTab('') command")
	}
}

func TestMRUIsolatedAfterWorkspaceSwitch(t *testing.T) {
	dir := t.TempDir()
	m := New(Options{ConfigPath: filepath.Join(dir, "config.json")})
	fb := newFakeBackend()
	fb.snap.Workspaces[0].Root = filepath.Join(dir, "a")
	m.store.ApplyWorkspaceSnapshot(fb.snap, 0)
	m.recordMRUFile("a.go")
	m.store.Snapshot.Workspaces[0].Root = filepath.Join(dir, "b")
	m.recordMRUFile("b.go")
	if len(m.mruFiles) != 1 || m.mruFiles[0] != "b.go" {
		t.Fatalf("workspace B: %v", m.mruFiles)
	}
	m.store.Snapshot.Workspaces[0].Root = filepath.Join(dir, "a")
	m.ensureMRULoaded()
	if len(m.mruFiles) != 1 || m.mruFiles[0] != "a.go" {
		t.Fatalf("workspace A: %v", m.mruFiles)
	}
}
