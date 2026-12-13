package core

import (
	"context"
	"sync"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

type captureArgsTermBackend struct {
	*workspace.LocalBackend
	mu       sync.Mutex
	lastOpts terminal.StartOptions
	backends []*pipeTermBackend
}

func (c *captureArgsTermBackend) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	tb := newPipeTermBackend([]byte("done\r\n"))
	c.mu.Lock()
	c.lastOpts = opts
	c.backends = append(c.backends, tb)
	c.mu.Unlock()
	return terminal.StartBackendWithOptions(tb, opts)
}

func TestFloatingPopupDirectCmdAndCloseOnExit(t *testing.T) {
	dir := t.TempDir()
	cb := &captureArgsTermBackend{LocalBackend: workspace.NewLocalBackend()}
	cfg := config.Default()
	cfg.Shell = "/bin/zsh"

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  cfg,
		Backend: cb,
	})
	defer mgr.Close()

	closeTrue := true
	fp, err := mgr.OpenOrTogglePopup(PopupOptions{
		Cmd:         "lazygit",
		CloseOnExit: &closeTrue,
	})
	if err != nil || fp == nil {
		t.Fatalf("OpenOrTogglePopup failed: %v", err)
	}

	cb.mu.Lock()
	gotOpts := cb.lastOpts
	tb := cb.backends[len(cb.backends)-1]
	cb.mu.Unlock()

	if len(gotOpts.Args) != 2 || gotOpts.Args[0] != "-lc" || gotOpts.Args[1] != "lazygit" {
		t.Fatalf("expected direct shell command args [-lc lazygit], got %v", gotOpts.Args)
	}
	if !gotOpts.DisableShellIntegration {
		t.Fatal("expected DisableShellIntegration=true for direct popup command")
	}

	// Simulate command exiting with code 0 -> OnExited must auto-close ws.Floating.
	_ = tb.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mgr.ActiveFloatingPane() == nil {
			ws := mgr.ActiveWorkspace()
			mgr.mu.RLock()
			floating := ws.Floating
			mgr.mu.RUnlock()
			if floating == nil {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected floating popup with CloseOnExit=true to auto-close when direct command exited with code 0")
}
