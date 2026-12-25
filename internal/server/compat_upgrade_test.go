package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
)

func TestCrossVersionControlRPCForwardCompatibleUnknownFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	snapPath := filepath.Join(t.TempDir(), "compat-snap.json")
	mgr.SetSessionSnapshotPath(snapPath)

	// Simulate newer CLI binaries sending unknown optional fields in control RPC requests.
	rawList, err := mgr.HandleControlRPC(ctx, daemon.ActionMuxList, json.RawMessage(`{"futureClientFlag":true,"workspace":""}`))
	if err != nil {
		t.Fatalf("mux.list with unknown field failed: %v", err)
	}
	var listResp daemon.MuxListResponse
	if err := json.Unmarshal(rawList, &listResp); err != nil || len(listResp.Workspaces) == 0 {
		t.Fatalf("unexpected mux.list response: raw=%s err=%v", rawList, err)
	}

	rawSave, err := mgr.HandleControlRPC(ctx, daemon.ActionMuxSaveSession, json.RawMessage(`{"futureHint":"upgrade-check"}`))
	if err != nil {
		t.Fatalf("mux.save_session with unknown field failed: %v", err)
	}
	var saveResp daemon.MuxSessionSnapshotResponse
	if err := json.Unmarshal(rawSave, &saveResp); err != nil || !saveResp.OK || saveResp.Path != snapPath {
		t.Fatalf("unexpected save response: raw=%s err=%v", rawSave, err)
	}

	rawDiag, err := mgr.HandleControlRPC(ctx, daemon.ActionMuxDiagnostics, json.RawMessage(`{"includeFutureMetrics":true}`))
	if err != nil {
		t.Fatalf("mux.diagnostics with unknown field failed: %v", err)
	}
	var diagResp daemon.MuxDiagnosticsResponse
	if err := json.Unmarshal(rawDiag, &diagResp); err != nil || diagResp.Workspaces < 1 || diagResp.CapturedAt.IsZero() {
		t.Fatalf("unexpected diagnostics response: raw=%s err=%v", rawDiag, err)
	}
}

func TestCrossVersionSnapshotRollbackUnknownFieldsAndFutureProtection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	subDir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Candidate writes v3 snapshot; simulate an additive minor-version field at
	//    every nesting level and verify rollback load/restore ignores unknown fields cleanly.
	snapPath := filepath.Join(t.TempDir(), "rollback-v3.json")
	rawAdditive := `{
  "version": 3,
  "savedAt": "2026-12-25T00:00:00Z",
  "projectRoot": ` + mustJSONString(t, root) + `,
  "futureTopLevelMeta": {"release": "0.99.0"},
  "workspaces": [
    {
      "version": 3,
      "workspaceId": 1,
      "workspace": "rolled-back",
      "root": ` + mustJSONString(t, root) + `,
      "futureWorkspaceTag": "canary",
      "tabs": [
        {
          "tabId": 1,
          "title": "main-tab",
          "active": true,
          "futureTabFlag": true,
          "layout": {
            "axis": "horizontal",
            "ratio": 0.42,
            "left": {"nodeId": 1, "kind": "agent", "focused": true, "futureLeaf": 123},
            "right": {"nodeId": 2, "kind": "terminal", "title": "rb-shell", "dir": ` + mustJSONString(t, subDir) + `, "futureLeaf": "ok"}
          }
        }
      ]
    }
  ]
}`
	if err := os.WriteFile(snapPath, []byte(rawAdditive), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := core.LoadWorkbenchSnapshot(snapPath)
	if err != nil {
		t.Fatalf("LoadWorkbenchSnapshot with additive fields failed: %v", err)
	}
	mgr := newTestManager(core.ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()

	res, err := mgr.Sessions().Restore(ctx, loaded)
	if err != nil {
		t.Fatalf("RestoreWorkbenchSnapshot failed: %v", err)
	}
	if res.Workspaces != 1 || res.Tabs != 1 || res.Panes != 2 {
		t.Fatalf("unexpected restore counts: %+v", res)
	}
	ws := mgr.ActiveWorkspace()
	if ws == nil || ws.Title != "rolled-back" {
		t.Fatalf("expected workspace title rolled-back, got %+v", ws)
	}
	foundTerm := false
	for _, p := range ws.Panes {
		if p != nil && p.Kind == core.PaneTerminal && p.ActiveTerminal() != nil && p.ActiveTerminal().Dir == subDir {
			foundTerm = true
		}
	}
	if !foundTerm {
		t.Fatalf("expected restored terminal pane in %q", subDir)
	}

	// 2. Future schema version (v99) on rollback must pause auto-save, mark daemon
	//    state SessionProtected=true, surface disposal options in diagnostics, and
	//    preserve the v99 snapshot untouched even on non-keep-session daemon exit.
	futurePath := filepath.Join(t.TempDir(), "future-v99.json")
	futureBytes := []byte(`{"version":99,"workspaces":[{"workspace":"future-ws","tabs":[{"layout":{"kind":"agent"}}]}]}`)
	if err := os.WriteFile(futurePath, futureBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.SessionRestore = "auto"
	mgr2 := newTestManager(core.ManagerOptions{Root: root, Config: cfg, SkipTermPTY: true})
	defer mgr2.Close()
	mgr2.SetSessionSnapshotPath(futurePath)

	startup := RestoreStartupSession(ctx, mgr2.WorkspaceManager, cfg, StartupRestoreOptions{Headless: true})
	if !startup.PauseAutoSave || len(startup.DisposalOptions) == 0 {
		t.Fatalf("expected future snapshot to pause auto-save with disposal options, got %+v", startup)
	}

	srv := newFakeControlServer()
	host := NewDaemonHost(DaemonHostOptions{
		Manager:                   mgr2.WorkspaceManager,
		Server:                    srv,
		Config:                    cfg,
		SessionAutoSave:           true,
		PauseAutoSaveUntilRestore: startup.PauseAutoSave,
	})
	host.InstallHandlers()
	if !srv.lastState().SessionProtected {
		t.Fatal("expected daemon state SessionProtected=true for future-version snapshot")
	}

	diag := mgr2.Diagnostics().Summary(ctx, DiagnosticsOptions{Version: "0.1.18", BuildID: "compat"})
	if !diag.Session.PauseAutoSave || diag.Session.DisposalOptionsCount == 0 {
		t.Fatalf("expected diagnostics to surface paused auto-save & disposal options, got %+v", diag.Session)
	}

	// Non-keep-session exit must NOT delete the protected future snapshot.
	host.RequestShutdown(false)
	if err := host.FinishSessionAutoSave(); err != nil {
		t.Fatalf("FinishSessionAutoSave failed: %v", err)
	}
	gotFuture, err := os.ReadFile(futurePath)
	if err != nil || string(gotFuture) != string(futureBytes) {
		t.Fatalf("protected future snapshot was modified or removed: err=%v got=%q", err, string(gotFuture))
	}
}

func TestCrossVersionProtocolMismatchAndRecovery(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortDaemonHostTestDir(t)
	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{GlobalPath: cfgPath, WorkspaceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	mgr := newTestManager(core.ManagerOptions{Root: root, Config: cfg, SkipTermPTY: true})
	defer mgr.Close()

	sockPath := daemon.DaemonEndpoint(dir, cfgPath, "cvp0001")
	metaPath := filepath.Join(dir, "cvp0001.json")
	srv, err := daemon.NewServer("cvp0001", sockPath, metaPath, cfgPath, "0.1.18", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetBuildIdentity("compat-build", "abcdef0123456789")

	host := NewDaemonHost(DaemonHostOptions{Manager: mgr.WorkspaceManager, Server: srv, Config: cfg})
	host.InstallHandlers()
	srv.Start(0)

	// Incompatible protocol version gets clean FrameWelcome rejection.
	conn, err := daemon.DialEndpoint(context.Background(), sockPath, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.WriteJSONFrame(conn, daemon.FrameHello, daemon.HelloRequest{
		ProtocolVersion: daemon.ProtocolVersion + 99,
		Mode:            daemon.ModePing,
	}); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	typ, payload, err := daemon.ReadFrame(conn)
	_ = conn.Close()
	if err != nil || typ != daemon.FrameWelcome {
		t.Fatalf("expected FrameWelcome on protocol mismatch, got typ=%d err=%v", typ, err)
	}
	var rej daemon.WelcomeResponse
	if err := daemon.DecodeJSONFrame(payload, &rej); err != nil {
		t.Fatal(err)
	}
	if rej.OK || rej.ProtocolVersion != daemon.ProtocolVersion || !strings.Contains(rej.Error, "protocol version mismatch") {
		t.Fatalf("unexpected protocol mismatch welcome: %+v", rej)
	}

	// Subsequent valid Ping & Control RPC still succeed cleanly with build identity intact.
	pingResp, err := daemon.Ping(sockPath, 2*time.Second)
	if err != nil {
		t.Fatalf("Ping after protocol mismatch failed: %v", err)
	}
	if !pingResp.OK || pingResp.Version != "0.1.18" || pingResp.BuildID != "compat-build" {
		t.Fatalf("unexpected Ping identity: %+v", pingResp)
	}
	var listResp daemon.MuxListResponse
	if err := daemon.Control(context.Background(), sockPath, daemon.ActionMuxList, daemon.MuxListRequest{}, &listResp); err != nil {
		t.Fatalf("Control mux.list failed after mismatch: %v", err)
	}
	if len(listResp.Workspaces) == 0 {
		t.Fatalf("expected workspaces in list response: %+v", listResp)
	}

	// Verify historical v2 -> v3 migration preserves a rollback-readable v2 backup.
	repo := session.NewMemoryRepository()
	p := "/mem/v2-rollback.json"
	v2Raw := []byte(`{"version":2,"workspaces":[{"workspace":"base","tabs":[{"active":true,"layout":{"kind":"shell","focused":true}}]}]}`)
	repo.SeedRaw(p, v2Raw)
	migrated, meta, err := session.LoadWithMigration(repo, p, time.Unix(1700000100, 0))
	if err != nil || migrated.Version != session.CurrentVersion || meta.MigratedFrom != 2 || meta.MigrationBackup == "" {
		t.Fatalf("v2 migration failed: ver=%d meta=%+v err=%v", migrated.Version, meta, err)
	}
	bakRaw, err := repo.ReadRaw(meta.MigrationBackup)
	if err != nil || string(bakRaw) != string(v2Raw) {
		t.Fatalf("v2 rollback backup mismatch: err=%v raw=%q", err, string(bakRaw))
	}
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
