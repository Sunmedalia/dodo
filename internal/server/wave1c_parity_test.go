package server_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/server"
)

func TestWave1CServerConfigEcosystemBotAndTrustParentRemoval(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.TrustedFolders = []string{parentDir}
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        repoDir,
		Config:      cfg,
		DaemonID:    "wave1c-test",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	svc := server.NewWorkbenchDomainService(mgr)

	// 1. Turning WorkspaceTrusted OFF on an inherited-only workspace must NOT delete parent trusted folders.
	snap, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig: %v", err)
	}
	if !snap.WorkspaceTrusted || snap.WorkspaceTrustDirect || snap.WorkspaceTrustParent != parentDir {
		t.Fatalf("expected inherited parent trust on ConfigSnapshot, got trusted=%v direct=%v parent=%q", snap.WorkspaceTrusted, snap.WorkspaceTrustDirect, snap.WorkspaceTrustParent)
	}
	off := false
	if _, err := svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		TrustWorkspace: &off,
		Persist:        true,
	}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument when toggling off inherited-only parent trust, got %v", err)
	}
	auto := "auto"
	snap, err = svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		SessionRestore: &auto,
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("WorkbenchUpdateConfig: %v", err)
	}
	if !snap.WorkspaceTrusted || len(snap.TrustedFolders) != 1 || snap.TrustedFolders[0] != parentDir {
		t.Fatalf("expected parent trusted folder preserved, got trusted=%v folders=%v", snap.WorkspaceTrusted, snap.TrustedFolders)
	}
	if snap.SessionRestore != "auto" {
		t.Fatalf("SessionRestore = %q, want auto", snap.SessionRestore)
	}

	// 2. Bot headers redaction and roundtrip preservation.
	kind := "openai-chat"
	model := "gpt-4.1-mini"
	botInfo, err := svc.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{
		Kind:       &kind,
		Model:      &model,
		Headers:    map[string]string{"Authorization": "Bearer topsecret", "X-Env": "${env:MY_VAR}"},
		HeadersSet: true,
		Persist:    true,
	})
	if err != nil {
		t.Fatalf("WorkbenchUpdateBotConfig: %v", err)
	}
	if botInfo.Headers["X-Env"] != "${env:MY_VAR}" || botInfo.Headers["Authorization"] != "[REDACTED]" {
		t.Fatalf("unexpected redacted bot headers: %+v", botInfo.Headers)
	}
	// Updating again with redacted placeholder must preserve the raw secret header.
	_, err = svc.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{
		Headers:    botInfo.Headers,
		HeadersSet: true,
		Persist:    true,
	})
	if err != nil {
		t.Fatalf("WorkbenchUpdateBotConfig redacted roundtrip: %v", err)
	}
	if mgr.Kernel().Config().Bot.Headers["Authorization"] != "Bearer topsecret" {
		t.Fatalf("redacted roundtrip clobbered secret header: %+v", mgr.Kernel().Config().Bot.Headers)
	}
}
