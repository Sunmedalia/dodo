package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
)

func TestWorkspaceManagerCompanionAndMuxRPC(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	disp := NewControlDispatcher(mgr)

	ws := mgr.ActiveWorkspace()
	if ws == nil || ws.ActivePane().Kind != core.PaneTerminal {
		t.Fatalf("expected initial terminal pane")
	}

	fp := mgr.TogglePane(core.PaneFiles)
	if fp == nil || fp.Kind != core.PaneFiles || len(ws.Layout.LeafIDs()) != 2 {
		t.Fatalf("expected files companion open, leaves=%v", ws.Layout.LeafIDs())
	}

	if err := ws.Files.OpenFile(context.Background(), "hello.go"); err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	snap := ws.Files.Snapshot()
	if snap.RelPath != "hello.go" || len(snap.Lines) < 2 {
		t.Fatalf("unexpected file preview snapshot: %+v", snap)
	}

	mgr.TogglePane(core.PaneFiles)
	if len(ws.Layout.LeafIDs()) != 1 || ws.ActivePane().Kind != core.PaneTerminal {
		t.Fatalf("expected toggle to hide companion and return to terminal")
	}
	if ws.Panes[fp.ID] != fp || mgr.Queries().PaneState(core.PaneFiles) != core.PaneHidden {
		t.Fatalf("hidden Files pane should stay alive")
	}

	splitPayload, _ := json.Marshal(daemon.MuxSplitRequest{Axis: "horizontal", Kind: "terminal"})
	raw, err := disp.HandleControlRPC(context.Background(), daemon.ActionMuxSplit, splitPayload)
	if err != nil {
		t.Fatalf("mux.split: %v", err)
	}
	var splitRes daemon.MuxSplitResponse
	if err := json.Unmarshal(raw, &splitRes); err != nil || splitRes.Pane.Kind != "terminal" {
		t.Fatalf("unexpected split response: %s (%v)", string(raw), err)
	}

	raw, err = disp.HandleControlRPC(context.Background(), daemon.ActionMuxList, nil)
	if err != nil {
		t.Fatalf("mux.list: %v", err)
	}
	var listRes daemon.MuxListResponse
	if err := json.Unmarshal(raw, &listRes); err != nil || listRes.TotalPanes != 3 {
		t.Fatalf("unexpected list response: %+v (%v)", listRes, err)
	}

	resizePayload, _ := json.Marshal(daemon.MuxResizeRequest{Dir: "left", Step: 0.1})
	if _, err := disp.HandleControlRPC(context.Background(), daemon.ActionMuxResize, resizePayload); err != nil {
		t.Fatalf("mux.resize: %v", err)
	}

	execPayload, _ := json.Marshal(daemon.MuxExecRequest{Command: "echo hello-dodo"})
	raw, err = disp.HandleControlRPC(context.Background(), daemon.ActionMuxExec, execPayload)
	if err != nil {
		t.Fatalf("mux.exec: %v", err)
	}
	var execRes daemon.MuxExecResponse
	if err := json.Unmarshal(raw, &execRes); err != nil || execRes.ExitCode != 0 || !strings.Contains(execRes.Output, "hello-dodo") {
		t.Fatalf("unexpected mux.exec response: %+v (%v)", execRes, err)
	}
}
