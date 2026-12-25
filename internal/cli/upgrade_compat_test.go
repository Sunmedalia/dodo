package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/daemon"
)

type upgradeCompatClient struct {
	mu           sync.Mutex
	daemons      []daemon.Info
	ops          []string
	controlFn    func(ctx context.Context, sock, action string, req, resp any) error
	stopErr      error
	onStopRemove bool
}

var _ DaemonClient = (*upgradeCompatClient)(nil)

func (c *upgradeCompatClient) record(op string) {
	c.mu.Lock()
	c.ops = append(c.ops, op)
	c.mu.Unlock()
}

func (c *upgradeCompatClient) recordedOps() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.ops...)
}

func (c *upgradeCompatClient) EndpointExists(sockPath string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range c.daemons {
		if d.SocketPath == sockPath {
			return true
		}
	}
	return false
}

func (c *upgradeCompatClient) Dial(context.Context, string, time.Duration) (net.Conn, error) {
	return nil, errors.New("unused in compat unit test")
}

func (c *upgradeCompatClient) Control(ctx context.Context, sock, action string, req, resp any) error {
	c.record("control:" + action)
	if c.controlFn != nil {
		return c.controlFn(ctx, sock, action, req, resp)
	}
	return nil
}

func (c *upgradeCompatClient) Subscribe(context.Context, string, daemon.MuxSubscribeRequest, func(json.RawMessage) error) error {
	return nil
}

func (c *upgradeCompatClient) List(string) ([]daemon.Info, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]daemon.Info(nil), c.daemons...), nil
}

func (c *upgradeCompatClient) ListInDir(string) ([]daemon.Info, error) { return c.List("") }

func (c *upgradeCompatClient) Ping(sockPath string, _ time.Duration) (daemon.WelcomeResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range c.daemons {
		if d.SocketPath == sockPath {
			return daemon.WelcomeResponse{
				OK:               true,
				ID:               d.ID,
				PID:              d.PID,
				Root:             d.Root,
				SessionProtected: d.SessionProtected,
			}, nil
		}
	}
	return daemon.WelcomeResponse{}, errors.New("not found")
}

func (c *upgradeCompatClient) StopWithOptions(info daemon.Info, _ daemon.ShutdownOptions) error {
	c.record("stop")
	if c.stopErr != nil {
		return c.stopErr
	}
	if c.onStopRemove {
		c.mu.Lock()
		var kept []daemon.Info
		for _, d := range c.daemons {
			if d.ID != info.ID {
				kept = append(kept, d)
			}
		}
		c.daemons = kept
		c.mu.Unlock()
	}
	return nil
}

func (c *upgradeCompatClient) ShutdownWithOptions(string, daemon.ShutdownOptions) error {
	c.record("shutdown")
	return c.stopErr
}

func (c *upgradeCompatClient) ClearSessionSnapshot(string, string) {
	c.record("clear-snapshot")
}

func (c *upgradeCompatClient) SpawnAndWait(string, []string, time.Duration) error {
	c.record("spawn")
	return nil
}

func (c *upgradeCompatClient) NotifyConfigChanged(context.Context, string, string) {}
func (c *upgradeCompatClient) WithRegistryLock(_ string, fn func() error) error    { return fn() }
func (c *upgradeCompatClient) ProjectForRoot(string, string) (daemon.Project, bool, error) {
	return daemon.Project{}, false, nil
}

func TestCLIUpgradeCompatUnconfirmedSavePreservesDaemonAndSnapshot(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}

	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	client := &upgradeCompatClient{
		onStopRemove: true,
		daemons: []daemon.Info{
			{ID: "base-01", PID: 4242, Root: root, SocketPath: "/fake/base-01.sock"},
		},
		controlFn: func(_ context.Context, _, action string, _, resp any) error {
			if action == daemon.ActionMuxSaveSession {
				// Simulate a daemon returning nil transport error with OK=false (unconfirmed save).
				raw := []byte(`{"ok":false,"path":"/tmp/session.json"}`)
				return json.Unmarshal(raw, resp)
			}
			return nil
		},
	}

	var stdout, stderr bytes.Buffer
	app := New(Options{
		Client: client,
		Env: MuxCLIEnv{
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(string) string { return "" },
			Getwd:  func() (string, error) { return root, nil },
		},
	})

	code, err := app.Run([]string{"mux", "--config", cfgPath, "--dir", root, "--json", "restart", "--force"})
	if code == 0 || err == nil || !strings.Contains(err.Error(), "did not confirm snapshot save") {
		t.Fatalf("expected unconfirmed save error, got code=%d err=%v stdout=%q", code, err, stdout.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout on failed restart, got %q", stdout.String())
	}
	wantOps := []string{"control:" + daemon.ActionMuxSaveSession}
	if got := client.recordedOps(); !slices.Equal(got, wantOps) {
		t.Fatalf("unconfirmed save must not stop, spawn, or clear snapshot; got ops=%v", got)
	}
}

func TestCLIUpgradeCompatProtectedSnapshotNotClearedOnStop(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}

	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	client := &upgradeCompatClient{
		daemons: []daemon.Info{
			{ID: "prot-01", PID: 5151, Root: root, SocketPath: "/fake/prot-01.sock", SessionProtected: true},
		},
	}

	var stdout, stderr bytes.Buffer
	app := New(Options{
		Client: client,
		Env: MuxCLIEnv{
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(string) string { return "" },
			Getwd:  func() (string, error) { return root, nil },
		},
	})

	code, err := app.Run([]string{"mux", "--config", cfgPath, "--dir", root, "stop", "--force"})
	if code != 0 || err != nil {
		t.Fatalf("mux stop failed: code=%d err=%v stderr=%q", code, err, stderr.String())
	}
	if slices.Contains(client.recordedOps(), "clear-snapshot") {
		t.Fatalf("stop must not clear snapshot when daemon reports SessionProtected=true: ops=%v", client.recordedOps())
	}
}

func TestCLIUpgradeCompatOlderAndNewerDaemonJSONSchemaTolerance(t *testing.T) {
	t.Parallel()

	client := &upgradeCompatClient{
		daemons: []daemon.Info{
			{ID: "legacy-1", PID: 3001, Root: "/proj", SocketPath: "/fake/legacy.sock"},
		},
		controlFn: func(_ context.Context, _, action string, _, resp any) error {
			switch action {
			case daemon.ActionMuxList:
				// Minimal older daemon payload missing optional ref/uid/state fields + one extra future field.
				raw := []byte(`{
					"daemonId": "legacy-1",
					"root": "/proj",
					"activeWorkspaceId": 1,
					"activePaneId": 2,
					"totalPanes": 1,
					"futureDaemonField": "ignored",
					"workspaces": [
						{
							"id": 1,
							"title": "main",
							"active": true,
							"activePaneId": 2,
							"panes": [
								{"paneId": 2, "workspaceId": 1, "kind": "terminal", "title": "sh", "focused": true, "width": 80, "height": 24}
							]
						}
					]
				}`)
				return json.Unmarshal(raw, resp)
			case daemon.ActionMuxDiagnostics:
				// Minimal older diagnostics payload + extra future key.
				raw := []byte(`{
					"capturedAt": "2026-12-25T00:00:00Z",
					"version": "0.1.16",
					"daemonId": "legacy-1",
					"projectName": "proj",
					"workspaces": 1,
					"session": {},
					"events": {"currentSeq": 7},
					"inbox": {"totalMessages": 0, "unreadCount": 0},
					"orchestration": {"activeRuns": 0},
					"futureDiagnostics": {"ok": true}
				}`)
				return json.Unmarshal(raw, resp)
			default:
				return &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unsupported action " + action}
			}
		},
	}

	run := func(args ...string) (int, string, string, error) {
		var stdout, stderr bytes.Buffer
		app := New(Options{
			Client: client,
			Env: MuxCLIEnv{
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: func(k string) string {
					if k == "DODO_DAEMON_SOCK" {
						return "/fake/legacy.sock"
					}
					return ""
				},
				Getwd: func() (string, error) { return "/proj", nil },
			},
		})
		code, err := app.Run(args)
		return code, stdout.String(), stderr.String(), err
	}

	// Text ls fallback renders synthesized ref (p2 / w1:main) cleanly.
	code, out, _, err := run("mux", "ls")
	if code != 0 || err != nil || !strings.Contains(out, "w1:main") || !strings.Contains(out, "p2*") {
		t.Fatalf("legacy mux ls text failed: code=%d err=%v out=%q", code, err, out)
	}

	// JSON ls succeeds and parses cleanly.
	code, out, _, err = run("mux", "--json", "ls")
	if code != 0 || err != nil {
		t.Fatalf("legacy mux ls --json failed: code=%d err=%v", code, err)
	}
	var parsedList daemon.MuxListResponse
	if uerr := json.Unmarshal([]byte(out), &parsedList); uerr != nil || parsedList.DaemonID != "legacy-1" || len(parsedList.Workspaces) != 1 {
		t.Fatalf("legacy mux ls --json parse failed: err=%v out=%q", uerr, out)
	}

	// Diagnostics JSON & text succeed cleanly with older subset + unknown fields.
	code, out, _, err = run("mux", "--json", "diagnostics")
	if code != 0 || err != nil {
		t.Fatalf("legacy mux diagnostics --json failed: code=%d err=%v", code, err)
	}
	var parsedDiag daemon.MuxDiagnosticsResponse
	if uerr := json.Unmarshal([]byte(out), &parsedDiag); uerr != nil || parsedDiag.Version != "0.1.16" || parsedDiag.Events.CurrentSeq != 7 {
		t.Fatalf("legacy mux diagnostics --json parse failed: err=%v out=%q", uerr, out)
	}
}
