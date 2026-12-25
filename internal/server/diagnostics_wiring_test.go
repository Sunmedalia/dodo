package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func TestDiagnosticsRPCAndAppPortWiring(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		Version:     "0.1.9",
		BuildID:     "abc1234",
		DaemonID:    "diag-daemon-1",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxDiagnostics, nil)
	if err != nil {
		t.Fatalf("mux.diagnostics RPC failed: %v", err)
	}
	var resp daemon.MuxDiagnosticsResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal diagnostics: %v", err)
	}
	if resp.Version != "0.1.9" || resp.BuildID != "abc1234" || resp.DaemonID != "diag-daemon-1" || resp.Workspaces < 1 {
		t.Fatalf("unexpected diagnostics RPC response: %+v", resp)
	}

	local := NewLocalAppClient(mgr.WorkspaceManager)
	sum, err := local.Diagnostics.Diagnostics(context.Background())
	if err != nil {
		t.Fatalf("local appport Diagnostics: %v", err)
	}
	if sum.Version != resp.Version || sum.BuildID != resp.BuildID || sum.DaemonID != resp.DaemonID {
		t.Fatalf("local appport Diagnostics mismatch: got %+v want %+v", sum, resp)
	}
}
