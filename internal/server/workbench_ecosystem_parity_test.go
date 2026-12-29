package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
)

func TestWorkbenchEcosystemHooksAndBotConfig(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	wsDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")

	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.TrustedFolders = []string{parentDir}

	wm := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		DaemonID:    "daemon-parity-1",
		SkipTermPTY: true,
	})
	t.Cleanup(func() { wm.Close() })

	svc := NewWorkbenchDomainService(wm)

	// 1. InspectEcosystem reports DaemonActive and inherited parent trust.
	eco, err := svc.WorkbenchInspectEcosystem(ctx)
	if err != nil {
		t.Fatalf("WorkbenchInspectEcosystem: %v", err)
	}
	if !eco.DaemonActive {
		t.Fatalf("expected DaemonActive=true")
	}
	if eco.WorkspaceTrustDirect || eco.WorkspaceTrustParent != parentDir {
		t.Fatalf("expected inherited trust parent=%q direct=false, got direct=%v parent=%q", parentDir, eco.WorkspaceTrustDirect, eco.WorkspaceTrustParent)
	}

	// 2. Bot config CRUD and sidecar API key lifecycle.
	kind := "anthropic"
	model := "claude-sonnet-4-5"
	maxSteps := 15
	promptTTL := "1h"
	msgTTL := "1h"
	cacheKey := true
	botInfo, err := svc.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{
		Kind:            &kind,
		Model:           &model,
		MaxSteps:        &maxSteps,
		PromptCacheTTL:  &promptTTL,
		MessageCacheTTL: &msgTTL,
		PromptCacheKey:  &cacheKey,
		Persist:         true,
	})
	if err != nil || botInfo.Kind != "anthropic" || botInfo.Model != "claude-sonnet-4-5" || botInfo.MaxSteps != 15 ||
		botInfo.PromptCacheTTL != "1h" || botInfo.MessageCacheTTL != "1h" || botInfo.PromptCacheKey == nil || !*botInfo.PromptCacheKey {
		t.Fatalf("WorkbenchUpdateBotConfig = (%+v, %v)", botInfo, err)
	}
	badPromptTTL := "2h"
	if _, err := svc.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{PromptCacheTTL: &badPromptTTL}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected invalid promptCacheTTL error, got %v", err)
	}
	badMsgTTL := "24h"
	if _, err := svc.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{MessageCacheTTL: &badMsgTTL}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected invalid messageCacheTTL error, got %v", err)
	}
	botInfo, err = svc.WorkbenchSetBotAPIKey(ctx, "sk-ant-test-123")
	if err != nil || !botInfo.HasAPIKey || botInfo.KeySource != "secret-file" {
		t.Fatalf("WorkbenchSetBotAPIKey = (%+v, %v)", botInfo, err)
	}
	botInfo, err = svc.WorkbenchDeleteBotAPIKey(ctx)
	if err != nil || botInfo.HasAPIKey {
		t.Fatalf("WorkbenchDeleteBotAPIKey = (%+v, %v)", botInfo, err)
	}

	// 3. Lifecycle hooks: "*" normalized to "", invalid timeout rejected.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:        "add_hook",
		Key:       "PostEdit",
		Secondary: "*",
		Value:     "gofmt",
		Args:      []string{"-w", "."},
	})
	if err != nil || len(eco.Hooks) != 1 || eco.Hooks[0].MatchTool != "" {
		t.Fatalf("expected '*' matcher normalized to empty, got hooks=%+v err=%v", eco.Hooks, err)
	}
	if _, err := svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:       "update_hook",
		Index:    0,
		Key:      "PostEdit",
		Value:    "gofmt",
		Tertiary: "999",
	}); err == nil {
		t.Fatalf("expected update_hook with timeout=999 to return validation error")
	}
}

func TestWorkbenchUpdateConfigPreservesParentTrustedFolders(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	wsDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")

	// Case 1: Both parent and direct entries exist -> toggling OFF removes ONLY direct entry, preserving parent.
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.TrustedFolders = []string{parentDir, wsDir}
	wm := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		DaemonID:    "daemon-trust-1",
		SkipTermPTY: true,
	})
	t.Cleanup(func() { wm.Close() })
	svc := NewWorkbenchDomainService(wm)

	snap, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig: %v", err)
	}
	if !snap.WorkspaceTrusted || !snap.WorkspaceTrustDirect {
		t.Fatalf("expected direct trust when wsDir is listed, got trusted=%v direct=%v parent=%q", snap.WorkspaceTrusted, snap.WorkspaceTrustDirect, snap.WorkspaceTrustParent)
	}

	off := false
	snap, err = svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		TrustWorkspace: &off,
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("WorkbenchUpdateConfig (parent+direct toggle-off): %v", err)
	}
	if !snap.WorkspaceTrusted || snap.WorkspaceTrustDirect || snap.WorkspaceTrustParent != parentDir {
		t.Fatalf("expected direct removed and parent preserved, got trusted=%v direct=%v parent=%q folders=%v",
			snap.WorkspaceTrusted, snap.WorkspaceTrustDirect, snap.WorkspaceTrustParent, snap.TrustedFolders)
	}
	if len(snap.TrustedFolders) != 1 || snap.TrustedFolders[0] != parentDir {
		t.Fatalf("expected TrustedFolders=[%q], got %v", parentDir, snap.TrustedFolders)
	}

	// Case 2: Now inherited-only -> toggling OFF returns CodeInvalidArgument and leaves parent untouched.
	if _, err := svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		TrustWorkspace: &off,
		Persist:        true,
	}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument for inherited-only toggle-off, got %v", err)
	}
	after, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig after rejected toggle-off: %v", err)
	}
	if len(after.TrustedFolders) != 1 || after.TrustedFolders[0] != parentDir {
		t.Fatalf("parent trusted folder must remain untouched, got %v", after.TrustedFolders)
	}
}
