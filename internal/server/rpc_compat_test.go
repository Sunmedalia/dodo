package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
	"dodo/internal/orchestration"
	"dodo/internal/server/muxrpc"
)

func TestRPCCompatibilityListAndOrchestration(t *testing.T) {
	t.Parallel()
	m := newTestManager(core.ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
	defer m.Close()
	ctx := context.Background()
	raw, err := m.HandleControlRPC(ctx, daemon.ActionMuxList, json.RawMessage(`{"workspace":1}`))
	var list daemon.MuxListResponse
	if err != nil || json.Unmarshal(raw, &list) != nil || len(list.Workspaces) != 1 {
		t.Fatalf("legacy list filter: %s, %v", raw, err)
	}
	req := json.RawMessage(`{"op":"workflow.run"}`)
	_, err = m.HandleControlRPC(ctx, orchestration.Action, req)
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid || !strings.Contains(ce.Message, "trust project") {
		t.Fatalf("untrusted workflow: %v", err)
	}
	batch, err := m.muxBatch(ctx, daemon.MuxBatchRequest{Items: []daemon.MuxBatchItem{{Action: orchestration.Action, Payload: req}}})
	if err != nil || batch.OK || len(batch.Results) != 1 || batch.Results[0].Code != ce.Code || batch.Results[0].Error != ce.Error() {
		t.Fatalf("batch error mismatch: %+v, %v", batch, err)
	}
}

func TestPromptRestoreRPCResumesAutoSave(t *testing.T) {
	for _, tc := range []struct {
		name         string
		early, batch bool
	}{
		{"direct", false, false}, {"batch", false, true}, {"before saver start", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			root := t.TempDir()
			path := filepath.Join(root, "memory-only.json")
			repo := session.NewMemoryRepository()
			cfg := config.Default()
			cfg.SessionRestore = "prompt"
			m := newTestManager(core.ManagerOptions{Root: root, Config: cfg, SkipTermPTY: true, SessionRepo: repo})
			defer m.Close()
			m.SetSessionSnapshotPath(path)
			if _, err := m.HandleControlRPC(ctx, daemon.ActionMuxSaveSession, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("save bypassed memory repository: %v", err)
			}
			restored := RestoreStartupSession(ctx, m.WorkspaceManager, cfg, StartupRestoreOptions{Headless: true})
			if !restored.PauseAutoSave {
				t.Fatal("expected a pending prompt")
			}
			srv := newFakeControlServer()
			h := NewDaemonHost(DaemonHostOptions{Manager: m.WorkspaceManager, Server: srv, Config: cfg, SessionAutoSave: true, PauseAutoSaveUntilRestore: restored.PauseAutoSave})
			h.InstallHandlers()
			if !tc.early {
				saver := h.StartSessionAutoSave()
				defer saver.StopWithoutFlush()
				if _, err := srv.controlHandler(ctx, daemon.ActionMuxRestoreSession, json.RawMessage(`{"path":"missing"}`)); err == nil || !saver.IsPaused() {
					t.Fatalf("unsuccessful restore must leave saver paused: %v", err)
				}
			}
			action := daemon.ActionMuxRestoreSession
			payload := json.RawMessage(`{"force":true}`)
			if tc.batch {
				var err error
				payload, err = json.Marshal(daemon.MuxBatchRequest{Items: []daemon.MuxBatchItem{{Action: action, Payload: payload}}})
				if err != nil {
					t.Fatal(err)
				}
				action = daemon.ActionMuxBatch
			}
			raw, err := srv.controlHandler(ctx, action, payload)
			if err != nil {
				t.Fatal(err)
			}
			saver := h.StartSessionAutoSave()
			if tc.early {
				defer saver.StopWithoutFlush()
			}
			if saver.IsPaused() {
				t.Fatalf("still paused after restore: %s", raw)
			}
			if _, err := m.muxRenameWorkspace(daemon.MuxRenameRequest{Title: "after"}); err != nil {
				t.Fatal(err)
			}
			h.FinishSessionAutoSave()
			snap, err := repo.Load(path)
			if err != nil || len(snap.Workspaces) != 1 || snap.Workspaces[0].Workspace != "after" {
				t.Fatalf("post-restore change not persisted: %+v, %v", snap, err)
			}
		})
	}
}

func TestRPCCompatibilityErrorCodesAndBatchSemantics(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := session.NewMemoryRepository()
	m := newTestManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
		SessionRepo: repo,
	})
	defer m.Close()
	m.SetSessionSnapshotPath("/mem/compat-rpc.json")

	// 1. Unknown action -> CodeControlUnsupported.
	_, err := m.HandleControlRPC(ctx, "mux.nonexistent-action", nil)
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlUnsupported {
		t.Fatalf("unknown action: expected %q, got %v", daemon.CodeControlUnsupported, err)
	}

	// 2. Malformed JSON payload -> CodeControlInvalid.
	_, err = m.HandleControlRPC(ctx, daemon.ActionMuxFocus, json.RawMessage(`{broken`))
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
		t.Fatalf("malformed JSON: expected %q, got %v", daemon.CodeControlInvalid, err)
	}

	// 3. Unscoped pane ref -> CodeControlInvalid; scoped unknown pane & missing session -> CodeControlNotFound.
	_, err = m.HandleControlRPC(ctx, daemon.ActionMuxFocus, json.RawMessage(`{"target":"p99999"}`))
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
		t.Fatalf("unscoped pane focus: expected %q, got %v", daemon.CodeControlInvalid, err)
	}
	_, err = m.HandleControlRPC(ctx, daemon.ActionMuxFocus, json.RawMessage(`{"target":"w1:p99999"}`))
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlNotFound {
		t.Fatalf("unknown pane focus: expected %q, got %v", daemon.CodeControlNotFound, err)
	}
	_, err = m.HandleControlRPC(ctx, daemon.ActionMuxRestoreSession, json.RawMessage(`{"path":"/mem/does-not-exist.json"}`))
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlNotFound {
		t.Fatalf("missing session restore: expected %q, got %v", daemon.CodeControlNotFound, err)
	}

	// 4. Busy pane refuses restore-session without force=true -> CodeControlBusy.
	if _, err := m.HandleControlRPC(ctx, daemon.ActionMuxSaveSession, nil); err != nil {
		t.Fatalf("save-session failed: %v", err)
	}
	// Mark active agent busy via a simulated running state check using standalone SessionService RPC path
	// and verify the router error mapping through HandleControlRPC.
	busySvc := core.NewSessionService(core.SessionServiceOptions{
		Workbench: &fakeSessionWorkbench{root: m.Root(), busy: true, busyReason: "agent turn running"},
		Repo:      repo,
		Path:      "/mem/compat-rpc.json",
	})
	_, err = muxrpc.NewSessionHandler(busySvc).RestoreSession(ctx, daemon.MuxSessionSnapshotRequest{Force: false})
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlBusy {
		t.Fatalf("busy restore: expected %q, got %v", daemon.CodeControlBusy, err)
	}

	// 5. mux.batch StopOnError=true stops immediately after the failing item.
	items := []daemon.MuxBatchItem{
		{Action: daemon.ActionMuxList},
		{Action: daemon.ActionMuxFocus, Payload: json.RawMessage(`{"target":"w1:p99999"}`)},
		{Action: daemon.ActionMuxList},
	}
	stopResp, err := m.muxBatch(ctx, daemon.MuxBatchRequest{Items: items, StopOnError: true})
	if err != nil {
		t.Fatalf("mux.batch StopOnError=true returned transport error: %v", err)
	}
	if stopResp.OK || len(stopResp.Results) != 2 {
		t.Fatalf("StopOnError=true should stop after index 1: got ok=%v len=%d results=%+v", stopResp.OK, len(stopResp.Results), stopResp.Results)
	}
	if !stopResp.Results[0].OK || stopResp.Results[1].OK || stopResp.Results[1].Code != daemon.CodeControlNotFound {
		t.Fatalf("StopOnError=true item statuses mismatch: %+v", stopResp.Results)
	}

	// 6. mux.batch StopOnError=false continues executing remaining items after an error.
	contResp, err := m.muxBatch(ctx, daemon.MuxBatchRequest{Items: items, StopOnError: false})
	if err != nil {
		t.Fatalf("mux.batch StopOnError=false returned transport error: %v", err)
	}
	if contResp.OK || len(contResp.Results) != 3 {
		t.Fatalf("StopOnError=false should execute all 3 items: got ok=%v len=%d results=%+v", contResp.OK, len(contResp.Results), contResp.Results)
	}
	if !contResp.Results[0].OK || contResp.Results[1].OK || contResp.Results[1].Code != daemon.CodeControlNotFound || !contResp.Results[2].OK {
		t.Fatalf("StopOnError=false item statuses mismatch: %+v", contResp.Results)
	}

	// 7. Nested mux.batch is rejected with CodeControlInvalid.
	nestedResp, err := m.muxBatch(ctx, daemon.MuxBatchRequest{
		StopOnError: true,
		Items: []daemon.MuxBatchItem{
			{Action: daemon.ActionMuxBatch, Payload: json.RawMessage(`{"items":[]}`)},
			{Action: daemon.ActionMuxList},
		},
	})
	if err != nil || nestedResp.OK || len(nestedResp.Results) != 1 || nestedResp.Results[0].Code != daemon.CodeControlInvalid {
		t.Fatalf("nested mux.batch mismatch: resp=%+v err=%v", nestedResp, err)
	}
}
