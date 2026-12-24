package core

import (
	"context"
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
)

func TestRPCCompatibilityListAndOrchestration(t *testing.T) {
	t.Parallel()
	m := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: config.Default(), SkipTermPTY: true})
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
			m := NewWorkspaceManager(ManagerOptions{Root: root, Config: cfg, SkipTermPTY: true, SessionRepo: repo})
			defer m.Close()
			m.SetSessionSnapshotPath(path)
			if _, err := m.HandleControlRPC(ctx, daemon.ActionMuxSaveSession, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("save bypassed memory repository: %v", err)
			}
			restored := RestoreStartupSession(ctx, m, cfg, StartupRestoreOptions{Headless: true})
			if !restored.PauseAutoSave {
				t.Fatal("expected a pending prompt")
			}
			srv := newFakeControlServer()
			h := NewDaemonHost(DaemonHostOptions{Manager: m, Server: srv, Config: cfg, SessionAutoSave: true, PauseAutoSaveUntilRestore: restored.PauseAutoSave})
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
